package main

import (
	"context"
	"github.com/eringen/nanolytica/internal/sqlitedb"
	"github.com/google/uuid"
	"log/slog"
	"math/rand/v2"
	"time"
)

// NewStore creates a new SQLite store.
func NewStore(conn *sqlitedb.Conn, cfg StoreConfig) *Store {
	cacheTTL := cfg.StatsCacheTTL
	if cacheTTL <= 0 {
		cacheTTL = defaultStatsCacheTTL
	}
	queueSize := cfg.WriteQueueSize
	if queueSize <= 0 {
		queueSize = writeQueueSize
	}
	batchSize := cfg.WriteBatchSize
	if batchSize <= 0 {
		batchSize = writeBatchSize
	}
	s := &Store{
		conn:             conn,
		writeEnabled:     cfg.WriteEnabled,
		writeBatchSize:   batchSize,
		visitCh:          make(chan *Visit, queueSize),
		botVisitCh:       make(chan *BotVisit, queueSize),
		eventCh:          make(chan *Event, queueSize),
		stopWriter:       make(chan struct{}),
		cacheTTL:         siteCacheTTL,
		stopCacheCleanup: make(chan struct{}),
		statsCacheTTL:    cacheTTL,
		siteRateLimit:    int64(cfg.SiteRateLimit),
		stopRateLimiter:  make(chan struct{}),
	}
	s.writeCtx, s.cancelWrites = context.WithCancel(context.Background())
	s.closeBudget = 8 * time.Second
	if cfg.WriteEnabled {
		s.startWriteQueue()
	}
	s.startCacheCleanup()
	if cfg.SiteRateLimit > 0 {
		s.startSiteRateLimiter()
	}
	return s
}

// Close stops all background goroutines and flushes remaining items.
func (s *Store) Close() {
	s.closeOnce.Do(func() {
		s.enqueueMu.Lock()
		s.closed = true
		if s.writeEnabled {
			close(s.stopWriter)
		}
		s.enqueueMu.Unlock()
		budget := s.closeBudget
		if budget <= 0 {
			budget = 8 * time.Second
		}
		timer := time.AfterFunc(budget, s.cancelWrites)
		defer timer.Stop()
		defer s.cancelWrites()
		close(s.stopCacheCleanup)
		s.cacheCleanupDone.Wait()
		if s.siteRateLimit > 0 {
			close(s.stopRateLimiter)
			s.rateLimiterDone.Wait()
		}
		if s.writeEnabled {
			s.writerDone.Wait()
		}
	})
}

func (s *Store) WriteMetrics() map[string]int64 {
	return map[string]int64{"accepted": s.accepted.Load(), "dropped_full": s.droppedFull.Load(), "dropped_unavailable": s.droppedUnavailable.Load(), "dropped_write": s.droppedWrite.Load(), "written": s.written.Load(), "retries": s.retries.Load()}
}

// cbIsOpen returns true if the circuit breaker is open (SQLite considered unavailable).
func (s *Store) cbIsOpen() bool {
	if s.cbFailures.Load() < cbFailureThreshold {
		return false
	}
	openedAt := s.cbOpenedAt.Load()
	if openedAt == 0 {
		return false
	}
	// Allow one probe after cooldown (half-open)
	if time.Now().Unix()-openedAt > int64(cbCooldown.Seconds()) {
		return false
	}
	return true
}

// cbRecordSuccess resets the circuit breaker to closed.
func (s *Store) cbRecordSuccess() {
	s.cbFailures.Store(0)
	s.cbOpenedAt.Store(0)
}

// cbRecordFailure increments the failure counter and opens the circuit if threshold reached.
func (s *Store) cbRecordFailure() {
	n := s.cbFailures.Add(1)
	if n >= cbFailureThreshold {
		s.cbOpenedAt.Store(time.Now().Unix())
		slog.Warn("circuit breaker opened for SQLite writes", "consecutive_failures", n)
	}
}

// WriteQueueDepth returns the current number of pending items in the write queues.
func (s *Store) WriteQueueDepth() int {
	return len(s.visitCh) + len(s.botVisitCh) + len(s.eventCh)
}

// WriteQueueCapacity returns the total capacity of the write queue channels.
func (s *Store) WriteQueueCapacity() int {
	return cap(s.visitCh) + cap(s.botVisitCh) + cap(s.eventCh)
}

// CircuitBreakerOpen reports whether the SQLite write circuit breaker is open.
func (s *Store) CircuitBreakerOpen() bool {
	return s.cbIsOpen()
}

// EnqueueVisit adds a visit to the async write queue.
// Silently drops if the circuit breaker is open (SQLite unavailable).
func (s *Store) EnqueueVisit(v *Visit) bool {
	s.enqueueMu.RLock()
	defer s.enqueueMu.RUnlock()
	if s.closed || s.siteDeleted(v.SiteID) || s.cbIsOpen() {
		s.droppedUnavailable.Add(1)
		return false
	}
	select {
	case s.visitCh <- v:
		s.accepted.Add(1)
		return true
	default:
		s.droppedFull.Add(1)
		return false
	}
}

// EnqueueBotVisit adds a bot visit to the async write queue.
// Silently drops if the circuit breaker is open (SQLite unavailable).
func (s *Store) EnqueueBotVisit(bv *BotVisit) bool {
	s.enqueueMu.RLock()
	defer s.enqueueMu.RUnlock()
	if s.closed || s.siteDeleted(bv.SiteID) || s.cbIsOpen() {
		s.droppedUnavailable.Add(1)
		return false
	}
	select {
	case s.botVisitCh <- bv:
		s.accepted.Add(1)
		return true
	default:
		s.droppedFull.Add(1)
		return false
	}
}

// EnqueueEvent adds a custom event to the async write queue.
// Silently drops if the circuit breaker is open (SQLite unavailable).
func (s *Store) EnqueueEvent(e *Event) bool {
	s.enqueueMu.RLock()
	defer s.enqueueMu.RUnlock()
	if s.closed || s.siteDeleted(e.SiteID) || s.cbIsOpen() {
		s.droppedUnavailable.Add(1)
		return false
	}
	select {
	case s.eventCh <- e:
		s.accepted.Add(1)
		return true
	default:
		s.droppedFull.Add(1)
		return false
	}
}

func (s *Store) startWriteQueue() {
	s.writerDone.Add(1)
	go func() {
		defer s.writerDone.Done()

		visits := make([]*Visit, 0, s.writeBatchSize)
		botVisits := make([]*BotVisit, 0, s.writeBatchSize)
		events := make([]*Event, 0, s.writeBatchSize)
		ticker := time.NewTicker(writeFlushDelay)
		defer ticker.Stop()

		for {
			select {
			case v := <-s.visitCh:
				visits = append(visits, v)
				if len(visits) >= s.writeBatchSize {
					s.flushVisits(visits)
					visits = visits[:0]
				}
			case bv := <-s.botVisitCh:
				botVisits = append(botVisits, bv)
				if len(botVisits) >= s.writeBatchSize {
					s.flushBotVisits(botVisits)
					botVisits = botVisits[:0]
				}
			case e := <-s.eventCh:
				events = append(events, e)
				if len(events) >= s.writeBatchSize {
					s.flushEvents(events)
					events = events[:0]
				}
			case <-ticker.C:
				if len(visits) > 0 {
					s.flushVisits(visits)
					visits = visits[:0]
				}
				if len(botVisits) > 0 {
					s.flushBotVisits(botVisits)
					botVisits = botVisits[:0]
				}
				if len(events) > 0 {
					s.flushEvents(events)
					events = events[:0]
				}
			case <-s.stopWriter:
				// Drain remaining items from all channels, flushing in
				// batch-size chunks to avoid oversized batch inserts.
				drained := 0
				for {
					select {
					case v := <-s.visitCh:
						visits = append(visits, v)
						drained++
						if len(visits) >= s.writeBatchSize {
							s.flushVisits(visits)
							visits = visits[:0]
						}
					case bv := <-s.botVisitCh:
						botVisits = append(botVisits, bv)
						drained++
						if len(botVisits) >= s.writeBatchSize {
							s.flushBotVisits(botVisits)
							botVisits = botVisits[:0]
						}
					case e := <-s.eventCh:
						events = append(events, e)
						drained++
						if len(events) >= s.writeBatchSize {
							s.flushEvents(events)
							events = events[:0]
						}
					default:
						// Channels empty — flush any remaining partial batches.
						if len(visits) > 0 {
							s.flushVisits(visits)
						}
						if len(botVisits) > 0 {
							s.flushBotVisits(botVisits)
						}
						if len(events) > 0 {
							s.flushEvents(events)
						}
						if drained > 0 {
							slog.Info("write queue drained on shutdown", "items", drained)
						}
						return
					}
				}
			}
		}
	}()
}

func (s *Store) flushVisits(visits []*Visit) {
	for attempt := range maxFlushRetries {
		if attempt > 0 {
			delay := initialRetryDelay*time.Duration(1<<attempt) + time.Duration(rand.IntN(100))*time.Millisecond
			s.retries.Add(1)
			parent := s.writeCtx
			if parent == nil {
				parent = context.Background()
			}
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-parent.Done():
			}
			timer.Stop()
			slog.Warn("write queue retrying visits batch", "attempt", attempt+1, "max_attempts", maxFlushRetries, "items", len(visits))
		}
		if s.writeCtx != nil && s.writeCtx.Err() != nil {
			break
		}
		if s.sendVisitsBatch(visits) {
			s.written.Add(int64(len(visits)))
			s.cbRecordSuccess()
			if s.OnFlush != nil {
				seen := make(map[string]struct{}, len(visits))
				for _, v := range visits {
					seen[v.SiteID] = struct{}{}
				}
				ids := make([]string, 0, len(seen))
				for id := range seen {
					ids = append(ids, id)
				}
				s.OnFlush(ids)
			}
			return
		}
	}
	s.droppedWrite.Add(int64(len(visits)))
	s.cbRecordFailure()
	slog.Error("write queue DROPPED visits", "count", len(visits), "attempts", maxFlushRetries)
}

func (s *Store) sendVisitsBatch(visits []*Visit) bool {
	parent := s.writeCtx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	if ctx.Err() != nil {
		return false
	}
	batch, err := s.conn.PrepareBatch(ctx,
		"INSERT OR IGNORE INTO visits (site_id, visitor_id, session_id, ip_hash, browser, os, device, path, referrer, screen_size, country, city, timestamp, duration_sec, scroll_depth, utm_source, utm_medium, utm_campaign, utm_content, utm_term, lcp, inp, cls, fcp, ttfb, cls_present, page_id, sample_seq, record_kind, received_at) VALUES")
	if err != nil {
		slog.Error("write queue: prepare batch", "error", err)
		return false
	}

	for _, v := range visits {
		siteUUID, err := uuid.Parse(v.SiteID)
		if err != nil {
			slog.Error("write queue: parse site_id", "site_id", v.SiteID, "error", err)
			continue
		}
		if v.ReceivedAt.IsZero() {
			v.ReceivedAt = v.Timestamp
		}
		if err := batch.Append(
			siteUUID,
			v.VisitorID,
			v.SessionID,
			v.IPHash,
			v.Browser,
			v.OS,
			v.Device,
			v.Path,
			v.Referrer,
			v.ScreenSize,
			v.Country,
			v.City,
			v.Timestamp,
			uint32(v.DurationSec),
			uint8(v.ScrollDepth),
			v.UTMSource,
			v.UTMMedium,
			v.UTMCampaign,
			v.UTMContent,
			v.UTMTerm,
			uint16(v.LCP),
			uint16(v.INP),
			uint16(v.CLS),
			uint16(v.FCP),
			uint16(v.TTFB),
			v.CLSPresent,
			v.PageID, v.SampleSeq, v.RecordKind, v.ReceivedAt,
		); err != nil {
			slog.Error("write queue: append visit", "error", err)
			batch.Abort()
			return false
		}
	}

	if err := batch.Send(); err != nil {
		slog.Error("write queue: send visits batch", "error", err)
		return false
	}
	return true
}

func (s *Store) flushBotVisits(botVisits []*BotVisit) {
	for attempt := range maxFlushRetries {
		if attempt > 0 {
			delay := initialRetryDelay*time.Duration(1<<attempt) + time.Duration(rand.IntN(100))*time.Millisecond
			s.retries.Add(1)
			parent := s.writeCtx
			if parent == nil {
				parent = context.Background()
			}
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-parent.Done():
			}
			timer.Stop()
			slog.Warn("write queue retrying bot visits batch", "attempt", attempt+1, "max_attempts", maxFlushRetries, "items", len(botVisits))
		}
		if s.writeCtx != nil && s.writeCtx.Err() != nil {
			break
		}
		if s.sendBotVisitsBatch(botVisits) {
			s.written.Add(int64(len(botVisits)))
			s.cbRecordSuccess()
			if s.OnFlush != nil {
				seen := make(map[string]struct{}, len(botVisits))
				for _, bv := range botVisits {
					seen[bv.SiteID] = struct{}{}
				}
				ids := make([]string, 0, len(seen))
				for id := range seen {
					ids = append(ids, id)
				}
				s.OnFlush(ids)
			}
			return
		}
	}
	s.droppedWrite.Add(int64(len(botVisits)))
	s.cbRecordFailure()
	slog.Error("write queue DROPPED bot visits", "count", len(botVisits), "attempts", maxFlushRetries)
}

func (s *Store) sendBotVisitsBatch(botVisits []*BotVisit) bool {
	parent := s.writeCtx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	if ctx.Err() != nil {
		return false
	}
	batch, err := s.conn.PrepareBatch(ctx,
		"INSERT INTO bot_visits (site_id, bot_name, ip_hash, user_agent, path, timestamp) VALUES")
	if err != nil {
		slog.Error("write queue: prepare bot batch", "error", err)
		return false
	}

	for _, bv := range botVisits {
		siteUUID, err := uuid.Parse(bv.SiteID)
		if err != nil {
			slog.Error("write queue: parse site_id", "site_id", bv.SiteID, "error", err)
			continue
		}
		if err := batch.Append(
			siteUUID,
			bv.BotName,
			bv.IPHash,
			bv.UserAgent,
			bv.Path,
			bv.Timestamp,
		); err != nil {
			slog.Error("write queue: append bot visit", "error", err)
			batch.Abort()
			return false
		}
	}

	if err := batch.Send(); err != nil {
		slog.Error("write queue: send bot visits batch", "error", err)
		return false
	}
	return true
}

func (s *Store) flushEvents(events []*Event) {
	for attempt := range maxFlushRetries {
		if attempt > 0 {
			delay := initialRetryDelay*time.Duration(1<<attempt) + time.Duration(rand.IntN(100))*time.Millisecond
			s.retries.Add(1)
			parent := s.writeCtx
			if parent == nil {
				parent = context.Background()
			}
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-parent.Done():
			}
			timer.Stop()
			slog.Warn("write queue retrying events batch", "attempt", attempt+1, "max_attempts", maxFlushRetries, "items", len(events))
		}
		if s.writeCtx != nil && s.writeCtx.Err() != nil {
			break
		}
		if s.sendEventsBatch(events) {
			s.written.Add(int64(len(events)))
			s.cbRecordSuccess()
			if s.OnFlush != nil {
				seen := make(map[string]struct{}, len(events))
				for _, e := range events {
					seen[e.SiteID] = struct{}{}
				}
				ids := make([]string, 0, len(seen))
				for id := range seen {
					ids = append(ids, id)
				}
				s.OnFlush(ids)
			}
			return
		}
	}
	s.droppedWrite.Add(int64(len(events)))
	s.cbRecordFailure()
	slog.Error("write queue DROPPED events", "count", len(events), "attempts", maxFlushRetries)
}

func (s *Store) sendEventsBatch(events []*Event) bool {
	parent := s.writeCtx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	if ctx.Err() != nil {
		return false
	}
	batch, err := s.conn.PrepareBatch(ctx,
		"INSERT INTO events (site_id, visitor_id, session_id, event_name, path, prop_keys, prop_values, value, country, browser, os, device, utm_source, utm_medium, utm_campaign, timestamp) VALUES")
	if err != nil {
		slog.Error("write queue: prepare events batch", "error", err)
		return false
	}

	for _, e := range events {
		siteUUID, err := uuid.Parse(e.SiteID)
		if err != nil {
			slog.Error("write queue: parse site_id", "site_id", e.SiteID, "error", err)
			continue
		}
		keys := e.PropKeys
		if keys == nil {
			keys = []string{}
		}
		vals := e.PropValues
		if vals == nil {
			vals = []string{}
		}
		if err := batch.Append(
			siteUUID,
			e.VisitorID,
			e.SessionID,
			e.EventName,
			e.Path,
			keys,
			vals,
			e.Value,
			e.Country,
			e.Browser,
			e.OS,
			e.Device,
			e.UTMSource,
			e.UTMMedium,
			e.UTMCampaign,
			e.Timestamp,
		); err != nil {
			slog.Error("write queue: append event", "error", err)
			batch.Abort()
			return false
		}
	}

	if err := batch.Send(); err != nil {
		slog.Error("write queue: send events batch", "error", err)
		return false
	}
	return true
}

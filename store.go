package main

import (
	"context"
	"fmt"
	"github.com/eringen/nanolytica/internal/sqlitedb"
	"github.com/google/uuid"
	"regexp"
	"sync"
	"sync/atomic"
	"time"
)

// Pageviews and engagement share storage; this predicate defines pageview rows.
const pageviewPredicate = "duration_sec = 0 AND record_kind != 'vitals'"

const (
	writeQueueSize       = 4096
	writeBatchSize       = 100
	writeFlushDelay      = 100 * time.Millisecond
	maxFlushRetries      = 3
	initialRetryDelay    = 100 * time.Millisecond
	defaultStatsCacheTTL = 60 * time.Second
	siteCacheTTL         = 5 * time.Minute
	realtimeWindow       = 5 * time.Minute

	// Circuit breaker: open after this many consecutive flush failures, half-open after cooldown.
	cbFailureThreshold = 5
	cbCooldown         = 30 * time.Second
)

// SiteCacheEntry holds cached site info for the collect endpoint.
type SiteCacheEntry struct {
	Deleted   bool
	Salt      string
	Type      string // "web" or "native"
	ExpiresAt time.Time
}

// statsCacheEntry holds a cached stats query result.
type statsCacheEntry struct {
	data      any
	expiresAt time.Time
}

// StoreConfig configures the Store.
type StoreConfig struct {
	WriteEnabled   bool          // start write queue goroutine
	SiteRateLimit  int           // max events per site per minute, 0 = unlimited
	StatsCacheTTL  time.Duration // TTL for stats query cache, 0 = use default (60s)
	WriteQueueSize int           // channel buffer size, 0 = use default (4096)
	WriteBatchSize int           // max events per batch insert, 0 = use default (100)
}

// Store handles SQLite read/write operations.
type Store struct {
	enqueueMu          sync.RWMutex
	closed             bool
	closeOnce          sync.Once
	writeCtx           context.Context
	cancelWrites       context.CancelFunc
	closeBudget        time.Duration
	accepted           atomic.Int64
	droppedFull        atomic.Int64
	droppedUnavailable atomic.Int64
	droppedWrite       atomic.Int64
	written            atomic.Int64
	retries            atomic.Int64
	siteCacheMu        sync.Mutex
	conn               *sqlitedb.Conn
	writeEnabled       bool
	writeBatchSize     int
	visitCh            chan *Visit
	botVisitCh         chan *BotVisit
	eventCh            chan *Event
	stopWriter         chan struct{}
	writerDone         sync.WaitGroup

	// Site cache: siteID -> SiteCacheEntry
	siteCache sync.Map
	cacheTTL  time.Duration

	// Background cache cleanup
	stopCacheCleanup chan struct{}
	cacheCleanupDone sync.WaitGroup

	// Short-TTL stats cache: "siteID|from|to|hourly|monthly" -> statsCacheEntry
	statsCache    sync.Map
	statsCacheTTL time.Duration

	// Per-site write rate limiter
	siteRateLimit   int64    // 0 = unlimited
	siteRateCounts  sync.Map // siteID -> *atomic.Int64
	stopRateLimiter chan struct{}
	rateLimiterDone sync.WaitGroup

	// Circuit breaker for SQLite writes
	cbFailures atomic.Int64 // consecutive flush failures
	cbOpenedAt atomic.Int64 // unix timestamp when circuit opened (0 = closed)

	// OnFlush is called (in a goroutine) after each successful SQLite flush
	// with the unique site IDs that were written. Used to trigger live WS pushes.
	OnFlush func(siteIDs []string)
}

// GetStats returns aggregated statistics for a site within a time range.
// Results are cached for statsCacheTTL. filters optionally limits queries by dimensions.
// tz is an IANA timezone name for time-bucketed queries (e.g. "America/New_York").
func (s *Store) GetStats(ctx context.Context, siteID string, from, to time.Time, hourly, monthly bool, topN int, filters StatsFilters, tz string, dense ...bool) (*Stats, error) {
	if topN <= 0 || topN > 100 {
		topN = 10
	}
	key := statsCacheKey("stats", siteID, from, to, hourly, monthly) + fmt.Sprintf("|n=%d|tz=%s|dense=%t", topN, tz, denseCharts(dense)) + filters.CacheKey()
	if v, ok := s.statsCache.Load(key); ok {
		if entry, ok := v.(statsCacheEntry); ok && time.Now().Before(entry.expiresAt) {
			return entry.data.(*Stats), nil
		}
	}

	stats, err := s.getStatsFromSQLite(ctx, siteID, from, to, hourly, monthly, topN, filters, tz, dense...)
	if err != nil {
		return nil, err
	}
	coverage, err := s.getVisitorCoverage(ctx, siteID, from, to, filters)
	if err != nil {
		return nil, err
	}
	if denseCharts(dense) {
		stats.ChartRange = chartRangeJSON(from, to, tz)
	}
	stats.Coverage = coverage
	stats.Coverage.DurationSamples = stats.DurationSamples
	s.statsCache.Store(key, statsCacheEntry{data: stats, expiresAt: time.Now().Add(s.statsCacheTTL)})
	return stats, nil
}

// GetHeadlineStats returns the 4 headline aggregate metrics for a given period. Used for period comparison.
func (s *Store) GetHeadlineStats(ctx context.Context, siteID string, from, to time.Time, filters StatsFilters) (*HeadlineStats, error) {
	key := statsCacheKey("headline", siteID, from, to, false, false) + filters.CacheKey()
	if v, ok := s.statsCache.Load(key); ok {
		if entry, ok := v.(statsCacheEntry); ok && time.Now().Before(entry.expiresAt) {
			return entry.data.(*HeadlineStats), nil
		}
	}

	siteUUID, err := uuid.Parse(siteID)
	if err != nil {
		return nil, fmt.Errorf("parse site_id: %w", err)
	}
	filterClause, filterArgs := filters.BuildClause()
	baseArgs := append([]any{siteUUID, from, to}, filterArgs...)

	h := &HeadlineStats{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var firstErr error
	setErr := func(e error) {
		mu.Lock()
		if firstErr == nil {
			firstErr = e
		}
		mu.Unlock()
	}

	wg.Add(4)
	go func() {
		defer wg.Done()
		var n uint64
		if err := s.conn.QueryRow(ctx, "SELECT count() FROM visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ? AND "+pageviewPredicate+""+filterClause, baseArgs...).Scan(&n); err != nil {
			setErr(fmt.Errorf("prev views: %w", err))
			return
		}
		mu.Lock()
		h.TotalViews = int(n)
		mu.Unlock()
	}()
	go func() {
		defer wg.Done()
		var n uint64
		if err := s.conn.QueryRow(ctx, "SELECT COUNT(DISTINCT visitor_id) FROM visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ? AND 1=1"+filterClause, baseArgs...).Scan(&n); err != nil {
			setErr(fmt.Errorf("prev visitors: %w", err))
			return
		}
		mu.Lock()
		h.UniqueVisitors = int(n)
		mu.Unlock()
	}()
	go func() {
		defer wg.Done()
		var avg float64
		var samples uint64
		if err := s.conn.QueryRow(ctx, averageWithCountQuery("duration_sec", sampleRange, "1=1"+filterClause), baseArgs...).Scan(&avg, &samples); err != nil {
			setErr(fmt.Errorf("prev duration: %w", err))
			return
		}
		mu.Lock()
		h.AvgDuration = int(avg)
		h.DurationSamples = int(samples)
		mu.Unlock()
	}()
	go func() {
		defer wg.Done()
		var avg float64
		var samples uint64
		if err := s.conn.QueryRow(ctx, averageWithCountQuery("scroll_depth", sampleRange, "1=1"+filterClause), baseArgs...).Scan(&avg, &samples); err != nil {
			setErr(fmt.Errorf("prev scroll: %w", err))
			return
		}
		mu.Lock()
		h.AvgScrollDepth = int(avg)
		h.ScrollSamples = int(samples)
		mu.Unlock()
	}()
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	s.statsCache.Store(key, statsCacheEntry{data: h, expiresAt: time.Now().Add(s.statsCacheTTL)})
	return h, nil
}

// getStatsFromSQLite queries SQLite for aggregated statistics.
func (s *Store) getStatsFromSQLite(ctx context.Context, siteID string, from, to time.Time, hourly, monthly bool, topN int, filters StatsFilters, tz string, dense ...bool) (*Stats, error) {
	siteUUID, err := uuid.Parse(siteID)
	if err != nil {
		return nil, fmt.Errorf("parse site_id: %w", err)
	}

	// Build optional filter clauses
	filterClause, filterArgs := filters.BuildClause()
	baseArgs := append([]any{siteUUID, from, to}, filterArgs...)

	stats := &Stats{
		Period:              from.Format("2006-01-02") + " to " + to.Format("2006-01-02"),
		TopPages:            []PageStat{},
		LatestPages:         []LatestPageVisit{},
		BrowserStats:        []DimensionStat{},
		OSStats:             []DimensionStat{},
		DeviceStats:         []DimensionStat{},
		ReferrerStats:       []DimensionStat{},
		ScreenSizeStats:     []DimensionStat{},
		CountryStats:        []DimensionStat{},
		DailyViews:          []DailyView{},
		DailyUniqueVisitors: []DailyView{},
		DailyAvgDuration:    []DailyView{},
		DailyAvgScrollDepth: []DailyView{},
	}

	var mu sync.Mutex
	var wg sync.WaitGroup
	var firstErr error

	setErr := func(err error) {
		mu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		mu.Unlock()
	}

	// Total views
	wg.Add(1)
	go func() {
		defer wg.Done()
		var count uint64
		if err := s.conn.QueryRow(ctx,
			"SELECT count() FROM visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ? AND "+pageviewPredicate+""+filterClause,
			baseArgs...).Scan(&count); err != nil {
			setErr(fmt.Errorf("count views: %w", err))
			return
		}
		mu.Lock()
		stats.TotalViews = int(count)
		mu.Unlock()
	}()

	// Unique visitors
	wg.Add(1)
	go func() {
		defer wg.Done()
		var count uint64
		if err := s.conn.QueryRow(ctx,
			"SELECT COUNT(DISTINCT visitor_id) FROM visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ? AND 1=1"+filterClause,
			baseArgs...).Scan(&count); err != nil {
			setErr(fmt.Errorf("count unique: %w", err))
			return
		}
		mu.Lock()
		stats.UniqueVisitors = int(count)
		mu.Unlock()
	}()

	// Average duration
	wg.Add(1)
	go func() {
		defer wg.Done()
		var avg float64
		var samples uint64
		if err := s.conn.QueryRow(ctx,
			averageWithCountQuery("duration_sec", sampleRange, "1=1"+filterClause),
			baseArgs...).Scan(&avg, &samples); err != nil {
			setErr(fmt.Errorf("avg duration: %w", err))
			return
		}
		mu.Lock()
		stats.AvgDuration = int(avg)
		stats.DurationSamples = int(samples)
		mu.Unlock()
	}()

	// Average scroll depth
	wg.Add(1)
	go func() {
		defer wg.Done()
		var avg float64
		var samples uint64
		if err := s.conn.QueryRow(ctx,
			averageWithCountQuery("scroll_depth", sampleRange, "1=1"+filterClause),
			baseArgs...).Scan(&avg, &samples); err != nil {
			setErr(fmt.Errorf("avg scroll: %w", err))
			return
		}
		mu.Lock()
		stats.AvgScrollDepth = int(avg)
		stats.ScrollSamples = int(samples)
		mu.Unlock()
	}()

	// Total page paths (only when no path filter)
	if filters.Path == "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var count uint64
			if err := s.conn.QueryRow(ctx,
				"SELECT COUNT(DISTINCT path) FROM visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ? AND "+pageviewPredicate+"",
				siteUUID, from, to).Scan(&count); err != nil {
				setErr(fmt.Errorf("total page paths: %w", err))
				return
			}
			mu.Lock()
			stats.TotalPagePaths = int(count)
			mu.Unlock()
		}()
	}

	// Top pages
	wg.Add(1)
	go func() {
		defer wg.Done()
		rows, err := s.conn.Query(ctx,
			fmt.Sprintf("SELECT path, count() as views FROM visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ? AND "+pageviewPredicate+"%s GROUP BY path ORDER BY views DESC LIMIT %d", filterClause, topN),
			baseArgs...)
		if err != nil {
			setErr(fmt.Errorf("top pages: %w", err))
			return
		}
		defer rows.Close()
		var pages []PageStat
		for rows.Next() {
			var p PageStat
			var views uint64
			if err := rows.Scan(&p.Path, &views); err != nil {
				setErr(fmt.Errorf("scan top pages: %w", err))
				return
			}
			p.Views = int(views)
			pages = append(pages, p)
		}
		if err := rows.Err(); err != nil {
			setErr(err)
			return
		}
		mu.Lock()
		stats.TopPages = pages
		mu.Unlock()
	}()

	// Latest pages
	wg.Add(1)
	go func() {
		defer wg.Done()
		rows, err := s.conn.Query(ctx,
			"SELECT path, timestamp, browser FROM visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ? AND "+pageviewPredicate+""+filterClause+" ORDER BY timestamp DESC LIMIT 10",
			baseArgs...)
		if err != nil {
			setErr(fmt.Errorf("latest pages: %w", err))
			return
		}
		defer rows.Close()
		var latest []LatestPageVisit
		for rows.Next() {
			var lp LatestPageVisit
			var ts time.Time
			if err := rows.Scan(&lp.Path, &ts, &lp.Browser); err != nil {
				setErr(fmt.Errorf("scan latest: %w", err))
				return
			}
			loc := from.Location()
			lp.Timestamp = ts.In(loc).Format("2006-01-02 15:04:05")
			latest = append(latest, lp)
		}
		if err := rows.Err(); err != nil {
			setErr(err)
			return
		}
		mu.Lock()
		stats.LatestPages = latest
		mu.Unlock()
	}()

	// Browser stats
	wg.Add(1)
	go func() {
		defer wg.Done()
		result, err := s.queryDimensionStats(ctx, "browser", siteUUID, from, to, filters)
		if err != nil {
			setErr(err)
			return
		}
		mu.Lock()
		stats.BrowserStats = result
		mu.Unlock()
	}()

	// OS stats
	wg.Add(1)
	go func() {
		defer wg.Done()
		result, err := s.queryDimensionStats(ctx, "os", siteUUID, from, to, filters)
		if err != nil {
			setErr(err)
			return
		}
		mu.Lock()
		stats.OSStats = result
		mu.Unlock()
	}()

	// Device stats
	wg.Add(1)
	go func() {
		defer wg.Done()
		result, err := s.queryDimensionStats(ctx, "device", siteUUID, from, to, filters)
		if err != nil {
			setErr(err)
			return
		}
		mu.Lock()
		stats.DeviceStats = result
		mu.Unlock()
	}()

	// Referrer stats
	wg.Add(1)
	go func() {
		defer wg.Done()
		result, err := s.queryDimensionStats(ctx, "referrer", siteUUID, from, to, filters)
		if err != nil {
			setErr(err)
			return
		}
		mu.Lock()
		stats.ReferrerStats = result
		mu.Unlock()
	}()

	// Screen size stats (categorized from screen_size column)
	wg.Add(1)
	go func() {
		defer wg.Done()
		result, err := s.queryScreenSizeStats(ctx, siteUUID, from, to, filters)
		if err != nil {
			setErr(err)
			return
		}
		mu.Lock()
		stats.ScreenSizeStats = result
		mu.Unlock()
	}()

	// Country stats
	wg.Add(1)
	go func() {
		defer wg.Done()
		result, err := s.queryDimensionStats(ctx, "country", siteUUID, from, to, filters)
		if err != nil {
			setErr(err)
			return
		}
		mu.Lock()
		stats.CountryStats = result
		mu.Unlock()
	}()

	// UTM dimension stats
	for _, utm := range []struct {
		column string
		target *[]DimensionStat
	}{
		{"utm_medium", &stats.UTMMediumStats},
		{"utm_campaign", &stats.UTMCampaignStats},
		{"utm_content", &stats.UTMContentStats},
		{"utm_term", &stats.UTMTermStats},
	} {
		wg.Add(1)
		go func(col string, tgt *[]DimensionStat) {
			defer wg.Done()
			result, err := s.queryDimensionStats(ctx, col, siteUUID, from, to, filters)
			if err != nil {
				setErr(err)
				return
			}
			mu.Lock()
			*tgt = result
			mu.Unlock()
		}(utm.column, utm.target)
	}

	// Time-series queries (views, unique visitors, avg duration, avg scroll depth)
	type timeSeriesTarget struct {
		fn       timeQueryFunc
		target   *[]DailyView
		measured bool
	}
	for _, ts := range []timeSeriesTarget{
		{s.queryTimeViews, &stats.DailyViews, false},
		{s.queryTimeUniqueVisitors, &stats.DailyUniqueVisitors, false},
		{s.queryTimeAvgDuration, &stats.DailyAvgDuration, true},
		{s.queryTimeAvgScrollDepth, &stats.DailyAvgScrollDepth, true},
	} {
		wg.Add(1)
		go func(ts timeSeriesTarget) {
			defer wg.Done()
			result, err := s.queryTimeSeries(ctx, ts.fn, siteUUID, from, to, hourly, monthly, filters, tz, ts.measured, dense...)
			if err != nil {
				setErr(err)
				return
			}
			if denseCharts(dense) {
				maskFutureChartBuckets(result, time.Now())
			} else {
				maskFutureVisitorBuckets(result, time.Now(), hourly, monthly, loadTimezone(tz))
			}
			mu.Lock()
			*ts.target = result
			mu.Unlock()
		}(ts)
	}

	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return stats, nil
}

// GetBotStats returns aggregated bot statistics for a site.
// Results are cached for statsCacheTTL.
func (s *Store) GetBotStats(ctx context.Context, siteID string, from, to time.Time, hourly, monthly bool, topN int, tz string, dense ...bool) (*BotStats, error) {
	if topN <= 0 || topN > 100 {
		topN = 10
	}
	key := statsCacheKey("bot", siteID, from, to, hourly, monthly) + fmt.Sprintf("|n=%d|tz=%s|dense=%t", topN, tz, denseCharts(dense))
	if v, ok := s.statsCache.Load(key); ok {
		if entry, ok := v.(statsCacheEntry); ok && time.Now().Before(entry.expiresAt) {
			return entry.data.(*BotStats), nil
		}
	}

	stats, err := s.getBotStatsFromSQLite(ctx, siteID, from, to, hourly, monthly, topN, tz, dense...)
	if err != nil {
		return nil, err
	}
	s.statsCache.Store(key, statsCacheEntry{data: stats, expiresAt: time.Now().Add(s.statsCacheTTL)})
	return stats, nil
}

// getBotStatsFromSQLite queries SQLite for aggregated bot statistics.
func (s *Store) getBotStatsFromSQLite(ctx context.Context, siteID string, from, to time.Time, hourly, monthly bool, topN int, tz string, dense ...bool) (*BotStats, error) {
	siteUUID, err := uuid.Parse(siteID)
	if err != nil {
		return nil, fmt.Errorf("parse site_id: %w", err)
	}

	stats := &BotStats{
		Period:      from.Format("2006-01-02") + " to " + to.Format("2006-01-02"),
		TopBots:     []DimensionStat{},
		TopPages:    []PageStat{},
		DailyVisits: []DailyView{},
	}

	// Total bot visits
	var count uint64
	if err := s.conn.QueryRow(ctx,
		"SELECT count() FROM bot_visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ?",
		siteUUID, from, to).Scan(&count); err != nil {
		return nil, fmt.Errorf("count bot visits: %w", err)
	}
	stats.TotalVisits = int(count)

	// Top bots
	rows, err := s.conn.Query(ctx,
		fmt.Sprintf("SELECT bot_name as name, count() as cnt FROM bot_visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ? GROUP BY name ORDER BY cnt DESC LIMIT %d", topN),
		siteUUID, from, to)
	if err != nil {
		return nil, fmt.Errorf("top bots: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var d DimensionStat
		var cnt uint64
		if err := rows.Scan(&d.Name, &cnt); err != nil {
			return nil, fmt.Errorf("scan top bots: %w", err)
		}
		d.Count = int(cnt)
		stats.TopBots = append(stats.TopBots, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Top pages
	pageRows, err := s.conn.Query(ctx,
		fmt.Sprintf("SELECT path, count() as views FROM bot_visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ? GROUP BY path ORDER BY views DESC LIMIT %d", topN),
		siteUUID, from, to)
	if err != nil {
		return nil, fmt.Errorf("top bot pages: %w", err)
	}
	defer pageRows.Close()
	for pageRows.Next() {
		var p PageStat
		var views uint64
		if err := pageRows.Scan(&p.Path, &views); err != nil {
			return nil, fmt.Errorf("scan bot pages: %w", err)
		}
		p.Views = int(views)
		stats.TopPages = append(stats.TopPages, p)
	}
	if err := pageRows.Err(); err != nil {
		return nil, err
	}

	// Dashboard charts use bounded, adaptive buckets; exports retain calendar buckets.
	if denseCharts(dense) {
		stats.DailyVisits, err = s.queryChartSeries(ctx, s.queryChartBots, siteUUID, from, to, StatsFilters{}, false)
		if err != nil {
			return nil, err
		}
		maskFutureChartBuckets(stats.DailyVisits, time.Now())
		stats.ChartRange = chartRangeJSON(from, to, tz)
	} else if hourly {
		dv, err := s.queryBotTimeViews(ctx, fmt.Sprintf("formatDateTime(timestamp, '%%H:00', '%s')", tz), siteUUID, from, to)
		if err != nil {
			return nil, err
		}
		stats.DailyVisits = fillHourlyGaps(from, dv)
	} else if monthly {
		dv, err := s.queryBotTimeViews(ctx, fmt.Sprintf("formatDateTime(timestamp, '%%Y-%%m', '%s')", tz), siteUUID, from, to)
		if err != nil {
			return nil, err
		}
		stats.DailyVisits = fillMonthlyGaps(from, to, dv)
	} else {
		dv, err := s.queryBotTimeViews(ctx, fmt.Sprintf("toDate(timestamp, '%s')", tz), siteUUID, from, to)
		if err != nil {
			return nil, err
		}
		stats.DailyVisits = fillDailyGaps(from, to, dv)
	}

	return stats, nil
}

// GetPageBreakdown returns per-page analytics breakdowns.
// Results are cached for statsCacheTTL.
func (s *Store) GetPageBreakdown(ctx context.Context, siteID, path string, from, to time.Time) (*PageBreakdown, error) {
	key := fmt.Sprintf("page|%s|%s|%d|%d", siteID, path, from.Unix(), to.Unix())
	if v, ok := s.statsCache.Load(key); ok {
		if entry, ok := v.(statsCacheEntry); ok && time.Now().Before(entry.expiresAt) {
			return entry.data.(*PageBreakdown), nil
		}
	}

	pb, err := s.getPageBreakdownFromSQLite(ctx, siteID, path, from, to)
	if err != nil {
		return nil, err
	}
	s.statsCache.Store(key, statsCacheEntry{data: pb, expiresAt: time.Now().Add(s.statsCacheTTL)})
	return pb, nil
}

func (s *Store) getPageBreakdownFromSQLite(ctx context.Context, siteID, path string, from, to time.Time) (*PageBreakdown, error) {
	siteUUID, err := uuid.Parse(siteID)
	if err != nil {
		return nil, fmt.Errorf("parse site_id: %w", err)
	}

	pb := &PageBreakdown{
		Path:             path,
		BrowserStats:     []DimensionStat{},
		OSStats:          []DimensionStat{},
		DeviceStats:      []DimensionStat{},
		ReferrerStats:    []DimensionStat{},
		UTMMediumStats:   []DimensionStat{},
		UTMCampaignStats: []DimensionStat{},
		UTMContentStats:  []DimensionStat{},
		UTMTermStats:     []DimensionStat{},
	}

	var mu sync.Mutex
	var wg sync.WaitGroup
	var firstErr error

	setErr := func(err error) {
		mu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		mu.Unlock()
	}

	prewhereClause := "site_id = ? AND timestamp >= ? AND timestamp < ?"
	wherePathClause := "path = ?"
	args := []any{siteUUID, from, to, path}

	// Total views
	wg.Add(1)
	go func() {
		defer wg.Done()
		var count uint64
		if err := s.conn.QueryRow(ctx, "SELECT count() FROM visits WHERE "+prewhereClause+" AND "+wherePathClause+" AND "+pageviewPredicate+"", args...).Scan(&count); err != nil {
			setErr(fmt.Errorf("page count views: %w", err))
			return
		}
		mu.Lock()
		pb.TotalViews = int(count)
		mu.Unlock()
	}()

	// Unique visitors
	wg.Add(1)
	go func() {
		defer wg.Done()
		var count uint64
		if err := s.conn.QueryRow(ctx, "SELECT COUNT(DISTINCT visitor_id) FROM visits WHERE "+prewhereClause+" AND "+wherePathClause, args...).Scan(&count); err != nil {
			setErr(fmt.Errorf("page count unique: %w", err))
			return
		}
		mu.Lock()
		pb.UniqueVisitors = int(count)
		mu.Unlock()
	}()

	// Average duration
	wg.Add(1)
	go func() {
		defer wg.Done()
		var avg float64
		if err := s.conn.QueryRow(ctx, averageSampleQuery("duration_sec", prewhereClause, wherePathClause), args...).Scan(&avg); err != nil {
			setErr(fmt.Errorf("page avg duration: %w", err))
			return
		}
		mu.Lock()
		pb.AvgDuration = int(avg)
		mu.Unlock()
	}()

	// Average scroll depth
	wg.Add(1)
	go func() {
		defer wg.Done()
		var avg float64
		if err := s.conn.QueryRow(ctx, averageSampleQuery("scroll_depth", prewhereClause, wherePathClause), args...).Scan(&avg); err != nil {
			setErr(fmt.Errorf("page avg scroll: %w", err))
			return
		}
		mu.Lock()
		pb.AvgScrollDepth = int(avg)
		mu.Unlock()
	}()

	// Dimension queries
	dimensions := []struct {
		column string
		target *[]DimensionStat
	}{
		{"browser", &pb.BrowserStats},
		{"os", &pb.OSStats},
		{"device", &pb.DeviceStats},
		{"referrer", &pb.ReferrerStats},
		{"country", &pb.CountryStats},
		{"utm_medium", &pb.UTMMediumStats},
		{"utm_campaign", &pb.UTMCampaignStats},
		{"utm_content", &pb.UTMContentStats},
		{"utm_term", &pb.UTMTermStats},
	}

	for _, dim := range dimensions {
		dim := dim
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !validDimensionColumns[dim.column] {
				setErr(fmt.Errorf("invalid dimension column: %s", dim.column))
				return
			}
			q := fmt.Sprintf(
				"SELECT %s as name, count() as cnt, COUNT(DISTINCT visitor_id) as visitors FROM visits WHERE %s AND %s AND "+pageviewPredicate+" GROUP BY name ORDER BY cnt DESC LIMIT 10",
				dim.column, prewhereClause, wherePathClause,
			)
			rows, err := s.conn.Query(ctx, q, args...)
			if err != nil {
				setErr(fmt.Errorf("page %s stats: %w", dim.column, err))
				return
			}
			defer rows.Close()
			var result []DimensionStat
			for rows.Next() {
				var d DimensionStat
				var cnt, visitors uint64
				if err := rows.Scan(&d.Name, &cnt, &visitors); err != nil {
					setErr(fmt.Errorf("scan page %s: %w", dim.column, err))
					return
				}
				d.Count = int(cnt)
				d.Visitors = int(visitors)
				result = append(result, d)
			}
			if err := rows.Err(); err != nil {
				setErr(err)
				return
			}
			if result == nil {
				result = []DimensionStat{}
			}
			mu.Lock()
			*dim.target = result
			mu.Unlock()
		}()
	}

	// Screen size (special categorization query)
	wg.Add(1)
	go func() {
		defer wg.Done()
		q := fmt.Sprintf(
			`SELECT
				CASE WHEN CAST(screen_size AS INTEGER)<=640 THEN 'Phone' WHEN CAST(screen_size AS INTEGER)<=1024 THEN 'Tablet' WHEN CAST(screen_size AS INTEGER)<=1920 THEN 'Desktop' ELSE 'Large Screen' END as name,
				count() as cnt,
				COUNT(DISTINCT visitor_id) as visitors
			FROM visits
			WHERE %s
			AND %s AND `+pageviewPredicate+` AND screen_size != ''
			GROUP BY name
			ORDER BY cnt DESC
			LIMIT 10`,
			prewhereClause, wherePathClause,
		)
		rows, err := s.conn.Query(ctx, q, args...)
		if err != nil {
			setErr(fmt.Errorf("page screen size stats: %w", err))
			return
		}
		defer rows.Close()
		var result []DimensionStat
		for rows.Next() {
			var d DimensionStat
			var cnt, visitors uint64
			if err := rows.Scan(&d.Name, &cnt, &visitors); err != nil {
				setErr(fmt.Errorf("scan page screen size: %w", err))
				return
			}
			d.Count = int(cnt)
			d.Visitors = int(visitors)
			result = append(result, d)
		}
		if err := rows.Err(); err != nil {
			setErr(err)
			return
		}
		if result == nil {
			result = []DimensionStat{}
		}
		mu.Lock()
		pb.ScreenSizeStats = result
		mu.Unlock()
	}()

	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return pb, nil
}

// GetRealtimeVisitors returns the number of unique visitors in the last 5 minutes.
// Results are cached for 10 seconds to avoid hammering SQLite on concurrent dashboard loads.
func (s *Store) GetRealtimeVisitors(ctx context.Context, siteID string) (int, error) {
	key := "rt|" + siteID
	if v, ok := s.statsCache.Load(key); ok {
		if entry, ok := v.(statsCacheEntry); ok && time.Now().Before(entry.expiresAt) {
			return entry.data.(int), nil
		}
	}

	siteUUID, err := uuid.Parse(siteID)
	if err != nil {
		return 0, fmt.Errorf("parse site_id: %w", err)
	}
	cutoff := time.Now().UTC().Add(-realtimeWindow)
	var count uint64
	if err := s.conn.QueryRow(ctx,
		"SELECT COUNT(DISTINCT visitor_id) FROM visits WHERE site_id = ? AND timestamp >= ?",
		siteUUID, cutoff).Scan(&count); err != nil {
		return 0, err
	}
	result := int(count)
	s.statsCache.Store(key, statsCacheEntry{data: result, expiresAt: time.Now().Add(10 * time.Second)})
	return result, nil
}

// GetRecentVisitCount returns the total visit count for a site in the realtime window.
func (s *Store) GetRecentVisitCount(ctx context.Context, siteID string) (int, error) {
	siteUUID, err := uuid.Parse(siteID)
	if err != nil {
		return 0, fmt.Errorf("parse site_id: %w", err)
	}
	cutoff := time.Now().UTC().Add(-realtimeWindow)
	var total uint64
	q := "SELECT (SELECT count() FROM visits WHERE site_id = ? AND timestamp >= ? AND " + pageviewPredicate + ") + (SELECT count() FROM bot_visits WHERE site_id = ? AND timestamp >= ?)"
	if err := s.conn.QueryRow(ctx, q, siteUUID, cutoff, siteUUID, cutoff).Scan(&total); err != nil {
		return 0, err
	}
	return int(total), nil
}

// validDimensionColumns is the allowlist of columns that can be used in dimension queries.
var validDimensionColumns = map[string]bool{
	"browser": true, "os": true, "device": true, "referrer": true, "bot_name": true, "country": true,
	"utm_source": true, "utm_medium": true, "utm_campaign": true, "utm_content": true, "utm_term": true,
}

// isValidDateExpr validates SQLite date expressions for time-bucketed queries.
// Expressions are built internally with timezone params validated by time.LoadLocation.
var dateExprPattern = regexp.MustCompile(`^(toDate\((timestamp|addSeconds\(timestamp, [0-9]+\)), '[A-Za-z0-9_/+\-]+'\)|formatDateTime\((timestamp|addSeconds\(timestamp, [0-9]+\)), '%[A-Za-z0-9% :\-]+', '[A-Za-z0-9_/+\-]+'\))$`)

var chartExprPattern = regexp.MustCompile(`^intDiv\(toInt64\(toUnixTimestamp\((timestamp|addSeconds\(timestamp, [0-9]+\))\)\) - \(-?[0-9]+\), [1-9][0-9]*\)$`)

func isValidDateExpr(expr string) bool {
	return dateExprPattern.MatchString(expr) || chartExprPattern.MatchString(expr)
}

// queryDimensionStats is a helper for browser/os/device/referrer dimension queries.
func (s *Store) queryDimensionStats(ctx context.Context, column string, siteUUID uuid.UUID, from, to time.Time, filters StatsFilters) ([]DimensionStat, error) {
	if !validDimensionColumns[column] {
		return nil, fmt.Errorf("invalid dimension column: %s", column)
	}
	filterClause, filterArgs := filters.BuildClause()
	args := append([]any{siteUUID, from, to}, filterArgs...)
	q := fmt.Sprintf(
		"SELECT %s as name, count() as cnt, COUNT(DISTINCT visitor_id) as visitors FROM visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ? AND "+pageviewPredicate+" AND %s != ''%s GROUP BY name ORDER BY cnt DESC LIMIT 10",
		column, column, filterClause,
	)
	rows, err := s.conn.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("%s stats: %w", column, err)
	}
	defer rows.Close()

	result := make([]DimensionStat, 0, 10)
	for rows.Next() {
		var d DimensionStat
		var cnt, visitors uint64
		if err := rows.Scan(&d.Name, &cnt, &visitors); err != nil {
			return nil, fmt.Errorf("scan %s: %w", column, err)
		}
		d.Count = int(cnt)
		d.Visitors = int(visitors)
		result = append(result, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// queryScreenSizeStats categorizes screen_size values into human-readable size categories.
// Uses SQLite to parse the width from "WIDTHxHEIGHT" and bucket into Phone/Tablet/Desktop/Large Screen.
func (s *Store) queryScreenSizeStats(ctx context.Context, siteUUID uuid.UUID, from, to time.Time, filters StatsFilters) ([]DimensionStat, error) {
	filterClause, filterArgs := filters.BuildClause()
	args := append([]any{siteUUID, from, to}, filterArgs...)
	q := fmt.Sprintf(
		`SELECT
			CASE WHEN CAST(screen_size AS INTEGER)<=640 THEN 'Phone' WHEN CAST(screen_size AS INTEGER)<=1024 THEN 'Tablet' WHEN CAST(screen_size AS INTEGER)<=1920 THEN 'Desktop' ELSE 'Large Screen' END as name,
			count() as cnt,
			COUNT(DISTINCT visitor_id) as visitors
		FROM visits
		WHERE site_id = ? AND timestamp >= ? AND timestamp < ?
		AND `+pageviewPredicate+` AND screen_size != ''%s
		GROUP BY name
		ORDER BY cnt DESC
		LIMIT 10`,
		filterClause,
	)
	rows, err := s.conn.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("screen size stats: %w", err)
	}
	defer rows.Close()

	var result []DimensionStat
	for rows.Next() {
		var d DimensionStat
		var cnt, visitors uint64
		if err := rows.Scan(&d.Name, &cnt, &visitors); err != nil {
			return nil, fmt.Errorf("scan screen size: %w", err)
		}
		d.Count = int(cnt)
		d.Visitors = int(visitors)
		result = append(result, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if result == nil {
		result = []DimensionStat{}
	}
	return result, nil
}

// timeQueryFunc is the signature shared by all time-series query methods.
type timeQueryFunc func(ctx context.Context, dateExpr string, siteUUID uuid.UUID, from, to time.Time, filters StatsFilters) ([]DailyView, error)

// queryTimeSeries dispatches a time-series query with the correct date expression
// and fills gaps in the result based on whether the period is hourly, monthly, or daily.
// tz is an IANA timezone name used in SQLite date bucketing functions.
func (s *Store) queryTimeSeries(ctx context.Context, fn timeQueryFunc, siteUUID uuid.UUID, from, to time.Time, hourly, monthly bool, filters StatsFilters, tz string, measured bool, dense ...bool) ([]DailyView, error) {
	if denseCharts(dense) {
		return s.queryChartSeries(ctx, fn, siteUUID, from, to, filters, measured)
	}
	var dateExpr string
	switch {
	case hourly:
		dateExpr = fmt.Sprintf("formatDateTime(timestamp, '%%Y-%%m-%%d %%H:00 %%z', '%s')", tz)
	case monthly:
		dateExpr = fmt.Sprintf("formatDateTime(timestamp, '%%Y-%%m', '%s')", tz)
	default:
		dateExpr = fmt.Sprintf("toDate(timestamp, '%s')", tz)
	}
	result, err := fn(ctx, dateExpr, siteUUID, from, to, filters)
	if err != nil {
		return nil, err
	}
	return fillVisitorSeries(from, to, result, hourly, monthly, measured, loadTimezone(tz)), nil
}

// queryTimeViews queries visit counts bucketed by time for visits table.
func (s *Store) queryTimeViews(ctx context.Context, dateExpr string, siteUUID uuid.UUID, from, to time.Time, filters StatsFilters) ([]DailyView, error) {
	if !isValidDateExpr(dateExpr) {
		return nil, fmt.Errorf("invalid date expression: %s", dateExpr)
	}
	filterClause, filterArgs := filters.BuildClause()
	args := append([]any{siteUUID, from, to}, filterArgs...)
	q := fmt.Sprintf(
		"SELECT toString(%s) as date, count() as views FROM visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ? AND "+pageviewPredicate+"%s GROUP BY date ORDER BY date",
		dateExpr, filterClause,
	)
	rows, err := s.conn.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("time views: %w", err)
	}
	defer rows.Close()

	var result []DailyView
	for rows.Next() {
		var dv DailyView
		var views uint64
		if err := rows.Scan(&dv.Date, &views); err != nil {
			return nil, fmt.Errorf("scan time views: %w", err)
		}
		dv.Views = int(views)
		result = append(result, dv)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if result == nil {
		result = []DailyView{}
	}
	return result, nil
}

// queryTimeUniqueVisitors queries unique visitor counts bucketed by time.
func (s *Store) queryTimeUniqueVisitors(ctx context.Context, dateExpr string, siteUUID uuid.UUID, from, to time.Time, filters StatsFilters) ([]DailyView, error) {
	if !isValidDateExpr(dateExpr) {
		return nil, fmt.Errorf("invalid date expression: %s", dateExpr)
	}
	filterClause, filterArgs := filters.BuildClause()
	args := append([]any{siteUUID, from, to}, filterArgs...)
	q := fmt.Sprintf(
		"SELECT toString(%s) as date, COUNT(DISTINCT visitor_id) as views FROM visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ? AND "+pageviewPredicate+"%s GROUP BY date ORDER BY date",
		dateExpr, filterClause,
	)
	rows, err := s.conn.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("time unique visitors: %w", err)
	}
	defer rows.Close()

	var result []DailyView
	for rows.Next() {
		var dv DailyView
		var views uint64
		if err := rows.Scan(&dv.Date, &views); err != nil {
			return nil, fmt.Errorf("scan time unique visitors: %w", err)
		}
		dv.Views = int(views)
		result = append(result, dv)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if result == nil {
		result = []DailyView{}
	}
	return result, nil
}

// queryTimeAvgDuration queries average duration bucketed by time.
func (s *Store) queryTimeAvgDuration(ctx context.Context, dateExpr string, siteUUID uuid.UUID, from, to time.Time, filters StatsFilters) ([]DailyView, error) {
	if !isValidDateExpr(dateExpr) {
		return nil, fmt.Errorf("invalid date expression: %s", dateExpr)
	}
	filterClause, filterArgs := filters.BuildClause()
	args := append([]any{siteUUID, from, to}, filterArgs...)
	q := visitSamples(sampleRange, "1=1"+filterClause) + fmt.Sprintf(
		"SELECT toString(%s) as date, CAST(avg(duration_sec) AS INTEGER) as views FROM visit_samples WHERE duration_sec > 0 AND record_kind != 'vitals' GROUP BY date ORDER BY date", dateExpr)
	rows, err := s.conn.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("time avg duration: %w", err)
	}
	defer rows.Close()

	var result []DailyView
	for rows.Next() {
		var dv DailyView
		var views uint32
		if err := rows.Scan(&dv.Date, &views); err != nil {
			return nil, fmt.Errorf("scan time avg duration: %w", err)
		}
		dv.Views = int(views)
		result = append(result, dv)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if result == nil {
		result = []DailyView{}
	}
	return result, nil
}

// queryTimeAvgScrollDepth queries average scroll depth bucketed by time.
func (s *Store) queryTimeAvgScrollDepth(ctx context.Context, dateExpr string, siteUUID uuid.UUID, from, to time.Time, filters StatsFilters) ([]DailyView, error) {
	if !isValidDateExpr(dateExpr) {
		return nil, fmt.Errorf("invalid date expression: %s", dateExpr)
	}
	filterClause, filterArgs := filters.BuildClause()
	args := append([]any{siteUUID, from, to}, filterArgs...)
	q := scrollSamples(sampleRange, "1=1"+filterClause) + fmt.Sprintf(
		"SELECT toString(%s) as date, CAST(avg(scroll_depth) AS INTEGER) as views FROM visit_samples WHERE page_id != '' OR scroll_depth > 0 GROUP BY date ORDER BY date", dateExpr)
	rows, err := s.conn.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("time avg scroll depth: %w", err)
	}
	defer rows.Close()

	var result []DailyView
	for rows.Next() {
		var dv DailyView
		var views uint32
		if err := rows.Scan(&dv.Date, &views); err != nil {
			return nil, fmt.Errorf("scan time avg scroll depth: %w", err)
		}
		dv.Views = int(views)
		result = append(result, dv)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if result == nil {
		result = []DailyView{}
	}
	return result, nil
}

// GetTopPages returns paginated top pages for a site within a time range, with optional filters.
// Uses a single query with count() OVER() to get both results and total count.
func (s *Store) GetTopPages(ctx context.Context, siteID string, from, to time.Time, limit, offset int, filters StatsFilters) ([]PageStat, int, error) {
	siteUUID, err := uuid.Parse(siteID)
	if err != nil {
		return nil, 0, fmt.Errorf("parse site_id: %w", err)
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}

	filterClause, filterArgs := filters.BuildClause()
	q := fmt.Sprintf(
		"SELECT path, views, total_paths FROM (SELECT path, count() as views, count() OVER () as total_paths FROM visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ? AND "+pageviewPredicate+"%s GROUP BY path ORDER BY views DESC) LIMIT %d OFFSET %d",
		filterClause, limit, offset)
	args := append([]any{siteUUID, from, to}, filterArgs...)
	rows, err := s.conn.Query(ctx, q, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("top pages: %w", err)
	}
	defer rows.Close()

	var pages []PageStat
	var total uint64
	for rows.Next() {
		var p PageStat
		var views, tp uint64
		if err := rows.Scan(&p.Path, &views, &tp); err != nil {
			return nil, 0, fmt.Errorf("scan top pages: %w", err)
		}
		p.Views = int(views)
		total = tp
		pages = append(pages, p)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if pages == nil {
		pages = []PageStat{}
	}
	return pages, int(total), nil
}

// GetPagePaths returns page paths matching a search query for autocomplete.
func (s *Store) GetPagePaths(ctx context.Context, siteID string, from, to time.Time, search string, limit int) ([]PageStat, error) {
	siteUUID, err := uuid.Parse(siteID)
	if err != nil {
		return nil, fmt.Errorf("parse site_id: %w", err)
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}

	var q string
	var args []any
	if search != "" {
		q = fmt.Sprintf("SELECT path, count() as views FROM visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ? AND "+pageviewPredicate+" AND path LIKE ? GROUP BY path ORDER BY views DESC LIMIT %d", limit)
		args = []any{siteUUID, from, to, "%" + search + "%"}
	} else {
		q = fmt.Sprintf("SELECT path, count() as views FROM visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ? AND "+pageviewPredicate+" GROUP BY path ORDER BY views DESC LIMIT %d", limit)
		args = []any{siteUUID, from, to}
	}

	rows, err := s.conn.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("page paths: %w", err)
	}
	defer rows.Close()

	var paths []PageStat
	for rows.Next() {
		var p PageStat
		var views uint64
		if err := rows.Scan(&p.Path, &views); err != nil {
			return nil, fmt.Errorf("scan page paths: %w", err)
		}
		p.Views = int(views)
		paths = append(paths, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if paths == nil {
		paths = []PageStat{}
	}
	return paths, nil
}

// validFilterColumns is the allowlist of columns that can be used in dimension value queries.
var validFilterColumns = map[string]bool{
	"browser": true, "os": true, "device": true, "referrer": true, "country": true,
	"utm_source": true, "utm_medium": true, "utm_campaign": true, "utm_content": true, "utm_term": true,
}

// GetDimensionValues returns distinct values for a dimension column with optional search.
func (s *Store) GetDimensionValues(ctx context.Context, siteID string, from, to time.Time, column, search string, limit int) ([]DimensionStat, error) {
	if !validFilterColumns[column] {
		return nil, fmt.Errorf("invalid dimension column: %s", column)
	}
	siteUUID, err := uuid.Parse(siteID)
	if err != nil {
		return nil, fmt.Errorf("parse site_id: %w", err)
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}

	var q string
	var args []any
	if search != "" {
		q = fmt.Sprintf("SELECT %s as name, count() as cnt FROM visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ? AND "+pageviewPredicate+" AND %s != '' AND %s LIKE ? GROUP BY name ORDER BY cnt DESC LIMIT %d", column, column, column, limit)
		args = []any{siteUUID, from, to, "%" + search + "%"}
	} else {
		q = fmt.Sprintf("SELECT %s as name, count() as cnt FROM visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ? AND "+pageviewPredicate+" AND %s != '' GROUP BY name ORDER BY cnt DESC LIMIT %d", column, column, limit)
		args = []any{siteUUID, from, to}
	}

	rows, err := s.conn.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("dimension values: %w", err)
	}
	defer rows.Close()

	var result []DimensionStat
	for rows.Next() {
		var d DimensionStat
		var cnt uint64
		if err := rows.Scan(&d.Name, &cnt); err != nil {
			return nil, fmt.Errorf("scan dimension values: %w", err)
		}
		d.Count = int(cnt)
		result = append(result, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if result == nil {
		result = []DimensionStat{}
	}
	return result, nil
}

// GetScreenSizeValues returns screen size category values with counts for the filter dropdown.
func (s *Store) GetScreenSizeValues(ctx context.Context, siteID string, from, to time.Time, search string, limit int) ([]DimensionStat, error) {
	siteUUID, err := uuid.Parse(siteID)
	if err != nil {
		return nil, fmt.Errorf("parse site_id: %w", err)
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}

	screenSizeExpr := "CASE WHEN CAST(screen_size AS INTEGER)<=640 THEN 'Phone' WHEN CAST(screen_size AS INTEGER)<=1024 THEN 'Tablet' WHEN CAST(screen_size AS INTEGER)<=1920 THEN 'Desktop' ELSE 'Large Screen' END"

	var q string
	var args []any
	if search != "" {
		q = fmt.Sprintf("SELECT %s as name, count() as cnt FROM visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ? AND "+pageviewPredicate+" AND screen_size != '' GROUP BY name HAVING name LIKE ? ORDER BY cnt DESC LIMIT %d", screenSizeExpr, limit)
		args = []any{siteUUID, from, to, "%" + search + "%"}
	} else {
		q = fmt.Sprintf("SELECT %s as name, count() as cnt FROM visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ? AND "+pageviewPredicate+" AND screen_size != '' GROUP BY name ORDER BY cnt DESC LIMIT %d", screenSizeExpr, limit)
		args = []any{siteUUID, from, to}
	}

	rows, err := s.conn.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("screen size values: %w", err)
	}
	defer rows.Close()

	var result []DimensionStat
	for rows.Next() {
		var d DimensionStat
		var cnt uint64
		if err := rows.Scan(&d.Name, &cnt); err != nil {
			return nil, fmt.Errorf("scan screen size values: %w", err)
		}
		d.Count = int(cnt)
		result = append(result, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if result == nil {
		result = []DimensionStat{}
	}
	return result, nil
}

// queryBotTimeViews queries bot visit counts bucketed by time.
func (s *Store) queryBotTimeViews(ctx context.Context, dateExpr string, siteUUID uuid.UUID, from, to time.Time) ([]DailyView, error) {
	if !isValidDateExpr(dateExpr) {
		return nil, fmt.Errorf("invalid date expression: %s", dateExpr)
	}
	q := fmt.Sprintf(
		"SELECT toString(%s) as date, count() as views FROM bot_visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ? GROUP BY date ORDER BY date",
		dateExpr,
	)
	rows, err := s.conn.Query(ctx, q, siteUUID, from, to)
	if err != nil {
		return nil, fmt.Errorf("bot time views: %w", err)
	}
	defer rows.Close()

	var result []DailyView
	for rows.Next() {
		var dv DailyView
		var views uint64
		if err := rows.Scan(&dv.Date, &views); err != nil {
			return nil, fmt.Errorf("scan bot time views: %w", err)
		}
		dv.Views = int(views)
		result = append(result, dv)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if result == nil {
		result = []DailyView{}
	}
	return result, nil
}

// fillHourlyGaps ensures all 24 hours are present, filling gaps with 0.
func fillHourlyGaps(from time.Time, sparse []DailyView) []DailyView {
	viewsByHour := make(map[string]int, len(sparse))
	for _, v := range sparse {
		viewsByHour[v.Date] = v.Views
	}
	result := make([]DailyView, 24)
	for i := 0; i < 24; i++ {
		hour := from.Add(time.Duration(i) * time.Hour)
		label := fmt.Sprintf("%02d:00", hour.Hour())
		result[i] = DailyView{Date: label, Views: viewsByHour[label]}
	}
	return result
}

// fillDailyGaps ensures every day from `from` to `to` (exclusive) is present.
func fillDailyGaps(from, to time.Time, sparse []DailyView) []DailyView {
	viewsByDate := make(map[string]int, len(sparse))
	for _, v := range sparse {
		viewsByDate[v.Date] = v.Views
	}
	days := int(to.Sub(from).Hours()/24) + 1
	if days < 1 {
		days = 1
	}
	result := make([]DailyView, 0, days)
	for d := from; d.Before(to); d = d.AddDate(0, 0, 1) {
		label := d.Format("2006-01-02")
		result = append(result, DailyView{Date: label, Views: viewsByDate[label]})
	}
	return result
}

// fillMonthlyGaps ensures every month from `from` to `to` is present.
func fillMonthlyGaps(from, to time.Time, sparse []DailyView) []DailyView {
	viewsByMonth := make(map[string]int, len(sparse))
	for _, v := range sparse {
		viewsByMonth[v.Date] = v.Views
	}
	result := make([]DailyView, 0)
	loc := from.Location()
	cur := time.Date(from.Year(), from.Month(), 1, 0, 0, 0, 0, loc)
	end := time.Date(to.Year(), to.Month(), 1, 0, 0, 0, 0, loc)
	for !cur.After(end) {
		label := cur.Format("2006-01")
		result = append(result, DailyView{Date: label, Views: viewsByMonth[label]})
		cur = cur.AddDate(0, 1, 0)
	}
	// Trim leading zero months, but always keep at least the last month
	// so new sites show the current month instead of 12 empty months.
	firstNonZero := -1
	for i, dv := range result {
		if dv.Views > 0 {
			firstNonZero = i
			break
		}
	}
	if firstNonZero > 0 {
		result = result[firstNonZero:]
	} else if firstNonZero < 0 && len(result) > 1 {
		// All zeros — keep only the last month
		result = result[len(result)-1:]
	}
	return result
}

package main

import (
	"testing"
	"time"
)

// newTestStore creates a minimal Store for unit tests (no SQLite connection).
func newTestStore(rateLimit int) *Store {
	return &Store{
		visitCh:         make(chan *Visit, writeQueueSize),
		botVisitCh:      make(chan *BotVisit, writeQueueSize),
		eventCh:         make(chan *Event, writeQueueSize),
		cacheTTL:        siteCacheTTL,
		siteRateLimit:   int64(rateLimit),
		stopRateLimiter: make(chan struct{}),
	}
}

// --- Event queue tests ---

func TestEnqueueEvent(t *testing.T) {
	s := newTestStore(0)
	s.EnqueueEvent(&Event{SiteID: "abc", EventName: "signup", PropKeys: []string{"plan"}, PropValues: []string{"pro"}})
	if len(s.eventCh) != 1 {
		t.Fatalf("expected 1 event in queue, got %d", len(s.eventCh))
	}
	e := <-s.eventCh
	if e.EventName != "signup" || e.PropKeys[0] != "plan" || e.PropValues[0] != "pro" {
		t.Errorf("event round-trip mismatch: %+v", e)
	}
}

func TestEnqueueEventCircuitBreakerOpen(t *testing.T) {
	s := newTestStore(0)
	s.cbFailures.Store(cbFailureThreshold)
	s.cbOpenedAt.Store(time.Now().Unix())
	s.EnqueueEvent(&Event{SiteID: "abc", EventName: "signup"})
	if len(s.eventCh) != 0 {
		t.Errorf("event should be dropped when circuit breaker is open, queue has %d", len(s.eventCh))
	}
}

// --- Site cache tests ---

func TestSiteCacheHitAndExpiry(t *testing.T) {
	s := newTestStore(0)

	s.CacheSite("site-1", "salt-1", "web")

	salt, _, ok := s.GetCachedSalt("site-1")
	if !ok || salt != "salt-1" {
		t.Errorf("expected cache hit with salt-1, got ok=%v salt=%q", ok, salt)
	}

	// Miss for unknown site
	_, _, ok = s.GetCachedSalt("nonexistent")
	if ok {
		t.Error("expected cache miss for nonexistent site")
	}
}

func TestSiteCacheInvalidate(t *testing.T) {
	s := newTestStore(0)

	s.CacheSite("site-2", "salt-2", "web")
	s.InvalidateSite("site-2")

	_, _, ok := s.GetCachedSalt("site-2")
	if ok {
		t.Error("expected cache miss after invalidation")
	}
}

func TestSiteCacheExpiry(t *testing.T) {
	s := &Store{
		cacheTTL: 1 * time.Millisecond, // ultra-short TTL
	}

	s.CacheSite("site-3", "salt-3", "web")
	time.Sleep(5 * time.Millisecond)

	_, _, ok := s.GetCachedSalt("site-3")
	if ok {
		t.Error("expected cache miss after TTL expiry")
	}
}

// --- Rate limiter tests ---

func TestAllowSiteWriteUnlimited(t *testing.T) {
	s := newTestStore(0)

	for i := 0; i < 100; i++ {
		if !s.AllowSiteWrite("site-1") {
			t.Fatalf("AllowSiteWrite should always return true when rate limit is 0 (iteration %d)", i)
		}
	}
}

func TestAllowSiteWriteWithLimit(t *testing.T) {
	s := newTestStore(5)

	for i := 0; i < 5; i++ {
		if !s.AllowSiteWrite("site-1") {
			t.Fatalf("AllowSiteWrite should allow first %d writes", 5)
		}
	}
	if s.AllowSiteWrite("site-1") {
		t.Error("AllowSiteWrite should deny writes beyond rate limit")
	}

	// Different site should have its own counter
	if !s.AllowSiteWrite("site-2") {
		t.Error("AllowSiteWrite should allow writes for a different site")
	}
}

// --- Write queue depth tests ---

func TestWriteQueueDepth(t *testing.T) {
	s := newTestStore(0)

	if d := s.WriteQueueDepth(); d != 0 {
		t.Errorf("expected empty queue depth 0, got %d", d)
	}

	s.visitCh <- &Visit{SiteID: "s1"}
	s.visitCh <- &Visit{SiteID: "s2"}
	s.botVisitCh <- &BotVisit{SiteID: "s3"}

	if d := s.WriteQueueDepth(); d != 3 {
		t.Errorf("expected queue depth 3, got %d", d)
	}
}

// --- Circuit breaker tests ---

func TestCircuitBreakerInitiallyClosed(t *testing.T) {
	s := newTestStore(0)

	if s.CircuitBreakerOpen() {
		t.Error("circuit breaker should be closed initially")
	}
}

func TestCircuitBreakerOpensAfterThreshold(t *testing.T) {
	s := newTestStore(0)

	// Record failures just below threshold
	for i := 0; i < cbFailureThreshold-1; i++ {
		s.cbRecordFailure()
	}
	if s.CircuitBreakerOpen() {
		t.Error("circuit breaker should still be closed below threshold")
	}

	// One more failure should open it
	s.cbRecordFailure()
	if !s.CircuitBreakerOpen() {
		t.Error("circuit breaker should be open after reaching threshold")
	}
}

func TestCircuitBreakerResetOnSuccess(t *testing.T) {
	s := newTestStore(0)

	for i := 0; i < cbFailureThreshold; i++ {
		s.cbRecordFailure()
	}
	if !s.CircuitBreakerOpen() {
		t.Fatal("precondition: circuit breaker should be open")
	}

	s.cbRecordSuccess()
	if s.CircuitBreakerOpen() {
		t.Error("circuit breaker should be closed after success")
	}
}

func TestCircuitBreakerHalfOpenAfterCooldown(t *testing.T) {
	s := newTestStore(0)

	for i := 0; i < cbFailureThreshold; i++ {
		s.cbRecordFailure()
	}
	if !s.CircuitBreakerOpen() {
		t.Fatal("precondition: circuit breaker should be open")
	}

	// Simulate cooldown elapsed by backdating cbOpenedAt
	s.cbOpenedAt.Store(time.Now().Unix() - int64(cbCooldown.Seconds()) - 1)

	if s.CircuitBreakerOpen() {
		t.Error("circuit breaker should be half-open after cooldown")
	}
}

func TestEnqueueDropsWhenCircuitOpen(t *testing.T) {
	s := newTestStore(0)

	// Open the circuit breaker
	for i := 0; i < cbFailureThreshold; i++ {
		s.cbRecordFailure()
	}

	s.EnqueueVisit(&Visit{SiteID: "s1"})
	s.EnqueueBotVisit(&BotVisit{SiteID: "s2"})

	if d := s.WriteQueueDepth(); d != 0 {
		t.Errorf("expected queue depth 0 when circuit open, got %d", d)
	}
}

func TestEnqueueWorksWhenCircuitClosed(t *testing.T) {
	s := newTestStore(0)

	s.EnqueueVisit(&Visit{SiteID: "s1"})
	s.EnqueueBotVisit(&BotVisit{SiteID: "s2"})

	if d := s.WriteQueueDepth(); d != 2 {
		t.Errorf("expected queue depth 2, got %d", d)
	}
}

// --- Shutdown drain tests ---

func TestCloseDrawnsQueuedItems(t *testing.T) {
	s := newTestStore(0)

	// Enqueue several items
	for i := 0; i < 5; i++ {
		s.visitCh <- &Visit{SiteID: "s1"}
		s.botVisitCh <- &BotVisit{SiteID: "s2"}
	}

	if d := s.WriteQueueDepth(); d != 10 {
		t.Fatalf("expected queue depth 10, got %d", d)
	}

	// Close should drain without hanging (no writer goroutine in test store,
	// but channels should be empty after a manual drain).
	// We can't call s.Close() on a test store without a writer, so just
	// verify the channels can be drained manually.
	drained := 0
	for {
		select {
		case <-s.visitCh:
			drained++
		case <-s.botVisitCh:
			drained++
		default:
			goto done
		}
	}
done:
	if drained != 10 {
		t.Errorf("expected to drain 10 items, got %d", drained)
	}
	if d := s.WriteQueueDepth(); d != 0 {
		t.Errorf("expected queue depth 0 after drain, got %d", d)
	}
}

// --- Stats cache tests ---

func TestStatsCacheKey(t *testing.T) {
	from := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2025, 1, 8, 0, 0, 0, 0, time.UTC)

	k1 := statsCacheKey("stats", "site-1", from, to, false, false)
	k2 := statsCacheKey("stats", "site-1", from, to, false, false)
	if k1 != k2 {
		t.Error("same inputs should produce same cache key")
	}

	k3 := statsCacheKey("stats", "site-2", from, to, false, false)
	if k1 == k3 {
		t.Error("different sites should produce different cache keys")
	}

	k4 := statsCacheKey("bot", "site-1", from, to, false, false)
	if k1 == k4 {
		t.Error("different prefixes should produce different cache keys")
	}

	k5 := statsCacheKey("stats", "site-1", from, to, true, false)
	if k1 == k5 {
		t.Error("different hourly flag should produce different cache keys")
	}
}

// --- Period parsing tests ---

func TestParsePeriod(t *testing.T) {
	tests := []struct {
		input   string
		period  string
		days    int
		hourly  bool
		monthly bool
	}{
		{"realtime", "realtime", 0, true, false},
		{"today", "today", 1, true, false},
		{"week", "week", 7, false, false},
		{"month", "month", 30, false, false},
		{"year", "year", 365, false, true},
		{"invalid", "week", 7, false, false},
		{"", "week", 7, false, false},
	}

	for _, tt := range tests {
		period, days, hourly, monthly := parsePeriod(tt.input)
		if period != tt.period || days != tt.days || hourly != tt.hourly || monthly != tt.monthly {
			t.Errorf("parsePeriod(%q) = (%q, %d, %v, %v), want (%q, %d, %v, %v)",
				tt.input, period, days, hourly, monthly, tt.period, tt.days, tt.hourly, tt.monthly)
		}
	}
}

func TestPeriodTimeRange(t *testing.T) {
	from, to := periodTimeRange(7, false, time.UTC)
	if to.Before(from) {
		t.Error("to should be after from")
	}
	diff := to.Sub(from)
	if diff < 7*24*time.Hour {
		t.Errorf("range should span at least 7 days, got %v", diff)
	}

	fromH, toH := periodTimeRange(1, true, time.UTC)
	if toH.Before(fromH) {
		t.Error("hourly: to should be after from")
	}
	diffH := toH.Sub(fromH)
	if diffH != 24*time.Hour {
		t.Errorf("hourly range should be 24h, got %v", diffH)
	}

	// Realtime: days=0, hourly=true → 5 minute window
	fromR, toR := periodTimeRange(0, true, time.UTC)
	if toR.Before(fromR) {
		t.Error("realtime: to should be after from")
	}
	diffR := toR.Sub(fromR)
	if diffR < 4*time.Minute || diffR > 6*time.Minute {
		t.Errorf("realtime range should be ~5 minutes, got %v", diffR)
	}
}

func TestParseCustomRange(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}

	from, to, hourly, monthly, err := parseCustomRange("2025-03-09", "2025-03-09", loc)
	if err != nil {
		t.Fatalf("same-day range: %v", err)
	}
	if from.Format("2006-01-02 15:04") != "2025-03-09 00:00" || to.Format("2006-01-02 15:04") != "2025-03-10 00:00" {
		t.Fatalf("same-day range = %s to %s", from, to)
	}
	if to.Sub(from) != 23*time.Hour || !hourly || monthly {
		t.Fatalf("same-day DST range = %v, hourly=%v, monthly=%v", to.Sub(from), hourly, monthly)
	}

	_, _, hourly, monthly, err = parseCustomRange("2025-01-01", "2025-04-02", loc)
	if err != nil || hourly || !monthly {
		t.Fatalf("long range = hourly %v, monthly %v, err %v", hourly, monthly, err)
	}

	if _, _, _, _, err = parseCustomRange("2025-04-02", "2025-04-01", loc); err == nil {
		t.Fatal("reversed range should fail")
	}
	if _, _, _, _, err = parseCustomRange("2025-01-01", "2026-01-02", loc); err == nil {
		t.Fatal("ranges over 365 calendar days should fail")
	}
	if _, _, _, _, err = parseCustomRange("2025-03-09T02:30", "2025-03-09T03:30", loc); err == nil {
		t.Fatal("nonexistent DST time should fail")
	}
}

func TestFillHourlyGaps(t *testing.T) {
	from := time.Date(2025, 3, 15, 0, 0, 0, 0, time.UTC)
	sparse := []DailyView{
		{Date: "03:00", Views: 10},
		{Date: "15:00", Views: 5},
	}

	result := fillHourlyGaps(from, sparse)
	if len(result) != 24 {
		t.Fatalf("expected 24 entries, got %d", len(result))
	}
	if result[3].Views != 10 {
		t.Errorf("hour 03:00 should have 10 views, got %d", result[3].Views)
	}
	if result[15].Views != 5 {
		t.Errorf("hour 15:00 should have 5 views, got %d", result[15].Views)
	}
	if result[0].Views != 0 {
		t.Errorf("hour 00:00 should have 0 views, got %d", result[0].Views)
	}
}

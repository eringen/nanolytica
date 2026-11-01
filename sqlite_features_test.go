package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/eringen/nanolytica/internal/sqlitedb"
	"github.com/google/uuid"
)

func TestSQLiteFeatureQueries(t *testing.T) {
	c, err := sqlitedb.Open(filepath.Join(t.TempDir(), "analytics.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx := context.Background()
	if err = c.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	s := NewStore(c, StoreConfig{})
	defer s.Close()
	site := uuid.NewString()
	from := time.Now().UTC().Truncate(time.Hour).Add(-48 * time.Hour)
	to := from.Add(48 * time.Hour)
	visits := []*Visit{}
	for i, path := range []string{"/", "/signup", "/paid"} {
		visits = append(visits, &Visit{SiteID: site, VisitorID: "one", SessionID: "session", Browser: "Firefox", OS: "Linux", Device: "Desktop", Path: path, ScreenSize: "1440x900", Timestamp: from.Add(time.Duration(i) * time.Minute)})
	}
	visits = append(visits, &Visit{SiteID: site, VisitorID: "two", SessionID: "second", Path: "/", Timestamp: from.Add(time.Hour)})
	if !s.sendVisitsBatch(visits) {
		t.Fatal("seed")
	}
	t.Run("journeys", func(t *testing.T) {
		v, err := s.GetJourneyData(ctx, site, from, to, "UTC")
		if err != nil || len(v.Transitions) != 2 || len(v.EntryPages) != 1 || v.EntryPages[0].Views != 2 {
			t.Fatal(v, err)
		}
	})
	t.Run("funnels", func(t *testing.T) {
		v, err := s.GetFunnelStats(ctx, site, []FunnelStep{{Path: "/"}, {Path: "/signup"}, {Path: "/paid"}}, from, to, "UTC")
		if err != nil || v[3] != 1 || v[1] != 1 {
			t.Fatal(v, err)
		}
	})
	t.Run("sessions", func(t *testing.T) {
		v, n, err := s.GetSessionList(ctx, site, from, to, 20, 0, "UTC")
		if err != nil || n != 2 || len(v) != 2 {
			t.Fatal(v, n, err)
		}
		events, err := s.GetSessionDetail(ctx, site, "session")
		if err != nil || len(events) != 3 {
			t.Fatal(events, err)
		}
	})
	t.Run("filters and breakdowns", func(t *testing.T) {
		v, err := s.GetStats(ctx, site, from, to, false, false, 10, StatsFilters{ScreenSize: "Desktop"}, "UTC", true)
		if err != nil || v.TotalViews != 3 {
			t.Fatal(v, err)
		}
		page, err := s.GetPageBreakdown(ctx, site, "/", from, to)
		if err != nil || page.TotalViews != 2 {
			t.Fatal(page, err)
		}
		if _, err = s.GetDimensionValues(ctx, site, from, to, "browser", "", 10); err != nil {
			t.Fatal(err)
		}
		if _, err = s.GetScreenSizeValues(ctx, site, from, to, "Desk", 10); err != nil {
			t.Fatal(err)
		}
		if _, _, err = s.GetTopPages(ctx, site, from, to, 10, 0, StatsFilters{}); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("retention cleanup", func(t *testing.T) {
		if err := cleanupAnalytics(ctx, c, from.Add(30*time.Second)); err != nil {
			t.Fatal(err)
		}
		var n int
		if err = c.QueryRow(ctx, "SELECT count(*) FROM visits WHERE site_id=?", site).Scan(&n); err != nil || n != 3 {
			t.Fatal(n, err)
		}
	})
}

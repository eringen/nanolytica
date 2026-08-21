package main

import (
	"context"
	"path/filepath"

	"testing"
	"time"

	"github.com/eringen/nanolytica/internal/sqlitedb"
	"github.com/google/uuid"
)

// Every run owns a fresh database. Never use the application's configured database.
func TestSQLiteAnalyticsIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	conn, err := sqlitedb.Open(filepath.Join(t.TempDir(), "analytics.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err = conn.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	s := NewStore(conn, StoreConfig{})
	defer s.Close()
	site := uuid.NewString()
	other := uuid.NewString()
	from := time.Now().UTC().Truncate(24 * time.Hour).Add(-48 * time.Hour)
	to := from.Add(72 * time.Hour)
	visits := []*Visit{
		{SiteID: site, VisitorID: "a", SessionID: "a-day", Path: "/buy", Browser: "Firefox", ScreenSize: "1280x720", Timestamp: from.Add(time.Hour)},
		{SiteID: site, VisitorID: "a", SessionID: "a-day", Path: "/buy", Browser: "Firefox", DurationSec: 10, LCP: 2000, CLS: 0, CLSPresent: true, Timestamp: from.Add(time.Hour + 10*time.Second)},
		{SiteID: site, VisitorID: "b", SessionID: "b-day", Path: "/other", Browser: "Chrome", Timestamp: from.Add(2 * time.Hour)},
		{SiteID: site, VisitorID: "b", SessionID: "b-day", Path: "/other", Browser: "Chrome", DurationSec: 10, INP: 100, Timestamp: from.Add(2*time.Hour + 10*time.Second)},
		{SiteID: other, VisitorID: "a", SessionID: "a-day", Path: "/buy", Timestamp: from.Add(time.Hour)},
	}
	if !s.sendVisitsBatch(visits) {
		t.Fatal("insert visits")
	}
	t.Run("adaptive chart detail", func(t *testing.T) {
		id := uuid.NewString()
		a := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
		b := a.Add(300 * time.Second)
		previous := a.Add(-300 * time.Second)
		if !s.sendVisitsBatch([]*Visit{
			{SiteID: id, VisitorID: "one", Browser: "Firefox", PageID: "page", Timestamp: a},
			{SiteID: id, VisitorID: "one", Browser: "Firefox", PageID: "page", RecordKind: "engagement", DurationSec: 10, ScrollDepth: 50, SampleSeq: 1, Timestamp: a},
			{SiteID: id, VisitorID: "one", Browser: "Firefox", PageID: "page", RecordKind: "engagement", DurationSec: 30, ScrollDepth: 0, SampleSeq: 2, Timestamp: a},
			{SiteID: id, VisitorID: "one", Browser: "Firefox", Timestamp: a.Add(2 * time.Second)},
			{SiteID: id, VisitorID: "two", Browser: "Firefox", Timestamp: a.Add(3 * time.Second)},
			{SiteID: id, VisitorID: "three", Browser: "Firefox", Timestamp: b.Add(-time.Second)},
			{SiteID: id, VisitorID: "excluded", Browser: "Chrome", Timestamp: a},
			{SiteID: id, VisitorID: "boundary", Browser: "Firefox", Timestamp: b},
			{SiteID: id, VisitorID: "previous", Browser: "Firefox", Timestamp: previous.Add(3 * time.Second)},
		}) {
			t.Fatal("insert dense chart fixtures")
		}
		filters := StatsFilters{Browser: "Firefox"}
		result, err := s.getTrend(ctx, id, a, b, "visitors", filters, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(result) != 4 || len(result[0].Data) != 100 || *result[0].Data[0].Y != 2 || *result[0].Data[1].Y != 1 || *result[0].Data[99].Y != 1 || *result[1].Data[0].Y != 1 {
			t.Fatalf("dense counts: %+v", result)
		}
		if *result[2].Data[0].Y != 30 || result[2].Data[1].Y != nil || *result[3].Data[0].Y != 0 {
			t.Fatal("measured samples, zero, or gaps changed")
		}
		zoom, err := s.getTrend(ctx, id, a.Add(3*time.Second), a.Add(9*time.Second), "visitors", filters, 300*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if len(zoom[0].Data) != 6 || *zoom[0].Data[0].Y != 1 || *zoom[4].Data[0].Y != 1 {
			t.Fatalf("zoom/comparison alignment: %+v", zoom)
		}
		full, err := s.GetStats(ctx, id, a, b, true, false, 10, filters, "UTC", true)
		if err != nil || len(full.DailyViews) != 100 || full.ChartRange == "" {
			t.Fatalf("dense dashboard: %v %v", full, err)
		}
		legacy, err := s.GetStats(ctx, id, a, b, true, false, 10, filters, "UTC")
		if err != nil || len(legacy.DailyViews) > 2 || legacy.ChartRange != "" {
			t.Fatalf("calendar cache changed: %v %v", legacy, err)
		}
		compared, err := s.GetVisitorComparison(ctx, id, a, b, true, false, filters, "UTC", true)
		if err != nil || len(compared.DailyViews) != 100 || compared.DailyViews[1].Views != 1 {
			t.Fatalf("dense comparison: %v %v", compared, err)
		}
		if !s.sendBotVisitsBatch([]*BotVisit{{SiteID: id, BotName: "TestBot", Timestamp: a}, {SiteID: id, BotName: "TestBot", Timestamp: b.Add(-time.Second)}}) {
			t.Fatal("insert bots")
		}
		bots, err := s.GetBotStats(ctx, id, a, b, true, false, 10, "UTC", true)
		if err != nil || len(bots.DailyVisits) != 100 || bots.DailyVisits[0].Views != 1 || bots.DailyVisits[99].Views != 1 {
			t.Fatalf("dense bots: %v %v", bots, err)
		}
	})
	t.Run("report timing", func(t *testing.T) {
		reportSite := uuid.NewString()
		at := from.Add(23 * time.Hour)
		if !s.sendVisitsBatch([]*Visit{
			{SiteID: reportSite, Path: "/", Browser: "Firefox", Timestamp: at},
			{SiteID: reportSite, Path: "/", Browser: "Firefox", Timestamp: at.Add(time.Minute)},
			{SiteID: reportSite, Path: "/", Browser: "Firefox", Timestamp: at.Add(24 * time.Hour)},
			{SiteID: reportSite, Path: "/", Browser: "Chrome", Timestamp: from},
			{SiteID: reportSite, Path: "/", Browser: "Firefox", DurationSec: 30, Timestamp: at},
			{SiteID: reportSite, Path: "/", Browser: "Firefox", RecordKind: "vitals", Timestamp: at},
			{SiteID: reportSite, Path: "/", Browser: "Firefox", Timestamp: to},
			{SiteID: reportSite, Path: "/", Browser: "Firefox", Timestamp: from.Add(-time.Second)},
		}) {
			t.Fatal("insert timing visits")
		}
		got, err := s.GetReportTiming(ctx, reportSite, from, to, StatsFilters{Browser: "Firefox"}, "Europe/Istanbul")
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Hours) != 1 || got.Hours[0].Date != "02:00–03:00" || got.Hours[0].Views != 3 {
			t.Fatalf("hour totals: %+v", got)
		}
		day := from.Add(24 * time.Hour)
		if len(got.Dates) != 2 || got.Dates[0].Date != day.Format("2006-01-02") || got.Dates[0].Views != 2 || got.Weekdays[0].Date != day.Weekday().String() {
			t.Fatalf("local dates: %+v", got)
		}
		if got.GridViews[int(day.Weekday())][2] != 2 || got.GridCoverage[int(day.Weekday())][2] != 1 {
			t.Fatalf("timing grid: %+v", got)
		}
		utc, err := s.GetReportTiming(ctx, reportSite, from, to, StatsFilters{}, "UTC")
		if err != nil || len(utc.Hours) != 2 || utc.Hours[0].Date != "23:00–00:00" || utc.Dates[0].Views != 3 {
			t.Fatalf("timezone/filter cache isolation: %+v, %v", utc, err)
		}
	})
	t.Run("comparison chart", func(t *testing.T) {
		id := uuid.NewString()
		loc := loadTimezone("America/New_York")
		start := time.Date(2026, 3, 8, 0, 0, 0, 0, loc)
		end := start.AddDate(0, 0, 1)
		previous := start.Add(-end.Sub(start))
		at := previous.Add(2 * time.Hour)
		if !s.sendVisitsBatch([]*Visit{
			{SiteID: id, VisitorID: "a", Browser: "Firefox", PageID: "a", RecordKind: "pageview", Timestamp: at},
			{SiteID: id, VisitorID: "a", Browser: "Firefox", PageID: "a", RecordKind: "engagement", DurationSec: 20, ScrollDepth: 40, SampleSeq: 1, Timestamp: at},
			{SiteID: id, VisitorID: "a", Browser: "Firefox", PageID: "a", RecordKind: "engagement", DurationSec: 30, ScrollDepth: 0, SampleSeq: 2, Timestamp: at},
			{SiteID: id, VisitorID: "b", Browser: "Chrome", Timestamp: at},
			{SiteID: id, VisitorID: "c", Browser: "Firefox", Timestamp: start},
			{SiteID: id, VisitorID: "d", Browser: "Firefox", Timestamp: previous.Add(-time.Second)},
		}) {
			t.Fatal("insert comparison")
		}
		got, err := s.GetVisitorComparison(ctx, id, start, end, true, false, StatsFilters{Browser: "Firefox"}, "America/New_York")
		if err != nil {
			t.Fatal(err)
		}
		if len(got.DailyViews) != 23 || got.DailyViews[2].Views != 1 || got.DailyViews[2].Date != "2026-03-08 03:00 -0400" {
			t.Fatalf("shifted DST buckets: %+v", got.DailyViews)
		}
		if got.DailyUniqueVisitors[2].Views != 1 || got.DailyAvgDuration[2].Views != 30 || got.DailyAvgDuration[2].Missing || !got.DailyAvgDuration[0].Missing || got.DailyAvgScrollDepth[2].Missing || got.DailyAvgScrollDepth[2].Views != 0 {
			t.Fatalf("comparison measurements: %+v", got)
		}
		total := 0
		for _, point := range got.DailyViews {
			total += point.Views
		}
		if total != 1 {
			t.Fatalf("comparison interval total: %d", total)
		}
		unfiltered, err := s.GetVisitorComparison(ctx, id, start, end, true, false, StatsFilters{}, "America/New_York")
		if err != nil || unfiltered.DailyViews[2].Views != 2 {
			t.Fatalf("cache filter isolation: %+v %v", unfiltered, err)
		}
	})
	value := 12.0
	if !s.sendEventsBatch([]*Event{{SiteID: site, VisitorID: "a", EventName: "purchase", Value: &value, Timestamp: from.Add(3 * time.Hour)}, {SiteID: site, VisitorID: "b", EventName: "purchase", Value: &value, Timestamp: from.Add(3 * time.Hour)}, {SiteID: other, VisitorID: "a", EventName: "purchase", Value: &value, Timestamp: from.Add(3 * time.Hour)}}) {
		t.Fatal("insert events")
	}
	t.Run("visitor coverage", func(t *testing.T) {
		id := uuid.NewString()
		stamp := from.Add(time.Hour)
		rows := []*Visit{
			{SiteID: id, VisitorID: "a", Path: "/", Browser: "Firefox", Country: "Germany", Referrer: "Direct", PageID: "a", RecordKind: "pageview", Timestamp: stamp},
			{SiteID: id, VisitorID: "b", Path: "/", Browser: "Firefox", PageID: "b", RecordKind: "pageview", Timestamp: stamp},
			{SiteID: id, VisitorID: "c", Path: "/", Browser: "Chrome", Country: "Germany", Referrer: "Direct", Timestamp: stamp},
			{SiteID: id, VisitorID: "a", Path: "/", Browser: "Firefox", Country: "Germany", PageID: "a", RecordKind: "engagement", DurationSec: 10, SampleSeq: 1, Timestamp: stamp},
			{SiteID: id, VisitorID: "a", Path: "/", Browser: "Firefox", Country: "Germany", PageID: "a", RecordKind: "engagement", DurationSec: 20, SampleSeq: 2, Timestamp: stamp},
			{SiteID: id, VisitorID: "b", Path: "/", Browser: "Firefox", PageID: "b", RecordKind: "vitals", LCP: 200, Timestamp: stamp},
			{SiteID: id, VisitorID: "d", Path: "/", Country: "Germany", Timestamp: to},
		}
		if !s.sendVisitsBatch(rows) {
			t.Fatal("insert coverage")
		}
		stats, err := s.GetStats(ctx, id, from, to, false, false, 10, StatsFilters{}, "UTC")
		if err != nil {
			t.Fatal(err)
		}
		c := stats.Coverage
		if stats.TotalViews != 3 || c.KnownCountryViews != 2 || c.UnknownSourceViews != 1 || c.IdentifiedViews != 2 || c.IdentifiedPages != 2 || c.EngagedPages != 1 || c.DurationSamples != 1 || stats.AvgDuration != 20 || stats.ScrollSamples != 2 {
			t.Fatalf("coverage: %+v, stats: %+v", c, stats)
		}
		filtered, err := s.GetStats(ctx, id, from, to, false, false, 10, StatsFilters{Browser: "Chrome"}, "UTC")
		if err != nil {
			t.Fatal(err)
		}
		if filtered.TotalViews != 1 || filtered.Coverage.KnownCountryViews != 1 || filtered.Coverage.IdentifiedPages != 0 || filtered.DurationSamples != 0 {
			t.Fatalf("filtered: %+v", filtered)
		}
		count, err := s.pageviewTotal(ctx, id, from, to, StatsFilters{Browser: "Firefox"})
		if err != nil || count != 2 {
			t.Fatalf("page denominator: %d, %v", count, err)
		}
	})
	t.Run("goals", func(t *testing.T) {
		page, err := s.GetGoalStats(ctx, site, &GoalDefinition{Kind: GoalKindPageview, Config: `{"path":"/buy","match_op":"eq"}`}, from, to, StatsFilters{})
		if err != nil {
			t.Fatal(err)
		}
		if page.Completions != 1 {
			t.Fatalf("page goal: %+v", page)
		}
		event, err := s.GetGoalStats(ctx, site, &GoalDefinition{Kind: GoalKindEvent, Config: `{"event_name":"purchase"}`}, from, to, StatsFilters{Browser: "Firefox"})
		if err != nil {
			t.Fatal(err)
		}
		if event.Completions != 1 || event.ConversionRate != 100 || event.RevenueTotal == nil || *event.RevenueTotal != 12 {
			t.Fatalf("event goal: %+v", event)
		}
	})
	t.Run("vitals", func(t *testing.T) {
		v, err := s.GetWebVitalsStats(ctx, site, from, to, StatsFilters{})
		if err != nil {
			t.Fatal(err)
		}
		if v.LCP.Avg != 2000 || v.LCP.Count != 1 || v.INP.Avg != 100 || v.CLS.Count != 1 || v.CLS.Avg != 0 || v.FCP.Count != 0 {
			t.Fatalf("vitals: %+v", v)
		}
	})
	t.Run("screen search", func(t *testing.T) {
		for _, search := range []string{"", "Desk"} {
			rows, err := s.GetScreenSizeValues(ctx, site, from, to, search, 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != 1 {
				t.Fatalf("rows: %+v", rows)
			}
		}
	})
	t.Run("daily activity", func(t *testing.T) {
		rows, total, err := s.GetSessionList(ctx, site, from, to, 10, 0, "UTC")
		if err != nil {
			t.Fatal(err)
		}
		if total != 2 {
			t.Fatalf("sessions: %d", total)
		}
		for _, r := range rows {
			if r.PageCount != 1 || len(r.Paths) != 1 {
				t.Fatalf("session: %+v", r)
			}
		}
	})
	t.Run("retention", func(t *testing.T) {
		// Existing visitors must not be reclassified as new in a later window.
		if !s.sendVisitsBatch([]*Visit{{SiteID: site, VisitorID: "a", SessionID: "a-next", Path: "/buy", Timestamp: from.Add(25 * time.Hour)}}) {
			t.Fatal("insert return")
		}
		cohorts, err := s.GetRetentionCohorts(ctx, site, from.Add(24*time.Hour), to, "week", "Europe/Istanbul")
		if err != nil {
			t.Fatal(err)
		}
		if len(cohorts.Cohorts) != 0 {
			t.Fatalf("returning user treated as new: %+v", cohorts)
		}
		if _, err := s.GetRetentionCohorts(ctx, site, from, to, "month", "Europe/Istanbul"); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("cumulative samples", func(t *testing.T) {
		id := uuid.NewString()
		pageID := uuid.NewString()
		stamp := from.Add(time.Hour)
		sample := func(seq uint32, duration int) *Visit {
			return &Visit{SiteID: id, VisitorID: "browser", Path: "/sample", Timestamp: stamp, PageID: pageID, SampleSeq: seq, RecordKind: "engagement", DurationSec: duration, ScrollDepth: 80, UTMCampaign: "launch"}
		}
		rows := []*Visit{
			{SiteID: id, VisitorID: "legacy", Path: "/sample", Timestamp: stamp, UTMCampaign: "launch"},
			{SiteID: id, VisitorID: "legacy", Path: "/sample", Timestamp: stamp, DurationSec: 10, UTMCampaign: "launch"},
			{SiteID: id, VisitorID: "browser", Path: "/sample", Timestamp: stamp, UTMCampaign: "launch"},
			sample(1, 10), sample(3, 30), sample(2, 20), sample(3, 30),
			{SiteID: id, VisitorID: "browser", Path: "/sample", Timestamp: stamp, PageID: uuid.NewString(), SampleSeq: 1, RecordKind: "engagement", DurationSec: 40, UTMCampaign: "launch"},
			{SiteID: id, VisitorID: "browser", Path: "/sample", Timestamp: stamp, PageID: pageID, SampleSeq: 1, RecordKind: "vitals", FCP: 100, INP: 900, CLS: 100, CLSPresent: true, UTMCampaign: "launch"},
			{SiteID: id, VisitorID: "browser", Path: "/sample", Timestamp: stamp, PageID: pageID, SampleSeq: 2, RecordKind: "vitals", FCP: 200, INP: 100, CLSPresent: true, UTMCampaign: "launch"},
			{SiteID: other, VisitorID: "browser", Path: "/sample", Timestamp: stamp, PageID: pageID, SampleSeq: 999, RecordKind: "engagement", DurationSec: 999, UTMCampaign: "launch"},
		}
		for _, row := range rows {
			row.SessionID = "sample-day"
			row.ReceivedAt = row.Timestamp.Add(time.Duration(row.DurationSec) * time.Second)
		}
		if !s.sendVisitsBatch(rows) {
			t.Fatal("insert cumulative samples")
		}
		filter := StatsFilters{UTMCampaign: "launch"}
		headline, err := s.GetHeadlineStats(ctx, id, from, to, filter)
		if err != nil {
			t.Fatal(err)
		}
		if headline.TotalViews != 2 || headline.AvgDuration != 26 {
			t.Fatalf("headline samples: %+v", headline)
		}
		stats, err := s.GetStats(ctx, id, from, to, false, false, 10, filter, "UTC")
		if err != nil {
			t.Fatal(err)
		}
		if stats.TotalViews != 2 || stats.AvgDuration != 26 || len(stats.DailyAvgDuration) != 3 || stats.DailyAvgDuration[0].Views != 26 {
			t.Fatalf("stats samples: %+v", stats)
		}
		page, err := s.GetPageBreakdown(ctx, id, "/sample", from, to)
		if err != nil {
			t.Fatal(err)
		}
		if page.AvgDuration != 26 {
			t.Fatalf("page duration: %+v", page)
		}
		vitals, err := s.GetWebVitalsStats(ctx, id, from, to, filter)
		if err != nil {
			t.Fatal(err)
		}
		if vitals.FCP.Count != 1 || vitals.FCP.Avg != 200 || vitals.INP.Avg != 100 || vitals.CLS.Count != 1 || vitals.CLS.Avg != 0 {
			t.Fatalf("latest vitals: %+v", vitals)
		}
		sessions, count, err := s.GetSessionList(ctx, id, from, to, 10, 0, "UTC")
		if err != nil || count != 1 || len(sessions) != 1 || sessions[0].Duration != 40 || sessions[0].PageCount != 2 {
			t.Fatalf("sample sessions: %+v %d %v", sessions, count, err)
		}
		details, err := s.GetSessionDetail(ctx, id, "sample-day")
		if err != nil || len(details) != 5 {
			t.Fatalf("sample timeline: %+v %v", details, err)
		}
		if err := conn.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("one scroll depth per page", func(t *testing.T) {
		id := uuid.NewString()
		stamp := from.Add(time.Hour)
		pageA, pageB, pageC := uuid.NewString(), uuid.NewString(), uuid.NewString()
		row := func(page string, seq uint32, depth int, kind string) *Visit {
			duration := 0
			if kind == "engagement" {
				duration = 10
			}
			return &Visit{SiteID: id, VisitorID: "browser", Path: "/article", Timestamp: stamp, PageID: page, SampleSeq: seq, RecordKind: kind, DurationSec: duration, ScrollDepth: depth, UTMCampaign: "launch"}
		}
		rows := []*Visit{
			row(pageA, 1, 10, "pageview"), row(pageA, 2, 100, "engagement"),
			row(pageA, 3, 40, "engagement"), row(pageA, 2, 100, "engagement"), row(pageA, 3, 40, "engagement"),
			row(pageB, 1, 20, "pageview"),                                  // Lost final beacon; keep its initial fraction.
			row(pageC, 1, 100, "pageview"), row(pageC, 2, 0, "engagement"), // Zero is a valid modern depth.
		}
		foreign := row(pageA, 99, 99, "engagement")
		foreign.SiteID = other
		rows = append(rows, foreign)
		if !s.sendVisitsBatch(rows) {
			t.Fatal("insert scroll samples")
		}
		filter := StatsFilters{UTMCampaign: "launch"}
		headline, err := s.GetHeadlineStats(ctx, id, from, to, filter)
		if err != nil || headline.TotalViews != 3 || headline.AvgScrollDepth != 20 {
			t.Fatalf("headline scroll: %+v %v", headline, err)
		}
		stats, err := s.GetStats(ctx, id, from, to, false, false, 10, filter, "UTC")
		if err != nil || stats.AvgScrollDepth != 20 || stats.DailyAvgScrollDepth[0].Views != 20 {
			t.Fatalf("daily scroll: %+v %v", stats, err)
		}
		page, err := s.GetPageBreakdown(ctx, id, "/article", from, to)
		if err != nil || page.AvgScrollDepth != 20 {
			t.Fatalf("page scroll: %+v %v", page, err)
		}
	})

}

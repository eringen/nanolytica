package main

import (
	"bytes"
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/eringen/nanolytica/templates"
)

func TestVisitorShares(t *testing.T) {
	rows := visitorShareRows([]templates.DimensionStatViewModel{{Name: "Direct", Count: 20, Visitors: 5}}, 100, 10)
	if len(rows) != 3 || rows[0].Share != "20.0%" || rows[1].Count != 70 || rows[2].Count != 10 || !rows[2].Aggregate {
		t.Fatalf("shares: %+v", rows)
	}
	if templates.ViewsPerVisitor(100, 0) != "—" || templates.TrafficShare(0, 0) != "—" {
		t.Fatal("undefined denominators must stay unavailable")
	}
	if templates.MetricChangeClass(2, 1) != "stat-delta up" || templates.MetricChangeClass(1, 2) != "stat-delta down" || templates.MetricChangeClass(1, 1) != "stat-delta neutral" {
		t.Fatal("comparison direction classes")
	}
	if templates.MetricChange(10, 0, "") != "+10 · no non-zero baseline" || templates.MetricChange(30, 40, " pp") != "-10 pp · -25.0%" {
		t.Fatal("comparison definitions")
	}
}

func TestTimingCoverage(t *testing.T) {
	loc := loadTimezone("America/New_York")
	for _, tc := range []struct {
		month    time.Month
		day      int
		hours    float64
		repeated float64
	}{
		{time.March, 8, 23, 1}, {time.November, 1, 25, 2},
	} {
		from := time.Date(2026, tc.month, tc.day, 0, 0, 0, 0, loc)
		hours, days := timingCoverage(from, from.AddDate(0, 0, 1), loc)
		total := 0.0
		for _, n := range hours {
			total += n
		}
		if math.Abs(total-tc.hours) > 0.001 || math.Abs(hours["01:00–02:00"]-tc.repeated) > 0.001 || days["Sunday"] != 1 {
			t.Fatalf("DST: %v %v", hours, days)
		}
	}
	from := time.Date(2026, 9, 1, 12, 30, 0, 0, time.UTC)
	hours, days := timingCoverage(from, from.Add(30*time.Minute), time.UTC)
	if math.Abs(hours["12:00–13:00"]-0.5) > 0.001 || math.Abs(days["Tuesday"]-1.0/48) > 0.001 {
		t.Fatalf("partial: %v %v", hours, days)
	}
	counts := map[string]int{"Monday": 20, "Tuesday": 15}
	averages := rankTimingAverages(counts, map[string]float64{"Monday": 4, "Tuesday": 2})
	if averages[0].Name != "Tuesday" || averages[0].Average != 7.5 {
		t.Fatalf("normalized: %+v", averages)
	}
}

func TestVisitorEmptyMeasurements(t *testing.T) {
	vm := &templates.StatsViewModel{Previous: &templates.StatsViewModel{}, Coverage: &templates.VisitorCoverageViewModel{}}
	var html bytes.Buffer
	if err := templates.StatsFragment(vm, 0, 7, false, false, false, "web").Render(context.Background(), &html); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"Views per visitor", "no non-zero baseline", "no measured samples", "Timing unavailable", "Engagement update received", "—"} {
		if !strings.Contains(html.String(), text) {
			t.Fatalf("missing %q", text)
		}
	}
}

func TestVisitorChartBuckets(t *testing.T) {
	loc := loadTimezone("America/New_York")
	for _, tc := range []struct {
		month      time.Month
		day, count int
	}{{time.March, 8, 23}, {time.November, 1, 25}} {
		from := time.Date(2026, tc.month, tc.day, 0, 0, 0, 0, loc)
		points := fillVisitorSeries(from, from.AddDate(0, 0, 1), nil, true, false, false, loc)
		labels := map[string]bool{}
		for _, point := range points {
			labels[point.Date] = true
		}
		if len(points) != tc.count || len(labels) != tc.count {
			t.Fatalf("DST buckets: %+v", points)
		}
		grid := timingGridCoverage(from, from.AddDate(0, 0, 1), loc)
		if tc.count == 25 && grid[0][1] != 2 {
			t.Fatalf("repeated hour coverage: %v", grid[0])
		}
		if tc.count == 23 && grid[0][2] != 0 {
			t.Fatalf("missing hour coverage: %v", grid[0])
		}
	}
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	points := fillVisitorSeries(from, from.AddDate(0, 3, 0), []DailyView{{Date: "2026-02", Views: 0}}, false, true, true, time.UTC)
	if len(points) != 3 || !points[0].Missing || points[1].Missing || !points[2].Missing {
		t.Fatalf("zero vs missing: %+v", points)
	}
	points = fillVisitorSeries(from.Add(12*time.Hour), from.Add(36*time.Hour), nil, false, false, false, time.UTC)
	if len(points) != 2 {
		t.Fatalf("partial calendar days: %+v", points)
	}
	maskFutureVisitorBuckets(points, from.Add(18*time.Hour), false, false, time.UTC)
	if points[0].Missing || !points[1].Missing {
		t.Fatalf("future bucket: %+v", points)
	}
	averages := rankTimingAverages(nil, map[string]float64{"Monday": 2})
	if len(averages) != 1 || averages[0].Average != 0 {
		t.Fatalf("covered zero: %+v", averages)
	}
}

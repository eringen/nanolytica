package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Shift previous observations forward by the interval's elapsed duration.
func (s *Store) GetVisitorComparison(ctx context.Context, siteID string, from, to time.Time, hourly, monthly bool, filters StatsFilters, tz string, dense ...bool) (*Stats, error) {
	key := statsCacheKey("visitor-comparison", siteID, from, to, hourly, monthly) + fmt.Sprintf("|tz=%s|dense=%t", tz, denseCharts(dense)) + filters.CacheKey()
	if v, ok := s.statsCache.Load(key); ok {
		if entry, ok := v.(statsCacheEntry); ok && time.Now().Before(entry.expiresAt) {
			return entry.data.(*Stats), nil
		}
	}
	id, err := uuid.Parse(siteID)
	if err != nil {
		return nil, err
	}
	duration := to.Sub(from)
	if duration <= 0 {
		return nil, fmt.Errorf("invalid comparison interval")
	}
	result := &Stats{}
	var wg sync.WaitGroup
	errors := make(chan error, 4)
	for _, item := range []struct {
		fn       timeQueryFunc
		target   *[]DailyView
		measured bool
	}{
		{s.queryTimeViews, &result.DailyViews, false},
		{s.queryTimeUniqueVisitors, &result.DailyUniqueVisitors, false},
		{s.queryTimeAvgDuration, &result.DailyAvgDuration, true},
		{s.queryTimeAvgScrollDepth, &result.DailyAvgScrollDepth, true},
	} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			shifted := func(ctx context.Context, expr string, id uuid.UUID, start, end time.Time, f StatsFilters) ([]DailyView, error) {
				expr = strings.Replace(expr, "timestamp", fmt.Sprintf("addSeconds(timestamp, %d)", int64(duration/time.Second)), 1)
				return item.fn(ctx, expr, id, start.Add(-duration), end.Add(-duration), f)
			}
			points, err := s.queryTimeSeries(ctx, shifted, id, from, to, hourly, monthly, filters, tz, item.measured, dense...)
			if err != nil {
				errors <- err
				return
			}
			*item.target = points
		}()
	}
	wg.Wait()
	close(errors)
	for err := range errors {
		return nil, err
	}
	s.statsCache.Store(key, statsCacheEntry{data: result, expiresAt: time.Now().Add(s.statsCacheTTL)})
	return result, nil
}

// Keep calendar buckets aligned across metrics, including empty months.
func fillVisitorSeries(from, to time.Time, sparse []DailyView, hourly, monthly, measured bool, loc *time.Location) []DailyView {
	byDate := make(map[string]int, len(sparse))
	for _, point := range sparse {
		byDate[point.Date] = point.Views
	}
	if hourly {
		result := []DailyView{}
		seen := map[string]bool{}
		for at := from; at.Before(to); at = at.Truncate(time.Minute).Add(time.Minute) {
			label := at.In(loc).Format("2006-01-02 15:00 -0700")
			if seen[label] {
				continue
			}
			seen[label] = true
			value, present := byDate[label]
			result = append(result, DailyView{Date: label, Views: value, Missing: measured && !present})
		}
		return result
	}
	local := from.In(loc)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	if monthly {
		start = time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, loc)
	}
	result := []DailyView{}
	for at := start; at.Before(to); {
		label, next := at.Format("2006-01-02"), at.AddDate(0, 0, 1)
		if monthly {
			label, next = at.Format("2006-01"), at.AddDate(0, 1, 0)
		}
		value, present := byDate[label]
		result = append(result, DailyView{Date: label, Views: value, Missing: measured && !present})
		at = next
	}
	return result
}

func maskFutureVisitorBuckets(points []DailyView, now time.Time, hourly, monthly bool, loc *time.Location) {
	layout := "2006-01-02"
	if hourly {
		layout = "2006-01-02 15:00 -0700"
	}
	if monthly {
		layout = "2006-01"
	}
	for i := range points {
		at, err := time.ParseInLocation(layout, points[i].Date, loc)
		if err == nil && !at.Before(now) {
			points[i].Missing = true
		}
	}
}

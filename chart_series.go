package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const chartPointLimit = 100

// Buckets are equal elapsed-time intervals. UTC instants keep repeated DST hours distinct.
type chartRange struct {
	From     int64  `json:"from"`
	To       int64  `json:"to"`
	Timezone string `json:"timezone"`
}

func denseCharts(enabled []bool) bool { return len(enabled) > 0 && enabled[0] }

func chartStep(from, to time.Time) int64 {
	seconds := to.Unix() - from.Unix()
	return max(1, (seconds+chartPointLimit-1)/chartPointLimit)
}

func chartRangeJSON(from, to time.Time, tz string) string {
	data, _ := json.Marshal(chartRange{from.Truncate(time.Second).UnixMilli(), to.Truncate(time.Second).UnixMilli(), tz})
	return string(data)
}

func chartBucketExpr(from, to time.Time) string {
	return fmt.Sprintf("intDiv(toInt64(toUnixTimestamp(timestamp)) - (%d), %d)", from.Unix(), chartStep(from, to))
}

func fillChartSeries(from, to time.Time, sparse []DailyView, measured bool) []DailyView {
	from, to = from.Truncate(time.Second), to.Truncate(time.Second)
	values := make(map[string]int, len(sparse))
	for _, p := range sparse {
		values[p.Date] = p.Views
	}
	points := make([]DailyView, 0, chartPointLimit)
	step := time.Duration(chartStep(from, to)) * time.Second
	for at, i := from, 0; at.Before(to) && i < chartPointLimit; at, i = at.Add(step), i+1 {
		value, present := values[strconv.Itoa(i)]
		points = append(points, DailyView{Date: at.UTC().Format(time.RFC3339), Views: value, Missing: measured && !present})
	}
	return points
}

func maskFutureChartBuckets(points []DailyView, now time.Time) {
	for i := range points {
		at, err := time.Parse(time.RFC3339, points[i].Date)
		if err == nil && !at.Before(now) {
			points[i].Missing = true
		}
	}
}

func (s *Store) queryChartSeries(ctx context.Context, fn timeQueryFunc, id uuid.UUID, from, to time.Time, filters StatsFilters, measured bool) ([]DailyView, error) {
	from, to = from.Truncate(time.Second), to.Truncate(time.Second)
	sparse, err := fn(ctx, chartBucketExpr(from, to), id, from, to, filters)
	if err != nil {
		return nil, err
	}
	return fillChartSeries(from, to, sparse, measured), nil
}

func (s *Store) queryChartBots(ctx context.Context, expr string, id uuid.UUID, from, to time.Time, _ StatsFilters) ([]DailyView, error) {
	return s.queryBotTimeViews(ctx, expr, id, from, to)
}

func (s *Store) getTrend(ctx context.Context, siteID string, from, to time.Time, kind string, filters StatsFilters, comparison time.Duration) ([]trendSeries, error) {
	key := statsCacheKey("trend:"+kind, siteID, from, to, false, false) + fmt.Sprintf("|shift=%d", comparison/time.Second) + filters.CacheKey()
	if value, ok := s.statsCache.Load(key); ok {
		if entry, ok := value.(statsCacheEntry); ok && time.Now().Before(entry.expiresAt) {
			return entry.data.([]trendSeries), nil
		}
	}
	id, err := uuid.Parse(siteID)
	if err != nil {
		return nil, err
	}
	type query struct {
		key      string
		fn       timeQueryFunc
		measured bool
		shift    time.Duration
	}
	queries := []query{{"views", s.queryTimeViews, false, 0}}
	if kind == "bots" {
		queries[0] = query{"bots", s.queryChartBots, false, 0}
	}
	if kind == "visitors" {
		queries = append(queries, query{"visitors", s.queryTimeUniqueVisitors, false, 0}, query{"duration", s.queryTimeAvgDuration, true, 0}, query{"scroll", s.queryTimeAvgScrollDepth, true, 0})
		if comparison > 0 {
			for _, q := range append([]query(nil), queries...) {
				q.key += ":previous"
				q.shift = comparison
				queries = append(queries, q)
			}
		}
	}
	result := make([]trendSeries, len(queries))
	errs := make([]error, len(queries))
	var wg sync.WaitGroup
	for i, q := range queries {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn := q.fn
			if q.shift > 0 {
				fn = func(ctx context.Context, expr string, id uuid.UUID, a, b time.Time, f StatsFilters) ([]DailyView, error) {
					expr = strings.Replace(expr, "timestamp", fmt.Sprintf("addSeconds(timestamp, %d)", int64(q.shift/time.Second)), 1)
					return q.fn(ctx, expr, id, a.Add(-q.shift), b.Add(-q.shift), f)
				}
			}
			points, err := s.queryChartSeries(ctx, fn, id, from, to, filters, q.measured)
			if err != nil {
				errs[i] = err
				return
			}
			if q.shift == 0 {
				maskFutureChartBuckets(points, time.Now())
			}
			result[i] = trendSeries{Key: q.key, Data: trendPoints(points)}
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	ttl := min(s.statsCacheTTL, 15*time.Second)
	if ttl > 0 {
		s.statsCache.Store(key, statsCacheEntry{data: result, expiresAt: time.Now().Add(ttl)})
	}
	return result, nil
}

package main

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
)

type reportTiming struct {
	Timezone        string          `json:"timezone"`
	Hours           []DailyView     `json:"hours"`
	Weekdays        []DailyView     `json:"weekdays"`
	Dates           []DailyView     `json:"dates"`
	HourAverages    []timingAverage `json:"hour_averages"`
	WeekdayAverages []timingAverage `json:"weekday_averages"`
	GridViews       [7][24]int      `json:"-"`
	GridCoverage    [7][24]float64  `json:"-"`
}

// Aggregate clock hours across the whole interval, independently of chart grain.
func (s *Store) GetReportTiming(ctx context.Context, siteID string, from, to time.Time, filters StatsFilters, tz string) (*reportTiming, error) {
	key := statsCacheKey("report-timing", siteID, from, to, false, false) + "|tz=" + tz + filters.CacheKey()
	if v, ok := s.statsCache.Load(key); ok {
		if entry, ok := v.(statsCacheEntry); ok && time.Now().Before(entry.expiresAt) {
			return entry.data.(*reportTiming), nil
		}
	}
	siteUUID, err := uuid.Parse(siteID)
	if err != nil {
		return nil, err
	}
	filterClause, filterArgs := filters.BuildClause()
	end := to
	if now := time.Now(); end.After(now) {
		end = now
	}
	args := append([]any{tz, tz, siteUUID, from, end}, filterArgs...)
	rows, err := s.conn.Query(ctx, `SELECT toString(toDate(timestamp, ?)) AS date,
		toHour(timestamp, ?) AS hour, count() AS views FROM visits
		WHERE site_id = ? AND timestamp >= ? AND timestamp < ?
		AND `+pageviewPredicate+filterClause+` GROUP BY date, hour`, args...)
	if err != nil {
		return nil, fmt.Errorf("report timing: %w", err)
	}
	defer rows.Close()
	hours, weekdays, dates := map[string]int{}, map[string]int{}, map[string]int{}
	var grid [7][24]int
	for rows.Next() {
		var date string
		var hour uint8
		var views uint64
		if err := rows.Scan(&date, &hour, &views); err != nil {
			return nil, err
		}
		day, err := time.Parse("2006-01-02", date)
		if err != nil {
			return nil, err
		}
		hours[fmt.Sprintf("%02d:00–%02d:00", hour, (hour+1)%24)] += int(views)
		weekdays[day.Weekday().String()] += int(views)
		grid[int(day.Weekday())][int(hour)] += int(views)
		dates[date] += int(views)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	result := &reportTiming{Timezone: tz, Hours: rankReportTimes(hours), Weekdays: rankReportTimes(weekdays), Dates: rankReportTimes(dates)}
	hourCoverage, dayCoverage := timingCoverage(from, end, loadTimezone(tz))
	result.HourAverages = rankTimingAverages(hours, hourCoverage)
	result.WeekdayAverages = rankTimingAverages(weekdays, dayCoverage)
	result.GridViews = grid
	result.GridCoverage = timingGridCoverage(from, end, loadTimezone(tz))
	s.statsCache.Store(key, statsCacheEntry{data: result, expiresAt: time.Now().Add(s.statsCacheTTL)})
	return result, nil
}

func rankReportTimes(counts map[string]int) []DailyView {
	result := make([]DailyView, 0, len(counts))
	for name, count := range counts {
		result = append(result, DailyView{Date: name, Views: count})
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Views == result[j].Views {
			return result[i].Date < result[j].Date
		}
		return result[i].Views > result[j].Views
	})
	if len(result) > 3 {
		result = result[:3]
	}
	return result
}

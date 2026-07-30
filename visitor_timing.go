package main

import (
	"fmt"
	"sort"
	"time"

	"github.com/eringen/nanolytica/templates"
)

type timingAverage struct {
	Name    string  `json:"name"`
	Views   int     `json:"views"`
	Average float64 `json:"average"`
}

// Weight partial periods; repeated DST hours contribute twice to exposure.
func timingCoverage(from, to time.Time, loc *time.Location) (map[string]float64, map[string]float64) {
	hours, days := map[string]float64{}, map[string]float64{}
	for _, day := range timingGridCoverage(from, to, loc) {
		for hour, covered := range day {
			if covered > 0 {
				hours[fmt.Sprintf("%02d:00–%02d:00", hour, (hour+1)%24)] += covered
			}
		}
	}
	local := from.In(loc)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	for day.Before(to) {
		next := day.AddDate(0, 0, 1)
		start, end := day, next
		if start.Before(from) {
			start = from
		}
		if end.After(to) {
			end = to
		}
		if end.After(start) {
			days[day.Weekday().String()] += float64(end.Sub(start)) / float64(next.Sub(day))
		}
		day = next
	}
	return hours, days
}

func rankTimingAverages(views map[string]int, coverage map[string]float64) []timingAverage {
	result := []timingAverage{}
	for name := range coverage {
		count := views[name]
		if coverage[name] > 0 {
			result = append(result, timingAverage{Name: name, Views: count, Average: float64(count) / coverage[name]})
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Average == result[j].Average {
			return result[i].Name < result[j].Name
		}
		return result[i].Average > result[j].Average
	})
	if len(result) > 3 {
		result = result[:3]
	}
	return result
}

func timingGridCoverage(from, to time.Time, loc *time.Location) [7][24]float64 {
	var covered [7][24]float64
	var durations [7][24]time.Duration
	for at := from; at.Before(to); {
		next := at.Truncate(time.Minute).Add(time.Minute)
		if next.After(to) {
			next = to
		}
		local := at.In(loc)
		durations[int(local.Weekday())][local.Hour()] += next.Sub(at)
		at = next
	}
	for day := range durations {
		for hour, duration := range durations[day] {
			covered[day][hour] = duration.Hours()
		}
	}
	return covered
}

func visitorTimingGrid(timing *reportTiming) []templates.TimingGridDay {
	maxAverage := 0.0
	for day := range timing.GridViews {
		for hour, views := range timing.GridViews[day] {
			if covered := timing.GridCoverage[day][hour]; covered > 0 {
				maxAverage = max(maxAverage, float64(views)/covered)
			}
		}
	}
	rows := make([]templates.TimingGridDay, 0, 7)
	for i := 0; i < 7; i++ {
		day := (i + 1) % 7
		row := templates.TimingGridDay{Name: time.Weekday(day).String()}
		for hour, views := range timing.GridViews[day] {
			cell := templates.TimingGridCell{Hour: hour, Views: views, CoveredHours: timing.GridCoverage[day][hour]}
			if cell.CoveredHours > 0 {
				cell.Average = float64(views) / cell.CoveredHours
				if cell.Average > 0 {
					cell.Level = 1 + int(3*cell.Average/maxAverage)
				}
			}
			row.Cells = append(row.Cells, cell)
		}
		rows = append(rows, row)
	}
	return rows
}

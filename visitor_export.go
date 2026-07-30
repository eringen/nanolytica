package main

import (
	"context"
	"encoding/csv"
	"strconv"
	"time"

	"github.com/eringen/nanolytica/templates"
)

func csvMeasured(value, samples int) string {
	if samples == 0 {
		return ""
	}
	return strconv.Itoa(value)
}

func writeVisitorMetricsCSV(w *csv.Writer, stats *Stats, from, to time.Time) {
	w.Write([]string{"From (inclusive)", from.Format(time.RFC3339)})
	w.Write([]string{"To (exclusive)", to.Format(time.RFC3339)})
	w.Write([]string{"Views per anonymous visitor", templates.ViewsPerVisitor(stats.TotalViews, stats.UniqueVisitors)})
	if c := stats.Coverage; c != nil {
		w.Write([]string{"Country-known views", strconv.Itoa(c.KnownCountryViews)})
		w.Write([]string{"Identified views", strconv.Itoa(c.IdentifiedViews)})
		w.Write([]string{"Distinct identified pages", strconv.Itoa(c.IdentifiedPages)})
		w.Write([]string{"Identified pages with engagement", strconv.Itoa(c.EngagedPages)})
		w.Write([]string{"Positive engagement samples", strconv.Itoa(c.DurationSamples)})
	}
}

func writeVisitorTimingCSV(ctx context.Context, w *csv.Writer, store *Store, siteID string, from, to time.Time, filters StatsFilters) {
	w.Write([]string{})
	w.Write([]string{"# Traffic timing"})
	timing, err := store.GetReportTiming(ctx, siteID, from, to, filters, tzName(from.Location()))
	if err != nil {
		w.Write([]string{"Timing unavailable"})
		return
	}
	w.Write([]string{"Timezone", timing.Timezone})
	w.Write([]string{"Dimension", "Bucket", "Views", "Average per covered unit"})
	for _, row := range timing.HourAverages {
		w.Write([]string{"Hour", row.Name, strconv.Itoa(row.Views), strconv.FormatFloat(row.Average, 'f', 2, 64)})
	}
	for _, row := range timing.WeekdayAverages {
		w.Write([]string{"Weekday", row.Name, strconv.Itoa(row.Views), strconv.FormatFloat(row.Average, 'f', 2, 64)})
	}
	for _, row := range timing.Dates {
		w.Write([]string{"Date", row.Date, strconv.Itoa(row.Views), ""})
	}
	w.Write([]string{})
	w.Write([]string{"# Weekday/hour activity"})
	w.Write([]string{"Weekday", "Hour", "Views", "Covered hours", "Average views per covered hour"})
	for _, day := range visitorTimingGrid(timing) {
		for _, cell := range day.Cells {
			average := ""
			if cell.CoveredHours > 0 {
				average = strconv.FormatFloat(cell.Average, 'f', 2, 64)
			}
			w.Write([]string{day.Name, strconv.Itoa(cell.Hour), strconv.Itoa(cell.Views), strconv.FormatFloat(cell.CoveredHours, 'f', 2, 64), average})
		}
	}
}

func writeVisitorSharesCSV(w *csv.Writer, stats *Stats) {
	vm := convertStatsToViewModel(stats)
	w.Write([]string{})
	w.Write([]string{"# Traffic shares"})
	w.Write([]string{"Dimension", "Name", "Views", "Share of all filtered views"})
	for _, row := range vm.TopPages {
		w.Write([]string{"Page", row.Path, strconv.Itoa(row.Views), row.Share})
	}
	for _, row := range vm.ReferrerStats {
		w.Write([]string{"Source", row.Name, strconv.Itoa(row.Count), row.Share})
	}
	for _, row := range vm.CountryStats {
		w.Write([]string{"Country", row.Name, strconv.Itoa(row.Count), row.Share})
	}
}

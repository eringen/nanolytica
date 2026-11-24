package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/a-h/templ"
	"github.com/eringen/nanolytica/templates"
)

func main() {
	site := "11111111-1111-4111-8111-111111111111"
	stats := &templates.StatsViewModel{
		TotalViews: 100, UniqueVisitors: 50, AvgDuration: 20, AvgScrollDepth: 60, DurationSamples: 20, ScrollSamples: 80,
		RangeLabel:    "2026-09-01 00:00 UTC → 2026-09-08 00:00 UTC (end exclusive)",
		PreviousRange: "2026-08-25 00:00 UTC → 2026-09-01 00:00 UTC (end exclusive)",
		Previous:      &templates.StatsViewModel{AvgDuration: 10, AvgScrollDepth: 50, DurationSamples: 10, ScrollSamples: 60},
		Coverage:      &templates.VisitorCoverageViewModel{KnownCountryViews: 80, IdentifiedViews: 80, IdentifiedPages: 80, EngagedPages: 20, DurationSamples: 20},
		Timing:        &templates.VisitorTimingViewModel{Timezone: "Europe/Istanbul", Hours: []templates.DailyViewViewModel{{Date: "14:00–15:00", Views: 30}}, Weekdays: []templates.DailyViewViewModel{{Date: "Tuesday", Views: 40}}, Dates: []templates.DailyViewViewModel{{Date: "2026-09-01", Views: 20}}},
		TopPages:      []templates.PageStatViewModel{{Path: "/", Views: 40, Share: "40.0%"}, {Path: "/guides/a-very-long-page-name-that-must-not-change-bar-width", Views: 20, Share: "20.0%"}, {Path: "/quiet", Views: 0, Share: "0.0%"}},
		ReferrerStats: []templates.DimensionStatViewModel{{Name: "Direct", Count: 80, Visitors: 40, Share: "80.0%"}, {Name: "Other (outside top results)", Count: 10, Aggregate: true, Share: "10.0%"}, {Name: "Unknown (not recorded)", Count: 10, Aggregate: true, Share: "10.0%"}},
	}
	stats.DailyViews = []templates.DailyViewViewModel{{Date: "2026-09-01", Views: 40}, {Date: "2026-09-02", Views: 60}}
	stats.BrowserStats = []templates.DimensionStatViewModel{{Name: "Chrome", Count: 60, Visitors: 30, Share: "60.0%"}}
	stats.OSStats = []templates.DimensionStatViewModel{{Name: "Linux", Count: 40, Visitors: 20, Share: "40.0%"}}
	stats.DeviceStats = []templates.DimensionStatViewModel{{Name: "Desktop", Count: 70, Visitors: 35, Share: "70.0%"}}
	stats.CountryStats = []templates.DimensionStatViewModel{{Name: "Germany", Count: 20, Visitors: 10, Share: "20.0%"}}
	stats.ScreenSizeStats = []templates.DimensionStatViewModel{{Name: "1920×1080", Count: 30, Visitors: 15, Share: "30.0%"}}
	stats.UTMCampaignStats = []templates.DimensionStatViewModel{{Name: "Autumn release", Count: 20, Visitors: 10, Share: "20.0%"}}
	stats.LatestPages = []templates.LatestPageVisitViewModel{{Path: "/guides/a-long-page-path-with-more-detail", Browser: "Chrome", Timestamp: "2026-09-01 14:25"}}
	stats.Timing.HourAverages = []templates.TimingAverageViewModel{{Name: "14:00–15:00", Views: 30, Average: 4.3}}
	stats.Timing.WeekdayAverages = []templates.TimingAverageViewModel{{Name: "Tuesday", Views: 40, Average: 40}}
	stats.DailyAvgDuration = []templates.DailyViewViewModel{{Date: "2026-09-01", Missing: true}, {Date: "2026-09-02", Views: 20}}
	stats.DailyAvgScrollDepth = []templates.DailyViewViewModel{{Date: "2026-09-01", Views: 60}, {Date: "2026-09-02", Views: 50}}
	stats.ComparisonChart = &templates.StatsViewModel{
		DailyViews:       []templates.DailyViewViewModel{{Date: "2026-09-01", Views: 0}, {Date: "2026-09-02", Views: 10}},
		DailyAvgDuration: []templates.DailyViewViewModel{{Date: "2026-09-01", Views: 10}, {Date: "2026-09-02", Missing: true}},
	}
	for _, day := range []string{"Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"} {
		row := templates.TimingGridDay{Name: day}
		for hour := 0; hour < 24; hour++ {
			row.Cells = append(row.Cells, templates.TimingGridCell{Hour: hour, Views: hour, CoveredHours: 1, Average: float64(hour), Level: hour/6 + 1})
		}
		if day == "Sunday" {
			row.Cells[23] = templates.TimingGridCell{Hour: 23}
		}
		stats.Timing.Grid = append(stats.Timing.Grid, row)
	}
	yearly := &templates.StatsViewModel{TotalViews: 950, ComparisonChart: &templates.StatsViewModel{}}
	for month := 9; month <= 21; month++ {
		point := templates.DailyViewViewModel{Date: fmt.Sprintf("%d-%02d", 2025+(month-1)/12, (month-1)%12+1)}
		if month == 21 {
			point.Views = 950
		}
		yearly.DailyViews = append(yearly.DailyViews, point)
		point.Views = 10
		yearly.ComparisonChart.DailyViews = append(yearly.ComparisonChart.DailyViews, point)
	}
	dense := *stats
	start := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	dense.ChartRange = fmt.Sprintf(`{"from":%d,"to":%d,"timezone":"Europe/Istanbul"}`, start.UnixMilli(), start.Add(24*time.Hour).UnixMilli())
	dense.DailyViews, dense.DailyUniqueVisitors, dense.DailyAvgDuration, dense.DailyAvgScrollDepth = nil, nil, nil, nil
	dense.ComparisonChart = &templates.StatsViewModel{}
	spark := []map[string]any{}
	for i := 0; i < 100; i++ {
		point := templates.DailyViewViewModel{Date: start.Add(time.Duration(i) * 864 * time.Second).Format(time.RFC3339), Views: i % 13}
		dense.DailyViews = append(dense.DailyViews, point)
		dense.DailyUniqueVisitors = append(dense.DailyUniqueVisitors, point)
		dense.ComparisonChart.DailyViews = append(dense.ComparisonChart.DailyViews, point)
		point.Missing = i%4 == 0
		dense.DailyAvgDuration = append(dense.DailyAvgDuration, point)
		dense.DailyAvgScrollDepth = append(dense.DailyAvgScrollDepth, point)
		spark = append(spark, map[string]any{"x": point.Date, "y": point.Views})
	}
	sparkJSON, _ := json.Marshal(spark)
	pages := map[string]templ.Component{
		"dense-visitors-fragment":    templates.StatsFragment(&dense, 2, 1, true, false, false, "web"),
		"dense-bots-fragment":        templates.BotStatsFragment(&templates.BotStatsViewModel{DailyVisits: dense.DailyViews, ChartRange: dense.ChartRange}, 1, true, false),
		"dense-combined-fragment":    templates.ConsolidatedFragment([]templates.ConsolidatedSiteViewModel{{ID: site, Name: "First site", ChartData: string(sparkJSON), ChartRange: dense.ChartRange}, {ID: "22222222-2222-4222-8222-222222222222", Name: "Second site", ChartData: string(sparkJSON), ChartRange: dense.ChartRange}}, 0, 0, 0, 0),
		"tracking-controls-fragment": templates.SiteTrackingSetting(site, true, true, true),
		"overview-fragment":          templates.OverviewFragment([]templates.OverviewSiteViewModel{{ID: site, Name: "Test site", Type: "web", ChartData: "[]"}}, nil),
		"yearly-fragment":            templates.StatsFragment(yearly, 0, 365, false, true, false, "web"),
		"home":                       templates.HomePage(),
		"docs":                       templates.DocsPage(),
		"login":                      templates.LoginPage("", "test-csrf"),
		"register":                   templates.RegisterPage("", "test-csrf"),
		"docs-fragment":              templates.DocsFragment(),
		"login-fragment":             templates.LoginFormFragment("", "test-csrf"),
		"register-fragment":          templates.RegisterFormFragment("", "test-csrf"),
		"reports-fragment":           templates.ReportsFragment("Test site", "web"),
		"visitors-fragment":          templates.StatsFragment(stats, 2, 7, false, false, false, "web"),
		"native-fragment":            templates.StatsFragment(stats, 2, 7, false, false, false, "native"),
		"realtime-fragment":          templates.StatsFragment(stats, 2, 7, false, false, true, "web"),
		"empty-fragment":             templates.StatsFragment(&templates.StatsViewModel{}, 0, 7, false, false, false, "web"),
		"bots-fragment":              templates.BotStatsFragment(&templates.BotStatsViewModel{}, 7, false, false),
		"combined-fragment":          templates.ConsolidatedFragment(nil, 0, 0, 0, 0),
		"setup-fragment":             templates.SetupContent("https://example.com", site, "Test site", "web", "", false, "USD", true, true, true),
		"public-dashboard":           templates.PublicDashboard("Test site", site, "web", "test", "test", ""),
		"journey-fragment":           templates.InsightsJourneyFragment(&templates.JourneyViewModel{}),
		"funnels-fragment":           templates.InsightsFunnelsFragment(nil, nil, site, "test-csrf"),
		"goals-fragment":             templates.InsightsGoalsFragment(&templates.GoalsViewModel{}),
		"retention-fragment":         templates.InsightsRetentionFragment(&templates.RetentionViewModel{}),
		"sessions-fragment":          templates.InsightsSessionsFragment(&templates.SessionListViewModel{}),
		"performance-fragment":       templates.WebVitalsFragment(templates.WebVitalsViewModel{}),
		"dashboard":                  templates.Dashboard("Test", "test@example.com", []templates.SiteViewModel{{ID: site, Name: "Test site", Type: "web"}}, nil, site, "test-csrf", true, "nanolytica", "views", "UTC", "test", "test", "", ""),
	}
	for _, publicPage := range templates.PublicContentPages() {
		name := strings.ReplaceAll(strings.TrimPrefix(publicPage.Path, "/"), "/", "-")
		pages[name] = templates.PublicContentPage(publicPage)
	}
	for name, page := range pages {
		file, err := os.Create(filepath.Join(os.Args[1], name+".html"))
		if err != nil {
			panic(err)
		}
		if err := page.Render(context.Background(), file); err != nil {
			panic(err)
		}
		if err := file.Close(); err != nil {
			panic(err)
		}
	}
}

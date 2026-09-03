// Package templates contains view model types for templating.
package templates

// StatsViewModel represents analytics statistics for templating.
type StatsViewModel struct {
	ChartRange          string
	DurationSamples     int
	ScrollSamples       int
	RangeLabel          string
	PreviousRange       string
	Previous            *StatsViewModel
	ComparisonChart     *StatsViewModel
	Coverage            *VisitorCoverageViewModel
	Timing              *VisitorTimingViewModel
	Period              string
	UniqueVisitors      int
	TotalViews          int
	AvgDuration         int
	AvgScrollDepth      int
	TopPages            []PageStatViewModel
	LatestPages         []LatestPageVisitViewModel
	BrowserStats        []DimensionStatViewModel
	OSStats             []DimensionStatViewModel
	DeviceStats         []DimensionStatViewModel
	ReferrerStats       []DimensionStatViewModel
	ScreenSizeStats     []DimensionStatViewModel
	CountryStats        []DimensionStatViewModel
	UTMMediumStats      []DimensionStatViewModel
	UTMCampaignStats    []DimensionStatViewModel
	UTMContentStats     []DimensionStatViewModel
	UTMTermStats        []DimensionStatViewModel
	DailyViews          []DailyViewViewModel
	DailyUniqueVisitors []DailyViewViewModel
	DailyAvgDuration    []DailyViewViewModel
	DailyAvgScrollDepth []DailyViewViewModel
	TotalPagePaths      int
	// Period comparison deltas (percentage change vs previous period)
	HasDelta      bool
	VisitorsDelta int
	ViewsDelta    int
	DurationDelta int
	ScrollDelta   int
}

// BotStatsViewModel represents bot analytics statistics for templating.
type BotStatsViewModel struct {
	ChartRange  string
	Period      string
	TotalVisits int
	TopBots     []DimensionStatViewModel
	TopPages    []PageStatViewModel
	DailyVisits []DailyViewViewModel
}

// PageStatViewModel represents page view statistics.
type PageStatViewModel struct {
	Share string
	Path  string
	Views int
}

// LatestPageVisitViewModel represents a single recent page visit.
type LatestPageVisitViewModel struct {
	Path      string
	Timestamp string
	Browser   string
}

// DimensionStatViewModel represents a dimension breakdown.
type DimensionStatViewModel struct {
	Share     string
	Aggregate bool
	Name      string
	Count     int
	Visitors  int
}

type VisitorCoverageViewModel struct {
	KnownCountryViews int
	IdentifiedViews   int
	IdentifiedPages   int
	EngagedPages      int
	DurationSamples   int
}

type VisitorTimingViewModel struct {
	Grid                          []TimingGridDay
	Timezone                      string
	Hours, Weekdays, Dates        []DailyViewViewModel
	HourAverages, WeekdayAverages []TimingAverageViewModel
}

type TimingAverageViewModel struct {
	Name    string
	Views   int
	Average float64
}

type TimingGridDay struct {
	Name  string
	Cells []TimingGridCell
}

type TimingGridCell struct {
	Hour         int
	Views        int
	CoveredHours float64
	Average      float64
	Level        int
}

// DailyViewViewModel represents views per day.
type DailyViewViewModel struct {
	Date    string
	Views   int
	Missing bool
}

// PageBreakdownViewModel holds per-page analytics breakdowns for templating.
type PageBreakdownViewModel struct {
	Path             string
	TotalViews       int
	UniqueVisitors   int
	AvgDuration      int
	AvgScrollDepth   int
	BrowserStats     []DimensionStatViewModel
	OSStats          []DimensionStatViewModel
	DeviceStats      []DimensionStatViewModel
	ReferrerStats    []DimensionStatViewModel
	ScreenSizeStats  []DimensionStatViewModel
	CountryStats     []DimensionStatViewModel
	UTMMediumStats   []DimensionStatViewModel
	UTMCampaignStats []DimensionStatViewModel
	UTMContentStats  []DimensionStatViewModel
	UTMTermStats     []DimensionStatViewModel
}

// OverviewSiteViewModel represents a site card in the overview page.
type OverviewSiteViewModel struct {
	ID          string
	Name        string
	Type        string
	Platform    string
	Visitors    int
	Views       int
	AvgDuration int
	ChartData   string // JSON for sparkline
}

// OverviewCombinedViewModel represents a combined view card in the overview page.
type OverviewCombinedViewModel struct {
	ID       string
	Name     string
	NumSites int
}

// ConsolidatedSiteViewModel represents a site in a consolidated/combined view.
type ConsolidatedSiteViewModel struct {
	ChartRange  string
	ID          string
	Name        string
	ChartData   string // JSON for chart
	Visitors    int
	Views       int
	AvgDuration int
	AvgScroll   int
}

// FilterDropdownItem represents an item in a search dropdown.
type FilterDropdownItem struct {
	Name  string
	Count int
}

// SiteViewModel represents a site for template rendering.
type SiteViewModel struct {
	ID       string
	Name     string
	Type     string
	Platform string
	Public   bool
}

// CombinedViewViewModel represents a combined view for template rendering.
type CombinedViewViewModel struct {
	ID      string
	Name    string
	SiteIDs []string
}

// JourneyTransitionVM represents a page to page flow.
type JourneyTransitionVM struct {
	Source string
	Target string
	Count  int
}

// JourneyViewModel holds journey/flow data for templating.
type JourneyViewModel struct {
	Transitions []JourneyTransitionVM
	EntryPages  []PageStatViewModel
	ExitPages   []PageStatViewModel
}

// FunnelStepVM represents one step result in a funnel.
type FunnelStepVM struct {
	Path     string
	Label    string
	Visitors int
	DropOff  int
	Rate     float64
}

// FunnelViewModel holds funnel analysis data for templating.
type FunnelViewModel struct {
	ID    string
	Name  string
	Steps []FunnelStepVM
}

// FunnelDefinitionVM holds a saved funnel definition.
type FunnelDefinitionVM struct {
	ID    string
	Name  string
	Steps []FunnelStepDefVM
}

// FunnelStepDefVM holds a funnel step definition.
type FunnelStepDefVM struct {
	Path  string
	Label string
}

// GoalStatsVM holds one goal's computed stats for templating.
type GoalStatsVM struct {
	ID             string
	Name           string
	Kind           string // "pageview" | "event"
	Summary        string // human-readable config summary (e.g. "path = /signup")
	Completions    int
	UniqueVisitors int
	ConversionRate float64
	RevenueTotal   *float64
	Currency       string
}

// GoalsViewModel holds the list of goals plus shared metadata.
type GoalsViewModel struct {
	Goals     []GoalStatsVM
	SiteID    string
	Currency  string
	CsrfToken string
	Public    bool
}

// RetentionPeriodVM holds one cell in the retention grid.
type RetentionPeriodVM struct {
	Visitors int
	Rate     float64
}

// RetentionCohortVM holds one row of the retention grid.
type RetentionCohortVM struct {
	CohortDate string
	Size       int
	Periods    []RetentionPeriodVM
}

// RetentionViewModel holds retention cohort data for templating.
type RetentionViewModel struct {
	Granularity string
	Cohorts     []RetentionCohortVM
	MaxPeriods  int
}

// SessionSummaryVM represents one session in the session list.
type SessionSummaryVM struct {
	SessionID string
	Browser   string
	OS        string
	Device    string
	Country   string
	StartedAt string
	Duration  string
	PageCount int
	FirstPath string
}

// SessionListViewModel holds session explorer data.
type SessionListViewModel struct {
	Sessions   []SessionSummaryVM
	Page       int
	TotalPages int
}

// SessionEventVM holds one page hit in a session timeline.
type SessionEventVM struct {
	Path        string
	Timestamp   string
	DurationSec int
	ScrollDepth int
	Referrer    string
}

// SessionDetailViewModel holds a session timeline.
type SessionDetailViewModel struct {
	SessionID string
	Events    []SessionEventVM
}

// WebVitalMetricVM holds a single web vital metric for display.
type WebVitalMetricVM struct {
	Avg   int
	P75   int
	Count int
	Score string // "good", "needs-work", "poor"
}

// WebVitalsViewModel holds all Core Web Vitals data for the template.
type WebVitalsViewModel struct {
	LCP    WebVitalMetricVM
	INP    WebVitalMetricVM
	CLS    WebVitalMetricVM
	FCP    WebVitalMetricVM
	TTFB   WebVitalMetricVM
	ByPage []WebVitalsPageVM
}

// WebVitalsPageVM holds web vitals for a single page.
type WebVitalsPageVM struct {
	Path     string
	LCP      int
	INP      int
	CLS      int
	FCP      int
	TTFB     int
	Visitors int
}

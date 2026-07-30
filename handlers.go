package main

import (
	"encoding/json"
	"fmt"
	"github.com/eringen/nanolytica/templates"
	"github.com/labstack/echo/v4"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"time"
)

// screenSizeRegex validates screen size format.
var screenSizeRegex = regexp.MustCompile(`^\d{1,5}x\d{1,5}$`)

// pathRegex validates URL path content.
var pathRegex = regexp.MustCompile(`^[^\x00-\x1f\x7f]*$`)

// Handler handles analytics HTTP requests.
type Handler struct {
	store  *Store
	userDB *UserDB
	geoIP  *GeoIPLookup
	wsHub  *WSHub

	cookieSecure       bool
	smtpConfig         SMTPConfig
	registrationMailer func(SMTPConfig, string, string) error
	invitationMailer   func(SMTPConfig, string, string, string, string) error
	maxSitesPerUser    int
	version            string
	commit             string
	deployDate         string
}

// NewHandler creates a new handler.
func NewHandler(store *Store, userDB *UserDB, geoIP *GeoIPLookup, cookieSecure bool, smtpConfig SMTPConfig, maxSitesPerUser int, version, commit, deployDate string) *Handler {
	return &Handler{registrationMailer: SendRegistrationCode, invitationMailer: SendTeamInvitationEmail, store: store, userDB: userDB, geoIP: geoIP, cookieSecure: cookieSecure, smtpConfig: smtpConfig, maxSitesPerUser: maxSitesPerUser, version: version, commit: commit, deployDate: deployDate}
}

// CollectRequest is the expected request body for the collect endpoint.
type CollectRequest struct {
	LegacySite  string            `json:"site,omitempty"`
	PageID      string            `json:"page_id,omitempty"`
	SampleSeq   uint32            `json:"sample_seq,omitempty"`
	RecordKind  string            `json:"record_kind,omitempty"`
	SampleTime  int64             `json:"sample_time,omitempty"`
	Path        string            `json:"path"`
	Referrer    string            `json:"referrer"`
	ScreenSize  string            `json:"screen_size"`
	UserAgent   string            `json:"user_agent"`
	DurationSec int               `json:"duration_sec"`
	ScrollDepth int               `json:"scroll_depth"`
	SiteID      string            `json:"site_id"`
	UTMSource   string            `json:"utm_source"`
	UTMMedium   string            `json:"utm_medium"`
	UTMCampaign string            `json:"utm_campaign"`
	UTMContent  string            `json:"utm_content"`
	UTMTerm     string            `json:"utm_term"`
	LCP         int               `json:"lcp"`
	INP         int               `json:"inp"`
	CLSPresent  bool              `json:"cls_present"`
	CLS         int               `json:"cls"`
	FCP         int               `json:"fcp"`
	TTFB        int               `json:"ttfb"`
	EventName   string            `json:"event_name,omitempty"`
	Props       map[string]string `json:"props,omitempty"`
	Value       *float64          `json:"value,omitempty"`
}

const (
	maxDurationSec = 86400
	maxScrollDepth = 100
	maxWebVitalMs  = 65535
	minPasswordLen = 12
	maxSiteNameLen = 253
)

// dashboardQueryTimeout is the maximum time allowed for a single dashboard query.
// Configurable via NANOLYTICA_DASHBOARD_TIMEOUT_SEC environment variable (default: 30).
var dashboardQueryTimeout = 30 * time.Second

// collectDebugLog controls whether collect endpoint logs validation and processing details.
// Configurable via NANOLYTICA_COLLECT_DEBUG environment variable (set to "true" to enable).
var collectDebugLog = false

// siteNameRegex allows alphanumeric, dots, hyphens, and underscores (valid domain-like names).
var siteNameRegex = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)

// nativeNameRegex allows alphanumeric, spaces, dots, hyphens, and underscores (for app names).
var nativeNameRegex = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9 ._-]*$`)

// transparentGIF is a 1x1 transparent GIF image (43 bytes).
var transparentGIF = []byte{
	0x47, 0x49, 0x46, 0x38, 0x39, 0x61,
	0x01, 0x00, 0x01, 0x00, 0x80, 0x00, 0x00,
	0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF,
	0x21, 0xF9, 0x04, 0x01, 0x00, 0x00, 0x00, 0x00,
	0x2C, 0x00, 0x00, 0x00, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00,
	0x02, 0x02, 0x44, 0x01, 0x00, 0x3B,
}

// getUserID extracts the authenticated user ID from context.
func getUserID(c echo.Context) string {
	if id, ok := c.Get("user_id").(string); ok {
		return id
	}
	return ""
}

// getCSRFToken extracts the CSRF token set by the middleware.
func getCSRFToken(c echo.Context) string {
	if token, ok := c.Get("csrf").(string); ok {
		return token
	}
	return ""
}

// getCurrentSite returns the site selected by the user, verifying team ownership.
func (h *Handler) getCurrentSite(c echo.Context) (*Site, error) {
	teamID := getTeamID(c)
	siteID := c.QueryParam("site")
	if siteID == "" {
		// Return team's first site
		sites, err := h.userDB.ListSites(teamID)
		if err != nil || len(sites) == 0 {
			return nil, fmt.Errorf("no sites found")
		}
		return &sites[0], nil
	}
	site, err := h.userDB.GetSite(siteID)
	if err != nil || site == nil {
		return nil, fmt.Errorf("site not found")
	}
	if site.TeamID != teamID {
		return nil, fmt.Errorf("not authorized")
	}
	return site, nil
}

// HandleHomePage renders the public landing page.
func (h *Handler) HandleHomePage(c echo.Context) error {
	// If already logged in, redirect to dashboard
	cookie, err := c.Cookie(sessionCookieName)
	if err == nil {
		if _, valid := h.userDB.VerifySession(cookie.Value); valid {
			return c.Redirect(http.StatusSeeOther, "/dashboard/")
		}
	}
	return templates.HomePage().Render(c.Request().Context(), c.Response())
}

// HandleDocsPage renders the full documentation page.
func (h *Handler) HandleDocsPage(c echo.Context) error {
	cookie, err := c.Cookie(sessionCookieName)
	if err == nil {
		if _, valid := h.userDB.VerifySession(cookie.Value); valid {
			return c.Redirect(http.StatusSeeOther, "/dashboard/")
		}
	}
	return templates.DocsPage().Render(c.Request().Context(), c.Response())
}

// GetDocsFragment returns the docs content as an HTML fragment (for talkDOM).
func (h *Handler) GetDocsFragment(c echo.Context) error {
	return templates.DocsFragment().Render(c.Request().Context(), c.Response())
}

// verifyDeadline returns a human-readable string for how long until
// an unverified account is deleted (1 hour after creation).
func verifyDeadline(user *User) string {
	if user.EmailVerified {
		return ""
	}
	remaining := time.Hour - time.Since(user.CreatedAt)
	if remaining <= 0 {
		return "less than a minute"
	}
	m := int(remaining.Minutes())
	if m >= 60 {
		return "about 1 hour"
	}
	if m == 1 {
		return "1 minute"
	}
	return fmt.Sprintf("%d minutes", m)
}

// loadTimezone parses an IANA timezone string into a *time.Location.
// Returns time.UTC for empty or invalid values.
func loadTimezone(tz string) *time.Location {
	if tz == "" {
		return time.UTC
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.UTC
	}
	return loc
}

// tzName returns the IANA timezone name from a location, defaulting to "UTC".
func tzName(loc *time.Location) string {
	if loc == nil {
		return "UTC"
	}
	return loc.String()
}

// resolveTimeRange parses the period, optional custom from/to params, and timezone.
func resolveTimeRange(c echo.Context) (from, to time.Time, days int, hourly, monthly bool, loc *time.Location, err error) {
	loc = loadTimezone(c.QueryParam("tz"))
	period, days, hourly, monthly := parsePeriod(c.QueryParam("period"))
	if period == "custom" {
		var customHourly, customMonthly bool
		from, to, customHourly, customMonthly, err = parseCustomRange(c.QueryParam("from"), c.QueryParam("to"), loc)
		if err != nil {
			return time.Time{}, time.Time{}, 0, false, false, loc, err
		}
		days = int(to.Sub(from).Hours() / 24)
		slog.Debug("custom date range resolved",
			"raw_from", c.QueryParam("from"),
			"raw_to", c.QueryParam("to"),
			"tz", c.QueryParam("tz"),
			"from_utc", from.UTC().Format(time.RFC3339),
			"to_utc", to.UTC().Format(time.RFC3339),
			"days", days,
			"hourly", customHourly,
		)
		return from, to, days, customHourly, customMonthly, loc, nil
	}
	from, to = periodTimeRange(days, hourly, loc)
	return from, to, days, hourly, monthly, loc, nil
}

// reportGoalRow is a flat goal-completion row included in the JSON report payload.
type reportGoalRow struct {
	Name           string   `json:"name"`
	Kind           string   `json:"kind"`
	Completions    int      `json:"completions"`
	UniqueVisitors int      `json:"unique_visitors"`
	ConversionRate float64  `json:"conversion_rate"`
	Revenue        *float64 `json:"revenue,omitempty"`
}

// reportData is the JSON payload consumed by the in-browser report generator.
// The browser reduces breakdowns to fit the selected model's context.
type reportData struct {
	Site struct {
		Name     string `json:"name"`
		Type     string `json:"type"`
		Currency string `json:"currency"`
	} `json:"site"`
	PeriodLabel string          `json:"period_label"`
	From        string          `json:"from"`
	To          string          `json:"to"`
	Stats       *Stats          `json:"stats"`
	Goals       []reportGoalRow `json:"goals"`
	Timing      *reportTiming   `json:"timing"`
}

// fragmentError returns a consistent HTML error fragment for dashboard AJAX responses.
func fragmentError(c echo.Context, status int, msg string) error {
	return c.HTML(status, "<div class='loading-state'>"+msg+"</div>")
}

// jsonError returns a consistent JSON error response.
func jsonError(c echo.Context, status int, msg string) error {
	return c.JSON(status, map[string]string{"error": msg})
}

// parseTopN parses a limit query param for top-N results (default 10, max 100).
func parseTopN(s string) int {
	if s == "" {
		return 10
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 10
	}
	if n > 100 {
		return 100
	}
	return n
}

func parsePeriod(period string) (string, int, bool, bool) {
	var days int
	var hourly, monthly bool

	switch period {
	case "realtime":
		days = 0
		hourly = true
	case "today":
		days = 1
		hourly = true
	case "week":
		days = 7
	case "month":
		days = 30
	case "year":
		days = 365
		monthly = true
	case "custom":
		// Custom range handled separately via from/to params
		days = 0
	default:
		days = 7
		period = "week"
	}

	return period, days, hourly, monthly
}

// periodTimeRange computes the from/to time range for a given period in the given timezone.
func periodTimeRange(days int, hourly bool, loc *time.Location) (time.Time, time.Time) {
	now := time.Now().In(loc)
	if days == 0 && hourly {
		// Realtime: last 5 minutes
		return now.Add(-5 * time.Minute), now
	}
	if hourly {
		currentHour := now.Truncate(time.Hour)
		from := currentHour.Add(-23 * time.Hour)
		to := currentHour.Add(time.Hour)
		return from, to
	}
	y, m, d := now.Date()
	todayMidnight := time.Date(y, m, d, 0, 0, 0, 0, loc)
	from := todayMidnight.AddDate(0, 0, 1-days)
	to := todayMidnight.AddDate(0, 0, 1)
	return from, to
}

// parseCustomDateTime tries datetime-local format (YYYY-MM-DDTHH:MM) first, then date-only (YYYY-MM-DD).
// Dates are interpreted in the given timezone.
func parseCustomDateTime(s string, loc *time.Location) (time.Time, bool, error) {
	if t, err := time.ParseInLocation("2006-01-02T15:04", s, loc); err == nil {
		if t.Format("2006-01-02T15:04") != s {
			return time.Time{}, false, fmt.Errorf("date/time does not exist in this timezone")
		}
		return t, true, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, loc); err == nil {
		return t, false, nil
	}
	return time.Time{}, false, fmt.Errorf("invalid date/time")
}

// parseCustomRange parses custom from/to query params (YYYY-MM-DD or YYYY-MM-DDTHH:MM).
// Returns the time range, whether hourly aggregation should be used, whether monthly, and any error.
func parseCustomRange(fromStr, toStr string, loc *time.Location) (time.Time, time.Time, bool, bool, error) {
	from, _, err := parseCustomDateTime(fromStr, loc)
	if err != nil {
		return time.Time{}, time.Time{}, false, false, fmt.Errorf("invalid from date")
	}
	to, toHasTime, err := parseCustomDateTime(toStr, loc)
	if err != nil {
		return time.Time{}, time.Time{}, false, false, fmt.Errorf("invalid to date")
	}
	// If no time component was provided, include the full "to" day
	// (must happen before validation so same-day ranges work)
	if !toHasTime {
		to = to.AddDate(0, 0, 1)
	}
	if !to.After(from) {
		return time.Time{}, time.Time{}, false, false, fmt.Errorf("to date must be after from date")
	}
	// Cap at 365 days
	maxTo := from.AddDate(0, 0, 365)
	if to.After(maxTo) {
		return time.Time{}, time.Time{}, false, false, fmt.Errorf("date range must not exceed 365 days")
	}
	rangeDays := to.Sub(from).Hours() / 24
	// Use hourly aggregation for single-day ranges only
	hourly := !to.After(from.AddDate(0, 0, 1))
	// Use monthly aggregation for ranges > 90 days
	monthly := rangeDays > 90
	return from, to, hourly, monthly, nil
}

// clampNonNeg returns 0 if v is negative.
func clampNonNeg(v int) int {
	if v < 0 {
		return 0
	}
	return v
}

// computeDeltaPct returns the percentage change from prev to current, clamped to ±999.
// Returns 0 when prev is 0 (no meaningful base).
func computeDeltaPct(current, prev int) int {
	if prev == 0 {
		return 0
	}
	pct := int(float64(current-prev) / float64(prev) * 100)
	if pct > 999 {
		return 999
	}
	if pct < -999 {
		return -999
	}
	return pct
}

// convertStatsToViewModel converts Stats to templates.StatsViewModel.
func convertStatsToViewModel(stats *Stats) *templates.StatsViewModel {
	vm := &templates.StatsViewModel{
		ChartRange:      stats.ChartRange,
		DurationSamples: stats.DurationSamples,
		ScrollSamples:   stats.ScrollSamples,
		Period:          stats.Period,
		UniqueVisitors:  clampNonNeg(stats.UniqueVisitors),
		TotalViews:      clampNonNeg(stats.TotalViews),
		AvgDuration:     clampNonNeg(stats.AvgDuration),
		AvgScrollDepth:  clampNonNeg(stats.AvgScrollDepth),
	}

	vm.TopPages = make([]templates.PageStatViewModel, len(stats.TopPages))
	for i, p := range stats.TopPages {
		vm.TopPages[i] = templates.PageStatViewModel{Path: p.Path, Views: clampNonNeg(p.Views), Share: templates.TrafficShare(p.Views, stats.TotalViews)}
	}
	vm.LatestPages = make([]templates.LatestPageVisitViewModel, len(stats.LatestPages))
	for i, p := range stats.LatestPages {
		vm.LatestPages[i] = templates.LatestPageVisitViewModel{Path: p.Path, Timestamp: p.Timestamp, Browser: p.Browser}
	}
	vm.BrowserStats = make([]templates.DimensionStatViewModel, len(stats.BrowserStats))
	for i, s := range stats.BrowserStats {
		vm.BrowserStats[i] = templates.DimensionStatViewModel{Name: s.Name, Count: clampNonNeg(s.Count), Visitors: clampNonNeg(s.Visitors)}
	}
	vm.OSStats = make([]templates.DimensionStatViewModel, len(stats.OSStats))
	for i, s := range stats.OSStats {
		vm.OSStats[i] = templates.DimensionStatViewModel{Name: s.Name, Count: clampNonNeg(s.Count), Visitors: clampNonNeg(s.Visitors)}
	}
	vm.DeviceStats = make([]templates.DimensionStatViewModel, len(stats.DeviceStats))
	for i, s := range stats.DeviceStats {
		vm.DeviceStats[i] = templates.DimensionStatViewModel{Name: s.Name, Count: clampNonNeg(s.Count), Visitors: clampNonNeg(s.Visitors)}
	}
	vm.ReferrerStats = make([]templates.DimensionStatViewModel, len(stats.ReferrerStats))
	for i, s := range stats.ReferrerStats {
		vm.ReferrerStats[i] = templates.DimensionStatViewModel{Name: s.Name, Count: clampNonNeg(s.Count), Visitors: clampNonNeg(s.Visitors)}
	}
	vm.ScreenSizeStats = make([]templates.DimensionStatViewModel, len(stats.ScreenSizeStats))
	for i, s := range stats.ScreenSizeStats {
		vm.ScreenSizeStats[i] = templates.DimensionStatViewModel{Name: s.Name, Count: clampNonNeg(s.Count), Visitors: clampNonNeg(s.Visitors)}
	}
	vm.CountryStats = make([]templates.DimensionStatViewModel, len(stats.CountryStats))
	for i, s := range stats.CountryStats {
		vm.CountryStats[i] = templates.DimensionStatViewModel{Name: s.Name, Count: clampNonNeg(s.Count), Visitors: clampNonNeg(s.Visitors)}
	}
	vm.UTMMediumStats = make([]templates.DimensionStatViewModel, len(stats.UTMMediumStats))
	for i, s := range stats.UTMMediumStats {
		vm.UTMMediumStats[i] = templates.DimensionStatViewModel{Name: s.Name, Count: clampNonNeg(s.Count), Visitors: clampNonNeg(s.Visitors)}
	}
	vm.UTMCampaignStats = make([]templates.DimensionStatViewModel, len(stats.UTMCampaignStats))
	for i, s := range stats.UTMCampaignStats {
		vm.UTMCampaignStats[i] = templates.DimensionStatViewModel{Name: s.Name, Count: clampNonNeg(s.Count), Visitors: clampNonNeg(s.Visitors)}
	}
	vm.UTMContentStats = make([]templates.DimensionStatViewModel, len(stats.UTMContentStats))
	for i, s := range stats.UTMContentStats {
		vm.UTMContentStats[i] = templates.DimensionStatViewModel{Name: s.Name, Count: clampNonNeg(s.Count), Visitors: clampNonNeg(s.Visitors)}
	}
	vm.UTMTermStats = make([]templates.DimensionStatViewModel, len(stats.UTMTermStats))
	for i, s := range stats.UTMTermStats {
		vm.UTMTermStats[i] = templates.DimensionStatViewModel{Name: s.Name, Count: clampNonNeg(s.Count), Visitors: clampNonNeg(s.Visitors)}
	}
	vm.DailyViews = make([]templates.DailyViewViewModel, len(stats.DailyViews))
	for i, v := range stats.DailyViews {
		vm.DailyViews[i] = templates.DailyViewViewModel{Date: v.Date, Views: clampNonNeg(v.Views), Missing: v.Missing}
	}
	vm.DailyUniqueVisitors = make([]templates.DailyViewViewModel, len(stats.DailyUniqueVisitors))
	for i, v := range stats.DailyUniqueVisitors {
		vm.DailyUniqueVisitors[i] = templates.DailyViewViewModel{Date: v.Date, Views: clampNonNeg(v.Views), Missing: v.Missing}
	}
	vm.DailyAvgDuration = make([]templates.DailyViewViewModel, len(stats.DailyAvgDuration))
	for i, v := range stats.DailyAvgDuration {
		vm.DailyAvgDuration[i] = templates.DailyViewViewModel{Date: v.Date, Views: clampNonNeg(v.Views), Missing: v.Missing}
	}
	vm.DailyAvgScrollDepth = make([]templates.DailyViewViewModel, len(stats.DailyAvgScrollDepth))
	for i, v := range stats.DailyAvgScrollDepth {
		vm.DailyAvgScrollDepth[i] = templates.DailyViewViewModel{Date: v.Date, Views: clampNonNeg(v.Views), Missing: v.Missing}
	}
	vm.TotalPagePaths = stats.TotalPagePaths
	if stats.Coverage != nil {
		c := stats.Coverage
		vm.Coverage = &templates.VisitorCoverageViewModel{KnownCountryViews: c.KnownCountryViews, IdentifiedViews: c.IdentifiedViews, IdentifiedPages: c.IdentifiedPages, EngagedPages: c.EngagedPages, DurationSamples: c.DurationSamples}
		vm.ReferrerStats = visitorShareRows(vm.ReferrerStats, stats.TotalViews, c.UnknownSourceViews)
		vm.CountryStats = visitorShareRows(vm.CountryStats, stats.TotalViews, stats.TotalViews-c.KnownCountryViews)
	}

	return vm
}

// convertPageBreakdownToViewModel converts PageBreakdown to templates.PageBreakdownViewModel.
func convertPageBreakdownToViewModel(pb *PageBreakdown) *templates.PageBreakdownViewModel {
	vm := &templates.PageBreakdownViewModel{
		Path:           pb.Path,
		TotalViews:     clampNonNeg(pb.TotalViews),
		UniqueVisitors: clampNonNeg(pb.UniqueVisitors),
		AvgDuration:    clampNonNeg(pb.AvgDuration),
		AvgScrollDepth: clampNonNeg(pb.AvgScrollDepth),
	}
	vm.BrowserStats = make([]templates.DimensionStatViewModel, len(pb.BrowserStats))
	for i, s := range pb.BrowserStats {
		vm.BrowserStats[i] = templates.DimensionStatViewModel{Name: s.Name, Count: clampNonNeg(s.Count), Visitors: clampNonNeg(s.Visitors)}
	}
	vm.OSStats = make([]templates.DimensionStatViewModel, len(pb.OSStats))
	for i, s := range pb.OSStats {
		vm.OSStats[i] = templates.DimensionStatViewModel{Name: s.Name, Count: clampNonNeg(s.Count), Visitors: clampNonNeg(s.Visitors)}
	}
	vm.DeviceStats = make([]templates.DimensionStatViewModel, len(pb.DeviceStats))
	for i, s := range pb.DeviceStats {
		vm.DeviceStats[i] = templates.DimensionStatViewModel{Name: s.Name, Count: clampNonNeg(s.Count), Visitors: clampNonNeg(s.Visitors)}
	}
	vm.ReferrerStats = make([]templates.DimensionStatViewModel, len(pb.ReferrerStats))
	for i, s := range pb.ReferrerStats {
		vm.ReferrerStats[i] = templates.DimensionStatViewModel{Name: s.Name, Count: clampNonNeg(s.Count), Visitors: clampNonNeg(s.Visitors)}
	}
	vm.ScreenSizeStats = make([]templates.DimensionStatViewModel, len(pb.ScreenSizeStats))
	for i, s := range pb.ScreenSizeStats {
		vm.ScreenSizeStats[i] = templates.DimensionStatViewModel{Name: s.Name, Count: clampNonNeg(s.Count), Visitors: clampNonNeg(s.Visitors)}
	}
	vm.CountryStats = make([]templates.DimensionStatViewModel, len(pb.CountryStats))
	for i, s := range pb.CountryStats {
		vm.CountryStats[i] = templates.DimensionStatViewModel{Name: s.Name, Count: clampNonNeg(s.Count), Visitors: clampNonNeg(s.Visitors)}
	}
	vm.UTMMediumStats = make([]templates.DimensionStatViewModel, len(pb.UTMMediumStats))
	for i, s := range pb.UTMMediumStats {
		vm.UTMMediumStats[i] = templates.DimensionStatViewModel{Name: s.Name, Count: clampNonNeg(s.Count), Visitors: clampNonNeg(s.Visitors)}
	}
	vm.UTMCampaignStats = make([]templates.DimensionStatViewModel, len(pb.UTMCampaignStats))
	for i, s := range pb.UTMCampaignStats {
		vm.UTMCampaignStats[i] = templates.DimensionStatViewModel{Name: s.Name, Count: clampNonNeg(s.Count), Visitors: clampNonNeg(s.Visitors)}
	}
	vm.UTMContentStats = make([]templates.DimensionStatViewModel, len(pb.UTMContentStats))
	for i, s := range pb.UTMContentStats {
		vm.UTMContentStats[i] = templates.DimensionStatViewModel{Name: s.Name, Count: clampNonNeg(s.Count), Visitors: clampNonNeg(s.Visitors)}
	}
	vm.UTMTermStats = make([]templates.DimensionStatViewModel, len(pb.UTMTermStats))
	for i, s := range pb.UTMTermStats {
		vm.UTMTermStats[i] = templates.DimensionStatViewModel{Name: s.Name, Count: clampNonNeg(s.Count), Visitors: clampNonNeg(s.Visitors)}
	}
	return vm
}

// convertBotStatsToViewModel converts BotStats to templates.BotStatsViewModel.
func convertBotStatsToViewModel(stats *BotStats) *templates.BotStatsViewModel {
	vm := &templates.BotStatsViewModel{
		ChartRange:  stats.ChartRange,
		Period:      stats.Period,
		TotalVisits: clampNonNeg(stats.TotalVisits),
	}

	vm.TopBots = make([]templates.DimensionStatViewModel, len(stats.TopBots))
	for i, b := range stats.TopBots {
		vm.TopBots[i] = templates.DimensionStatViewModel{Name: b.Name, Count: clampNonNeg(b.Count)}
	}
	vm.TopPages = make([]templates.PageStatViewModel, len(stats.TopPages))
	for i, p := range stats.TopPages {
		vm.TopPages[i] = templates.PageStatViewModel{Path: p.Path, Views: clampNonNeg(p.Views)}
	}
	vm.DailyVisits = make([]templates.DailyViewViewModel, len(stats.DailyVisits))
	for i, v := range stats.DailyVisits {
		vm.DailyVisits[i] = templates.DailyViewViewModel{Date: v.Date, Views: clampNonNeg(v.Views)}
	}

	return vm
}

// ChartPoint represents a single data point for chart rendering.
type ChartPoint struct {
	X string `json:"x"`
	Y int    `json:"y"`
}

// ConsolidatedSiteStats holds chart and summary data for one site in a consolidated view.
type ConsolidatedSiteStats struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Chart       []ChartPoint `json:"chart"`
	Visitors    int          `json:"visitors"`
	Views       int          `json:"views"`
	AvgDuration int          `json:"avg_duration"`
	AvgScroll   int          `json:"avg_scroll"`
}

// getPublicSite fetches a site by path param and checks it's public.
func (h *Handler) getPublicSite(c echo.Context) (*Site, error) {
	siteID := c.Param("id")
	if siteID == "" {
		return nil, fmt.Errorf("missing site id")
	}
	site, err := h.userDB.GetSite(siteID)
	if err != nil || site == nil {
		return nil, fmt.Errorf("site not found")
	}
	if !site.Public {
		return nil, fmt.Errorf("not public")
	}
	return site, nil
}

// parseStatsFiltersFromQuery extracts a StatsFilters from request query params.
func parseStatsFiltersFromQuery(c echo.Context) StatsFilters { return statsFilters(c.QueryParam) }

func statsFilters(get func(string) string) StatsFilters {
	return StatsFilters{
		Path:        get("path"),
		Browser:     get("browser"),
		OS:          get("os"),
		Device:      get("device"),
		Referrer:    get("referrer"),
		Country:     get("country"),
		ScreenSize:  get("screen_size"),
		UTMSource:   get("utm_source"),
		UTMMedium:   get("utm_medium"),
		UTMCampaign: get("utm_campaign"),
		UTMContent:  get("utm_content"),
		UTMTerm:     get("utm_term"),
		Match:       get("match"),
	}
}

// goalConfigSummary renders a short human-readable summary of a goal's config.
func goalConfigSummary(g *GoalDefinition) string {
	switch g.Kind {
	case GoalKindPageview:
		var cfg PageviewGoalConfig
		if err := json.Unmarshal([]byte(g.Config), &cfg); err != nil {
			return "(invalid config)"
		}
		op := cfg.MatchOp
		if op == "" {
			op = "eq"
		}
		return "path " + op + " " + cfg.Path
	case GoalKindEvent:
		var cfg EventGoalConfig
		if err := json.Unmarshal([]byte(g.Config), &cfg); err != nil {
			return "(invalid config)"
		}
		summary := "event = " + cfg.EventName
		for _, pf := range cfg.PropFilters {
			op := pf.Op
			if op == "" {
				op = "eq"
			}
			summary += ", " + pf.Key + " " + op + " " + pf.Value
		}
		return summary
	}
	return ""
}

func formatDuration(seconds int) string {
	if seconds < 60 {
		return fmt.Sprintf("%ds", seconds)
	}
	if seconds < 3600 {
		return fmt.Sprintf("%dm %ds", seconds/60, seconds%60)
	}
	return fmt.Sprintf("%dh %dm", seconds/3600, (seconds%3600)/60)
}

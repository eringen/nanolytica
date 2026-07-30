package main

import (
	"context"
	"encoding/csv"
	"fmt"
	"github.com/eringen/nanolytica/templates"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DashboardHTML serves the dashboard page.
func (h *Handler) DashboardHTML(c echo.Context) error {
	teamID := getTeamID(c)
	user, err := h.userDB.GetUserByID(getUserID(c))
	if err != nil || user == nil {
		clearSessionCookie(c)
		return c.Redirect(http.StatusSeeOther, "/login")
	}

	sites, err := h.userDB.ListSites(teamID)
	if err != nil {
		sites = []Site{}
	}

	combinedViews, err := h.userDB.ListCombinedViews(teamID)
	if err != nil {
		combinedViews = []CombinedView{}
	}

	currentSiteID := c.QueryParam("site")
	if currentSiteID == "" && len(sites) > 0 {
		currentSiteID = sites[0].ID
	}

	// Convert to view models
	siteVMs := make([]templates.SiteViewModel, len(sites))
	for i, s := range sites {
		siteVMs[i] = templates.SiteViewModel{ID: s.ID, Name: s.Name, Type: s.Type, Platform: s.Platform, Public: s.Public}
	}
	cvVMs := make([]templates.CombinedViewViewModel, len(combinedViews))
	for i, cv := range combinedViews {
		cvVMs[i] = templates.CombinedViewViewModel{ID: cv.ID, Name: cv.Name, SiteIDs: cv.SiteIDs}
	}

	return templates.Dashboard(settingsDisplayName(user), user.Email, siteVMs, cvVMs, currentSiteID, getCSRFToken(c), user.EmailVerified, user.Theme, user.ChartMetrics, user.Timezone, h.version, h.commit, h.deployDate, verifyDeadline(user)).Render(c.Request().Context(), c.Response())
}

// GetStatsFragment returns HTML fragment for visitor stats.
func (h *Handler) GetStatsFragment(c echo.Context) error {
	site, err := h.getCurrentSite(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "No site selected")
	}

	from, to, days, hourly, monthly, loc, err := resolveTimeRange(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "Invalid date range")
	}

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	topN := parseTopN(c.QueryParam("limit"))
	filters := parseStatsFiltersFromQuery(c)
	stats, err := h.store.GetStats(ctx, site.ID, from, to, hourly, monthly, topN, filters, tzName(loc), true)
	if err != nil {
		slog.Error("failed to get stats", "site_id", site.ID, "error", err)
		return fragmentError(c, http.StatusInternalServerError, "Failed to load visitor statistics")
	}

	realtime, _ := h.store.GetRealtimeVisitors(ctx, site.ID)

	realtimeMode := c.QueryParam("period") == "realtime"
	statsVM := h.statsViewModel(ctx, stats, site.ID, from, to, filters, realtimeMode, hourly, monthly)
	component := templates.StatsFragment(statsVM, realtime, days, hourly, monthly, realtimeMode, site.Type)
	return component.Render(c.Request().Context(), c.Response())
}

// GetBotStatsFragment returns HTML fragment for bot stats.
func (h *Handler) GetBotStatsFragment(c echo.Context) error {
	site, err := h.getCurrentSite(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "No site selected")
	}

	from, to, days, hourly, monthly, loc, err := resolveTimeRange(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "Invalid date range")
	}

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	topN := parseTopN(c.QueryParam("limit"))
	stats, err := h.store.GetBotStats(ctx, site.ID, from, to, hourly, monthly, topN, tzName(loc), true)
	if err != nil {
		slog.Error("failed to get bot stats", "site_id", site.ID, "error", err)
		return fragmentError(c, http.StatusInternalServerError, "Failed to load bot statistics")
	}

	statsVM := convertBotStatsToViewModel(stats)
	component := templates.BotStatsFragment(statsVM, days, hourly, monthly)
	return component.Render(c.Request().Context(), c.Response())
}

// GetPageBreakdownFragment returns HTML fragment for per-page breakdown.
func (h *Handler) GetPageBreakdownFragment(c echo.Context) error {
	site, err := h.getCurrentSite(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "No site selected")
	}

	path := c.QueryParam("path")
	if path == "" {
		return fragmentError(c, http.StatusBadRequest, "No page specified")
	}

	from, to, _, _, _, _, err2 := resolveTimeRange(c)
	if err2 != nil {
		return fragmentError(c, http.StatusBadRequest, "Invalid date range")
	}

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	pb, err := h.store.GetPageBreakdown(ctx, site.ID, path, from, to)
	if err != nil {
		slog.Error("failed to get page breakdown", "site_id", site.ID, "path", path, "error", err)
		return fragmentError(c, http.StatusInternalServerError, "Failed to load page breakdown")
	}

	vm := convertPageBreakdownToViewModel(pb)
	component := templates.PageBreakdownFragment(vm)
	return component.Render(c.Request().Context(), c.Response())
}

// Hugging Face weight downloads redirect to regional CDN hosts.
const reportModelSources = "https://huggingface.co https://*.huggingface.co https://*.xethub.hf.co https://*.cdn.hf.co https://raw.githubusercontent.com"

// Workers use their response CSP rather than the dashboard document's CSP.
func serveReportWorker(c echo.Context) error {
	c.Response().Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-eval' 'wasm-unsafe-eval'; connect-src 'self' "+reportModelSources)
	c.Response().Header().Set("Cross-Origin-Embedder-Policy", "require-corp")
	return c.File("static/js/report-worker.bundle.js")
}

// GetReportsFragment returns the local report generator.
func (h *Handler) GetReportsFragment(c echo.Context) error {
	site, err := h.getCurrentSite(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "No site selected")
	}
	return templates.ReportsFragment(site.Name, site.Type).Render(c.Request().Context(), c.Response())
}

// GetSetupFragment returns HTML fragment for setup tab.
func (h *Handler) GetSetupFragment(c echo.Context) error {
	site, err := h.getCurrentSite(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "No site selected")
	}
	origin := c.Scheme() + "://" + c.Request().Host
	currency := site.Currency
	if currency == "" {
		currency = "USD"
	}
	component := templates.SetupContent(origin, site.ID, site.Name, site.Type, site.Platform, site.Public, currency, site.TrackOutbound, site.TrackDownloads, site.Track404)
	return component.Render(c.Request().Context(), c.Response())
}

// ExportStatsCSV returns visitor stats as a CSV download.
func (h *Handler) ExportStatsCSV(c echo.Context) error {
	site, err := h.getCurrentSite(c)
	if err != nil {
		return jsonError(c, http.StatusBadRequest, "No site selected")
	}

	period := c.QueryParam("period")
	from, to, _, hourly, monthly, loc, err2 := resolveTimeRange(c)
	if err2 != nil {
		return jsonError(c, http.StatusBadRequest, "Invalid date range")
	}
	if period == "" {
		period = "week"
	}

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	topN := parseTopN(c.QueryParam("limit"))
	stats, err := h.store.GetStats(ctx, site.ID, from, to, hourly, monthly, topN, parseStatsFiltersFromQuery(c), tzName(loc))
	if err != nil {
		slog.Error("export stats failed", "site_id", site.ID, "error", err)
		return jsonError(c, http.StatusInternalServerError, "Failed to export statistics")
	}

	// Sanitize period for Content-Disposition header to prevent CRLF injection
	safePeriod := "export"
	switch period {
	case "today", "week", "month", "year", "custom":
		safePeriod = period
	}
	c.Response().Header().Set("Content-Type", "text/csv")
	c.Response().Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=visitors_%s.csv", safePeriod))
	c.Response().WriteHeader(http.StatusOK)

	w := csv.NewWriter(c.Response())
	w.Write([]string{"# Summary"})
	w.Write([]string{"Period", stats.Period})
	w.Write([]string{"Unique Visitors", strconv.Itoa(stats.UniqueVisitors)})
	w.Write([]string{"Total Views", strconv.Itoa(stats.TotalViews)})
	writeVisitorMetricsCSV(w, stats, from, to)
	w.Write([]string{"Avg Measured Engagement (sec)", csvMeasured(stats.AvgDuration, stats.DurationSamples)})
	w.Write([]string{"Avg Scroll Depth (%)", csvMeasured(stats.AvgScrollDepth, stats.ScrollSamples)})
	w.Write([]string{})
	w.Write([]string{"# Views Over Time"})
	w.Write([]string{"Date", "Views"})
	for _, v := range stats.DailyViews {
		w.Write([]string{v.Date, strconv.Itoa(v.Views)})
	}
	isNative := site.Type == "native"
	w.Write([]string{})
	if isNative {
		w.Write([]string{"# Top Screens"})
	} else {
		w.Write([]string{"# Top Pages"})
	}
	w.Write([]string{"Path", "Views"})
	for _, p := range stats.TopPages {
		w.Write([]string{p.Path, strconv.Itoa(p.Views)})
	}
	w.Write([]string{})
	if isNative {
		w.Write([]string{"# App Versions"})
		w.Write([]string{"App Version", "Count"})
	} else {
		w.Write([]string{"# Browsers"})
		w.Write([]string{"Browser", "Count"})
	}
	for _, s := range stats.BrowserStats {
		w.Write([]string{s.Name, strconv.Itoa(s.Count)})
	}
	w.Write([]string{})
	w.Write([]string{"# Operating Systems"})
	w.Write([]string{"OS", "Count"})
	for _, s := range stats.OSStats {
		w.Write([]string{s.Name, strconv.Itoa(s.Count)})
	}
	w.Write([]string{})
	w.Write([]string{"# Devices"})
	w.Write([]string{"Device", "Count"})
	for _, s := range stats.DeviceStats {
		w.Write([]string{s.Name, strconv.Itoa(s.Count)})
	}
	if !isNative {
		w.Write([]string{})
		w.Write([]string{"# Referrers"})
		w.Write([]string{"Referrer", "Count"})
		for _, s := range stats.ReferrerStats {
			w.Write([]string{s.Name, strconv.Itoa(s.Count)})
		}
	}
	w.Write([]string{})
	w.Write([]string{"# Screen Sizes"})
	w.Write([]string{"Screen Size", "Count"})
	for _, s := range stats.ScreenSizeStats {
		w.Write([]string{s.Name, strconv.Itoa(s.Count)})
	}
	w.Write([]string{})
	w.Write([]string{"# Locations"})
	w.Write([]string{"Country", "Count"})
	for _, s := range stats.CountryStats {
		w.Write([]string{s.Name, strconv.Itoa(s.Count)})
	}
	if len(stats.UTMMediumStats) > 0 {
		w.Write([]string{})
		w.Write([]string{"# UTM Medium"})
		w.Write([]string{"Medium", "Count"})
		for _, s := range stats.UTMMediumStats {
			w.Write([]string{s.Name, strconv.Itoa(s.Count)})
		}
	}
	if len(stats.UTMCampaignStats) > 0 {
		w.Write([]string{})
		w.Write([]string{"# UTM Campaign"})
		w.Write([]string{"Campaign", "Count"})
		for _, s := range stats.UTMCampaignStats {
			w.Write([]string{s.Name, strconv.Itoa(s.Count)})
		}
	}
	if len(stats.UTMContentStats) > 0 {
		w.Write([]string{})
		w.Write([]string{"# UTM Content"})
		w.Write([]string{"Content", "Count"})
		for _, s := range stats.UTMContentStats {
			w.Write([]string{s.Name, strconv.Itoa(s.Count)})
		}
	}
	if len(stats.UTMTermStats) > 0 {
		w.Write([]string{})
		w.Write([]string{"# UTM Term"})
		w.Write([]string{"Term", "Count"})
		for _, s := range stats.UTMTermStats {
			w.Write([]string{s.Name, strconv.Itoa(s.Count)})
		}
	}
	writeVisitorTimingCSV(ctx, w, h.store, site.ID, from, to, parseStatsFiltersFromQuery(c))
	writeVisitorSharesCSV(w, stats)
	writeGoalCompletionsSection(w, h, c, site, from, to)
	w.Flush()
	return nil
}

// buildReportData assembles the compact JSON payload consumed by the in-browser
// report generator. Shared between authenticated and public dashboard handlers.
func (h *Handler) buildReportData(c echo.Context, site *Site) (*reportData, int, string) {
	period, _, _, _ := parsePeriod(c.QueryParam("period"))
	from, to, _, hourly, monthly, loc, err := resolveTimeRange(c)
	if err != nil {
		return nil, http.StatusBadRequest, "Invalid date range: " + err.Error()
	}
	filters := parseStatsFiltersFromQuery(c)

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	// The browser further reduces breakdowns to fit the local model.
	stats, err := h.store.GetStats(ctx, site.ID, from, to, hourly, monthly, 10, filters, tzName(loc))
	if err != nil {
		slog.Error("report data failed", "site_id", site.ID, "error", err)
		return nil, http.StatusInternalServerError, "Failed to load report data"
	}

	timing, timingErr := h.store.GetReportTiming(ctx, site.ID, from, to, filters, tzName(loc))
	if timingErr != nil {
		slog.Error("report timing failed", "site_id", site.ID, "error", timingErr)
	}

	var goalRows []reportGoalRow
	if goals, gerr := h.userDB.ListGoals(site.TeamID, site.ID); gerr == nil && len(goals) > 0 {
		for i := range goals {
			g := &goals[i]
			gs, statsErr := h.store.GetGoalStats(ctx, site.ID, g, from, to, filters)
			if statsErr != nil {
				slog.Error("report goal stats failed", "goal_id", g.ID, "error", statsErr)
				continue
			}
			goalRows = append(goalRows, reportGoalRow{
				Name:           g.Name,
				Kind:           string(g.Kind),
				Completions:    gs.Completions,
				UniqueVisitors: gs.UniqueVisitors,
				ConversionRate: gs.ConversionRate,
				Revenue:        gs.RevenueTotal,
			})
		}
	}

	payload := &reportData{
		PeriodLabel: period,
		From:        from.Format(time.RFC3339),
		To:          to.Format(time.RFC3339),
		Stats:       stats,
		Goals:       goalRows,
		Timing:      timing,
	}
	payload.Site.Name = site.Name
	payload.Site.Type = site.Type
	payload.Site.Currency = site.Currency
	if payload.Site.Currency == "" {
		payload.Site.Currency = "USD"
	}
	return payload, http.StatusOK, ""
}

// GetReportDataJSON returns visitor stats as a compact JSON payload for the
// in-browser report generator. Mirrors ExportStatsCSV's data-gathering logic.
func (h *Handler) GetReportDataJSON(c echo.Context) error {
	site, err := h.getCurrentSite(c)
	if err != nil {
		return jsonError(c, http.StatusBadRequest, "No site selected")
	}
	payload, status, msg := h.buildReportData(c, site)
	if payload == nil {
		return jsonError(c, status, msg)
	}
	return c.JSON(http.StatusOK, payload)
}

// applyDeltasToViewModel queries the previous period and sets delta fields on the view model.
func (h *Handler) applyDeltasToViewModel(ctx context.Context, vm *templates.StatsViewModel, stats *Stats, siteID string, from, to time.Time, filters StatsFilters) {
	duration := to.Sub(from)
	prevFrom := from.Add(-duration)
	prev, err := h.store.GetHeadlineStats(ctx, siteID, prevFrom, from, filters)
	if err != nil {
		return // silently skip comparison on error
	}
	vm.HasDelta = true
	vm.Previous = convertStatsToViewModel(&Stats{TotalViews: prev.TotalViews, UniqueVisitors: prev.UniqueVisitors, AvgDuration: prev.AvgDuration, AvgScrollDepth: prev.AvgScrollDepth, DurationSamples: prev.DurationSamples, ScrollSamples: prev.ScrollSamples})
	vm.PreviousRange = prevFrom.Format("2006-01-02 15:04 MST") + " → " + from.Format("2006-01-02 15:04 MST") + " (end exclusive)"
	vm.VisitorsDelta = computeDeltaPct(stats.UniqueVisitors, prev.UniqueVisitors)
	vm.ViewsDelta = computeDeltaPct(stats.TotalViews, prev.TotalViews)
	vm.DurationDelta = computeDeltaPct(stats.AvgDuration, prev.AvgDuration)
	vm.ScrollDelta = computeDeltaPct(stats.AvgScrollDepth, prev.AvgScrollDepth)
}

// GetOverviewFragment returns the "My Sites" overview as an HTML fragment.
func (h *Handler) GetOverviewFragment(c echo.Context) error {
	teamID := getTeamID(c)

	sites, err := h.userDB.ListSites(teamID)
	if err != nil {
		return fragmentError(c, http.StatusInternalServerError, "Failed to load sites")
	}

	combinedViews, err := h.userDB.ListCombinedViews(teamID)
	if err != nil {
		combinedViews = []CombinedView{}
	}

	// Fetch stats for each site (last 24h)
	loc := loadTimezone(c.QueryParam("tz"))
	tz := tzName(loc)
	from, to := periodTimeRange(1, true, loc)
	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	type result struct {
		site  *Site
		stats *Stats
		err   error
	}
	results := make([]result, len(sites))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8) // limit concurrent SQLite queries

	for i := range sites {
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int) {
			defer func() { <-sem }()
			defer wg.Done()
			stats, statsErr := h.store.GetStats(ctx, sites[idx].ID, from, to, true, false, 0, StatsFilters{}, tz, true)
			results[idx] = result{site: &sites[idx], stats: stats, err: statsErr}
		}(i)
	}
	wg.Wait()

	siteVMs := make([]templates.OverviewSiteViewModel, 0, len(sites))
	for _, r := range results {
		if r.err != nil || r.stats == nil {
			siteVMs = append(siteVMs, templates.OverviewSiteViewModel{
				ID:       r.site.ID,
				Name:     r.site.Name,
				Type:     r.site.Type,
				Platform: r.site.Platform,
			})
			continue
		}
		chartJSON := denseChartJSON(r.stats.DailyViews)
		siteVMs = append(siteVMs, templates.OverviewSiteViewModel{
			ID:          r.site.ID,
			Name:        r.site.Name,
			Type:        r.site.Type,
			Platform:    r.site.Platform,
			Visitors:    clampNonNeg(r.stats.UniqueVisitors),
			Views:       clampNonNeg(r.stats.TotalViews),
			AvgDuration: clampNonNeg(r.stats.AvgDuration),
			ChartData:   string(chartJSON),
		})
	}

	cvVMs := make([]templates.OverviewCombinedViewModel, len(combinedViews))
	for i, cv := range combinedViews {
		cvVMs[i] = templates.OverviewCombinedViewModel{ID: cv.ID, Name: cv.Name, NumSites: len(cv.SiteIDs)}
	}

	return templates.OverviewFragment(siteVMs, cvVMs).Render(c.Request().Context(), c.Response())
}

// GetConsolidatedStats returns combined stats for multiple sites as JSON.
func (h *Handler) GetConsolidatedStats(c echo.Context) error {
	teamID := getTeamID(c)
	sitesParam := c.QueryParam("sites")
	if sitesParam == "" {
		return jsonError(c, http.StatusBadRequest, "sites parameter is required")
	}

	siteIDs := strings.Split(sitesParam, ",")
	if len(siteIDs) < 1 || len(siteIDs) > 20 {
		return jsonError(c, http.StatusBadRequest, "provide 1 to 20 site IDs")
	}

	for _, id := range siteIDs {
		if _, err := uuid.Parse(id); err != nil {
			return jsonError(c, http.StatusBadRequest, "invalid site ID: "+id)
		}
	}

	from, to, _, hourly, monthly, loc, err := resolveTimeRange(c)
	if err != nil {
		return jsonError(c, http.StatusBadRequest, "invalid date range")
	}
	tz := tzName(loc)

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	topN := parseTopN(c.QueryParam("limit"))

	type result struct {
		site  *Site
		stats *Stats
		err   error
	}

	results := make([]result, len(siteIDs))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8) // limit concurrent SQLite queries

	for i, siteID := range siteIDs {
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int, sid string) {
			defer func() { <-sem }()
			defer wg.Done()
			site, siteErr := h.userDB.GetSite(sid)
			if siteErr != nil || site == nil || site.TeamID != teamID {
				results[idx] = result{err: fmt.Errorf("not authorized")}
				return
			}
			stats, statsErr := h.store.GetStats(ctx, sid, from, to, hourly, monthly, topN, StatsFilters{}, tz)
			results[idx] = result{site: site, stats: stats, err: statsErr}
		}(i, siteID)
	}

	wg.Wait()

	sites := make([]ConsolidatedSiteStats, 0, len(siteIDs))
	for _, r := range results {
		if r.err != nil || r.stats == nil {
			continue
		}
		chart := make([]ChartPoint, len(r.stats.DailyViews))
		for j, dv := range r.stats.DailyViews {
			chart[j] = ChartPoint{X: templates.FormatChartLabel(dv.Date), Y: dv.Views}
		}
		sites = append(sites, ConsolidatedSiteStats{
			ID:          r.site.ID,
			Name:        r.site.Name,
			Chart:       chart,
			Visitors:    clampNonNeg(r.stats.UniqueVisitors),
			Views:       clampNonNeg(r.stats.TotalViews),
			AvgDuration: clampNonNeg(r.stats.AvgDuration),
			AvgScroll:   clampNonNeg(r.stats.AvgScrollDepth),
		})
	}

	return c.JSON(http.StatusOK, map[string]any{"sites": sites})
}

// GetTopPagesFragment returns a paginated HTML fragment of top pages.
func (h *Handler) GetTopPagesFragment(c echo.Context) error {
	site, err := h.getCurrentSite(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "No site selected")
	}

	from, to, _, _, _, _, err := resolveTimeRange(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "Invalid date range")
	}

	limit := 10
	if l, err := strconv.Atoi(c.QueryParam("limit")); err == nil && l > 0 && l <= 100 {
		limit = l
	}
	page := 1
	if p, err := strconv.Atoi(c.QueryParam("page")); err == nil && p > 0 {
		page = p
	}
	offset := (page - 1) * limit

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	filters := parseStatsFiltersFromQuery(c)

	pages, total, err := h.store.GetTopPages(ctx, site.ID, from, to, limit, offset, filters)
	if err != nil {
		slog.Error("failed to get top pages", "site_id", site.ID, "error", err)
		return fragmentError(c, http.StatusInternalServerError, "Failed to load top pages")
	}

	pagesVM := make([]templates.PageStatViewModel, len(pages))
	viewTotal, err := h.store.pageviewTotal(ctx, site.ID, from, to, filters)
	if err != nil {
		return fragmentError(c, http.StatusInternalServerError, "Failed to load page shares")
	}
	for i, p := range pages {
		pagesVM[i] = templates.PageStatViewModel{Path: p.Path, Views: p.Views, Share: templates.TrafficShare(p.Views, viewTotal)}
	}

	totalPages := (total + limit - 1) / limit
	component := templates.TopPagesSection(pagesVM, page, totalPages, total, site.Type)
	return component.Render(c.Request().Context(), c.Response())
}

// GetPagePathsAPI returns page paths matching a search query as JSON.
func (h *Handler) GetPagePathsAPI(c echo.Context) error {
	site, err := h.getCurrentSite(c)
	if err != nil {
		return jsonError(c, http.StatusBadRequest, "No site selected")
	}

	from, to, _, _, _, _, err := resolveTimeRange(c)
	if err != nil {
		return jsonError(c, http.StatusBadRequest, "Invalid date range")
	}

	search := c.QueryParam("q")
	limit := 20
	if l, err := strconv.Atoi(c.QueryParam("limit")); err == nil && l > 0 && l <= 50 {
		limit = l
	}

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	paths, err := h.store.GetPagePaths(ctx, site.ID, from, to, search, limit)
	if err != nil {
		slog.Error("failed to get page paths", "site_id", site.ID, "error", err)
		return jsonError(c, http.StatusInternalServerError, "Failed to search pages")
	}

	return c.JSON(http.StatusOK, paths)
}

// GetDimensionValuesAPI returns dimension values matching a search query as JSON.
func (h *Handler) GetDimensionValuesAPI(c echo.Context) error {
	site, err := h.getCurrentSite(c)
	if err != nil {
		return jsonError(c, http.StatusBadRequest, "No site selected")
	}

	from, to, _, _, _, _, err := resolveTimeRange(c)
	if err != nil {
		return jsonError(c, http.StatusBadRequest, "Invalid date range")
	}

	column := c.QueryParam("dimension")
	validDims := map[string]bool{"browser": true, "os": true, "device": true, "referrer": true, "country": true, "screen_size": true}
	if !validDims[column] {
		return jsonError(c, http.StatusBadRequest, "Invalid dimension")
	}

	search := c.QueryParam("q")
	limit := 20

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	// Screen size uses computed categories instead of raw column values
	if column == "screen_size" {
		values, err := h.store.GetScreenSizeValues(ctx, site.ID, from, to, search, limit)
		if err != nil {
			slog.Error("failed to get screen size values", "site_id", site.ID, "error", err)
			return jsonError(c, http.StatusInternalServerError, "Failed to search dimension values")
		}
		return c.JSON(http.StatusOK, values)
	}

	values, err := h.store.GetDimensionValues(ctx, site.ID, from, to, column, search, limit)
	if err != nil {
		slog.Error("failed to get dimension values", "site_id", site.ID, "dimension", column, "error", err)
		return jsonError(c, http.StatusInternalServerError, "Failed to search dimension values")
	}

	return c.JSON(http.StatusOK, values)
}

// GetPagePathsFragment returns page paths matching a search query as an HTML dropdown fragment.
func (h *Handler) GetPagePathsFragment(c echo.Context) error {
	site, err := h.getCurrentSite(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "No site selected")
	}

	from, to, _, _, _, _, err := resolveTimeRange(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "Invalid date range")
	}

	search := c.QueryParam("q")
	currentFilter := c.QueryParam("current")
	limit := 20

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	paths, err := h.store.GetPagePaths(ctx, site.ID, from, to, search, limit)
	if err != nil {
		slog.Error("failed to get page paths fragment", "site_id", site.ID, "error", err)
		return fragmentError(c, http.StatusInternalServerError, "Failed to search pages")
	}

	pathsVM := make([]templates.PageStatViewModel, len(paths))
	for i, p := range paths {
		pathsVM[i] = templates.PageStatViewModel{Path: p.Path, Views: p.Views}
	}

	component := templates.PathSearchDropdown(pathsVM, currentFilter)
	return component.Render(c.Request().Context(), c.Response())
}

// GetDimensionValuesFragment returns dimension values as an HTML dropdown fragment.
func (h *Handler) GetDimensionValuesFragment(c echo.Context) error {
	site, err := h.getCurrentSite(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "No site selected")
	}

	from, to, _, _, _, _, err := resolveTimeRange(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "Invalid date range")
	}

	column := c.QueryParam("dimension")
	validDims := map[string]bool{"browser": true, "os": true, "device": true, "referrer": true, "country": true, "screen_size": true}
	if !validDims[column] {
		return fragmentError(c, http.StatusBadRequest, "Invalid dimension")
	}

	search := c.QueryParam("q")
	currentFilter := c.QueryParam("current")
	limit := 20

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	var items []templates.FilterDropdownItem

	if column == "screen_size" {
		values, err := h.store.GetScreenSizeValues(ctx, site.ID, from, to, search, limit)
		if err != nil {
			slog.Error("failed to get screen size values fragment", "site_id", site.ID, "error", err)
			return fragmentError(c, http.StatusInternalServerError, "Failed to search dimension values")
		}
		items = make([]templates.FilterDropdownItem, len(values))
		for i, v := range values {
			items[i] = templates.FilterDropdownItem{Name: v.Name, Count: v.Count}
		}
	} else {
		values, err := h.store.GetDimensionValues(ctx, site.ID, from, to, column, search, limit)
		if err != nil {
			slog.Error("failed to get dimension values fragment", "site_id", site.ID, "error", err)
			return fragmentError(c, http.StatusInternalServerError, "Failed to search dimension values")
		}
		items = make([]templates.FilterDropdownItem, len(values))
		for i, v := range values {
			items[i] = templates.FilterDropdownItem{Name: v.Name, Count: v.Count}
		}
	}

	component := templates.DimensionSearchDropdown(items, column, currentFilter)
	return component.Render(c.Request().Context(), c.Response())
}

// GetConsolidatedFragment returns combined stats for multiple sites as an HTML fragment.
func (h *Handler) GetConsolidatedFragment(c echo.Context) error {
	teamID := getTeamID(c)
	sitesParam := c.QueryParam("sites")
	if sitesParam == "" {
		return fragmentError(c, http.StatusBadRequest, "sites parameter is required")
	}

	siteIDs := strings.Split(sitesParam, ",")
	if len(siteIDs) < 1 || len(siteIDs) > 20 {
		return fragmentError(c, http.StatusBadRequest, "provide 1 to 20 site IDs")
	}

	for _, id := range siteIDs {
		if _, err := uuid.Parse(id); err != nil {
			return fragmentError(c, http.StatusBadRequest, "invalid site ID: "+id)
		}
	}

	from, to, _, hourly, monthly, loc, err := resolveTimeRange(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "invalid date range")
	}
	tz := tzName(loc)

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	topN := parseTopN(c.QueryParam("limit"))

	type result struct {
		site  *Site
		stats *Stats
		err   error
	}

	results := make([]result, len(siteIDs))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)

	for i, siteID := range siteIDs {
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int, sid string) {
			defer func() { <-sem }()
			defer wg.Done()
			site, siteErr := h.userDB.GetSite(sid)
			if siteErr != nil || site == nil || site.TeamID != teamID {
				results[idx] = result{err: fmt.Errorf("not authorized")}
				return
			}
			stats, statsErr := h.store.GetStats(ctx, sid, from, to, hourly, monthly, topN, StatsFilters{}, tz, true)
			results[idx] = result{site: site, stats: stats, err: statsErr}
		}(i, siteID)
	}

	wg.Wait()

	var siteVMs []templates.ConsolidatedSiteViewModel
	var totalVisitors, totalViews, sumDuration, sumScroll int

	for _, r := range results {
		if r.err != nil || r.stats == nil {
			continue
		}
		chartJSON := denseChartJSON(r.stats.DailyViews)
		siteVMs = append(siteVMs, templates.ConsolidatedSiteViewModel{
			ID:          r.site.ID,
			Name:        r.site.Name,
			ChartData:   string(chartJSON),
			ChartRange:  r.stats.ChartRange,
			Visitors:    clampNonNeg(r.stats.UniqueVisitors),
			Views:       clampNonNeg(r.stats.TotalViews),
			AvgDuration: clampNonNeg(r.stats.AvgDuration),
			AvgScroll:   clampNonNeg(r.stats.AvgScrollDepth),
		})
		totalVisitors += clampNonNeg(r.stats.UniqueVisitors)
		totalViews += clampNonNeg(r.stats.TotalViews)
		sumDuration += clampNonNeg(r.stats.AvgDuration)
		sumScroll += clampNonNeg(r.stats.AvgScrollDepth)
	}

	count := len(siteVMs)
	avgDuration := 0
	avgScroll := 0
	if count > 0 {
		avgDuration = sumDuration / count
		avgScroll = sumScroll / count
	}

	component := templates.ConsolidatedFragment(siteVMs, totalVisitors, totalViews, avgDuration, avgScroll)
	return component.Render(c.Request().Context(), c.Response())
}

// PublicDashboardHTML renders the public read-only dashboard.
func (h *Handler) PublicDashboardHTML(c echo.Context) error {
	site, err := h.getPublicSite(c)
	if err != nil {
		return c.String(http.StatusNotFound, "Not found")
	}
	return templates.PublicDashboard(site.Name, site.ID, site.Type, h.version, h.commit, h.deployDate).Render(c.Request().Context(), c.Response())
}

// PublicGetStatsFragment returns stats HTML fragment for a public dashboard.
func (h *Handler) PublicGetStatsFragment(c echo.Context) error {
	site, err := h.getPublicSite(c)
	if err != nil {
		return c.String(http.StatusNotFound, "Not found")
	}

	from, to, days, hourly, monthly, loc, err := resolveTimeRange(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "Invalid date range")
	}

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	topN := parseTopN(c.QueryParam("limit"))
	filters := parseStatsFiltersFromQuery(c)
	stats, err := h.store.GetStats(ctx, site.ID, from, to, hourly, monthly, topN, filters, tzName(loc), true)
	if err != nil {
		return fragmentError(c, http.StatusInternalServerError, "Failed to load visitor statistics")
	}

	realtime, _ := h.store.GetRealtimeVisitors(ctx, site.ID)
	realtimeMode := c.QueryParam("period") == "realtime"
	statsVM := h.statsViewModel(ctx, stats, site.ID, from, to, filters, realtimeMode, hourly, monthly)
	component := templates.StatsFragment(statsVM, realtime, days, hourly, monthly, realtimeMode, site.Type)
	return component.Render(c.Request().Context(), c.Response())
}

// PublicGetBotStatsFragment returns bot stats HTML fragment for a public dashboard.
func (h *Handler) PublicGetBotStatsFragment(c echo.Context) error {
	site, err := h.getPublicSite(c)
	if err != nil {
		return c.String(http.StatusNotFound, "Not found")
	}

	from, to, days, hourly, monthly, loc, err := resolveTimeRange(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "Invalid date range")
	}

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	topN := parseTopN(c.QueryParam("limit"))
	stats, err := h.store.GetBotStats(ctx, site.ID, from, to, hourly, monthly, topN, tzName(loc), true)
	if err != nil {
		return fragmentError(c, http.StatusInternalServerError, "Failed to load bot statistics")
	}

	statsVM := convertBotStatsToViewModel(stats)
	component := templates.BotStatsFragment(statsVM, days, hourly, monthly)
	return component.Render(c.Request().Context(), c.Response())
}

// PublicGetPageBreakdownFragment returns page breakdown fragment for a public dashboard.
func (h *Handler) PublicGetPageBreakdownFragment(c echo.Context) error {
	site, err := h.getPublicSite(c)
	if err != nil {
		return c.String(http.StatusNotFound, "Not found")
	}

	path := c.QueryParam("path")
	if path == "" {
		return fragmentError(c, http.StatusBadRequest, "No page specified")
	}

	from, to, _, _, _, _, err2 := resolveTimeRange(c)
	if err2 != nil {
		return fragmentError(c, http.StatusBadRequest, "Invalid date range")
	}

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	pb, err := h.store.GetPageBreakdown(ctx, site.ID, path, from, to)
	if err != nil {
		return fragmentError(c, http.StatusInternalServerError, "Failed to load page breakdown")
	}

	vm := convertPageBreakdownToViewModel(pb)
	component := templates.PageBreakdownFragment(vm)
	return component.Render(c.Request().Context(), c.Response())
}

// PublicGetTopPagesFragment returns top pages fragment for a public dashboard.
func (h *Handler) PublicGetTopPagesFragment(c echo.Context) error {
	site, err := h.getPublicSite(c)
	if err != nil {
		return c.String(http.StatusNotFound, "Not found")
	}

	from, to, _, _, _, _, err := resolveTimeRange(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "Invalid date range")
	}

	limit := 10
	if l, err := strconv.Atoi(c.QueryParam("limit")); err == nil && l > 0 && l <= 100 {
		limit = l
	}
	page := 1
	if p, err := strconv.Atoi(c.QueryParam("page")); err == nil && p > 0 {
		page = p
	}
	offset := (page - 1) * limit

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	filters := parseStatsFiltersFromQuery(c)

	pages, total, err := h.store.GetTopPages(ctx, site.ID, from, to, limit, offset, filters)
	if err != nil {
		return fragmentError(c, http.StatusInternalServerError, "Failed to load top pages")
	}

	pagesVM := make([]templates.PageStatViewModel, len(pages))
	viewTotal, err := h.store.pageviewTotal(ctx, site.ID, from, to, filters)
	if err != nil {
		return fragmentError(c, http.StatusInternalServerError, "Failed to load page shares")
	}
	for i, p := range pages {
		pagesVM[i] = templates.PageStatViewModel{Path: p.Path, Views: p.Views, Share: templates.TrafficShare(p.Views, viewTotal)}
	}

	totalPages := (total + limit - 1) / limit
	component := templates.TopPagesSection(pagesVM, page, totalPages, total, site.Type)
	return component.Render(c.Request().Context(), c.Response())
}

// PublicGetPagePathsFragment returns page path search results for a public dashboard.
func (h *Handler) PublicGetPagePathsFragment(c echo.Context) error {
	site, err := h.getPublicSite(c)
	if err != nil {
		return c.String(http.StatusNotFound, "Not found")
	}

	from, to, _, _, _, _, err := resolveTimeRange(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "Invalid date range")
	}

	search := c.QueryParam("q")
	currentFilter := c.QueryParam("current")
	limit := 20

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	paths, err := h.store.GetPagePaths(ctx, site.ID, from, to, search, limit)
	if err != nil {
		return fragmentError(c, http.StatusInternalServerError, "Failed to search pages")
	}

	pathsVM := make([]templates.PageStatViewModel, len(paths))
	for i, p := range paths {
		pathsVM[i] = templates.PageStatViewModel{Path: p.Path, Views: p.Views}
	}

	component := templates.PathSearchDropdown(pathsVM, currentFilter)
	return component.Render(c.Request().Context(), c.Response())
}

// PublicGetDimensionValuesFragment returns dimension value search results for a public dashboard.
func (h *Handler) PublicGetDimensionValuesFragment(c echo.Context) error {
	site, err := h.getPublicSite(c)
	if err != nil {
		return c.String(http.StatusNotFound, "Not found")
	}

	from, to, _, _, _, _, err := resolveTimeRange(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "Invalid date range")
	}

	column := c.QueryParam("dimension")
	validDims := map[string]bool{"browser": true, "os": true, "device": true, "referrer": true, "country": true, "screen_size": true}
	if !validDims[column] {
		return fragmentError(c, http.StatusBadRequest, "Invalid dimension")
	}

	search := c.QueryParam("q")
	currentFilter := c.QueryParam("current")
	limit := 20

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	var items []templates.FilterDropdownItem

	if column == "screen_size" {
		values, err := h.store.GetScreenSizeValues(ctx, site.ID, from, to, search, limit)
		if err != nil {
			return fragmentError(c, http.StatusInternalServerError, "Failed to search dimension values")
		}
		items = make([]templates.FilterDropdownItem, len(values))
		for i, v := range values {
			items[i] = templates.FilterDropdownItem{Name: v.Name, Count: v.Count}
		}
	} else {
		values, err := h.store.GetDimensionValues(ctx, site.ID, from, to, column, search, limit)
		if err != nil {
			return fragmentError(c, http.StatusInternalServerError, "Failed to search dimension values")
		}
		items = make([]templates.FilterDropdownItem, len(values))
		for i, v := range values {
			items[i] = templates.FilterDropdownItem{Name: v.Name, Count: v.Count}
		}
	}

	component := templates.DimensionSearchDropdown(items, column, currentFilter)
	return component.Render(c.Request().Context(), c.Response())
}

// PublicGetReportsFragment returns the in-browser AI report panel for a public dashboard.
func (h *Handler) PublicGetReportsFragment(c echo.Context) error {
	site, err := h.getPublicSite(c)
	if err != nil {
		return c.String(http.StatusNotFound, "Not found")
	}
	return templates.ReportsFragment(site.Name, site.Type).Render(c.Request().Context(), c.Response())
}

// PublicGetReportDataJSON returns the compact analytics JSON consumed by the
// in-browser AI report generator on a public dashboard.
func (h *Handler) PublicGetReportDataJSON(c echo.Context) error {
	site, err := h.getPublicSite(c)
	if err != nil {
		return c.String(http.StatusNotFound, "Not found")
	}
	payload, status, msg := h.buildReportData(c, site)
	if payload == nil {
		return jsonError(c, status, msg)
	}
	return c.JSON(http.StatusOK, payload)
}

// PublicExportStatsCSV exports stats as CSV for a public dashboard.
func (h *Handler) PublicExportStatsCSV(c echo.Context) error {
	site, err := h.getPublicSite(c)
	if err != nil {
		return c.String(http.StatusNotFound, "Not found")
	}

	period := c.QueryParam("period")
	from, to, _, hourly, monthly, loc, err2 := resolveTimeRange(c)
	if err2 != nil {
		return c.String(http.StatusBadRequest, "Invalid date range")
	}
	if period == "" {
		period = "week"
	}

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	topN := parseTopN(c.QueryParam("limit"))
	stats, err := h.store.GetStats(ctx, site.ID, from, to, hourly, monthly, topN, parseStatsFiltersFromQuery(c), tzName(loc))
	if err != nil {
		return c.String(http.StatusInternalServerError, "Failed to export statistics")
	}

	safePeriod := "export"
	switch period {
	case "today", "week", "month", "year", "custom":
		safePeriod = period
	}
	c.Response().Header().Set("Content-Type", "text/csv")
	c.Response().Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=visitors_%s.csv", safePeriod))
	c.Response().WriteHeader(http.StatusOK)

	w := csv.NewWriter(c.Response())
	w.Write([]string{"# Summary"})
	w.Write([]string{"Period", stats.Period})
	w.Write([]string{"Unique Visitors", strconv.Itoa(stats.UniqueVisitors)})
	w.Write([]string{"Total Views", strconv.Itoa(stats.TotalViews)})
	writeVisitorMetricsCSV(w, stats, from, to)
	w.Write([]string{"Avg Measured Engagement (sec)", csvMeasured(stats.AvgDuration, stats.DurationSamples)})
	w.Write([]string{"Avg Scroll Depth (%)", csvMeasured(stats.AvgScrollDepth, stats.ScrollSamples)})
	w.Write([]string{})
	w.Write([]string{"# Views Over Time"})
	w.Write([]string{"Date", "Views"})
	for _, v := range stats.DailyViews {
		w.Write([]string{v.Date, strconv.Itoa(v.Views)})
	}
	w.Write([]string{})
	w.Write([]string{"# Top Pages"})
	w.Write([]string{"Path", "Views"})
	for _, p := range stats.TopPages {
		w.Write([]string{p.Path, strconv.Itoa(p.Views)})
	}
	writeVisitorTimingCSV(ctx, w, h.store, site.ID, from, to, parseStatsFiltersFromQuery(c))
	writeVisitorSharesCSV(w, stats)
	writeGoalCompletionsSection(w, h, c, site, from, to)
	w.Flush()
	return nil
}

// statsViewModel is shared by private/public HTTP fragments and live updates.
func (h *Handler) statsViewModel(ctx context.Context, stats *Stats, siteID string, from, to time.Time, filters StatsFilters, realtime, hourly, monthly bool) *templates.StatsViewModel {
	vm := convertStatsToViewModel(stats)
	vm.RangeLabel = from.Format("2006-01-02 15:04 MST") + " → " + to.Format("2006-01-02 15:04 MST") + " (end exclusive)"
	if to.After(time.Now()) {
		vm.RangeLabel += " · current interval is incomplete"
	}
	if !realtime {
		h.applyDeltasToViewModel(ctx, vm, stats, siteID, from, to, filters)
		if vm.Previous != nil {
			if comparison, err := h.store.GetVisitorComparison(ctx, siteID, from, to, hourly, monthly, filters, tzName(from.Location()), true); err == nil {
				vm.ComparisonChart = convertStatsToViewModel(comparison)
			}
		}
		if timing, err := h.store.GetReportTiming(ctx, siteID, from, to, filters, tzName(from.Location())); err == nil {
			vm.Timing = &templates.VisitorTimingViewModel{Timezone: timing.Timezone}
			vm.Timing.Grid = visitorTimingGrid(timing)
			for _, row := range timing.HourAverages {
				vm.Timing.HourAverages = append(vm.Timing.HourAverages, templates.TimingAverageViewModel{Name: row.Name, Views: row.Views, Average: row.Average})
			}
			for _, row := range timing.WeekdayAverages {
				vm.Timing.WeekdayAverages = append(vm.Timing.WeekdayAverages, templates.TimingAverageViewModel{Name: row.Name, Views: row.Views, Average: row.Average})
			}
			for _, row := range timing.Hours {
				vm.Timing.Hours = append(vm.Timing.Hours, templates.DailyViewViewModel{Date: row.Date, Views: row.Views})
			}
			for _, row := range timing.Weekdays {
				vm.Timing.Weekdays = append(vm.Timing.Weekdays, templates.DailyViewViewModel{Date: row.Date, Views: row.Views})
			}
			for _, row := range timing.Dates {
				vm.Timing.Dates = append(vm.Timing.Dates, templates.DailyViewViewModel{Date: row.Date, Views: row.Views})
			}
		}
	}
	return vm
}

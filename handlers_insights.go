package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"github.com/eringen/nanolytica/templates"
	"github.com/labstack/echo/v4"
	"log/slog"
	"net/http"
	"strconv"
	"time"
)

// writeGoalCompletionsSection appends a "# Goal Completions" block to a CSV export.
func writeGoalCompletionsSection(w *csv.Writer, h *Handler, c echo.Context, site *Site, from, to time.Time) {
	goals, err := h.userDB.ListGoals(site.TeamID, site.ID)
	if err != nil || len(goals) == 0 {
		return
	}
	currency := site.Currency
	if currency == "" {
		currency = "USD"
	}
	w.Write([]string{})
	w.Write([]string{"# Goal Completions"})
	w.Write([]string{"Name", "Kind", "Completions", "Unique Visitors", "Conversion Rate (%)", "Revenue (" + currency + ")"})
	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()
	for i := range goals {
		g := &goals[i]
		stats, statsErr := h.store.GetGoalStats(ctx, site.ID, g, from, to, parseStatsFiltersFromQuery(c))
		if statsErr != nil {
			slog.Error("csv goal stats failed", "goal_id", g.ID, "error", statsErr)
			w.Write([]string{g.Name, string(g.Kind), "", "", "", ""})
			continue
		}
		revenue := ""
		if stats.RevenueTotal != nil {
			revenue = fmt.Sprintf("%.2f", *stats.RevenueTotal)
		}
		w.Write([]string{
			g.Name,
			string(g.Kind),
			strconv.Itoa(stats.Completions),
			strconv.Itoa(stats.UniqueVisitors),
			fmt.Sprintf("%.2f", stats.ConversionRate),
			revenue,
		})
	}
}

// GetInsightsJourneyFragment returns HTML fragment for journey/path flow.
func (h *Handler) GetInsightsJourneyFragment(c echo.Context) error {
	site, err := h.getCurrentSite(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "No site selected")
	}

	from, to, _, _, _, loc, err := resolveTimeRange(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "Invalid date range")
	}

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	data, err := h.store.GetJourneyData(ctx, site.ID, from, to, tzName(loc))
	if err != nil {
		slog.Error("failed to get journey data", "site_id", site.ID, "error", err)
		return fragmentError(c, http.StatusInternalServerError, "Failed to load journey data")
	}

	vm := convertJourneyToViewModel(data)
	return templates.InsightsJourneyFragment(vm).Render(c.Request().Context(), c.Response())
}

// GetInsightsRetentionFragment returns HTML fragment for retention cohorts.
func (h *Handler) GetInsightsRetentionFragment(c echo.Context) error {
	site, err := h.getCurrentSite(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "No site selected")
	}

	from, to, _, _, _, loc, err := resolveTimeRange(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "Invalid date range")
	}

	granularity := c.QueryParam("granularity")
	if granularity != "month" {
		granularity = "week"
	}

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	data, err := h.store.GetRetentionCohorts(ctx, site.ID, from, to, granularity, tzName(loc))
	if err != nil {
		slog.Error("failed to get retention data", "site_id", site.ID, "error", err)
		return fragmentError(c, http.StatusInternalServerError, "Failed to load retention data")
	}

	vm := convertRetentionToViewModel(data, granularity)
	return templates.InsightsRetentionFragment(vm).Render(c.Request().Context(), c.Response())
}

// GetInsightsSessionsFragment returns HTML fragment for session explorer.
func (h *Handler) GetInsightsSessionsFragment(c echo.Context) error {
	site, err := h.getCurrentSite(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "No site selected")
	}

	from, to, _, _, _, loc, err := resolveTimeRange(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "Invalid date range")
	}

	page := 1
	if p := c.QueryParam("page"); p != "" {
		if v, err := strconv.Atoi(p); err == nil && v > 0 {
			page = v
		}
	}
	limit := 20
	offset := (page - 1) * limit

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	sessions, total, err := h.store.GetSessionList(ctx, site.ID, from, to, limit, offset, tzName(loc))
	if err != nil {
		slog.Error("failed to get sessions", "site_id", site.ID, "error", err)
		return fragmentError(c, http.StatusInternalServerError, "Failed to load sessions")
	}

	totalPages := (total + limit - 1) / limit
	vm := convertSessionListToViewModel(sessions, page, totalPages, loc)
	return templates.InsightsSessionsFragment(vm).Render(c.Request().Context(), c.Response())
}

// GetInsightsSessionDetailFragment returns HTML fragment for a single session timeline.
func (h *Handler) GetInsightsSessionDetailFragment(c echo.Context) error {
	site, err := h.getCurrentSite(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "No site selected")
	}

	sessionID := c.QueryParam("session")
	if sessionID == "" {
		return fragmentError(c, http.StatusBadRequest, "Missing session ID")
	}

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	events, err := h.store.GetSessionDetail(ctx, site.ID, sessionID)
	if err != nil {
		slog.Error("failed to get session detail", "site_id", site.ID, "session_id", sessionID, "error", err)
		return fragmentError(c, http.StatusInternalServerError, "Failed to load session detail")
	}

	vm := convertSessionDetailToViewModel(events)
	return templates.InsightsSessionDetailFragment(vm).Render(c.Request().Context(), c.Response())
}

// GetInsightsFunnelsFragment returns HTML fragment for funnel analysis.
func (h *Handler) GetInsightsFunnelsFragment(c echo.Context) error {
	site, err := h.getCurrentSite(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "No site selected")
	}

	teamID := getTeamID(c)
	csrfToken := getCSRFToken(c)

	from, to, _, _, _, loc, err := resolveTimeRange(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "Invalid date range")
	}

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	funnels, err := h.userDB.ListFunnels(teamID, site.ID)
	if err != nil {
		slog.Error("failed to list funnels", "site_id", site.ID, "error", err)
		return fragmentError(c, http.StatusInternalServerError, "Failed to load funnels")
	}

	funnelVMs := make([]templates.FunnelDefinitionVM, len(funnels))
	for i, f := range funnels {
		funnelVMs[i] = templates.FunnelDefinitionVM{
			ID:   f.ID,
			Name: f.Name,
		}
		for _, s := range f.Steps {
			funnelVMs[i].Steps = append(funnelVMs[i].Steps, templates.FunnelStepDefVM{Path: s.Path, Label: s.Label})
		}
	}

	var activeResult *templates.FunnelViewModel
	selectedID := c.QueryParam("funnel")
	if selectedID == "" && len(funnels) > 0 {
		selectedID = funnels[0].ID
	}

	if selectedID != "" {
		for _, f := range funnels {
			if f.ID == selectedID {
				result, err := h.store.GetFunnelStats(ctx, site.ID, f.Steps, from, to, tzName(loc))
				if err != nil {
					slog.Error("failed to get funnel stats", "funnel_id", f.ID, "error", err)
					break
				}
				activeResult = convertFunnelToViewModel(f.ID, f.Name, f.Steps, result)
				break
			}
		}
	}

	return templates.InsightsFunnelsFragment(funnelVMs, activeResult, site.ID, csrfToken).Render(c.Request().Context(), c.Response())
}

// CreateFunnelHandler handles funnel creation.
func (h *Handler) CreateFunnelHandler(c echo.Context) error {
	teamID := getTeamID(c)

	var req struct {
		SiteID string `json:"site_id"`
		Name   string `json:"name"`
		Steps  []struct {
			Path  string `json:"path"`
			Label string `json:"label"`
		} `json:"steps"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request"})
	}
	if req.Name == "" || len(req.Steps) < 2 {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "name and at least 2 steps required"})
	}

	// Verify user owns this site
	if _, err := h.userDB.GetSiteByIDAndTeam(req.SiteID, teamID); err != nil {
		return c.JSON(http.StatusForbidden, map[string]string{"error": "site not found"})
	}

	steps := make([]FunnelStep, len(req.Steps))
	for i, s := range req.Steps {
		steps[i] = FunnelStep{Path: s.Path, Label: s.Label}
	}

	funnel, err := h.userDB.CreateFunnel(teamID, req.SiteID, req.Name, steps)
	if err != nil {
		slog.Error("failed to create funnel", "error", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to create funnel"})
	}

	return c.JSON(http.StatusCreated, map[string]string{"id": funnel.ID})
}

// DeleteFunnelHandler handles funnel deletion.
func (h *Handler) DeleteFunnelHandler(c echo.Context) error {
	teamID := getTeamID(c)
	funnelID := c.QueryParam("id")
	if funnelID == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "missing funnel id"})
	}

	if err := h.userDB.DeleteFunnel(teamID, funnelID); err != nil {
		slog.Error("failed to delete funnel", "error", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to delete funnel"})
	}

	return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
}

// buildGoalsViewModel loads goals for the site, computes stats for each, and returns the view model.
func (h *Handler) buildGoalsViewModel(c echo.Context, site *Site, teamID string, public bool) (*templates.GoalsViewModel, error) {
	from, to, _, _, _, _, err := resolveTimeRange(c)
	if err != nil {
		return nil, fmt.Errorf("invalid date range: %w", err)
	}
	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	goals, err := h.userDB.ListGoals(site.TeamID, site.ID)
	if err != nil {
		return nil, fmt.Errorf("list goals: %w", err)
	}
	_ = teamID

	filters := parseStatsFiltersFromQuery(c)
	vm := &templates.GoalsViewModel{
		SiteID:   site.ID,
		Currency: site.Currency,
		Public:   public,
	}
	vm.CsrfToken = getCSRFToken(c)
	if vm.Currency == "" {
		vm.Currency = "USD"
	}

	for i := range goals {
		g := &goals[i]
		stats, statsErr := h.store.GetGoalStats(ctx, site.ID, g, from, to, filters)
		if statsErr != nil {
			slog.Error("failed to compute goal stats", "goal_id", g.ID, "error", statsErr)
			vm.Goals = append(vm.Goals, templates.GoalStatsVM{
				ID:      g.ID,
				Name:    g.Name,
				Kind:    string(g.Kind),
				Summary: goalConfigSummary(g),
			})
			continue
		}
		gs := templates.GoalStatsVM{
			ID:             g.ID,
			Name:           g.Name,
			Kind:           string(g.Kind),
			Summary:        goalConfigSummary(g),
			Completions:    stats.Completions,
			UniqueVisitors: stats.UniqueVisitors,
			ConversionRate: stats.ConversionRate,
			RevenueTotal:   stats.RevenueTotal,
			Currency:       vm.Currency,
		}
		vm.Goals = append(vm.Goals, gs)
	}
	return vm, nil
}

// GetInsightsGoalsFragment returns HTML fragment for goal analysis.
func (h *Handler) GetInsightsGoalsFragment(c echo.Context) error {
	site, err := h.getCurrentSite(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "No site selected")
	}
	teamID := getTeamID(c)
	vm, err := h.buildGoalsViewModel(c, site, teamID, false)
	if err != nil {
		slog.Error("failed to build goals view", "site_id", site.ID, "error", err)
		return fragmentError(c, http.StatusInternalServerError, "Failed to load goals")
	}
	return templates.InsightsGoalsFragment(vm).Render(c.Request().Context(), c.Response())
}

// PublicGetInsightsGoalsFragment returns goals HTML fragment for a public dashboard.
func (h *Handler) PublicGetInsightsGoalsFragment(c echo.Context) error {
	site, err := h.getPublicSite(c)
	if err != nil {
		return c.String(http.StatusNotFound, "Not found")
	}
	vm, err := h.buildGoalsViewModel(c, site, site.TeamID, true)
	if err != nil {
		return fragmentError(c, http.StatusInternalServerError, "Failed to load goals")
	}
	return templates.InsightsGoalsFragment(vm).Render(c.Request().Context(), c.Response())
}

// CreateGoalHandler handles goal creation.
func (h *Handler) CreateGoalHandler(c echo.Context) error {
	teamID := getTeamID(c)
	var req struct {
		SiteID    string `json:"site_id"`
		Name      string `json:"name"`
		Kind      string `json:"kind"`
		Path      string `json:"path,omitempty"`
		MatchOp   string `json:"match_op,omitempty"`
		EventName string `json:"event_name,omitempty"`
		Props     []struct {
			Key   string `json:"key"`
			Op    string `json:"op"`
			Value string `json:"value"`
		} `json:"props,omitempty"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request"})
	}
	if req.SiteID == "" || req.Name == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "site_id and name required"})
	}
	if _, err := h.userDB.GetSiteByIDAndTeam(req.SiteID, teamID); err != nil {
		return c.JSON(http.StatusForbidden, map[string]string{"error": "site not found"})
	}

	var kind GoalKind
	var configJSON string
	switch req.Kind {
	case "pageview":
		if req.Path == "" {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "path required"})
		}
		op := req.MatchOp
		if op == "" {
			op = "eq"
		}
		switch op {
		case "eq", "starts_with", "contains", "regex":
		default:
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid match_op"})
		}
		b, _ := json.Marshal(PageviewGoalConfig{Path: req.Path, MatchOp: op})
		configJSON = string(b)
		kind = GoalKindPageview
	case "event":
		if err := ValidateEventName(req.EventName); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid event_name: " + err.Error()})
		}
		cfg := EventGoalConfig{EventName: req.EventName}
		for _, pf := range req.Props {
			if pf.Key == "" {
				continue
			}
			op := pf.Op
			if op == "" {
				op = "eq"
			}
			switch op {
			case "eq", "neq", "contains":
			default:
				return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid prop op"})
			}
			cfg.PropFilters = append(cfg.PropFilters, PropFilter{Key: pf.Key, Op: op, Value: pf.Value})
		}
		b, _ := json.Marshal(cfg)
		configJSON = string(b)
		kind = GoalKindEvent
	default:
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "kind must be 'pageview' or 'event'"})
	}

	goal, err := h.userDB.CreateGoal(teamID, req.SiteID, req.Name, kind, configJSON)
	if err != nil {
		slog.Error("failed to create goal", "error", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to create goal"})
	}
	return c.JSON(http.StatusCreated, map[string]string{"id": goal.ID})
}

// DeleteGoalHandler handles goal deletion.
func (h *Handler) DeleteGoalHandler(c echo.Context) error {
	teamID := getTeamID(c)
	goalID := c.QueryParam("id")
	if goalID == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "missing goal id"})
	}
	if err := h.userDB.DeleteGoal(teamID, goalID); err != nil {
		slog.Error("failed to delete goal", "error", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to delete goal"})
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
}

func convertJourneyToViewModel(data *JourneyData) *templates.JourneyViewModel {
	vm := &templates.JourneyViewModel{}
	for _, t := range data.Transitions {
		vm.Transitions = append(vm.Transitions, templates.JourneyTransitionVM{
			Source: t.Source,
			Target: t.Target,
			Count:  t.Count,
		})
	}
	for _, p := range data.EntryPages {
		vm.EntryPages = append(vm.EntryPages, templates.PageStatViewModel{Path: p.Path, Views: p.Views})
	}
	for _, p := range data.ExitPages {
		vm.ExitPages = append(vm.ExitPages, templates.PageStatViewModel{Path: p.Path, Views: p.Views})
	}
	return vm
}

func convertRetentionToViewModel(data *RetentionData, granularity string) *templates.RetentionViewModel {
	vm := &templates.RetentionViewModel{
		Granularity: granularity,
		MaxPeriods:  data.MaxPeriods,
	}
	for _, c := range data.Cohorts {
		cohortVM := templates.RetentionCohortVM{
			CohortDate: c.CohortDate,
			Size:       c.Size,
		}
		for _, p := range c.Periods {
			rate := 0.0
			if c.Size > 0 {
				rate = float64(p) / float64(c.Size) * 100
			}
			cohortVM.Periods = append(cohortVM.Periods, templates.RetentionPeriodVM{
				Visitors: p,
				Rate:     rate,
			})
		}
		vm.Cohorts = append(vm.Cohorts, cohortVM)
	}
	return vm
}

func convertSessionListToViewModel(sessions []SessionSummary, page, totalPages int, loc *time.Location) *templates.SessionListViewModel {
	vm := &templates.SessionListViewModel{
		Page:       page,
		TotalPages: totalPages,
	}
	for _, s := range sessions {
		startedAt := s.StartedAt
		if loc != nil {
			if t, err := time.Parse("2006-01-02 15:04:05", startedAt); err == nil {
				startedAt = t.In(loc).Format("Jan 2 15:04")
			}
		}
		dur := formatDuration(s.Duration)
		firstPath := ""
		if len(s.Paths) > 0 {
			firstPath = s.Paths[0]
		}
		vm.Sessions = append(vm.Sessions, templates.SessionSummaryVM{
			SessionID: s.SessionID,
			Browser:   s.Browser,
			OS:        s.OS,
			Device:    s.Device,
			Country:   s.Country,
			StartedAt: startedAt,
			Duration:  dur,
			PageCount: s.PageCount,
			FirstPath: firstPath,
		})
	}
	return vm
}

func convertSessionDetailToViewModel(events []SessionDetail) *templates.SessionDetailViewModel {
	vm := &templates.SessionDetailViewModel{}
	for _, e := range events {
		vm.Events = append(vm.Events, templates.SessionEventVM{
			Path:        e.Path,
			Timestamp:   e.Timestamp,
			DurationSec: e.DurationSec,
			ScrollDepth: e.ScrollDepth,
			Referrer:    e.Referrer,
		})
	}
	return vm
}

func convertFunnelToViewModel(id, name string, steps []FunnelStep, levels map[int]int) *templates.FunnelViewModel {
	vm := &templates.FunnelViewModel{
		ID:   id,
		Name: name,
	}
	totalVisitors := 0
	for _, v := range levels {
		totalVisitors += v
	}

	// windowFunnel returns the max level reached per visitor
	// level 0 = didn't match any step, level N = matched steps 1..N
	// We need cumulative: visitors who reached step N = sum of levels >= N
	cumulative := make([]int, len(steps)+1)
	for level, count := range levels {
		for i := 0; i <= level && i <= len(steps); i++ {
			cumulative[i] += count
		}
	}

	for i, s := range steps {
		stepNum := i + 1
		visitors := cumulative[stepNum]
		rate := 0.0
		if cumulative[1] > 0 {
			rate = float64(visitors) / float64(cumulative[1]) * 100
		}
		dropOff := 0
		if i > 0 {
			dropOff = cumulative[i] - visitors
		}
		label := s.Label
		if label == "" {
			label = s.Path
		}
		vm.Steps = append(vm.Steps, templates.FunnelStepVM{
			Path:     s.Path,
			Label:    label,
			Visitors: visitors,
			DropOff:  dropOff,
			Rate:     rate,
		})
	}
	return vm
}

// PublicGetInsightsJourneyFragment returns journey HTML fragment for a public dashboard.
func (h *Handler) PublicGetInsightsJourneyFragment(c echo.Context) error {
	site, err := h.getPublicSite(c)
	if err != nil {
		return c.String(http.StatusNotFound, "Not found")
	}
	from, to, _, _, _, loc, err := resolveTimeRange(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "Invalid date range")
	}
	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()
	data, err := h.store.GetJourneyData(ctx, site.ID, from, to, tzName(loc))
	if err != nil {
		return fragmentError(c, http.StatusInternalServerError, "Failed to load journey data")
	}
	vm := convertJourneyToViewModel(data)
	return templates.InsightsJourneyFragment(vm).Render(c.Request().Context(), c.Response())
}

// PublicGetInsightsRetentionFragment returns retention HTML fragment for a public dashboard.
func (h *Handler) PublicGetInsightsRetentionFragment(c echo.Context) error {
	site, err := h.getPublicSite(c)
	if err != nil {
		return c.String(http.StatusNotFound, "Not found")
	}
	from, to, _, _, _, loc, err := resolveTimeRange(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "Invalid date range")
	}
	granularity := c.QueryParam("granularity")
	if granularity != "month" {
		granularity = "week"
	}
	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()
	data, err := h.store.GetRetentionCohorts(ctx, site.ID, from, to, granularity, tzName(loc))
	if err != nil {
		return fragmentError(c, http.StatusInternalServerError, "Failed to load retention data")
	}
	vm := convertRetentionToViewModel(data, granularity)
	return templates.InsightsRetentionFragment(vm).Render(c.Request().Context(), c.Response())
}

// PublicGetInsightsSessionsFragment returns sessions HTML fragment for a public dashboard.
func (h *Handler) PublicGetInsightsSessionsFragment(c echo.Context) error {
	site, err := h.getPublicSite(c)
	if err != nil {
		return c.String(http.StatusNotFound, "Not found")
	}
	from, to, _, _, _, loc, err := resolveTimeRange(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "Invalid date range")
	}
	page := 1
	if p := c.QueryParam("page"); p != "" {
		if v, err := strconv.Atoi(p); err == nil && v > 0 {
			page = v
		}
	}
	limit := 20
	offset := (page - 1) * limit
	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()
	sessions, total, err := h.store.GetSessionList(ctx, site.ID, from, to, limit, offset, tzName(loc))
	if err != nil {
		return fragmentError(c, http.StatusInternalServerError, "Failed to load sessions")
	}
	totalPages := (total + limit - 1) / limit
	vm := convertSessionListToViewModel(sessions, page, totalPages, loc)
	return templates.InsightsSessionsFragment(vm).Render(c.Request().Context(), c.Response())
}

// PublicGetInsightsSessionDetailFragment returns session detail HTML fragment for a public dashboard.
func (h *Handler) PublicGetInsightsSessionDetailFragment(c echo.Context) error {
	site, err := h.getPublicSite(c)
	if err != nil {
		return c.String(http.StatusNotFound, "Not found")
	}
	sessionID := c.QueryParam("session")
	if sessionID == "" {
		return fragmentError(c, http.StatusBadRequest, "Missing session ID")
	}
	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()
	events, err := h.store.GetSessionDetail(ctx, site.ID, sessionID)
	if err != nil {
		return fragmentError(c, http.StatusInternalServerError, "Failed to load session detail")
	}
	vm := convertSessionDetailToViewModel(events)
	return templates.InsightsSessionDetailFragment(vm).Render(c.Request().Context(), c.Response())
}

// GetWebVitalsFragment returns HTML fragment for Core Web Vitals.
func (h *Handler) GetWebVitalsFragment(c echo.Context) error {
	site, err := h.getCurrentSite(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "No site selected")
	}

	from, to, _, _, _, _, err := resolveTimeRange(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "Invalid date range")
	}

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	filters := parseStatsFiltersFromQuery(c)

	stats, err := h.store.GetWebVitalsStats(ctx, site.ID, from, to, filters)
	if err != nil {
		slog.Error("failed to get web vitals", "site_id", site.ID, "error", err)
		return fragmentError(c, http.StatusInternalServerError, "Failed to load web vitals")
	}

	vm := convertWebVitalsToViewModel(stats)
	return templates.WebVitalsFragment(vm).Render(c.Request().Context(), c.Response())
}

// PublicGetWebVitalsFragment returns web vitals HTML fragment for a public dashboard.
func (h *Handler) PublicGetWebVitalsFragment(c echo.Context) error {
	site, err := h.getPublicSite(c)
	if err != nil {
		return c.String(http.StatusNotFound, "Not found")
	}

	from, to, _, _, _, _, err := resolveTimeRange(c)
	if err != nil {
		return fragmentError(c, http.StatusBadRequest, "Invalid date range")
	}

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	filters := parseStatsFiltersFromQuery(c)

	stats, err := h.store.GetWebVitalsStats(ctx, site.ID, from, to, filters)
	if err != nil {
		return fragmentError(c, http.StatusInternalServerError, "Failed to load web vitals")
	}

	vm := convertWebVitalsToViewModel(stats)
	return templates.WebVitalsFragment(vm).Render(c.Request().Context(), c.Response())
}

func convertWebVitalsToViewModel(stats *WebVitalsStats) templates.WebVitalsViewModel {
	vm := templates.WebVitalsViewModel{
		LCP:  templates.WebVitalMetricVM{Avg: stats.LCP.Avg, P75: stats.LCP.P75, Count: stats.LCP.Count, Score: WebVitalScore("lcp", stats.LCP.P75)},
		INP:  templates.WebVitalMetricVM{Avg: stats.INP.Avg, P75: stats.INP.P75, Count: stats.INP.Count, Score: WebVitalScore("inp", stats.INP.P75)},
		CLS:  templates.WebVitalMetricVM{Avg: stats.CLS.Avg, P75: stats.CLS.P75, Count: stats.CLS.Count, Score: WebVitalScore("cls", stats.CLS.P75)},
		FCP:  templates.WebVitalMetricVM{Avg: stats.FCP.Avg, P75: stats.FCP.P75, Count: stats.FCP.Count, Score: WebVitalScore("fcp", stats.FCP.P75)},
		TTFB: templates.WebVitalMetricVM{Avg: stats.TTFB.Avg, P75: stats.TTFB.P75, Count: stats.TTFB.Count, Score: WebVitalScore("ttfb", stats.TTFB.P75)},
	}
	for _, p := range stats.ByPage {
		vm.ByPage = append(vm.ByPage, templates.WebVitalsPageVM{
			Path:     p.Path,
			LCP:      p.LCP,
			INP:      p.INP,
			CLS:      p.CLS,
			FCP:      p.FCP,
			TTFB:     p.TTFB,
			Visitors: p.Visitors,
		})
	}
	if vm.ByPage == nil {
		vm.ByPage = []templates.WebVitalsPageVM{}
	}
	return vm
}

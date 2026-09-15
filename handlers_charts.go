package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
)

type trendPoint struct {
	X string `json:"x"`
	Y *int   `json:"y"`
}
type trendSeries struct {
	Key  string       `json:"key"`
	Data []trendPoint `json:"data"`
}
type trendResponse struct {
	chartRange
	Step   int64         `json:"step_seconds"`
	Series []trendSeries `json:"series"`
}

func trendPoints(points []DailyView) []trendPoint {
	result := make([]trendPoint, len(points))
	for i, p := range points {
		result[i].X = p.Date
		if !p.Missing {
			v := p.Views
			result[i].Y = &v
		}
	}
	return result
}
func denseChartJSON(points []DailyView) []byte {
	data, _ := json.Marshal(trendPoints(points))
	return data
}

// Zoom changes only the chart's interval; filters and the full-period comparison shift stay intact.
func resolveChartRange(c echo.Context) (from, to time.Time, shift time.Duration, tz string, err error) {
	baseFrom, baseTo, _, _, _, loc, err := resolveTimeRange(c)
	if err != nil {
		return
	}
	from, to, shift, tz = baseFrom.Truncate(time.Second), baseTo.Truncate(time.Second), baseTo.Sub(baseFrom), tzName(loc)
	start, end := c.QueryParam("start"), c.QueryParam("end")
	if start != "" || end != "" {
		var lo, hi int64
		lo, err = strconv.ParseInt(start, 10, 64)
		if err != nil {
			return
		}
		hi, err = strconv.ParseInt(end, 10, 64)
		if err != nil {
			return
		}
		a, b := time.UnixMilli(lo), time.UnixMilli(hi)
		// Intersect with the selected period, including when its rolling edge advances.
		if a.After(from) {
			from = a.Truncate(time.Second)
		}
		if b.Before(to) {
			to = b.Truncate(time.Second)
		}
	}
	if !to.After(from) || to.Sub(from) > 366*24*time.Hour {
		err = fmt.Errorf("invalid chart interval")
	}
	return
}

func (h *Handler) GetChart(c echo.Context) error       { return h.getChart(c, false) }
func (h *Handler) PublicGetChart(c echo.Context) error { return h.getChart(c, true) }

func (h *Handler) getChart(c echo.Context, public bool) error {
	c.Response().Header().Set("Cache-Control", "private, no-store")
	kind := c.QueryParam("kind")
	if kind == "" {
		kind = "visitors"
	}
	if kind != "visitors" && kind != "bots" && kind != "combined" {
		return jsonError(c, http.StatusBadRequest, "invalid chart kind")
	}
	var ids []string
	if public {
		site, err := h.getPublicSite(c)
		if err != nil {
			return jsonError(c, http.StatusNotFound, "not found")
		}
		if kind == "combined" || c.QueryParam("sites") != "" {
			return jsonError(c, http.StatusBadRequest, "invalid chart scope")
		}
		ids = []string{site.ID}
	} else if kind == "combined" {
		requested := strings.Split(c.QueryParam("sites"), ",")
		if len(requested) > 20 {
			return jsonError(c, http.StatusBadRequest, "provide 1 to 20 sites")
		}
		seen := map[string]bool{}
		for _, id := range requested {
			site, err := h.userDB.GetSite(id)
			if err != nil || site == nil || site.TeamID != getTeamID(c) {
				return jsonError(c, http.StatusNotFound, "site not found")
			}
			if !seen[id] {
				ids = append(ids, id)
				seen[id] = true
			}
		}
	} else {
		site, err := h.getCurrentSite(c)
		if err != nil {
			return jsonError(c, http.StatusNotFound, "site not found")
		}
		ids = []string{site.ID}
	}
	from, to, shift, tz, err := resolveChartRange(c)
	if err != nil {
		return jsonError(c, http.StatusBadRequest, "invalid chart interval")
	}
	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()
	response := trendResponse{chartRange: chartRange{from.UnixMilli(), to.UnixMilli(), tz}, Step: chartStep(from, to), Series: []trendSeries{}}
	// Combined charts only need counts; keep fan-out bounded by querying one site at a time.
	for _, id := range ids {
		filters := StatsFilters{}
		if kind == "visitors" {
			filters = parseStatsFiltersFromQuery(c)
		}
		comparison := time.Duration(0)
		if kind == "visitors" && c.QueryParam("compare") == "1" {
			comparison = shift
		}
		series, err := h.store.getTrend(ctx, id, from, to, kind, filters, comparison)
		if err != nil {
			return jsonError(c, http.StatusInternalServerError, "failed to load chart detail")
		}
		if kind == "combined" {
			series = []trendSeries{{Key: id, Data: series[0].Data}}
		}
		response.Series = append(response.Series, series...)
	}
	if kind == "combined" && len(response.Series) > 1 {
		total := make([]trendPoint, len(response.Series[0].Data))
		for i, point := range response.Series[0].Data {
			total[i].X = point.X
			for _, series := range response.Series {
				if series.Data[i].Y != nil {
					if total[i].Y == nil {
						total[i].Y = new(int)
					}
					*total[i].Y += *series.Data[i].Y
				}
			}
		}
		response.Series = append(response.Series, trendSeries{Key: "total", Data: total})
	}
	return c.JSON(http.StatusOK, response)
}

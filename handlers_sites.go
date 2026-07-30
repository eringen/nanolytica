package main

import (
	"context"
	"fmt"
	"github.com/labstack/echo/v4"
	"log/slog"
	"net/http"
	"strings"
)

// AddSite handles POST to add a new site.
func (h *Handler) AddSite(c echo.Context) error {
	teamID := getTeamID(c)

	siteType := strings.TrimSpace(c.FormValue("site_type"))
	if siteType == "" {
		siteType = "web"
	}
	if siteType != "web" && siteType != "native" {
		return jsonError(c, http.StatusBadRequest, "Invalid site type")
	}

	platform := strings.TrimSpace(c.FormValue("platform"))
	if siteType == "native" {
		if platform != "mobile" && platform != "tv" && platform != "iot" {
			return jsonError(c, http.StatusBadRequest, "Invalid platform (must be mobile, tv, or iot)")
		}
	} else {
		platform = ""
	}

	name := strings.TrimSpace(c.FormValue("site_name"))
	if name == "" {
		return jsonError(c, http.StatusBadRequest, "Site name is required")
	}
	if len(name) > maxSiteNameLen {
		return jsonError(c, http.StatusBadRequest, fmt.Sprintf("Site name must be at most %d characters", maxSiteNameLen))
	}
	if siteType == "native" {
		if !nativeNameRegex.MatchString(name) {
			return jsonError(c, http.StatusBadRequest, "App name may only contain letters, numbers, spaces, dots, hyphens, and underscores")
		}
	} else {
		if !siteNameRegex.MatchString(name) {
			return jsonError(c, http.StatusBadRequest, "Site name may only contain letters, numbers, dots, hyphens, and underscores")
		}
	}

	count, err := h.userDB.CountSites(teamID)
	if err != nil {
		return jsonError(c, http.StatusInternalServerError, "Failed to check site count")
	}
	if count >= h.maxSitesPerUser {
		return jsonError(c, http.StatusBadRequest, fmt.Sprintf("Maximum of %d sites per team", h.maxSitesPerUser))
	}

	site, err := h.userDB.CreateSite(teamID, name, siteType, platform)
	if err != nil {
		// Parse UNIQUE constraint violation for user-friendly message
		if strings.Contains(err.Error(), "UNIQUE constraint") {
			return jsonError(c, http.StatusConflict, "A site with this name already exists")
		}
		return jsonError(c, http.StatusInternalServerError, "Failed to create site")
	}

	h.store.CacheSite(site.ID, site.Salt, site.Type)
	return c.JSON(http.StatusOK, map[string]string{
		"status":    "ok",
		"site_id":   site.ID,
		"site_name": site.Name,
		"site_type": site.Type,
		"platform":  site.Platform,
	})
}

// DeleteSite handles DELETE to remove a site.
func (h *Handler) DeleteSite(c echo.Context) error {
	teamID := getTeamID(c)
	siteID := strings.TrimSpace(c.QueryParam("id"))
	if siteID == "" {
		return jsonError(c, http.StatusBadRequest, "Site ID is required")
	}

	if err := h.userDB.DeleteSite(teamID, siteID); err != nil {
		if strings.Contains(err.Error(), "not found or not owned") {
			return jsonError(c, http.StatusNotFound, "Site not found or not owned by you")
		}
		return jsonError(c, http.StatusInternalServerError, "Failed to delete site")
	}

	h.store.InvalidateSite(siteID)
	return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
}

// VerifySiteScript checks whether any data has been received for a site.
func (h *Handler) VerifySiteScript(c echo.Context) error {
	teamID := getTeamID(c)
	siteID := strings.TrimSpace(c.QueryParam("site"))
	if siteID == "" {
		return jsonError(c, http.StatusBadRequest, "Site ID is required")
	}

	// Verify site belongs to user
	site, err := h.userDB.GetSite(siteID)
	if err != nil || site == nil || site.TeamID != teamID {
		return jsonError(c, http.StatusNotFound, "Site not found or not owned by you")
	}

	ctx, cancel := context.WithTimeout(c.Request().Context(), dashboardQueryTimeout)
	defer cancel()

	count, err := h.store.GetRecentVisitCount(ctx, siteID)
	if err != nil {
		return jsonError(c, http.StatusInternalServerError, "Failed to check for recent visits")
	}

	return c.JSON(http.StatusOK, map[string]interface{}{"ok": count > 0, "count": count})
}

// CreateCombinedViewHandler handles POST /dashboard/api/combined-views
func (h *Handler) CreateCombinedViewHandler(c echo.Context) error {
	teamID := getTeamID(c)

	var req struct {
		Name    string   `json:"name"`
		SiteIDs []string `json:"siteIds"`
	}
	if err := c.Bind(&req); err != nil {
		return jsonError(c, http.StatusBadRequest, "invalid request")
	}

	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		return jsonError(c, http.StatusBadRequest, "name is required")
	}
	if len(req.SiteIDs) < 2 {
		return jsonError(c, http.StatusBadRequest, "select at least 2 sites")
	}

	// Validate all site IDs belong to user
	for _, siteID := range req.SiteIDs {
		site, err := h.userDB.GetSite(siteID)
		if err != nil || site == nil || site.TeamID != teamID {
			return jsonError(c, http.StatusBadRequest, "invalid site: "+siteID)
		}
	}

	cv, err := h.userDB.CreateCombinedView(teamID, req.Name, req.SiteIDs)
	if err != nil {
		slog.Error("create combined view", "error", err)
		return jsonError(c, http.StatusInternalServerError, "failed to create combined view")
	}

	return c.JSON(http.StatusOK, map[string]any{
		"id":      cv.ID,
		"name":    cv.Name,
		"siteIds": cv.SiteIDs,
	})
}

// DeleteCombinedViewHandler handles DELETE /dashboard/api/combined-views
func (h *Handler) DeleteCombinedViewHandler(c echo.Context) error {
	teamID := getTeamID(c)
	viewID := c.QueryParam("id")
	if viewID == "" {
		return jsonError(c, http.StatusBadRequest, "id is required")
	}

	if err := h.userDB.DeleteCombinedView(teamID, viewID); err != nil {
		return jsonError(c, http.StatusNotFound, "combined view not found")
	}

	return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
}

// HandleSetSitePublic toggles the public dashboard setting for a site.
func (h *Handler) HandleSetSitePublic(c echo.Context) error {
	teamID := getTeamID(c)
	siteID := c.FormValue("site_id")
	if siteID == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "site_id is required"})
	}
	pub := c.FormValue("public") == "true"
	if err := h.userDB.SetSitePublic(teamID, siteID, pub); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	}
	return c.JSON(http.StatusOK, map[string]interface{}{"status": "ok", "public": pub})
}

// UpdateSiteCurrencyHandler updates the display currency for a site.
func (h *Handler) UpdateSiteCurrencyHandler(c echo.Context) error {
	teamID := getTeamID(c)
	var req struct {
		SiteID   string `json:"site_id"`
		Currency string `json:"currency"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request"})
	}
	if req.SiteID == "" || req.Currency == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "site_id and currency required"})
	}
	if len(req.Currency) != 3 {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "currency must be a 3-letter ISO code"})
	}
	req.Currency = strings.ToUpper(req.Currency)
	if err := h.userDB.SetSiteCurrency(teamID, req.SiteID, req.Currency); err != nil {
		slog.Error("failed to update currency", "error", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to update currency"})
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "ok", "currency": req.Currency})
}

// UpdateSiteTrackingHandler toggles auto-tracking flags (outbound, downloads, 404).
func (h *Handler) UpdateSiteTrackingHandler(c echo.Context) error {
	teamID := getTeamID(c)
	var req struct {
		SiteID         string `json:"site_id"`
		TrackOutbound  bool   `json:"track_outbound"`
		TrackDownloads bool   `json:"track_downloads"`
		Track404       bool   `json:"track_404"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request"})
	}
	if req.SiteID == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "site_id required"})
	}
	if err := h.userDB.SetSiteTracking(teamID, req.SiteID, req.TrackOutbound, req.TrackDownloads, req.Track404); err != nil {
		slog.Error("failed to update tracking", "error", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to update tracking"})
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
}

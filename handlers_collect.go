package main

import (
	"fmt"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func validateCollectRequest(req *CollectRequest) error {
	if req.RecordKind != "" || req.PageID != "" || req.SampleSeq != 0 || req.SampleTime != 0 {
		id, err := uuid.Parse(req.PageID)
		if err != nil || id == uuid.Nil || req.SampleSeq == 0 || req.SampleSeq > 1000000 || req.EventName != "" {
			return fmt.Errorf("invalid tracking sample identity")
		}
		if req.RecordKind != "engagement" && req.RecordKind != "vitals" && req.RecordKind != "pageview" {
			return fmt.Errorf("invalid tracking sample kind")
		}
		if req.RecordKind == "pageview" && req.DurationSec != 0 {
			return fmt.Errorf("pageview must not include duration")
		}
		if req.RecordKind == "engagement" && req.DurationSec == 0 {
			return fmt.Errorf("engagement requires positive duration")
		}
		if req.RecordKind == "vitals" && (req.DurationSec != 0 || req.ScrollDepth != 0) {
			return fmt.Errorf("vitals must not include engagement")
		}
		now := time.Now().Unix()
		if req.SampleTime < now-365*86400 || req.SampleTime > now+300 {
			return fmt.Errorf("invalid tracking sample time")
		}
		req.PageID = id.String()
	}
	if len(req.Path) > maxPathLen {
		return fmt.Errorf("path exceeds maximum length of %d", maxPathLen)
	}
	if req.Path != "" && !pathRegex.MatchString(req.Path) {
		return fmt.Errorf("path contains invalid characters")
	}
	if len(req.Referrer) > maxReferrerLen {
		return fmt.Errorf("referrer exceeds maximum length of %d", maxReferrerLen)
	}
	if len(req.ScreenSize) > maxScreenSizeLen {
		return fmt.Errorf("screen_size exceeds maximum length of %d", maxScreenSizeLen)
	}
	if req.ScreenSize != "" && !screenSizeRegex.MatchString(req.ScreenSize) {
		return fmt.Errorf("screen_size must match format WIDTHxHEIGHT")
	}
	if len(req.UserAgent) > maxUserAgentLen {
		return fmt.Errorf("user_agent exceeds maximum length of %d", maxUserAgentLen)
	}
	if req.DurationSec < 0 || req.DurationSec > maxDurationSec {
		return fmt.Errorf("duration_sec out of range")
	}
	if req.ScrollDepth < 0 || req.ScrollDepth > maxScrollDepth {
		return fmt.Errorf("scroll_depth out of range")
	}
	if req.SiteID == "" {
		return fmt.Errorf("site_id is required")
	}
	if _, err := uuid.Parse(req.SiteID); err != nil {
		return fmt.Errorf("site_id must be a valid UUID")
	}
	if len(req.UTMSource) > maxUTMLen {
		return fmt.Errorf("utm_source exceeds maximum length of %d", maxUTMLen)
	}
	if len(req.UTMMedium) > maxUTMLen {
		return fmt.Errorf("utm_medium exceeds maximum length of %d", maxUTMLen)
	}
	if len(req.UTMCampaign) > maxUTMLen {
		return fmt.Errorf("utm_campaign exceeds maximum length of %d", maxUTMLen)
	}
	if len(req.UTMContent) > maxUTMLen {
		return fmt.Errorf("utm_content exceeds maximum length of %d", maxUTMLen)
	}
	if len(req.UTMTerm) > maxUTMLen {
		return fmt.Errorf("utm_term exceeds maximum length of %d", maxUTMLen)
	}
	if req.LCP < 0 || req.LCP > maxWebVitalMs {
		req.LCP = 0
	}
	if req.INP < 0 || req.INP > maxWebVitalMs {
		req.INP = 0
	}
	if req.CLS < 0 || req.CLS > maxWebVitalMs {
		req.CLS = 0
		req.CLSPresent = false
	}
	if req.FCP < 0 || req.FCP > maxWebVitalMs {
		req.FCP = 0
	}
	if req.TTFB < 0 || req.TTFB > maxWebVitalMs {
		req.TTFB = 0
	}
	return nil
}

// Collect handles incoming analytics data from clients.
func (h *Handler) Collect(c echo.Context) error {
	if c.Request().Header.Get("DNT") == "1" {
		return c.NoContent(http.StatusNoContent)
	}

	var req CollectRequest
	var err error
	contentType, _, _ := mime.ParseMediaType(c.Request().Header.Get(echo.HeaderContentType))
	if contentType == echo.MIMETextPlain {
		// Browser beacons carry JSON as text/plain to avoid CORS preflights.
		// Use the same decoder and validation as application/json clients.
		err = c.Echo().JSONSerializer.Deserialize(c, &req)
	} else {
		err = c.Bind(&req)
	}
	if err != nil {
		if collectDebugLog {
			slog.Debug("collect: invalid request body", "error", err, "ip", c.RealIP())
		}
		return c.String(http.StatusBadRequest, "Invalid request body")
	}

	if c.Request().URL.Path == "/api/analytics/collect" || strings.HasPrefix(req.SiteID, "legacy:") {
		alias := req.LegacySite
		if strings.HasPrefix(req.SiteID, "legacy:") {
			alias = strings.TrimPrefix(req.SiteID, "legacy:")
		}
		if alias == "" {
			alias = "default"
		}
		id, lookupErr := h.userDB.legacySite(alias)
		if lookupErr != nil {
			return c.NoContent(http.StatusServiceUnavailable)
		}
		if id == "" {
			return c.NoContent(http.StatusNoContent)
		}
		req.SiteID = id
	}

	if err := validateCollectRequest(&req); err != nil {
		if collectDebugLog {
			slog.Debug("collect: validation failed", "error", err, "site_id", req.SiteID, "ip", c.RealIP())
		}
		return c.String(http.StatusBadRequest, "Validation failed: "+err.Error())
	}

	// Per-site rate limiting (noisy neighbor protection)
	if !h.store.AllowSiteWrite(req.SiteID) {
		if collectDebugLog {
			slog.Debug("collect: site rate limited", "site_id", req.SiteID)
		}
		return c.NoContent(http.StatusTooManyRequests)
	}

	userAgent := req.UserAgent
	if userAgent == "" {
		userAgent = c.Request().UserAgent()
	}

	ip := c.RealIP()

	// Look up site salt from cache (hot path optimization)
	salt, siteType, ok := h.store.GetCachedSalt(req.SiteID)
	if !ok {
		// Cache miss: look up in SQLite
		site, err := h.userDB.GetSite(req.SiteID)
		if err != nil || site == nil {
			if collectDebugLog {
				slog.Debug("collect: unknown site_id", "site_id", req.SiteID)
			}
			return c.NoContent(http.StatusNoContent)
		}
		salt = site.Salt
		siteType = site.Type
		h.store.CacheSite(req.SiteID, salt, siteType)
	}

	// Handle bot visits separately. Bot-originated custom events are dropped entirely:
	// bots shouldn't pollute goal completions, and we don't keep a bot_events table.
	if IsBot(userAgent) {
		if req.EventName != "" || req.RecordKind == "vitals" {
			return c.NoContent(http.StatusNoContent)
		}
		if !h.store.EnqueueBotVisit(&BotVisit{
			SiteID:    req.SiteID,
			BotName:   ExtractBotName(userAgent),
			IPHash:    HashIP(salt, ip),
			UserAgent: userAgent,
			Path:      req.Path,
			Timestamp: time.Now().UTC(),
		}) {
			c.Response().Header().Set("Retry-After", "5")
			return c.NoContent(http.StatusServiceUnavailable)
		}
		return c.NoContent(http.StatusNoContent)
	}

	visitorID := GenerateVisitorID(salt, ip, userAgent)
	browser, os, device := ParseUserAgent(userAgent)
	if siteType == "native" {
		browser = extractAppVersion(userAgent)
	}
	referrer := ResolveSource(req.UTMSource, req.Referrer)

	// GeoIP lookup on the raw IP (before hashing)
	var country, city string
	if h.geoIP != nil {
		country, city = h.geoIP.Lookup(ip)
	}

	// Custom event path: if event_name is set, route to the events table and skip the
	// pageview insert entirely. Pageviews are tracked by the pageview branch below.
	if req.EventName != "" {
		if err := ValidateEventName(req.EventName); err != nil {
			if collectDebugLog {
				slog.Debug("collect: invalid event name", "error", err, "site_id", req.SiteID)
			}
			return c.String(http.StatusBadRequest, "Invalid event name")
		}
		sanitizeAutomaticProps(req.EventName, req.Props)
		keys, values, err := ValidateProps(req.Props)
		if err != nil {
			if collectDebugLog {
				slog.Debug("collect: invalid props", "error", err, "site_id", req.SiteID)
			}
			return c.String(http.StatusBadRequest, "Invalid props")
		}
		if !h.store.EnqueueEvent(&Event{
			SiteID:      req.SiteID,
			VisitorID:   visitorID,
			SessionID:   generateSessionID(visitorID),
			EventName:   req.EventName,
			Path:        req.Path,
			PropKeys:    keys,
			PropValues:  values,
			Value:       req.Value,
			Country:     country,
			Browser:     browser,
			OS:          os,
			Device:      device,
			UTMSource:   req.UTMSource,
			UTMMedium:   req.UTMMedium,
			UTMCampaign: req.UTMCampaign,
			Timestamp:   time.Now().UTC(),
		}) {
			c.Response().Header().Set("Retry-After", "5")
			return c.NoContent(http.StatusServiceUnavailable)
		}
		return c.NoContent(http.StatusNoContent)
	}

	sampleTime := time.Now().UTC()
	if req.RecordKind != "" {
		sampleTime = time.Unix(req.SampleTime, 0).UTC()
	}
	if !h.store.EnqueueVisit(&Visit{
		PageID: req.PageID, SampleSeq: req.SampleSeq, RecordKind: req.RecordKind, ReceivedAt: time.Now().UTC(),
		SiteID:      req.SiteID,
		VisitorID:   visitorID,
		SessionID:   generateSessionID(visitorID),
		IPHash:      HashIP(salt, ip),
		Browser:     browser,
		OS:          os,
		Device:      device,
		Path:        req.Path,
		Referrer:    referrer,
		ScreenSize:  req.ScreenSize,
		Country:     country,
		City:        city,
		Timestamp:   sampleTime,
		DurationSec: req.DurationSec,
		ScrollDepth: req.ScrollDepth,
		UTMSource:   req.UTMSource,
		UTMMedium:   req.UTMMedium,
		UTMCampaign: req.UTMCampaign,
		UTMContent:  req.UTMContent,
		UTMTerm:     req.UTMTerm,
		LCP:         req.LCP,
		INP:         req.INP,
		CLS:         req.CLS,
		CLSPresent:  req.CLSPresent,
		FCP:         req.FCP,
		TTFB:        req.TTFB,
	}) {
		c.Response().Header().Set("Retry-After", "5")
		return c.NoContent(http.StatusServiceUnavailable)
	}

	return c.NoContent(http.StatusNoContent)
}

// servePixel returns a 1x1 transparent GIF with anti-cache headers.
func servePixel(c echo.Context) error {
	h := c.Response().Header()
	h.Set("Content-Type", "image/gif")
	h.Set("Cache-Control", "no-cache, no-store, must-revalidate, private")
	h.Set("Pragma", "no-cache")
	h.Set("Expires", "Thu, 01 Jan 1970 00:00:00 GMT")
	return c.Blob(http.StatusOK, "image/gif", transparentGIF)
}

// CollectPixel handles visit tracking via a 1x1 GIF pixel (no JavaScript required).
// Always returns 200 + valid GIF, even on errors or DNT, to prevent broken images.
func (h *Handler) CollectPixel(c echo.Context) error {
	// DNT: honor Do Not Track, but still return the pixel
	if c.Request().Header.Get("DNT") == "1" {
		return servePixel(c)
	}

	siteID := c.QueryParam("id")
	if siteID == "" {
		return servePixel(c)
	}

	if _, err := uuid.Parse(siteID); err != nil {
		return servePixel(c)
	}

	// Per-site rate limiting
	if !h.store.AllowSiteWrite(siteID) {
		return servePixel(c)
	}

	userAgent := c.Request().UserAgent()
	ip := c.RealIP()

	// Look up site salt from cache
	salt, siteType, ok := h.store.GetCachedSalt(siteID)
	if !ok {
		site, err := h.userDB.GetSite(siteID)
		if err != nil || site == nil {
			return servePixel(c)
		}
		salt = site.Salt
		siteType = site.Type
		h.store.CacheSite(siteID, salt, siteType)
	}

	// Extract page path from Referer header (the page embedding the pixel)
	var pagePath string
	if referer := c.Request().Referer(); referer != "" {
		if u, err := url.Parse(referer); err == nil {
			pagePath = u.Path
			if pagePath == "" {
				pagePath = "/"
			}
		}
	}

	// Traffic source referrer from query param (not HTTP Referer, which is the embedding page)
	referrer := CleanReferrer(c.QueryParam("ref"))

	// Handle bot visits separately
	if IsBot(userAgent) {
		h.store.EnqueueBotVisit(&BotVisit{
			SiteID:    siteID,
			BotName:   ExtractBotName(userAgent),
			IPHash:    HashIP(salt, ip),
			UserAgent: userAgent,
			Path:      pagePath,
			Timestamp: time.Now().UTC(),
		})
		return servePixel(c)
	}

	visitorID := GenerateVisitorID(salt, ip, userAgent)
	browser, os, device := ParseUserAgent(userAgent)
	if siteType == "native" {
		browser = extractAppVersion(userAgent)
	}

	// GeoIP lookup
	var country, city string
	if h.geoIP != nil {
		country, city = h.geoIP.Lookup(ip)
	}

	h.store.EnqueueVisit(&Visit{
		SiteID:    siteID,
		VisitorID: visitorID,
		SessionID: generateSessionID(visitorID),
		IPHash:    HashIP(salt, ip),
		Browser:   browser,
		OS:        os,
		Device:    device,
		Path:      pagePath,
		Referrer:  referrer,
		Country:   country,
		City:      city,
		Timestamp: time.Now().UTC(),
	})

	return servePixel(c)
}

// Apply the same privacy boundary to older snippets before storing automatic events.
func sanitizeAutomaticProps(name string, props map[string]string) {
	switch name {
	case "nanolytica_outbound", "nanolytica_file_download":
		if value, ok := props["url"]; ok {
			props["url"] = automaticURL(value, false)
		}
	case "nanolytica_404":
		if value, ok := props["referrer"]; ok {
			props["referrer"] = automaticURL(value, true)
		}
	default:
		return
	}
	for key, value := range props {
		if len(value) > MaxPropValueLen {
			delete(props, key)
		}
	}
}

func automaticURL(value string, originOnly bool) string {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return ""
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	parsed.RawFragment = ""
	if originOnly {
		parsed.Path = ""
		parsed.RawPath = ""
	}
	return parsed.String()
}

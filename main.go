// Nanolytica - Self-hosted privacy-first analytics with SQLite
package main

import (
	"context"
	"embed"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/eringen/nanolytica/internal/sqlitedb"
	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
)

//go:embed static/js/analytics.min.js
var embeddedTrackingScript embed.FS

// Version, Commit and DeployDate are set at build time via -ldflags.
var Version = "dev"
var Commit = "unknown"
var DeployDate = "" // Deployment start date in dd/mm/yyyy format; omitted when unavailable.

func main() {
	// Built-in health check probe for Docker (no curl needed in the runtime image)
	if len(os.Args) > 1 && os.Args[1] == "-health" {
		resp, err := http.Get("http://localhost:" + getEnv("PORT", "8080") + "/health")
		if err != nil || resp.StatusCode != http.StatusOK {
			os.Exit(1)
		}
		os.Exit(0)
	}

	// Structured JSON logging
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))

	// Run mode: all (default), collect, or dashboard
	mode := getEnv("NANOLYTICA_MODE", "all")
	switch mode {
	case "all", "collect", "dashboard":
	default:
		slog.Error("invalid NANOLYTICA_MODE", "mode", mode)
		os.Exit(1)
	}
	needsCollect := mode == "all" || mode == "collect"
	needsDashboard := mode == "all" || mode == "dashboard"

	// Initialize user database (SQLite)
	userDBPath := getEnv("NANOLYTICA_USER_DB", filepath.Join(filepath.Dir(getEnv("NANOLYTICA_DB_PATH", "data/nanolytica.db")), "users.sqlite"))
	analyticsPath := getEnv("NANOLYTICA_ANALYTICS_DB", filepath.Join(filepath.Dir(getEnv("NANOLYTICA_DB_PATH", "data/nanolytica.db")), "analytics.sqlite"))
	if err := validateDatabasePaths(getEnv("NANOLYTICA_DB_PATH", "data/nanolytica.db"), userDBPath, analyticsPath); err != nil {
		slog.Error("invalid database paths", "error", err)
		os.Exit(1)
	}
	if err := os.MkdirAll(filepath.Dir(userDBPath), 0o755); err != nil {
		slog.Error("failed to create data directory", "error", err)
		os.Exit(1)
	}
	userDB, err := NewUserDB(userDBPath)
	if err != nil {
		slog.Error("failed to initialize user database", "error", err)
		os.Exit(1)
	}
	defer userDB.Close()

	if err := os.MkdirAll(filepath.Dir(analyticsPath), 0o755); err != nil {
		slog.Error("create analytics directory", "error", err)
		os.Exit(1)
	}
	analyticsConn, err := sqlitedb.Open(analyticsPath)
	if err != nil {
		slog.Error("open SQLite analytics", "error", err)
		os.Exit(1)
	}
	defer analyticsConn.Close()
	if err = analyticsConn.Migrate(context.Background()); err != nil {
		slog.Error("migrate analytics", "error", err)
		os.Exit(1)
	}

	adminID, err := bootstrapAdmin(userDB)
	if err != nil {
		slog.Error("initialize administrator", "error", err)
		os.Exit(1)
	}
	if err = importLegacy(context.Background(), userDB, analyticsConn, adminID, getEnv("NANOLYTICA_DB_PATH", "data/nanolytica.db")); err != nil {
		slog.Error("import legacy databases", "error", err)
		os.Exit(1)
	}

	stopRetention := startRetention(analyticsConn, getEnvInt("NANOLYTICA_RETENTION_DAYS", 365))
	defer stopRetention()

	// Create analytics store
	store := NewStore(analyticsConn, StoreConfig{
		WriteEnabled:   needsCollect,
		SiteRateLimit:  getEnvInt("NANOLYTICA_MAX_SITE_EVENTS_PER_MIN", 1000),
		StatsCacheTTL:  time.Duration(getEnvInt("NANOLYTICA_STATS_CACHE_TTL_SEC", 60)) * time.Second,
		WriteQueueSize: getEnvInt("NANOLYTICA_WRITE_QUEUE_SIZE", 0),
		WriteBatchSize: getEnvInt("NANOLYTICA_WRITE_BATCH_SIZE", 0),
	})
	// Note: store.Close() is called explicitly during graceful shutdown (after HTTP server stops)
	// to ensure the write queue is fully drained before exit.

	if needsDashboard {
		// Start periodic cleanup of expired auth failure entries (in SQLite)
		stopAuthCleanup := userDB.StartAuthCleanup(authCleanupInterval, authWindowSec)
		defer stopAuthCleanup()

		// Delete unverified users after 1 hour (check every 10 minutes)
		stopUnverifiedCleanup := userDB.StartUnverifiedUserCleanup(10*time.Minute, 1*time.Hour)
		defer stopUnverifiedCleanup()

		// Initialize session secret
		initSessionSecret()
	}

	if needsCollect {
		// Cache tracking script in memory
		loadTrackingScript()

		// Pre-warm site cache to avoid SQLite lookups on first events after restart
		if sites, err := userDB.ListAllSites(); err == nil {
			for _, s := range sites {
				store.CacheSite(s.ID, s.Salt, s.Type)
			}
			slog.Info("site cache pre-warmed", "sites", len(sites))
		} else {
			slog.Warn("failed to pre-warm site cache", "error", err)
		}
	}

	// Cookie security: explicit env var takes priority, otherwise auto-detect from BASE_URL scheme
	cookieSecureEnv := getEnv("COOKIE_SECURE", "")
	cookieSecure := cookieSecureEnv == "true"
	if cookieSecureEnv == "" {
		baseURL := getEnv("BASE_URL", "http://localhost:8080")
		if strings.HasPrefix(baseURL, "https://") {
			cookieSecure = true
			slog.Info("auto-detected HTTPS from BASE_URL, enabling secure cookies")
		}
	}

	// SMTP configuration for email features
	smtpConfig := SMTPConfig{
		Host:     getEnv("SMTP_HOST", ""),
		Port:     getEnv("SMTP_PORT", "587"),
		Username: getEnv("SMTP_USERNAME", ""),
		Password: getEnv("SMTP_PASSWORD", ""),
		From:     getEnv("SMTP_FROM", "noreply@localhost"),
		BaseURL:  getEnv("BASE_URL", "http://localhost:8080"),
	}
	if needsDashboard && !smtpConfig.Enabled() {
		slog.Warn("SMTP not configured, new registrations and email delivery disabled")
	}

	// Initialize GeoIP database (optional)
	geoIPPath := getEnv("GEOIP_DB", "")
	geoIP, err := OpenGeoIP(geoIPPath)
	if err != nil {
		slog.Error("failed to open GeoIP database", "path", geoIPPath, "error", err)
		os.Exit(1)
	}
	if geoIP != nil && geoIP.Enabled() {
		defer geoIP.Close()
		slog.Info("GeoIP location tracking enabled", "path", geoIPPath)
	} else {
		slog.Info("GeoIP not configured, location tracking disabled")
	}

	// Startup config validation — warn about insecure or missing config
	if cookieSecure {
		slog.Info("cookies marked Secure (HTTPS)")
	} else {
		slog.Warn("COOKIE_SECURE not set, cookies will not have Secure flag — set to 'true' behind HTTPS")
	}
	slog.Info("startup config",
		"version", Version,
		"mode", mode,
		"analytics_db", analyticsPath,
		"user_db", userDBPath,
		"cookie_secure", cookieSecure,
		"smtp_enabled", smtpConfig.Enabled(),
		"geoip_enabled", geoIP.Enabled(),
		"site_rate_limit", getEnvInt("NANOLYTICA_MAX_SITE_EVENTS_PER_MIN", 1000),
		"max_sites_per_user", getEnvInt("NANOLYTICA_MAX_SITES_PER_USER", 50),
		"stats_cache_ttl_sec", getEnvInt("NANOLYTICA_STATS_CACHE_TTL_SEC", 60),
	)

	// Configure handler settings from environment
	dashboardQueryTimeout = time.Duration(getEnvInt("NANOLYTICA_DASHBOARD_TIMEOUT_SEC", 30)) * time.Second
	collectDebugLog = getEnv("NANOLYTICA_COLLECT_DEBUG", "") == "true"

	// Create handler
	maxSitesPerUser := getEnvInt("NANOLYTICA_MAX_SITES_PER_USER", 50)
	handler := NewHandler(store, userDB, geoIP, cookieSecure, smtpConfig, maxSitesPerUser, Version, Commit, DeployDate)
	var wsHub *WSHub
	if needsDashboard {
		wsHub = NewWSHub(handler)
		handler.wsHub = wsHub
		store.OnFlush = wsHub.NotifyFlush
	}

	// Setup Echo
	e := echo.New()
	e.HideBanner = true
	trustedProxies := getEnv("NANOLYTICA_TRUSTED_PROXIES", "")
	e.IPExtractor, err = configuredIPExtractor(trustedProxies)
	if err != nil {
		slog.Error("invalid proxy configuration", "error", err)
		os.Exit(1)
	}
	if needsCollect && geoIP.Enabled() && strings.TrimSpace(trustedProxies) == "" {
		slog.Warn("GeoIP uses direct peer addresses; behind a reverse proxy, set NANOLYTICA_TRUSTED_PROXIES to the proxy's actual peer CIDR to track visitor countries")
	}

	e.Use(middleware.Recover())

	// Skip heavy middleware on the collect endpoint
	collectSkipper := func(c echo.Context) bool {
		p := c.Path()
		return p == "/api/collect" || p == "/api/analytics/collect" || p == "/p.gif"
	}
	// Also skip Gzip on the WebSocket endpoint (uses its own compression)
	gzipSkipper := func(c echo.Context) bool {
		p := c.Path()
		return p == "/api/collect" || p == "/api/analytics/collect" || p == "/p.gif" || p == "/dashboard/ws"
	}

	e.Use(middleware.LoggerWithConfig(middleware.LoggerConfig{
		Skipper: collectSkipper,
		Format:  "${time_rfc3339} ${method} ${uri} ${status} ${latency_human}\n",
	}))

	e.Use(middleware.GzipWithConfig(middleware.GzipConfig{
		Skipper: gzipSkipper,
	}))

	e.Use(middleware.SecureWithConfig(middleware.SecureConfig{
		Skipper:               collectSkipper,
		XSSProtection:         "1; mode=block",
		ContentTypeNosniff:    "nosniff",
		XFrameOptions:         "DENY",
		ReferrerPolicy:        "strict-origin-when-cross-origin",
		ContentSecurityPolicy: "default-src 'self'; script-src 'self' 'unsafe-eval'; style-src 'self' 'unsafe-inline'; font-src 'self'; img-src 'self' data:; connect-src 'self' ws: wss:; frame-ancestors 'none'",
	}))

	e.Use(middleware.BodyLimitWithConfig(middleware.BodyLimitConfig{
		Skipper: collectSkipper,
		Limit:   "10K",
	}))

	// CSRF protection for all state-changing endpoints (skip cross-origin collect)
	e.Use(middleware.CSRFWithConfig(middleware.CSRFConfig{
		Skipper: func(c echo.Context) bool {
			p := c.Path()
			return p == "/api/collect" || p == "/api/analytics/collect" || p == "/p.gif"
		},
		TokenLookup:    "form:_csrf,header:X-CSRF-Token",
		CookieName:     "_csrf",
		CookiePath:     "/",
		CookieHTTPOnly: false, // JS needs to read for fetch calls
		CookieSameSite: http.SameSiteLaxMode,
		CookieSecure:   cookieSecure,
	}))

	// CORS for public endpoints (collect + health).
	// Must echo the request Origin (not wildcard *) because sendBeacon
	// sends credentials, and browsers reject * with credentials mode.
	corsOrigins := getEnv("NANOLYTICA_CORS_ORIGINS", "*")
	var allowedOrigins []string
	if corsOrigins == "*" {
		slog.Info("CORS allows all origins (default for public collect endpoint)")
		allowedOrigins = []string{"*"}
	} else {
		for _, o := range strings.Split(corsOrigins, ",") {
			if o = strings.TrimSpace(o); o != "" {
				allowedOrigins = append(allowedOrigins, o)
			}
		}
	}
	publicCORS := middleware.CORSWithConfig(middleware.CORSConfig{
		AllowOrigins:     allowedOrigins,
		AllowMethods:     []string{http.MethodGet, http.MethodPost, http.MethodOptions},
		AllowHeaders:     []string{echo.HeaderContentType},
		AllowCredentials: true,
		// Required for sendBeacon which sends credentials by default.
		// Safe here: the collect endpoint only accepts analytics payloads
		// and validates site_id — no session cookies are used.
		UnsafeWildcardOriginWithAllowCredentials: corsOrigins == "*",
	})
	publicGroup := e.Group("", publicCORS)

	// Health endpoint (always available) — checks SQLite, SQLite, write queue
	publicGroup.GET("/health", func(c echo.Context) error {
		status := "ok"
		checks := map[string]string{
			"status":  status,
			"mode":    mode,
			"version": Version,
			"time":    time.Now().UTC().Format(time.RFC3339),
		}

		// SQLite health
		if err := userDB.Ping(); err != nil {
			status = "degraded"
			checks["sqlite"] = "error: " + err.Error()
		} else {
			checks["sqlite"] = "ok"
		}

		// SQLite health
		ctx, cancel := context.WithTimeout(c.Request().Context(), 3*time.Second)
		defer cancel()
		if err := analyticsConn.Ping(ctx); err != nil {
			status = "degraded"
			checks["analytics_sqlite"] = "error: " + err.Error()
		} else {
			checks["analytics_sqlite"] = "ok"
		}

		// Write queue depth (only in collect mode)
		if needsCollect {
			depth := store.WriteQueueDepth()
			capacity := store.WriteQueueCapacity()
			for key, value := range store.WriteMetrics() {
				checks["write_"+key] = strconv.FormatInt(value, 10)
			}
			checks["write_queue_depth"] = strconv.Itoa(depth)
			checks["write_queue_capacity"] = strconv.Itoa(capacity)
			if store.CircuitBreakerOpen() {
				status = "degraded"
				checks["analytics_sqlite_writes"] = "circuit_breaker_open"
			} else if capacity > 0 && depth > capacity*80/100 {
				status = "degraded"
				checks["analytics_sqlite_writes"] = "queue_pressure"
			} else {
				checks["analytics_sqlite_writes"] = "ok"
			}
		}

		checks["status"] = status
		code := http.StatusOK
		if status != "ok" {
			code = http.StatusServiceUnavailable
		}
		return c.JSON(code, checks)
	})

	if needsCollect {
		// Rate limit the collect endpoint
		collectRateLimiter := middleware.RateLimiterWithConfig(middleware.RateLimiterConfig{
			Store: middleware.NewRateLimiterMemoryStoreWithConfig(
				middleware.RateLimiterMemoryStoreConfig{Rate: 5, Burst: 10, ExpiresIn: 5 * time.Minute},
			),
			IdentifierExtractor: func(c echo.Context) (string, error) {
				return c.RealIP(), nil
			},
			DenyHandler: func(c echo.Context, identifier string, err error) error {
				return c.NoContent(http.StatusTooManyRequests)
			},
		})

		publicGroup.GET("/nanolytica.js", serveTrackingScript)
		publicGroup.POST("/api/collect", handler.Collect, collectRateLimiter)
		publicGroup.POST("/api/analytics/collect", handler.Collect, collectRateLimiter)
		publicGroup.GET("/p.gif", handler.CollectPixel, collectRateLimiter)
	}

	if needsDashboard {
		e.GET("/admin/login", func(c echo.Context) error { return c.Redirect(http.StatusSeeOther, "/login") })
		e.GET("/admin", func(c echo.Context) error { return c.Redirect(http.StatusSeeOther, "/dashboard/") })
		e.GET("/admin/analytics", func(c echo.Context) error { return c.Redirect(http.StatusSeeOther, "/dashboard/") })
		e.GET("/admin/analytics/*", func(c echo.Context) error { return c.Redirect(http.StatusSeeOther, "/dashboard/") })
		// Static files with cache headers
		e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
			return func(c echo.Context) error {
				p := c.Request().URL.Path
				if strings.HasPrefix(p, "/static/") {
					switch {
					case strings.HasPrefix(p, "/static/fonts/"):
						c.Response().Header().Set("Cache-Control", "public, max-age=31536000, immutable")
					case c.QueryParam("v") != "":
						c.Response().Header().Set("Cache-Control", "public, max-age=31536000, immutable")
					default:
						c.Response().Header().Set("Cache-Control", "public, max-age=604800")
					}
					// Required so static assets pass the dashboard's
					// Cross-Origin-Embedder-Policy: require-corp gate.
					c.Response().Header().Set("Cross-Origin-Resource-Policy", "same-origin")
				}
				return next(c)
			}
		})
		serveEmbeddedStatic(e)
		e.GET("/static/js/report-worker.bundle.js", serveReportWorker)

		// Auth routes (public)
		e.GET("/login", handler.HandleLoginPage)
		e.POST("/login", handler.HandleLogin)
		e.GET("/register", handler.HandleRegisterPage)
		e.POST("/register", handler.HandleRegister)
		e.POST("/logout", handler.HandleLogout)

		// Auth fragments (for talkDOM loading on homepage)
		e.GET("/fragments/login", handler.GetLoginFragment)
		e.GET("/fragments/register", handler.GetRegisterFragment)

		// Rate limiter for public auth-adjacent endpoints (prevent token brute-force)
		authRateLimiter := middleware.RateLimiterWithConfig(middleware.RateLimiterConfig{
			Store: middleware.NewRateLimiterMemoryStoreWithConfig(
				middleware.RateLimiterMemoryStoreConfig{Rate: 2, Burst: 5, ExpiresIn: 5 * time.Minute},
			),
			IdentifierExtractor: func(c echo.Context) (string, error) {
				return c.RealIP(), nil
			},
			DenyHandler: func(c echo.Context, _ string, _ error) error {
				return c.String(http.StatusTooManyRequests, "Too many requests. Please try again later.")
			},
		})

		// New accounts require an emailed code before creating a user or session.
		e.GET("/register/verify", handler.HandleRegistrationCodePage)
		e.POST("/register/verify", handler.HandleRegistrationCode, authRateLimiter)
		e.POST("/register/resend", handler.HandleRegistrationResend, authRateLimiter)

		// Legacy email verification links remain valid for existing unverified users.
		// Email verification (public, rate-limited)
		e.GET("/verify-email", handler.HandleVerifyEmail, authRateLimiter)

		// Password reset (public, rate-limited)
		e.GET("/forgot-password", handler.HandleForgotPasswordPage)
		e.POST("/forgot-password", handler.HandleForgotPassword)
		e.GET("/reset-password", handler.HandleResetPasswordPage, authRateLimiter)
		e.POST("/reset-password", handler.HandleResetPassword)

		// SEO files
		e.File("/robots.txt", "static/robots.txt")
		e.File("/sitemap.xml", "static/sitemap.xml")
		e.File("/llms.txt", "static/llms.txt")

		// Homepage (public landing page)
		e.GET("/", handler.HandleHomePage)
		e.GET("/documents", handler.HandleDocsPage)
		e.GET("/fragments/documents", handler.GetDocsFragment)
		registerPublicContentRoutes(e)

		e.GET("/invite", handler.HandleInvitation)
		e.POST("/invite", handler.HandleInvitation)

		// Public dashboards (no auth).
		// COOP+COEP+relaxed CSP enable the in-browser AI report generator
		// (SharedArrayBuffer / WASM threads / blob workers) on public dashboards.
		// Same scoping rationale as /dashboard/* — same-origin assets only.
		pub := e.Group("/public/:id", func(next echo.HandlerFunc) echo.HandlerFunc {
			return func(c echo.Context) error {
				h := c.Response().Header()
				h.Set("Cross-Origin-Opener-Policy", "same-origin")
				h.Set("Cross-Origin-Embedder-Policy", "require-corp")
				h.Set("Content-Security-Policy",
					"default-src 'self'; "+
						"script-src 'self' 'unsafe-eval' 'wasm-unsafe-eval' blob:; "+
						"worker-src 'self' blob:; "+
						"style-src 'self' 'unsafe-inline'; "+
						"font-src 'self'; "+
						"img-src 'self' data:; "+
						"connect-src 'self' blob: "+reportModelSources+"; "+
						"frame-ancestors 'none'")
				return next(c)
			}
		})
		pub.GET("", handler.PublicDashboardHTML)
		pub.GET("/fragments/stats", handler.PublicGetStatsFragment)
		pub.GET("/api/chart", handler.PublicGetChart)
		pub.GET("/fragments/bot-stats", handler.PublicGetBotStatsFragment)
		pub.GET("/fragments/page-breakdown", handler.PublicGetPageBreakdownFragment)
		pub.GET("/fragments/top-pages", handler.PublicGetTopPagesFragment)
		pub.GET("/fragments/page-paths", handler.PublicGetPagePathsFragment)
		pub.GET("/fragments/dimension-values", handler.PublicGetDimensionValuesFragment)
		pub.GET("/fragments/reports", handler.PublicGetReportsFragment)
		pub.GET("/api/report-data", handler.PublicGetReportDataJSON)
		pub.GET("/api/export", handler.PublicExportStatsCSV)
		pub.GET("/fragments/insights/journey", handler.PublicGetInsightsJourneyFragment)
		pub.GET("/fragments/insights/retention", handler.PublicGetInsightsRetentionFragment)
		pub.GET("/fragments/insights/sessions", handler.PublicGetInsightsSessionsFragment)
		pub.GET("/fragments/insights/session-detail", handler.PublicGetInsightsSessionDetailFragment)
		pub.GET("/fragments/insights/goals", handler.PublicGetInsightsGoalsFragment)
		pub.GET("/fragments/web-vitals", handler.PublicGetWebVitalsFragment)

		// Auth-only routes (session required, but email verification NOT required).
		authMiddleware := createAuthMiddleware(userDB)
		verifiedOnly := requireVerifiedEmail(userDB)

		// Verification pending page + resend endpoint are reachable while email
		// is still unverified so the user can act on the blocking screen.
		e.GET("/verify-pending", handler.HandleVerifyPending, authMiddleware)
		e.POST("/dashboard/resend-verification", handler.HandleResendVerification, authMiddleware)

		// Dashboard routes (session required + email verified).
		// COOP+COEP enable SharedArrayBuffer / WASM threads for the in-browser
		// AI report generator. Scoped to /dashboard/* — safe because the
		// authenticated layout only loads same-origin assets.
		dashboard := e.Group("/dashboard")
		dashboard.Use(authMiddleware, verifiedOnly, handler.requireTeam, func(next echo.HandlerFunc) echo.HandlerFunc {
			return func(c echo.Context) error {
				h := c.Response().Header()
				h.Set("Cross-Origin-Opener-Policy", "same-origin")
				h.Set("Cross-Origin-Embedder-Policy", "require-corp")
				// Relaxed CSP so the in-browser AI report generator can:
				//   - compile WASM (`wasm-unsafe-eval`)
				//   - spawn its inference worker from blob: URLs
				//   - download the model GGUF from huggingface.co
				h.Set("Content-Security-Policy",
					"default-src 'self'; "+
						"script-src 'self' 'unsafe-eval' 'wasm-unsafe-eval' blob:; "+
						"worker-src 'self' blob:; "+
						"style-src 'self' 'unsafe-inline'; "+
						"font-src 'self'; "+
						"img-src 'self' data:; "+
						"connect-src 'self' blob: "+reportModelSources+" ws: wss:; "+
						"frame-ancestors 'none'")
				return next(c)
			}
		})
		dashboard.GET("/", handler.DashboardHTML)
		dashboard.GET("", func(c echo.Context) error {
			return c.Redirect(http.StatusSeeOther, "/dashboard/")
		})

		// WebSocket for live dashboard updates
		dashboard.GET("/ws", handler.HandleDashboardWS)

		// Dashboard fragments
		dashboard.GET("/fragments/overview", handler.GetOverviewFragment)
		dashboard.GET("/fragments/stats", handler.GetStatsFragment)
		dashboard.GET("/api/chart", handler.GetChart)
		dashboard.GET("/fragments/bot-stats", handler.GetBotStatsFragment)
		dashboard.GET("/fragments/setup", handler.GetSetupFragment)
		dashboard.GET("/fragments/reports", handler.GetReportsFragment)
		dashboard.GET("/fragments/page-breakdown", handler.GetPageBreakdownFragment)
		dashboard.GET("/fragments/top-pages", handler.GetTopPagesFragment)
		dashboard.GET("/api/page-paths", handler.GetPagePathsAPI)
		dashboard.GET("/api/dimension-values", handler.GetDimensionValuesAPI)
		dashboard.GET("/fragments/page-paths", handler.GetPagePathsFragment)
		dashboard.GET("/fragments/dimension-values", handler.GetDimensionValuesFragment)
		dashboard.GET("/fragments/consolidated", handler.GetConsolidatedFragment)

		// Settings
		dashboard.GET("/team", handler.HandleTeamPage)
		dashboard.POST("/team/create", handler.HandleTeamCreate)
		dashboard.POST("/team/invite", handler.HandleTeamInvite)
		dashboard.POST("/team/revoke", handler.HandleTeamRevoke)
		dashboard.POST("/team/member", handler.HandleTeamMember)
		dashboard.POST("/team/leave", handler.HandleTeamLeave)
		dashboard.POST("/team/transfer", handler.HandleTeamTransfer)
		dashboard.POST("/team/delete", handler.HandleTeamDelete)
		dashboard.GET("/settings", handler.HandleSettingsPage)
		dashboard.POST("/settings/profile", handler.HandleUpdateProfile)
		dashboard.POST("/settings/password", handler.HandleChangePassword)
		dashboard.POST("/settings/delete-account", handler.HandleDeleteAccount)
		dashboard.PUT("/api/theme", handler.HandleUpdateTheme)
		dashboard.PUT("/api/chart-metrics", handler.HandleUpdateChartMetrics)
		dashboard.PUT("/api/timezone", handler.HandleUpdateTimezone)

		// Dashboard API
		dashboard.GET("/api/export", handler.ExportStatsCSV)
		dashboard.GET("/api/report-data", handler.GetReportDataJSON)
		dashboard.POST("/api/sites", handler.AddSite)
		dashboard.DELETE("/api/sites", handler.DeleteSite)
		dashboard.PUT("/api/sites/public", handler.HandleSetSitePublic)
		dashboard.GET("/api/sites/verify", handler.VerifySiteScript)
		dashboard.GET("/api/consolidated", handler.GetConsolidatedStats)
		dashboard.POST("/api/combined-views", handler.CreateCombinedViewHandler)
		dashboard.DELETE("/api/combined-views", handler.DeleteCombinedViewHandler)

		// Insights fragments
		dashboard.GET("/fragments/insights/journey", handler.GetInsightsJourneyFragment)
		dashboard.GET("/fragments/insights/funnels", handler.GetInsightsFunnelsFragment)
		dashboard.GET("/fragments/insights/retention", handler.GetInsightsRetentionFragment)
		dashboard.GET("/fragments/insights/sessions", handler.GetInsightsSessionsFragment)
		dashboard.GET("/fragments/insights/session-detail", handler.GetInsightsSessionDetailFragment)
		dashboard.POST("/api/funnels", handler.CreateFunnelHandler)
		dashboard.DELETE("/api/funnels", handler.DeleteFunnelHandler)
		dashboard.GET("/fragments/insights/goals", handler.GetInsightsGoalsFragment)
		dashboard.POST("/api/goals", handler.CreateGoalHandler)
		dashboard.DELETE("/api/goals", handler.DeleteGoalHandler)
		dashboard.PUT("/api/sites/currency", handler.UpdateSiteCurrencyHandler)
		dashboard.PUT("/api/sites/tracking", handler.UpdateSiteTrackingHandler)
		dashboard.GET("/fragments/web-vitals", handler.GetWebVitalsFragment)
	}

	// Start server with graceful shutdown
	port := getEnv("PORT", "8080")
	slog.Info("server starting", "port", port, "mode", mode, "version", Version)

	go func() {
		if err := e.Start(":" + port); err != nil && err != http.ErrServerClosed {
			slog.Error("server error", "error", err)
			os.Exit(1)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	slog.Info("shutting down server")

	if wsHub != nil {
		wsHub.Shutdown()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := e.Shutdown(ctx); err != nil {
		slog.Error("server shutdown error", "error", err)
	}

	// Drain write queue before exiting — must happen after HTTP server stops
	// accepting new requests but before the process exits.
	queueDepth := store.WriteQueueDepth()
	if queueDepth > 0 {
		slog.Info("draining write queue before exit", "pending_items", queueDepth)
	}
	store.Close()
	slog.Info("server stopped", "drained_queue_items", queueDepth)
}

var cachedTrackingScript string

func loadTrackingScript() {
	data, err := embeddedTrackingScript.ReadFile("static/js/analytics.min.js")
	if err != nil {
		slog.Warn("tracking script not embedded, run 'make assets' before 'go build'")
		return
	}
	cachedTrackingScript = string(data)
}

func serveTrackingScript(c echo.Context) error {
	c.Response().Header().Set(echo.HeaderContentType, "application/javascript")
	c.Response().Header().Set("Cache-Control", "public, max-age=2592000, immutable")
	return c.String(http.StatusOK, cachedTrackingScript)
}

func getEnv(key, defaultValue string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return defaultValue
}

func getEnvInt(key string, defaultValue int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return defaultValue
}

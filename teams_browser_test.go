package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
)

// Only launched explicitly by Playwright. Accounts, email delivery, and analytics
// are isolated test fixtures; membership, authentication, and CSRF use real code.
func TestTeamBrowserFixture(t *testing.T) {
	if os.Getenv("NANOLYTICA_TEAM_BROWSER_FIXTURE") != "1" {
		t.Skip("Playwright fixture only")
	}
	h, cleanup := integrationHandler(t)
	defer cleanup()
	owner := teamTestUser(t, h.userDB, "owner@teams.test")
	teamTestUser(t, h.userDB, "reader@teams.test")
	if _, err := h.userDB.CreateSite(owner.ID, "team-site.example", "web", ""); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	mail := map[string]string{}
	codes := map[string]string{}
	h.smtpConfig.Host = "fixture.invalid"
	h.invitationMailer = func(_ SMTPConfig, email, team, role, token string) error {
		mu.Lock()
		defer mu.Unlock()
		mail[email] = token
		return nil
	}
	h.registrationMailer = func(_ SMTPConfig, email, code string) error {
		mu.Lock()
		defer mu.Unlock()
		codes[email] = code
		return nil
	}
	h.wsHub = NewWSHub(h)
	defer h.wsHub.Shutdown()
	e := teamTestRouter(h)
	e.Use(middleware.Recover(), middleware.CSRFWithConfig(middleware.CSRFConfig{TokenLookup: "form:_csrf,header:X-CSRF-Token"}))
	e.Use(middleware.SecureWithConfig(middleware.SecureConfig{ContentSecurityPolicy: "default-src 'self'; script-src 'self' 'unsafe-eval'; style-src 'self' 'unsafe-inline'; font-src 'self'; img-src 'self' data:; connect-src 'self' ws: wss:; frame-ancestors 'none'"}))
	e.Static("/static", "static")
	e.GET("/login", h.HandleLoginPage)
	e.POST("/logout", h.HandleLogout)
	e.GET("/register", h.HandleRegisterPage)
	e.POST("/register", h.HandleRegister)
	e.GET("/register/verify", h.HandleRegistrationCodePage)
	e.POST("/register/verify", h.HandleRegistrationCode)
	e.GET("/fixture/mail", func(c echo.Context) error {
		mu.Lock()
		defer mu.Unlock()
		return c.JSON(http.StatusOK, map[string]string{"token": mail[c.QueryParam("email")], "code": codes[c.QueryParam("email")]})
	})
	g := e.Group("/dashboard", createAuthMiddleware(h.userDB), requireVerifiedEmail(h.userDB), h.requireTeam)
	g.GET("/ws", func(c echo.Context) error { return c.NoContent(http.StatusServiceUnavailable) })
	g.GET("/fragments/stats", func(c echo.Context) error {
		if _, err := h.getCurrentSite(c); err != nil {
			return c.NoContent(403)
		}
		return c.HTML(200, "<p>Team analytics fixture</p>")
	})
	server := httptest.NewServer(e)
	defer server.Close()
	fmt.Println("TEAM_BROWSER_URL=" + server.URL)
	// The test runner terminates this fixture after the browser suite.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	<-ctx.Done()
}

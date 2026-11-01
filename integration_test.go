package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
)

// integrationHandler creates a Handler backed by a real SQLite database.
// This exercises the full stack: handler → userDB → SQLite.
func integrationHandler(t *testing.T) (*Handler, func()) {
	t.Helper()
	ensureSessionSecret(t)

	tmpFile, err := os.CreateTemp("", "integration_test_*.db")
	if err != nil {
		t.Fatal(err)
	}
	tmpFile.Close()

	userDB, err := NewUserDB(tmpFile.Name())
	if err != nil {
		os.Remove(tmpFile.Name())
		t.Fatal(err)
	}

	store := newTestStore(1000)
	handler := NewHandler(store, userDB, nil, false, SMTPConfig{}, 50, "test", "abc123", "")

	cleanup := func() {
		userDB.Close()
		os.Remove(tmpFile.Name())
	}
	return handler, cleanup
}

// --- Full workflow integration tests ---

// TestIntegrationRegisterLoginFlow exercises: register → login → get session → access dashboard.
func TestIntegrationRegisterLoginFlow(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()

	// Step 1: Complete email verification before a session can be issued.
	e := echo.New()
	rec := completeTestSignup(t, h, "integration@test.com", "Test User")

	// Extract session cookie from registration response
	var sessionCookie string
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == sessionCookieName {
			sessionCookie = ck.Value
			break
		}
	}
	if sessionCookie == "" {
		t.Fatal("register: no session cookie set")
	}

	// Verify session cookie is valid
	userID, valid := verifySession(sessionCookie)
	if !valid {
		t.Fatal("register: session cookie is not valid")
	}
	if userID == "" {
		t.Fatal("register: userID from session is empty")
	}

	// Step 2: Verify user exists in database
	user, err := h.userDB.GetUserByEmail("integration@test.com")
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if user == nil {
		t.Fatal("user should exist after registration")
	}
	if user.FullName != "Test User" {
		t.Errorf("user.FullName = %q, want %q", user.FullName, "Test User")
	}

	// Step 3: Login with the registered credentials
	loginForm := url.Values{
		"email":    {"integration@test.com"},
		"password": {"securepassword123"},
	}
	loginReq := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(loginForm.Encode()))
	loginReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	loginRec := httptest.NewRecorder()
	loginCtx := e.NewContext(loginReq, loginRec)

	_ = h.HandleLogin(loginCtx)
	if loginRec.Code != http.StatusSeeOther {
		t.Fatalf("login: expected 303, got %d", loginRec.Code)
	}

	// Step 4: Login with wrong password should fail
	badForm := url.Values{
		"email":    {"integration@test.com"},
		"password": {"wrongpassword123"},
	}
	badReq := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(badForm.Encode()))
	badReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	badRec := httptest.NewRecorder()
	badCtx := e.NewContext(badReq, badRec)

	_ = h.HandleLogin(badCtx)
	if badRec.Code != http.StatusUnauthorized {
		t.Errorf("bad login: expected 401, got %d", badRec.Code)
	}
}

// TestIntegrationDuplicateRegistration verifies that duplicate email registration is rejected.
func TestIntegrationDuplicateRegistration(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()

	e := echo.New()
	form := url.Values{
		"full_name":        {"User One"},
		"email":            {"dupe@test.com"},
		"password":         {"securepassword123"},
		"password_confirm": {"securepassword123"},
	}

	completeTestSignup(t, h, "dupe@test.com", "User One")

	// Second registration with same email
	form.Set("full_name", "User Two")
	req2 := httptest.NewRequest(http.MethodPost, "/register", strings.NewReader(form.Encode()))
	req2.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	rec2 := httptest.NewRecorder()
	c2 := e.NewContext(req2, rec2)
	_ = h.HandleRegister(c2)
	// Should render the page again with error, not redirect
	if rec2.Code == http.StatusSeeOther {
		t.Error("duplicate registration should not redirect")
	}
	if !strings.Contains(rec2.Body.String(), "already exists") {
		t.Error("duplicate registration should show 'already exists' message")
	}
}

// TestIntegrationRegisterValidation tests registration validation rules.
func TestIntegrationRegisterValidation(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()

	tests := []struct {
		name     string
		form     url.Values
		wantText string
	}{
		{
			name: "missing fields",
			form: url.Values{
				"full_name": {""},
				"email":     {""},
				"password":  {""},
			},
			wantText: "required",
		},
		{
			name: "short password",
			form: url.Values{
				"full_name":        {"User"},
				"email":            {"short@test.com"},
				"password":         {"short"},
				"password_confirm": {"short"},
			},
			wantText: "12 characters",
		},
		{
			name: "mismatched passwords",
			form: url.Values{
				"full_name":        {"User"},
				"email":            {"mismatch@test.com"},
				"password":         {"securepassword123"},
				"password_confirm": {"differentpassword1"},
			},
			wantText: "do not match",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := echo.New()
			req := httptest.NewRequest(http.MethodPost, "/register", strings.NewReader(tt.form.Encode()))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			_ = h.HandleRegister(c)
			if rec.Code == http.StatusSeeOther {
				t.Error("invalid registration should not redirect")
			}
			if !strings.Contains(rec.Body.String(), tt.wantText) {
				t.Errorf("expected body to contain %q, got %s", tt.wantText, rec.Body.String())
			}
		})
	}
}

// TestIntegrationSiteLifecycle tests: register → add site → collect → delete site.
func TestIntegrationSiteLifecycle(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()

	e := echo.New()

	// Register user
	user, err := h.userDB.CreateUser("lifecycle@test.com", "Lifecycle Test", "securepassword123")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.userDB.SetEmailVerified(user.ID); err != nil {
		t.Fatal(err)
	}

	// Add first site
	form := url.Values{"site_name": {"first.example.com"}}
	req := httptest.NewRequest(http.MethodPost, "/dashboard/api/sites", strings.NewReader(form.Encode()))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set("user_id", user.ID)

	_ = h.AddSite(c)
	if rec.Code != http.StatusOK {
		t.Fatalf("add site: expected 200, got %d; body=%s", rec.Code, rec.Body.String())
	}

	var addResp map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &addResp); err != nil {
		t.Fatalf("parse add site response: %v", err)
	}
	siteID := addResp["site_id"]
	if siteID == "" {
		t.Fatal("add site: site_id should not be empty")
	}

	// Verify site appears in list
	sites, err := h.userDB.ListSites(user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(sites) != 1 {
		t.Fatalf("expected 1 site, got %d", len(sites))
	}
	if sites[0].Name != "first.example.com" {
		t.Errorf("site name = %q, want %q", sites[0].Name, "first.example.com")
	}

	// Collect a pageview for this site
	collectBody := `{"site_id":"` + siteID + `","path":"/hello","screen_size":"1920x1080"}`
	collectReq := httptest.NewRequest(http.MethodPost, "/api/collect", strings.NewReader(collectBody))
	collectReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	collectRec := httptest.NewRecorder()
	collectCtx := e.NewContext(collectReq, collectRec)

	_ = h.Collect(collectCtx)
	if collectRec.Code != http.StatusNoContent {
		t.Errorf("collect: expected 204, got %d", collectRec.Code)
	}
	if h.store.WriteQueueDepth() != 1 {
		t.Errorf("expected 1 item in queue, got %d", h.store.WriteQueueDepth())
	}

	// Add a duplicate site (should fail)
	dupeForm := url.Values{"site_name": {"first.example.com"}}
	dupeReq := httptest.NewRequest(http.MethodPost, "/dashboard/api/sites", strings.NewReader(dupeForm.Encode()))
	dupeReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	dupeRec := httptest.NewRecorder()
	dupeCtx := e.NewContext(dupeReq, dupeRec)
	dupeCtx.Set("user_id", user.ID)

	_ = h.AddSite(dupeCtx)
	if dupeRec.Code != http.StatusConflict {
		t.Errorf("duplicate site: expected 409, got %d", dupeRec.Code)
	}

	// Add second site
	form2 := url.Values{"site_name": {"second.example.com"}}
	req2 := httptest.NewRequest(http.MethodPost, "/dashboard/api/sites", strings.NewReader(form2.Encode()))
	req2.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	rec2 := httptest.NewRecorder()
	c2 := e.NewContext(req2, rec2)
	c2.Set("user_id", user.ID)

	_ = h.AddSite(c2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("add second site: expected 200, got %d", rec2.Code)
	}

	// Delete first site
	q := make(url.Values)
	q.Set("id", siteID)
	delReq := httptest.NewRequest(http.MethodDelete, "/dashboard/api/sites?"+q.Encode(), nil)
	delRec := httptest.NewRecorder()
	delCtx := e.NewContext(delReq, delRec)
	delCtx.Set("user_id", user.ID)

	_ = h.DeleteSite(delCtx)
	if delRec.Code != http.StatusOK {
		t.Errorf("delete site: expected 200, got %d", delRec.Code)
	}

	// Verify only second site remains
	sites, _ = h.userDB.ListSites(user.ID)
	if len(sites) != 1 {
		t.Fatalf("expected 1 site after deletion, got %d", len(sites))
	}
	if sites[0].Name != "second.example.com" {
		t.Errorf("remaining site = %q, want %q", sites[0].Name, "second.example.com")
	}
}

// TestIntegrationProfileUpdate tests: register → update name → verify changed.
func TestIntegrationProfileUpdate(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()

	user, err := h.userDB.CreateUser("profile@test.com", "Original Name", "securepassword123")
	if err != nil {
		t.Fatal(err)
	}

	e := echo.New()
	form := url.Values{"full_name": {"Updated Name"}}
	req := httptest.NewRequest(http.MethodPost, "/dashboard/settings/profile", strings.NewReader(form.Encode()))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set("user_id", user.ID)

	_ = h.HandleUpdateProfile(c)

	// Verify name was updated in database
	updated, err := h.userDB.GetUserByID(user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.FullName != "Updated Name" {
		t.Errorf("full_name = %q, want %q", updated.FullName, "Updated Name")
	}
}

// TestIntegrationPasswordChange tests: register → change password → login with new.
func TestIntegrationPasswordChange(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()

	user, err := h.userDB.CreateUser("pwchange@test.com", "Password User", "oldpassword12345")
	if err != nil {
		t.Fatal(err)
	}

	e := echo.New()

	// Change password
	form := url.Values{
		"current_password": {"oldpassword12345"},
		"new_password":     {"newpassword12345"},
		"confirm_password": {"newpassword12345"},
	}
	req := httptest.NewRequest(http.MethodPost, "/dashboard/settings/password", strings.NewReader(form.Encode()))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set("user_id", user.ID)

	_ = h.HandleChangePassword(c)

	// Login with new password should succeed
	loginForm := url.Values{
		"email":    {"pwchange@test.com"},
		"password": {"newpassword12345"},
	}
	loginReq := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(loginForm.Encode()))
	loginReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	loginRec := httptest.NewRecorder()
	loginCtx := e.NewContext(loginReq, loginRec)

	_ = h.HandleLogin(loginCtx)
	if loginRec.Code != http.StatusSeeOther {
		t.Errorf("login with new password: expected 303, got %d", loginRec.Code)
	}

	// Login with old password should fail
	oldForm := url.Values{
		"email":    {"pwchange@test.com"},
		"password": {"oldpassword12345"},
	}
	oldReq := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(oldForm.Encode()))
	oldReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	oldRec := httptest.NewRecorder()
	oldCtx := e.NewContext(oldReq, oldRec)

	_ = h.HandleLogin(oldCtx)
	if oldRec.Code != http.StatusUnauthorized {
		t.Errorf("login with old password: expected 401, got %d", oldRec.Code)
	}
}

// TestIntegrationDeleteAccount requires explicit team deletion before account deletion.
func TestIntegrationDeleteAccount(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()

	user, err := h.userDB.CreateUser("delete@test.com", "Delete Me", "securepassword123")
	if err != nil {
		t.Fatal(err)
	}

	// Add a site
	_, err = h.userDB.CreateSite(user.ID, "doomed.com", "web", "")
	if err != nil {
		t.Fatal(err)
	}

	if err := h.userDB.DeleteUser(user.ID); !errors.Is(err, ErrOwnsTeam) {
		t.Fatalf("owner deletion should be blocked: %v", err)
	}
	if _, err := h.userDB.DeleteTeam(user.ID, user.ID); err != nil {
		t.Fatal(err)
	}

	e := echo.New()
	form := url.Values{
		"confirm_email": {"delete@test.com"},
		"password":      {"securepassword123"},
	}
	req := httptest.NewRequest(http.MethodPost, "/dashboard/settings/delete-account", strings.NewReader(form.Encode()))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set("user_id", user.ID)

	_ = h.HandleDeleteAccount(c)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("delete account: expected 303, got %d; body=%s", rec.Code, rec.Body.String())
	}

	// User should no longer exist
	gone, err := h.userDB.GetUserByEmail("delete@test.com")
	if err != nil {
		t.Fatal(err)
	}
	if gone != nil {
		t.Error("user should be deleted")
	}

	// Sites should be cascade-deleted
	sites, _ := h.userDB.ListSites(user.ID)
	if len(sites) != 0 {
		t.Errorf("expected 0 sites after account deletion, got %d", len(sites))
	}

	// Login should fail
	loginForm := url.Values{
		"email":    {"delete@test.com"},
		"password": {"securepassword123"},
	}
	loginReq := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(loginForm.Encode()))
	loginReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	loginRec := httptest.NewRecorder()
	loginCtx := e.NewContext(loginReq, loginRec)

	_ = h.HandleLogin(loginCtx)
	if loginRec.Code != http.StatusUnauthorized {
		t.Errorf("login after deletion: expected 401, got %d", loginRec.Code)
	}
}

// TestIntegrationCrossTenantIsolation verifies users cannot access each other's sites.
func TestIntegrationCrossTenantIsolation(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()

	user1, _ := h.userDB.CreateUser("user1@test.com", "User One", "securepassword123")
	user2, _ := h.userDB.CreateUser("user2@test.com", "User Two", "securepassword123")

	site, _ := h.userDB.CreateSite(user1.ID, "user1site.com", "web", "")

	e := echo.New()

	// User2 tries to delete User1's site
	q := make(url.Values)
	q.Set("id", site.ID)
	req := httptest.NewRequest(http.MethodDelete, "/dashboard/api/sites?"+q.Encode(), nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set("user_id", user2.ID)

	_ = h.DeleteSite(c)
	if rec.Code != http.StatusNotFound {
		t.Errorf("cross-tenant delete: expected 404, got %d", rec.Code)
	}

	// Verify site still exists for user1
	sites, _ := h.userDB.ListSites(user1.ID)
	if len(sites) != 1 {
		t.Error("site should still exist after failed cross-tenant delete")
	}

	// User2 should see no sites
	sites2, _ := h.userDB.ListSites(user2.ID)
	if len(sites2) != 0 {
		t.Error("user2 should have no sites")
	}
}

// TestIntegrationCollectWithRateLimit tests that site rate limiting works end-to-end.
func TestIntegrationCollectWithRateLimit(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()

	// Set a low rate limit
	h.store.siteRateLimit = 3

	user, _ := h.userDB.CreateUser("ratelimit@test.com", "Rate Test", "securepassword123")
	site, _ := h.userDB.CreateSite(user.ID, "rated.example.com", "web", "")

	// Cache the site so collect can find it
	h.store.CacheSite(site.ID, site.Salt, site.Type)

	e := echo.New()

	// Send requests up to the limit
	for i := 0; i < 3; i++ {
		body := `{"site_id":"` + site.ID + `","path":"/page` + strings.Repeat("x", i) + `"}`
		req := httptest.NewRequest(http.MethodPost, "/api/collect", strings.NewReader(body))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)

		_ = h.Collect(c)
		if rec.Code != http.StatusNoContent {
			t.Errorf("request %d: expected 204, got %d", i, rec.Code)
		}
	}

	// Next request should be rate limited
	body := `{"site_id":"` + site.ID + `","path":"/extra"}`
	req := httptest.NewRequest(http.MethodPost, "/api/collect", strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	_ = h.Collect(c)
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("rate limited request: expected 429, got %d", rec.Code)
	}
}

// TestIntegrationLogoutClearsCookie verifies logout clears the session cookie.
func TestIntegrationLogoutClearsCookie(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()

	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/logout", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	_ = h.HandleLogout(c)

	if rec.Code != http.StatusSeeOther {
		t.Errorf("logout: expected 303, got %d", rec.Code)
	}

	found := false
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == sessionCookieName {
			found = true
			if ck.MaxAge != -1 {
				t.Error("session cookie should have MaxAge=-1 after logout")
			}
		}
	}
	if !found {
		t.Error("logout should set an expired session cookie")
	}
}

// TestIntegrationUserDBRateLimit tests auth rate limiting at the database level.
func TestIntegrationUserDBRateLimit(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()

	ip := "192.168.1.100"

	// Record failures up to the limit — should not be exceeded yet
	for i := 0; i < maxAuthAttempts; i++ {
		exceeded, err := h.userDB.RecordAuthFailure(ip, maxAuthAttempts, authWindowSec)
		if err != nil {
			t.Fatal(err)
		}
		if exceeded {
			t.Errorf("should not be exceeded at attempt %d of %d", i+1, maxAuthAttempts)
		}
	}

	// One more failure should exceed the limit
	exceeded, err := h.userDB.RecordAuthFailure(ip, maxAuthAttempts, authWindowSec)
	if err != nil {
		t.Fatal(err)
	}
	if !exceeded {
		t.Error("rate limit should be exceeded after max+1 attempts")
	}

	// Read-only check should also show exceeded
	exceeded2, err := h.userDB.CheckRateLimit(ip, maxAuthAttempts, authWindowSec)
	if err != nil {
		t.Fatal(err)
	}
	if !exceeded2 {
		t.Error("CheckRateLimit should show exceeded")
	}

	// Different IP should not be limited
	exceeded3, err := h.userDB.CheckRateLimit("10.0.0.1", maxAuthAttempts, authWindowSec)
	if err != nil {
		t.Fatal(err)
	}
	if exceeded3 {
		t.Error("different IP should not be rate limited")
	}
}

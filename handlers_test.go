package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
)

// testHandler creates a Handler backed by a real SQLite temp DB and a minimal Store.
func testHandler(t *testing.T) (*Handler, func()) {
	t.Helper()
	ensureSessionSecret(t)

	tmpFile, err := os.CreateTemp("", "handler_test_*.db")
	if err != nil {
		t.Fatal(err)
	}
	tmpFile.Close()

	userDB, err := NewUserDB(tmpFile.Name())
	if err != nil {
		os.Remove(tmpFile.Name())
		t.Fatal(err)
	}

	store := newTestStore(0)
	handler := NewHandler(store, userDB, nil, false, SMTPConfig{}, 50, "test", "abc123", "")

	cleanup := func() {
		userDB.Close()
		os.Remove(tmpFile.Name())
	}
	return handler, cleanup
}

// --- Collect endpoint ---

func TestCollectDNT(t *testing.T) {
	h, cleanup := testHandler(t)
	defer cleanup()

	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/api/collect", strings.NewReader(`{"site_id":"550e8400-e29b-41d4-a716-446655440000","path":"/"}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	req.Header.Set("DNT", "1")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	_ = h.Collect(c)
	if rec.Code != http.StatusNoContent {
		t.Errorf("DNT=1 should return 204, got %d", rec.Code)
	}
}

func TestCollectInvalidJSON(t *testing.T) {
	h, cleanup := testHandler(t)
	defer cleanup()

	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/api/collect", strings.NewReader(`{bad json`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	_ = h.Collect(c)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("invalid JSON should return 400, got %d", rec.Code)
	}
}

func TestCollectMissingSiteID(t *testing.T) {
	h, cleanup := testHandler(t)
	defer cleanup()

	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/api/collect", strings.NewReader(`{"path":"/"}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	_ = h.Collect(c)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("missing site_id should return 400, got %d", rec.Code)
	}
}

func TestCollectUnknownSite(t *testing.T) {
	h, cleanup := testHandler(t)
	defer cleanup()

	e := echo.New()
	body := `{"site_id":"550e8400-e29b-41d4-a716-446655440000","path":"/"}`
	req := httptest.NewRequest(http.MethodPost, "/api/collect", strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	_ = h.Collect(c)
	// Unknown site returns 204 (no content, silent)
	if rec.Code != http.StatusNoContent {
		t.Errorf("unknown site should return 204, got %d", rec.Code)
	}
}

func TestCollectValidRequest(t *testing.T) {
	h, cleanup := testHandler(t)
	defer cleanup()

	// Create a user and site
	user, err := h.userDB.CreateUser("collect@test.com", "Collect Test", "password12345678")
	if err != nil {
		t.Fatal(err)
	}
	site, err := h.userDB.CreateSite(user.ID, "test.example.com", "web", "")
	if err != nil {
		t.Fatal(err)
	}

	e := echo.New()
	body := `{"site_id":"` + site.ID + `","path":"/hello","screen_size":"1920x1080"}`
	req := httptest.NewRequest(http.MethodPost, "/api/collect", strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	_ = h.Collect(c)
	if rec.Code != http.StatusNoContent {
		t.Errorf("valid collect should return 204, got %d", rec.Code)
	}

	// Verify something was enqueued
	if h.store.WriteQueueDepth() != 1 {
		t.Errorf("expected 1 item in queue, got %d", h.store.WriteQueueDepth())
	}
}

// --- Collect: custom events ---

func TestCollectEventValid(t *testing.T) {
	h, cleanup := testHandler(t)
	defer cleanup()

	user, _ := h.userDB.CreateUser("event@test.com", "Event", "password12345678")
	site, _ := h.userDB.CreateSite(user.ID, "event.example.com", "web", "")

	e := echo.New()
	body := `{"site_id":"` + site.ID + `","path":"/checkout","event_name":"signup","props":{"plan":"pro","source":"hero"},"value":19.99}`
	req := httptest.NewRequest(http.MethodPost, "/api/collect", strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	_ = h.Collect(c)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("valid event should return 204, got %d", rec.Code)
	}

	if len(h.store.eventCh) != 1 {
		t.Fatalf("expected 1 event enqueued, got %d", len(h.store.eventCh))
	}
	ev := <-h.store.eventCh
	if ev.EventName != "signup" {
		t.Errorf("event_name = %q, want signup", ev.EventName)
	}
	if len(ev.PropKeys) != 2 || ev.PropKeys[0] != "plan" || ev.PropKeys[1] != "source" {
		t.Errorf("prop keys = %v, want [plan source] (sorted)", ev.PropKeys)
	}
	if ev.Value == nil || *ev.Value != 19.99 {
		t.Errorf("value = %v, want 19.99", ev.Value)
	}
	// Pageview must not have been enqueued alongside the event.
	if len(h.store.visitCh) != 0 {
		t.Errorf("event should not enqueue a visit, got %d visits", len(h.store.visitCh))
	}
}

func TestCollectEventInvalidName(t *testing.T) {
	h, cleanup := testHandler(t)
	defer cleanup()

	user, _ := h.userDB.CreateUser("evbad@test.com", "EventBad", "password12345678")
	site, _ := h.userDB.CreateSite(user.ID, "evbad.example.com", "web", "")

	e := echo.New()
	body := `{"site_id":"` + site.ID + `","path":"/","event_name":"bad name!"}`
	req := httptest.NewRequest(http.MethodPost, "/api/collect", strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	_ = h.Collect(c)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("invalid event name should return 400, got %d", rec.Code)
	}
}

func TestCollectEventTooManyProps(t *testing.T) {
	h, cleanup := testHandler(t)
	defer cleanup()

	user, _ := h.userDB.CreateUser("evprops@test.com", "EventProps", "password12345678")
	site, _ := h.userDB.CreateSite(user.ID, "evprops.example.com", "web", "")

	props := make(map[string]string)
	for i := 0; i < MaxPropCount+1; i++ {
		props[fmt.Sprintf("k%d", i)] = "v"
	}
	bodyBytes, _ := json.Marshal(map[string]any{
		"site_id":    site.ID,
		"path":       "/",
		"event_name": "signup",
		"props":      props,
	})

	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/api/collect", strings.NewReader(string(bodyBytes)))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	_ = h.Collect(c)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("props over limit should return 400, got %d", rec.Code)
	}
}

func TestCollectEventBotDropped(t *testing.T) {
	h, cleanup := testHandler(t)
	defer cleanup()

	user, _ := h.userDB.CreateUser("evbot@test.com", "EventBot", "password12345678")
	site, _ := h.userDB.CreateSite(user.ID, "evbot.example.com", "web", "")

	e := echo.New()
	body := `{"site_id":"` + site.ID + `","path":"/","event_name":"signup"}`
	req := httptest.NewRequest(http.MethodPost, "/api/collect", strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	req.Header.Set("User-Agent", "Googlebot/2.1 (+http://www.google.com/bot.html)")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	_ = h.Collect(c)
	if rec.Code != http.StatusNoContent {
		t.Errorf("bot event should return 204, got %d", rec.Code)
	}
	if len(h.store.eventCh) != 0 {
		t.Errorf("bot event should be dropped, got %d in queue", len(h.store.eventCh))
	}
	if len(h.store.botVisitCh) != 0 {
		t.Errorf("bot event should NOT route to bot_visits, got %d", len(h.store.botVisitCh))
	}
}

// --- Site management ---

func TestAddSiteValidation(t *testing.T) {
	h, cleanup := testHandler(t)
	defer cleanup()

	user, _ := h.userDB.CreateUser("sites@test.com", "Sites Test", "password12345678")
	_ = h.userDB.SetEmailVerified(user.ID)

	tests := []struct {
		name       string
		siteName   string
		wantStatus int
	}{
		{"empty name", "", http.StatusBadRequest},
		{"invalid chars", "hello world!", http.StatusBadRequest},
		{"starts with dot", ".example.com", http.StatusBadRequest},
		{"valid domain", "example.com", http.StatusOK},
		{"valid with hyphens", "my-site.example.com", http.StatusOK},
		{"valid with underscore", "my_site", http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := echo.New()
			form := url.Values{"site_name": {tt.siteName}}
			req := httptest.NewRequest(http.MethodPost, "/dashboard/api/sites", strings.NewReader(form.Encode()))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)
			c.Set("user_id", user.ID)

			_ = h.AddSite(c)
			if rec.Code != tt.wantStatus {
				t.Errorf("AddSite(%q) status = %d, want %d; body = %s",
					tt.siteName, rec.Code, tt.wantStatus, rec.Body.String())
			}
		})
	}
}

func TestAddSiteMaxLimit(t *testing.T) {
	h, cleanup := testHandler(t)
	defer cleanup()

	h.maxSitesPerUser = 2

	user, _ := h.userDB.CreateUser("limit@test.com", "Limit Test", "password12345678")
	_ = h.userDB.SetEmailVerified(user.ID)

	for i := 0; i < 2; i++ {
		e := echo.New()
		form := url.Values{"site_name": {strings.Repeat("a", i+1) + ".com"}}
		req := httptest.NewRequest(http.MethodPost, "/dashboard/api/sites", strings.NewReader(form.Encode()))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)
		c.Set("user_id", user.ID)
		_ = h.AddSite(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("site %d: expected 200, got %d", i, rec.Code)
		}
	}

	// Third site should fail
	e := echo.New()
	form := url.Values{"site_name": {"third.com"}}
	req := httptest.NewRequest(http.MethodPost, "/dashboard/api/sites", strings.NewReader(form.Encode()))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set("user_id", user.ID)
	_ = h.AddSite(c)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("third site should be rejected, got %d", rec.Code)
	}
}

func TestDeleteSite(t *testing.T) {
	h, cleanup := testHandler(t)
	defer cleanup()

	user, _ := h.userDB.CreateUser("delete@test.com", "Delete Test", "password12345678")
	site, _ := h.userDB.CreateSite(user.ID, "deleteme.com", "web", "")

	e := echo.New()
	q := make(url.Values)
	q.Set("id", site.ID)
	req := httptest.NewRequest(http.MethodDelete, "/dashboard/api/sites?"+q.Encode(), nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set("user_id", user.ID)

	_ = h.DeleteSite(c)
	if rec.Code != http.StatusOK {
		t.Errorf("DeleteSite expected 200, got %d", rec.Code)
	}

	var resp map[string]string
	json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["status"] != "ok" {
		t.Errorf("expected status ok, got %q", resp["status"])
	}

	// Verify deletion
	sites, _ := h.userDB.ListSites(user.ID)
	if len(sites) != 0 {
		t.Error("site should have been deleted")
	}
}

func TestDeleteSiteWrongUser(t *testing.T) {
	h, cleanup := testHandler(t)
	defer cleanup()

	user, _ := h.userDB.CreateUser("owner@test.com", "Owner Test", "password12345678")
	site, _ := h.userDB.CreateSite(user.ID, "owned.com", "web", "")

	e := echo.New()
	q := make(url.Values)
	q.Set("id", site.ID)
	req := httptest.NewRequest(http.MethodDelete, "/dashboard/api/sites?"+q.Encode(), nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set("user_id", "different-user-id")

	_ = h.DeleteSite(c)
	if rec.Code != http.StatusNotFound {
		t.Errorf("delete by wrong user should return 404, got %d", rec.Code)
	}
}

func TestDeleteSiteMissingID(t *testing.T) {
	h, cleanup := testHandler(t)
	defer cleanup()

	e := echo.New()
	req := httptest.NewRequest(http.MethodDelete, "/dashboard/api/sites", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set("user_id", "some-user")

	_ = h.DeleteSite(c)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("missing id should return 400, got %d", rec.Code)
	}
}

// --- Pixel endpoint ---

func TestPixelDNT(t *testing.T) {
	h, cleanup := testHandler(t)
	defer cleanup()

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/p.gif?id=550e8400-e29b-41d4-a716-446655440000", nil)
	req.Header.Set("DNT", "1")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	_ = h.CollectPixel(c)
	if rec.Code != http.StatusOK {
		t.Errorf("DNT pixel should return 200, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/gif" {
		t.Errorf("expected image/gif, got %q", ct)
	}
	if h.store.WriteQueueDepth() != 0 {
		t.Error("DNT should not enqueue any visit")
	}
}

func TestPixelMissingSiteID(t *testing.T) {
	h, cleanup := testHandler(t)
	defer cleanup()

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/p.gif", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	_ = h.CollectPixel(c)
	if rec.Code != http.StatusOK {
		t.Errorf("missing site_id pixel should return 200, got %d", rec.Code)
	}
	if h.store.WriteQueueDepth() != 0 {
		t.Error("missing site_id should not enqueue any visit")
	}
}

func TestPixelInvalidSiteID(t *testing.T) {
	h, cleanup := testHandler(t)
	defer cleanup()

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/p.gif?id=not-a-uuid", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	_ = h.CollectPixel(c)
	if rec.Code != http.StatusOK {
		t.Errorf("invalid site_id pixel should return 200, got %d", rec.Code)
	}
	if h.store.WriteQueueDepth() != 0 {
		t.Error("invalid site_id should not enqueue any visit")
	}
}

func TestPixelValidRequest(t *testing.T) {
	h, cleanup := testHandler(t)
	defer cleanup()

	user, err := h.userDB.CreateUser("pixel@test.com", "Pixel Test", "password12345678")
	if err != nil {
		t.Fatal(err)
	}
	site, err := h.userDB.CreateSite(user.ID, "pixel.example.com", "web", "")
	if err != nil {
		t.Fatal(err)
	}

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/p.gif?id="+site.ID, nil)
	req.Header.Set("Referer", "https://pixel.example.com/some/page")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	_ = h.CollectPixel(c)
	if rec.Code != http.StatusOK {
		t.Errorf("valid pixel should return 200, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/gif" {
		t.Errorf("expected image/gif, got %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc == "" {
		t.Error("expected Cache-Control header")
	}
	if h.store.WriteQueueDepth() != 1 {
		t.Errorf("expected 1 item in queue, got %d", h.store.WriteQueueDepth())
	}
}

func TestPixelBotDetection(t *testing.T) {
	h, cleanup := testHandler(t)
	defer cleanup()

	user, err := h.userDB.CreateUser("pixelbot@test.com", "Pixel Bot Test", "password12345678")
	if err != nil {
		t.Fatal(err)
	}
	site, err := h.userDB.CreateSite(user.ID, "pixelbot.example.com", "web", "")
	if err != nil {
		t.Fatal(err)
	}

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/p.gif?id="+site.ID, nil)
	req.Header.Set("User-Agent", "Googlebot/2.1 (+http://www.google.com/bot.html)")
	req.Header.Set("Referer", "https://pixelbot.example.com/")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	_ = h.CollectPixel(c)
	if rec.Code != http.StatusOK {
		t.Errorf("bot pixel should return 200, got %d", rec.Code)
	}
	// Bot visit should be enqueued (to bot queue), total depth = 1
	if h.store.WriteQueueDepth() != 1 {
		t.Errorf("expected 1 item in queue (bot), got %d", h.store.WriteQueueDepth())
	}
}

func TestPixelWithRefParam(t *testing.T) {
	h, cleanup := testHandler(t)
	defer cleanup()

	user, err := h.userDB.CreateUser("pixelref@test.com", "Pixel Ref Test", "password12345678")
	if err != nil {
		t.Fatal(err)
	}
	site, err := h.userDB.CreateSite(user.ID, "pixelref.example.com", "web", "")
	if err != nil {
		t.Fatal(err)
	}

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/p.gif?id="+site.ID+"&ref=https://google.com", nil)
	req.Header.Set("Referer", "https://pixelref.example.com/landing")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64)")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	_ = h.CollectPixel(c)
	if rec.Code != http.StatusOK {
		t.Errorf("pixel with ref should return 200, got %d", rec.Code)
	}
	if h.store.WriteQueueDepth() != 1 {
		t.Errorf("expected 1 item in queue, got %d", h.store.WriteQueueDepth())
	}
}

// --- Logout ---

func TestHandleLogout(t *testing.T) {
	h, cleanup := testHandler(t)
	defer cleanup()

	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/logout", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	_ = h.HandleLogout(c)
	if rec.Code != http.StatusSeeOther {
		t.Errorf("expected 303, got %d", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/login" {
		t.Errorf("expected redirect to /login, got %q", loc)
	}

	// Check session cookie is cleared
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == sessionCookieName && ck.MaxAge != -1 {
			t.Error("session cookie should have MaxAge=-1")
		}
	}
}

// --- Helper function tests ---

func TestGetCSRFToken(t *testing.T) {
	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	// No csrf set
	if token := getCSRFToken(c); token != "" {
		t.Errorf("expected empty csrf token, got %q", token)
	}

	// With csrf set
	c.Set("csrf", "test-token-123")
	if token := getCSRFToken(c); token != "test-token-123" {
		t.Errorf("expected test-token-123, got %q", token)
	}
}

func TestSiteNameRegex(t *testing.T) {
	valid := []string{"example.com", "my-site", "test_site", "a", "123.456", "A-z.0_9"}
	for _, v := range valid {
		if !siteNameRegex.MatchString(v) {
			t.Errorf("siteNameRegex should match %q", v)
		}
	}

	invalid := []string{".example", "-start", "_start", "hello world", "site!", "a@b", ""}
	for _, v := range invalid {
		if siteNameRegex.MatchString(v) {
			t.Errorf("siteNameRegex should not match %q", v)
		}
	}
}

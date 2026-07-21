package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
)

func registrationRequest(t *testing.T, handler echo.HandlerFunc, path string, form url.Values, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(req, rec)
	c.Set("csrf", "test-csrf-token")
	if err := handler(c); err != nil {
		t.Fatal(err)
	}
	return rec
}

func signupForm(email, name string) url.Values {
	return url.Values{"email": {email}, "full_name": {name}, "password": {"securepassword123"}, "password_confirm": {"securepassword123"}}
}

func startTestSignup(t *testing.T, h *Handler, email, name string) (*http.Cookie, string) {
	t.Helper()
	h.smtpConfig.Host = "test.invalid"
	var code string
	h.registrationMailer = func(_ SMTPConfig, recipient, value string) error {
		if recipient != strings.ToLower(strings.TrimSpace(email)) {
			t.Errorf("recipient = %q", recipient)
		}
		code = value
		return nil
	}
	rec := registrationRequest(t, h.HandleRegister, "/register", signupForm(email, name), nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/register/verify" {
		t.Fatalf("signup: status %d, location %q, body %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if !regexp.MustCompile(`^[0-9]{6}$`).MatchString(code) {
		t.Fatalf("invalid code format %q", code)
	}
	var pendingCookie *http.Cookie
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == sessionCookieName {
			t.Fatal("session issued before verification")
		}
		if cookie.Name == registrationCookieName {
			pendingCookie = cookie
		}
	}
	if pendingCookie == nil || !pendingCookie.HttpOnly || pendingCookie.Path != "/register" || pendingCookie.SameSite != http.SameSiteLaxMode || pendingCookie.MaxAge != 600 {
		t.Fatalf("invalid pending cookie: %+v", pendingCookie)
	}
	user, err := h.userDB.GetUserByEmail(strings.TrimSpace(email))
	if err != nil || user != nil {
		t.Fatalf("account created before verification: %+v, %v", user, err)
	}
	pending, err := h.userDB.GetPendingRegistration(pendingCookie.Value)
	if err != nil || pending == nil {
		t.Fatalf("pending signup: %+v, %v", pending, err)
	}
	if !CheckPassword(pending.PasswordHash, "securepassword123") || pending.CodeDigest == code || pending.CodeDigest != registrationDigest(pending.ID, code) {
		t.Fatal("pending secrets not hashed correctly")
	}
	return pendingCookie, code
}

func completeTestSignup(t *testing.T, h *Handler, email, name string) *httptest.ResponseRecorder {
	t.Helper()
	cookie, code := startTestSignup(t, h, email, name)
	rec := registrationRequest(t, h.HandleRegistrationCode, "/register/verify", url.Values{"code": {code}}, cookie)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/dashboard/" {
		t.Fatalf("verify: %d, %s", rec.Code, rec.Body.String())
	}
	user, err := h.userDB.GetUserByEmail(strings.TrimSpace(email))
	if err != nil || user == nil || !user.EmailVerified {
		t.Fatalf("verified user: %+v, %v", user, err)
	}
	pending, err := h.userDB.GetPendingRegistration(cookie.Value)
	if err != nil || pending != nil {
		t.Fatalf("challenge not consumed: %+v, %v", pending, err)
	}
	return rec
}

func TestRegistrationUnavailable(t *testing.T) {
	for _, mode := range []string{"disabled", "failed"} {
		t.Run(mode, func(t *testing.T) {
			h, cleanup := integrationHandler(t)
			defer cleanup()
			if mode == "failed" {
				h.smtpConfig.Host = "test.invalid"
			}
			h.registrationMailer = func(SMTPConfig, string, string) error {
				if mode == "disabled" {
					t.Error("sent with SMTP disabled")
				}
				return errors.New("SMTP unavailable")
			}
			rec := registrationRequest(t, h.HandleRegister, "/register", signupForm("new@example.com", "New User"), nil)
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d", rec.Code)
			}
			for _, table := range []string{"users", "pending_registrations"} {
				var count int
				if err := h.userDB.db.QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil {
					t.Fatal(err)
				}
				if count != 0 {
					t.Fatalf("%s has %d rows", table, count)
				}
			}
			if len(rec.Result().Cookies()) != 0 {
				t.Fatal("cookie issued on failure")
			}
		})
	}
}

func TestRegistrationNormalizesEmail(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()
	completeTestSignup(t, h, "  New@Example.COM  ", "New User")
	user, err := h.userDB.GetUserByEmail("NEW@example.com")
	if err != nil || user == nil || user.Email != "new@example.com" {
		t.Fatalf("normalized user: %+v %v", user, err)
	}
}

func TestRegistrationRejectsInvalidEmail(t *testing.T) {
	for _, email := range []string{"broken", "User <user@example.com>", "a@example.com\r\nBcc: b@example.com"} {
		t.Run(email, func(t *testing.T) {
			h, cleanup := integrationHandler(t)
			defer cleanup()
			rec := registrationRequest(t, h.HandleRegister, "/register", signupForm(email, "User"), nil)
			if !strings.Contains(rec.Body.String(), "valid email address") {
				t.Fatal("invalid email accepted")
			}
		})
	}
}

func TestRegistrationAttemptLimit(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()
	cookie, code := startTestSignup(t, h, "attempts@example.com", "User")
	for i := 0; i < registrationMaxAttempts; i++ {
		rec := registrationRequest(t, h.HandleRegistrationCode, "/register/verify", url.Values{"code": {"wrong!"}}, cookie)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("attempt %d status %d", i, rec.Code)
		}
	}
	rec := registrationRequest(t, h.HandleRegistrationCode, "/register/verify", url.Values{"code": {code}}, cookie)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Too many incorrect attempts") {
		t.Fatal("locked challenge accepted")
	}
	if _, err := h.userDB.ResendRegistrationCode(cookie.Value); !errors.Is(err, errRegistrationCode) {
		t.Fatalf("locked challenge resend: %v", err)
	}
	if user, err := h.userDB.GetUserByEmail("attempts@example.com"); err != nil || user != nil {
		t.Fatal("locked signup created account")
	}
}

func TestRegistrationExpiryAndBrowserBinding(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()
	cookie, code := startTestSignup(t, h, "expiry@example.com", "User")
	rec := registrationRequest(t, h.HandleRegistrationCode, "/register/verify", url.Values{"code": {code}}, nil)
	if rec.Header().Get("Location") != "/register?expired=1" {
		t.Fatal("code accepted without browser cookie")
	}
	if _, err := h.userDB.db.Exec("UPDATE pending_registrations SET expires_at = ? WHERE id = ?", time.Now().Add(-time.Second).Unix(), cookie.Value); err != nil {
		t.Fatal(err)
	}
	if _, err := h.userDB.CompleteRegistration(cookie.Value, code); !errors.Is(err, errRegistrationCode) {
		t.Fatalf("expired verification: %v", err)
	}
	if _, err := h.userDB.ResendRegistrationCode(cookie.Value); !errors.Is(err, errRegistrationCode) {
		t.Fatalf("expired resend: %v", err)
	}
	rec = registrationRequest(t, h.HandleRegistrationCode, "/register/verify", url.Values{"code": {code}}, cookie)
	if rec.Header().Get("Location") != "/register?expired=1" {
		t.Fatal("expired challenge accepted")
	}
	h.userDB.CleanupAuthFailures(authWindowSec)
	var count int
	if err := h.userDB.db.QueryRow("SELECT count(*) FROM pending_registrations").Scan(&count); err != nil || count != 0 {
		t.Fatalf("expired cleanup: %d %v", count, err)
	}
}

func TestRegistrationResendLimits(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()
	cookie, oldCode := startTestSignup(t, h, "resend@example.com", "User")
	if _, err := h.userDB.CompleteRegistration(cookie.Value, "wrong!"); !errors.Is(err, errRegistrationCode) {
		t.Fatal(err)
	}
	rec := registrationRequest(t, h.HandleRegistrationResend, "/register/resend", nil, cookie)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("cooldown status %d", rec.Code)
	}
	// Only age the account cooldown, leaving the IP budget intact.
	if _, err := h.userDB.db.Exec("UPDATE auth_failures SET attempted_at = ? WHERE ip LIKE 'mail-account:%'", time.Now().Add(-2*time.Minute).UTC()); err != nil {
		t.Fatal(err)
	}
	var newCode string
	h.registrationMailer = func(_ SMTPConfig, _ string, code string) error { newCode = code; return nil }
	rec = registrationRequest(t, h.HandleRegistrationResend, "/register/resend", nil, cookie)
	if rec.Code != http.StatusOK || newCode == "" {
		t.Fatalf("resend: %d %s", rec.Code, rec.Body.String())
	}
	p, err := h.userDB.GetPendingRegistration(cookie.Value)
	if err != nil || p.Attempts != 1 || p.Resends != 1 {
		t.Fatalf("resend counters: %+v %v", p, err)
	}
	if p.CodeDigest != registrationDigest(p.ID, newCode) {
		t.Fatal("new code not stored")
	}
	// A random code may coincidentally repeat; verify invalidation when distinct.
	if oldCode != newCode {
		if _, err := h.userDB.CompleteRegistration(p.ID, oldCode); !errors.Is(err, errRegistrationCode) {
			t.Fatalf("old code accepted: %v", err)
		}
	}
	for i := 1; i < registrationMaxResends; i++ {
		if _, err := h.userDB.ResendRegistrationCode(p.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.userDB.ResendRegistrationCode(p.ID); !errors.Is(err, errRegistrationCode) {
		t.Fatalf("unlimited resend: %v", err)
	}
}

func TestRegistrationConcurrentConsumption(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()
	p, code, err := h.userDB.CreatePendingRegistration("race@example.com", "User", "securepassword123")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := h.userDB.CompleteRegistration(p.ID, code); results <- err }()
	}
	wg.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		} else if !errors.Is(err, errRegistrationCode) {
			t.Errorf("unexpected verification error: %v", err)
		}
	}
	if successes != 1 {
		t.Fatalf("successes = %d", successes)
	}
}

func TestRegistrationFormsAndCSRF(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()
	cookie, _ := startTestSignup(t, h, "forms@example.com", "User")
	e := echo.New()
	e.Use(middleware.CSRFWithConfig(middleware.CSRFConfig{TokenLookup: "form:_csrf"}))
	e.GET("/register/verify", h.HandleRegistrationCodePage)
	e.POST("/register/verify", h.HandleRegistrationCode)
	e.POST("/register/resend", h.HandleRegistrationResend)
	req := httptest.NewRequest(http.MethodGet, "/register/verify", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	for _, text := range []string{`autocomplete="one-time-code"`, `inputmode="numeric"`, `name="_csrf"`, `action="/register/verify"`, `action="/register/resend"`, "forms@example.com"} {
		if !strings.Contains(rec.Body.String(), text) {
			t.Errorf("missing %s", text)
		}
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("verification page may be cached")
	}
	for _, path := range []string{"/register/verify", "/register/resend"} {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest && rec.Code != http.StatusForbidden {
			t.Fatalf("CSRF missing on %s: %d", path, rec.Code)
		}
	}
}

func TestRegistrationConsumesOtherPendingCodes(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()
	first, code, err := h.userDB.CreatePendingRegistration("shared@example.com", "First", "securepassword123")
	if err != nil {
		t.Fatal(err)
	}
	second, secondCode, err := h.userDB.CreatePendingRegistration("SHARED@example.com", "Second", "anotherpassword123")
	if err != nil {
		t.Fatal(err)
	}
	// A code belongs to its challenge, even for the same email address.
	if second.CodeDigest == registrationDigest(first.ID, secondCode) {
		t.Fatal("code digest not bound to challenge")
	}
	if _, err = h.userDB.CompleteRegistration(first.ID, code); err != nil {
		t.Fatal(err)
	}
	if _, err = h.userDB.CompleteRegistration(second.ID, secondCode); !errors.Is(err, errRegistrationCode) {
		t.Fatalf("sibling challenge not consumed: %v", err)
	}
	user, err := h.userDB.GetUserByEmail(first.Email)
	if err != nil || user == nil || user.FullName != "First" || !CheckPassword(user.PasswordHash, "securepassword123") {
		t.Fatalf("wrong account created: %+v %v", user, err)
	}
}

func TestRegistrationPreservesExistingCaseVariants(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()
	for _, email := range []string{"Existing@example.com", "existing@example.com"} {
		if _, err := h.userDB.CreateUser(email, "Existing", "securepassword123"); err != nil {
			t.Fatal(err)
		}
	}
	for _, email := range []string{"Existing@example.com", "existing@example.com"} {
		user, err := h.userDB.GetUserByEmail(email)
		if err != nil || user == nil || user.Email != email {
			t.Fatalf("exact legacy email match: %+v %v", user, err)
		}
	}
	p, code, err := h.userDB.CreatePendingRegistration("EXISTING@example.com", "New", "securepassword123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.userDB.CompleteRegistration(p.ID, code); !errors.Is(err, errRegistrationExists) {
		t.Fatalf("duplicate account created: %v", err)
	}
}

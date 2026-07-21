package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
)

func ensureSessionSecret(t *testing.T) {
	t.Helper()
	if len(sessionSecret) == 0 {
		initSessionSecret()
	}
}

func TestSignAndVerifyToken(t *testing.T) {
	ensureSessionSecret(t)

	token := signToken(tokenPurposeVerifyEmail, "user-123")
	if token == "" {
		t.Fatal("signToken returned empty")
	}

	userID, valid := verifyToken(token, tokenPurposeVerifyEmail, verifyEmailTTL)
	if !valid {
		t.Error("token should be valid")
	}
	if userID != "user-123" {
		t.Errorf("userID = %q, want user-123", userID)
	}
}

func TestVerifyTokenWrongPurpose(t *testing.T) {
	ensureSessionSecret(t)

	token := signToken(tokenPurposeVerifyEmail, "user-123")
	_, valid := verifyToken(token, tokenPurposeResetPassword, resetPasswordTTL)
	if valid {
		t.Error("token with wrong purpose should be invalid")
	}
}

func TestVerifyTokenTampered(t *testing.T) {
	ensureSessionSecret(t)

	token := signToken(tokenPurposeResetPassword, "user-456")
	_, valid := verifyToken(token+"x", tokenPurposeResetPassword, resetPasswordTTL)
	if valid {
		t.Error("tampered token should be invalid")
	}
}

func TestVerifyTokenExpired(t *testing.T) {
	ensureSessionSecret(t)

	token := signToken(tokenPurposeResetPassword, "user-789")
	// Use maxAgeSec = -1 to simulate immediate expiration (any age > -1 is expired)
	_, valid := verifyToken(token, tokenPurposeResetPassword, -1)
	if valid {
		t.Error("expired token should be invalid")
	}
}

func TestVerifyTokenMalformed(t *testing.T) {
	ensureSessionSecret(t)

	cases := []string{
		"",
		"onlyone",
		"two|parts",
		"three|parts|here",
		"||||",
	}
	for _, tc := range cases {
		_, valid := verifyToken(tc, tokenPurposeVerifyEmail, verifyEmailTTL)
		if valid {
			t.Errorf("malformed token %q should be invalid", tc)
		}
	}
}

func TestAuthMiddlewareNoCookie(t *testing.T) {
	ensureSessionSecret(t)

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/dashboard/", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	mw := createAuthMiddleware()
	handler := mw(func(c echo.Context) error {
		return c.String(http.StatusOK, "ok")
	})

	_ = handler(c)
	if rec.Code != http.StatusSeeOther {
		t.Errorf("expected redirect 303, got %d", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/login" {
		t.Errorf("expected redirect to /login, got %q", loc)
	}
}

func TestAuthMiddlewareInvalidCookie(t *testing.T) {
	ensureSessionSecret(t)

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/dashboard/", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "garbage"})
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	mw := createAuthMiddleware()
	handler := mw(func(c echo.Context) error {
		return c.String(http.StatusOK, "ok")
	})

	_ = handler(c)
	if rec.Code != http.StatusSeeOther {
		t.Errorf("expected redirect 303, got %d", rec.Code)
	}
}

func TestAuthMiddlewareValidCookie(t *testing.T) {
	ensureSessionSecret(t)

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/dashboard/", nil)
	token := signSession("user-abc")
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	var gotUserID string
	mw := createAuthMiddleware()
	handler := mw(func(c echo.Context) error {
		gotUserID = getUserID(c)
		return c.String(http.StatusOK, "ok")
	})

	_ = handler(c)
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rec.Code)
	}
	if gotUserID != "user-abc" {
		t.Errorf("user_id = %q, want user-abc", gotUserID)
	}
}

func TestGetUserIDMissing(t *testing.T) {
	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	id := getUserID(c)
	if id != "" {
		t.Errorf("getUserID with no context value should return empty, got %q", id)
	}
}

func TestSetSessionCookie(t *testing.T) {
	ensureSessionSecret(t)

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	setSessionCookie(c, "user-xyz", false)

	cookies := rec.Result().Cookies()
	var found *http.Cookie
	for _, ck := range cookies {
		if ck.Name == sessionCookieName {
			found = ck
			break
		}
	}
	if found == nil {
		t.Fatal("session cookie not set")
	}
	if found.Secure {
		t.Error("cookie should not be secure when cookieSecure=false")
	}
	if !found.HttpOnly {
		t.Error("cookie should be HttpOnly")
	}

	userID, valid := verifySession(found.Value)
	if !valid {
		t.Error("session cookie value should be valid")
	}
	if userID != "user-xyz" {
		t.Errorf("userID = %q, want user-xyz", userID)
	}
}

func TestIsProductionBaseURL(t *testing.T) {
	tests := []struct {
		baseURL string
		want    bool
	}{
		{"", false},
		{"http://localhost:8080", false},
		{"https://localhost", false},
		{"http://127.0.0.1:8080", false},
		{"http://127.0.0.1", false},
		{"http://[::1]:8080", false},
		{"https://analytics.example.com", true},
		{"https://app.nanolytica.io/path", true},
		{"http://10.0.0.5:8080", true},
		{"https://my-server", true},
	}

	for _, tt := range tests {
		t.Run(tt.baseURL, func(t *testing.T) {
			t.Setenv("BASE_URL", tt.baseURL)
			got := isProductionBaseURL()
			if got != tt.want {
				t.Errorf("isProductionBaseURL() with BASE_URL=%q = %v, want %v", tt.baseURL, got, tt.want)
			}
		})
	}
}

func TestSetSessionCookieSecure(t *testing.T) {
	ensureSessionSecret(t)

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	setSessionCookie(c, "user-xyz", true)

	cookies := rec.Result().Cookies()
	for _, ck := range cookies {
		if ck.Name == sessionCookieName {
			if !ck.Secure {
				t.Error("cookie should be secure when cookieSecure=true")
			}
			return
		}
	}
	t.Fatal("session cookie not set")
}

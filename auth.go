package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
)

const (
	sessionCookieName   = "nanolytica_session"
	maxAuthAttempts     = 5
	authWindowSec       = 300 // 5 minutes
	authCleanupInterval = 10 * time.Minute
	sessionMaxAge       = 30 * 24 * 60 * 60 // 30 days

	tokenPurposeVerifyEmail   = "verify-email"
	tokenPurposeResetPassword = "reset-password"
	verifyEmailTTL            = 24 * 60 * 60 // 24 hours
	resetPasswordTTL          = 60 * 60      // 1 hour
)

// sessionSecret holds the HMAC key for signing session cookies.
var sessionSecret []byte

// initSessionSecret loads the session secret from the SESSION_SECRET env var
// (hex-encoded, at least 32 bytes). If not set, generates a random key —
// but only for local development. In production (non-localhost BASE_URL),
// the server refuses to start without a proper SESSION_SECRET.
func initSessionSecret() {
	if secret := os.Getenv("SESSION_SECRET"); secret != "" {
		decoded, err := hex.DecodeString(secret)
		if err != nil {
			slog.Error("SESSION_SECRET must be hex-encoded", "error", err)
			os.Exit(1)
		}
		if len(decoded) < 32 {
			slog.Error("SESSION_SECRET must be at least 32 bytes (64 hex characters)")
			os.Exit(1)
		}
		sessionSecret = decoded
		return
	}

	// No SESSION_SECRET set — only allow this for local development.
	if isProductionBaseURL() {
		slog.Error("SESSION_SECRET is required in production (BASE_URL is not localhost). " +
			"Generate one with: openssl rand -hex 32")
		os.Exit(1)
	}

	slog.Warn("SESSION_SECRET not set, generating random key — sessions will not persist across restarts")
	sessionSecret = make([]byte, 32)
	if _, err := rand.Read(sessionSecret); err != nil {
		slog.Error("failed to generate session secret", "error", err)
		os.Exit(1)
	}
}

// isProductionBaseURL returns true when BASE_URL points to a non-local host,
// indicating a production or staging deployment where a stable SESSION_SECRET
// is required for sessions to work across instances and restarts.
func isProductionBaseURL() bool {
	baseURL := os.Getenv("BASE_URL")
	if baseURL == "" {
		return false
	}
	// Strip scheme
	host := baseURL
	if idx := strings.Index(host, "://"); idx >= 0 {
		host = host[idx+3:]
	}
	// Handle bracket-wrapped IPv6 (e.g. "[::1]:8080")
	if strings.HasPrefix(host, "[") {
		if idx := strings.Index(host, "]"); idx >= 0 {
			host = host[1:idx]
		}
	} else {
		// Strip port and path for non-IPv6
		if idx := strings.IndexAny(host, ":/"); idx >= 0 {
			host = host[:idx]
		}
	}
	host = strings.ToLower(host)
	return host != "" && host != "localhost" && host != "127.0.0.1" && host != "::1"
}

// signSession creates a signed session token: "userID|timestamp|hmac".
func signSession(userID string, versions ...int64) string {
	ts := fmt.Sprintf("%d", time.Now().Unix())
	payload := userID + "|" + ts
	if len(versions) > 0 {
		payload += "|" + strconv.FormatInt(versions[0], 10)
	}
	mac := hmac.New(sha256.New, sessionSecret)
	mac.Write([]byte(payload))
	sig := hex.EncodeToString(mac.Sum(nil))
	return payload + "|" + sig
}

// verifySession checks a signed session token. Returns (userID, valid).
func verifySession(token string) (string, bool) {
	parts := strings.Split(token, "|")
	if len(parts) != 3 && len(parts) != 4 {
		return "", false
	}
	userID := parts[0]
	payload := strings.Join(parts[:len(parts)-1], "|")
	sig, err := hex.DecodeString(parts[len(parts)-1])
	if err != nil {
		return "", false
	}
	mac := hmac.New(sha256.New, sessionSecret)
	mac.Write([]byte(payload))
	if !hmac.Equal(mac.Sum(nil), sig) {
		return "", false
	}
	ts, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return "", false
	}
	if ts > time.Now().Unix()+60 || time.Now().Unix()-ts > int64(sessionMaxAge) {
		return "", false
	}
	return userID, true
}

// createAuthMiddleware returns middleware that checks for a valid session.
// Sets c.Set("user_id", userID) on success.
func createAuthMiddleware(databases ...*UserDB) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			cookie, err := c.Cookie(sessionCookieName)
			if err != nil {
				return c.Redirect(http.StatusSeeOther, "/login")
			}
			userID, valid := verifySession(cookie.Value)
			if len(databases) > 0 {
				userID, valid = databases[0].VerifySession(cookie.Value)
			}
			if !valid {
				return c.Redirect(http.StatusSeeOther, "/login")
			}
			c.Set("user_id", userID)
			return next(c)
		}
	}
}

// requireVerifiedEmail returns middleware that blocks authenticated but
// unverified users from a route group, redirecting them to /verify-pending.
// Must be chained after createAuthMiddleware so that user_id is set.
func requireVerifiedEmail(userDB *UserDB) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			userID, _ := c.Get("user_id").(string)
			if userID == "" {
				return c.Redirect(http.StatusSeeOther, "/login")
			}
			user, err := userDB.GetUserByID(userID)
			if err != nil || user == nil {
				clearSessionCookie(c)
				return c.Redirect(http.StatusSeeOther, "/login")
			}
			if !user.EmailVerified {
				return c.Redirect(http.StatusSeeOther, "/verify-pending")
			}
			return next(c)
		}
	}
}

// setSessionCookie sets the session cookie on the response.
// Sets the Secure flag if cookieSecure is true OR if the request arrived over HTTPS
// (direct TLS; configure COOKIE_SECURE or BASE_URL behind a proxy).
func setSessionCookie(c echo.Context, userID string, cookieSecure bool, versions ...int64) {
	cookie := &http.Cookie{
		Name:     sessionCookieName,
		Value:    signSession(userID, versions...),
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   sessionMaxAge,
		Secure:   cookieSecure || c.Request().TLS != nil,
	}
	c.SetCookie(cookie)
}

// signToken creates a signed token: "purpose|userID|timestamp|hmac".
func signToken(purpose, userID string) string {
	ts := fmt.Sprintf("%d", time.Now().Unix())
	payload := purpose + "|" + userID + "|" + ts
	mac := hmac.New(sha256.New, sessionSecret)
	mac.Write([]byte(payload))
	sig := hex.EncodeToString(mac.Sum(nil))
	return payload + "|" + sig
}

// verifyToken checks a signed token. Returns (userID, valid).
func verifyToken(token, expectedPurpose string, maxAgeSec int64) (string, bool) {
	parts := strings.SplitN(token, "|", 4)
	if len(parts) != 4 {
		return "", false
	}
	purpose, userID := parts[0], parts[1]
	if purpose != expectedPurpose {
		return "", false
	}
	payload := parts[0] + "|" + parts[1] + "|" + parts[2]
	sig, err := hex.DecodeString(parts[3])
	if err != nil {
		return "", false
	}
	mac := hmac.New(sha256.New, sessionSecret)
	mac.Write([]byte(payload))
	if !hmac.Equal(mac.Sum(nil), sig) {
		return "", false
	}
	ts, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return "", false
	}
	if ts > time.Now().Unix()+60 || time.Now().Unix()-ts > maxAgeSec {
		return "", false
	}
	return userID, true
}

// clearSessionCookie clears the session cookie.
func clearSessionCookie(c echo.Context) {
	c.SetCookie(&http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
	})
}

// VerifySession checks both the signature and current account credentials.
func (u *UserDB) VerifySession(token string) (string, bool) {
	id, valid := verifySession(token)
	if !valid {
		return "", false
	}
	parts := strings.Split(token, "|")
	var version int64
	if len(parts) == 4 {
		var err error
		version, err = strconv.ParseInt(parts[2], 10, 64)
		if err != nil {
			return "", false
		}
	}
	user, err := u.GetUserByID(id)
	return id, err == nil && user != nil && user.AuthVersion == version
}

func resetPurpose(version int64) string {
	return fmt.Sprintf("%s:%d", tokenPurposeResetPassword, version)
}
func (u *UserDB) ResetTokenUser(token string) (*User, bool) {
	parts := strings.Split(token, "|")
	if len(parts) != 4 {
		return nil, false
	}
	user, err := u.GetUserByID(parts[1])
	if err != nil || user == nil {
		return nil, false
	}
	_, valid := verifyToken(token, resetPurpose(user.AuthVersion), resetPasswordTTL)
	return user, valid
}

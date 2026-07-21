package main

import (
	"errors"
	"github.com/eringen/nanolytica/templates"
	"github.com/labstack/echo/v4"
	"net/http"
	"net/mail"
	"strings"
	"time"
)

// GetLoginFragment returns the login form as an HTML fragment (for talkDOM).
func (h *Handler) GetLoginFragment(c echo.Context) error {
	cookie, err := c.Cookie(sessionCookieName)
	if err == nil {
		if _, valid := h.userDB.VerifySession(cookie.Value); valid {
			return c.Redirect(http.StatusSeeOther, h.afterAuthentication(c, "/dashboard/"))
		}
	}
	return templates.LoginFormFragment("", getCSRFToken(c)).Render(c.Request().Context(), c.Response())
}

// GetRegisterFragment returns the register form as an HTML fragment (for talkDOM).
func (h *Handler) GetRegisterFragment(c echo.Context) error {
	cookie, err := c.Cookie(sessionCookieName)
	if err == nil {
		if _, valid := h.userDB.VerifySession(cookie.Value); valid {
			return c.Redirect(http.StatusSeeOther, h.afterAuthentication(c, "/dashboard/"))
		}
	}
	return templates.RegisterFormFragment("", getCSRFToken(c)).Render(c.Request().Context(), c.Response())
}

// HandleLoginPage renders the login form.
func (h *Handler) HandleLoginPage(c echo.Context) error {
	cookie, err := c.Cookie(sessionCookieName)
	if err == nil {
		if userID, valid := h.userDB.VerifySession(cookie.Value); valid {
			return c.Redirect(http.StatusSeeOther, h.afterAuthentication(c, h.postLoginRedirect(userID)))
		}
	}
	return templates.LoginPage("", getCSRFToken(c)).Render(c.Request().Context(), c.Response())
}

// postLoginRedirect returns the path an authenticated user should land on,
// steering unverified accounts to the verification pending page.
func (h *Handler) postLoginRedirect(userID string) string {
	user, err := h.userDB.GetUserByID(userID)
	if err != nil || user == nil {
		return "/login"
	}
	if !user.EmailVerified {
		return "/verify-pending"
	}
	return "/dashboard/"
}

// HandleLogin processes the login form submission.
func (h *Handler) HandleLogin(c echo.Context) error {
	ip := c.RealIP()
	csrfToken := getCSRFToken(c)
	if exceeded, err := h.userDB.CheckRateLimit(ip, maxAuthAttempts, authWindowSec); err != nil {
		c.Logger().Errorf("check rate limit: %v", err)
		return templates.LoginPage("Something went wrong. Please try again.", csrfToken).Render(c.Request().Context(), c.Response())
	} else if exceeded {
		return templates.LoginPage("Too many failed attempts. Please try again later.", csrfToken).Render(c.Request().Context(), c.Response())
	}

	email := strings.TrimSpace(c.FormValue("email"))
	password := c.FormValue("password")

	user, err := h.userDB.GetUserByEmail(email)
	if err != nil || user == nil || !CheckPassword(user.PasswordHash, password) {
		exceeded, recErr := h.userDB.RecordAuthFailure(ip, maxAuthAttempts, authWindowSec)
		if recErr != nil {
			c.Logger().Errorf("record auth failure: %v", recErr)
		}
		if exceeded {
			return templates.LoginPage("Too many failed attempts. Please try again later.", csrfToken).Render(c.Request().Context(), c.Response())
		}
		c.Response().Status = http.StatusUnauthorized
		return templates.LoginPage("Invalid email or password.", csrfToken).Render(c.Request().Context(), c.Response())
	}

	setSessionCookie(c, user.ID, h.cookieSecure, user.AuthVersion)
	if !user.EmailVerified {
		return c.Redirect(http.StatusSeeOther, "/verify-pending")
	}
	return c.Redirect(http.StatusSeeOther, h.afterAuthentication(c, "/dashboard/"))
}

// HandleRegisterPage renders the registration form.
func (h *Handler) HandleRegisterPage(c echo.Context) error {
	cookie, err := c.Cookie(sessionCookieName)
	if err == nil {
		if userID, valid := h.userDB.VerifySession(cookie.Value); valid {
			return c.Redirect(http.StatusSeeOther, h.afterAuthentication(c, h.postLoginRedirect(userID)))
		}
	}
	message := ""
	if c.QueryParam("expired") == "1" {
		message = "Your signup has expired. Please start again."
	}
	return templates.RegisterPage(message, getCSRFToken(c)).Render(c.Request().Context(), c.Response())
}

// HandleRegister processes the registration form submission.
func (h *Handler) HandleRegister(c echo.Context) error {
	csrfToken := getCSRFToken(c)
	render := func(message string) error {
		return templates.RegisterPage(message, csrfToken).Render(c.Request().Context(), c.Response())
	}
	if exceeded, err := h.userDB.RecordAuthFailure("signup:"+c.RealIP(), maxAuthAttempts, authWindowSec); err != nil {
		return render("Something went wrong. Please try again.")
	} else if exceeded {
		c.Response().Status = http.StatusTooManyRequests
		return render("Too many signup attempts. Please try again in five minutes.")
	}
	fullName := strings.TrimSpace(c.FormValue("full_name"))
	email := strings.ToLower(strings.TrimSpace(c.FormValue("email")))
	password := c.FormValue("password")
	if fullName == "" || email == "" || password == "" {
		return render("All fields are required.")
	}
	if len(fullName) > 200 {
		return render("Please use a name under 200 characters.")
	}
	parsed, err := mail.ParseAddress(email)
	if err != nil || parsed.Address != email || len(email) > 254 {
		return render("Enter a valid email address.")
	}
	if len(password) < minPasswordLen {
		return render("Password must be at least 12 characters.")
	}
	if len(password) > 72 {
		return render("Password must be at most 72 bytes.")
	}
	if password != c.FormValue("password_confirm") {
		return render("Passwords do not match.")
	}
	if !h.smtpConfig.Enabled() {
		c.Response().Status = http.StatusServiceUnavailable
		return render("Signup is temporarily unavailable because email delivery is not configured.")
	}
	existing, err := h.userDB.GetUserByEmail(email)
	if err != nil {
		return render("Something went wrong. Please try again.")
	}
	if existing != nil {
		return render("An account with this email already exists. Please sign in.")
	}
	allowed, err := h.userDB.AllowEmail(c.RealIP(), email)
	if err != nil || !allowed {
		c.Response().Status = http.StatusTooManyRequests
		return render("Please wait a minute before requesting another code.")
	}
	pending, code, err := h.userDB.CreatePendingRegistration(email, fullName, password)
	if err != nil {
		return render("Something went wrong. Please try again.")
	}
	if err := h.registrationMailer(h.smtpConfig, email, code); err != nil {
		_ = h.userDB.DeletePendingRegistration(pending.ID)
		c.Response().Status = http.StatusServiceUnavailable
		return render("We could not send your verification code. Please try again in a minute.")
	}
	h.setRegistrationCookie(c, pending.ID, int(registrationTTL.Seconds()))
	return c.Redirect(http.StatusSeeOther, "/register/verify")
}

// HandleLogout clears the session cookie.
func (h *Handler) HandleLogout(c echo.Context) error {
	clearSessionCookie(c)
	return c.Redirect(http.StatusSeeOther, "/login")
}

// HandleVerifyEmail processes the email verification link.
func (h *Handler) HandleVerifyEmail(c echo.Context) error {
	token := c.QueryParam("token")
	userID, valid := verifyToken(token, tokenPurposeVerifyEmail, verifyEmailTTL)
	if !valid {
		return templates.VerifyEmailResultPage(false, "Invalid or expired verification link.").Render(c.Request().Context(), c.Response())
	}
	if err := h.userDB.SetEmailVerified(userID); err != nil {
		return templates.VerifyEmailResultPage(false, "Something went wrong. Please try again.").Render(c.Request().Context(), c.Response())
	}
	return templates.VerifyEmailResultPage(true, "Email verified successfully!").Render(c.Request().Context(), c.Response())
}

// HandleVerifyPending renders the standalone "please verify your email" page
// shown to authenticated but unverified users. If the user has already been
// verified, it jumps straight to the dashboard.
func (h *Handler) HandleVerifyPending(c echo.Context) error {
	userID := getUserID(c)
	user, err := h.userDB.GetUserByID(userID)
	if err != nil || user == nil {
		clearSessionCookie(c)
		return c.Redirect(http.StatusSeeOther, "/login")
	}
	if user.EmailVerified {
		return c.Redirect(http.StatusSeeOther, h.afterAuthentication(c, "/dashboard/"))
	}
	resent := c.QueryParam("resent") == "1"
	resendError := c.QueryParam("resend_error") == "1"
	return templates.VerifyPendingPage(user.Email, getCSRFToken(c), verifyDeadline(user), resent, resendError).Render(c.Request().Context(), c.Response())
}

// HandleResendVerification resends the verification email and returns the user
// to the verification pending page.
func (h *Handler) HandleResendVerification(c echo.Context) error {
	userID := getUserID(c)
	user, err := h.userDB.GetUserByID(userID)
	if err != nil || user == nil {
		return c.Redirect(http.StatusSeeOther, "/login")
	}
	if user.EmailVerified {
		return c.Redirect(http.StatusSeeOther, h.afterAuthentication(c, "/dashboard/"))
	}
	if !h.smtpConfig.Enabled() {
		return c.Redirect(http.StatusSeeOther, "/verify-pending")
	}
	allowed, err := h.userDB.AllowEmail(c.RealIP(), user.Email)
	if err != nil || !allowed {
		return c.Redirect(http.StatusSeeOther, "/verify-pending?resend_error=1")
	}
	token := signToken(tokenPurposeVerifyEmail, user.ID)
	if !queueEmail(func() error { return SendVerificationEmail(h.smtpConfig, user.Email, token) }) {
		return c.Redirect(http.StatusSeeOther, "/verify-pending?resend_error=1")
	}
	return c.Redirect(http.StatusSeeOther, "/verify-pending?resent=1")
}

// HandleForgotPasswordPage renders the forgot password form.
func (h *Handler) HandleForgotPasswordPage(c echo.Context) error {
	return templates.ForgotPasswordPage("", "", getCSRFToken(c)).Render(c.Request().Context(), c.Response())
}

// HandleForgotPassword processes the forgot password form.
func (h *Handler) HandleForgotPassword(c echo.Context) error {
	ip := c.RealIP()
	csrfToken := getCSRFToken(c)

	if exceeded, err := h.userDB.CheckRateLimit(ip, maxAuthAttempts, authWindowSec); err != nil {
		c.Logger().Errorf("check rate limit: %v", err)
		return templates.ForgotPasswordPage("Something went wrong. Please try again.", "", csrfToken).Render(c.Request().Context(), c.Response())
	} else if exceeded {
		return templates.ForgotPasswordPage("Too many attempts. Please try again later.", "", csrfToken).Render(c.Request().Context(), c.Response())
	}

	email := strings.TrimSpace(c.FormValue("email"))
	successMsg := "If an account with that email exists, a password reset link has been sent."

	if !h.smtpConfig.Enabled() {
		return templates.ForgotPasswordPage("Email sending is not configured. Contact your administrator.", "", csrfToken).Render(c.Request().Context(), c.Response())
	}

	allowed, err := h.userDB.AllowEmail(ip, email)
	if err != nil || !allowed {
		return templates.ForgotPasswordPage("", successMsg, csrfToken).Render(c.Request().Context(), c.Response())
	}
	user, _ := h.userDB.GetUserByEmail(email)
	if user != nil {
		token := signToken(resetPurpose(user.AuthVersion), user.ID)
		queueEmail(func() error { return SendPasswordResetEmail(h.smtpConfig, user.Email, token) })
	}
	// Always show success to avoid leaking account existence
	return templates.ForgotPasswordPage("", successMsg, csrfToken).Render(c.Request().Context(), c.Response())
}

// HandleResetPasswordPage renders the password reset form.
func (h *Handler) HandleResetPasswordPage(c echo.Context) error {
	token := c.QueryParam("token")
	if _, valid := h.userDB.ResetTokenUser(token); !valid {
		return templates.VerifyEmailResultPage(false, "Invalid or expired reset link.").Render(c.Request().Context(), c.Response())
	}
	return templates.ResetPasswordPage("", token, getCSRFToken(c)).Render(c.Request().Context(), c.Response())
}

// HandleResetPassword processes the password reset form.
func (h *Handler) HandleResetPassword(c echo.Context) error {
	token := c.FormValue("token")
	csrfToken := getCSRFToken(c)

	user, valid := h.userDB.ResetTokenUser(token)
	if !valid {
		return templates.VerifyEmailResultPage(false, "Invalid or expired reset link.").Render(c.Request().Context(), c.Response())
	}

	password := c.FormValue("password")
	passwordConfirm := c.FormValue("password_confirm")

	if len(password) < minPasswordLen {
		return templates.ResetPasswordPage("Password must be at least 12 characters.", token, csrfToken).Render(c.Request().Context(), c.Response())
	}
	if password != passwordConfirm {
		return templates.ResetPasswordPage("Passwords do not match.", token, csrfToken).Render(c.Request().Context(), c.Response())
	}

	if err := h.userDB.ResetPassword(user, password); err != nil {
		return templates.ResetPasswordPage("Something went wrong. Please try again.", token, csrfToken).Render(c.Request().Context(), c.Response())
	}

	setSessionCookie(c, user.ID, h.cookieSecure, user.AuthVersion+1)
	return c.Redirect(http.StatusSeeOther, h.afterAuthentication(c, "/dashboard/"))
}

// settingsDisplayName returns the user's display name, falling back to email.
func settingsDisplayName(user *User) string {
	if user.FullName != "" {
		return user.FullName
	}
	return user.Email
}

// renderSettings renders the settings page with the given messages.
func (h *Handler) renderSettings(c echo.Context, user *User, nameSuccess bool, passwordError string, passwordSuccess bool, deleteError string) error {
	sites, _ := h.userDB.ListSites(getTeamID(c))
	siteVMs := make([]templates.SiteViewModel, len(sites))
	for i, s := range sites {
		siteVMs[i] = templates.SiteViewModel{ID: s.ID, Name: s.Name, Type: s.Type, Platform: s.Platform, Public: s.Public}
	}
	combinedViews, _ := h.userDB.ListCombinedViews(getTeamID(c))
	cvVMs := make([]templates.CombinedViewViewModel, len(combinedViews))
	for i, cv := range combinedViews {
		cvVMs[i] = templates.CombinedViewViewModel{ID: cv.ID, Name: cv.Name, SiteIDs: cv.SiteIDs}
	}
	return templates.SettingsPage(settingsDisplayName(user), user.Email, siteVMs, cvVMs, "", getCSRFToken(c), user.EmailVerified, user.Theme, user.ChartMetrics, user.Timezone, h.version, h.commit, h.deployDate, verifyDeadline(user), nameSuccess, passwordError, passwordSuccess, deleteError).Render(c.Request().Context(), c.Response())
}

// HandleSettingsPage renders the account settings page.
func (h *Handler) HandleSettingsPage(c echo.Context) error {
	userID := getUserID(c)
	user, err := h.userDB.GetUserByID(userID)
	if err != nil || user == nil {
		clearSessionCookie(c)
		return c.Redirect(http.StatusSeeOther, "/login")
	}

	passwordSuccess := c.QueryParam("password") == "changed"
	nameSuccess := c.QueryParam("profile") == "updated"
	return h.renderSettings(c, user, nameSuccess, "", passwordSuccess, "")
}

// HandleUpdateProfile processes the profile name change form.
func (h *Handler) HandleUpdateProfile(c echo.Context) error {
	userID := getUserID(c)
	user, err := h.userDB.GetUserByID(userID)
	if err != nil || user == nil {
		clearSessionCookie(c)
		return c.Redirect(http.StatusSeeOther, "/login")
	}

	fullName := strings.TrimSpace(c.FormValue("full_name"))
	if fullName == "" {
		return h.renderSettings(c, user, false, "", false, "")
	}

	if err := h.userDB.UpdateFullName(userID, fullName); err != nil {
		return h.renderSettings(c, user, false, "", false, "")
	}

	return c.Redirect(http.StatusSeeOther, templates.TeamURL(c.Request().Context(), "/dashboard/settings?profile=updated"))
}

// HandleChangePassword processes the password change form.
func (h *Handler) HandleChangePassword(c echo.Context) error {
	userID := getUserID(c)
	user, err := h.userDB.GetUserByID(userID)
	if err != nil || user == nil {
		clearSessionCookie(c)
		return c.Redirect(http.StatusSeeOther, "/login")
	}

	currentPassword := c.FormValue("current_password")
	newPassword := c.FormValue("new_password")
	confirmPassword := c.FormValue("confirm_password")

	if !CheckPassword(user.PasswordHash, currentPassword) {
		return h.renderSettings(c, user, false, "Current password is incorrect.", false, "")
	}
	if len(newPassword) < minPasswordLen {
		return h.renderSettings(c, user, false, "New password must be at least 12 characters.", false, "")
	}
	if newPassword != confirmPassword {
		return h.renderSettings(c, user, false, "New passwords do not match.", false, "")
	}
	if err := h.userDB.ResetPassword(user, newPassword); err != nil {
		return h.renderSettings(c, user, false, "Something went wrong. Please try again.", false, "")
	}

	setSessionCookie(c, user.ID, h.cookieSecure, user.AuthVersion+1)
	return c.Redirect(http.StatusSeeOther, templates.TeamURL(c.Request().Context(), "/dashboard/settings?password=changed"))
}

// HandleUpdateTheme processes theme preference changes via API.
func (h *Handler) HandleUpdateTheme(c echo.Context) error {
	userID := getUserID(c)
	theme := strings.TrimSpace(c.FormValue("theme"))

	validThemes := map[string]bool{
		"nanolytica":      true,
		"nord":            true,
		"solarized-light": true,
		"adwaita":         true,
	}
	if !validThemes[theme] {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid theme"})
	}

	if err := h.userDB.UpdateTheme(userID, theme); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to save theme"})
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
}

// HandleUpdateTimezone processes timezone preference changes via API.
func (h *Handler) HandleUpdateTimezone(c echo.Context) error {
	userID := getUserID(c)
	tz := strings.TrimSpace(c.FormValue("timezone"))

	// Empty string means auto-detect (reset)
	if tz != "" {
		if _, err := time.LoadLocation(tz); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid timezone"})
		}
	}

	if err := h.userDB.UpdateTimezone(userID, tz); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to save timezone"})
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
}

// HandleUpdateChartMetrics processes chart metrics preference changes via API.
func (h *Handler) HandleUpdateChartMetrics(c echo.Context) error {
	userID := getUserID(c)
	metrics := strings.TrimSpace(c.FormValue("metrics"))

	validMetrics := map[string]bool{
		"views": true, "visitors": true, "duration": true, "scroll": true,
	}
	for _, m := range strings.Split(metrics, ",") {
		if !validMetrics[m] {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid metric: " + m})
		}
	}

	if err := h.userDB.UpdateChartMetrics(userID, metrics); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to save chart metrics"})
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
}

// HandleDeleteAccount processes account deletion.
func (h *Handler) HandleDeleteAccount(c echo.Context) error {
	userID := getUserID(c)
	user, err := h.userDB.GetUserByID(userID)
	if err != nil || user == nil {
		clearSessionCookie(c)
		return c.Redirect(http.StatusSeeOther, "/login")
	}

	confirmEmail := strings.TrimSpace(c.FormValue("confirm_email"))
	password := c.FormValue("password")

	if confirmEmail != user.Email {
		return h.renderSettings(c, user, false, "", false, "Email does not match your account.")
	}
	if !CheckPassword(user.PasswordHash, password) {
		return h.renderSettings(c, user, false, "", false, "Incorrect password.")
	}

	if err := h.userDB.DeleteUser(userID); err != nil {
		if errors.Is(err, ErrOwnsTeam) {
			return h.renderSettings(c, user, false, "", false, err.Error())
		}
		return h.renderSettings(c, user, false, "", false, "Could not delete your account. Please try again.")
	}
	clearSessionCookie(c)
	return c.Redirect(http.StatusSeeOther, "/login")
}

package main

import (
	"errors"
	"net/http"
	"strings"

	"github.com/eringen/nanolytica/templates"
	"github.com/labstack/echo/v4"
)

func (h *Handler) setRegistrationCookie(c echo.Context, id string, maxAge int) {
	c.SetCookie(&http.Cookie{Name: registrationCookieName, Value: id, Path: "/register", MaxAge: maxAge, HttpOnly: true, Secure: h.cookieSecure || c.Request().TLS != nil, SameSite: http.SameSiteLaxMode})
}
func (h *Handler) pendingRegistration(c echo.Context) (*PendingRegistration, error) {
	c.Response().Header().Set("Cache-Control", "no-store")
	cookie, err := c.Cookie(registrationCookieName)
	if err != nil {
		return nil, nil
	}
	return h.userDB.GetPendingRegistration(cookie.Value)
}
func (h *Handler) registrationExpired(c echo.Context) error {
	h.setRegistrationCookie(c, "", -1)
	return c.Redirect(http.StatusSeeOther, "/register?expired=1")
}
func (h *Handler) renderRegistrationCode(c echo.Context, p *PendingRegistration, message, notice string) error {
	return templates.RegistrationCodePage(p.Email, getCSRFToken(c), message, notice, p.Attempts < registrationMaxAttempts, p.Attempts < registrationMaxAttempts && p.Resends < registrationMaxResends).Render(c.Request().Context(), c.Response())
}
func (h *Handler) HandleRegistrationCodePage(c echo.Context) error {
	p, err := h.pendingRegistration(c)
	if err != nil {
		return c.String(http.StatusServiceUnavailable, "Please try again shortly.")
	}
	if p == nil {
		return h.registrationExpired(c)
	}
	return h.renderRegistrationCode(c, p, "", "")
}
func (h *Handler) HandleRegistrationCode(c echo.Context) error {
	p, err := h.pendingRegistration(c)
	if err != nil {
		return c.String(http.StatusServiceUnavailable, "Please try again shortly.")
	}
	if p == nil {
		return h.registrationExpired(c)
	}
	if exceeded, err := h.userDB.RecordAuthFailure("signup-code:"+c.RealIP(), 10, authWindowSec); err != nil || exceeded {
		c.Response().Status = http.StatusTooManyRequests
		return h.renderRegistrationCode(c, p, "Too many attempts. Please wait five minutes.", "")
	}
	user, err := h.userDB.CompleteRegistration(p.ID, strings.TrimSpace(c.FormValue("code")))
	if err != nil {
		if errors.Is(err, errRegistrationExists) {
			h.setRegistrationCookie(c, "", -1)
			return c.Redirect(http.StatusSeeOther, "/login")
		}
		if !errors.Is(err, errRegistrationCode) {
			c.Response().Status = http.StatusServiceUnavailable
			return h.renderRegistrationCode(c, p, "Could not finish signup. Please try again.", "")
		}
		fresh, err := h.userDB.GetPendingRegistration(p.ID)
		if err != nil {
			return c.String(http.StatusServiceUnavailable, "Please try again shortly.")
		}
		if fresh == nil {
			return h.registrationExpired(c)
		}
		c.Response().Status = http.StatusBadRequest
		return h.renderRegistrationCode(c, fresh, "That code is incorrect. Check the latest email and try again.", "")
	}
	h.setRegistrationCookie(c, "", -1)
	setSessionCookie(c, user.ID, h.cookieSecure, user.AuthVersion)
	return c.Redirect(http.StatusSeeOther, h.afterAuthentication(c, "/dashboard/"))
}
func (h *Handler) HandleRegistrationResend(c echo.Context) error {
	p, err := h.pendingRegistration(c)
	if err != nil {
		return c.String(http.StatusServiceUnavailable, "Please try again shortly.")
	}
	if p == nil {
		return h.registrationExpired(c)
	}
	if !h.smtpConfig.Enabled() {
		c.Response().Status = http.StatusServiceUnavailable
		return h.renderRegistrationCode(c, p, "Email delivery is unavailable. Please try again later.", "")
	}
	if p.Attempts >= registrationMaxAttempts || p.Resends >= registrationMaxResends {
		c.Response().Status = http.StatusTooManyRequests
		return h.renderRegistrationCode(c, p, "Please start signup again to request another code.", "")
	}
	allowed, err := h.userDB.AllowEmail(c.RealIP(), p.Email)
	if err != nil || !allowed {
		c.Response().Status = http.StatusTooManyRequests
		return h.renderRegistrationCode(c, p, "Please wait a minute before requesting another code.", "")
	}
	code, err := h.userDB.ResendRegistrationCode(p.ID)
	if err != nil {
		return h.renderRegistrationCode(c, p, "Could not renew your code. Please start signup again.", "")
	}
	h.setRegistrationCookie(c, p.ID, int(registrationTTL.Seconds()))
	p.Resends++
	if err := h.registrationMailer(h.smtpConfig, p.Email, code); err != nil {
		c.Response().Status = http.StatusServiceUnavailable
		return h.renderRegistrationCode(c, p, "We could not send a new code. Please wait a minute and request another.", "")
	}
	return h.renderRegistrationCode(c, p, "", "A new code has been sent. Use the latest email.")
}

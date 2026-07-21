package main

import (
	"errors"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"github.com/eringen/nanolytica/templates"
	"github.com/labstack/echo/v4"
)

// getTeamID is separate from the actor identity. Calls without dashboard
// middleware (including internal handler fixtures) use the user's default team.
func getTeamID(c echo.Context) string {
	if id, ok := c.Get("team_id").(string); ok {
		return id
	}
	return getUserID(c)
}
func personalTeamRoute(path string) bool {
	switch path {
	case "/dashboard/settings/profile", "/dashboard/settings/password", "/dashboard/settings/delete-account", "/dashboard/api/theme", "/dashboard/api/chart-metrics", "/dashboard/api/timezone", "/dashboard/team/create", "/dashboard/team/leave":
		return true
	}
	return false
}
func (h *Handler) requireTeam(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		teams, err := h.userDB.ListTeams(getUserID(c))
		if err != nil {
			return jsonError(c, 503, "Could not load teams")
		}
		id := c.QueryParam("team")
		if id == "" {
			id = c.Request().Header.Get("X-Team-ID")
		}
		if id == "" && len(teams) > 0 {
			id = teams[0].ID
		}
		tc := templates.TeamContext{UserID: getUserID(c)}
		for _, t := range teams {
			tc.Teams = append(tc.Teams, templates.TeamOption{ID: t.ID, Name: t.Name, Role: t.Role})
			if t.ID == id {
				tc.ID = t.ID
				tc.Name = t.Name
				tc.CanEdit = t.CanEdit()
				tc.Owner = t.OwnerID == getUserID(c)
			}
		}
		if id != "" && tc.ID == "" {
			return jsonError(c, http.StatusForbidden, "You no longer have access to this team. Open your dashboard to choose another team.")
		}
		c.Set("team_id", tc.ID)
		c.SetRequest(c.Request().WithContext(templates.WithTeam(c.Request().Context(), tc)))
		c.Response().Header().Set("Cache-Control", "no-store")
		write := c.Request().Method != http.MethodGet && c.Request().Method != http.MethodHead
		if write && !personalTeamRoute(c.Path()) && !tc.CanEdit {
			return jsonError(c, http.StatusForbidden, "Full access is required to make changes")
		}
		if tc.ID == "" && !personalTeamRoute(c.Path()) && c.Path() != "/dashboard/team" && c.Path() != "/dashboard/settings" {
			if c.Path() == "/dashboard/" || c.Path() == "/dashboard" {
				return c.Redirect(http.StatusSeeOther, "/dashboard/team")
			}
			return jsonError(c, http.StatusForbidden, "Join or create a team first")
		}
		return next(c)
	}
}
func (h *Handler) renderTeam(c echo.Context, message, problem string) error {
	user, err := h.userDB.GetUserByID(getUserID(c))
	if err != nil || user == nil {
		return jsonError(c, 503, "Could not load your account")
	}
	vm := templates.TeamPanelView{CSRF: getCSRFToken(c), Message: message, Error: problem}
	if getTeamID(c) != "" {
		members, err := h.userDB.TeamMembers(getTeamID(c))
		if err != nil {
			return jsonError(c, 503, "Could not load members")
		}
		for _, m := range members {
			vm.Members = append(vm.Members, templates.TeamMemberView{ID: m.UserID, Name: m.Name, Email: m.Email, Role: m.Role, Owner: m.Owner})
		}
		if templates.CurrentTeam(c.Request().Context()).CanEdit {
			invites, err := h.userDB.TeamInvitations(getTeamID(c))
			if err != nil {
				return jsonError(c, 503, "Could not load invitations")
			}
			for _, i := range invites {
				vm.Invitations = append(vm.Invitations, templates.TeamInviteView{ID: i.ID, Email: i.Email, Role: i.Role, Expires: time.Unix(i.ExpiresAt, 0).UTC().Format("2 Jan 2006"), Expired: i.ExpiresAt <= time.Now().Unix()})
			}
		}
	}
	return templates.TeamPage(settingsDisplayName(user), user.Email, user.Theme, user.ChartMetrics, user.Timezone, h.version, h.commit, h.deployDate, vm).Render(c.Request().Context(), c.Response())
}
func (h *Handler) HandleTeamPage(c echo.Context) error {
	return h.renderTeam(c, c.QueryParam("notice"), "")
}
func (h *Handler) teamFailure(c echo.Context, err error) error {
	status := http.StatusBadRequest
	message := err.Error()
	switch {
	case errors.Is(err, ErrTeamAccess), errors.Is(err, ErrTeamOwner):
		status = http.StatusForbidden
	case errors.Is(err, ErrInvitation), errors.Is(err, ErrAlreadyMember), errors.Is(err, ErrOwnsTeam):
	default:
		status = http.StatusInternalServerError
		message = "Could not update the team. Please try again."
		c.Logger().Error(err)
	}
	c.Response().Status = status
	return h.renderTeam(c, "", message)
}
func teamRedirect(c echo.Context, notice string) error {
	return c.Redirect(http.StatusSeeOther, templates.TeamURL(c.Request().Context(), "/dashboard/team?notice="+url.QueryEscape(notice)))
}
func (h *Handler) HandleTeamInvite(c echo.Context) error {
	email := strings.ToLower(strings.TrimSpace(c.FormValue("email")))
	role := c.FormValue("role")
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || len(email) > 254 || !validTeamRole(role) {
		c.Response().Status = 400
		return h.renderTeam(c, "", "Enter a valid email and choose Read only or Full access.")
	}
	if !h.smtpConfig.Enabled() {
		c.Response().Status = 503
		return h.renderTeam(c, "", "Email delivery is unavailable. Configure SMTP before inviting members.")
	}
	if allowed, err := h.userDB.AllowEmail("team-invite:"+getUserID(c)+":"+c.RealIP(), "team-invitation:"+email); err != nil || !allowed {
		c.Response().Status = 429
		return h.renderTeam(c, "", "Please wait before sending another invitation.")
	}
	token, err := h.userDB.InviteTeamMember(getUserID(c), getTeamID(c), email, role)
	if err != nil {
		return h.teamFailure(c, err)
	}
	team := templates.CurrentTeam(c.Request().Context())
	if err = h.invitationMailer(h.smtpConfig, email, team.Name, role, token); err != nil {
		c.Logger().Error("team invitation email delivery failed")
		c.Response().Status = 503
		return h.renderTeam(c, "", "We could not send the invitation. Use Resend to try again.")
	}
	return teamRedirect(c, "Invitation sent.")
}
func (h *Handler) HandleTeamRevoke(c echo.Context) error {
	if err := h.userDB.RevokeInvitation(getUserID(c), getTeamID(c), c.FormValue("invitation")); err != nil {
		return h.teamFailure(c, err)
	}
	return teamRedirect(c, "Invitation revoked.")
}
func (h *Handler) HandleTeamMember(c echo.Context) error {
	role := c.FormValue("role")
	if !validTeamRole(role) && role != "remove" {
		c.Response().Status = 400
		return h.renderTeam(c, "", "Choose a valid role.")
	}
	if role == "remove" {
		role = ""
	}
	target := c.FormValue("member")
	if err := h.userDB.ChangeTeamMember(getUserID(c), getTeamID(c), target, role); err != nil {
		return h.teamFailure(c, err)
	}
	h.disconnectTeamClients(getTeamID(c), target)
	if target == getUserID(c) {
		return c.Redirect(303, "/dashboard/team")
	}
	return teamRedirect(c, "Member updated.")
}
func (h *Handler) HandleTeamLeave(c echo.Context) error {
	if err := h.userDB.ChangeTeamMember(getUserID(c), getTeamID(c), getUserID(c), ""); err != nil {
		return h.teamFailure(c, err)
	}
	h.disconnectTeamClients(getTeamID(c), getUserID(c))
	return c.Redirect(303, "/dashboard/team")
}
func (h *Handler) HandleTeamTransfer(c echo.Context) error {
	if err := h.userDB.TransferTeam(getUserID(c), getTeamID(c), c.FormValue("member")); err != nil {
		return h.teamFailure(c, err)
	}
	return teamRedirect(c, "Ownership transferred. You still have full access.")
}
func (h *Handler) HandleTeamDelete(c echo.Context) error {
	user, err := h.userDB.GetUserByID(getUserID(c))
	if err != nil || user == nil {
		return jsonError(c, 503, "Could not load account")
	}
	if !CheckPassword(user.PasswordHash, c.FormValue("password")) || c.FormValue("confirm_name") != templates.CurrentTeam(c.Request().Context()).Name {
		c.Response().Status = 400
		return h.renderTeam(c, "", "Enter the exact team name and your current password to delete this team.")
	}
	ids, err := h.userDB.DeleteTeam(getUserID(c), getTeamID(c))
	if err != nil {
		return h.teamFailure(c, err)
	}
	for _, id := range ids {
		h.store.InvalidateSite(id)
	}
	h.disconnectTeamClients(getTeamID(c), "")
	return c.Redirect(303, "/dashboard/team")
}
func (h *Handler) HandleTeamCreate(c echo.Context) error {
	name := strings.TrimSpace(c.FormValue("name"))
	if name == "" || len(name) > 100 {
		c.Response().Status = 400
		return h.renderTeam(c, "", "Enter a team name of 1–100 characters.")
	}
	id, err := h.userDB.CreateTeam(getUserID(c), name)
	if err != nil {
		return h.teamFailure(c, err)
	}
	return c.Redirect(303, "/dashboard/team?team="+url.QueryEscape(id))
}

const invitationCookie = "nanolytica_invitation"

func (h *Handler) setInvitationCookie(c echo.Context, token string, age int) {
	c.SetCookie(&http.Cookie{Name: invitationCookie, Value: token, Path: "/", HttpOnly: true, Secure: h.cookieSecure || c.Request().TLS != nil, SameSite: http.SameSiteLaxMode, MaxAge: age})
}
func (h *Handler) afterAuthentication(c echo.Context, fallback string) string {
	if cookie, err := c.Cookie(invitationCookie); err == nil && len(cookie.Value) == 64 {
		return "/invite?token=" + url.QueryEscape(cookie.Value)
	}
	return fallback
}
func (h *Handler) invitationError(c echo.Context, err error) error {
	message := "We could not load this invitation. Please try again shortly."
	c.Response().Status = http.StatusServiceUnavailable
	if errors.Is(err, ErrInvitation) {
		h.setInvitationCookie(c, "", -1)
		c.Response().Status = http.StatusBadRequest
		message = "This invitation has expired or is no longer available."
	} else {
		c.Logger().Error(err)
	}
	return templates.InvitationPage("", "", "", getCSRFToken(c), "", message, false).Render(c.Request().Context(), c.Response())
}

func (h *Handler) HandleInvitation(c echo.Context) error {
	c.Response().Header().Set("Cache-Control", "no-store")
	c.Response().Header().Set("Referrer-Policy", "no-referrer")
	token := c.QueryParam("token")
	if c.Request().Method == http.MethodPost {
		token = c.FormValue("token")
	}
	inv, err := h.userDB.Invitation(token)
	if err != nil {
		return h.invitationError(c, err)
	}
	h.setInvitationCookie(c, token, int(invitationTTL.Seconds()))
	userID := ""
	if cookie, err := c.Cookie(sessionCookieName); err == nil {
		userID, _ = h.userDB.VerifySession(cookie.Value)
	}
	var user *User
	if userID != "" {
		user, err = h.userDB.GetUserByID(userID)
		if err != nil {
			return h.invitationError(c, err)
		}
	}
	problem := ""
	ready := user != nil && user.EmailVerified && strings.EqualFold(user.Email, inv.Email)
	if user != nil && !ready {
		problem = "Sign in with the verified email address shown below to accept this invitation."
	}
	if c.Request().Method == http.MethodPost {
		if !ready {
			c.Response().Status = 403
		} else {
			teamID, err := h.userDB.AcceptInvitation(userID, token)
			if err != nil {
				if errors.Is(err, ErrInvitation) {
					return h.invitationError(c, err)
				}
				c.Logger().Error(err)
				c.Response().Status = http.StatusServiceUnavailable
				problem = "We could not accept this invitation. Please try again shortly."
			} else {
				h.setInvitationCookie(c, "", -1)
				return c.Redirect(303, "/dashboard/?team="+url.QueryEscape(teamID))
			}
		}
	}
	signedIn := ""
	if user != nil {
		signedIn = user.Email
	}
	return templates.InvitationPage(inv.TeamName, inv.Email, inv.Role, getCSRFToken(c), token, problem, ready, signedIn).Render(c.Request().Context(), c.Response())
}

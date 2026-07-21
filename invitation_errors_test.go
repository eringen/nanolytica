package main

import (
	"net/http"
	"strings"
	"testing"
)

func TestInvitationOutagePreservesContinuation(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()
	owner := teamTestUser(t, h.userDB, "owner@invite.test")
	token, err := h.userDB.InviteTeamMember(owner.ID, owner.ID, "new@invite.test", TeamRead)
	if err != nil {
		t.Fatal(err)
	}
	if err = h.userDB.Close(); err != nil {
		t.Fatal(err)
	}
	rec := teamRequest(teamTestRouter(h), nil, "GET", "/invite?token="+token, "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("outage status: %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "expired") {
		t.Fatal("database outage reported as expired")
	}
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == invitationCookie && cookie.MaxAge < 0 {
			t.Fatal("outage cleared pending invitation")
		}
	}
}

func TestInvitationAcceptanceFailureCanRetry(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()
	u := h.userDB
	owner := teamTestUser(t, u, "owner@invite.test")
	member := teamTestUser(t, u, "member@invite.test")
	token, err := u.InviteTeamMember(owner.ID, owner.ID, member.Email, TeamRead)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = u.db.Exec(`CREATE TRIGGER fail_acceptance BEFORE INSERT ON team_members BEGIN SELECT RAISE(ABORT,'temporary failure'); END`); err != nil {
		t.Fatal(err)
	}
	e := teamTestRouter(h)
	rec := teamRequest(e, member, "POST", "/invite", "token="+token)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "Accept invitation") {
		t.Fatalf("retry not offered: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "expired") {
		t.Fatal("temporary failure reported as expired")
	}
	if _, err = u.Invitation(token); err != nil {
		t.Fatalf("invitation consumed on failure: %v", err)
	}
	if _, err = u.TeamAccess(owner.ID, member.ID); err == nil {
		t.Fatal("failed acceptance added membership")
	}
	if _, err = u.db.Exec(`DROP TRIGGER fail_acceptance`); err != nil {
		t.Fatal(err)
	}
	rec = teamRequest(e, member, "POST", "/invite", "token="+token)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("retry failed: %d %s", rec.Code, rec.Body.String())
	}
	if _, err = u.TeamAccess(owner.ID, member.ID); err != nil {
		t.Fatalf("membership missing after retry: %v", err)
	}
}

func TestExpiredInvitationClearsContinuation(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()
	u := h.userDB
	owner := teamTestUser(t, u, "owner@invite.test")
	token, err := u.InviteTeamMember(owner.ID, owner.ID, "new@invite.test", TeamRead)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = u.db.Exec(`UPDATE team_invitations SET expires_at=0`); err != nil {
		t.Fatal(err)
	}
	rec := teamRequest(teamTestRouter(h), nil, "GET", "/invite?token="+token, "")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "expired") {
		t.Fatalf("invalid invitation status: %d", rec.Code)
	}
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == invitationCookie && cookie.MaxAge < 0 {
			return
		}
	}
	t.Fatal("expired invitation retained continuation")
}

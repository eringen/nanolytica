package main

import (
	"testing"
	"time"
)

func expireTestAccount(t *testing.T, u *UserDB, id string) {
	t.Helper()
	if _, err := u.db.Exec(`UPDATE users SET email_verified=0,created_at=? WHERE id=?`, time.Now().UTC().Add(-2*time.Hour), id); err != nil {
		t.Fatal(err)
	}
}

func TestUnverifiedCleanupRechecksEligibility(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()
	user := teamTestUser(t, h.userDB, "verified@cleanup.test")
	site, err := h.userDB.CreateSite(user.ID, "keep.example", "web", "")
	if err != nil {
		t.Fatal(err)
	}
	expireTestAccount(t, h.userDB, user.ID)
	if err = h.userDB.SetEmailVerified(user.ID); err != nil {
		t.Fatal(err)
	}
	deleted, err := h.userDB.deleteUnverifiedUser(user.ID, time.Now().Add(-time.Hour))
	if err != nil || deleted {
		t.Fatalf("deleted verified candidate: %v %v", deleted, err)
	}
	if got, err := h.userDB.GetSite(site.ID); err != nil || got == nil {
		t.Fatalf("verified user's site lost: %v", err)
	}
}

func TestUnverifiedCleanupPreservesSharedTeams(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()
	u := h.userDB
	owner := teamTestUser(t, u, "owner@cleanup.test")
	member := teamTestUser(t, u, "member@cleanup.test")
	joinTestTeam(t, u, owner, member, TeamRead)
	shared, err := u.CreateSite(owner.ID, "shared.example", "web", "")
	if err != nil {
		t.Fatal(err)
	}
	personal, err := u.CreateSite(member.ID, "personal.example", "web", "")
	if err != nil {
		t.Fatal(err)
	}
	expireTestAccount(t, u, owner.ID)
	deleted, err := u.deleteUnverifiedUser(owner.ID, time.Now().Add(-time.Hour))
	if err != nil || deleted {
		t.Fatalf("shared owner deleted: %v %v", deleted, err)
	}
	if err = u.SetEmailVerified(owner.ID); err != nil {
		t.Fatal(err)
	}
	expireTestAccount(t, u, member.ID)
	u.DeleteUnverifiedUsers(time.Hour)
	if got, err := u.GetUserByID(member.ID); err != nil || got != nil {
		t.Fatalf("expired member retained: %+v %v", got, err)
	}
	if got, err := u.GetSite(personal.ID); err != nil || got != nil {
		t.Fatalf("expired personal site retained: %+v %v", got, err)
	}
	if got, err := u.GetSite(shared.ID); err != nil || got == nil {
		t.Fatalf("shared site lost: %v", err)
	}
	if got, err := u.GetUserByID(owner.ID); err != nil || got == nil {
		t.Fatalf("shared owner lost: %v", err)
	}
}

func TestUnverifiedCleanupRollsBack(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()
	u := h.userDB
	user := teamTestUser(t, u, "rollback@cleanup.test")
	site, err := u.CreateSite(user.ID, "keep.example", "web", "")
	if err != nil {
		t.Fatal(err)
	}
	goal, err := u.CreateGoal(user.ID, site.ID, "Keep", GoalKindPageview, `{"path":"/"}`)
	if err != nil {
		t.Fatal(err)
	}
	expireTestAccount(t, u, user.ID)
	if _, err = u.db.Exec(`CREATE TRIGGER fail_cleanup BEFORE DELETE ON teams BEGIN SELECT RAISE(ABORT,'cleanup failure'); END`); err != nil {
		t.Fatal(err)
	}
	deleted, err := u.deleteUnverifiedUser(user.ID, time.Now().Add(-time.Hour))
	if err == nil || deleted {
		t.Fatalf("failed deletion committed: %v %v", deleted, err)
	}
	if got, err := u.GetUserByID(user.ID); err != nil || got == nil {
		t.Fatalf("user lost: %v", err)
	}
	if got, err := u.GetSite(site.ID); err != nil || got == nil {
		t.Fatalf("site lost: %v", err)
	}
	if got, err := u.GetGoal(goal.ID); err != nil || got == nil {
		t.Fatalf("goal lost: %v", err)
	}
	if _, err = u.TeamAccess(user.ID, user.ID); err != nil {
		t.Fatalf("membership lost: %v", err)
	}
}

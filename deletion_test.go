package main

import (
	"path/filepath"
	"testing"
)

func TestDeletionRemovesGoalAndFunnelMetadata(t *testing.T) {
	u, err := NewUserDB(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	user, err := u.CreateUser("delete@example.com", "Test", "test-password-123")
	if err != nil {
		t.Fatal(err)
	}
	add := func(name string) *Site {
		site, err := u.CreateSite(user.ID, name, "web", "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := u.CreateGoal(user.ID, site.ID, "Goal", GoalKindPageview, `{"path":"/buy","match_op":"eq"}`); err != nil {
			t.Fatal(err)
		}
		if _, err := u.CreateFunnel(user.ID, site.ID, "Funnel", []FunnelStep{{Path: "/"}, {Path: "/buy"}}); err != nil {
			t.Fatal(err)
		}
		return site
	}
	first := add("first.example")
	add("second.example")
	if err := u.DeleteSite(user.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"sites", "goals", "funnels"} {
		var count int
		if err := u.db.QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("%s count after site delete: %d", table, count)
		}
	}
	if _, err := u.DeleteTeam(user.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	if err := u.DeleteUser(user.ID); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"users", "sites", "goals", "funnels"} {
		var count int
		if err := u.db.QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("%s count after user delete: %d", table, count)
		}
	}
}

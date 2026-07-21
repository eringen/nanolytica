package main

import (
	"os"
	"testing"
)

func TestUserDB(t *testing.T) {
	// Use temp file for test database
	tmpFile, err := os.CreateTemp("", "userdb_test_*.db")
	if err != nil {
		t.Fatal(err)
	}
	tmpFile.Close()
	defer os.Remove(tmpFile.Name())

	db, err := NewUserDB(tmpFile.Name())
	if err != nil {
		t.Fatalf("NewUserDB: %v", err)
	}
	defer db.Close()

	// Test CreateUser
	user, err := db.CreateUser("test@example.com", "Test User", "password123")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if user.Email != "test@example.com" {
		t.Errorf("user.Email = %q, want test@example.com", user.Email)
	}
	if user.ID == "" {
		t.Error("user.ID should not be empty")
	}

	// Test duplicate email
	_, err = db.CreateUser("test@example.com", "Other User", "other123")
	if err == nil {
		t.Error("Should not allow duplicate email")
	}

	// Test GetUserByEmail
	found, err := db.GetUserByEmail("test@example.com")
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if found == nil {
		t.Fatal("User should be found")
	}
	if found.ID != user.ID {
		t.Errorf("found.ID = %q, want %q", found.ID, user.ID)
	}

	// Test GetUserByEmail - not found
	notFound, err := db.GetUserByEmail("nobody@example.com")
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if notFound != nil {
		t.Error("Should not find non-existent user")
	}

	// Test GetUserByID
	foundByID, err := db.GetUserByID(user.ID)
	if err != nil {
		t.Fatalf("GetUserByID: %v", err)
	}
	if foundByID == nil {
		t.Fatal("User should be found by ID")
	}

	// Test CheckPassword
	if !CheckPassword(user.PasswordHash, "password123") {
		t.Error("Password should match")
	}
	if CheckPassword(user.PasswordHash, "wrongpassword") {
		t.Error("Wrong password should not match")
	}

	// Test CreateSite
	site, err := db.CreateSite(user.ID, "example.com", "web", "")
	if err != nil {
		t.Fatalf("CreateSite: %v", err)
	}
	if site.Name != "example.com" {
		t.Errorf("site.Name = %q, want example.com", site.Name)
	}
	if site.Salt == "" {
		t.Error("site.Salt should not be empty")
	}

	// Test ListSites
	sites, err := db.ListSites(user.ID)
	if err != nil {
		t.Fatalf("ListSites: %v", err)
	}
	if len(sites) != 1 {
		t.Errorf("len(sites) = %d, want 1", len(sites))
	}

	// Test GetSite
	gotSite, err := db.GetSite(site.ID)
	if err != nil {
		t.Fatalf("GetSite: %v", err)
	}
	if gotSite == nil {
		t.Fatal("Site should be found")
	}
	if gotSite.Name != "example.com" {
		t.Errorf("gotSite.Name = %q, want example.com", gotSite.Name)
	}

	// Test DeleteSite - wrong user
	err = db.DeleteSite("wrong-user-id", site.ID)
	if err == nil {
		t.Error("Should not allow deleting site owned by another user")
	}

	// Test DeleteSite - correct user
	err = db.DeleteSite(user.ID, site.ID)
	if err != nil {
		t.Fatalf("DeleteSite: %v", err)
	}

	// Verify deletion
	sites, err = db.ListSites(user.ID)
	if err != nil {
		t.Fatalf("ListSites after delete: %v", err)
	}
	if len(sites) != 0 {
		t.Errorf("len(sites) = %d, want 0 after deletion", len(sites))
	}
}

func TestGoalCRUD(t *testing.T) {
	tmpFile, err := os.CreateTemp("", "userdb_goal_*.db")
	if err != nil {
		t.Fatal(err)
	}
	tmpFile.Close()
	defer os.Remove(tmpFile.Name())

	db, err := NewUserDB(tmpFile.Name())
	if err != nil {
		t.Fatalf("NewUserDB: %v", err)
	}
	defer db.Close()

	user, err := db.CreateUser("goals@example.com", "Goal User", "pw")
	if err != nil {
		t.Fatal(err)
	}
	site, err := db.CreateSite(user.ID, "goals.test", "web", "")
	if err != nil {
		t.Fatal(err)
	}

	// Currency default
	s, err := db.GetSite(site.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s.Currency != "USD" {
		t.Errorf("default currency = %q, want USD", s.Currency)
	}

	// SetSiteCurrency
	if err := db.SetSiteCurrency(user.ID, site.ID, "EUR"); err != nil {
		t.Fatalf("SetSiteCurrency: %v", err)
	}
	s, _ = db.GetSite(site.ID)
	if s.Currency != "EUR" {
		t.Errorf("updated currency = %q, want EUR", s.Currency)
	}

	// Tracking flags default off, toggle on
	if s.TrackOutbound || s.TrackDownloads || s.Track404 {
		t.Error("tracking flags should default to false")
	}
	if err := db.SetSiteTracking(user.ID, site.ID, true, true, false); err != nil {
		t.Fatalf("SetSiteTracking: %v", err)
	}
	s, _ = db.GetSite(site.ID)
	if !s.TrackOutbound || !s.TrackDownloads || s.Track404 {
		t.Errorf("tracking = (%v, %v, %v), want (true, true, false)", s.TrackOutbound, s.TrackDownloads, s.Track404)
	}

	// Pageview goal
	pvCfg := `{"path":"/signup","match_op":"eq"}`
	g1, err := db.CreateGoal(user.ID, site.ID, "Signup", GoalKindPageview, pvCfg)
	if err != nil {
		t.Fatalf("CreateGoal pageview: %v", err)
	}
	if g1.ID == "" {
		t.Error("goal id empty")
	}

	// Event goal
	evCfg := `{"event_name":"purchase","prop_filters":[{"key":"plan","op":"eq","value":"pro"}]}`
	g2, err := db.CreateGoal(user.ID, site.ID, "Pro purchase", GoalKindEvent, evCfg)
	if err != nil {
		t.Fatalf("CreateGoal event: %v", err)
	}

	// List
	goals, err := db.ListGoals(user.ID, site.ID)
	if err != nil {
		t.Fatalf("ListGoals: %v", err)
	}
	if len(goals) != 2 {
		t.Fatalf("len(goals) = %d, want 2", len(goals))
	}
	if goals[0].Kind != GoalKindPageview {
		t.Errorf("goals[0].Kind = %q, want pageview", goals[0].Kind)
	}

	// Get
	got, err := db.GetGoal(g2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != GoalKindEvent {
		t.Errorf("got.Kind = %q, want event", got.Kind)
	}

	// Delete - wrong user
	if err := db.DeleteGoal("wrong-user", g1.ID); err == nil {
		t.Error("wrong user should fail to delete")
	}

	// Delete - correct user
	if err := db.DeleteGoal(user.ID, g1.ID); err != nil {
		t.Fatalf("DeleteGoal: %v", err)
	}
	goals, _ = db.ListGoals(user.ID, site.ID)
	if len(goals) != 1 {
		t.Errorf("len after delete = %d, want 1", len(goals))
	}
}

func TestAuthSession(t *testing.T) {
	initSessionSecret()

	token := signSession("test-user-id")
	if token == "" {
		t.Fatal("signSession should return non-empty token")
	}

	userID, valid := verifySession(token)
	if !valid {
		t.Error("Token should be valid")
	}
	if userID != "test-user-id" {
		t.Errorf("userID = %q, want test-user-id", userID)
	}

	// Test invalid token
	_, valid = verifySession("invalid-token")
	if valid {
		t.Error("Invalid token should not be valid")
	}

	// Test tampered token
	_, valid = verifySession(token + "tampered")
	if valid {
		t.Error("Tampered token should not be valid")
	}
}

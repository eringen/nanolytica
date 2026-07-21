package main

import (
	"path/filepath"
	"sync"
	"testing"
)

func TestResetConsumesVersionAndRevokesSessions(t *testing.T) {
	ensureSessionSecret(t)
	u, err := NewUserDB(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	user, err := u.CreateUser("reset@test.com", "Test", "old-password-123")
	if err != nil {
		t.Fatal(err)
	}
	old := signSession(user.ID, user.AuthVersion)
	token := signToken(resetPurpose(user.AuthVersion), user.ID)
	if _, ok := u.ResetTokenUser(token); !ok {
		t.Fatal("new reset rejected")
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); results <- u.ResetPassword(user, "new-password-123") }()
	}
	wg.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("successes: %d", successes)
	}
	if _, ok := u.ResetTokenUser(token); ok {
		t.Fatal("reset reusable")
	}
	if _, ok := u.VerifySession(old); ok {
		t.Fatal("old session survived")
	}
	fresh := signSession(user.ID, user.AuthVersion+1)
	if _, ok := u.VerifySession(fresh); !ok {
		t.Fatal("new session rejected")
	}
	if err := u.UpdatePassword(user.ID, "another-password-123"); err != nil {
		t.Fatal(err)
	}
	if _, ok := u.VerifySession(fresh); ok {
		t.Fatal("password change did not revoke")
	}
}

func TestEmailBudgets(t *testing.T) {
	u, err := NewUserDB(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	var wg sync.WaitGroup
	results := make(chan bool, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := u.AllowEmail("127.0.0.1", "test@example.com")
			if err != nil {
				t.Error(err)
			}
			results <- ok
		}()
	}
	wg.Wait()
	close(results)
	successes := 0
	for ok := range results {
		if ok {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("sent %d", successes)
	}
	if ok, err := u.AllowEmail("127.0.0.1", "other@example.com"); err != nil || ok {
		t.Fatalf("IP budget: %v %v", ok, err)
	}
}

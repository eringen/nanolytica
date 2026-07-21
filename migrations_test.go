package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	_ "modernc.org/sqlite"
)

func TestRunSQLiteMigrations(t *testing.T) {
	tmpFile, err := os.CreateTemp("", "migrations_test_*.db")
	if err != nil {
		t.Fatal(err)
	}
	tmpFile.Close()
	defer os.Remove(tmpFile.Name())

	db, err := sql.Open("sqlite", tmpFile.Name())
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	// First run: should apply all migrations
	if err := runSQLiteMigrations(db); err != nil {
		t.Fatalf("first migration run: %v", err)
	}

	// Verify schema_versions was created and populated
	var version int
	if err := db.QueryRow("SELECT MAX(version) FROM schema_versions").Scan(&version); err != nil {
		t.Fatalf("query schema_versions: %v", err)
	}
	expectedVersion := len(sqliteMigrations)
	if version != expectedVersion {
		t.Errorf("expected version %d, got %d", expectedVersion, version)
	}

	// Verify tables were created
	tables := []string{"users", "sites", "auth_failures"}
	for _, tbl := range tables {
		var name string
		err := db.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name=?", tbl).Scan(&name)
		if err != nil {
			t.Errorf("table %q should exist: %v", tbl, err)
		}
	}

	// Verify indexes
	indexes := []string{"idx_sites_team_id", "idx_users_email", "idx_auth_failures_ip_time"}
	for _, idx := range indexes {
		var name string
		err := db.QueryRow("SELECT name FROM sqlite_master WHERE type='index' AND name=?", idx).Scan(&name)
		if err != nil {
			t.Errorf("index %q should exist: %v", idx, err)
		}
	}

	// Verify full_name column was added by migration v2
	var fnCount int
	err = db.QueryRow("SELECT COUNT(*) FROM pragma_table_info('users') WHERE name='full_name'").Scan(&fnCount)
	if err != nil {
		t.Fatal(err)
	}
	if fnCount != 1 {
		t.Error("full_name column should exist on users table after migration v2")
	}

	// Second run: should be idempotent (no error, no re-application)
	if err := runSQLiteMigrations(db); err != nil {
		t.Fatalf("second migration run (idempotent): %v", err)
	}

	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_versions").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != expectedVersion {
		t.Errorf("expected %d migration records, got %d", expectedVersion, count)
	}
}

func TestRunSQLiteMigrationsEmailVerifiedColumn(t *testing.T) {
	tmpFile, err := os.CreateTemp("", "migrations_ev_test_*.db")
	if err != nil {
		t.Fatal(err)
	}
	tmpFile.Close()
	defer os.Remove(tmpFile.Name())

	db, err := sql.Open("sqlite", tmpFile.Name())
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	if err := runSQLiteMigrations(db); err != nil {
		t.Fatalf("migration: %v", err)
	}

	// Verify email_verified column exists on users
	var colCount int
	err = db.QueryRow("SELECT COUNT(*) FROM pragma_table_info('users') WHERE name='email_verified'").Scan(&colCount)
	if err != nil {
		t.Fatal(err)
	}
	if colCount != 1 {
		t.Error("email_verified column should exist on users table")
	}
}

func TestMigrationRollbackAndSingleConnection(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := runSQLiteMigrations(db); err != nil {
		t.Fatal(err)
	}
	m := sqliteMigration{version: 999, description: "failure", up: func(tx *sql.Tx) error {
		if _, err := tx.Exec("CREATE TABLE rollback_probe (id INTEGER)"); err != nil {
			return err
		}
		return fmt.Errorf("injected failure")
	}}
	if err := applySQLiteMigration(db, m); err == nil {
		t.Fatal("expected failure")
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='rollback_probe'").Scan(&n); err != nil || n != 0 {
		t.Fatalf("schema not rolled back: %d %v", n, err)
	}
	m.up = func(tx *sql.Tx) error { _, err := tx.Exec("CREATE TABLE rollback_probe (id INTEGER)"); return err }
	if err := applySQLiteMigration(db, m); err != nil {
		t.Fatal(err)
	}
	if err := applySQLiteMigration(db, m); err != nil {
		t.Fatal(err)
	}
}

func TestSQLiteSettingsOnEveryConnection(t *testing.T) {
	u, err := NewUserDB(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	var conns []*sql.Conn
	defer func() {
		for _, c := range conns {
			c.Close()
		}
	}()
	for i := 0; i < 5; i++ {
		c, err := u.db.Conn(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
		var n int
		if err := c.QueryRowContext(context.Background(), "PRAGMA busy_timeout").Scan(&n); err != nil || n != 5000 {
			t.Fatalf("busy timeout %d: %v", n, err)
		}
	}
}

func TestConcurrentMigrationStartup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared.db")
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			u, err := NewUserDB(path)
			if err != nil {
				t.Error(err)
				return
			}
			u.Close()
		}()
	}
	wg.Wait()
	u, err := NewUserDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	var count int
	if err := u.db.QueryRow("SELECT count(*) FROM schema_versions").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != len(sqliteMigrations) {
		t.Fatalf("migration count %d", count)
	}
}

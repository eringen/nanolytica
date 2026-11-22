package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestDatabaseDestinationsProtectLegacy(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, "legacy.db")
	users := filepath.Join(dir, "users.sqlite")
	analytics := filepath.Join(dir, "analytics.sqlite")
	if err := validateDatabasePaths(legacy, users, analytics); err != nil {
		t.Fatal(err)
	}
	for _, paths := range [][3]string{{legacy, legacy, analytics}, {legacy, users, users}, {legacy, users, legacy}} {
		if err := validateDatabasePaths(paths[0], paths[1], paths[2]); err == nil {
			t.Fatalf("accepted colliding paths: %v", paths)
		}
	}
	db, err := sql.Open("sqlite", legacy)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec("CREATE TABLE visits(id INTEGER); CREATE TABLE bot_visits(id INTEGER); CREATE TABLE settings(key TEXT)")
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	if err := validateDatabasePaths(filepath.Join(dir, "other.db"), users, legacy); err == nil {
		t.Fatal("accepted legacy file as analytics destination")
	}
	alias := filepath.Join(dir, "alias.db")
	if err := os.Link(legacy, alias); err != nil {
		t.Fatal(err)
	}
	if err := validateDatabasePaths(legacy, alias, analytics); err == nil {
		t.Fatal("accepted hard link to legacy source")
	}
}

package main

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/eringen/nanolytica/internal/sqlitedb"
)

func TestLegacyImportPreservesHistory(t *testing.T) {
	t.Setenv("NANOLYTICA_USERNAME", "admin")
	t.Setenv("NANOLYTICA_PASSWORD", "legacy-password")
	dir := t.TempDir()
	oldPath := filepath.Join(dir, "nanolytica.db")
	old, err := sql.Open("sqlite", oldPath)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	_, err = old.Exec(`CREATE TABLE settings(key TEXT PRIMARY KEY,value TEXT);INSERT INTO settings VALUES('hash_salt','original-salt');
 CREATE TABLE visits(id INTEGER PRIMARY KEY,visitor_id TEXT,session_id TEXT,ip_hash TEXT,browser TEXT,os TEXT,device TEXT,path TEXT,referrer TEXT,screen_size TEXT,timestamp DATETIME,duration_sec INTEGER);
 CREATE TABLE bot_visits(id INTEGER PRIMARY KEY,bot_name TEXT,ip_hash TEXT,user_agent TEXT,path TEXT,timestamp DATETIME);`)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 7, 2, 12, 0, 0, 123000000, time.UTC)
	if _, err = old.Exec(`INSERT INTO visits VALUES(1,'visitor','session','ip','Firefox','Linux','Desktop','/old',NULL,NULL,?,0)`, at); err != nil {
		t.Fatal(err)
	}
	if _, err = old.Exec(`INSERT INTO bot_visits VALUES(1,'Googlebot','ip','bot','/old',?)`, at); err != nil {
		t.Fatal(err)
	}
	u, err := NewUserDB(filepath.Join(dir, "users.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	owner, err := bootstrapAdmin(u)
	if err != nil {
		t.Fatal(err)
	}
	c, err := sqlitedb.Open(filepath.Join(dir, "analytics.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx := context.Background()
	if err = c.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = importLegacy(ctx, u, c, owner, oldPath); err != nil {
			t.Fatal(err)
		}
	}
	id, err := u.legacySite("default")
	if err != nil || id == "" {
		t.Fatal(id, err)
	}
	site, err := u.GetSite(id)
	if err != nil || site.Salt != "original-salt" {
		t.Fatal(site, err)
	}
	var count int
	var timestamp int64
	if err = c.QueryRow(ctx, "SELECT count(*),min(timestamp) FROM visits WHERE site_id=?", id).Scan(&count, &timestamp); err != nil || count != 1 || timestamp != at.UnixMilli() {
		t.Fatal(count, timestamp, err)
	}
	var original int
	if err = old.QueryRow("SELECT count(*) FROM visits").Scan(&original); err != nil || original != 1 {
		t.Fatal("legacy source changed", err)
	}
	var columns int
	if err = old.QueryRow("SELECT count(*) FROM pragma_table_info('visits')").Scan(&columns); err != nil || columns != 12 {
		t.Fatal("legacy schema changed", columns, err)
	}
	if err = u.DeleteSite(owner, id); err != nil {
		t.Fatal(err)
	}
	if err = importLegacy(ctx, u, c, owner, oldPath); err != nil {
		t.Fatal(err)
	}
	if site, err = u.GetSite(id); err != nil || site != nil {
		t.Fatal("deleted site resurrected", site, err)
	}
}

func TestBootstrapKeepsConfiguredLogin(t *testing.T) {
	t.Setenv("NANOLYTICA_USERNAME", "admin")
	t.Setenv("NANOLYTICA_PASSWORD", "first-password")
	u, err := NewUserDB(filepath.Join(t.TempDir(), "users.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	id, err := bootstrapAdmin(u)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("NANOLYTICA_PASSWORD", "updated-password")
	same, err := bootstrapAdmin(u)
	if err != nil || same != id {
		t.Fatal(same, err)
	}
	user, err := u.GetUserByID(id)
	if err != nil || !user.EmailVerified || !CheckPassword(user.PasswordHash, "updated-password") {
		t.Fatal("configured credentials not retained", err)
	}
}

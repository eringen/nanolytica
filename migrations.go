package main

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"modernc.org/sqlite"
	"time"
)

// --- SQLite migrations ---

type sqliteMigration struct {
	version     int
	description string
	up          func(*sql.Tx) error
}

var sqliteMigrations = []sqliteMigration{
	{
		version:     1,
		description: "initial schema",
		up: func(db *sql.Tx) error {
			_, err := db.Exec(`
				CREATE TABLE IF NOT EXISTS users (
					id             TEXT PRIMARY KEY,
					email          TEXT NOT NULL UNIQUE,
					password_hash  TEXT NOT NULL,
					email_verified INTEGER NOT NULL DEFAULT 0,
					created_at     DATETIME DEFAULT CURRENT_TIMESTAMP
				);

				CREATE TABLE IF NOT EXISTS sites (
					id         TEXT PRIMARY KEY,
					user_id    TEXT NOT NULL REFERENCES users(id),
					name       TEXT NOT NULL,
					salt       TEXT NOT NULL,
					created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
					UNIQUE(user_id, name)
				);

				CREATE INDEX IF NOT EXISTS idx_sites_user_id ON sites(user_id);
				CREATE INDEX IF NOT EXISTS idx_users_email ON users(email);

				CREATE TABLE IF NOT EXISTS auth_failures (
					ip           TEXT NOT NULL,
					attempted_at DATETIME NOT NULL
				);

				CREATE INDEX IF NOT EXISTS idx_auth_failures_ip_time ON auth_failures(ip, attempted_at);
			`)
			if err != nil {
				return err
			}
			// Handle pre-migration databases that may not have email_verified.
			var count int
			_ = db.QueryRow("SELECT COUNT(*) FROM pragma_table_info('users') WHERE name='email_verified'").Scan(&count)
			if count == 0 {
				if _, err := db.Exec("ALTER TABLE users ADD COLUMN email_verified INTEGER NOT NULL DEFAULT 0"); err != nil {
					return fmt.Errorf("add email_verified: %w", err)
				}
			}
			return nil
		},
	},
	{
		version:     2,
		description: "add full_name to users",
		up: func(db *sql.Tx) error {
			_, err := db.Exec("ALTER TABLE users ADD COLUMN full_name TEXT NOT NULL DEFAULT ''")
			return err
		},
	},
	{
		version:     3,
		description: "add combined_views table",
		up: func(db *sql.Tx) error {
			_, err := db.Exec(`
				CREATE TABLE IF NOT EXISTS combined_views (
					id         TEXT PRIMARY KEY,
					user_id    TEXT NOT NULL REFERENCES users(id),
					name       TEXT NOT NULL,
					site_ids   TEXT NOT NULL,
					created_at DATETIME DEFAULT CURRENT_TIMESTAMP
				);
				CREATE INDEX IF NOT EXISTS idx_combined_views_user_id ON combined_views(user_id);
			`)
			return err
		},
	},
	{
		version:     4,
		description: "add theme to users",
		up: func(db *sql.Tx) error {
			_, err := db.Exec("ALTER TABLE users ADD COLUMN theme TEXT NOT NULL DEFAULT 'nanolytica'")
			return err
		},
	},
	{
		version:     5,
		description: "add chart_metrics to users",
		up: func(db *sql.Tx) error {
			_, err := db.Exec("ALTER TABLE users ADD COLUMN chart_metrics TEXT NOT NULL DEFAULT 'views'")
			return err
		},
	},
	{
		version:     6,
		description: "add timezone to users",
		up: func(db *sql.Tx) error {
			_, err := db.Exec("ALTER TABLE users ADD COLUMN timezone TEXT NOT NULL DEFAULT ''")
			return err
		},
	},
	{
		version:     7,
		description: "add type and platform to sites",
		up: func(db *sql.Tx) error {
			if _, err := db.Exec(`ALTER TABLE sites ADD COLUMN type TEXT NOT NULL DEFAULT 'web'`); err != nil {
				return err
			}
			_, err := db.Exec(`ALTER TABLE sites ADD COLUMN platform TEXT NOT NULL DEFAULT ''`)
			return err
		},
	},
	{
		version:     8,
		description: "add public column to sites",
		up: func(db *sql.Tx) error {
			_, err := db.Exec(`ALTER TABLE sites ADD COLUMN public INTEGER NOT NULL DEFAULT 0`)
			return err
		},
	},
	{
		version:     9,
		description: "add funnels table for behavioral insights",
		up: func(db *sql.Tx) error {
			_, err := db.Exec(`
				CREATE TABLE IF NOT EXISTS funnels (
					id         TEXT PRIMARY KEY,
					site_id    TEXT NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
					user_id    TEXT NOT NULL REFERENCES users(id),
					name       TEXT NOT NULL,
					steps      TEXT NOT NULL,
					created_at DATETIME DEFAULT CURRENT_TIMESTAMP
				);
				CREATE INDEX IF NOT EXISTS idx_funnels_site_id ON funnels(site_id);
				CREATE INDEX IF NOT EXISTS idx_funnels_user_id ON funnels(user_id);
			`)
			return err
		},
	},
	{
		version:     10,
		description: "add goals table and currency to sites",
		up: func(db *sql.Tx) error {
			if _, err := db.Exec(`
				CREATE TABLE IF NOT EXISTS goals (
					id         TEXT PRIMARY KEY,
					site_id    TEXT NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
					user_id    TEXT NOT NULL REFERENCES users(id),
					name       TEXT NOT NULL,
					kind       TEXT NOT NULL,
					config     TEXT NOT NULL,
					created_at DATETIME DEFAULT CURRENT_TIMESTAMP
				);
				CREATE INDEX IF NOT EXISTS idx_goals_site_id ON goals(site_id);
				CREATE INDEX IF NOT EXISTS idx_goals_user_id ON goals(user_id);
			`); err != nil {
				return err
			}
			_, err := db.Exec(`ALTER TABLE sites ADD COLUMN currency TEXT NOT NULL DEFAULT 'USD'`)
			return err
		},
	},
	{
		version:     11,
		description: "add auto-tracking flags to sites",
		up: func(db *sql.Tx) error {
			for _, col := range []string{"track_outbound", "track_downloads", "track_404"} {
				if _, err := db.Exec(`ALTER TABLE sites ADD COLUMN ` + col + ` INTEGER NOT NULL DEFAULT 0`); err != nil {
					return err
				}
			}
			return nil
		},
	},
	{version: 12, description: "version account credentials", up: func(tx *sql.Tx) error {
		_, err := tx.Exec("ALTER TABLE users ADD COLUMN auth_version INTEGER NOT NULL DEFAULT 0")
		return err
	}},
	{version: 13, description: "stage signups until email code verification", up: func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TABLE pending_registrations (
   id TEXT PRIMARY KEY, email TEXT NOT NULL, full_name TEXT NOT NULL,
   password_hash TEXT NOT NULL, code_digest TEXT NOT NULL,
   attempts INTEGER NOT NULL DEFAULT 0, resends INTEGER NOT NULL DEFAULT 0,
   expires_at INTEGER NOT NULL
  ); CREATE INDEX idx_pending_registration_expiry ON pending_registrations(expires_at);
  CREATE INDEX idx_pending_registration_email ON pending_registrations(email COLLATE NOCASE);
  CREATE INDEX idx_users_email_nocase ON users(email COLLATE NOCASE);`)
		return err
	}},
	{version: 14, description: "team ownership and email invitations", up: migrateTeams},
}

// Concurrent first opens can contend while SQLite enables WAL, before a
// migration transaction acquires its writer lock. Retry only lock conflicts;
// successful versioned migrations remain idempotent across attempts.
func runSQLiteMigrations(db *sql.DB) error {
	deadline := time.Now().Add(10 * time.Second)
	for {
		err := runSQLiteMigrationsOnce(db)
		var sqliteErr *sqlite.Error
		if err == nil || !errors.As(err, &sqliteErr) || (sqliteErr.Code()&255 != 5 && sqliteErr.Code()&255 != 6) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func runSQLiteMigrationsOnce(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS schema_versions (
		version     INTEGER PRIMARY KEY,
		description TEXT NOT NULL,
		applied_at  DATETIME DEFAULT CURRENT_TIMESTAMP
	)`)
	if err != nil {
		return fmt.Errorf("create schema_versions: %w", err)
	}

	for _, m := range sqliteMigrations {
		if err := applySQLiteMigration(db, m); err != nil {
			return err
		}
	}
	return nil
}

// The first write acquires SQLite's writer lock before reading the version,
// including when another process is starting against the same database.
func applySQLiteMigration(db *sql.DB, m sqliteMigration) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE schema_versions SET version = version WHERE version = 0"); err != nil {
		return err
	}
	var applied int
	if err := tx.QueryRow("SELECT COUNT(*) FROM schema_versions WHERE version = ?", m.version).Scan(&applied); err != nil {
		return err
	}
	if applied != 0 {
		return tx.Commit()
	}
	slog.Info("running SQLite migration", "version", m.version, "description", m.description)
	if err := m.up(tx); err != nil {
		return fmt.Errorf("migration %d (%s): %w", m.version, m.description, err)
	}
	if _, err := tx.Exec("INSERT INTO schema_versions (version, description) VALUES (?, ?)", m.version, m.description); err != nil {
		return err
	}
	return tx.Commit()
}

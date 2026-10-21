package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"
)

// Bootstrap retains the environment-based login used by previous self-hosted releases.
// Account and team features work locally; email is only required for invitations/signup.
func bootstrapAdmin(u *UserDB) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := u.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS instance_settings(key TEXT PRIMARY KEY,value TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS legacy_sites(alias TEXT PRIMARY KEY,site_id TEXT NOT NULL);`); err != nil {
		return "", err
	}
	var id string
	err := u.db.QueryRowContext(ctx, "SELECT value FROM instance_settings WHERE key='admin_user_id'").Scan(&id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	username, password := os.Getenv("NANOLYTICA_USERNAME"), os.Getenv("NANOLYTICA_PASSWORD")
	if username == "" {
		username = "admin"
	}
	if id != "" {
		user, err := u.GetUserByID(id)
		if err != nil {
			return "", err
		}
		if user == nil {
			return "", fmt.Errorf("configured administrator no longer exists")
		}
		if password != "" && !CheckPassword(user.PasswordHash, password) {
			if err = u.UpdatePassword(id, password); err != nil {
				return "", err
			}
		}
		return id, nil
	}
	if password == "" {
		var bytes [24]byte
		if _, err := rand.Read(bytes[:]); err != nil {
			return "", err
		}
		password = hex.EncodeToString(bytes[:])
		fmt.Fprintf(os.Stderr, "Initial Nanolytica login: %s / %s\nSet NANOLYTICA_PASSWORD to choose a persistent administrator password.\n", username, password)
	}
	user, err := u.GetUserByEmail(username)
	if err != nil {
		return "", err
	}
	if user == nil {
		user, err = u.CreateUser(username, "Administrator", password)
		if err != nil {
			return "", err
		}
	}
	if err = u.SetEmailVerified(user.ID); err != nil {
		return "", err
	}
	// A personal team shares the user ID, matching migrated and newly registered accounts.
	tx, err := u.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO teams(id,name,owner_id) VALUES(?,?,?)", user.ID, "My sites", user.ID); err != nil {
		return "", err
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO team_members(team_id,user_id,role) VALUES(?,?,'full')", user.ID, user.ID); err != nil {
		return "", err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO instance_settings(key,value) VALUES('admin_user_id',?)", user.ID); err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	slog.Info("self-hosted administrator initialized", "username", username)
	return user.ID, nil
}

func (u *UserDB) legacySite(name string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	var id string
	err := u.db.QueryRowContext(ctx, "SELECT site_id FROM legacy_sites WHERE alias=?", name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

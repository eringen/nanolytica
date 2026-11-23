package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/eringen/nanolytica/internal/sqlitedb"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"
)

const sqliteQueryTimeout = 3 * time.Second

// User represents a registered user.
type User struct {
	AuthVersion   int64
	ID            string
	Email         string
	FullName      string
	PasswordHash  string
	EmailVerified bool
	Theme         string
	ChartMetrics  string
	Timezone      string
	CreatedAt     time.Time
}

// CombinedView represents a virtual view combining multiple sites.
type CombinedView struct {
	ID        string
	TeamID    string
	Name      string
	SiteIDs   []string
	CreatedAt time.Time
}

// Site represents a tracked website belonging to a team.
type Site struct {
	ID       string // UUID, also used as site_id in SQLite
	TeamID   string
	Name     string
	Salt     string
	Type     string // "web" or "native"
	Platform string // "" (web) | "mobile" | "tv" | "iot" (native)
	Public   bool
	Currency string // ISO 4217 code, default "USD"

	TrackOutbound  bool
	TrackDownloads bool
	Track404       bool

	CreatedAt time.Time
}

// UserDB manages user accounts and sites in SQLite.
type UserDB struct {
	db *sql.DB
}

// Ping checks that the SQLite database is reachable.
func (u *UserDB) Ping() error {
	return u.db.Ping()
}

// NewUserDB opens (or creates) the user database at the given path.
func NewUserDB(dbPath string) (*UserDB, error) {
	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, err
	}
	dsn := sqlitedb.FileURL(absPath)
	params := url.Values{}
	for _, pragma := range []string{"busy_timeout(5000)", "journal_mode(WAL)", "synchronous(NORMAL)", "cache_size(-10000)", "temp_store(MEMORY)"} {
		params.Add("_pragma", pragma)
	}
	params.Set("_txlock", "immediate")
	dsn.RawQuery = params.Encode()
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, fmt.Errorf("open user db: %w", err)
	}

	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(time.Hour)

	if err := runSQLiteMigrations(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("run migrations: %w", err)
	}
	return &UserDB{db: db}, nil
}

// Close closes the database.
func (u *UserDB) Close() error {
	return u.db.Close()
}

// CreateUser registers a new user with the given email, full name, and password.
func (u *UserDB) CreateUser(email, fullName, password string) (*User, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, fmt.Errorf("hash password: %w", err)
	}

	id := uuid.New().String()
	now := time.Now().UTC()

	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	_, err = u.db.ExecContext(ctx,
		"INSERT INTO users (id, email, full_name, password_hash, email_verified, created_at) VALUES (?, ?, ?, ?, 0, ?)",
		id, email, fullName, string(hash), now,
	)
	if err != nil {
		return nil, fmt.Errorf("insert user: %w", err)
	}

	return &User{
		ID:            id,
		Email:         email,
		FullName:      fullName,
		PasswordHash:  string(hash),
		EmailVerified: false,
		CreatedAt:     now,
	}, nil
}

// GetUserByEmail looks up a user by email. Returns nil if not found.
func (u *UserDB) GetUserByEmail(email string) (*User, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	var user User
	err := u.db.QueryRowContext(ctx,
		"SELECT id, email, full_name, password_hash, email_verified, theme, chart_metrics, timezone, created_at, auth_version FROM users WHERE email = ? COLLATE NOCASE ORDER BY email = ? COLLATE BINARY DESC LIMIT 1",
		email, email,
	).Scan(&user.ID, &user.Email, &user.FullName, &user.PasswordHash, &user.EmailVerified, &user.Theme, &user.ChartMetrics, &user.Timezone, &user.CreatedAt, &user.AuthVersion)

	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("query user by email: %w", err)
	}
	return &user, nil
}

// GetUserByID looks up a user by ID. Returns nil if not found.
func (u *UserDB) GetUserByID(id string) (*User, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	var user User
	err := u.db.QueryRowContext(ctx,
		"SELECT id, email, full_name, password_hash, email_verified, theme, chart_metrics, timezone, created_at, auth_version FROM users WHERE id = ?",
		id,
	).Scan(&user.ID, &user.Email, &user.FullName, &user.PasswordHash, &user.EmailVerified, &user.Theme, &user.ChartMetrics, &user.Timezone, &user.CreatedAt, &user.AuthVersion)

	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("query user by id: %w", err)
	}
	return &user, nil
}

// CheckPassword verifies a password against the stored hash.
func CheckPassword(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// SetEmailVerified marks a user's email as verified.
func (u *UserDB) SetEmailVerified(userID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	_, err := u.db.ExecContext(ctx, "UPDATE users SET email_verified = 1 WHERE id = ?", userID)
	return err
}

// UpdateFullName changes a user's display name.
func (u *UserDB) UpdateFullName(userID, fullName string) error {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	_, err := u.db.ExecContext(ctx, "UPDATE users SET full_name = ? WHERE id = ?", fullName, userID)
	return err
}

// UpdateTheme changes a user's theme preference.
func (u *UserDB) UpdateTheme(userID, theme string) error {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	_, err := u.db.ExecContext(ctx, "UPDATE users SET theme = ? WHERE id = ?", theme, userID)
	return err
}

// UpdateChartMetrics changes a user's chart metrics preference.
func (u *UserDB) UpdateChartMetrics(userID, metrics string) error {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	_, err := u.db.ExecContext(ctx, "UPDATE users SET chart_metrics = ? WHERE id = ?", metrics, userID)
	return err
}

// UpdateTimezone changes a user's timezone preference.
func (u *UserDB) UpdateTimezone(userID, tz string) error {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	_, err := u.db.ExecContext(ctx, "UPDATE users SET timezone = ? WHERE id = ?", tz, userID)
	return err
}

// UpdatePassword changes a user's password.
func (u *UserDB) UpdatePassword(userID, newPassword string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	_, err = u.db.ExecContext(ctx, "UPDATE users SET password_hash = ?, auth_version = auth_version + 1 WHERE id = ?", string(hash), userID)
	return err
}

// CountSites returns the number of sites belonging to a team.
func (u *UserDB) CountSites(teamID string) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	var count int
	err := u.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sites WHERE team_id = ?", teamID).Scan(&count)
	return count, err
}

// CreateSite adds a new site for a team. Returns the created site.
func (u *UserDB) CreateSite(teamID, name, siteType, platform string) (*Site, error) {
	id := uuid.New().String()

	// Generate per-site salt for IP hashing
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, fmt.Errorf("generate salt: %w", err)
	}
	salt := hex.EncodeToString(b)
	now := time.Now().UTC()

	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	_, err := u.db.ExecContext(ctx,
		"INSERT INTO sites (id, team_id, name, salt, type, platform, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
		id, teamID, name, salt, siteType, platform, now,
	)
	if err != nil {
		return nil, fmt.Errorf("insert site: %w", err)
	}

	return &Site{
		ID:        id,
		TeamID:    teamID,
		Name:      name,
		Salt:      salt,
		Type:      siteType,
		Platform:  platform,
		CreatedAt: now,
	}, nil
}

// ListSites returns all sites belonging to a team.
func (u *UserDB) ListSites(teamID string) ([]Site, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	rows, err := u.db.QueryContext(ctx,
		"SELECT id, team_id, name, salt, type, platform, public, currency, track_outbound, track_downloads, track_404, created_at FROM sites WHERE team_id = ? ORDER BY name",
		teamID,
	)
	if err != nil {
		return nil, fmt.Errorf("query sites: %w", err)
	}
	defer rows.Close()

	var sites []Site
	for rows.Next() {
		var s Site
		if err := rows.Scan(&s.ID, &s.TeamID, &s.Name, &s.Salt, &s.Type, &s.Platform, &s.Public, &s.Currency, &s.TrackOutbound, &s.TrackDownloads, &s.Track404, &s.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan site: %w", err)
		}
		sites = append(sites, s)
	}
	return sites, rows.Err()
}

// ListAllSites returns all sites across all teams (for cache warming).
func (u *UserDB) ListAllSites() ([]Site, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	rows, err := u.db.QueryContext(ctx, "SELECT id, team_id, name, salt, type, platform, public, currency, track_outbound, track_downloads, track_404, created_at FROM sites")
	if err != nil {
		return nil, fmt.Errorf("query all sites: %w", err)
	}
	defer rows.Close()

	var sites []Site
	for rows.Next() {
		var s Site
		if err := rows.Scan(&s.ID, &s.TeamID, &s.Name, &s.Salt, &s.Type, &s.Platform, &s.Public, &s.Currency, &s.TrackOutbound, &s.TrackDownloads, &s.Track404, &s.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan site: %w", err)
		}
		sites = append(sites, s)
	}
	return sites, rows.Err()
}

// GetSite looks up a site by ID. Returns nil if not found.
func (u *UserDB) GetSite(siteID string) (*Site, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	var s Site
	err := u.db.QueryRowContext(ctx,
		"SELECT id, team_id, name, salt, type, platform, public, currency, track_outbound, track_downloads, track_404, created_at FROM sites WHERE id = ?",
		siteID,
	).Scan(&s.ID, &s.TeamID, &s.Name, &s.Salt, &s.Type, &s.Platform, &s.Public, &s.Currency, &s.TrackOutbound, &s.TrackDownloads, &s.Track404, &s.CreatedAt)

	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("query site: %w", err)
	}
	return &s, nil
}

// SetSitePublic toggles the public dashboard setting for a site owned by the given team.
func (u *UserDB) SetSitePublic(teamID, siteID string, public bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	val := 0
	if public {
		val = 1
	}
	result, err := u.db.ExecContext(ctx,
		"UPDATE sites SET public = ? WHERE id = ? AND team_id = ?",
		val, siteID, teamID,
	)
	if err != nil {
		return fmt.Errorf("update site public: %w", err)
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return fmt.Errorf("site not found or not owned by user")
	}
	return nil
}

// DeleteSite removes a site by ID. Only deletes if it belongs to the given team.
func (u *UserDB) DeleteSite(teamID, siteID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	tx, err := u.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, table := range []string{"goals", "funnels"} {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE site_id = ? AND team_id = ?", siteID, teamID); err != nil {
			return err
		}
	}
	result, err := tx.ExecContext(ctx,
		"DELETE FROM sites WHERE id = ? AND team_id = ?",
		siteID, teamID,
	)
	if err != nil {
		return fmt.Errorf("delete site: %w", err)
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return fmt.Errorf("site not found or not owned by user")
	}
	return tx.Commit()
}

// CreateCombinedView adds a new combined view for a team.
func (u *UserDB) CreateCombinedView(teamID, name string, siteIDs []string) (*CombinedView, error) {
	id := "combined-" + uuid.New().String()
	siteIDsJSON, err := json.Marshal(siteIDs)
	if err != nil {
		return nil, fmt.Errorf("marshal site_ids: %w", err)
	}
	now := time.Now().UTC()

	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	_, err = u.db.ExecContext(ctx,
		"INSERT INTO combined_views (id, team_id, name, site_ids, created_at) VALUES (?, ?, ?, ?, ?)",
		id, teamID, name, string(siteIDsJSON), now,
	)
	if err != nil {
		return nil, fmt.Errorf("insert combined view: %w", err)
	}

	return &CombinedView{
		ID:        id,
		TeamID:    teamID,
		Name:      name,
		SiteIDs:   siteIDs,
		CreatedAt: now,
	}, nil
}

// ListCombinedViews returns all combined views belonging to a team.
func (u *UserDB) ListCombinedViews(teamID string) ([]CombinedView, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	rows, err := u.db.QueryContext(ctx,
		"SELECT id, team_id, name, site_ids, created_at FROM combined_views WHERE team_id = ? ORDER BY name",
		teamID,
	)
	if err != nil {
		return nil, fmt.Errorf("query combined views: %w", err)
	}
	defer rows.Close()

	var views []CombinedView
	for rows.Next() {
		var cv CombinedView
		var siteIDsJSON string
		if err := rows.Scan(&cv.ID, &cv.TeamID, &cv.Name, &siteIDsJSON, &cv.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan combined view: %w", err)
		}
		if err := json.Unmarshal([]byte(siteIDsJSON), &cv.SiteIDs); err != nil {
			return nil, fmt.Errorf("unmarshal site_ids: %w", err)
		}
		views = append(views, cv)
	}
	return views, rows.Err()
}

// DeleteCombinedView removes a combined view by ID. Only deletes if it belongs to the given team.
func (u *UserDB) DeleteCombinedView(teamID, viewID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	result, err := u.db.ExecContext(ctx,
		"DELETE FROM combined_views WHERE id = ? AND team_id = ?",
		viewID, teamID,
	)
	if err != nil {
		return fmt.Errorf("delete combined view: %w", err)
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return fmt.Errorf("combined view not found or not owned by user")
	}
	return nil
}

// DeleteUser removes the account and its memberships, never shared resources.
func (u *UserDB) DeleteUser(userID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	tx, err := u.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var owned int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM teams WHERE owner_id=?", userID).Scan(&owned); err != nil {
		return err
	}
	if owned > 0 {
		return ErrOwnsTeam
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM team_members WHERE user_id=?", userID); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, "DELETE FROM users WHERE id=?", userID)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return fmt.Errorf("user not found")
	}
	return tx.Commit()
}

// RecordAuthFailure records a failed authentication attempt for the given IP
// and atomically checks whether the rate limit has been exceeded.
// Returns true if the IP has exceeded maxAttempts within the last windowSec
// seconds (including the just-recorded attempt).
//
// Combining the INSERT and SELECT in a single transaction eliminates the race
// condition where concurrent requests could both pass a standalone check before
// either records a failure.
func (u *UserDB) RecordAuthFailure(ip string, maxAttempts, windowSec int) (exceeded bool, err error) {
	now := time.Now().UTC()
	cutoff := now.Add(-time.Duration(windowSec) * time.Second)

	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	tx, err := u.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin rate limit tx: %w", err)
	}
	defer tx.Rollback()

	// INSERT acquires a write lock, serializing concurrent callers.
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO auth_failures (ip, attempted_at) VALUES (?, ?)",
		ip, now,
	); err != nil {
		return false, fmt.Errorf("record auth failure: %w", err)
	}

	var count int
	if err := tx.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM auth_failures WHERE ip = ? AND attempted_at > ?",
		ip, cutoff,
	).Scan(&count); err != nil {
		return false, fmt.Errorf("check rate limit: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit rate limit tx: %w", err)
	}

	return count > maxAttempts, nil
}

// CheckRateLimit returns true if the IP has already exceeded maxAttempts
// within the last windowSec seconds. This is a read-only check used to
// reject requests before doing any work.
func (u *UserDB) CheckRateLimit(ip string, maxAttempts, windowSec int) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	cutoff := time.Now().UTC().Add(-time.Duration(windowSec) * time.Second)
	var count int
	err := u.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM auth_failures WHERE ip = ? AND attempted_at > ?",
		ip, cutoff,
	).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("check rate limit: %w", err)
	}
	return count >= maxAttempts, nil
}

// DeleteUnverifiedUsers removes users (and their sites/combined views) who haven't
// verified their email within the given duration.
func (u *UserDB) DeleteUnverifiedUsers(maxAge time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	cutoff := time.Now().UTC().Add(-maxAge)

	// Find unverified users older than cutoff.
	rows, err := u.db.QueryContext(ctx,
		"SELECT id FROM users WHERE email_verified = 0 AND created_at <= ?", cutoff,
	)
	if err != nil {
		slog.Error("query unverified users", "error", err)
		return
	}
	defer rows.Close()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			slog.Error("scan unverified user", "error", err)
			continue
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		slog.Error("iterate unverified users", "error", err)
		return
	}

	rows.Close()
	for _, id := range ids {
		deleted, err := u.deleteUnverifiedUser(id, cutoff)
		if err != nil {
			slog.Error("delete unverified user", "user_id", id, "error", err)
		} else if deleted {
			slog.Info("deleted unverified user", "user_id", id)
		}
	}

}

// StartUnverifiedUserCleanup periodically deletes unverified users older than maxAge.
func (u *UserDB) StartUnverifiedUserCleanup(interval, maxAge time.Duration) func() {
	ticker := time.NewTicker(interval)
	done := make(chan struct{})

	go func() {
		for {
			select {
			case <-ticker.C:
				u.DeleteUnverifiedUsers(maxAge)
			case <-done:
				ticker.Stop()
				return
			}
		}
	}()

	return func() { close(done) }
}

// CleanupAuthFailures removes old auth failures and expired pending signups.
func (u *UserDB) CleanupAuthFailures(windowSec int) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	cutoff := time.Now().UTC().Add(-time.Duration(windowSec) * time.Second)
	if _, err := u.db.ExecContext(ctx, "DELETE FROM auth_failures WHERE attempted_at <= ?", cutoff); err != nil {
		slog.Error("cleanup auth failures", "error", err)
	}
	if _, err := u.db.ExecContext(ctx, "DELETE FROM pending_registrations WHERE expires_at <= ?", time.Now().Unix()); err != nil {
		slog.Error("cleanup pending registrations", "error", err)
	}
}

// StartAuthCleanup periodically removes expired auth failure entries.
func (u *UserDB) StartAuthCleanup(interval time.Duration, windowSec int) func() {
	ticker := time.NewTicker(interval)
	done := make(chan struct{})

	go func() {
		for {
			select {
			case <-ticker.C:
				u.CleanupAuthFailures(windowSec)
			case <-done:
				ticker.Stop()
				return
			}
		}
	}()

	return func() { close(done) }
}

// GetSiteByIDAndTeam looks up a site ensuring it belongs to the team.
func (u *UserDB) GetSiteByIDAndTeam(siteID, teamID string) (*Site, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	var s Site
	err := u.db.QueryRowContext(ctx,
		"SELECT id, team_id, name, salt, type, platform, public, currency, track_outbound, track_downloads, track_404 FROM sites WHERE id = ? AND team_id = ?",
		siteID, teamID,
	).Scan(&s.ID, &s.TeamID, &s.Name, &s.Salt, &s.Type, &s.Platform, &s.Public, &s.Currency, &s.TrackOutbound, &s.TrackDownloads, &s.Track404)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// CreateFunnel creates a new funnel definition.
func (u *UserDB) CreateFunnel(teamID, siteID, name string, steps []FunnelStep) (*FunnelDefinition, error) {
	id := "funnel-" + uuid.New().String()
	stepsJSON, err := json.Marshal(steps)
	if err != nil {
		return nil, fmt.Errorf("marshal steps: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	_, err = u.db.ExecContext(ctx,
		"INSERT INTO funnels (id, site_id, team_id, name, steps) VALUES (?, ?, ?, ?, ?)",
		id, siteID, teamID, name, string(stepsJSON),
	)
	if err != nil {
		return nil, fmt.Errorf("insert funnel: %w", err)
	}
	return &FunnelDefinition{
		ID:     id,
		SiteID: siteID,
		TeamID: teamID,
		Name:   name,
		Steps:  steps,
	}, nil
}

// ListFunnels returns all funnels for a site owned by a team.
func (u *UserDB) ListFunnels(teamID, siteID string) ([]FunnelDefinition, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	rows, err := u.db.QueryContext(ctx,
		"SELECT id, site_id, team_id, name, steps, created_at FROM funnels WHERE site_id = ? AND team_id = ? ORDER BY created_at ASC",
		siteID, teamID,
	)
	if err != nil {
		return nil, fmt.Errorf("list funnels: %w", err)
	}
	defer rows.Close()

	var result []FunnelDefinition
	for rows.Next() {
		var f FunnelDefinition
		var stepsJSON string
		if err := rows.Scan(&f.ID, &f.SiteID, &f.TeamID, &f.Name, &stepsJSON, &f.CreatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(stepsJSON), &f.Steps); err != nil {
			slog.Error("invalid funnel steps json", "funnel_id", f.ID, "error", err)
			continue
		}
		result = append(result, f)
	}
	return result, nil
}

// GetFunnel returns a single funnel by ID.
func (u *UserDB) GetFunnel(funnelID string) (*FunnelDefinition, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	var f FunnelDefinition
	var stepsJSON string
	err := u.db.QueryRowContext(ctx,
		"SELECT id, site_id, team_id, name, steps, created_at FROM funnels WHERE id = ?",
		funnelID,
	).Scan(&f.ID, &f.SiteID, &f.TeamID, &f.Name, &stepsJSON, &f.CreatedAt)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(stepsJSON), &f.Steps); err != nil {
		return nil, fmt.Errorf("unmarshal steps: %w", err)
	}
	return &f, nil
}

// DeleteFunnel deletes a funnel owned by the team.
func (u *UserDB) DeleteFunnel(teamID, funnelID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	result, err := u.db.ExecContext(ctx,
		"DELETE FROM funnels WHERE id = ? AND team_id = ?",
		funnelID, teamID,
	)
	if err != nil {
		return fmt.Errorf("delete funnel: %w", err)
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return fmt.Errorf("funnel not found or not owned by user")
	}
	return nil
}

// CreateGoal creates a new goal definition.
func (u *UserDB) CreateGoal(teamID, siteID, name string, kind GoalKind, config string) (*GoalDefinition, error) {
	id := "goal-" + uuid.New().String()
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	_, err := u.db.ExecContext(ctx,
		"INSERT INTO goals (id, site_id, team_id, name, kind, config) VALUES (?, ?, ?, ?, ?, ?)",
		id, siteID, teamID, name, string(kind), config,
	)
	if err != nil {
		return nil, fmt.Errorf("insert goal: %w", err)
	}
	return &GoalDefinition{
		ID:     id,
		SiteID: siteID,
		TeamID: teamID,
		Name:   name,
		Kind:   kind,
		Config: config,
	}, nil
}

// ListGoals returns all goals for a site owned by a team.
func (u *UserDB) ListGoals(teamID, siteID string) ([]GoalDefinition, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	rows, err := u.db.QueryContext(ctx,
		"SELECT id, site_id, team_id, name, kind, config, created_at FROM goals WHERE site_id = ? AND team_id = ? ORDER BY created_at ASC",
		siteID, teamID,
	)
	if err != nil {
		return nil, fmt.Errorf("list goals: %w", err)
	}
	defer rows.Close()

	var result []GoalDefinition
	for rows.Next() {
		var g GoalDefinition
		var kind string
		if err := rows.Scan(&g.ID, &g.SiteID, &g.TeamID, &g.Name, &kind, &g.Config, &g.CreatedAt); err != nil {
			return nil, err
		}
		g.Kind = GoalKind(kind)
		result = append(result, g)
	}
	return result, rows.Err()
}

// GetGoal returns a single goal by ID.
func (u *UserDB) GetGoal(goalID string) (*GoalDefinition, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	var g GoalDefinition
	var kind string
	err := u.db.QueryRowContext(ctx,
		"SELECT id, site_id, team_id, name, kind, config, created_at FROM goals WHERE id = ?",
		goalID,
	).Scan(&g.ID, &g.SiteID, &g.TeamID, &g.Name, &kind, &g.Config, &g.CreatedAt)
	if err != nil {
		return nil, err
	}
	g.Kind = GoalKind(kind)
	return &g, nil
}

// DeleteGoal deletes a goal owned by the team.
func (u *UserDB) DeleteGoal(teamID, goalID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	result, err := u.db.ExecContext(ctx,
		"DELETE FROM goals WHERE id = ? AND team_id = ?",
		goalID, teamID,
	)
	if err != nil {
		return fmt.Errorf("delete goal: %w", err)
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return fmt.Errorf("goal not found or not owned by user")
	}
	return nil
}

// SetSiteCurrency updates the display currency for a site owned by the given team.
func (u *UserDB) SetSiteCurrency(teamID, siteID, currency string) error {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	result, err := u.db.ExecContext(ctx,
		"UPDATE sites SET currency = ? WHERE id = ? AND team_id = ?",
		currency, siteID, teamID,
	)
	if err != nil {
		return fmt.Errorf("update currency: %w", err)
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return fmt.Errorf("site not found or not owned by user")
	}
	return nil
}

// SetSiteTracking updates auto-tracking flags for a site owned by the team.
func (u *UserDB) SetSiteTracking(teamID, siteID string, outbound, downloads, notFound bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	result, err := u.db.ExecContext(ctx,
		"UPDATE sites SET track_outbound = ?, track_downloads = ?, track_404 = ? WHERE id = ? AND team_id = ?",
		outbound, downloads, notFound, siteID, teamID,
	)
	if err != nil {
		return fmt.Errorf("update tracking: %w", err)
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return fmt.Errorf("site not found or not owned by user")
	}
	return nil
}

// ResetPassword atomically consumes all reset links for the current credential version.
func (u *UserDB) ResetPassword(user *User, password string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	result, err := u.db.ExecContext(ctx, "UPDATE users SET password_hash = ?, auth_version = auth_version + 1 WHERE id = ? AND auth_version = ?", string(hash), user.ID, user.AuthVersion)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("reset link already used")
	}
	return nil
}

// AllowEmail reserves an IP budget and an account cooldown in one transaction.
// Hashed account keys avoid storing email addresses in the rate limit table.
func (u *UserDB) AllowEmail(ip, email string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	tx, err := u.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	account := fmt.Sprintf("mail-account:%x", sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(email)))))
	ipKey := "mail-ip:" + ip
	if _, err := tx.ExecContext(ctx, "INSERT INTO auth_failures (ip, attempted_at) VALUES (?, ?)", ipKey, now); err != nil {
		return false, err
	}
	var count, recent int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM auth_failures WHERE ip = ? AND attempted_at > ?", ipKey, now.Add(-5*time.Minute)).Scan(&count); err != nil {
		return false, err
	}
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM auth_failures WHERE ip = ? AND attempted_at > ?", account, now.Add(-time.Minute)).Scan(&recent); err != nil {
		return false, err
	}
	allowed := count <= maxAuthAttempts && recent == 0
	if allowed {
		if _, err := tx.ExecContext(ctx, "INSERT INTO auth_failures (ip, attempted_at) VALUES (?, ?)", account, now); err != nil {
			return false, err
		}
	}
	return allowed, tx.Commit()
}

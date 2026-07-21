package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	TeamRead      = "read"
	TeamFull      = "full"
	invitationTTL = 7 * 24 * time.Hour
)

var (
	ErrTeamAccess    = errors.New("you do not have permission for this team")
	ErrTeamOwner     = errors.New("only the owner can do this; the owner cannot be removed or demoted")
	ErrOwnsTeam      = errors.New("transfer ownership or delete your teams before deleting your account")
	ErrInvitation    = errors.New("this invitation is invalid, expired, or belongs to another email address")
	ErrAlreadyMember = errors.New("this email already belongs to a team member")
)

type Team struct{ ID, Name, OwnerID, Role string }

func (t Team) CanEdit() bool { return t.Role == TeamFull }

type TeamMember struct {
	UserID, Name, Email, Role string
	Owner                     bool
}
type TeamInvitation struct {
	ID, TeamID, TeamName, Email, Role string
	ExpiresAt                         int64
}

type teamQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func teamAccess(ctx context.Context, db teamQuerier, teamID, userID string) (*Team, error) {
	var t Team
	err := db.QueryRowContext(ctx, `SELECT t.id,t.name,t.owner_id,m.role FROM teams t
 JOIN team_members m ON m.team_id=t.id WHERE t.id=? AND m.user_id=?`, teamID, userID).Scan(&t.ID, &t.Name, &t.OwnerID, &t.Role)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrTeamAccess
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}
func (u *UserDB) TeamAccess(teamID, userID string) (*Team, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	return teamAccess(ctx, u.db, teamID, userID)
}
func (u *UserDB) ListTeams(userID string) ([]Team, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	rows, err := u.db.QueryContext(ctx, `SELECT t.id,t.name,t.owner_id,m.role FROM teams t JOIN team_members m ON m.team_id=t.id WHERE m.user_id=? ORDER BY t.id != ?,t.created_at,t.id`, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	teams := []Team{}
	for rows.Next() {
		var t Team
		if err := rows.Scan(&t.ID, &t.Name, &t.OwnerID, &t.Role); err != nil {
			return nil, err
		}
		teams = append(teams, t)
	}
	return teams, rows.Err()
}
func (u *UserDB) CreateTeam(userID, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 {
		return "", errors.New("team name must contain 1–100 characters")
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	tx, err := u.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	id := uuid.NewString()
	result, err := tx.ExecContext(ctx, `INSERT INTO teams(id,name,owner_id) SELECT ?,?,id FROM users WHERE id=?`, id, name, userID)
	if err != nil {
		return "", err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return "", ErrTeamAccess
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO team_members(team_id,user_id,role) VALUES(?,?,'full')`, id, userID); err != nil {
		return "", err
	}
	return id, tx.Commit()
}
func (u *UserDB) TeamMembers(teamID string) ([]TeamMember, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	rows, err := u.db.QueryContext(ctx, `SELECT u.id,u.full_name,u.email,m.role,u.id=t.owner_id FROM team_members m JOIN users u ON u.id=m.user_id JOIN teams t ON t.id=m.team_id WHERE m.team_id=? ORDER BY u.id=t.owner_id DESC,u.email`, teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	members := []TeamMember{}
	for rows.Next() {
		var m TeamMember
		if err := rows.Scan(&m.UserID, &m.Name, &m.Email, &m.Role, &m.Owner); err != nil {
			return nil, err
		}
		members = append(members, m)
	}
	return members, rows.Err()
}
func (u *UserDB) TeamInvitations(teamID string) ([]TeamInvitation, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	rows, err := u.db.QueryContext(ctx, `SELECT id,team_id,email,role,expires_at FROM team_invitations WHERE team_id=? ORDER BY created_at`, teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	invites := []TeamInvitation{}
	for rows.Next() {
		var i TeamInvitation
		if err := rows.Scan(&i.ID, &i.TeamID, &i.Email, &i.Role, &i.ExpiresAt); err != nil {
			return nil, err
		}
		invites = append(invites, i)
	}
	return invites, rows.Err()
}
func validTeamRole(role string) bool { return role == TeamRead || role == TeamFull }
func invitationDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
func (u *UserDB) InviteTeamMember(actor, teamID, email, role string) (string, error) {
	if !validTeamRole(role) {
		return "", errors.New("choose Read only or Full access")
	}
	email = strings.ToLower(strings.TrimSpace(email))
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	token := hex.EncodeToString(b)
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	tx, err := u.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	t, err := teamAccess(ctx, tx, teamID, actor)
	if err != nil {
		return "", err
	}
	if !t.CanEdit() {
		return "", ErrTeamAccess
	}
	var count int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM team_members m JOIN users u ON u.id=m.user_id WHERE m.team_id=? AND u.email=? COLLATE NOCASE`, teamID, email).Scan(&count); err != nil {
		return "", err
	}
	if count > 0 {
		return "", ErrAlreadyMember
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO team_invitations(id,team_id,email,role,token_hash,expires_at) VALUES(?,?,?,?,?,?)
 ON CONFLICT(team_id,email) DO UPDATE SET role=excluded.role,token_hash=excluded.token_hash,expires_at=excluded.expires_at`, uuid.NewString(), teamID, email, role, invitationDigest(token), time.Now().Add(invitationTTL).Unix())
	if err != nil {
		return "", err
	}
	return token, tx.Commit()
}
func (u *UserDB) Invitation(token string) (*TeamInvitation, error) {
	if len(token) != 64 {
		return nil, ErrInvitation
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	var i TeamInvitation
	err := u.db.QueryRowContext(ctx, `SELECT i.id,i.team_id,t.name,i.email,i.role,i.expires_at FROM team_invitations i JOIN teams t ON t.id=i.team_id WHERE token_hash=? AND expires_at>?`, invitationDigest(token), time.Now().Unix()).Scan(&i.ID, &i.TeamID, &i.TeamName, &i.Email, &i.Role, &i.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrInvitation
	}
	if err != nil {
		return nil, err
	}
	return &i, nil
}
func (u *UserDB) AcceptInvitation(userID, token string) (string, error) {
	if len(token) != 64 {
		return "", ErrInvitation
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	tx, err := u.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var id, teamID, role string
	err = tx.QueryRowContext(ctx, `SELECT i.id,i.team_id,i.role FROM team_invitations i JOIN users u ON u.email=i.email COLLATE NOCASE JOIN teams t ON t.id=i.team_id WHERE u.id=? AND u.email_verified=1 AND i.token_hash=? AND i.expires_at>?`, userID, invitationDigest(token), time.Now().Unix()).Scan(&id, &teamID, &role)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrInvitation
	}
	if err != nil {
		return "", err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO team_members(team_id,user_id,role) VALUES(?,?,?) ON CONFLICT(team_id,user_id) DO NOTHING`, teamID, userID, role); err != nil {
		return "", err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM team_invitations WHERE id=?`, id); err != nil {
		return "", err
	}
	return teamID, tx.Commit()
}

// ChangeTeamMember also handles leaving (empty role). Authorization is checked
// inside the same writer transaction as the change, including owner protection.
func (u *UserDB) ChangeTeamMember(actor, teamID, target, role string) error {
	if role != "" && !validTeamRole(role) {
		return errors.New("invalid role")
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	tx, err := u.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	t, err := teamAccess(ctx, tx, teamID, actor)
	if err != nil {
		return err
	}
	if !t.CanEdit() && !(actor == target && role == "") {
		return ErrTeamAccess
	}
	if target == t.OwnerID {
		return ErrTeamOwner
	}
	var result sql.Result
	if role == "" {
		result, err = tx.ExecContext(ctx, `DELETE FROM team_members WHERE team_id=? AND user_id=?`, teamID, target)
	} else {
		result, err = tx.ExecContext(ctx, `UPDATE team_members SET role=? WHERE team_id=? AND user_id=?`, role, teamID, target)
	}
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrTeamAccess
	}
	return tx.Commit()
}
func (u *UserDB) RevokeInvitation(actor, teamID, id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	tx, err := u.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	t, err := teamAccess(ctx, tx, teamID, actor)
	if err != nil {
		return err
	}
	if !t.CanEdit() {
		return ErrTeamAccess
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM team_invitations WHERE id=? AND team_id=?`, id, teamID)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrInvitation
	}
	return tx.Commit()
}
func (u *UserDB) TransferTeam(actor, teamID, target string) error {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	tx, err := u.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	t, err := teamAccess(ctx, tx, teamID, actor)
	if err != nil {
		return err
	}
	if t.OwnerID != actor {
		return ErrTeamOwner
	}
	if _, err = teamAccess(ctx, tx, teamID, target); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE team_members SET role='full' WHERE team_id=? AND user_id=?`, teamID, target); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE teams SET owner_id=? WHERE id=?`, target, teamID); err != nil {
		return err
	}
	return tx.Commit()
}
func (u *UserDB) DeleteTeam(actor, teamID string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	tx, err := u.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	t, err := teamAccess(ctx, tx, teamID, actor)
	if err != nil {
		return nil, err
	}
	if t.OwnerID != actor {
		return nil, ErrTeamOwner
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM sites WHERE team_id=?`, teamID)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	if err = deleteTeamData(ctx, tx, teamID); err != nil {
		return nil, err
	}
	return ids, tx.Commit()
}

func deleteTeamData(ctx context.Context, tx *sql.Tx, teamID string) error {
	for _, table := range []string{"goals", "funnels", "combined_views", "sites", "team_invitations", "team_members"} {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE team_id=?", teamID); err != nil {
			return fmt.Errorf("delete team %s: %w", table, err)
		}
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM teams WHERE id=?`, teamID)
	return err
}

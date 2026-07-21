package main

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Recheck eligibility under the same lock as deletion.
func (u *UserDB) deleteUnverifiedUser(userID string, cutoff time.Time) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	tx, err := u.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var id string
	err = tx.QueryRowContext(ctx, `SELECT id FROM users WHERE id=? AND email_verified=0 AND created_at<=?`, userID, cutoff).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var shared bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM teams t JOIN team_members m ON m.team_id=t.id WHERE t.owner_id=? AND m.user_id!=?)`, userID, userID).Scan(&shared)
	if err != nil || shared {
		return false, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM teams WHERE owner_id=?`, userID)
	if err != nil {
		return false, err
	}
	var teams []string
	for rows.Next() {
		var teamID string
		if err = rows.Scan(&teamID); err != nil {
			rows.Close()
			return false, err
		}
		teams = append(teams, teamID)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return false, err
	}
	for _, teamID := range teams {
		if err = deleteTeamData(ctx, tx, teamID); err != nil {
			return false, err
		}
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM team_members WHERE user_id=?`, userID); err != nil {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM users WHERE id=?`, userID); err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

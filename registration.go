package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

const (
	registrationTTL         = 10 * time.Minute
	registrationMaxAttempts = 5
	registrationMaxResends  = 3
	registrationCookieName  = "nanolytica_registration"
)

var errRegistrationCode = errors.New("invalid or expired registration code")
var errRegistrationExists = errors.New("email already registered")

// Pending registrations never grant dashboard access or reserve an account.
// Only a password hash and keyed code digest are stored, never plaintext secrets.
type PendingRegistration struct {
	ID           string
	Email        string
	FullName     string
	PasswordHash string
	CodeDigest   string
	Attempts     int
	Resends      int
	ExpiresAt    int64
}

func registrationDigest(id, code string) string {
	mac := hmac.New(sha256.New, sessionSecret)
	mac.Write([]byte("registration:" + id + ":" + code))
	return hex.EncodeToString(mac.Sum(nil))
}

func newRegistrationCode() (string, error) {
	value, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", value.Int64()), nil
}

func (u *UserDB) CreatePendingRegistration(email, fullName, password string) (*PendingRegistration, string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, "", err
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return nil, "", err
	}
	code, err := newRegistrationCode()
	if err != nil {
		return nil, "", err
	}
	pending := &PendingRegistration{ID: hex.EncodeToString(secret[:]), Email: email, FullName: fullName, PasswordHash: string(hash), ExpiresAt: time.Now().Add(registrationTTL).Unix()}
	pending.CodeDigest = registrationDigest(pending.ID, code)
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	tx, err := u.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, "", err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM pending_registrations WHERE expires_at <= ?", time.Now().Unix()); err != nil {
		return nil, "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO pending_registrations (id,email,full_name,password_hash,code_digest,expires_at) VALUES (?,?,?,?,?,?)`, pending.ID, email, fullName, string(hash), pending.CodeDigest, pending.ExpiresAt)
	if err != nil {
		return nil, "", err
	}
	if err := tx.Commit(); err != nil {
		return nil, "", err
	}
	return pending, code, nil
}

func (u *UserDB) GetPendingRegistration(id string) (*PendingRegistration, error) {
	if len(id) != 64 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	var p PendingRegistration
	err := u.db.QueryRowContext(ctx, `SELECT id,email,full_name,password_hash,code_digest,attempts,resends,expires_at FROM pending_registrations WHERE id = ? AND expires_at > ?`, id, time.Now().Unix()).Scan(&p.ID, &p.Email, &p.FullName, &p.PasswordHash, &p.CodeDigest, &p.Attempts, &p.Resends, &p.ExpiresAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (u *UserDB) ResendRegistrationCode(id string) (string, error) {
	code, err := newRegistrationCode()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	result, err := u.db.ExecContext(ctx, `UPDATE pending_registrations SET code_digest = ?, expires_at = ?, resends = resends + 1 WHERE id = ? AND expires_at > ? AND attempts < ? AND resends < ?`, registrationDigest(id, code), time.Now().Add(registrationTTL).Unix(), id, time.Now().Unix(), registrationMaxAttempts, registrationMaxResends)
	if err != nil {
		return "", err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return "", err
	}
	if n != 1 {
		return "", errRegistrationCode
	}
	return code, nil
}

// CompleteRegistration increments the attempt count and consumes the challenge
// in the same writer transaction that creates the verified account.
func (u *UserDB) CompleteRegistration(id, code string) (*User, error) {
	if len(id) != 64 {
		return nil, errRegistrationCode
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	tx, err := u.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE pending_registrations SET attempts = attempts + 1 WHERE id = ? AND expires_at > ? AND attempts < ?`, id, time.Now().Unix(), registrationMaxAttempts)
	if err != nil {
		return nil, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n != 1 {
		return nil, errRegistrationCode
	}
	var p PendingRegistration
	err = tx.QueryRowContext(ctx, `SELECT email,full_name,password_hash,code_digest FROM pending_registrations WHERE id = ?`, id).Scan(&p.Email, &p.FullName, &p.PasswordHash, &p.CodeDigest)
	if err != nil {
		return nil, err
	}
	if !hmac.Equal([]byte(p.CodeDigest), []byte(registrationDigest(id, code))) {
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return nil, errRegistrationCode
	}
	var exists int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM users WHERE email = ? COLLATE NOCASE", p.Email).Scan(&exists); err != nil {
		return nil, err
	}
	if exists != 0 {
		return nil, errRegistrationExists
	}
	user := &User{ID: uuid.NewString(), Email: p.Email, FullName: p.FullName, PasswordHash: p.PasswordHash, EmailVerified: true, CreatedAt: time.Now().UTC()}
	if _, err := tx.ExecContext(ctx, `INSERT INTO users (id,email,full_name,password_hash,email_verified,created_at) VALUES (?,?,?,?,1,?)`, user.ID, user.Email, user.FullName, user.PasswordHash, user.CreatedAt); err != nil {
		return nil, err
	}
	// Remove all pending challenges for the newly verified email.
	if _, err := tx.ExecContext(ctx, "DELETE FROM pending_registrations WHERE email = ? COLLATE NOCASE", p.Email); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return user, nil
}

func (u *UserDB) DeletePendingRegistration(id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
	defer cancel()
	_, err := u.db.ExecContext(ctx, "DELETE FROM pending_registrations WHERE id = ?", id)
	return err
}

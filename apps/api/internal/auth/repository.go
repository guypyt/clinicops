package auth

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// DBTX is the subset of *pgxpool.Pool and pgx.Tx used by Repository.
type DBTX interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Repository uses the caller's executor and application timestamps throughout.
// Callers supply UTC times aligned to PostgreSQL microsecond precision.
type Repository struct {
	db DBTX
}

// NewRepository binds a new repository to db. The caller owns the transaction.
func NewRepository(db DBTX) *Repository {
	return &Repository{db: db}
}

// FindCredentials looks up the supplied email verbatim, including inactive staff.
func (r *Repository) FindCredentials(ctx context.Context, email string) (credentialRecord, error) {
	const query = `SELECT id, password_hash, is_active FROM staff WHERE email = $1`
	var record credentialRecord
	err := r.db.QueryRow(ctx, query, email).Scan(&record.StaffID, &record.PasswordHash, &record.IsActive)
	if errors.Is(err, pgx.ErrNoRows) {
		return credentialRecord{}, ErrCredentialsNotFound
	}
	if err != nil {
		return credentialRecord{}, persistenceError(err)
	}
	return record, nil
}

// LockStaffForLogin requires NewRepository(tx) in an explicit READ COMMITTED
// transaction. Login and deactivation lock the same staff row before changing
// sessions and hold it through commit or rollback. Recheck the returned state
// after any wait before deciding whether to issue a session.
func (r *Repository) LockStaffForLogin(ctx context.Context, staffID int64) (lockedStaffRecord, error) {
	const query = `SELECT id, password_hash, role, is_active FROM staff WHERE id = $1 FOR UPDATE`
	var record lockedStaffRecord
	err := r.db.QueryRow(ctx, query, staffID).Scan(&record.StaffID, &record.PasswordHash, &record.Role, &record.IsActive)
	if errors.Is(err, pgx.ErrNoRows) {
		return lockedStaffRecord{}, ErrCredentialsNotFound
	}
	if err != nil {
		return lockedStaffRecord{}, persistenceError(err)
	}
	return record, nil
}

// CreateSession returns the stored expiry. For login, use the transaction
// holding the staff lock and sample createdAt after rechecking the staff row.
func (r *Repository) CreateSession(ctx context.Context, staffID int64, tokenHash [32]byte, createdAt, expiresAt time.Time) (time.Time, error) {
	const query = `INSERT INTO sessions (staff_id, token_hash, created_at, expires_at)
		VALUES ($1, $2, $3, $4) RETURNING expires_at`
	var stored time.Time
	err := r.db.QueryRow(ctx, query, staffID, tokenHash[:], createdAt, expiresAt).Scan(&stored)
	if err != nil {
		return time.Time{}, sessionInsertError(err)
	}
	return stored, nil
}

// FindValidSession reads the current role and checks expiry at the supplied instant.
func (r *Repository) FindValidSession(ctx context.Context, tokenHash [32]byte, now time.Time) (Principal, error) {
	const query = `SELECT staff.id, staff.role FROM sessions
		JOIN staff ON staff.id = sessions.staff_id
		WHERE sessions.token_hash = $1 AND sessions.revoked_at IS NULL
		AND sessions.expires_at > $2 AND staff.is_active = TRUE`
	var principal Principal
	err := r.db.QueryRow(ctx, query, tokenHash[:], now).Scan(&principal.StaffID, &principal.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return Principal{}, ErrInvalidSession
	}
	if err != nil {
		return Principal{}, persistenceError(err)
	}
	return principal, nil
}

// RevokeSession succeeds for unknown and previously revoked sessions.
func (r *Repository) RevokeSession(ctx context.Context, tokenHash [32]byte, revokedAt time.Time) error {
	const query = `UPDATE sessions SET revoked_at = $2 WHERE token_hash = $1 AND revoked_at IS NULL`
	if _, err := r.db.Exec(ctx, query, tokenHash[:], revokedAt); err != nil {
		return persistenceError(err)
	}
	return nil
}

// RevokeStaffSessions returns the number of newly revoked sessions. Deactivation
// must hold the shared staff-row lock and use the same explicit transaction for
// the staff update and this subsequent statement.
func (r *Repository) RevokeStaffSessions(ctx context.Context, staffID int64, revokedAt time.Time) (int64, error) {
	const query = `UPDATE sessions SET revoked_at = $2 WHERE staff_id = $1 AND revoked_at IS NULL`
	tag, err := r.db.Exec(ctx, query, staffID, revokedAt)
	if err != nil {
		return 0, persistenceError(err)
	}
	return tag.RowsAffected(), nil
}

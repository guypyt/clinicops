package auth

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrInvalidCredentials    = errors.New("invalid credentials")
	ErrLoginRateLimited      = errors.New("login rate limited")
	ErrHashCapacityExceeded  = errors.New("password hashing capacity exceeded")
	ErrCredentialsNotFound   = errors.New("credentials not found")
	ErrInvalidSession        = errors.New("invalid session")
	ErrSessionTokenCollision = errors.New("session token collision")
	ErrAuthUnavailable       = errors.New("authentication storage unavailable")
	ErrAuthPersistence       = errors.New("authentication persistence failed")
)

// Return only safe sentinels. Driver errors can contain credentials or SQL.
// Only recognized connection, shutdown and capacity failures imply unavailability.
// Unknown failures (including ambiguous transport errors) remain persistence errors.
func persistenceError(err error) error {
	var connectErr *pgconn.ConnectError
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	case errors.As(err, &pgErr):
		// Prefer the server's SQLSTATE even when wrapped by ConnectError.
		switch pgErr.Code {
		case "08001", "08003", "08006", "53300", "57P01", "57P02", "57P03":
			return ErrAuthUnavailable
		}
	case errors.Is(err, pgconn.ErrConnClosed), errors.As(err, &connectErr):
		return ErrAuthUnavailable
	}
	return ErrAuthPersistence
}

func sessionInsertError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "sessions_token_hash_unique" {
		return ErrSessionTokenCollision
	}
	return persistenceError(err)
}

package auth

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestRepositoryErrors(t *testing.T) {
	const sensitive = "synthetic private database detail"
	const unique = "sessions_token_hash_unique"
	for _, tc := range []struct {
		name  string
		cause error
		want  error
	}{
		{"canceled", context.Canceled, context.Canceled},
		{"deadline", context.DeadlineExceeded, context.DeadlineExceeded},
		{"closed connection", pgconn.ErrConnClosed, ErrAuthUnavailable},
		{"server shutdown", &pgconn.PgError{Code: "57P01"}, ErrAuthUnavailable},
		{"too many connections", &pgconn.PgError{Code: "53300"}, ErrAuthUnavailable},
		{"connection failure", &pgconn.PgError{Code: "08006"}, ErrAuthUnavailable},
		{"other unique", &pgconn.PgError{Code: "23505", ConstraintName: "sessions_pkey"}, ErrAuthPersistence},
		{"wrong SQLSTATE", &pgconn.PgError{Code: "23514", ConstraintName: unique}, ErrAuthPersistence},
		{"insufficient privilege", &pgconn.PgError{Code: "42501", Message: sensitive}, ErrAuthPersistence},
		{"unknown", errors.New(sensitive), ErrAuthPersistence},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wrapped := fmt.Errorf("%s: %w", sensitive, tc.cause)
			if persistenceError(wrapped) != tc.want || sessionInsertError(wrapped) != tc.want {
				t.Fatal("expected only the safe error sentinel")
			}
		})
	}
}

func TestRepositoryCollisionOnlyOnSessionInsert(t *testing.T) {
	err := fmt.Errorf("synthetic private detail: %w", &pgconn.PgError{
		Code: "23505", ConstraintName: "sessions_token_hash_unique", Detail: "synthetic digest",
	})
	if sessionInsertError(err) != ErrSessionTokenCollision || persistenceError(err) != ErrAuthPersistence {
		t.Fatal("expected a collision only for session insertion")
	}
}

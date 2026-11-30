package database_test

import (
	"context"
	"strings"
	"testing"

	"clinicops/api/internal/database"
)

func TestNewPoolInputValidation(t *testing.T) {
	const password = "unit-test-password"
	// An invalid URL escape fails during parsing, before host resolution or dialing.
	const dsn = "postgres://clinicops_app:" + password + "@127.0.0.1/%zz"
	for _, tc := range []struct {
		name string
		ctx  context.Context
		want string
	}{
		{"nil context", nil, "database context must not be nil"},
		{"invalid configuration", t.Context(), "invalid database configuration"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, err := database.NewPool(tc.ctx, dsn)
			if pool != nil {
				pool.Close()
				t.Fatal("invalid input returned a pool")
			}
			if err == nil {
				t.Fatal("expected a validation error")
			}
			if strings.Contains(err.Error(), password) || strings.Contains(err.Error(), dsn) {
				t.Fatal("validation error disclosed connection credentials")
			}
			if err.Error() != tc.want {
				t.Errorf("expected validation error %q", tc.want)
			}
		})
	}
}

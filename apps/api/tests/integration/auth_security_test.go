//go:build integration

package integration_test

import (
	"context"
	"testing"
	"time"

	"clinicops/api/internal/auth"
	"github.com/jackc/pgx/v5/pgxpool"
)

func requireStaffState(t *testing.T, db auth.DBTX, id int64, wantActive bool) time.Time {
	t.Helper()
	var active bool
	var updated time.Time
	err := db.QueryRow(operationContext(t), "SELECT is_active, updated_at FROM staff WHERE id = $1", id).Scan(&active, &updated)
	if err != nil || active != wantActive {
		t.Fatal("unexpected staff state")
	}
	return updated
}

// Both sessions are valid at authTime and throughout the lock-order tests.
func existingSessions(t *testing.T, pool *pgxpool.Pool, id int64) [][32]byte {
	t.Helper()
	repo := auth.NewRepository(pool)
	var hashes [][32]byte
	for _, created := range []time.Time{authTime.Add(-time.Minute), authTime} {
		_, hash, err := auth.GenerateSessionToken()
		if err != nil {
			t.Fatal("could not generate fixture credential")
		}
		if _, err := repo.CreateSession(operationContext(t), id, hash, created, created.Add(8*time.Hour)); err != nil {
			t.Fatal("could not create existing session")
		}
		hashes = append(hashes, hash)
	}
	return hashes
}

func TestAuthDeactivationRollback(t *testing.T) {
	pool := servicePool(t)
	id, _ := authStaff(t, pool, true)
	repo := auth.NewRepository(pool)
	existing := existingSessions(t, pool, id)
	prior := insertSession(t, repo, id, "already-revoked")
	if err := repo.RevokeSession(operationContext(t), prior, authTime); err != nil {
		t.Fatal("could not prepare prior revocation")
	}
	original := requireStaffState(t, pool, id, true)
	tx := authTx(t, pool)
	ctx := operationContext(t)
	if row, err := auth.NewRepository(tx).LockStaffForLogin(ctx, id); err != nil || !row.IsActive {
		t.Fatal("failed to lock active staff")
	}
	// Only the newer outstanding session violates sessions_revoked_not_before_created.
	// The fixture checks UPDATE ... RETURNING before calling the real bulk UPDATE.
	n, err := deactivateFixture(ctx, tx, id, authTime.Add(-time.Microsecond))
	if err != auth.ErrAuthPersistence || n != 0 || tx.Conn().PgConn().TxStatus() != 'E' {
		t.Fatal("expected a failed PostgreSQL transaction at bulk revocation")
	}
	cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := tx.Rollback(cleanup); err != nil {
		t.Fatal("failed deactivation did not roll back")
	}
	if !requireStaffState(t, pool, id, true).Equal(original) {
		t.Fatal("failed deactivation changed staff update time")
	}
	requireSessionCount(t, pool, id, 3)
	requireRevocation(t, pool, prior, authTime)
	for _, hash := range existing {
		requireRevocation(t, pool, hash, time.Time{})
		p, err := repo.FindValidSession(operationContext(t), hash, authTime)
		if err != nil || p != (auth.Principal{StaffID: id, Role: "staff"}) {
			t.Fatal("outstanding session lost after rollback")
		}
	}
}

// Login and validation go through the real API. Only the Staff Management
// commands are fixtures. A status-only toggle is covered separately.
func TestAuthApplicationAtomicDeactivation(t *testing.T) {
	pool := servicePool(t)
	id, email := serviceStaff(t, pool, true)
	otherID, otherEmail := serviceStaff(t, pool, true)
	a := runAuthApplication(t, false)
	first, h1, _ := a.login(t, pool, id, email, "", 1)
	second, h2, _ := a.login(t, pool, id, email, first, 2)
	if first == second || h1 == h2 {
		t.Fatal("login reused a presented session")
	}
	a.request(t, "POST", "/auth/logout", a.origin, "", first+"; "+second, 400, `{"error":"invalid request"}`)
	requireRevocation(t, pool, h1, time.Time{})
	requireRevocation(t, pool, h2, time.Time{})
	prior, priorHash, _ := a.login(t, pool, id, email, "", 3)
	a.request(t, "POST", "/auth/logout", a.origin, "", prior, 204, "")
	var priorAt time.Time
	if err := pool.QueryRow(operationContext(t), "SELECT revoked_at FROM sessions WHERE token_hash=$1", priorHash[:]).Scan(&priorAt); err != nil {
		t.Fatal("prior logout was not persisted")
	}
	expired := insertSession(t, auth.NewRepository(pool), id, "expired")
	other, otherHash, _ := a.login(t, pool, otherID, otherEmail, "", 1)
	a.me(t, first, 200, identityJSON(id, "staff"))
	a.me(t, second, 200, identityJSON(id, "staff"))
	a.me(t, other, 200, identityJSON(otherID, "staff"))

	tx := authTx(t, pool)
	ctx := operationContext(t)
	if row, err := auth.NewRepository(tx).LockStaffForLogin(ctx, id); err != nil || !row.IsActive {
		t.Fatal("failed to lock active staff")
	}
	at := priorAt.Add(time.Microsecond)
	if n, err := deactivateFixture(ctx, tx, id, at); err != nil || n != 3 {
		t.Fatal("expected exactly three outstanding sessions revoked")
	}
	// A separate connection must still see the complete pre-commit state.
	requireStaffState(t, tx, id, false)
	requireStaffState(t, pool, id, true)
	outstanding := [][32]byte{h1, h2, expired}
	for _, hash := range outstanding {
		requireRevocation(t, tx, hash, at)
		requireRevocation(t, pool, hash, time.Time{})
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal("deactivation commit failed")
	}
	requireStaffState(t, pool, id, false)
	a.me(t, first, 401, invalidSessionBody)
	a.request(t, "POST", "/auth/login", a.origin, loginJSON(email, servicePassword), "", 401, `{"error":"invalid credentials"}`)
	requireSessionCount(t, pool, id, 4)
	for _, hash := range outstanding {
		requireRevocation(t, pool, hash, at)
	}
	requireRevocation(t, pool, priorHash, priorAt)
	requireRevocation(t, pool, otherHash, time.Time{})
	a.me(t, other, 200, identityJSON(otherID, "staff"))

	if _, err := pool.Exec(operationContext(t), "UPDATE staff SET is_active=true, updated_at=$2 WHERE id=$1", id, at.Add(time.Microsecond)); err != nil {
		t.Fatal("fixture reactivation failed")
	}
	requireStaffState(t, pool, id, true)
	for _, cookie := range []string{first, second, prior} {
		a.me(t, cookie, 401, invalidSessionBody)
	}
	fresh, _, _ := a.login(t, pool, id, email, first, 5)
	a.me(t, fresh, 200, identityJSON(id, "staff"))
	for _, hash := range outstanding {
		requireRevocation(t, pool, hash, at)
	}
	requireRevocation(t, pool, priorHash, priorAt)
	a.shutdown(t)
}

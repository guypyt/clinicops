//go:build integration

package integration_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"clinicops/api/internal/auth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var authTime = time.Date(2020, 4, 5, 6, 7, 8, 123456000, time.UTC)

func authStaff(t *testing.T, pool *pgxpool.Pool, active bool) (int64, string) {
	t.Helper()
	email := strings.ToLower(rand.Text()) + "@example.invalid"
	var id int64
	err := pool.QueryRow(operationContext(t), `INSERT INTO staff (email, full_name, password_hash, role, is_active)
		VALUES ($1, 'Synthetic Staff', 'fixture-hash', 'staff', $2) RETURNING id`, email, active).Scan(&id)
	if err != nil {
		t.Fatal("could not insert synthetic staff as runtime role")
	}
	return id, email
}

func authTx(t *testing.T, pool *pgxpool.Pool) pgx.Tx {
	t.Helper()
	tx, err := pool.BeginTx(operationContext(t), pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		t.Fatal("could not start transaction")
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			t.Error("transaction cleanup failed")
		}
	})
	return tx
}

func insertSession(t *testing.T, repo *auth.Repository, id int64, label string) [32]byte {
	t.Helper()
	hash := sha256.Sum256([]byte(fmt.Sprintf("fixture-%d-%s", id, label)))
	expiry := authTime.Add(17 * time.Minute)
	stored, err := repo.CreateSession(operationContext(t), id, hash, authTime, expiry)
	if err != nil || !stored.Equal(expiry) {
		t.Fatal("failed to insert session with explicit expiry")
	}
	return hash
}

func requireRevocation(t *testing.T, db auth.DBTX, hash [32]byte, want time.Time) {
	t.Helper()
	var got *time.Time
	err := db.QueryRow(operationContext(t), "SELECT revoked_at FROM sessions WHERE token_hash = $1", hash[:]).Scan(&got)
	if err != nil || (got == nil) != want.IsZero() || (got != nil && !got.Equal(want)) {
		t.Fatal("unexpected stored revocation timestamp")
	}
}

func requireInvalidSession(t *testing.T, repo *auth.Repository, hash [32]byte, now time.Time) {
	t.Helper()
	p, err := repo.FindValidSession(operationContext(t), hash, now)
	if err != auth.ErrInvalidSession || p != (auth.Principal{}) {
		t.Fatal("expected invalid session with empty principal")
	}
}

func TestAuthRepositoryCredentials(t *testing.T) {
	pool := runtimePool(t)
	repo := auth.NewRepository(pool)
	ctx := operationContext(t)
	var role, db string
	if err := pool.QueryRow(ctx, "SELECT current_user, current_database()").Scan(&role, &db); err != nil || role != "clinicops_app" || db != suite.name {
		t.Fatal("unexpected runtime identity or database")
	}
	tx := authTx(t, pool)
	locked := auth.NewRepository(tx)
	for _, active := range []bool{true, false} {
		id, email := authStaff(t, pool, active)
		got, err := repo.FindCredentials(ctx, email)
		if err != nil || got.StaffID != id || got.PasswordHash != "fixture-hash" || got.IsActive != active {
			t.Fatal("unexpected credential record")
		}
		row, err := locked.LockStaffForLogin(ctx, id)
		if err != nil || row.StaffID != id || row.Role != "staff" || row.PasswordHash != "fixture-hash" || row.IsActive != active {
			t.Fatal("unexpected locked staff record")
		}
		for _, missing := range []string{"missing@example.invalid", strings.ToUpper(email), " " + email, "' OR TRUE --"} {
			if _, err := repo.FindCredentials(ctx, missing); err != auth.ErrCredentialsNotFound {
				t.Fatal("expected exact parameterized lookup to miss")
			}
		}
	}
	if _, err := locked.LockStaffForLogin(ctx, -1); err != auth.ErrCredentialsNotFound {
		t.Fatal("expected missing staff lock to report missing credentials")
	}
}

func TestAuthRepositoryCreateSession(t *testing.T) {
	pool := runtimePool(t)
	repo := auth.NewRepository(pool)
	ctx := operationContext(t)
	id, _ := authStaff(t, pool, true)
	hash := sha256.Sum256([]byte(fmt.Sprintf("binary-%d", id)))
	expiry := authTime.Add(31*time.Minute + time.Microsecond)
	returned, err := repo.CreateSession(ctx, id, hash, authTime, expiry)
	if err != nil {
		t.Fatal("session creation failed")
	}
	var persisted []byte
	var created, expires time.Time
	err = pool.QueryRow(ctx, `SELECT token_hash, created_at, expires_at FROM sessions WHERE staff_id = $1`, id).
		Scan(&persisted, &created, &expires)
	if err != nil || !bytes.Equal(persisted, hash[:]) || !created.Equal(authTime) || !expires.Equal(expiry) || !returned.Equal(expires) {
		t.Fatal("stored binary digest or explicit timestamps differ")
	}
	for _, tc := range []struct {
		name    string
		staffID int64
		hash    [32]byte
		expiry  time.Time
		want    error
	}{
		{"duplicate digest", id, hash, expiry, auth.ErrSessionTokenCollision},
		{"foreign key", -1, [32]byte{}, expiry, auth.ErrAuthPersistence},
		{"invalid expiry", id, [32]byte{}, authTime, auth.ErrAuthPersistence},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := repo.CreateSession(operationContext(t), tc.staffID, tc.hash, authTime, tc.expiry)
			if err != tc.want || !got.IsZero() {
				t.Fatal("unexpected insert error or expiry")
			}
		})
	}
}

func TestAuthRepositoryFindValidSession(t *testing.T) {
	pool := runtimePool(t)
	repo := auth.NewRepository(pool)
	ctx := operationContext(t)
	id, _ := authStaff(t, pool, true)
	hash := insertSession(t, repo, id, "active")
	expiry := authTime.Add(17 * time.Minute)
	checkRole := func(want string) {
		t.Helper()
		got, err := repo.FindValidSession(ctx, hash, expiry.Add(-time.Microsecond))
		if err != nil || got != (auth.Principal{StaffID: id, Role: want}) {
			t.Fatal("expected current principal one microsecond before expiry")
		}
	}
	checkRole("staff")
	if _, err := pool.Exec(ctx, "UPDATE staff SET role = 'admin' WHERE id = $1", id); err != nil {
		t.Fatal("role change failed")
	}
	checkRole("admin")
	requireInvalidSession(t, repo, hash, expiry)
	requireInvalidSession(t, repo, hash, expiry.Add(time.Microsecond))
	requireInvalidSession(t, repo, [32]byte{}, authTime)
	inactive, _ := authStaff(t, pool, false)
	requireInvalidSession(t, repo, insertSession(t, repo, inactive, "inactive"), authTime)
	if err := repo.RevokeSession(ctx, hash, authTime); err != nil {
		t.Fatal("revocation failed")
	}
	requireInvalidSession(t, repo, hash, authTime)
}

func TestAuthRepositoryRevocation(t *testing.T) {
	pool := runtimePool(t)
	repo := auth.NewRepository(pool)
	ctx := operationContext(t)
	id, _ := authStaff(t, pool, true)
	otherID, _ := authStaff(t, pool, true)
	first := insertSession(t, repo, id, "first")
	second := insertSession(t, repo, id, "second")
	third := insertSession(t, repo, id, "third")
	other := insertSession(t, repo, otherID, "other")
	later := authTime.Add(time.Hour)
	if err := repo.RevokeSession(ctx, first, authTime); err != nil {
		t.Fatal("initial revocation failed")
	}
	requireRevocation(t, pool, first, authTime)
	if err := repo.RevokeSession(ctx, first, later); err != nil {
		t.Fatal("repeated revocation failed")
	}
	if err := repo.RevokeSession(ctx, [32]byte{}, later); err != nil {
		t.Fatal("unknown digest should be a successful no-op")
	}
	requireRevocation(t, pool, first, authTime)
	requireRevocation(t, pool, second, time.Time{})
	for _, want := range []int64{2, 0} {
		count, err := repo.RevokeStaffSessions(ctx, id, later)
		if err != nil || count != want {
			t.Fatalf("unexpected bulk revocation result, want %d changed rows", want)
		}
	}
	requireRevocation(t, pool, first, authTime)
	requireRevocation(t, pool, second, later)
	requireRevocation(t, pool, third, later)
	requireRevocation(t, pool, other, time.Time{})
}

func TestAuthRepositoryTransactions(t *testing.T) {
	pool := runtimePool(t)
	shared := auth.NewRepository(pool)
	id, _ := authStaff(t, pool, true)
	ctx := operationContext(t)
	tx := authTx(t, pool)
	scoped := auth.NewRepository(tx)
	hash := insertSession(t, scoped, id, "commit")
	requireInvalidSession(t, shared, hash, authTime)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal("commit failed")
	}
	if got, err := shared.FindValidSession(ctx, hash, authTime); err != nil || got.StaffID != id {
		t.Fatal("committed session missing through original repository")
	}

	tx = authTx(t, pool)
	scoped = auth.NewRepository(tx)
	rolledBack := insertSession(t, scoped, id, "rollback")
	if err := scoped.RevokeSession(ctx, hash, authTime); err != nil {
		t.Fatal("transactional revocation failed")
	}
	requireRevocation(t, tx, hash, authTime)
	requireRevocation(t, pool, hash, time.Time{})
	requireRevocation(t, tx, rolledBack, time.Time{})
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal("rollback failed")
	}
	requireRevocation(t, pool, hash, time.Time{})
	var exists bool
	err := pool.QueryRow(ctx, "SELECT EXISTS (SELECT FROM sessions WHERE token_hash = $1)", rolledBack[:]).Scan(&exists)
	if err != nil || exists {
		t.Fatal("expected rolled-back insert to leave no row")
	}
}

func TestAuthRepositoryErrors(t *testing.T) {
	pool := runtimePool(t)
	repo := auth.NewRepository(pool)
	id, _ := authStaff(t, pool, true)
	hash := insertSession(t, repo, id, "errors")
	ctx := operationContext(t)
	early := authTime.Add(-time.Microsecond)
	if err := repo.RevokeSession(ctx, hash, early); err != auth.ErrAuthPersistence {
		t.Fatal("expected revocation check violation to be a persistence error")
	}
	if count, err := repo.RevokeStaffSessions(ctx, id, early); err != auth.ErrAuthPersistence || count != 0 {
		t.Fatal("expected bulk check violation to be a persistence error")
	}
	requireRevocation(t, pool, hash, time.Time{})

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, stop := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer stop()
	for _, done := range []context.Context{canceled, expired} {
		if _, err := repo.FindValidSession(done, hash, authTime); !errors.Is(err, done.Err()) {
			t.Fatal("lost context error on session lookup")
		}
		if _, err := repo.FindCredentials(done, "missing@example.invalid"); !errors.Is(err, done.Err()) {
			t.Fatal("lost context error on credential lookup")
		}
	}

	// An aborted transaction produces a real PostgreSQL 25P02 on each lookup.
	tx := authTx(t, pool)
	if _, err := tx.Exec(ctx, "SELECT 1/0"); err == nil {
		t.Fatal("failed to abort test transaction")
	}
	broken := auth.NewRepository(tx)
	if _, err := broken.FindValidSession(ctx, hash, authTime); err != auth.ErrAuthPersistence {
		t.Fatal("unexpected database error misclassified as a session outcome")
	}
	if _, err := broken.LockStaffForLogin(ctx, id); err != auth.ErrAuthPersistence {
		t.Fatal("unexpected database error misclassified as a credential outcome")
	}

	// Fail only this dedicated pool's connection attempts, leaving the suite running.
	cfg := pool.Config()
	cfg.ConnConfig.DialFunc = func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("synthetic private connection failure")
	}
	unavailable, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal("could not construct unavailable pool")
	}
	t.Cleanup(unavailable.Close)
	if _, err := auth.NewRepository(unavailable).FindValidSession(ctx, hash, authTime); err != auth.ErrAuthUnavailable {
		t.Fatal("connection failure misclassified")
	}
}

// Observe the actual blocking edge from a third connection. The waiter alone
// owns its transaction until its query returns, including on test failure.
func waitForStaffLock(t *testing.T, pool *pgxpool.Pool, holder, waiter pgx.Tx, id int64, wantActive bool, beforeCommit func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	holderPID, waiterPID := holder.Conn().PgConn().PID(), waiter.Conn().PgConn().PID()
	done := make(chan struct{})
	var matched bool
	go func() {
		defer close(done)
		row, err := auth.NewRepository(waiter).LockStaffForLogin(ctx, id)
		matched = err == nil && row.StaffID == id && row.IsActive == wantActive &&
			row.Role == "staff" && row.PasswordHash == "fixture-hash"
	}()
	defer func() {
		cancel()
		<-done
	}()

	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		var blocked bool
		err := pool.QueryRow(ctx, "SELECT $1::int = ANY(pg_blocking_pids($2::int))", holderPID, waiterPID).Scan(&blocked)
		if err != nil {
			t.Fatal("could not inspect PostgreSQL blockers")
		}
		if blocked {
			t.Logf("pg_blocking_pids confirmed waiter %d blocked by holder %d", waiterPID, holderPID)
			break
		}
		select {
		case <-done:
			t.Fatal("waiter finished before holder committed")
		case <-ctx.Done():
			t.Fatal("expected blocking relationship not observed")
		case <-tick.C:
		}
	}
	beforeCommit()
	if err := holder.Commit(ctx); err != nil {
		t.Fatal("holder commit failed")
	}
	<-done
	if !matched {
		t.Fatal("waiting lock did not return the latest committed staff record")
	}
	t.Logf("waiter acquired staff lock with is_active=%t", wantActive)
}

func TestAuthRepositoryStaffLockProtocol(t *testing.T) {
	for _, tc := range []struct {
		name       string
		loginFirst bool
	}{
		{"login first", true},
		{"deactivation first", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := runtimePool(t)
			id, email := authStaff(t, pool, true)
			shared := auth.NewRepository(pool)
			original := insertSession(t, shared, id, "existing")
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			holder, waiter := authTx(t, pool), authTx(t, pool)
			first := auth.NewRepository(holder)
			if row, err := first.LockStaffForLogin(ctx, id); err != nil || row.StaffID != id || !row.IsActive {
				t.Fatal("first transaction failed to lock active staff")
			}
			revokedAt := authTime.Add(time.Minute)
			deactivate := func(tx pgx.Tx, wantCount int64) {
				t.Helper()
				if _, err := tx.Exec(ctx, "UPDATE staff SET is_active = false, updated_at = $2 WHERE id = $1", id, revokedAt); err != nil {
					t.Fatal("test staff update failed")
				}
				count, err := auth.NewRepository(tx).RevokeStaffSessions(ctx, id, revokedAt)
				if err != nil || count != wantCount {
					t.Fatalf("expected %d newly revoked sessions", wantCount)
				}
			}
			var issued [32]byte
			waitForStaffLock(t, pool, holder, waiter, id, tc.loginFirst, func() {
				if tc.loginFirst {
					issued = insertSession(t, first, id, "just-issued")
				} else {
					deactivate(holder, 1)
				}
			})
			if tc.loginFirst {
				requireRevocation(t, pool, issued, time.Time{})
				deactivate(waiter, 2)
			}
			if err := waiter.Commit(ctx); err != nil {
				t.Fatal("waiter commit failed")
			}
			row, err := shared.FindCredentials(ctx, email)
			if err != nil || row.StaffID != id || row.IsActive {
				t.Fatal("staff deactivation was not persisted")
			}
			requireRevocation(t, pool, original, revokedAt)
			if tc.loginFirst {
				requireRevocation(t, pool, issued, revokedAt)
			}
			var total, unrevoked int
			err = pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE revoked_at IS NULL)
				FROM sessions WHERE staff_id = $1`, id).Scan(&total, &unrevoked)
			want := 1
			if tc.loginFirst {
				want = 2
			}
			if err != nil || total != want || unrevoked != 0 {
				t.Fatal("unexpected committed session state")
			}
			t.Logf("committed inactive staff with %d sessions, %d unrevoked", total, unrevoked)
		})
	}
}

//go:build integration

package integration_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/cryptotest"
	"time"

	"clinicops/api/internal/auth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const servicePassword = " Synthetic service password\t"

func integrationGate(t *testing.T) *auth.HashGate {
	t.Helper()
	gate, err := auth.NewHashGate(4)
	if err != nil {
		t.Fatal("could not create hash gate")
	}
	return gate
}

func servicePool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := runtimePool(t)
	t.Cleanup(func() {
		if n := pool.Stat().AcquiredConns(); n != 0 {
			t.Errorf("%d connections still acquired", n)
		}
	})
	return pool
}

func serviceStaff(t *testing.T, pool *pgxpool.Pool, active bool) (int64, string) {
	t.Helper()
	id, email := authStaff(t, pool, active)
	hash, err := auth.HashPassword(servicePassword)
	if err != nil {
		t.Fatal("could not hash fixture password")
	}
	if _, err := pool.Exec(operationContext(t), "UPDATE staff SET password_hash = $2 WHERE id = $1", id, hash); err != nil {
		t.Fatal("could not prepare service fixture")
	}
	return id, email
}

func requireSessionCount(t *testing.T, pool *pgxpool.Pool, id int64, want int) {
	t.Helper()
	var count int
	if err := pool.QueryRow(operationContext(t), "SELECT count(*) FROM sessions WHERE staff_id = $1", id).Scan(&count); err != nil || count != want {
		t.Fatalf("expected %d sessions for fixture staff", want)
	}
}

func checkIssuedSession(t *testing.T, pool *pgxpool.Pool, result auth.LoginResult, id int64, createdAt time.Time) [32]byte {
	t.Helper()
	hash, err := auth.HashSessionToken(result.Token)
	if err != nil || result.Principal.StaffID != id {
		t.Fatal("invalid login result")
	}
	requireSessionCount(t, pool, id, 1)
	var stored []byte
	var created, expires time.Time
	err = pool.QueryRow(operationContext(t), `SELECT token_hash, created_at, expires_at FROM sessions
		WHERE staff_id = $1 AND revoked_at IS NULL AND ip_address IS NULL AND user_agent IS NULL`, id).
		Scan(&stored, &created, &expires)
	if err != nil || !bytes.Equal(stored, hash[:]) || !created.Equal(createdAt) ||
		!expires.Equal(createdAt.Add(8*time.Hour)) || !expires.Equal(result.ExpiresAt) {
		t.Fatal("unexpected committed digest or session lifetime")
	}
	return hash
}

func TestAuthServiceLifecycle(t *testing.T) {
	pool := servicePool(t)
	id, email := serviceStaff(t, pool, true)
	now := authTime.Add(999 * time.Nanosecond)
	s := auth.NewService(pool, integrationGate(t), auth.NewLoginRateLimiter(), func() time.Time { return now })
	ctx := operationContext(t)
	result, err := s.Login(ctx, " "+strings.ToUpper(email)+" ", servicePassword)
	if err != nil || result.Principal.Role != "staff" {
		t.Fatal("real login failed")
	}
	hash := checkIssuedSession(t, pool, result, id, authTime)
	checkRole := func(want string) {
		t.Helper()
		p, err := s.ValidateSession(ctx, result.Token)
		if err != nil || p != (auth.Principal{StaffID: id, Role: want}) {
			t.Fatal("validation did not reflect current principal")
		}
	}
	checkRole("staff")
	if _, err := pool.Exec(ctx, "UPDATE staff SET role = 'admin' WHERE id = $1", id); err != nil {
		t.Fatal("fixture role change failed")
	}
	now = result.ExpiresAt.Add(-time.Microsecond)
	checkRole("admin")
	for _, at := range []time.Time{result.ExpiresAt, result.ExpiresAt.Add(time.Microsecond)} {
		now = at
		if _, err := s.ValidateSession(ctx, result.Token); err != auth.ErrInvalidSession {
			t.Fatal("expired session accepted")
		}
	}
	if err := s.Logout(ctx, result.Token); err != nil {
		t.Fatal("expired session logout failed")
	}
	requireRevocation(t, pool, hash, now)

	// A separate session isolates revocation from expiration.
	now = authTime
	second, err := s.Login(ctx, email, servicePassword)
	if err != nil {
		t.Fatal("second login failed")
	}
	secondHash, err := auth.HashSessionToken(second.Token)
	if err != nil || secondHash == hash {
		t.Fatal("expected a fresh token")
	}
	now = authTime.Add(-time.Microsecond)
	if err := s.Logout(ctx, second.Token); err != auth.ErrAuthPersistence {
		t.Fatal("clock rollback should surface the revocation constraint failure")
	}
	requireRevocation(t, pool, secondHash, time.Time{})
	revoked := authTime.Add(time.Minute)
	now = revoked.Add(999 * time.Nanosecond)
	if err := s.Logout(ctx, second.Token); err != nil {
		t.Fatal("logout failed")
	}
	now = now.Add(time.Minute)
	if err := s.Logout(ctx, second.Token); err != nil {
		t.Fatal("repeated logout failed")
	}
	requireRevocation(t, pool, secondHash, revoked)
	if _, err := s.ValidateSession(ctx, second.Token); err != auth.ErrInvalidSession {
		t.Fatal("revoked session accepted")
	}
	unknown, _, err := auth.GenerateSessionToken()
	if err != nil || s.Logout(ctx, unknown) != nil {
		t.Fatal("unknown canonical token logout failed")
	}
	if _, err := s.ValidateSession(ctx, unknown); err != auth.ErrInvalidSession {
		t.Fatal("unknown session accepted")
	}
}

func TestAuthServiceRejections(t *testing.T) {
	pool := servicePool(t)
	id, email := serviceStaff(t, pool, true)
	inactive, disabled := serviceStaff(t, pool, false)
	s := auth.NewService(pool, integrationGate(t), auth.NewLoginRateLimiter(), nil)
	for _, tc := range []struct{ email, password string }{
		{email, "wrong"}, {disabled, servicePassword}, {"absent@example.invalid", servicePassword},
	} {
		result, err := s.Login(operationContext(t), tc.email, tc.password)
		if err != auth.ErrInvalidCredentials || result != (auth.LoginResult{}) {
			t.Fatal("expected generic credential rejection")
		}
	}
	requireSessionCount(t, pool, id, 0)
	requireSessionCount(t, pool, inactive, 0)

	cfg := pool.Config()
	cfg.ConnConfig.DialFunc = func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("controlled connection failure")
	}
	unavailable, err := pgxpool.NewWithConfig(operationContext(t), cfg)
	if err != nil {
		t.Fatal("could not prepare isolated unavailable pool")
	}
	t.Cleanup(unavailable.Close)
	s = auth.NewService(unavailable, integrationGate(t), auth.NewLoginRateLimiter(), nil)
	result, err := s.Login(operationContext(t), email, servicePassword)
	if err != auth.ErrAuthUnavailable || result != (auth.LoginResult{}) {
		t.Fatal("infrastructure failure misclassified")
	}
}

func TestAuthServiceTokenCollision(t *testing.T) {
	pool := servicePool(t)
	id, email := serviceStaff(t, pool, true)
	s := auth.NewService(pool, integrationGate(t), auth.NewLoginRateLimiter(), nil)
	// This sequential test resets Go's test-only random stream after pool
	// setup. Both logins exercise the real token generator and unique index.
	cryptotest.SetGlobalRandom(t, uint64(id))
	first, err := s.Login(operationContext(t), email, servicePassword)
	if err != nil {
		t.Fatal("initial login failed")
	}
	cryptotest.SetGlobalRandom(t, uint64(id))
	result, err := s.Login(operationContext(t), email, servicePassword)
	if err != auth.ErrSessionTokenCollision || result != (auth.LoginResult{}) {
		t.Fatal("collision must fail closed without retry")
	}
	requireSessionCount(t, pool, id, 1)
	if _, err := s.ValidateSession(operationContext(t), first.Token); err != nil {
		t.Fatal("collision affected original session")
	}
}

// Use pgx's transaction options to force a real server rollback at Commit.
type rollbackPool struct{ *pgxpool.Pool }

func (p rollbackPool) BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error) {
	opts.CommitQuery = "ROLLBACK"
	return p.Pool.BeginTx(ctx, opts)
}

func TestAuthServiceRollback(t *testing.T) {
	pool := servicePool(t)
	id, email := serviceStaff(t, pool, true)
	s := auth.NewService(rollbackPool{pool}, integrationGate(t), auth.NewLoginRateLimiter(), nil)
	result, err := s.Login(operationContext(t), email, servicePassword)
	if err != auth.ErrAuthPersistence || result != (auth.LoginResult{}) {
		t.Fatal("commit-confirmed rollback returned unexpected login outcome")
	}
	requireSessionCount(t, pool, id, 0)
}

// Report the actual PostgreSQL transaction PID without intercepting SQL.
type loginPool struct {
	*pgxpool.Pool
	started chan uint32
}

func (p loginPool) BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error) {
	tx, err := p.Pool.BeginTx(ctx, opts)
	if err == nil {
		p.started <- tx.Conn().PgConn().PID()
	}
	return tx, err
}

type loginOutcome struct {
	result auth.LoginResult
	err    error
}

func startLogin(t *testing.T, ctx context.Context, pool *pgxpool.Pool, email string, now func() time.Time) (uint32, <-chan loginOutcome) {
	t.Helper()
	db := loginPool{Pool: pool, started: make(chan uint32, 1)}
	service := auth.NewService(db, integrationGate(t), auth.NewLoginRateLimiter(), now)
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan loginOutcome, 1)
	var wg sync.WaitGroup
	wg.Go(func() {
		result, err := service.Login(ctx, email, servicePassword)
		done <- loginOutcome{result, err}
	})
	t.Cleanup(func() {
		cancel()
		wg.Wait()
	})
	select {
	case pid := <-db.started:
		return pid, done
	case <-done:
		t.Fatal("login returned before transaction synchronization")
	case <-ctx.Done():
		t.Fatal("login did not begin before deadline")
	}
	return 0, nil
}

func observeBlocker(t *testing.T, ctx context.Context, pool *pgxpool.Pool, holder, waiter uint32) {
	t.Helper()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		var blocked bool
		err := pool.QueryRow(ctx, "SELECT $1::int = ANY(pg_blocking_pids($2::int))", holder, waiter).Scan(&blocked)
		if err != nil {
			t.Fatal("failed to observe staff lock")
		}
		if blocked {
			t.Logf("pg_blocking_pids: waiter %d blocked by holder %d", waiter, holder)
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("expected blocker not observed")
		case <-tick.C:
		}
	}
}

// Test-only stand-in for the future Staff command. The caller owns the
// transaction and must already hold the staff lock through commit or rollback.
func deactivateFixture(ctx context.Context, tx pgx.Tx, id int64, at time.Time) (int64, error) {
	var active bool
	if err := tx.QueryRow(ctx, "UPDATE staff SET is_active = false, updated_at = $2 WHERE id = $1 RETURNING is_active", id, at).Scan(&active); err != nil {
		return 0, err
	}
	if active {
		return 0, errors.New("fixture did not deactivate staff")
	}
	return auth.NewRepository(tx).RevokeStaffSessions(ctx, id, at)
}

func TestAuthServiceConcurrency(t *testing.T) {
	for _, scenario := range []string{"deactivation first", "changed password", "clock advances"} {
		t.Run(scenario, func(t *testing.T) {
			pool := servicePool(t)
			id, email := serviceStaff(t, pool, true)
			var existing [][32]byte
			if scenario == "deactivation first" {
				existing = existingSessions(t, pool, id)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			holder := authTx(t, pool)
			if _, err := auth.NewRepository(holder).LockStaffForLogin(ctx, id); err != nil {
				t.Fatal("could not acquire fixture staff lock")
			}

			var calls atomic.Int32
			var clock atomic.Int64
			clock.Store(authTime.UnixMicro())
			pid, done := startLogin(t, ctx, pool, email, func() time.Time {
				calls.Add(1)
				return time.UnixMicro(clock.Load())
			})
			observeBlocker(t, ctx, pool, holder.Conn().PgConn().PID(), pid)
			if calls.Load() != 0 {
				t.Fatal("business clock sampled before lock acquisition")
			}
			after := authTime.Add(37 * time.Minute)
			clock.Store(after.UnixMicro())
			switch scenario {
			case "deactivation first":
				if n, err := deactivateFixture(ctx, holder, id, after); err != nil || n != int64(len(existing)) {
					t.Fatal("deactivation fixture failed")
				}
			case "changed password":
				if _, err := holder.Exec(ctx, "UPDATE staff SET password_hash = $2 WHERE id = $1", id, "changed-fixture-hash"); err != nil {
					t.Fatal("could not change fixture password hash")
				}
			case "clock advances":
				if _, err := holder.Exec(ctx, "UPDATE staff SET role = 'admin' WHERE id = $1", id); err != nil {
					t.Fatal("could not update fixture role")
				}
			}
			if err := holder.Commit(ctx); err != nil {
				t.Fatal("fixture commit failed")
			}
			out := <-done
			if scenario == "clock advances" {
				if out.err != nil || out.result.Principal.Role != "admin" || calls.Load() != 1 {
					t.Fatal("expected fresh role and one clock sample")
				}
				checkIssuedSession(t, pool, out.result, id, after)
				t.Log("persisted creation at post-lock +37m, expiry +8h, current admin role")
				return
			}
			if out.err != auth.ErrInvalidCredentials || out.result != (auth.LoginResult{}) || calls.Load() != 0 {
				t.Fatal("failed to reject changed staff before sampling clock")
			}
			requireSessionCount(t, pool, id, len(existing))
			if scenario == "deactivation first" {
				requireStaffState(t, pool, id, false)
				for _, hash := range existing {
					requireRevocation(t, pool, hash, after)
				}
			}
			t.Logf("login rejected before clock sampling, no new session, %d preexisting revoked", len(existing))
		})
	}
	t.Run("login locks first with earlier deactivation transaction", testLoginLocksFirst)
}

func testLoginLocksFirst(t *testing.T) {
	pool := servicePool(t)
	id, email := serviceStaff(t, pool, true)
	existing := existingSessions(t, pool, id)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	// The deactivation transaction starts first at logical time authTime.
	// It deliberately delays taking the row lock until login has acquired it.
	tx := authTx(t, pool)
	waiter := tx.Conn().PgConn().PID()
	created := authTime.Add(time.Minute)
	sampling := make(chan struct{})
	resume := make(chan struct{})
	pid, login := startLogin(t, ctx, pool, email, func() time.Time {
		close(sampling)
		select {
		case <-resume:
		case <-ctx.Done():
		}
		return created
	})
	select {
	case <-sampling:
	case <-ctx.Done():
		t.Fatal("login did not reach post-lock clock sample")
	}

	// The fixture owns tx exclusively until its result is published. Advance
	// the application clock only once PostgreSQL confirms the lock wait.
	var clock atomic.Int64
	clock.Store(authTime.UnixMicro())
	var wg sync.WaitGroup
	defer func() {
		cancel()
		wg.Wait()
	}()
	var revoked time.Time
	var count int64
	var deactivationErr error
	wg.Go(func() {
		if _, err := auth.NewRepository(tx).LockStaffForLogin(ctx, id); err != nil {
			deactivationErr = err
			return
		}
		revoked = time.UnixMicro(clock.Load()).UTC()
		count, deactivationErr = deactivateFixture(ctx, tx, id, revoked)
		if deactivationErr == nil {
			deactivationErr = tx.Commit(ctx)
		}
	})
	observeBlocker(t, ctx, pool, pid, waiter)
	clock.Store(created.Add(time.Microsecond).UnixMicro())
	close(resume)
	out := <-login
	wg.Wait()
	if out.err != nil || out.result.Principal.StaffID != id || deactivationErr != nil || count != int64(len(existing)+1) || !revoked.Equal(created.Add(time.Microsecond)) {
		t.Fatal("expected issuance followed by revocation of all sessions")
	}
	hash, err := auth.HashSessionToken(out.result.Token)
	if err != nil {
		t.Fatal("invalid committed token")
	}
	requireSessionCount(t, pool, id, len(existing)+1)
	for _, prior := range existing {
		requireRevocation(t, pool, prior, revoked)
	}
	requireRevocation(t, pool, hash, revoked)
	var stored time.Time
	var active bool
	err = pool.QueryRow(ctx, `SELECT s.created_at, staff.is_active FROM sessions s JOIN staff ON staff.id = s.staff_id
		WHERE s.token_hash = $1 AND staff.id = $2`, hash[:], id).Scan(&stored, &active)
	if err != nil || !stored.Equal(created) || active || !out.result.ExpiresAt.Equal(created.Add(8*time.Hour)) {
		t.Fatal("unexpected final staff or session state")
	}
	t.Logf("earlier deactivation transaction acquired lock second, staff inactive, %d sessions revoked 1µs after login", count)
}

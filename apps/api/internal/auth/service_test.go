package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Drive the real repository's Scan paths and pgx lifecycle without a database.
type serviceRow func(...any) error

func (r serviceRow) Scan(dest ...any) error { return r(dest...) }

type loginFixture struct {
	t                              *testing.T
	service                        *Service
	events                         []string
	diagnostics                    bytes.Buffer
	record                         credentialRecord
	locked                         lockedStaffRecord
	lookupErr                      error
	beginErr                       error
	lockErr                        error
	insertErr                      error
	commitErr                      error
	rollbackErr                    error
	email, password                string
	verified                       []string
	now, created, expiry, returned time.Time
	cancelAtLock                   context.CancelFunc
	cancelAtCommit                 context.CancelFunc
}

func newLoginFixture(t *testing.T) *loginFixture {
	t.Helper()
	f := &loginFixture{
		t:           t,
		record:      credentialRecord{StaffID: 7, PasswordHash: "original", IsActive: true},
		locked:      lockedStaffRecord{StaffID: 7, PasswordHash: "original", Role: "admin", IsActive: true},
		now:         time.Date(2025, 3, 1, 10, 20, 30, 123456789, time.FixedZone("test", 7*3600)),
		rollbackErr: pgx.ErrTxClosed,
	}
	f.returned = f.now.UTC().Truncate(time.Microsecond).Add(8*time.Hour + time.Microsecond)
	f.service = NewService(f, testGate(t, 4), NewLoginRateLimiter(), func() time.Time {
		f.events = append(f.events, "clock")
		return f.now
	})
	f.service.limiter.now = func() time.Time { return time.Unix(1000, 0) }
	f.service.logger = log.New(&f.diagnostics, "", 0)
	f.service.verify = func(password, hash string) (bool, error) {
		if len(f.service.gate.slots) != 1 {
			t.Fatal("verification outside the shared gate")
		}
		f.password = password
		f.verified = append(f.verified, hash)
		f.events = append(f.events, "verify")
		return true, nil
	}
	f.service.generate = func() (string, [32]byte, error) {
		if len(f.service.gate.slots) != 0 {
			t.Fatal("hash slot held during token generation")
		}
		f.events = append(f.events, "token")
		return tokenVector, [32]byte{42}, nil
	}
	return f
}

func (f *loginFixture) QueryRow(_ context.Context, _ string, args ...any) pgx.Row {
	f.events = append(f.events, "lookup")
	f.email = args[0].(string)
	return serviceRow(func(dest ...any) error {
		if f.lookupErr != nil {
			return f.lookupErr
		}
		*dest[0].(*int64) = f.record.StaffID
		*dest[1].(*string) = f.record.PasswordHash
		*dest[2].(*bool) = f.record.IsActive
		return nil
	})
}

func (f *loginFixture) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	f.t.Fatal("unexpected pool write")
	return pgconn.CommandTag{}, nil
}

func (f *loginFixture) BeginTx(_ context.Context, opts pgx.TxOptions) (pgx.Tx, error) {
	if opts.IsoLevel != pgx.ReadCommitted || len(f.service.gate.slots) != 0 {
		f.t.Fatal("wrong isolation or transaction started while hashing")
	}
	f.events = append(f.events, "begin")
	if f.beginErr != nil {
		return nil, f.beginErr
	}
	return &loginTx{f: f}, nil
}

type loginTx struct {
	pgx.Tx
	f *loginFixture
}

func (tx *loginTx) QueryRow(_ context.Context, _ string, args ...any) pgx.Row {
	f := tx.f
	if args[0] != f.record.StaffID {
		f.t.Fatal("wrong staff ID")
	}
	if len(args) == 1 {
		f.events = append(f.events, "lock")
		if f.cancelAtLock != nil {
			f.cancelAtLock()
		}
		return serviceRow(func(dest ...any) error {
			if f.lockErr != nil {
				return f.lockErr
			}
			*dest[0].(*int64) = f.locked.StaffID
			*dest[1].(*string) = f.locked.PasswordHash
			*dest[2].(*string) = f.locked.Role
			*dest[3].(*bool) = f.locked.IsActive
			return nil
		})
	}
	f.events = append(f.events, "insert")
	wantDigest := [32]byte{42}
	if !bytes.Equal(args[1].([]byte), wantDigest[:]) {
		f.t.Fatal("incorrect digest binding")
	}
	f.created, f.expiry = args[2].(time.Time), args[3].(time.Time)
	return serviceRow(func(dest ...any) error {
		if f.insertErr != nil {
			return f.insertErr
		}
		*dest[0].(*time.Time) = f.returned
		return nil
	})
}

func (tx *loginTx) Commit(context.Context) error {
	tx.f.events = append(tx.f.events, "commit")
	if tx.f.cancelAtCommit != nil {
		tx.f.cancelAtCommit()
	}
	return tx.f.commitErr
}

func (tx *loginTx) Rollback(ctx context.Context) error {
	tx.f.events = append(tx.f.events, "cleanup")
	deadline, ok := ctx.Deadline()
	if !ok || ctx.Err() != nil || time.Until(deadline) > 5*time.Second || time.Until(deadline) < 4*time.Second {
		tx.f.t.Fatal("cleanup requires an independent five-second deadline")
	}
	return tx.f.rollbackErr
}

func (f *loginFixture) checkEvents(want ...string) {
	f.t.Helper()
	if !slices.Equal(f.events, want) || len(f.service.gate.slots) != 0 {
		f.t.Fatalf("unexpected orchestration or leaked slot: %v", f.events)
	}
}

func requireLoginError(t *testing.T, s *Service, ctx context.Context, email, password string, want error) {
	t.Helper()
	result, err := s.Login(ctx, email, password)
	if result != (LoginResult{}) || err != want {
		t.Fatal("expected zero login result and exact safe error")
	}
}

func TestServiceLogin(t *testing.T) {
	f := newLoginFixture(t)
	const password = " \tCafe\u0301\x00\xff\n"
	got, err := f.service.Login(t.Context(), "  TeSt@Example.Invalid\t", password)
	if err != nil || got.Principal != (Principal{StaffID: 7, Role: "admin"}) || got.Token != tokenVector || got.ExpiresAt != f.returned {
		t.Fatal("expected committed result with current role and stored expiry")
	}
	f.checkEvents("lookup", "verify", "token", "begin", "lock", "clock", "insert", "commit", "cleanup")
	if f.email != "test@example.invalid" || f.password != password || !slices.Equal(f.verified, []string{"original"}) {
		t.Fatal("incorrect normalization or credential verification")
	}
	if f.created != f.now.UTC().Truncate(time.Microsecond) || f.expiry != f.created.Add(8*time.Hour) {
		t.Fatal("incorrect creation time or lifetime")
	}
	data, err := json.Marshal(got)
	if err != nil || bytes.Contains(data, []byte(tokenVector)) || bytes.Contains(data, []byte("Token")) {
		t.Fatal("login JSON must omit token")
	}
}

func TestServiceInput(t *testing.T) {
	for _, tc := range []struct {
		name, email, password string
		valid                 bool
	}{
		{"minimum", "x", " ", true},
		{"raw maximum", strings.Repeat(" ", 1023) + "X", "p", true},
		{"raw excess", strings.Repeat(" ", 1024) + "X", "p", false},
		{"normalized maximum", strings.Repeat("é", 127), "p", true},
		{"normalized excess", strings.Repeat("é", 127) + "x", "p", false},
		{"empty", "", "p", false},
		{"trimmed empty", " \t\n", "p", false},
		{"NUL", "a\x00b", "p", false},
		{"invalid UTF-8", "a\xffb", "p", false},
		{"empty password", "a", "", false},
		{"password maximum", "a", strings.Repeat("é", 512), true},
		{"password excess", "a", strings.Repeat("é", 512) + "x", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLoginFixture(t)
			if tc.valid {
				if _, err := f.service.Login(t.Context(), tc.email, tc.password); err != nil || f.password != tc.password {
					t.Fatal("valid boundary input rejected or changed")
				}
				return
			}
			requireLoginError(t, f.service, t.Context(), tc.email, tc.password, ErrInvalidCredentials)
			f.checkEvents()
			if f.service.limiter.global.attempts != 0 {
				t.Fatal("invalid input consumed login allowance")
			}
		})
	}
}

func TestServiceVerification(t *testing.T) {
	private := errors.New("private verifier detail")
	for _, tc := range []struct {
		name              string
		lookupErr         error
		inactive          bool
		realErr, dummyErr error
		want              error
		hashes            []string
	}{
		{"wrong password", nil, false, nil, nil, ErrInvalidCredentials, []string{"original"}},
		{"unknown", pgx.ErrNoRows, false, nil, nil, ErrInvalidCredentials, []string{dummyPasswordHash}},
		{"inactive", nil, true, nil, nil, ErrInvalidCredentials, []string{dummyPasswordHash}},
		{"corrupt", nil, false, ErrInvalidPasswordHash, nil, ErrInvalidCredentials, []string{"original", dummyPasswordHash}},
		{"corrupt and dummy failure", nil, false, ErrInvalidPasswordHash, private, ErrPasswordHashing, []string{"original", dummyPasswordHash}},
		{"dummy failure", pgx.ErrNoRows, false, nil, private, ErrPasswordHashing, []string{dummyPasswordHash}},
		{"unexpected verifier failure", nil, false, private, nil, ErrPasswordHashing, []string{"original"}},
		{"unavailable", pgconn.ErrConnClosed, false, nil, nil, ErrAuthUnavailable, nil},
		{"persistence", private, false, nil, nil, ErrAuthPersistence, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLoginFixture(t)
			f.lookupErr = tc.lookupErr
			f.record.IsActive = !tc.inactive
			verify := f.service.verify
			f.service.verify = func(p, h string) (bool, error) {
				verify(p, h)
				if h == dummyPasswordHash {
					return true, tc.dummyErr
				}
				return false, tc.realErr
			}
			requireLoginError(t, f.service, t.Context(), "user", "private password", tc.want)
			if !slices.Equal(f.verified, tc.hashes) || len(f.events) != 1+len(tc.hashes) || len(f.service.gate.slots) != 0 {
				t.Fatal("unexpected verification path")
			}
			wantLog := ""
			if tc.realErr == ErrInvalidPasswordHash {
				wantLog = "auth: invalid stored password hash\n"
			}
			if f.diagnostics.String() != wantLog {
				t.Fatal("unexpected diagnostic")
			}
		})
	}
}

func TestServiceRealDummyHash(t *testing.T) {
	f := newLoginFixture(t)
	f.service.verify = VerifyPassword
	f.lookupErr = pgx.ErrNoRows
	requireLoginError(t, f.service, t.Context(), "missing", vectorPassword, ErrInvalidCredentials)
	f.lookupErr = nil
	f.record.PasswordHash = "corrupted"
	requireLoginError(t, f.service, t.Context(), "active", vectorPassword, ErrInvalidCredentials)
	f.checkEvents("lookup", "lookup")
}

func TestServiceTransactionFailures(t *testing.T) {
	private := errors.New("private database detail")
	for _, tc := range []struct {
		name  string
		setup func(*loginFixture)
		want  error
		path  string
	}{
		{"begin", func(f *loginFixture) { f.beginErr = pgconn.ErrConnClosed }, ErrAuthUnavailable, "begin"},
		{"lock", func(f *loginFixture) { f.lockErr = private }, ErrAuthPersistence, "begin lock cleanup"},
		{"missing", func(f *loginFixture) { f.lockErr = pgx.ErrNoRows }, ErrInvalidCredentials, "begin lock cleanup"},
		{"inactive", func(f *loginFixture) { f.locked.IsActive = false }, ErrInvalidCredentials, "begin lock cleanup"},
		{"changed hash", func(f *loginFixture) { f.locked.PasswordHash = "replacement" }, ErrInvalidCredentials, "begin lock cleanup"},
		{"insert", func(f *loginFixture) { f.insertErr = private }, ErrAuthPersistence, "begin lock clock insert cleanup"},
		{"collision", func(f *loginFixture) {
			f.insertErr = &pgconn.PgError{Code: "23505", ConstraintName: "sessions_token_hash_unique"}
		}, ErrSessionTokenCollision, "begin lock clock insert cleanup"},
		{"confirmed rollback", func(f *loginFixture) { f.commitErr = pgx.ErrTxCommitRollback }, ErrAuthPersistence, "begin lock clock insert commit cleanup"},
		{"ambiguous commit", func(f *loginFixture) { f.commitErr = private }, ErrAuthPersistence, "begin lock clock insert commit cleanup"},
		{"connection lost on commit", func(f *loginFixture) { f.commitErr = pgconn.ErrConnClosed }, ErrAuthUnavailable, "begin lock clock insert commit cleanup"},
		{"deadline", func(f *loginFixture) { f.commitErr = fmt.Errorf("private: %w", context.DeadlineExceeded) }, context.DeadlineExceeded, "begin lock clock insert commit cleanup"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLoginFixture(t)
			tc.setup(f)
			requireLoginError(t, f.service, t.Context(), "user", "p", tc.want)
			f.checkEvents(strings.Fields("lookup verify token " + tc.path)...)
			if f.diagnostics.Len() != 0 {
				t.Fatal("unexpected cleanup diagnostic")
			}
		})
	}
}

func TestServiceCanceledRollback(t *testing.T) {
	f := newLoginFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.cancelAtLock = cancel
	f.lockErr = context.Canceled
	f.rollbackErr = errors.New("private rollback detail")
	requireLoginError(t, f.service, ctx, "user", "p", context.Canceled)
	f.checkEvents("lookup", "verify", "token", "begin", "lock", "cleanup")
	if f.diagnostics.String() != "auth: login transaction cleanup failed\n" {
		t.Fatal("expected only a fixed cleanup diagnostic")
	}
}

func TestServiceCancellationAfterCommit(t *testing.T) {
	f := newLoginFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.cancelAtCommit = cancel
	got, err := f.service.Login(ctx, "user", "p")
	if err != nil || got.Token != tokenVector || ctx.Err() != context.Canceled {
		t.Fatal("cancellation discarded a confirmed commit")
	}
	f.checkEvents("lookup", "verify", "token", "begin", "lock", "clock", "insert", "commit", "cleanup")
}

func TestServiceTokenGeneration(t *testing.T) {
	for _, fail := range []bool{true, false} {
		f := newLoginFixture(t)
		ctx, cancel := context.WithCancel(t.Context())
		generate := f.service.generate
		f.service.generate = func() (string, [32]byte, error) {
			token, digest, err := generate()
			if fail {
				err = errors.New("private token detail")
			} else {
				cancel()
			}
			return token, digest, err
		}
		want := context.Canceled
		if fail {
			want = ErrSessionTokenGeneration
		}
		requireLoginError(t, f.service, ctx, "user", "p", want)
		cancel()
		f.checkEvents("lookup", "verify", "token")
	}
}

func TestServiceCancellation(t *testing.T) {
	f := newLoginFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	requireLoginError(t, f.service, ctx, "user", "p", context.Canceled)
	f.checkEvents()

	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	verify := f.service.verify
	f.service.verify = func(p, h string) (bool, error) {
		cancel()
		// Cancellation must not remove this operation's slot mid-computation.
		return verify(p, h)
	}
	requireLoginError(t, f.service, ctx, "user", "p", context.Canceled)
	f.checkEvents("lookup", "verify")
}

func TestServiceCancellationBeforeDummyVerification(t *testing.T) {
	f := newLoginFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	verify := f.service.verify
	f.service.verify = func(p, h string) (bool, error) {
		if h != f.record.PasswordHash {
			t.Fatal("started dummy verification after cancellation")
		}
		verify(p, h)
		cancel()
		return false, ErrInvalidPasswordHash
	}
	requireLoginError(t, f.service, ctx, "user", "p", context.Canceled)
	f.checkEvents("lookup", "verify")
	if f.diagnostics.String() != "auth: invalid stored password hash\n" {
		t.Fatal("expected only the safe corruption diagnostic")
	}
}

func TestServiceLoginRateLimit(t *testing.T) {
	for _, tc := range []struct {
		name            string
		lookupErr, want error
	}{
		{"successful", nil, nil},
		{"unknown", pgx.ErrNoRows, ErrInvalidCredentials},
		{"unavailable", pgconn.ErrConnClosed, ErrAuthUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLoginFixture(t)
			f.lookupErr = tc.lookupErr
			for range 5 {
				if tc.want == nil {
					if _, err := f.service.Login(t.Context(), " USER ", "p"); err != nil {
						t.Fatal("admitted login failed")
					}
				} else {
					requireLoginError(t, f.service, t.Context(), " USER ", "p", tc.want)
				}
			}
			other := newLoginFixture(t)
			other.service.limiter = f.service.limiter
			requireLoginError(t, other.service, t.Context(), "user", "p", ErrLoginRateLimited)
			other.checkEvents()
		})
	}
}

func TestServiceSharedHashGate(t *testing.T) {
	gate := testGate(t, 4)
	release := occupyHashGate(t, gate, t.Context())
	defer release()
	for _, lookup := range []error{nil, pgx.ErrNoRows} {
		f := newLoginFixture(t)
		f.lookupErr = lookup
		f.service.gate = gate
		for range 5 {
			requireLoginError(t, f.service, t.Context(), "user", "p", ErrHashCapacityExceeded)
		}
		requireLoginError(t, f.service, t.Context(), "user", "p", ErrLoginRateLimited)
		if len(f.events) != 5 || len(f.verified) != 0 {
			t.Fatal("capacity rejection performed expensive work or refunded attempts")
		}
	}
}

type sessionDB struct {
	ServiceDB
	t      *testing.T
	events []string
	now    time.Time
	err    error
}

func (db *sessionDB) checkArgs(args []any) {
	hash, err := HashSessionToken(tokenVector)
	if err != nil || !bytes.Equal(args[0].([]byte), hash[:]) || args[1] != db.now.UTC().Truncate(time.Microsecond) {
		db.t.Fatal("unexpected token digest or timestamp")
	}
}

func (db *sessionDB) QueryRow(_ context.Context, _ string, args ...any) pgx.Row {
	db.events = append(db.events, "lookup")
	db.checkArgs(args)
	return serviceRow(func(dest ...any) error {
		*dest[0].(*int64) = 9
		*dest[1].(*string) = "staff"
		return db.err
	})
}

func (db *sessionDB) Exec(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
	db.events = append(db.events, "revoke")
	db.checkArgs(args)
	return pgconn.NewCommandTag("UPDATE 0"), db.err
}

func TestServiceSessionOperations(t *testing.T) {
	db := &sessionDB{t: t, now: time.Unix(1000, 123456789)}
	s := NewService(db, testGate(t, 4), NewLoginRateLimiter(), func() time.Time {
		db.events = append(db.events, "clock")
		db.now = db.now.Add(time.Second)
		return db.now
	})
	for _, token := range []string{"", "bad", tokenVector + "="} {
		if err := s.Logout(t.Context(), token); err != nil {
			t.Fatal("malformed token logout failed")
		}
		if p, err := s.ValidateSession(t.Context(), token); err != ErrInvalidSession || p != (Principal{}) {
			t.Fatal("malformed token accepted")
		}
	}
	if len(db.events) != 0 {
		t.Fatal("malformed token reached clock or database")
	}
	for _, tc := range []struct{ cause, want error }{
		{nil, nil}, {pgconn.ErrConnClosed, ErrAuthUnavailable}, {errors.New("private failure"), ErrAuthPersistence},
		{context.Canceled, context.Canceled}, {context.DeadlineExceeded, context.DeadlineExceeded},
	} {
		db.err = tc.cause
		db.events = nil
		p, err := s.ValidateSession(t.Context(), tokenVector)
		want := Principal{}
		if tc.want == nil {
			want = Principal{StaffID: 9, Role: "staff"}
		}
		if err != tc.want || p != want || s.Logout(t.Context(), tokenVector) != tc.want {
			t.Fatal("unexpected validation or logout outcome")
		}
		if !slices.Equal(db.events, []string{"clock", "lookup", "clock", "revoke"}) {
			t.Fatal("expected one fresh timestamp and one statement per operation")
		}
	}
	db.err = pgx.ErrNoRows
	if _, err := s.ValidateSession(t.Context(), tokenVector); err != ErrInvalidSession {
		t.Fatal("missing session misclassified")
	}
}

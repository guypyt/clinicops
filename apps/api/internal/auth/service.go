package auth

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// Synthetic Argon2id known-answer fixture documented in password_test.go.
// Even a password matching this fixture cannot authenticate a dummy attempt.
const dummyPasswordHash = "$argon2id$v=19$m=65536,t=3,p=4$Y2xpbmljb3BzLXRlc3QwMQ$gXjjQac/p5czbOC9DFOzoBZoDYGs2Ye0G5gskCv4mas"

// ServiceDB is the pool capability needed for independent lookups and login.
type ServiceDB interface {
	DBTX
	BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
}

type Service struct {
	repo     *Repository
	db       ServiceDB
	gate     *HashGate
	limiter  *LoginRateLimiter
	now      func() time.Time
	verify   func(string, string) (bool, error)
	generate func() (string, [32]byte, error)
	logger   *log.Logger
}

// NewService takes a pool and the gate and limiter shared by the process.
// A nil business clock defaults to time.Now. The limiter has its own elapsed clock.
func NewService(pool ServiceDB, gate *HashGate, limiter *LoginRateLimiter, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{
		repo: NewRepository(pool), db: pool, gate: gate, limiter: limiter, now: now,
		verify: VerifyPassword, generate: GenerateSessionToken, logger: log.Default(),
	}
}

// Login returns a bearer token only after a confirmed commit.
func (s *Service) Login(ctx context.Context, email, password string) (LoginResult, error) {
	if len(email) > 1024 || !utf8.ValidString(email) || strings.ContainsRune(email, 0) || !validPassword(password) {
		return LoginResult{}, ErrInvalidCredentials
	}
	email = strings.ToLower(strings.TrimSpace(email))
	if len(email) == 0 || len(email) > 254 {
		return LoginResult{}, ErrInvalidCredentials
	}
	if err := ctx.Err(); err != nil {
		return LoginResult{}, err
	}
	if !s.limiter.allow(email) {
		return LoginResult{}, ErrLoginRateLimited
	}

	record, err := s.repo.FindCredentials(ctx, email)
	if err != nil && !errors.Is(err, ErrCredentialsNotFound) {
		return LoginResult{}, err
	}
	// FindCredentials has finished scanning and released its pool connection.
	if err := s.verifyLogin(ctx, password, record, err == nil && record.IsActive); err != nil {
		return LoginResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return LoginResult{}, err
	}
	token, digest, err := s.generate()
	if err != nil {
		return LoginResult{}, ErrSessionTokenGeneration
	}
	if err := ctx.Err(); err != nil {
		return LoginResult{}, err
	}
	return s.issueSession(ctx, record, token, digest)
}

func (s *Service) verifyLogin(ctx context.Context, password string, record credentialRecord, active bool) error {
	corrupt := false
	err := s.gate.Run(ctx, func() error {
		if active {
			match, err := s.verify(password, record.PasswordHash)
			switch {
			case err == ErrInvalidPasswordHash:
				// Only this parse error guarantees Argon2id has not run.
				corrupt = true
			case err != nil:
				return ErrPasswordHashing
			case !match:
				return ErrInvalidCredentials
			default:
				return nil
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := s.verify(password, dummyPasswordHash); err != nil {
			return ErrPasswordHashing
		}
		return ErrInvalidCredentials
	})
	if corrupt {
		s.logger.Print("auth: invalid stored password hash")
	}
	return err
}

func (s *Service) issueSession(ctx context.Context, verified credentialRecord, token string, digest [32]byte) (LoginResult, error) {
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return LoginResult{}, persistenceError(err)
	}
	defer s.rollback(tx)

	repo := NewRepository(tx)
	staff, err := repo.LockStaffForLogin(ctx, verified.StaffID)
	if errors.Is(err, ErrCredentialsNotFound) {
		return LoginResult{}, ErrInvalidCredentials
	}
	if err != nil {
		return LoginResult{}, err
	}
	if !staff.IsActive || staff.PasswordHash != verified.PasswordHash {
		return LoginResult{}, ErrInvalidCredentials
	}
	createdAt := s.timestamp()
	expiresAt, err := repo.CreateSession(ctx, staff.StaffID, digest, createdAt, createdAt.Add(8*time.Hour))
	if err != nil {
		return LoginResult{}, err
	}
	// pgx reports a confirmed rollback as ErrTxCommitRollback. Other errors
	// may leave the outcome unknown. Neither case permits returning the token.
	if err := tx.Commit(ctx); err != nil {
		return LoginResult{}, persistenceError(err)
	}
	return LoginResult{
		Principal: Principal{StaffID: staff.StaffID, Role: staff.Role},
		Token:     token, ExpiresAt: expiresAt,
	}, nil
}

func (s *Service) rollback(tx pgx.Tx) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// pgx closes the transaction on commit, including on a commit error.
	if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		s.logger.Print("auth: login transaction cleanup failed")
	}
}

// Business time follows the application wall clock. Skew can affect expiry,
// and a rollback before creation can make the database reject revocation.
func (s *Service) timestamp() time.Time {
	return s.now().UTC().Truncate(time.Microsecond)
}

// Logout revokes a canonical token without requiring a valid session.
func (s *Service) Logout(ctx context.Context, token string) error {
	hash, err := HashSessionToken(token)
	if errors.Is(err, ErrInvalidSessionToken) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.repo.RevokeSession(ctx, hash, s.timestamp())
}

// ValidateSession returns a snapshot. Authorization can change during a request.
func (s *Service) ValidateSession(ctx context.Context, token string) (Principal, error) {
	hash, err := HashSessionToken(token)
	if errors.Is(err, ErrInvalidSessionToken) {
		return Principal{}, ErrInvalidSession
	}
	if err != nil {
		return Principal{}, err
	}
	return s.repo.FindValidSession(ctx, hash, s.timestamp())
}

//go:build integration

package integration_test

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"clinicops/api/internal/database"
	"github.com/jackc/pgx/v5/pgxpool"
)

func operationContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func runtimePool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn, err := suite.runtimeDSN()
	if err != nil {
		t.Fatal(err)
	}
	pool, err := database.NewPool(operationContext(t), dsn)
	if err != nil {
		t.Fatal("could not open pool as clinicops_app")
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestPoolConnection(t *testing.T) {
	pool := runtimePool(t)
	var one int
	if err := pool.QueryRow(operationContext(t), "SELECT 1").Scan(&one); err != nil || one != 1 {
		t.Fatal("SELECT 1 did not return 1")
	}
	var user, db string
	err := pool.QueryRow(operationContext(t), "SELECT current_user, current_database()").Scan(&user, &db)
	if err != nil || user != "clinicops_app" || db != suite.name {
		t.Fatal("connection did not report the expected runtime identity and database")
	}
}

func requireStartupFailure(t *testing.T, dsn, password string) {
	t.Helper()
	pool, err := database.NewPool(operationContext(t), dsn)
	if pool != nil {
		pool.Close()
		t.Fatal("failed startup returned a pool")
	}
	if err == nil {
		t.Fatal("expected startup failure")
	}
	if strings.Contains(err.Error(), password) || strings.Contains(err.Error(), dsn) {
		t.Fatal("startup error disclosed connection credentials")
	}
	if err.Error() != "failed to verify database connection" {
		t.Fatal("expected a startup ping failure")
	}
}

func TestPoolAuthenticationFailure(t *testing.T) {
	runtimePool(t) // Establish that the same endpoint and role accept the real test password.
	wrong := suite.appPassword + "-incorrect"
	requireStartupFailure(t, suite.connectionURL("clinicops_app", wrong).String(), wrong)
}

func TestPoolUnavailableEndpoint(t *testing.T) {
	// This owned TCP endpoint accepts and immediately closes the connection.
	// It exercises startup handshake failure without interrupting PostgreSQL.
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal("could not bind test endpoint")
	}
	t.Cleanup(func() { listener.Close() })
	accepted := make(chan bool, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			conn.Close()
		}
		accepted <- err == nil
	}()

	const password = "non-postgres-test-password"
	target := suite.connectionURL("clinicops_app", password)
	target.Host = listener.Addr().String()
	requireStartupFailure(t, target.String(), password)
	select {
	case ok := <-accepted:
		if !ok {
			t.Fatal("test endpoint failed to accept the startup connection")
		}
	case <-operationContext(t).Done():
		t.Fatal("startup did not reach the owned endpoint")
	}
}

func TestPoolConfiguration(t *testing.T) {
	cfg := runtimePool(t).Config()
	if cfg.MaxConns != 5 || cfg.MinConns != 0 {
		t.Errorf("max/min connections = %d/%d, want 5/0", cfg.MaxConns, cfg.MinConns)
	}
	if cfg.MaxConnLifetime != time.Hour || cfg.MaxConnIdleTime != 15*time.Minute {
		t.Errorf("connection lifetime/idle time = %v/%v, want 1h/15m", cfg.MaxConnLifetime, cfg.MaxConnIdleTime)
	}
}

func TestPoolCanceledContext(t *testing.T) {
	pool := runtimePool(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	conn, err := pool.Acquire(ctx)
	if conn != nil {
		conn.Release()
		t.Fatal("acquired a connection with a canceled context")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatal("expected context.Canceled from Acquire")
	}
}

func acquire(t *testing.T, pool *pgxpool.Pool) *pgxpool.Conn {
	t.Helper()
	conn, err := pool.Acquire(operationContext(t))
	if err != nil {
		t.Fatal("could not acquire a runtime connection")
	}
	// Release is idempotent, including after the test releases a slot early.
	t.Cleanup(conn.Release)
	return conn
}

func TestPoolExhaustion(t *testing.T) {
	pool := runtimePool(t)
	first := acquire(t, pool)
	for i := 1; i < 5; i++ {
		acquire(t, pool)
	}
	if got := pool.Stat().AcquiredConns(); got != 5 {
		t.Fatalf("acquired connections = %d, want 5", got)
	}

	wait, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	conn, err := pool.Acquire(wait)
	if conn != nil {
		conn.Release()
		t.Fatal("sixth acquisition succeeded while all five slots were held")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("sixth acquisition did not return context.DeadlineExceeded")
	}
	first.Release()
	acquire(t, pool)
}

func TestPoolClose(t *testing.T) {
	pool := runtimePool(t)
	acquire(t, pool).Release()
	pool.Close()
	conn, err := pool.Acquire(operationContext(t))
	if conn != nil {
		conn.Release()
		t.Fatal("acquired a connection from a closed pool")
	}
	if err == nil {
		t.Fatal("expected Acquire to fail after Close")
	}
}

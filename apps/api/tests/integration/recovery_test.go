//go:build integration

package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// Keep a bounded prefix of the child's own output. Only known milestones are
// reported to the test log, even if a future binary logs a connection string.
type apiLog struct {
	mu   sync.Mutex
	data []byte
	port string
}

func (l *apiLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.data = append(l.data, p[:min(len(p), 4096-len(l.data))]...)
	return len(p), nil
}

func (l *apiLog) milestone() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	log := string(l.data)
	switch {
	case strings.Contains(log, "shutting down HTTP server gracefully"):
		return "graceful shutdown"
	case strings.Contains(log, "starting HTTP server on [::]:"+l.port+" (env=test)\n"),
		strings.Contains(log, "starting HTTP server on 0.0.0.0:"+l.port+" (env=test)\n"),
		strings.Contains(log, "starting HTTP server on [::]:"+l.port+" (env=production)\n"),
		strings.Contains(log, "starting HTTP server on 0.0.0.0:"+l.port+" (env=production)\n"):
		return "listener bound"
	case strings.Contains(log, "listen on :"+l.port+":"):
		return "listener bind failed"
	case strings.Contains(log, "init database pool:"):
		return "database startup failed"
	default:
		return "awaiting listener"
	}
}

type apiChild struct {
	cmd     *exec.Cmd
	log     *apiLog
	done    chan struct{}
	waitErr error // Published by closing done.
}

func (p *apiChild) requireAlive(t *testing.T) {
	t.Helper()
	select {
	case <-p.done:
		t.Fatalf("API PID %d exited unexpectedly (%v, %s)", p.cmd.Process.Pid, p.waitErr, p.log.milestone())
	default:
	}
}

var errGraceExpired = errors.New("SIGTERM grace period expired")

func (p *apiChild) shutdown(grace time.Duration) error {
	select {
	case <-p.done:
		return fmt.Errorf("API PID %d exited before SIGTERM (%v, %s)", p.cmd.Process.Pid, p.waitErr, p.log.milestone())
	default:
	}
	reason := p.cmd.Process.Signal(syscall.SIGTERM)
	if reason == nil {
		select {
		case <-p.done:
			if p.waitErr != nil || p.log.milestone() != "graceful shutdown" {
				return fmt.Errorf("API shutdown failed (%v, %s)", p.waitErr, p.log.milestone())
			}
			return nil
		case <-time.After(grace):
			reason = errGraceExpired
		}
	}
	killErr := p.cmd.Process.Kill()
	select {
	case <-p.done:
		if killErr != nil {
			return fmt.Errorf("shutdown (%v), kill failed: %w", reason, killErr)
		}
		return fmt.Errorf("force-killed and reaped PID %d: %w", p.cmd.Process.Pid, reason)
	case <-time.After(15 * time.Second):
		return fmt.Errorf("PID %d Wait did not complete after kill (%v): %v", p.cmd.Process.Pid, killErr, reason)
	}
}

// Poll under one stage deadline. A closed completion channel records even a
// transient child exit. A replacement process on the port cannot pass a stage.
func (p *apiChild) poll(t *testing.T, ctx context.Context, stage string, observe func() (bool, string)) {
	t.Helper()
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	for {
		p.requireAlive(t)
		ok, last := observe()
		p.requireAlive(t)
		if ok && ctx.Err() == nil {
			t.Logf("%s, PID %d: %s", stage, p.cmd.Process.Pid, last)
			return
		}
		select {
		case <-p.done:
			p.requireAlive(t)
		case <-ctx.Done():
			t.Fatalf("%s: %v; last observation: %s (%s)", stage, ctx.Err(), last, p.log.milestone())
		case <-tick.C:
		}
	}
}

func observeProbe(ctx context.Context, client *http.Client, base, path string, wantCode int, wantStatus string) (bool, string) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return false, path + " invalid request"
	}
	res, err := client.Do(req)
	if err != nil {
		return false, path + " HTTP request failed"
	}
	defer res.Body.Close()
	observed := fmt.Sprintf("%s HTTP %d", path, res.StatusCode)
	if res.Header.Get("Content-Type") != "application/json" {
		return false, observed + " unexpected Content-Type"
	}
	observed += " application/json"
	const maxBody = 4096
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	var payload map[string]any
	if err != nil || len(body) > maxBody || json.Unmarshal(body, &payload) != nil {
		return false, observed + " invalid body"
	}
	status, _ := payload["status"].(string)
	switch status {
	case "ok", "ready", "unavailable":
		return res.StatusCode == wantCode && status == wantStatus, observed + " status=" + status
	default:
		return false, observed + " unexpected status field"
	}
}

func buildAPI(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "clinicops-recovery-api")
	build, cancelBuild := context.WithTimeout(t.Context(), 120*time.Second)
	_, err := command(build, nil, nil, "go", "build", "-o", binary, "../../cmd/api")
	cancelBuild()
	if err != nil {
		t.Fatalf("build cmd/api: %v", err)
	}

	return binary
}

func startAPI(t *testing.T, binary, address string) *apiChild {
	t.Helper()
	return startConfiguredAPI(t, binary, address, "test", "http://localhost:3000", "4")
}

func startConfiguredAPI(t *testing.T, binary, address, environment, origin, capacity string) *apiChild {
	t.Helper()
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}
	dsn, err := suite.runtimeDSN()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binary)
	cmd.Env = []string{"APP_ENV=" + environment, "HTTP_PORT=" + port, "DATABASE_URL=" + dsn + "&application_name=clinicops_recovery_api",
		"AUTH_TRUSTED_ORIGIN=" + origin, "AUTH_HASH_CONCURRENCY=" + capacity}
	return startChild(t, cmd, port)
}

func startChild(t *testing.T, cmd *exec.Cmd, port string) *apiChild {
	t.Helper()
	child := &apiChild{cmd: cmd, log: &apiLog{port: port}, done: make(chan struct{})}
	cmd.Stderr = child.log
	cmd.Stdout = child.log
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		t.Fatalf("start API: %v", err)
	}
	t.Cleanup(func() {
		select {
		case <-child.done:
			return
		default:
			if err := child.shutdown(15 * time.Second); err != nil {
				t.Error(err)
			}
		}
	})
	go func() {
		child.waitErr = cmd.Wait()
		close(child.done)
	}()

	return child
}

// Keep every probe on the connection whose peer we verify before the outage.
func probeClient(t *testing.T) *http.Client {
	t.Helper()
	var dialed atomic.Bool
	client := &http.Client{
		Transport: &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if dialed.Swap(true) {
				return nil, errors.New("verified probe connection closed")
			}
			return (&net.Dialer{}).DialContext(ctx, network, address)
		}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	t.Cleanup(client.CloseIdleConnections)
	return client
}

var errUnverifiedPeer = errors.New("readiness request did not reach the child database session")
var errBindFailed = errors.New("child listener bind failed")

func (p *apiChild) confirmListener(ctx context.Context, client *http.Client, address string) error {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for p.log.milestone() != "listener bound" {
		select {
		case <-p.done:
			if p.log.milestone() == "listener bind failed" {
				return errBindFailed
			}
			return fmt.Errorf("child exited before startup (%s)", p.log.milestone())
		case <-ctx.Done():
			return fmt.Errorf("await child listener (%s): %w", p.log.milestone(), ctx.Err())
		case <-tick.C:
		}
	}

	// Some kernels permit a specific loopback listener alongside the API's
	// wildcard bind. Attribute this readiness query to the child's tagged pool
	// in our private database before accepting any HTTP evidence.
	const activity = `SELECT max(query_start)::text FROM pg_stat_activity
		WHERE datname = current_database() AND usename = 'clinicops_app'
		AND application_name = 'clinicops_recovery_api'`
	before, err := suite.psql(ctx, strings.NewReader(activity))
	if err != nil || before == "" {
		return errors.New("cannot observe child database session after startup")
	}
	ok, observed := observeProbe(ctx, client, "http://"+address, "/readyz", http.StatusOK, "ready")
	if !ok {
		return fmt.Errorf("verify probe peer: %s", observed)
	}
	after, err := suite.psql(ctx, strings.NewReader(activity))
	if err != nil {
		return fmt.Errorf("inspect child database activity: %w", err)
	}
	if after == "" || after == before {
		return errUnverifiedPeer
	}
	return nil
}

func TestProductionAPIDatabaseRecovery(t *testing.T) {
	binary := buildAPI(t)
	address, err := freeLoopbackAddress()
	if err != nil {
		t.Fatal(err)
	}
	child := startAPI(t, binary, address)

	startup, cancelStartup := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancelStartup()
	client := probeClient(t)
	if err := child.confirmListener(startup, client, address); err != nil {
		t.Fatal(err)
	}
	probes := func(ctx context.Context, stage string, code int, status string) {
		t.Helper()
		child.poll(t, ctx, stage, func() (bool, string) {
			ready, r := observeProbe(ctx, client, "http://"+address, "/readyz", code, status)
			healthy, h := observeProbe(ctx, client, "http://"+address, "/healthz", http.StatusOK, "ok")
			return ready && healthy, r + "; " + h
		})
	}
	probes(startup, "baseline", http.StatusOK, "ready")
	cancelStartup()

	suite.registerRestoration(t)

	t.Logf("original PostgreSQL container %s at %s", suite.id, suite.address)
	stop, cancelStop := context.WithTimeout(t.Context(), 30*time.Second)
	err = suite.stop(stop)
	cancelStop()
	if err != nil {
		t.Fatalf("inject database outage: %v", err)
	}
	outage, cancelOutage := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancelOutage()
	probes(outage, "container stopped", http.StatusServiceUnavailable, "unavailable")
	cancelOutage()

	started := time.Now()
	recovery, cancelRecovery := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancelRecovery()
	restart, cancelRestart := context.WithTimeout(recovery, 30*time.Second)
	err = suite.ensureRunning(restart)
	cancelRestart()
	if err != nil {
		t.Fatalf("restart original database: %v", err)
	}
	probes(recovery, "recovered", http.StatusOK, "ready")
	t.Logf("verified original container %s at %s; restart to healthy probes %v",
		suite.id, suite.address, time.Since(started).Round(time.Millisecond))
	if err := child.shutdown(15 * time.Second); err != nil {
		t.Fatal(err)
	}
	t.Logf("API PID %d received SIGTERM, exit 0, reaped", child.cmd.Process.Pid)
}

//go:build integration

package integration_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"

	"clinicops/api/internal/auth"
	"github.com/jackc/pgx/v5/pgxpool"
)

// All HTTP observations stay on the single connection confirmed against the
// tagged clinicops_app session in the suite database.
type authApplication struct {
	child                    *apiChild
	client                   *http.Client
	base, origin, cookieName string
}

func runAuthApplication(t *testing.T, production bool) authApplication {
	t.Helper()
	binary := buildAPI(t)
	address, err := freeLoopbackAddress()
	if err != nil {
		t.Fatal(err)
	}
	env, origin, capacity, name := "test", "http://localhost:3000", "4", "clinicops_session"
	if production {
		env, origin, capacity, name = "production", "https://clinic.example", "2", "__Host-clinicops_session"
	}
	child := startConfiguredAPI(t, binary, address, env, origin, capacity)
	client := probeClient(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := child.confirmListener(ctx, client, address); err != nil {
		t.Fatal(err)
	}
	a := authApplication{child, client, "http://" + address, origin, name}
	a.probes(t, ctx, "baseline", 200, "ready")
	return a
}

func (a authApplication) probes(t *testing.T, ctx context.Context, stage string, code int, status string) {
	t.Helper()
	a.child.poll(t, ctx, stage, func() (bool, string) {
		ready, r := observeProbe(ctx, a.client, a.base, "/readyz", code, status)
		healthy, h := observeProbe(ctx, a.client, a.base, "/healthz", 200, "ok")
		return ready && healthy, r + "; " + h
	})
}

func (a authApplication) shutdown(t *testing.T) {
	t.Helper()
	if err := a.child.shutdown(15 * time.Second); err != nil {
		t.Fatal(err)
	}
	t.Logf("API PID %d received SIGTERM, exit 0, reaped", a.child.cmd.Process.Pid)
}

// The production binary serves internal HTTP. Send synthetic cookies explicitly
// to inspect Secure issuance and validation without changing the cookie profile.
func (a authApplication) request(t *testing.T, method, path, origin, body, cookie string, status int, want string) *http.Response {
	t.Helper()
	a.child.requireAlive(t)
	req, err := http.NewRequestWithContext(operationContext(t), method, a.base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal("request creation failed")
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	req.Header.Set("X-Forwarded-Proto", "http")
	req.Header.Set("X-Staff-ID", "999999")
	req.Header.Set("X-Role", "admin")
	resp, err := a.client.Do(req)
	if err != nil {
		t.Fatal("API request failed")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	a.child.requireAlive(t)
	if err != nil || resp.StatusCode != status || string(data) != want {
		t.Fatalf("%s %s returned HTTP %d, expected %d and exact safe body", method, path, resp.StatusCode, status)
	}
	if status != 404 {
		if resp.Header.Get("Cache-Control") != "no-store" || (status != 204 && resp.Header.Get("Content-Type") != "application/json") {
			t.Fatal("unexpected authentication response headers")
		}
	}
	if status == 405 && resp.Header.Get("Allow") != "GET" {
		t.Fatal("wrong allowed method")
	}
	if path == "/auth/me" || status >= 400 {
		if len(resp.Header.Values("Set-Cookie")) != 0 {
			t.Fatal("unexpected cookie change")
		}
	}
	return resp
}

const invalidSessionBody = `{"error":"invalid session"}`

func identityJSON(id int64, role string) string {
	return fmt.Sprintf(`{"id":%d,"role":%q}`, id, role)
}

func (a authApplication) me(t *testing.T, cookie string, status int, body string) {
	t.Helper()
	a.request(t, "GET", "/auth/me", "", "", cookie, status, body)
	t.Logf("API PID %d, GET /auth/me HTTP %d", a.child.cmd.Process.Pid, status)
}

func (a authApplication) login(t *testing.T, pool *pgxpool.Pool, id int64, email, priorCookie string, wantSessions int) (string, [32]byte, time.Time) {
	t.Helper()
	resp := a.request(t, "POST", "/auth/login", a.origin, loginJSON(email, servicePassword), priorCookie, 200, identityJSON(id, "staff"))
	cookies := resp.Cookies()
	if len(cookies) != 1 || len(resp.Header.Values("Set-Cookie")) != 1 {
		t.Fatal("expected one cookie")
	}
	c := cookies[0]
	if c.Name != a.cookieName || c.Secure != strings.HasPrefix(a.origin, "https://") || c.Path != "/" || c.Domain != "" ||
		!c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.MaxAge != 0 {
		t.Fatal("wrong cookie profile")
	}
	digest, err := auth.HashSessionToken(c.Value)
	if err != nil {
		t.Fatal("invalid issued token")
	}
	var stored []byte
	var created, expires time.Time
	requireSessionCount(t, pool, id, wantSessions)
	err = pool.QueryRow(operationContext(t), `SELECT token_hash, created_at, expires_at FROM sessions
		WHERE staff_id=$1 AND token_hash=$2 AND revoked_at IS NULL AND ip_address IS NULL AND user_agent IS NULL`,
		id, digest[:]).Scan(&stored, &created, &expires)
	if err != nil || !bytes.Equal(stored, digest[:]) || expires.Sub(created) != 8*time.Hour || !c.Expires.Equal(expires.Truncate(time.Second)) {
		t.Fatal("unexpected stored digest or expiry")
	}
	t.Logf("POST /auth/login HTTP 200, Secure=%t, verified digest and eight-hour lifetime", c.Secure)
	return c.Name + "=" + c.Value, digest, expires
}

func TestAuthApplicationLifecycle(t *testing.T) {
	pool := servicePool(t)
	id, email := serviceStaff(t, pool, true)
	a := runAuthApplication(t, false)
	a.me(t, "", 401, invalidSessionBody)
	a.request(t, "POST", "/auth/login", "https://other.invalid", loginJSON(email, servicePassword), "", 403, `{"error":"forbidden"}`)
	requireSessionCount(t, pool, id, 0)
	cookie, digest, expires := a.login(t, pool, id, email, "", 1)
	a.me(t, cookie, 200, identityJSON(id, "staff"))
	setState := func(role string, active bool) {
		t.Helper()
		if _, err := pool.Exec(operationContext(t), "UPDATE staff SET role=$1,is_active=$2 WHERE id=$3", role, active, id); err != nil {
			t.Fatal("fixture update failed")
		}
	}
	setState("admin", true)
	a.me(t, cookie, 200, identityJSON(id, "admin"))
	requireSessionCount(t, pool, id, 1)
	var current time.Time
	if err := pool.QueryRow(operationContext(t), "SELECT expires_at FROM sessions WHERE token_hash=$1", digest[:]).Scan(&current); err != nil || !current.Equal(expires) {
		t.Fatal("validation rotated or extended session")
	}
	t.Log("committed role change visible on next request, same digest and expiry")
	setState("admin", false)
	a.me(t, cookie, 401, invalidSessionBody)
	setState("admin", true)
	a.me(t, cookie+"; "+cookie, 401, invalidSessionBody)
	a.me(t, a.cookieName+"=malformed", 401, invalidSessionBody)
	unknown, _, err := auth.GenerateSessionToken()
	if err != nil {
		t.Fatal("unknown token fixture failed")
	}
	a.me(t, a.cookieName+"="+unknown, 401, invalidSessionBody)
	a.request(t, "HEAD", "/auth/me", "", "", cookie, 405, "")
	a.request(t, "POST", "/auth/me", "", "", cookie, 405, `{"error":"method not allowed"}`)
	a.request(t, "GET", "/unknown", "", "", cookie, 404, "404 page not found\n")
	a.request(t, "POST", "/auth/logout", "http://untrusted.invalid", "", cookie, 403, `{"error":"forbidden"}`)
	requireRevocation(t, pool, digest, time.Time{})
	a.me(t, cookie, 200, identityJSON(id, "admin"))
	resp := a.request(t, "POST", "/auth/logout", a.origin, "", cookie, 204, "")
	if cs := resp.Cookies(); len(cs) != 1 || cs[0].Name != a.cookieName || cs[0].MaxAge != -1 {
		t.Fatal("logout cookie was not deleted")
	}
	var revoked time.Time
	if err := pool.QueryRow(operationContext(t), "SELECT revoked_at FROM sessions WHERE token_hash=$1", digest[:]).Scan(&revoked); err != nil || revoked.IsZero() {
		t.Fatal("revocation missing")
	}
	a.me(t, cookie, 401, invalidSessionBody)
	a.request(t, "POST", "/auth/logout", a.origin, "", "", 204, "")
	expired, hash, err := auth.GenerateSessionToken()
	if err != nil {
		t.Fatal("fixture token failed")
	}
	if _, err := auth.NewRepository(pool).CreateSession(operationContext(t), id, hash, authTime, authTime.Add(8*time.Hour)); err != nil {
		t.Fatal("expired session fixture failed")
	}
	a.me(t, a.cookieName+"="+expired, 401, invalidSessionBody)

	// Exercise the diagnostic path as well as successful login, validation and
	// logout. Wait for both output streams to drain before inspecting the log.
	corrupt, badEmail := authStaff(t, pool, true)
	a.request(t, "POST", "/auth/login", a.origin, loginJSON(badEmail, servicePassword), "", 401, `{"error":"invalid credentials"}`)
	requireSessionCount(t, pool, corrupt, 0)
	a.shutdown(t)
	output := string(a.child.log.data)
	if len(output) >= 4096 || !strings.Contains(output, "auth: invalid stored password hash\n") {
		t.Fatal("API diagnostic missing or capture potentially truncated")
	}
	for _, secret := range []string{
		email, badEmail, strings.TrimSpace(servicePassword), "fixture-hash", "$argon2id$", suite.appPassword,
		strings.TrimPrefix(cookie, a.cookieName+"="), unknown, expired, fmt.Sprintf("%x", digest),
		base64.RawURLEncoding.EncodeToString(digest[:]), base64.RawStdEncoding.EncodeToString(digest[:]),
	} {
		if strings.Contains(output, secret) {
			t.Fatal("credential material in API output")
		}
	}
}

func TestAuthApplicationRecovery(t *testing.T) {
	pool := servicePool(t)
	id, email := serviceStaff(t, pool, true)
	a := runAuthApplication(t, true)
	cookie, _, _ := a.login(t, pool, id, email, "", 1)
	a.me(t, strings.Replace(cookie, a.cookieName, "clinicops_session", 1), 401, invalidSessionBody)
	a.me(t, cookie, 200, identityJSON(id, "staff"))
	suite.registerRestoration(t)
	stop, cancelStop := context.WithTimeout(t.Context(), 30*time.Second)
	err := suite.stop(stop)
	cancelStop()
	if err != nil {
		t.Fatal(err)
	}
	outage, cancelOutage := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancelOutage()
	a.probes(t, outage, "database stopped", 503, "unavailable")
	a.me(t, "", 401, invalidSessionBody)
	a.me(t, cookie+"; "+cookie, 401, invalidSessionBody)
	a.me(t, a.cookieName+"=bad", 401, invalidSessionBody)
	a.request(t, "HEAD", "/auth/me", "", "", cookie, 405, "")
	a.request(t, "POST", "/auth/me", "", "", cookie, 405, `{"error":"method not allowed"}`)
	a.me(t, cookie, 503, `{"error":"service unavailable"}`)
	recovery, cancelRecovery := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancelRecovery()
	if err := suite.ensureRunning(recovery); err != nil {
		t.Fatal(err)
	}
	a.probes(t, recovery, "original database restored", 200, "ready")
	a.me(t, cookie, 200, identityJSON(id, "staff"))
	a.shutdown(t)
}

func TestAuthApplicationInvalidStartup(t *testing.T) {
	binary := buildAPI(t)
	for _, tc := range []struct{ name, origin, capacity, field string }{
		{"missing production origin", "", "2", "AUTH_TRUSTED_ORIGIN"},
		{"HTTP production origin", "http://localhost:3000", "2", "AUTH_TRUSTED_ORIGIN"},
		{"excess capacity", "https://clinic.example", "3", "AUTH_HASH_CONCURRENCY"},
		{"malformed capacity", "https://clinic.example", "+1", "AUTH_HASH_CONCURRENCY"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			address, err := freeLoopbackAddress()
			if err != nil {
				t.Fatal(err)
			}
			_, port, err := net.SplitHostPort(address)
			if err != nil {
				t.Fatal(err)
			}
			// A deliberately unparseable DSN makes startup order observable. Any
			// attempt to initialize PostgreSQL first would fail with a different error.
			cmd := exec.Command(binary)
			cmd.Env = []string{"APP_ENV=production", "DATABASE_URL=postgres://%invalid", "HTTP_PORT=" + port, "AUTH_HASH_CONCURRENCY=" + tc.capacity}
			if tc.origin != "" {
				cmd.Env = append(cmd.Env, "AUTH_TRUSTED_ORIGIN="+tc.origin)
			}
			child := startChild(t, cmd, port)
			select {
			case <-child.done:
				if child.waitErr == nil || cmd.ProcessState.ExitCode() != 1 ||
					!strings.HasSuffix(string(child.log.data), "load config: invalid "+tc.field+"\n") ||
					strings.Contains(string(child.log.data), "starting HTTP server") {
					t.Fatal("API did not reject invalid configuration before database initialization and serving")
				}
			case <-operationContext(t).Done():
				t.Fatal("API did not exit on invalid configuration")
			}
		})
	}
}

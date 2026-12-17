//go:build integration

package integration_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clinicops/api/internal/auth"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A real HTTP client checks the wire and jar lifecycle. Browser enforcement
// of SameSite, __Host-, Origin generation and CORS needs separate testing.
type authHTTP struct {
	client  *http.Client
	base    *url.URL
	service *auth.Service
}

func newAuthHTTP(t *testing.T, pool *pgxpool.Pool, policy auth.CookiePolicy, now func() time.Time) authHTTP {
	t.Helper()
	mux := http.NewServeMux()
	server := httptest.NewUnstartedServer(mux)
	t.Cleanup(server.Close)
	scheme := "http"
	if policy == auth.ProductionHTTPS {
		scheme = "https"
	}
	base := &url.URL{Scheme: scheme, Host: server.Listener.Addr().String()}
	svc := auth.NewService(pool, auth.NewHashGate(), auth.NewLoginRateLimiter(), now)
	handler, err := auth.NewHandler(svc, policy, base.String(), auth.NewIPLimiter())
	if err != nil {
		t.Fatal("handler construction failed")
	}
	mux.HandleFunc("/auth/login", handler.Login)
	mux.HandleFunc("/auth/logout", handler.Logout)
	if policy == auth.ProductionHTTPS {
		server.StartTLS()
	} else {
		server.Start()
	}
	client := server.Client()
	t.Cleanup(client.CloseIdleConnections)
	client.Timeout = 5 * time.Second
	client.Jar, err = cookiejar.New(nil)
	if err != nil {
		t.Fatal("cookie jar setup failed")
	}
	return authHTTP{client, base, svc}
}

func (a authHTTP) post(t *testing.T, path, origin, body string, status int, want string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(operationContext(t), "POST", a.base.String()+"/auth/"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal("request creation failed")
	}
	req.Header.Set("Origin", origin)
	if path == "login" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.client.Do(req)
	if err != nil {
		t.Fatal("auth HTTP request failed")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || string(data) != want || resp.StatusCode != status || resp.Header.Get("Cache-Control") != "no-store" ||
		(status != 204 && resp.Header.Get("Content-Type") != "application/json") {
		t.Fatalf("unexpected HTTP response, status %d, want %d", resp.StatusCode, status)
	}
	if status >= 400 && len(resp.Header.Values("Set-Cookie")) != 0 {
		t.Fatal("failed request changed cookies")
	}
	return resp
}

func loginJSON(email, password string) string {
	return fmt.Sprintf(`{"email":%q,"password":%q}`, email, password)
}

func TestAuthHandlerLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name, cookie string
		policy       auth.CookiePolicy
	}{
		{"HTTPS", "__Host-clinicops_session", auth.ProductionHTTPS}, {"HTTP", "clinicops_session", auth.DevelopmentHTTP},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := servicePool(t)
			id, email := serviceStaff(t, pool, true)
			// A future jar expiry relative to the real client clock, with fractional seconds.
			created := time.Now().UTC().Truncate(time.Second).Add(123456 * time.Microsecond)
			var clock atomic.Int64
			clock.Store(created.UnixMicro())
			a := newAuthHTTP(t, pool, tc.policy, func() time.Time { return time.UnixMicro(clock.Load()) })
			origin := a.base.String()
			resp := a.post(t, "login", origin, loginJSON(email, servicePassword), 200, fmt.Sprintf(`{"id":%d,"role":"staff"}`, id))
			cookies := resp.Cookies()
			jar := a.client.Jar.Cookies(a.base)
			if len(resp.Header.Values("Set-Cookie")) != 1 || len(cookies) != 1 || len(jar) != 1 {
				t.Fatal("expected one stored cookie")
			}
			c := cookies[0]
			if c.Name != tc.cookie || c.Value != jar[0].Value || c.Secure != (tc.policy == auth.ProductionHTTPS) ||
				!c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Domain != "" || c.Path != "/" ||
				c.MaxAge != 0 || !c.Expires.Equal(created.Add(8*time.Hour).Truncate(time.Second)) {
				t.Fatal("unexpected session cookie or expiry")
			}
			for key, values := range resp.Header {
				if key != "Set-Cookie" && strings.Contains(strings.Join(values, ""), c.Value) {
					t.Fatal("token exposed outside cookie")
				}
			}
			principal, err := a.service.ValidateSession(operationContext(t), c.Value)
			if err != nil || principal != (auth.Principal{StaffID: id, Role: "staff"}) {
				t.Fatal("issued credential did not validate")
			}
			digest := checkIssuedSession(t, pool, auth.LoginResult{Principal: principal, Token: c.Value, ExpiresAt: created.Add(8 * time.Hour)}, id, created)
			t.Log("200, one cookie, matching PostgreSQL digest, exact eight-hour lifetime, second-precision expiry")
			a.post(t, "logout", "https://other.invalid", "", 403, `{"error":"forbidden"}`)
			requireRevocation(t, pool, digest, time.Time{})
			revoked := created.Add(time.Minute)
			clock.Store(revoked.UnixMicro())
			for attempt := range 2 {
				if attempt == 1 {
					// Replay a captured synthetic credential at a later timestamp.
					clock.Add(time.Minute.Microseconds())
					a.client.Jar.SetCookies(a.base, cookies)
				}
				resp = a.post(t, "logout", origin, "", 204, "")
				deleted := resp.Cookies()
				if len(deleted) != 1 || deleted[0].Name != tc.cookie || deleted[0].MaxAge != -1 || len(a.client.Jar.Cookies(a.base)) != 0 {
					t.Fatal("session cookie was not deleted")
				}
				requireRevocation(t, pool, digest, revoked)
				if _, err := a.service.ValidateSession(operationContext(t), c.Value); err != auth.ErrInvalidSession {
					t.Fatal("revoked credential validated")
				}
			}
			t.Log("204 twice, unchanged database revocation, captured credential rejected")
		})
	}
}

func TestAuthHandlerRejections(t *testing.T) {
	pool := servicePool(t)
	id, email := serviceStaff(t, pool, true)
	inactive, disabled := authStaff(t, pool, false)
	corrupt, bad := authStaff(t, pool, true)
	a := newAuthHTTP(t, pool, auth.ProductionHTTPS, nil)
	origin := a.base.String()
	a.post(t, "login", "https://other.invalid", loginJSON(email, servicePassword), 403, `{"error":"forbidden"}`)
	a.post(t, "login", origin, `{"email":null}`, 400, `{"error":"invalid request"}`)
	for _, body := range []string{
		loginJSON(email, "wrong"),
		loginJSON("unknown@example.invalid", servicePassword),
		loginJSON(disabled, servicePassword),
		loginJSON(bad, servicePassword),
	} {
		a.post(t, "login", origin, body, 401, `{"error":"invalid credentials"}`)
	}
	for _, staff := range []int64{id, inactive, corrupt} {
		requireSessionCount(t, pool, staff, 0)
	}
}

func TestAuthHandlerUnavailable(t *testing.T) {
	pool := servicePool(t)
	id, email := serviceStaff(t, pool, true)
	cfg := pool.Config()
	cfg.ConnConfig.DialFunc = func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("isolated dial failure")
	}
	unavailable, err := pgxpool.NewWithConfig(operationContext(t), cfg)
	if err != nil {
		t.Fatal("could not create isolated pool")
	}
	t.Cleanup(unavailable.Close)
	a := newAuthHTTP(t, unavailable, auth.ProductionHTTPS, nil)
	origin := a.base.String()
	const failure = `{"error":"service unavailable"}`
	a.post(t, "login", origin, loginJSON(email, servicePassword), 503, failure)
	requireSessionCount(t, pool, id, 0)
	// A malformed credential must not touch the unreachable database.
	const name = "__Host-clinicops_session"
	a.client.Jar.SetCookies(a.base, []*http.Cookie{{Name: name, Value: "bad", Path: "/", Secure: true}})
	a.post(t, "logout", origin, "", 204, "")
	token, digest, err := auth.GenerateSessionToken()
	if err != nil {
		t.Fatal("token fixture failed")
	}
	if _, err := auth.NewRepository(pool).CreateSession(operationContext(t), id, digest, authTime, authTime.Add(8*time.Hour)); err != nil {
		t.Fatal("session fixture failed")
	}
	a.client.Jar.SetCookies(a.base, []*http.Cookie{{Name: name, Value: token, Path: "/", Secure: true}})
	a.post(t, "logout", origin, "", 503, failure)
	if jar := a.client.Jar.Cookies(a.base); len(jar) != 1 || jar[0].Value != token {
		t.Fatal("failed logout cleared credential")
	}
	requireRevocation(t, pool, digest, time.Time{})
	if unavailable.Stat().AcquiredConns() != 0 {
		t.Fatal("failure fixture retained connections")
	}
}

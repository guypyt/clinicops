package app_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clinicops/api/internal/app"
	"clinicops/api/internal/auth"
)

type routeService struct {
	logins, logouts, validations int
	err                          error
}

func (s *routeService) Login(context.Context, string, string) (auth.LoginResult, error) {
	s.logins++
	return auth.LoginResult{Principal: auth.Principal{StaffID: 42, Role: "staff"}, Token: routeToken, ExpiresAt: time.Unix(2000000000, 0)}, nil
}

func (s *routeService) Logout(context.Context, string) error { s.logouts++; return nil }

func (s *routeService) ValidateSession(_ context.Context, token string) (auth.Principal, error) {
	s.validations++
	if token != routeToken {
		return auth.Principal{}, auth.ErrInvalidSession
	}
	return auth.Principal{StaffID: 42, Role: "staff"}, s.err
}

const routeToken = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
const routerOrigin = "http://localhost:3000"

func testRouter(t *testing.T, db interface{ Ping(context.Context) error }, svc *routeService) *http.ServeMux {
	t.Helper()
	router, err := app.NewRouter(db, svc, auth.DevelopmentHTTP, routerOrigin, auth.NewIPLimiter())
	if err != nil {
		t.Fatal(err)
	}
	return router
}

func TestAuthenticationRouter(t *testing.T) {
	if mux, err := app.NewRouter(nil, nil, auth.DevelopmentHTTP, routerOrigin, auth.NewIPLimiter()); err == nil || mux != nil {
		t.Fatal("missing auth dependencies accepted")
	}
	const valid = "clinicops_session=" + routeToken
	for _, tc := range []struct {
		name, method, path, cookie, origin string
		err                                error
		status, login, logout, validate    int
	}{
		{"public health", "GET", "/healthz", valid, "", nil, 200, 0, 0, 0},
		{"public readiness", "GET", "/readyz", valid, "", nil, 200, 0, 0, 0},
		{"unknown", "GET", "/unknown", valid, "", nil, 404, 0, 0, 0},
		{"login", "POST", "/auth/login", "", routerOrigin, nil, 200, 1, 0, 0},
		{"login origin", "POST", "/auth/login", "", "", nil, 403, 0, 0, 0},
		{"login method", "GET", "/auth/login", "", "", nil, 405, 0, 0, 0},
		{"logout", "POST", "/auth/logout", valid, routerOrigin, nil, 204, 0, 1, 0},
		{"logout absent", "POST", "/auth/logout", "", routerOrigin, nil, 204, 0, 0, 0},
		{"logout origin", "POST", "/auth/logout", valid, "", nil, 403, 0, 0, 0},
		{"logout method", "GET", "/auth/logout", valid, "", nil, 405, 0, 0, 0},
		{"valid", "GET", "/auth/me", valid, "", nil, 200, 0, 0, 1},
		{"missing", "GET", "/auth/me", "", "", nil, 401, 0, 0, 0},
		{"invalid", "GET", "/auth/me", valid, "", auth.ErrInvalidSession, 401, 0, 0, 1},
		{"unavailable", "GET", "/auth/me", valid, "", auth.ErrAuthUnavailable, 503, 0, 0, 1},
		{"post", "POST", "/auth/me", valid, "", nil, 405, 0, 0, 0},
		{"head", "HEAD", "/auth/me", valid, "", nil, 405, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &routeService{err: tc.err}
			router := testRouter(t, pingFunc(func(context.Context) error { return nil }), svc)
			r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{"email":"x","password":"p"}`))
			r.Header.Set("Content-Type", "application/json")
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			if tc.cookie != "" {
				r.Header.Set("Cookie", tc.cookie)
			}
			w := httptest.NewRecorder()
			router.ServeHTTP(w, r)
			h := w.Result().Header
			if w.Code != tc.status || svc.logins != tc.login || svc.logouts != tc.logout || svc.validations != tc.validate {
				t.Fatalf("status %d or incorrect service call count", w.Code)
			}
			if !strings.HasPrefix(tc.path, "/auth/") {
				return
			}
			if h.Get("Cache-Control") != "no-store" || (tc.status != 204 && h.Get("Content-Type") != "application/json") {
				t.Fatal("response headers missing")
			}
			if tc.status == 405 {
				want := "POST"
				if tc.path == "/auth/me" {
					want = "GET"
				}
				if h.Get("Allow") != want {
					t.Fatal("wrong Allow")
				}
			}
			if tc.path == "/auth/me" && (len(h.Values("Set-Cookie")) != 0 || (tc.status == 200 && w.Body.String() != `{"id":42,"role":"staff"}`)) {
				t.Fatal("unexpected identity response")
			}
		})
	}
}

func TestHealthRouter(t *testing.T) {
	router := testRouter(t, nil, &routeService{})
	tests := []struct {
		method     string
		path       string
		wantStatus int
	}{
		{method: http.MethodPost, path: "/healthz", wantStatus: http.StatusMethodNotAllowed},
		{method: http.MethodPost, path: "/readyz", wantStatus: http.StatusMethodNotAllowed},
		{method: http.MethodGet, path: "/unknown", wantStatus: http.StatusNotFound},
	}

	for _, tt := range tests {
		t.Run(tt.method+tt.path, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, nil)
			rec := httptest.NewRecorder()

			router.ServeHTTP(rec, req)

			if got := rec.Code; got != tt.wantStatus {
				t.Errorf("status code = %d, want %d", got, tt.wantStatus)
			}
		})
	}
}

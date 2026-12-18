//go:build integration

package integration_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"clinicops/api/internal/app"
	"clinicops/api/internal/auth"
)

func TestProbeRoutes(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		path       string
		closePool  bool
		wantCode   int
		wantStatus string
	}{
		{name: "health with open pool", method: http.MethodGet, path: "/healthz", wantCode: http.StatusOK, wantStatus: "ok"},
		{name: "readiness with open pool", method: http.MethodGet, path: "/readyz", wantCode: http.StatusOK, wantStatus: "ready"},
		{name: "health with closed pool", method: http.MethodGet, path: "/healthz", closePool: true, wantCode: http.StatusOK, wantStatus: "ok"},
		{name: "readiness with closed pool", method: http.MethodGet, path: "/readyz", closePool: true, wantCode: http.StatusServiceUnavailable, wantStatus: "unavailable"},
		{name: "unsupported readiness method", method: http.MethodPost, path: "/readyz", wantCode: http.StatusMethodNotAllowed},
		{name: "unknown route", method: http.MethodGet, path: "/unknown", wantCode: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pool := runtimePool(t)
			service := auth.NewService(pool, integrationGate(t), auth.NewLoginRateLimiter(), nil)
			router, err := app.NewRouter(pool, service, auth.DevelopmentHTTP, "http://localhost:3000", auth.NewIPLimiter())
			if err != nil {
				t.Fatal(err)
			}
			if tt.closePool {
				pool.Close()
			}

			req := httptest.NewRequestWithContext(operationContext(t), tt.method, tt.path, nil)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			res := rec.Result()
			defer res.Body.Close()

			if res.StatusCode != tt.wantCode {
				t.Errorf("HTTP status = %d, want %d", res.StatusCode, tt.wantCode)
			}
			if tt.wantStatus == "" {
				return
			}
			if got := res.Header.Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", got)
			}
			body, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatal("could not read probe response")
			}
			var payload map[string]any
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Fatal("probe response is not a JSON object")
			}
			if payload["status"] != tt.wantStatus {
				t.Errorf("expected JSON field status to equal %q", tt.wantStatus)
			}
		})
	}
}

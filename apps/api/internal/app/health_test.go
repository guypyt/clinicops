package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealthEndpoint(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()

	testRouter(t, nil, &routeService{}).ServeHTTP(rec, req)
	assertStatusResponse(t, rec.Result(), http.StatusOK, "ok")
}

func assertStatusResponse(t *testing.T, result *http.Response, wantCode int, wantStatus string) {
	t.Helper()
	defer result.Body.Close()

	if got := result.StatusCode; got != wantCode {
		t.Errorf("status code = %d, want %d", got, wantCode)
	}

	if got, want := result.Header.Get("Content-Type"), "application/json"; got != want {
		t.Errorf("Content-Type = %q, want %q", got, want)
	}

	body, err := io.ReadAll(result.Body)
	if err != nil {
		t.Fatal(err)
	}
	var response map[string]json.RawMessage
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatalf("decode response JSON: %v", err)
	}

	rawStatus, found := response["status"]
	if !found {
		t.Fatal("response JSON missing status field")
	}
	var status string
	if err := json.Unmarshal(rawStatus, &status); err != nil {
		t.Fatalf("decode response status: %v", err)
	}
	if status != wantStatus {
		t.Errorf("response status = %q, want %q", status, wantStatus)
	}
}

type pingFunc func(context.Context) error

func (f pingFunc) Ping(ctx context.Context) error {
	return f(ctx)
}

func TestReadinessEndpoint(t *testing.T) {
	tests := []struct {
		name       string
		pingErr    error
		canceled   bool
		wantCode   int
		wantStatus string
	}{
		{name: "ready", wantCode: http.StatusOK, wantStatus: "ready"},
		{name: "database unavailable", pingErr: errors.New("ping failed"), wantCode: http.StatusServiceUnavailable, wantStatus: "unavailable"},
		{name: "request canceled", canceled: true, wantCode: http.StatusServiceUnavailable, wantStatus: "unavailable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tt.canceled {
				cancel()
			}
			called := false
			pinger := pingFunc(func(ctx context.Context) error {
				called = true
				if _, ok := ctx.Deadline(); !ok {
					t.Error("database ping has no deadline")
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				return tt.pingErr
			})
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/readyz", nil)
			rec := httptest.NewRecorder()
			testRouter(t, pinger, &routeService{}).ServeHTTP(rec, req)
			if !called {
				t.Error("readiness did not ping the database")
			}
			assertStatusResponse(t, rec.Result(), tt.wantCode, tt.wantStatus)
		})
	}
}

func TestReadinessEndpointWithoutDatabase(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	rec := httptest.NewRecorder()

	testRouter(t, nil, &routeService{}).ServeHTTP(rec, req)
	assertStatusResponse(t, rec.Result(), http.StatusServiceUnavailable, "unavailable")
}

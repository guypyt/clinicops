package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHealthEndpoint(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()

	newRouter(nil).ServeHTTP(rec, req)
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

func TestHealthRouter(t *testing.T) {
	router := newRouter(nil)
	tests := []struct {
		method     string
		path       string
		wantStatus int
	}{
		{method: http.MethodPost, path: "/healthz", wantStatus: http.StatusMethodNotAllowed},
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
			newRouter(pinger).ServeHTTP(rec, req)
			if !called {
				t.Error("readiness did not ping the database")
			}
			assertStatusResponse(t, rec.Result(), tt.wantCode, tt.wantStatus)
		})
	}
}

func TestShutdownDrainsActiveReadinessRequest(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	pinger := pingFunc(func(ctx context.Context) error {
		close(started)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	server := &http.Server{Handler: newRouter(pinger)}
	draining := make(chan struct{})
	server.RegisterOnShutdown(func() { close(draining) })
	runCtx, stop := context.WithCancel(t.Context())
	defer stop()
	stopped := make(chan error, 1)
	go func() { stopped <- serve(runCtx, server, listener) }()

	client := &http.Client{Timeout: 5 * time.Second}
	response := make(chan *http.Response, 1)
	clientErr := make(chan error, 1)
	go func() {
		res, err := client.Get("http://" + listener.Addr().String() + "/readyz")
		if err != nil {
			clientErr <- err
			return
		}
		response <- res
	}()
	deadline, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	select {
	case <-started:
	case err := <-clientErr:
		t.Fatal(err)
	case <-deadline.Done():
		t.Fatal("request did not reach the database ping")
	}
	stop()
	select {
	case <-draining:
	case <-deadline.Done():
		t.Fatal("server did not start draining")
	}
	select {
	case err := <-stopped:
		t.Fatalf("server returned before the active request finished: %v", err)
	default:
	}
	close(release)
	select {
	case res := <-response:
		assertStatusResponse(t, res, http.StatusOK, "ready")
	case err := <-clientErr:
		t.Fatal(err)
	case <-deadline.Done():
		t.Fatal("active request did not complete")
	}
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatalf("shutdown: %v", err)
		}
	case <-deadline.Done():
		t.Fatal("server did not exit after the active request finished")
	}
}

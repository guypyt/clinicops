package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealthHandler(t *testing.T) {
	req := httptest.NewRequest(
		http.MethodGet, "/healthz", nil,
	)
	rec := httptest.NewRecorder()

	healthHandler(rec, req)
	result := rec.Result()
	defer result.Body.Close()

	if got, want := result.StatusCode, http.StatusOK; got != want {
		t.Errorf("status code = %d, want %d", got, want)
	}

	if got, want := result.Header.Get("Content-Type"), "application/json"; got != want {
		t.Errorf("Content-Type = %q, want %q", got, want)
	}

	var response map[string]string
	if err := json.NewDecoder(result.Body).Decode(&response); err != nil {
		t.Fatalf("decode response JSON: %v", err)
	}

	if got, want := response["status"], "ok"; got != want {
		t.Errorf("response status = %q, want %q", got, want)
	}
}

func TestHealthRouter(t *testing.T) {
	router := newRouter()
	tests := []struct {
		method     string
		path       string
		wantStatus int
	}{
		{method: http.MethodGet, path: "/healthz", wantStatus: http.StatusOK},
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

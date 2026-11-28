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

	// TODO 1: Assert status code
	if got, want := rec.Code, http.StatusOK; got != want {
		t.Errorf("status code = %d, want %d", got, want)
	}

	// TODO 2: Assert Content-Type
	if got, want := rec.Header().Get("Content-Type"), "application/json"; got != want {
		t.Errorf("Content-Type = %q, want %q", got, want)
	}

	// TODO 3: Decode JSON and check error
	var response healthResponse
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatalf("decode response JSON: %v", err)
	}

	// TODO 4: Assert response status
	if got, want := response.Status, "ok"; got != want {
		t.Errorf("response status = %q, want %q", got, want)
	}
}

func TestHealthRouter(t *testing.T) {
	router := newRouter()
	tests := []struct {
		method     string
		wantStatus int
	}{
		{method: http.MethodGet, wantStatus: http.StatusOK},
		{method: http.MethodPost, wantStatus: http.StatusMethodNotAllowed},
	}

	for _, tt := range tests {
		t.Run(tt.method, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, "/healthz", nil)
			rec := httptest.NewRecorder()

			router.ServeHTTP(rec, req)

			if got := rec.Code; got != tt.wantStatus {
				t.Errorf("status code = %d, want %d", got, tt.wantStatus)
			}
		})
	}
}

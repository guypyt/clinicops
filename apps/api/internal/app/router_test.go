package app_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"clinicops/api/internal/app"
)

func TestHealthRouter(t *testing.T) {
	router := app.NewRouter(nil)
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

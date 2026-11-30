package app

import "net/http"

// NewRouter registers the API's HTTP routes.
func NewRouter(db databasePinger) *http.ServeMux {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", healthHandler)
	mux.HandleFunc("GET /readyz", readinessHandler(db))

	return mux
}

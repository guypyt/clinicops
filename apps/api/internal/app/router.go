package app

import (
	"io"
	"net/http"

	"clinicops/api/internal/auth"
)

type authenticationService interface {
	auth.LoginService
	auth.SessionValidator
}

// NewRouter registers the API's HTTP routes.
func NewRouter(db databasePinger, service authenticationService, policy auth.CookiePolicy, origin string, ips *auth.IPLimiter) (*http.ServeMux, error) {
	handler, err := auth.NewHandler(service, policy, origin, ips)
	if err != nil {
		return nil, err
	}
	middleware, err := auth.NewMiddleware(service, policy)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", healthHandler)
	mux.HandleFunc("GET /readyz", readinessHandler(db))

	mux.HandleFunc("/auth/login", handler.Login)
	mux.HandleFunc("/auth/logout", handler.Logout)
	me := middleware.RequireAuth(http.HandlerFunc(handler.Me))
	// A ServeMux GET pattern would also authenticate HEAD requests.
	mux.HandleFunc("/auth/me", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Allow", http.MethodGet)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusMethodNotAllowed)
			if r.Method != http.MethodHead {
				_, _ = io.WriteString(w, `{"error":"method not allowed"}`)
			}
			return
		}
		me.ServeHTTP(w, r)
	})
	return mux, nil
}

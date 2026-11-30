package app

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

const readinessPingTimeout = 2 * time.Second

type statusResponse struct {
	Status string `json:"status"`
}

type databasePinger interface {
	Ping(ctx context.Context) error
}

func writeStatusJSON(w http.ResponseWriter, statusCode int, status string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(statusResponse{Status: status})
}

func healthHandler(w http.ResponseWriter, r *http.Request) {
	writeStatusJSON(w, http.StatusOK, "ok")
}

func readinessHandler(db databasePinger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if db == nil {
			writeStatusJSON(w, http.StatusServiceUnavailable, "unavailable")
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), readinessPingTimeout)
		defer cancel()

		if err := db.Ping(ctx); err != nil {
			writeStatusJSON(w, http.StatusServiceUnavailable, "unavailable")
			return
		}

		writeStatusJSON(w, http.StatusOK, "ready")
	}
}

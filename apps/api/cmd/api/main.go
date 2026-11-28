package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"clinicops/api/internal/config"
	"clinicops/api/internal/database"
)

const (
	readinessPingTimeout = 2 * time.Second
	readHeaderTimeout    = 5 * time.Second
	shutdownTimeout      = 10 * time.Second
)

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

func newRouter(db databasePinger) *http.ServeMux {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", healthHandler)
	mux.HandleFunc("GET /readyz", readinessHandler(db))

	return mux
}

func run(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	pool, err := database.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("init database pool: %w", err)
	}
	defer pool.Close()

	addr := fmt.Sprintf(":%d", cfg.HTTPPort)
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", addr, err)
	}
	server := &http.Server{
		Handler:           newRouter(pool),
		ReadHeaderTimeout: readHeaderTimeout,
	}
	log.Printf("starting HTTP server on %s (env=%s)", listener.Addr(), cfg.AppEnv)
	return serve(ctx, server, listener)
}

func serve(ctx context.Context, server *http.Server, listener net.Listener) error {
	serverErr := make(chan error, 1)
	go func() {
		serverErr <- server.Serve(listener)
	}()

	select {
	case err := <-serverErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("http server failed: %w", err)
		}
		return nil

	case <-ctx.Done():
		log.Println("shutting down HTTP server gracefully")

		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()

		if err := server.Shutdown(shutdownCtx); err != nil {
			closeErr := server.Close()
			if closeErr != nil && !errors.Is(closeErr, http.ErrServerClosed) {
				return fmt.Errorf("http server graceful shutdown failed: %w (force close error: %v)", err, closeErr)
			}
			return fmt.Errorf("http server graceful shutdown failed: %w", err)
		}

		if err := <-serverErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("http server stopped with error: %w", err)
		}

		return nil
	}
}

func main() {
	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)

	err := run(ctx)
	stop()

	if err != nil {
		log.Fatal(err)
	}
}

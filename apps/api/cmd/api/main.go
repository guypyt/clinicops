package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"clinicops/api/internal/app"
	"clinicops/api/internal/auth"
	"clinicops/api/internal/config"
	"clinicops/api/internal/database"
)

const (
	readHeaderTimeout = 5 * time.Second
	shutdownTimeout   = 10 * time.Second
)

func run(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	gate, err := auth.NewHashGate(cfg.AuthHashConcurrency)
	if err != nil {
		return err
	}
	accounts, ips := auth.NewLoginRateLimiter(), auth.NewIPLimiter()
	pool, err := database.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("init database pool: %w", err)
	}
	defer pool.Close()

	// NewService owns the pool-scoped repository and binds a new one per transaction.
	service := auth.NewService(pool, gate, accounts, nil)
	router, err := app.NewRouter(pool, service, cfg.CookiePolicy, cfg.AuthTrustedOrigin, ips)
	if err != nil {
		return fmt.Errorf("init authentication: %w", err)
	}

	addr := fmt.Sprintf(":%d", cfg.HTTPPort)
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", addr, err)
	}
	server := &http.Server{
		Handler:           router,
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

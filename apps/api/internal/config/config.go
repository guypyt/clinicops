package config

import (
	"errors"
	"os"
	"strconv"
	"strings"

	"clinicops/api/internal/auth"
)

const (
	defaultAppEnv   = "development"
	defaultHTTPPort = 8080
	minHTTPPort     = 1
	maxHTTPPort     = 65535
)

type Config struct {
	AppEnv              string
	HTTPPort            int
	DatabaseURL         string
	AuthTrustedOrigin   string
	AuthHashConcurrency int
	CookiePolicy        auth.CookiePolicy
}

func Load() (Config, error) {
	appEnv := os.Getenv("APP_ENV")
	if appEnv == "" {
		appEnv = defaultAppEnv
	}

	switch appEnv {
	case "development", "test", "production":
	default:
		return Config{}, errors.New("invalid APP_ENV")
	}

	httpPort := defaultHTTPPort
	if rawPort := os.Getenv("HTTP_PORT"); rawPort != "" {
		parsedPort, err := strconv.Atoi(rawPort)
		if err != nil {
			return Config{}, errors.New("invalid HTTP_PORT")
		}
		if parsedPort < minHTTPPort || parsedPort > maxHTTPPort {
			return Config{}, errors.New("HTTP_PORT must be between 1 and 65535")
		}
		httpPort = parsedPort
	}

	databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if databaseURL == "" {
		return Config{}, errors.New("DATABASE_URL is required and must not be empty")
	}

	policy, maxHashes := auth.DevelopmentHTTP, 4
	origin, hasOrigin := os.LookupEnv("AUTH_TRUSTED_ORIGIN")
	if appEnv == "production" {
		policy, maxHashes = auth.ProductionHTTPS, 2
	} else if !hasOrigin {
		origin = "http://localhost:3000"
	}
	if _, ok := auth.ParseTrustedOrigin(origin, policy); !ok {
		return Config{}, errors.New("invalid AUTH_TRUSTED_ORIGIN")
	}
	hashes := maxHashes
	if raw, ok := os.LookupEnv("AUTH_HASH_CONCURRENCY"); ok {
		// All supported values are exactly one ASCII digit.
		if len(raw) != 1 || raw[0] < '1' || raw[0] > '0'+byte(maxHashes) {
			return Config{}, errors.New("invalid AUTH_HASH_CONCURRENCY")
		}
		hashes = int(raw[0] - '0')
	}

	return Config{
		AppEnv:              appEnv,
		HTTPPort:            httpPort,
		DatabaseURL:         databaseURL,
		AuthTrustedOrigin:   origin,
		AuthHashConcurrency: hashes,
		CookiePolicy:        policy,
	}, nil
}

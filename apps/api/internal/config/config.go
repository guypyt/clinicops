package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

const (
	defaultAppEnv   = "development"
	defaultHTTPPort = 8080
	minHTTPPort     = 1
	maxHTTPPort     = 65535
)

type Config struct {
	AppEnv      string
	HTTPPort    int
	DatabaseURL string
}

func Load() (Config, error) {
	appEnv := os.Getenv("APP_ENV")
	if appEnv == "" {
		appEnv = defaultAppEnv
	}

	switch appEnv {
	case "development", "test", "production":
	default:
		return Config{}, fmt.Errorf("invalid APP_ENV %q: must be development, test, or production", appEnv)
	}

	httpPort := defaultHTTPPort
	if rawPort := os.Getenv("HTTP_PORT"); rawPort != "" {
		parsedPort, err := strconv.Atoi(rawPort)
		if err != nil {
			return Config{}, fmt.Errorf("invalid HTTP_PORT %q: must be a valid integer", rawPort)
		}
		if parsedPort < minHTTPPort || parsedPort > maxHTTPPort {
			return Config{}, fmt.Errorf("invalid HTTP_PORT %d: must be between %d and %d", parsedPort, minHTTPPort, maxHTTPPort)
		}
		httpPort = parsedPort
	}

	databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if databaseURL == "" {
		return Config{}, errors.New("DATABASE_URL is required and must not be empty")
	}

	return Config{
		AppEnv:      appEnv,
		HTTPPort:    httpPort,
		DatabaseURL: databaseURL,
	}, nil
}

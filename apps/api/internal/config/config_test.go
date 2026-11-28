package config

import (
	"strings"
	"testing"
)

func TestLoad(t *testing.T) {
	const dbURL = "postgres://localhost/clinicops_test"
	tests := []struct {
		name              string
		appEnv, port, url string
		want              Config
		errField          string
	}{
		{name: "defaults", url: dbURL, want: Config{AppEnv: "development", HTTPPort: 8080, DatabaseURL: dbURL}},
		{name: "explicit development", appEnv: "development", url: dbURL, want: Config{AppEnv: "development", HTTPPort: 8080, DatabaseURL: dbURL}},
		{name: "test and minimum port", appEnv: "test", port: "1", url: " " + dbURL + " ", want: Config{AppEnv: "test", HTTPPort: 1, DatabaseURL: dbURL}},
		{name: "production and maximum port", appEnv: "production", port: "65535", url: dbURL, want: Config{AppEnv: "production", HTTPPort: 65535, DatabaseURL: dbURL}},
		{name: "unknown environment", appEnv: "other", url: dbURL, errField: "APP_ENV"},
		{name: "invalid port", port: "abc", url: dbURL, errField: "HTTP_PORT"},
		{name: "port below minimum", port: "0", url: dbURL, errField: "HTTP_PORT"},
		{name: "port above maximum", port: "65536", url: dbURL, errField: "HTTP_PORT"},
		{name: "missing database URL", errField: "DATABASE_URL"},
		{name: "blank database URL", url: " \t ", errField: "DATABASE_URL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("APP_ENV", tt.appEnv)
			t.Setenv("HTTP_PORT", tt.port)
			t.Setenv("DATABASE_URL", tt.url)
			got, err := Load()
			if tt.errField != "" {
				if err == nil || !strings.Contains(err.Error(), tt.errField) {
					t.Fatalf("expected configuration error for %s, got %v", tt.errField, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("loaded config = %+v, want %+v", got, tt.want)
			}
		})
	}
}

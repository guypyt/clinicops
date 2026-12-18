package config

import (
	"os"
	"strings"
	"testing"

	"clinicops/api/internal/auth"
)

func unset(t *testing.T, key string) {
	t.Helper()
	t.Setenv(key, "")
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
}

func TestAuthConfig(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/clinicops_test")
	t.Setenv("HTTP_PORT", "8080")
	const local = "http://localhost:3000"
	const prod = "https://clinic.example"
	for _, tc := range []struct {
		name, env, origin, capacity string
		want                        int
		field                       string
	}{
		{"development", "development", "unset", "unset", 4, ""},
		{"test", "test", "unset", "unset", 4, ""},
		{"production", "production", prod, "unset", 2, ""},
		{"development override", "development", "http://127.0.0.1:8081", "1", 1, ""},
		{"test override", "test", local, "3", 3, ""},
		{"test maximum", "test", local, "4", 4, ""},
		{"production override", "production", prod, "1", 1, ""},
		{"production maximum", "production", prod, "2", 2, ""},
		{"missing production origin", "production", "unset", "2", 0, "AUTH_TRUSTED_ORIGIN"},
		{"production HTTP", "production", local, "2", 0, "AUTH_TRUSTED_ORIGIN"},
		{"empty origin", "development", "", "unset", 0, "AUTH_TRUSTED_ORIGIN"},
		{"invalid origin", "test", local + "/", "4", 0, "AUTH_TRUSTED_ORIGIN"},
		{"origin credentials", "production", "https://private@example.invalid", "2", 0, "AUTH_TRUSTED_ORIGIN"},
		{"production three", "production", prod, "3", 0, "AUTH_HASH_CONCURRENCY"},
		{"production four", "production", prod, "4", 0, "AUTH_HASH_CONCURRENCY"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("APP_ENV", tc.env)
			for key, value := range map[string]string{"AUTH_TRUSTED_ORIGIN": tc.origin, "AUTH_HASH_CONCURRENCY": tc.capacity} {
				if value == "unset" {
					unset(t, key)
				} else {
					t.Setenv(key, value)
				}
			}
			cfg, err := Load()
			if tc.field != "" {
				if err == nil || err.Error() != "invalid "+tc.field {
					t.Fatal("expected fixed configuration error")
				}
				return
			}
			wantOrigin, policy := tc.origin, auth.DevelopmentHTTP
			if wantOrigin == "unset" {
				wantOrigin = local
			}
			if tc.env == "production" {
				policy = auth.ProductionHTTPS
			}
			if err != nil || cfg.AuthTrustedOrigin != wantOrigin || cfg.CookiePolicy != policy || cfg.AuthHashConcurrency != tc.want {
				t.Fatal("wrong authentication policy")
			}
		})
	}
	t.Setenv("APP_ENV", "development")
	unset(t, "AUTH_TRUSTED_ORIGIN")
	for _, raw := range []string{"", "-1", "0", "5", "04", "+1", " 1", "1 ", "2.0", "1e0", "０", "abc", "999999999999999999999"} {
		t.Setenv("AUTH_HASH_CONCURRENCY", raw)
		if _, err := Load(); err == nil || err.Error() != "invalid AUTH_HASH_CONCURRENCY" {
			t.Fatal("invalid concurrency accepted or disclosed")
		}
	}
}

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
			unset(t, "AUTH_HASH_CONCURRENCY")
			unset(t, "AUTH_TRUSTED_ORIGIN")
			tt.want.AuthTrustedOrigin = "http://localhost:3000"
			tt.want.AuthHashConcurrency = 4
			tt.want.CookiePolicy = auth.DevelopmentHTTP
			if tt.appEnv == "production" {
				t.Setenv("AUTH_TRUSTED_ORIGIN", "https://clinic.example")
				tt.want.AuthTrustedOrigin = "https://clinic.example"
				tt.want.AuthHashConcurrency = 2
				tt.want.CookiePolicy = auth.ProductionHTTPS
			}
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

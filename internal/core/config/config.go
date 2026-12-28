// Package config loads application configuration from the environment.
package config

import (
	"os"
	"strconv"
)

// Config holds all runtime configuration for the llmp2 binary.
type Config struct {
	ListenAddr    string // HTTP listen address
	SessionSecret string // HMAC secret for session tokens; must be set in production
	DataDir       string // directory for persistent stores

	// Bootstrap admin (local-db provider): created on start if no user exists.
	AdminEmail    string
	AdminPassword string

	// Optional env seed for one provider; empty = no seed (providers are
	// created via the admin API instead).
	UpstreamBaseURL string
	UpstreamAPIKey  string
	UpstreamModels  []string

	WebDir string // web root with apps/, vendor/ and packages/ (no build step)
}

// FromEnv builds a Config from environment variables with defaults.
func FromEnv() Config {
	return Config{
		ListenAddr:      envOr("LLMP2_LISTEN_ADDR", ":8080"),
		SessionSecret:   envOr("LLMP2_SESSION_SECRET", "dev-secret-change-me"),
		DataDir:         envOr("LLMP2_DATA_DIR", "./data"),
		AdminEmail:      envOr("LLMP2_ADMIN_EMAIL", "admin@localhost"),
		AdminPassword:   envOr("LLMP2_ADMIN_PASSWORD", "admin"),
		UpstreamBaseURL: envOr("LLMP2_UPSTREAM_BASE_URL", ""),
		UpstreamAPIKey:  envOr("LLMP2_UPSTREAM_API_KEY", ""),
		UpstreamModels:  envList("LLMP2_UPSTREAM_MODELS", nil),
		WebDir:          envOr("LLMP2_WEB_DIR", "./web"),
	}
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envList(key string, def []string) []string {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	var out []string
	for _, part := range splitComma(v) {
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func splitComma(s string) []string {
	var parts []string
	cur := ""
	for _, r := range s {
		if r == ',' {
			parts = append(parts, cur)
			cur = ""
			continue
		}
		cur += string(r)
	}
	return append(parts, cur)
}

// envInt is kept for future numeric settings.
func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

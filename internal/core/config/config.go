// Package config loads application configuration from the environment.
package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds all runtime configuration for the llmp2 binary.
type Config struct {
	ListenAddr    string // HTTP listen address
	SessionSecret string // HMAC secret for session tokens; must be set in production
	DataDir       string // directory for persistent stores
	RootCAFile    string

	// Bootstrap admin (local-db provider): created on start if no user exists.
	AdminEmail    string
	AdminPassword string

	// Auth provider selection: "local" (default) or "ldap". Local accounts
	// always authenticate locally; external logins use the LDAP provider.
	AuthProvider string

	// LDAP identity provider settings (used when AuthProvider == "ldap").
	LDAPURL               string
	LDAPBindDN            string
	LDAPBindPassword      string
	LDAPBaseDN            string
	LDAPGroupBaseDN       string // optional, defaults to LDAPBaseDN
	LDAPUserFilter        string // default "(uid={0})", {0} = login name
	LDAPRequireGroups     []string
	LDAPGroupMode         string // "memberOf" (default) | "member"
	LDAPRoleMappings      map[string]string
	LDAPAuthorityMappings map[string]string
	LDAPCAFile            string
	LDAPStartTLS          bool
	LDAPTLSSkipVerify     bool

	// Optional env seed for one provider; empty = no seed (providers are
	// created via the admin API instead).
	UpstreamBaseURL string
	UpstreamAPIKey  string
	UpstreamModels  []string

	WebDir string // web root with apps/, vendor/ and packages/ (no build step)

	UsageRetention time.Duration
	AuditRetention time.Duration
	EventRetention time.Duration

	HealthWindow          int
	HealthFailsDown       int
	HealthFailRate        float64
	HealthSuccessesStable int
	HealthCooldown        time.Duration
}

// FromEnv builds a Config from environment variables with defaults.
func FromEnv() Config {
	groupBaseDN := envOr("LLMP2_LDAP_GROUP_BASE_DN", "")
	if groupBaseDN == "" {
		groupBaseDN = envOr("LLMP2_LDAP_BASE_DN", "")
	}
	return Config{
		ListenAddr:            envOr("LLMP2_LISTEN_ADDR", ":8080"),
		SessionSecret:         envOr("LLMP2_SESSION_SECRET", "dev-secret-change-me"),
		DataDir:               envOr("LLMP2_DATA_DIR", "./data"),
		RootCAFile:            envOr("LLMP2_ROOT_CA_FILE", ""),
		AdminEmail:            envOr("LLMP2_ADMIN_EMAIL", "admin@localhost"),
		AdminPassword:         envOr("LLMP2_ADMIN_PASSWORD", "admin"),
		AuthProvider:          envOr("LLMP2_AUTH_PROVIDER", "local"),
		LDAPURL:               envOr("LLMP2_LDAP_URL", ""),
		LDAPBindDN:            envOr("LLMP2_LDAP_BIND_DN", ""),
		LDAPBindPassword:      envOr("LLMP2_LDAP_BIND_PASSWORD", ""),
		LDAPBaseDN:            envOr("LLMP2_LDAP_BASE_DN", ""),
		LDAPGroupBaseDN:       groupBaseDN,
		LDAPUserFilter:        envOr("LLMP2_LDAP_USER_FILTER", "(uid={0})"),
		LDAPRequireGroups:     envListSep("LLMP2_LDAP_REQUIRE_GROUP", ';'),
		LDAPGroupMode:         envOr("LLMP2_LDAP_GROUP_MODE", "memberOf"),
		LDAPRoleMappings:      parseMappings(os.Getenv("LLMP2_LDAP_ROLE_MAPPINGS")),
		LDAPAuthorityMappings: parseMappings(os.Getenv("LLMP2_LDAP_AUTHORITY_MAPPINGS")),
		LDAPCAFile:            envOr("LLMP2_LDAP_CA_FILE", ""),
		LDAPStartTLS:          envBool("LLMP2_LDAP_START_TLS", false),
		LDAPTLSSkipVerify:     envBool("LLMP2_LDAP_TLS_SKIP_VERIFY", false),
		UpstreamBaseURL:       envOr("LLMP2_UPSTREAM_BASE_URL", ""),
		UpstreamAPIKey:        envOr("LLMP2_UPSTREAM_API_KEY", ""),
		UpstreamModels:        envList("LLMP2_UPSTREAM_MODELS", nil),
		WebDir:                envOr("LLMP2_WEB_DIR", "./web"),
		UsageRetention:        envDuration("LLMP2_USAGE_RETENTION", 30*24*time.Hour),
		AuditRetention:        envDuration("LLMP2_AUDIT_RETENTION", 90*24*time.Hour),
		EventRetention:        envDuration("LLMP2_EVENT_RETENTION", 90*24*time.Hour),
		HealthWindow:          envInt("LLMP2_HEALTH_WINDOW", 20),
		HealthFailsDown:       envInt("LLMP2_HEALTH_FAILS_DOWN", 5),
		HealthFailRate:        envFloat("LLMP2_HEALTH_FAIL_RATE", 0.3),
		HealthSuccessesStable: envInt("LLMP2_HEALTH_SUCCESSES_STABLE", 10),
		HealthCooldown:        envDuration("LLMP2_HEALTH_COOLDOWN", 30*time.Second),
	}
}

// envBool parses a boolean environment variable ("1", "true", "yes").
func envBool(key string, def bool) bool {
	switch os.Getenv(key) {
	case "1", "true", "yes":
		return true
	case "0", "false", "no":
		return false
	default:
		return def
	}
}

// parseMappings parses "<group-dn>=<value>;<group-dn>=<value>" pairs. The
// split happens at the LAST '=' because DNs themselves contain '='.
// Invalid pairs (no '=' or empty value) are skipped.
func parseMappings(v string) map[string]string {
	out := map[string]string{}
	for _, pair := range strings.Split(v, ";") {
		i := strings.LastIndex(pair, "=")
		if i <= 0 || i == len(pair)-1 {
			continue
		}
		out[pair[:i]] = pair[i+1:]
	}
	return out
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

// envListSep parses a separated list. DNs contain commas, so semicolon is
// used as separator for group DN lists.
func envListSep(key string, sep rune) []string {
	v := os.Getenv(key)
	if v == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(v, string(sep)) {
		if part = strings.TrimSpace(part); part != "" {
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

func envFloat(key string, def float64) float64 {
	if value := os.Getenv(key); value != "" {
		if parsed, err := strconv.ParseFloat(value, 64); err == nil && parsed > 0 {
			return parsed
		}
	}
	return def
}

func envDuration(key string, def time.Duration) time.Duration {
	if value := os.Getenv(key); value != "" {
		if parsed, err := time.ParseDuration(value); err == nil && parsed >= 0 {
			return parsed
		}
	}
	return def
}

// envInt is kept for future numeric settings.
func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return def
}

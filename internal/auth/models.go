// Package auth implements the authentication module: users, roles,
// authorities, API keys and sessions.
package auth

import (
	"strings"
	"time"
)

// Identity provider names stored on User.Provider.
const (
	ProviderLocal = "local"
	ProviderLDAP  = "ldap"
)

// providerOrLocal maps an empty provider to the local default.
func providerOrLocal(p string) string {
	if p == "" {
		return ProviderLocal
	}
	return p
}

// User is a local-db identity. Users managed by an external provider (e.g.
// LDAP) carry Provider/ExternalID and have no local password hash.
type User struct {
	ID           string    `json:"id"`
	Email        string    `json:"email"`
	PasswordHash []byte    `json:"-"`
	Authorities  []string  `json:"authorities"`
	RoleIDs      []string  `json:"role_ids"`
	Provider     string    `json:"provider"`
	ExternalID   string    `json:"external_id"`
	CreatedAt    time.Time `json:"created_at"`
}

// APIKey is a chat-proxy credential. Only the hash is stored; the plaintext
// key is returned exactly once at creation time. RPM/TPM of 0 mean unlimited.
type APIKey struct {
	ID             string     `json:"id"`
	OwnerID        string     `json:"owner_id"`
	Name           string     `json:"name"`
	Prefix         string     `json:"prefix"`
	Hash           string     `json:"-"`
	ModelWhitelist []string   `json:"model_whitelist"`
	RPM            int        `json:"rpm"`
	TPM            int        `json:"tpm"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
	Revoked        bool       `json:"revoked"`
	CreatedAt      time.Time  `json:"created_at"`
}

// KeyContext is the resolved view of an API key used by the chat-proxy for
// synchronous authorization checks.
type KeyContext struct {
	Key           APIKey
	Owner         User
	AllowedModels []string
}

// Session is an authenticated browser session for the SPAs.
type Session struct {
	Token     string    `json:"-"`
	UserID    string    `json:"user_id"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Roles are named authority sets; the module ships two builtin roles.
var BuiltinRoles = map[string][]string{
	"admin": {"admin:*", "model:*", "stats:all", "key:manage", "user:manage"},
	"user":  {"model:use", "key:manage", "stats:own"},
}

// HasAuthority reports whether the given authorities grant the resource/action
// pair, with `*` wildcards supported per segment (e.g. "model:*", "admin:*").
func HasAuthority(authorities []string, resource, action string) bool {
	want := resource + ":" + action
	for _, a := range authorities {
		if matchPattern(a, want) {
			return true
		}
	}
	return false
}

func matchPattern(pattern, want string) bool {
	if pattern == want {
		return true
	}
	pp := strings.Split(pattern, ":")
	wp := strings.Split(want, ":")
	if len(pp) != len(wp) {
		return false
	}
	for i := range pp {
		if pp[i] != "*" && pp[i] != wp[i] {
			return false
		}
	}
	return true
}

// UserGroups returns the user's group memberships from "group:<name>"
// authorities (the basis for model release).
func UserGroups(u User) []string {
	var out []string
	for _, a := range u.Authorities {
		if strings.HasPrefix(a, "group:") {
			out = append(out, strings.TrimPrefix(a, "group:"))
		}
	}
	return out
}

// Role is a named membership and authority set (e.g. "Projekt_x"). Resource
// module intentionally knows nothing about models, providers or virtual
// models – resource grants live in the proxy module, keyed by RoleID.
type Role struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"` // unique
	Authorities []string  `json:"authorities"`
	CreatedAt   time.Time `json:"created_at"`
}

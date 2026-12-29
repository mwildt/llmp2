package auth

import (
	"encoding/json"
	"time"
)

// Domain event type names persisted per aggregate. Payloads never contain
// secrets (password hashes, tokens, key hashes) — those live in the mutable
// state tables only.
const (
	EvUserCreated         = "UserCreated"
	EvAuthoritiesChanged  = "AuthoritiesChanged"
	EvUserDeleted         = "UserDeleted"
	EvAPIKeyCreated       = "ApiKeyCreated"
	EvAPIKeyRevoked       = "ApiKeyRevoked"
	EvSessionStarted     = "SessionStarted"
	EvSessionEnded        = "SessionEnded"

	AggUser    = "user"
	AggAPIKey  = "api_key"
	AggSession = "session"
)

// UserCreatedPayload carries the personal data of a new user.
type UserCreatedPayload struct {
	Email       string   `json:"email"`
	Authorities []string `json:"authorities"`
	CreatedAt   time.Time `json:"created_at"`
}

// AuthoritiesChangedPayload records an authority set change.
type AuthoritiesChangedPayload struct {
	Authorities []string `json:"authorities"`
}

// APIKeyCreatedPayload describes a new key without its hash.
type APIKeyCreatedPayload struct {
	OwnerID    string     `json:"owner_id"`
	Name       string     `json:"name"`
	Whitelist  []string   `json:"model_whitelist"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

// SessionStartedPayload records a login (no token material).
type SessionStartedPayload struct {
	UserID    string    `json:"user_id"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

func marshal(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// RedactedEmail is the anonymization placeholder for erased users.
const RedactedEmail = "redacted@gdpr.local"

// anonymizeUserPayload rewrites personal fields of user events in place.
func anonymizeUserPayload(p []byte) []byte {
	var uc UserCreatedPayload
	if err := json.Unmarshal(p, &uc); err == nil && uc.Email != "" {
		uc.Email = RedactedEmail
		return marshal(uc)
	}
	return p
}

// Role lifecycle events (aggregate "role"). Roles carry no secrets and no
// resource references – they are just names.
const (
	EvRoleCreated = "RoleCreated"
	EvRoleChanged = "RoleChanged"
	EvRoleRemoved = "RoleRemoved"

	AggRole = "role"
)

// RoleCreatedPayload is the payload of EvRoleCreated and EvRoleChanged.
type RoleCreatedPayload struct {
	Name        string   `json:"name"`
	Authorities []string `json:"authorities"`
}

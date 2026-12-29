package auth

import (
	"context"

	"golang.org/x/crypto/bcrypt"
)

// IdentityProvider verifies login credentials against an identity backend
// and returns the local user. External providers (e.g. LDAP) additionally
// provision and sync the local user on success (just-in-time provisioning).
type IdentityProvider interface {
	Authenticate(ctx context.Context, login, password string) (User, error)
}

// LocalProvider verifies credentials against the local database (bcrypt).
// Users managed by an external provider are always rejected here.
type LocalProvider struct {
	store Store
}

// NewLocalProvider returns a LocalProvider over the given store.
func NewLocalProvider(store Store) *LocalProvider {
	return &LocalProvider{store: store}
}

// Authenticate checks login/password against the stored bcrypt hash.
func (p *LocalProvider) Authenticate(_ context.Context, login, password string) (User, error) {
	u, ok := p.store.GetUserByEmail(login)
	if !ok || u.Provider == ProviderLDAP {
		return User{}, ErrInvalidCredentials
	}
	if err := bcrypt.CompareHashAndPassword(u.PasswordHash, []byte(password)); err != nil {
		return User{}, ErrInvalidCredentials
	}
	return u, nil
}

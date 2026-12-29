package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// ErrNotFound is returned when an entity does not exist.
var ErrNotFound = errors.New("auth: not found")

// ErrInvalidCredentials is returned on failed login or key checks.
var ErrInvalidCredentials = errors.New("auth: invalid credentials")

// Service implements the authentication module logic.
type Service struct {
	store Store

	local    *LocalProvider
	external IdentityProvider

	cacheMu  sync.RWMutex
	keyCache map[string]cachedKey

	catalogMu sync.RWMutex
	catalog   func(User) []string

	keyRevocationHandlers []func(keyID string)
}

type cachedKey struct {
	ctx      KeyContext
	cachedAt time.Time
}

const keyCacheTTL = 5 * time.Second

// NewService returns a Service over the given store.
func NewService(store Store) *Service {
	return &Service{store: store, local: NewLocalProvider(store), keyCache: map[string]cachedKey{}}
}

// SetIdentityProvider registers an external identity provider (e.g. LDAP).
// Local accounts keep authenticating against the local database; only
// unknown or externally managed logins are delegated to this provider.
func (s *Service) SetIdentityProvider(p IdentityProvider) {
	s.external = p
}

// OnKeyRevoked registers a callback invoked when a key is revoked (used for
// cache invalidation in other modules via the event bus or direct wiring).
func (s *Service) OnKeyRevoked(fn func(keyID string)) {
	s.keyRevocationHandlers = append(s.keyRevocationHandlers, fn)
}

// EnsureBootstrapAdmin creates the initial admin user if the store has no users.
func (s *Service) EnsureBootstrapAdmin(email, password string) error {
	if s.store.CountUsers() > 0 {
		return nil
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	return s.store.CreateUser(User{
		ID:           newID("usr"),
		Email:        email,
		PasswordHash: hash,
		Authorities:  BuiltinRoles["admin"],
		Provider:     ProviderLocal,
		CreatedAt:    time.Now().UTC(),
	})
}

// CreateUser registers a user with the given authorities.
func (s *Service) CreateUser(email, password string, authorities []string) (User, error) {
	if _, exists := s.store.GetUserByEmail(email); exists {
		return User{}, fmt.Errorf("auth: user %q already exists", email)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return User{}, err
	}
	u := User{
		ID:           newID("usr"),
		Email:        email,
		PasswordHash: hash,
		Authorities:  authorities,
		Provider:     ProviderLocal,
		CreatedAt:    time.Now().UTC(),
	}
	if err := s.store.CreateUser(u); err != nil {
		return User{}, err
	}
	return u, nil
}

// Authenticate verifies login/password and creates a browser session.
// Local accounts are always verified against the local database; unknown or
// externally managed logins are delegated to the configured external
// identity provider (if any).
func (s *Service) Authenticate(login, password string) (Session, User, error) {
	var u User
	var err error
	if existing, ok := s.store.GetUserByEmail(login); ok && existing.Provider != ProviderLDAP {
		u, err = s.local.Authenticate(context.Background(), login, password)
	} else if s.external != nil {
		u, err = s.external.Authenticate(context.Background(), login, password)
		if err == nil {
			// the external sync may have changed roles/authorities
			s.InvalidateKeyCache()
		}
	} else {
		err = ErrInvalidCredentials
	}
	if err != nil {
		return Session{}, User{}, err
	}
	sess := Session{
		Token:     newToken(),
		UserID:    u.ID,
		CreatedAt: time.Now().UTC(),
		ExpiresAt: time.Now().UTC().Add(24 * time.Hour),
	}
	if err := s.store.SaveSession(sess); err != nil {
		return Session{}, User{}, err
	}
	return sess, u, nil
}

// SessionUser resolves a session token to its user.
func (s *Service) SessionUser(token string) (Session, User, error) {
	sess, ok := s.store.GetSession(token)
	if !ok || time.Now().After(sess.ExpiresAt) {
		s.store.DeleteSession(token)
		return Session{}, User{}, ErrInvalidCredentials
	}
	u, ok := s.store.GetUser(sess.UserID)
	if !ok {
		return Session{}, User{}, ErrInvalidCredentials
	}
	u.Authorities = s.EffectiveAuthorities(u)
	return sess, u, nil
}

// Logout deletes a session.
func (s *Service) Logout(token string) {
	s.store.DeleteSession(token)
}

// CreateAPIKey issues a new key for owner. whitelist is the model subset; an
// empty list means all models allowed by the owner. The plaintext key is
// returned exactly once. subset validation uses the model catalog resolver,
// which the chat-proxy registers at startup.
func (s *Service) CreateAPIKey(owner User, name string, whitelist []string, rpm, tpm int, expiresAt *time.Time) (APIKey, string, error) {
	if len(whitelist) > 0 {
		ownerModels := s.ownerAllowedModels(owner)
		for _, m := range whitelist {
			if !contains(ownerModels, m) {
				return APIKey{}, "", fmt.Errorf("auth: model %q not allowed for owner", m)
			}
		}
	}
	plaintext, prefix, err := newAPIKeySecret()
	if err != nil {
		return APIKey{}, "", err
	}
	k := APIKey{
		ID:             newID("key"),
		OwnerID:        owner.ID,
		Name:           name,
		Prefix:         prefix,
		Hash:           hashKey(plaintext),
		ModelWhitelist: whitelist,
		RPM:            rpm,
		TPM:            tpm,
		ExpiresAt:      expiresAt,
		CreatedAt:      time.Now().UTC(),
	}
	if err := s.store.SaveKey(k); err != nil {
		return APIKey{}, "", err
	}
	return k, plaintext, nil
}

// RevokeKey marks a key revoked and invalidates caches via the registered
// handlers. It returns ErrNotFound for unknown keys.
func (s *Service) RevokeKey(keyID string) error {
	k, ok := s.store.GetKey(keyID)
	if !ok {
		return ErrNotFound
	}
	k.Revoked = true
	if err := s.store.SaveKey(k); err != nil {
		return err
	}
	s.cacheMu.Lock()
	s.keyCache = map[string]cachedKey{}
	s.cacheMu.Unlock()
	for _, fn := range s.keyRevocationHandlers {
		fn(keyID)
	}
	return nil
}

// ListKeysForOwner returns the owner's keys.
func (s *Service) ListKeysForOwner(ownerID string) []APIKey {
	return s.store.ListKeysByOwner(ownerID)
}

// ListAllKeys returns every key (admin).
func (s *Service) ListAllKeys() []APIKey {
	return s.store.ListKeys()
}

// CheckKey synchronously resolves a bearer key to its authorization context.
// Results are cached for keyCacheTTL.
func (s *Service) CheckKey(plaintext string) (KeyContext, error) {
	hash := hashKey(plaintext)
	s.cacheMu.RLock()
	c, ok := s.keyCache[hash]
	s.cacheMu.RUnlock()
	if ok && time.Since(c.cachedAt) < keyCacheTTL {
		return c.ctx, nil
	}
	k, found := s.store.GetKeyByHash(hash)
	if !found || k.Revoked {
		return KeyContext{}, ErrInvalidCredentials
	}
	if k.ExpiresAt != nil && time.Now().After(*k.ExpiresAt) {
		return KeyContext{}, ErrInvalidCredentials
	}
	owner, ok := s.store.GetUser(k.OwnerID)
	if !ok {
		return KeyContext{}, ErrInvalidCredentials
	}
	owner.Authorities = s.EffectiveAuthorities(owner)
	ownerModels := s.ownerAllowedModels(owner)
	allowed := ownerModels
	if len(k.ModelWhitelist) > 0 {
		allowed = make([]string, 0, len(k.ModelWhitelist))
		for _, model := range k.ModelWhitelist {
			if contains(ownerModels, model) {
				allowed = append(allowed, model)
			}
		}
	}
	ctx := KeyContext{Key: k, Owner: owner, AllowedModels: allowed}
	s.cacheMu.Lock()
	s.keyCache[hash] = cachedKey{ctx: ctx, cachedAt: time.Now()}
	s.cacheMu.Unlock()
	return ctx, nil
}

// CanUseModel reports whether the key context may use the model.
func (s *Service) CanUseModel(ctx KeyContext, model string) bool {
	if len(ctx.Key.ModelWhitelist) > 0 && !contains(ctx.Key.ModelWhitelist, model) {
		return false
	}
	owner, ok := s.store.GetUser(ctx.Owner.ID)
	if !ok {
		return false
	}
	owner.Authorities = s.EffectiveAuthorities(owner)
	return contains(s.ownerAllowedModels(owner), model)
}

// ownerAllowedModels delegates to the model catalog resolver registered by
// the chat-proxy (capability registry). Without a resolver it returns an
// empty list, i.e. no models.
func (s *Service) ownerAllowedModels(u User) []string {
	if !HasAuthority(u.Authorities, "model", "use") && !HasAuthority(u.Authorities, "model", "*") && !HasAuthority(u.Authorities, "admin", "*") {
		return nil
	}
	s.catalogMu.RLock()
	fn := s.catalog
	s.catalogMu.RUnlock()
	if fn == nil {
		return nil
	}
	return fn(u)
}

// ModelCatalog resolves the models a user may use. Set by the proxy at boot.
func (s *Service) SetModelCatalog(fn func(User) []string) {
	s.catalogMu.Lock()
	s.catalog = fn
	s.catalogMu.Unlock()
}

func (s *Service) AllowedModels(u User) []string {
	stored, ok := s.store.GetUser(u.ID)
	if !ok {
		return nil
	}
	stored.Authorities = s.EffectiveAuthorities(stored)
	return s.ownerAllowedModels(stored)
}

func contains(list []string, v string) bool {
	for _, item := range list {
		if item == v {
			return true
		}
	}
	return false
}

func (s *Service) DeleteUser(id string) error {
	if err := s.store.DeleteUser(id); err != nil {
		return err
	}
	s.cacheMu.Lock()
	s.keyCache = map[string]cachedKey{}
	s.cacheMu.Unlock()
	return nil
}

// ListUsers returns all users (admin).
func (s *Service) ListUsers() []User {
	return s.store.ListUsers()
}

// UserByID resolves a user by id.
func (s *Service) UserByID(id string) (User, bool) {
	return s.store.GetUser(id)
}

// UpdateUser persists authority changes.
func (s *Service) UpdateUser(u User) error {
	if err := s.store.UpdateUser(u); err != nil {
		return err
	}
	s.InvalidateKeyCache()
	return nil
}

func newID(kind string) string {
	return kind + "_" + randHex(8)
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func newToken() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// newAPIKeySecret generates a plaintext key "sk-llmp2-<prefix>-<secret>" and
// returns it with the human-readable prefix used to identify the key in lists.
func newAPIKeySecret() (plaintext, prefix string, err error) {
	p := randHex(4)
	s := randHex(20)
	return "sk-llmp2-" + p + "-" + s, p, nil
}

func hashKey(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

// SanitizeBearer trims the "Bearer " prefix of an Authorization header value.
func SanitizeBearer(v string) string {
	return strings.TrimSpace(strings.TrimPrefix(v, "Bearer"))
}

// --- roles (named membership sets; no resource references here) ---

// CreateRole creates a role. Names must be unique.
func (s *Service) CreateRole(name string, authorities []string) (Role, error) {
	if strings.TrimSpace(name) == "" {
		return Role{}, fmt.Errorf("auth: role name required")
	}
	if _, exists := s.store.GetRoleByName(name); exists {
		return Role{}, fmt.Errorf("auth: role %q already exists", name)
	}
	r := Role{ID: newID("role"), Name: name, Authorities: authorities, CreatedAt: time.Now().UTC()}
	if err := s.store.SaveRole(r); err != nil {
		return Role{}, err
	}
	s.InvalidateKeyCache()
	return r, nil
}

// UpdateRole renames a role and replaces its authorities.
func (s *Service) UpdateRole(id, name string, authorities []string) (Role, error) {
	r, ok := s.store.GetRole(id)
	if !ok {
		return Role{}, ErrNotFound
	}
	if strings.TrimSpace(name) == "" {
		return Role{}, fmt.Errorf("auth: role name required")
	}
	if other, exists := s.store.GetRoleByName(name); exists && other.ID != id {
		return Role{}, fmt.Errorf("auth: role %q already exists", name)
	}
	r.Name = name
	r.Authorities = authorities
	if err := s.store.SaveRole(r); err != nil {
		return Role{}, err
	}
	s.InvalidateKeyCache()
	return r, nil
}

// EffectiveAuthorities merges the authorities granted via the user's roles
// into the user's own authorities.
func (s *Service) EffectiveAuthorities(u User) []string {
	out := append([]string{}, u.Authorities...)
	for _, rid := range u.RoleIDs {
		if r, ok := s.store.GetRole(rid); ok {
			for _, a := range r.Authorities {
				if !contains(out, a) {
					out = append(out, a)
				}
			}
		}
	}
	return out
}

// DeleteRole removes a role and strips it from all users.
func (s *Service) DeleteRole(id string) error {
	if err := s.store.DeleteRole(id); err != nil {
		return err
	}
	for _, u := range s.store.ListUsers() {
		if contains(u.RoleIDs, id) {
			roleIDs := make([]string, 0, len(u.RoleIDs))
			for _, rid := range u.RoleIDs {
				if rid != id {
					roleIDs = append(roleIDs, rid)
				}
			}
			u.RoleIDs = roleIDs
			if err := s.store.UpdateUser(u); err != nil {
				return err
			}
		}
	}
	s.InvalidateKeyCache()
	return nil
}

// ListRoles returns all roles.
func (s *Service) ListRoles() []Role {
	return s.store.ListRoles()
}

// SetUserRoles replaces the role set of a user. Unknown role ids are
// rejected so stale references cannot accumulate.
func (s *Service) SetUserRoles(userID string, roleIDs []string) (User, error) {
	u, ok := s.store.GetUser(userID)
	if !ok {
		return User{}, ErrNotFound
	}
	for _, rid := range roleIDs {
		if _, ok := s.store.GetRole(rid); !ok {
			return User{}, fmt.Errorf("auth: unknown role %q", rid)
		}
	}
	u.RoleIDs = roleIDs
	if err := s.store.UpdateUser(u); err != nil {
		return User{}, err
	}
	s.InvalidateKeyCache()
	return u, nil
}

func (s *Service) InvalidateKeyCache() {
	s.cacheMu.Lock()
	s.keyCache = map[string]cachedKey{}
	s.cacheMu.Unlock()
}

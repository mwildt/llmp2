package auth

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/mwildt/llmp2/internal/core/eventstore"
	_ "modernc.org/sqlite"
)

// SqliteStore is the event-sourced Store implementation of the auth module.
// Domain events go to the module's event store; personal/secret state lives
// in separate mutable tables so GDPR erasure can physically delete it.
type SqliteStore struct {
	events eventstore.Store
	db     *sql.DB
}

const stateSchema = `
CREATE TABLE IF NOT EXISTS users_projection (
	id          TEXT PRIMARY KEY,
	email       TEXT NOT NULL,
	authorities TEXT NOT NULL,
	role_ids    TEXT NOT NULL DEFAULT '[]',
	provider    TEXT NOT NULL DEFAULT 'local',
	external_id TEXT NOT NULL DEFAULT '',
	created_at  TIMESTAMP NOT NULL
);
CREATE TABLE IF NOT EXISTS roles_projection (
	id          TEXT PRIMARY KEY,
	name        TEXT NOT NULL UNIQUE,
	authorities TEXT NOT NULL DEFAULT '[]',
	created_at  TIMESTAMP NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_email ON users_projection (email);
CREATE TABLE IF NOT EXISTS credentials (
	user_id       TEXT PRIMARY KEY,
	password_hash BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS sessions (
	token_hash TEXT PRIMARY KEY,
	user_id    TEXT NOT NULL,
	created_at TIMESTAMP NOT NULL,
	expires_at TIMESTAMP NOT NULL
);
CREATE TABLE IF NOT EXISTS keys_projection (
	id         TEXT PRIMARY KEY,
	owner_id   TEXT NOT NULL,
	name       TEXT NOT NULL,
	prefix     TEXT NOT NULL,
	whitelist  TEXT NOT NULL,
	rpm        INTEGER NOT NULL DEFAULT 0,
	tpm        INTEGER NOT NULL DEFAULT 0,
	expires_at TIMESTAMP NULL,
	revoked    INTEGER NOT NULL DEFAULT 0,
	created_at TIMESTAMP NOT NULL
);
CREATE TABLE IF NOT EXISTS key_lookup (
	key_hash TEXT PRIMARY KEY,
	key_id   TEXT NOT NULL
);
`

// OpenSqliteStore opens (and migrates) the auth store under dir.
func OpenSqliteStore(dir string) (*SqliteStore, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "auth.db")+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(stateSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("auth: migrate: %w", err)
	}
	_, _ = db.Exec(`ALTER TABLE keys_projection ADD COLUMN rpm INTEGER NOT NULL DEFAULT 0`)
	_, _ = db.Exec(`ALTER TABLE keys_projection ADD COLUMN tpm INTEGER NOT NULL DEFAULT 0`)
	_, _ = db.Exec(`ALTER TABLE users_projection ADD COLUMN role_ids TEXT NOT NULL DEFAULT '[]'`)
	_, _ = db.Exec(`ALTER TABLE users_projection ADD COLUMN provider TEXT NOT NULL DEFAULT 'local'`)
	_, _ = db.Exec(`ALTER TABLE users_projection ADD COLUMN external_id TEXT NOT NULL DEFAULT ''`)
	_, _ = db.Exec(`ALTER TABLE roles_projection ADD COLUMN authorities TEXT NOT NULL DEFAULT '[]'`)
	ev, err := eventstore.OpenSqlite(filepath.Join(dir, "auth_events.db"))
	if err != nil {
		db.Close()
		return nil, err
	}
	return &SqliteStore{events: ev, db: db}, nil
}

// Close closes both databases.
func (s *SqliteStore) Close() error {
	s.events.Close() //nolint:errcheck
	return s.db.Close()
}

// Events exposes the underlying event store (rebuilds, tests, audit).
func (s *SqliteStore) Events() eventstore.Store { return s.events }

// --- users ---

func (s *SqliteStore) CreateUser(u User) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO users_projection (id, email, authorities, role_ids, provider, external_id, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		u.ID, u.Email, marshal(u.Authorities), marshal(u.RoleIDs), providerOrLocal(u.Provider), u.ExternalID, u.CreatedAt); err != nil {
		return err
	}
	if len(u.PasswordHash) > 0 {
		if _, err := tx.Exec(`INSERT INTO credentials (user_id, password_hash) VALUES (?, ?)`, u.ID, u.PasswordHash); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return s.events.Append(eventstore.Event{
		AggregateType: AggUser, AggregateID: u.ID, Type: EvUserCreated,
		Payload: marshal(UserCreatedPayload{Email: u.Email, Authorities: u.Authorities, CreatedAt: u.CreatedAt}),
	})
}

func (s *SqliteStore) UpdateUser(u User) error {
	previous, ok := s.GetUser(u.ID)
	if !ok {
		return ErrNotFound
	}
	res, err := s.db.Exec(`UPDATE users_projection SET email = ?, authorities = ?, role_ids = ?, provider = ?, external_id = ? WHERE id = ?`,
		u.Email, marshal(u.Authorities), marshal(u.RoleIDs), providerOrLocal(u.Provider), u.ExternalID, u.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	var events []eventstore.Event
	if !slices.Equal(previous.Authorities, u.Authorities) {
		events = append(events, eventstore.Event{AggregateType: AggUser, AggregateID: u.ID, Type: EvAuthoritiesChanged,
			Payload: marshal(AuthoritiesChangedPayload{Authorities: u.Authorities})})
	}
	if !slices.Equal(previous.RoleIDs, u.RoleIDs) {
		events = append(events, eventstore.Event{AggregateType: AggUser, AggregateID: u.ID, Type: EvUserRolesChanged,
			Payload: marshal(UserRolesChangedPayload{RoleIDs: u.RoleIDs})})
	}
	if previous.Email != u.Email || previous.Provider != u.Provider || previous.ExternalID != u.ExternalID {
		events = append(events, eventstore.Event{AggregateType: AggUser, AggregateID: u.ID, Type: EvUserChanged,
			Payload: marshal(UserChangedPayload{Email: u.Email, Provider: providerOrLocal(u.Provider), ExternalID: u.ExternalID})})
	}
	if len(events) == 0 {
		return nil
	}
	return s.events.Append(events...)
}

func (s *SqliteStore) scanUserInto(scanner interface{ Scan(...any) error }, loadCred bool) (User, bool, error) {
	var u User
	var auths, roleIDs []byte
	err := scanner.Scan(&u.ID, &u.Email, &auths, &roleIDs, &u.Provider, &u.ExternalID, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, err
	}
	_ = json.Unmarshal(auths, &u.Authorities)
	_ = json.Unmarshal(roleIDs, &u.RoleIDs)
	if loadCred {
		var hash []byte
		_ = s.db.QueryRow(`SELECT password_hash FROM credentials WHERE user_id = ?`, u.ID).Scan(&hash)
		u.PasswordHash = hash
	}
	return u, true, nil
}

const userSelect = `SELECT id, email, authorities, role_ids, provider, external_id, created_at FROM users_projection`

func (s *SqliteStore) GetUser(id string) (User, bool) {
	u, ok, err := s.scanUserInto(s.db.QueryRow(userSelect+` WHERE id = ?`, id), true)
	if err != nil || !ok {
		return User{}, false
	}
	return u, true
}

func (s *SqliteStore) GetUserByEmail(email string) (User, bool) {
	u, ok, err := s.scanUserInto(s.db.QueryRow(userSelect+` WHERE email = ?`, email), true)
	if err != nil || !ok {
		return User{}, false
	}
	return u, true
}

func (s *SqliteStore) GetUserByExternalID(provider, externalID string) (User, bool) {
	u, ok, err := s.scanUserInto(s.db.QueryRow(userSelect+` WHERE provider = ? AND external_id = ?`, provider, externalID), true)
	if err != nil || !ok {
		return User{}, false
	}
	return u, true
}

func (s *SqliteStore) ListUsers() []User {
	rows, err := s.db.Query(userSelect + ` ORDER BY email`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		if u, ok, err := s.scanUserInto(rows, false); err == nil && ok {
			out = append(out, u)
		}
	}
	return out
}

func (s *SqliteStore) CountUsers() int {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM users_projection`).Scan(&n)
	return n
}

// DeleteUser performs GDPR erasure: personal state is physically deleted,
// the user's event stream is anonymized in place, and a UserDeleted event
// records the erasure.
func (s *SqliteStore) DeleteUser(id string) error {
	if _, err := s.db.Exec(`DELETE FROM credentials WHERE user_id = ?`, id); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM sessions WHERE user_id = ?`, id); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM key_lookup WHERE key_id IN (SELECT id FROM keys_projection WHERE owner_id = ?)`, id); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM keys_projection WHERE owner_id = ?`, id); err != nil {
		return err
	}
	res, err := s.db.Exec(`DELETE FROM users_projection WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if err := s.events.Append(eventstore.Event{
		AggregateType: AggUser, AggregateID: id, Type: EvUserDeleted,
		Payload: marshal(map[string]time.Time{"at": time.Now().UTC()}),
	}); err != nil {
		return err
	}
	return s.events.Anonymize(AggUser, id, anonymizeUserPayload)
}

// --- roles ---

func (s *SqliteStore) SaveRole(r Role) error {
	_, exists := s.GetRole(r.ID)
	res, err := s.db.Exec(`INSERT INTO roles_projection (id, name, authorities, created_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name = excluded.name, authorities = excluded.authorities`,
		r.ID, r.Name, marshal(r.Authorities), r.CreatedAt)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("auth: role save failed")
	}
	eventType := EvRoleCreated
	if exists {
		eventType = EvRoleChanged
	}
	return s.events.Append(eventstore.Event{
		AggregateType: AggRole, AggregateID: r.ID, Type: eventType,
		Payload: marshal(RoleCreatedPayload{Name: r.Name, Authorities: r.Authorities}),
	})
}

func (s *SqliteStore) DeleteRole(id string) error {
	res, err := s.db.Exec(`DELETE FROM roles_projection WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return s.events.Append(eventstore.Event{
		AggregateType: AggRole, AggregateID: id, Type: EvRoleRemoved,
		Payload: marshal(map[string]time.Time{"at": time.Now().UTC()}),
	})
}

func (s *SqliteStore) GetRole(id string) (Role, bool) {
	var r Role
	var auths []byte
	err := s.db.QueryRow(`SELECT id, name, authorities, created_at FROM roles_projection WHERE id = ?`, id).
		Scan(&r.ID, &r.Name, &auths, &r.CreatedAt)
	if err != nil {
		return Role{}, false
	}
	_ = json.Unmarshal(auths, &r.Authorities)
	return r, true
}

func (s *SqliteStore) GetRoleByName(name string) (Role, bool) {
	var r Role
	var auths []byte
	err := s.db.QueryRow(`SELECT id, name, authorities, created_at FROM roles_projection WHERE name = ?`, name).
		Scan(&r.ID, &r.Name, &auths, &r.CreatedAt)
	if err != nil {
		return Role{}, false
	}
	_ = json.Unmarshal(auths, &r.Authorities)
	return r, true
}

func (s *SqliteStore) ListRoles() []Role {
	rows, err := s.db.Query(`SELECT id, name, authorities, created_at FROM roles_projection ORDER BY name`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Role
	for rows.Next() {
		var r Role
		var auths []byte
		if err := rows.Scan(&r.ID, &r.Name, &auths, &r.CreatedAt); err != nil {
			return nil
		}
		_ = json.Unmarshal(auths, &r.Authorities)
		out = append(out, r)
	}
	return out
}

// --- api keys ---

func (s *SqliteStore) SaveKey(k APIKey) error {
	var revokedBefore int
	err := s.db.QueryRow(`SELECT revoked FROM keys_projection WHERE id = ?`, k.ID).Scan(&revokedBefore)
	if errors.Is(err, sql.ErrNoRows) {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.Exec(`INSERT INTO keys_projection (id, owner_id, name, prefix, whitelist, rpm, tpm, expires_at, revoked, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			k.ID, k.OwnerID, k.Name, k.Prefix, marshal(k.ModelWhitelist), k.RPM, k.TPM, nullTime(k.ExpiresAt), k.Revoked, k.CreatedAt); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO key_lookup (key_hash, key_id) VALUES (?, ?)`, k.Hash, k.ID); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		return s.events.Append(eventstore.Event{
			AggregateType: AggAPIKey, AggregateID: k.ID, Type: EvAPIKeyCreated,
			Payload: marshal(APIKeyCreatedPayload{
				OwnerID: k.OwnerID, Name: k.Name, Whitelist: k.ModelWhitelist,
				ExpiresAt: k.ExpiresAt, CreatedAt: k.CreatedAt,
			}),
		})
	}
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(`UPDATE keys_projection SET revoked = ? WHERE id = ?`, k.Revoked, k.ID); err != nil {
		return err
	}
	if k.Revoked && revokedBefore == 0 {
		if _, err := s.db.Exec(`DELETE FROM key_lookup WHERE key_id = ?`, k.ID); err != nil {
			return err
		}
		return s.events.Append(eventstore.Event{
			AggregateType: AggAPIKey, AggregateID: k.ID, Type: EvAPIKeyRevoked,
			Payload: marshal(map[string]time.Time{"at": time.Now().UTC()}),
		})
	}
	return nil
}

func (s *SqliteStore) scanKey(scanner interface{ Scan(...any) error }) (APIKey, bool) {
	var k APIKey
	var whitelist []byte
	var revoked int
	var expires sql.NullTime
	err := scanner.Scan(&k.ID, &k.OwnerID, &k.Name, &k.Prefix, &whitelist, &k.RPM, &k.TPM, &expires, &revoked, &k.CreatedAt)
	if err != nil {
		return APIKey{}, false
	}
	_ = json.Unmarshal(whitelist, &k.ModelWhitelist)
	k.Revoked = revoked == 1
	if expires.Valid {
		t := expires.Time
		k.ExpiresAt = &t
	}
	return k, true
}

func (s *SqliteStore) GetKeyByHash(hash string) (APIKey, bool) {
	k, ok := s.scanKey(s.db.QueryRow(`SELECT k.id, k.owner_id, k.name, k.prefix, k.whitelist, k.rpm, k.tpm, k.expires_at, k.revoked, k.created_at
		FROM keys_projection k JOIN key_lookup l ON l.key_id = k.id WHERE l.key_hash = ?`, hash))
	if !ok {
		return APIKey{}, false
	}
	k.Hash = hash
	return k, true
}

func (s *SqliteStore) GetKey(id string) (APIKey, bool) {
	k, ok := s.scanKey(s.db.QueryRow(`SELECT id, owner_id, name, prefix, whitelist, rpm, tpm, expires_at, revoked, created_at
		FROM keys_projection WHERE id = ?`, id))
	return k, ok
}

const keySelect = `SELECT id, owner_id, name, prefix, whitelist, rpm, tpm, expires_at, revoked, created_at FROM keys_projection`

func (s *SqliteStore) listKeys(where string, args ...any) []APIKey {
	rows, err := s.db.Query(keySelect+` `+where+` ORDER BY created_at`, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []APIKey
	for rows.Next() {
		if k, ok := s.scanKey(rows); ok {
			out = append(out, k)
		}
	}
	return out
}

func (s *SqliteStore) ListKeysByOwner(ownerID string) []APIKey {
	return s.listKeys(`WHERE owner_id = ?`, ownerID)
}

func (s *SqliteStore) ListKeys() []APIKey {
	return s.listKeys(``)
}

// --- sessions (token stored hashed only) ---

func (s *SqliteStore) SaveSession(sess Session) error {
	hash := hashKey(sess.Token)
	if _, err := s.db.Exec(`DELETE FROM sessions WHERE expires_at <= ?`, time.Now().UTC()); err != nil {
		return err
	}
	if _, err := s.db.Exec(`INSERT OR REPLACE INTO sessions (token_hash, user_id, created_at, expires_at) VALUES (?, ?, ?, ?)`,
		hash, sess.UserID, sess.CreatedAt, sess.ExpiresAt); err != nil {
		return err
	}
	return s.events.Append(eventstore.Event{
		AggregateType: AggSession, AggregateID: sessionAggID(hash), Type: EvSessionStarted,
		Payload: marshal(SessionStartedPayload{UserID: sess.UserID, CreatedAt: sess.CreatedAt, ExpiresAt: sess.ExpiresAt}),
	})
}

func (s *SqliteStore) GetSession(token string) (Session, bool) {
	var sess Session
	var created, expires time.Time
	err := s.db.QueryRow(`SELECT user_id, created_at, expires_at FROM sessions WHERE token_hash = ?`, hashKey(token)).
		Scan(&sess.UserID, &created, &expires)
	if err != nil {
		return Session{}, false
	}
	sess.Token = token
	sess.CreatedAt, sess.ExpiresAt = created, expires
	return sess, true
}

func (s *SqliteStore) CleanupExpiredSessions(now time.Time) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE expires_at <= ?`, now.UTC())
	return err
}

func (s *SqliteStore) DeleteSession(token string) {
	hash := hashKey(token)
	if _, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash = ?`, hash); err != nil {
		return
	}
	_ = s.events.Append(eventstore.Event{
		AggregateType: AggSession, AggregateID: sessionAggID(hash), Type: EvSessionEnded,
		Payload: marshal(map[string]time.Time{"at": time.Now().UTC()}),
	})
}

func sessionAggID(hash string) string {
	if len(hash) > 16 {
		return hash[:16]
	}
	return hash
}

func nullTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return *t
}

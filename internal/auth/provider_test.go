package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type fakeProvider struct {
	user  User
	err   error
	calls int
}

func (f *fakeProvider) Authenticate(_ context.Context, login, password string) (User, error) {
	f.calls++
	return f.user, f.err
}

func TestLocalProviderValidLogin(t *testing.T) {
	store := NewMemoryStore()
	svc := NewService(store)
	if err := svc.EnsureBootstrapAdmin("admin@x", "pw"); err != nil {
		t.Fatal(err)
	}
	u, err := NewLocalProvider(store).Authenticate(context.Background(), "admin@x", "pw")
	if err != nil {
		t.Fatal(err)
	}
	if u.Email != "admin@x" {
		t.Fatalf("unexpected user %q", u.Email)
	}
	if _, err := NewLocalProvider(store).Authenticate(context.Background(), "admin@x", "wrong"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials, got %v", err)
	}
}

func TestLocalProviderRejectsLDAPUser(t *testing.T) {
	store := NewMemoryStore()
	if err := store.CreateUser(User{
		ID: "usr_1", Email: "ldap@x", Provider: ProviderLDAP,
		ExternalID: "cn=ldap,dc=x", CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	// even with a matching password hash, LDAP users never authenticate locally
	hash, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := store.GetUser("usr_1")
	u.PasswordHash = hash
	if err := store.UpdateUser(u); err != nil {
		t.Fatal(err)
	}
	if _, err := NewLocalProvider(store).Authenticate(context.Background(), "ldap@x", "pw"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials, got %v", err)
	}
}

func TestServiceLocalLoginWithExternalProviderConfigured(t *testing.T) {
	store := NewMemoryStore()
	svc := NewService(store)
	if err := svc.EnsureBootstrapAdmin("admin@x", "pw"); err != nil {
		t.Fatal(err)
	}
	fake := &fakeProvider{err: ErrInvalidCredentials}
	svc.SetIdentityProvider(fake)

	sess, u, err := svc.Authenticate("admin@x", "pw")
	if err != nil {
		t.Fatal(err)
	}
	if sess.Token == "" || u.Email != "admin@x" {
		t.Fatal("expected local session for local user")
	}
	if fake.calls != 0 {
		t.Fatal("external provider must not be called for local accounts")
	}
}

func TestServiceExternalLoginCreatesSession(t *testing.T) {
	store := NewMemoryStore()
	svc := NewService(store)
	fake := &fakeProvider{user: User{
		ID: "usr_ext", Email: "ext@x", Provider: ProviderLDAP,
		ExternalID: "cn=ext,dc=x", Authorities: []string{"model:use"},
	}}
	svc.SetIdentityProvider(fake)

	sess, u, err := svc.Authenticate("ext", "pw")
	if err != nil {
		t.Fatal(err)
	}
	if fake.calls != 1 {
		t.Fatal("expected external provider to be called")
	}
	if sess.Token == "" || sess.UserID != "usr_ext" || u.Provider != ProviderLDAP {
		t.Fatalf("unexpected session/user: %+v %+v", sess, u)
	}
	if _, ok := store.GetSession(sess.Token); !ok {
		t.Fatal("session not persisted")
	}
}

func TestServiceExternalLoginFailure(t *testing.T) {
	svc := NewService(NewMemoryStore())
	svc.SetIdentityProvider(&fakeProvider{err: ErrInvalidCredentials})
	if _, _, err := svc.Authenticate("ext", "pw"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials, got %v", err)
	}
}

func TestServiceUnknownLoginWithoutExternalProvider(t *testing.T) {
	svc := NewService(NewMemoryStore())
	if _, _, err := svc.Authenticate("nobody", "pw"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials, got %v", err)
	}
}

func TestMemoryStoreGetUserByExternalID(t *testing.T) {
	store := NewMemoryStore()
	if err := store.CreateUser(User{
		ID: "usr_1", Email: "u@x", Provider: ProviderLDAP,
		ExternalID: "cn=u,dc=x", CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	if u, ok := store.GetUserByExternalID(ProviderLDAP, "cn=u,dc=x"); !ok || u.ID != "usr_1" {
		t.Fatal("expected user found by external id")
	}
	if _, ok := store.GetUserByExternalID(ProviderLDAP, "cn=other,dc=x"); ok {
		t.Fatal("expected no user for unknown external id")
	}
	if _, ok := store.GetUserByExternalID(ProviderLocal, "cn=u,dc=x"); ok {
		t.Fatal("provider must be part of the lookup")
	}
}

func TestSqliteStoreProviderRoundtrip(t *testing.T) {
	st := openSqliteStore(t)
	u := User{
		ID: "usr_1", Email: "u@x", Provider: ProviderLDAP,
		ExternalID: "cn=u,dc=x", Authorities: []string{"model:use"},
		CreatedAt: time.Now().UTC(),
	}
	if err := st.CreateUser(u); err != nil {
		t.Fatal(err)
	}
	got, ok := st.GetUserByExternalID(ProviderLDAP, "cn=u,dc=x")
	if !ok || got.ID != u.ID || got.Provider != ProviderLDAP || got.ExternalID != u.ExternalID {
		t.Fatalf("unexpected roundtrip user: %+v ok=%v", got, ok)
	}
	if len(got.Authorities) != 1 || got.Authorities[0] != "model:use" {
		t.Fatalf("authorities not persisted: %+v", got.Authorities)
	}

	got.Authorities = []string{"model:use", "stats:own"}
	if err := st.UpdateUser(got); err != nil {
		t.Fatal(err)
	}
	again, ok := st.GetUser(u.ID)
	if !ok || again.ExternalID != u.ExternalID || len(again.Authorities) != 2 {
		t.Fatalf("update not persisted: %+v", again)
	}

	// passwordless LDAP user must not authenticate locally
	if _, err := NewLocalProvider(st).Authenticate(context.Background(), "u@x", "pw"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials, got %v", err)
	}

	// local users default to provider "local"
	if err := st.CreateUser(User{ID: "usr_2", Email: "l@x", CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	local, ok := st.GetUser("usr_2")
	if !ok || local.Provider != ProviderLocal {
		t.Fatalf("expected default provider local, got %+v", local)
	}
}

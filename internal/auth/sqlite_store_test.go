package auth

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestSqliteStoreLifecycle verifies the event-sourced store implements the
// same behavior as the memory store.
func TestSqliteStoreLifecycle(t *testing.T) {
	st := openSqliteStore(t)
	svc := NewService(st)
	if err := svc.EnsureBootstrapAdmin("admin@x", "pw"); err != nil {
		t.Fatal(err)
	}
	_, u, err := svc.Authenticate("admin@x", "pw")
	if err != nil {
		t.Fatal(err)
	}
	svc.SetModelCatalog(func(User) []string { return []string{"m1", "m2"} })

	k, plaintext, err := svc.CreateAPIKey(u, "k", []string{"m1"}, 0, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := svc.CheckKey(plaintext)
	if err != nil {
		t.Fatal(err)
	}
	if !svc.CanUseModel(ctx, "m1") || svc.CanUseModel(ctx, "m2") {
		t.Fatal("whitelist not enforced")
	}
	if err := svc.RevokeKey(k.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CheckKey(plaintext); err == nil {
		t.Fatal("expected revoked key to fail")
	}

	all, err := st.Events().All()
	if err != nil {
		t.Fatal(err)
	}
	types := map[string]bool{}
	for _, ev := range all {
		types[ev.Type] = true
		if strings.Contains(string(ev.Payload), plaintext) || strings.Contains(string(ev.Payload), k.Hash) {
			t.Fatalf("secret leaked into event payload: %s", ev.Payload)
		}
	}
	for _, want := range []string{EvUserCreated, EvAPIKeyCreated, EvAPIKeyRevoked, EvSessionStarted} {
		if !types[want] {
			t.Fatalf("missing event %s in %+v", want, types)
		}
	}
}

// TestSqliteStoreGDPRDeletion verifies the erasure semantics: credentials,
// sessions and key lookups are physically deleted; the event stream survives
// but personal fields are anonymized.
func TestSqliteStoreGDPRDeletion(t *testing.T) {
	st := openSqliteStore(t)
	svc := NewService(st)
	_ = svc.EnsureBootstrapAdmin("admin@x", "pw")
	_, admin, _ := svc.Authenticate("admin@x", "pw")

	victim, err := svc.CreateUser("max@x.de", "pw2", BuiltinRoles["user"])
	if err != nil {
		t.Fatal(err)
	}
	svc.SetModelCatalog(func(User) []string { return []string{"m1"} })
	_, victimUser, _ := svc.Authenticate("max@x.de", "pw2")
	_, plaintext, err := svc.CreateAPIKey(victimUser, "vk", nil, 0, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CheckKey(plaintext); err != nil {
		t.Fatal(err)
	}

	if err := svc.DeleteUser(victim.ID); err != nil {
		t.Fatal(err)
	}

	if _, ok := svc.store.GetUserByEmail("max@x.de"); ok {
		t.Fatal("deleted user still resolvable by email")
	}
	if _, _, err := svc.Authenticate("max@x.de", "pw2"); err == nil {
		t.Fatal("deleted user can still authenticate")
	}
	if _, err := svc.CheckKey(plaintext); err == nil {
		t.Fatal("key of deleted user still works")
	}
	if _, _, err := svc.SessionUser("any"); err == nil {
		t.Fatal("unexpected session")
	}

	all, err := st.Events().All()
	if err != nil {
		t.Fatal(err)
	}
	sawDeleted := false
	for _, ev := range all {
		if ev.AggregateID == victim.ID && ev.Type == EvUserDeleted {
			sawDeleted = true
		}
		if strings.Contains(string(ev.Payload), "max@x.de") {
			t.Fatalf("personal data survived erasure: %s", ev.Payload)
		}
		if strings.Contains(string(ev.Payload), plaintext) {
			t.Fatalf("key material survived erasure: %s", ev.Payload)
		}
	}
	if !sawDeleted {
		t.Fatal("UserDeleted event missing")
	}
	// admin unaffected
	if _, _, err := svc.Authenticate("admin@x", "pw"); err != nil {
		t.Fatalf("admin broken after erasure: %v", err)
	}
	_ = admin
}

func openSqliteStore(t *testing.T) *SqliteStore {
	t.Helper()
	dir := t.TempDir()
	st, err := OpenSqliteStore(filepath.Join(dir, "auth"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

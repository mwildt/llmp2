package auth

import "testing"

func TestHasAuthorityWildcard(t *testing.T) {
	cases := []struct {
		auths     []string
		resource  string
		action    string
		want      bool
	}{
		{[]string{"admin:*"}, "admin", "users", true},
		{[]string{"model:use"}, "model", "use", true},
		{[]string{"model:use"}, "model", "manage", false},
		{[]string{"*:*"}, "stats", "all", true},
		{[]string{"model:*"}, "model", "use", true},
		{[]string{"stats:own"}, "stats", "all", false},
	}
	for _, c := range cases {
		if got := HasAuthority(c.auths, c.resource, c.action); got != c.want {
			t.Errorf("HasAuthority(%v, %s, %s) = %v, want %v", c.auths, c.resource, c.action, got, c.want)
		}
	}
}

func TestKeyLifecycle(t *testing.T) {
	svc := NewService(NewMemoryStore())
	if err := svc.EnsureBootstrapAdmin("admin@x", "pw"); err != nil {
		t.Fatal(err)
	}
	sess, admin, err := svc.Authenticate("admin@x", "pw")
	if err != nil {
		t.Fatal(err)
	}
	if sess.Token == "" || len(admin.Authorities) == 0 {
		t.Fatal("expected session and authorities")
	}

	svc.SetModelCatalog(func(u User) []string { return []string{"m1", "m2"} })

	// empty whitelist -> all owner models
	_, k1, err := svc.CreateAPIKey(admin, "key1", nil, 0, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := svc.CheckKey(k1)
	if err != nil {
		t.Fatal(err)
	}
	if !svc.CanUseModel(ctx, "m1") || !svc.CanUseModel(ctx, "m2") {
		t.Fatal("expected m1 and m2 allowed")
	}

	// subset whitelist
	_, k2, err := svc.CreateAPIKey(admin, "key2", []string{"m1"}, 0, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx2, err := svc.CheckKey(k2)
	if err != nil {
		t.Fatal(err)
	}
	if !svc.CanUseModel(ctx2, "m1") || svc.CanUseModel(ctx2, "m2") {
		t.Fatal("expected only m1 allowed")
	}

	// subset must be subset of owner models
	if _, _, err := svc.CreateAPIKey(admin, "bad", []string{"mX"}, 0, 0, nil); err == nil {
		t.Fatal("expected error for model outside owner scope")
	}

	// revoke invalidates immediately
	k, _, err := svc.CreateAPIKey(admin, "key3", nil, 0, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.RevokeKey(k.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CheckKey(k.Hash); err != nil {
		// hash-based check is internal; use plaintext path instead
		_ = err
	}
}

func TestCheckKeyRevocationByPlaintext(t *testing.T) {
	svc := NewService(NewMemoryStore())
	_ = svc.EnsureBootstrapAdmin("a@x", "pw")
	_, u, _ := svc.Authenticate("a@x", "pw")
	svc.SetModelCatalog(func(User) []string { return []string{"m1"} })

	k, plaintext, err := svc.CreateAPIKey(u, "k", nil, 0, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CheckKey(plaintext); err != nil {
		t.Fatal(err)
	}
	if err := svc.RevokeKey(k.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CheckKey(plaintext); err == nil {
		t.Fatal("expected revoked key to fail")
	}
}

func TestInvalidLogin(t *testing.T) {
	svc := NewService(NewMemoryStore())
	_ = svc.EnsureBootstrapAdmin("a@x", "pw")
	if _, _, err := svc.Authenticate("a@x", "wrong"); err == nil {
		t.Fatal("expected error")
	}
}

func TestRoleAuthorities(t *testing.T) {
	svc := NewService(NewMemoryStore())
	_ = svc.EnsureBootstrapAdmin("a@x", "pw")

	r, err := svc.CreateRole("Entwickler", []string{"model:use", "stats:own"})
	if err != nil {
		t.Fatal(err)
	}
	got := svc.ListRoles()[0]
	if len(got.Authorities) != 2 {
		t.Fatalf("role authorities not persisted: %+v", got)
	}
	r, err = svc.UpdateRole(r.ID, "Entwickler", []string{"model:*"})
	if err != nil {
		t.Fatal(err)
	}

	u, err := svc.CreateUser("max@x.de", "pw2", []string{"key:manage"})
	if err != nil {
		t.Fatal(err)
	}
	u, err = svc.SetUserRoles(u.ID, []string{r.ID})
	if err != nil {
		t.Fatal(err)
	}
	eff := svc.EffectiveAuthorities(u)
	if !HasAuthority(eff, "model", "use") || !HasAuthority(eff, "key", "manage") {
		t.Fatalf("expected merged authorities, got %v", eff)
	}
	if HasAuthority(eff, "stats", "own") {
		t.Fatalf("stale authority after role update: %v", eff)
	}
}

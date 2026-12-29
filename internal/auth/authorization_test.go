package auth

import "testing"

func TestWhitelistRevalidatesCurrentOwnerRights(t *testing.T) {
	store := NewMemoryStore()
	svc := NewService(store)
	u, err := svc.CreateUser("user@x", "pw", []string{"model:use", "key:manage"})
	if err != nil {
		t.Fatal(err)
	}
	models := []string{"m1", "m2"}
	svc.SetModelCatalog(func(User) []string { return models })
	key, plaintext, err := svc.CreateAPIKey(u, "key", []string{"m1"}, 0, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := svc.CheckKey(plaintext)
	if err != nil {
		t.Fatal(err)
	}
	if !svc.CanUseModel(ctx, "m1") {
		t.Fatal("whitelisted model should be allowed")
	}
	models = nil
	if svc.CanUseModel(ctx, "m1") {
		t.Fatal("revoked catalog grant must apply to cached key contexts")
	}
	models = []string{"m1"}
	u.Authorities = []string{"key:manage"}
	if err := svc.UpdateUser(u); err != nil {
		t.Fatal(err)
	}
	if svc.CanUseModel(ctx, "m1") {
		t.Fatal("revoked model authority must apply to cached key contexts")
	}
	ctx, err = svc.CheckKey(plaintext)
	if err != nil {
		t.Fatal(err)
	}
	if len(ctx.AllowedModels) != 0 {
		t.Fatalf("authority update did not invalidate cache: %v", ctx.AllowedModels)
	}
	_ = key
}

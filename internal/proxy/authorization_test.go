package proxy

import (
	"testing"

	"github.com/mwildt/llmp2/internal/auth"
	"github.com/mwildt/llmp2/internal/core/events"
)

func TestGrantChangeInvalidatesKeyCache(t *testing.T) {
	store := auth.NewMemoryStore()
	authSvc := auth.NewService(store)
	u, err := authSvc.CreateUser("user@x", "pw", []string{"model:use", "key:manage"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := authSvc.CreateRole("role", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.SetUserRoles(u.ID, []string{role.ID}); err != nil {
		t.Fatal(err)
	}
	cfg := NewMemoryConfig()
	provider, err := cfg.AddProvider(ProviderInput{Name: "provider", BaseURL: "https://example.invalid"})
	if err != nil {
		t.Fatal(err)
	}
	model, err := cfg.AddModel(provider.ID, ModelInput{UpstreamModel: "model", PublicName: "model"})
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetRoleGrants(role.ID, []ResourceRef{{Type: "model", ID: model.ID}}); err != nil {
		t.Fatal(err)
	}
	NewService(authSvc, events.NewMemoryBus(), cfg)
	_, plaintext, err := authSvc.CreateAPIKey(u, "key", nil, 0, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := authSvc.CheckKey(plaintext)
	if err != nil {
		t.Fatal(err)
	}
	if len(ctx.AllowedModels) != 1 {
		t.Fatalf("initial models = %v", ctx.AllowedModels)
	}
	if err := cfg.SetRoleGrants(role.ID, nil); err != nil {
		t.Fatal(err)
	}
	ctx, err = authSvc.CheckKey(plaintext)
	if err != nil {
		t.Fatal(err)
	}
	if len(ctx.AllowedModels) != 0 {
		t.Fatalf("grant change did not invalidate cache: %v", ctx.AllowedModels)
	}
}

package proxy

import (
	"path/filepath"
	"testing"
)

func TestIDsRemainUniqueAfterReopen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "proxy")
	cs, err := OpenConfigStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	provider, err := cs.AddProvider(ProviderInput{Name: "one", BaseURL: "https://one.invalid"})
	if err != nil {
		t.Fatal(err)
	}
	model, err := cs.AddModel(provider.ID, ModelInput{UpstreamModel: "one", PublicName: "one"})
	if err != nil {
		t.Fatal(err)
	}
	router, err := cs.AddVirtualModel(VirtualModelInput{PublicName: "router", Members: []string{model.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if err := cs.Close(); err != nil {
		t.Fatal(err)
	}

	cs, err = OpenConfigStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	provider2, err := cs.AddProvider(ProviderInput{Name: "two", BaseURL: "https://two.invalid"})
	if err != nil {
		t.Fatal(err)
	}
	model2, err := cs.AddModel(provider.ID, ModelInput{UpstreamModel: "two", PublicName: "two"})
	if err != nil {
		t.Fatal(err)
	}
	router2, err := cs.AddVirtualModel(VirtualModelInput{PublicName: "router-two", Members: []string{model.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if provider2.ID == provider.ID || model2.ID == model.ID || router2.ID == router.ID {
		t.Fatalf("reused IDs after reopen: %s %s %s", provider2.ID, model2.ID, router2.ID)
	}
	if _, ok := cs.GetProvider(provider.ID); !ok {
		t.Fatal("existing provider was overwritten")
	}
	if _, ok := cs.ModelByPublicName(model.PublicName); !ok {
		t.Fatal("existing model was overwritten")
	}
	if _, ok := cs.VirtualModelByPublicName(router.PublicName); !ok {
		t.Fatal("existing router was overwritten")
	}
}

func TestModelAndRouterNamesAreUniqueInBothDirections(t *testing.T) {
	cs := NewMemoryConfig()
	provider, err := cs.AddProvider(ProviderInput{Name: "provider", BaseURL: "https://example.invalid"})
	if err != nil {
		t.Fatal(err)
	}
	model, err := cs.AddModel(provider.ID, ModelInput{UpstreamModel: "model", PublicName: "shared"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cs.AddVirtualModel(VirtualModelInput{PublicName: "shared", Members: []string{model.ID}}); err != ErrDuplicateName {
		t.Fatalf("router with model name: %v", err)
	}
	router, err := cs.AddVirtualModel(VirtualModelInput{PublicName: "router", Members: []string{model.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cs.AddModel(provider.ID, ModelInput{UpstreamModel: "other", PublicName: router.PublicName}); err != ErrDuplicateName {
		t.Fatalf("model with router name: %v", err)
	}
	other, err := cs.AddModel(provider.ID, ModelInput{UpstreamModel: "other", PublicName: "other"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cs.UpdateModel(other.ID, ModelInput{UpstreamModel: "other", PublicName: router.PublicName}); err != ErrDuplicateName {
		t.Fatalf("update model with router name: %v", err)
	}
}

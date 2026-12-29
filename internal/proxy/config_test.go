package proxy

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestProviderLifecycleAndUniqueName(t *testing.T) {
	dir := t.TempDir()
	cs, err := OpenConfigStore(filepath.Join(dir, "proxy"))
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	key := "sk-secret"
	p, err := cs.AddProvider(ProviderInput{Name: "OpenAI", BaseURL: "https://api.openai.com/v1", APIKey: &key})
	if err != nil {
		t.Fatal(err)
	}
	if p.Slug != "openai" || !p.APIKeySet || cs.Secret(p.ID) != key {
		t.Fatalf("provider = %+v", p)
	}

	// unique name enforced
	if _, err := cs.AddProvider(ProviderInput{Name: "OpenAI", BaseURL: "https://x"}); err != ErrDuplicateName {
		t.Fatalf("duplicate name = %v", err)
	}

	// events never contain the secret
	evs, err := cs.events.All()
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evs {
		if strings.Contains(string(ev.Payload), key) {
			t.Fatal("secret leaked into event payload")
		}
	}
	if evs[0].Type != "ProviderAdded" {
		t.Fatalf("event type = %s", evs[0].Type)
	}

	// update keeps secret when api_key is nil
	enabled := false
	if _, err := cs.UpdateProvider(p.ID, ProviderInput{Name: "OpenAI 2", BaseURL: "https://api.openai.com/v1", Enabled: &enabled}); err != nil {
		t.Fatal(err)
	}
	if cs.Secret(p.ID) != key {
		t.Fatal("update lost secret")
	}

	if err := cs.DeleteProvider(p.ID); err != nil {
		t.Fatal(err)
	}
	if cs.Secret(p.ID) != "" || len(cs.ListProviders()) != 0 {
		t.Fatal("delete incomplete")
	}
}

func TestModelOnboardingAndRoleGrants(t *testing.T) {
	cs := NewMemoryConfig()
	p, err := cs.AddProvider(ProviderInput{Name: "OpenAI", BaseURL: "https://api.openai.com/v1"})
	if err != nil {
		t.Fatal(err)
	}

	// default public name: slug/upstream-model
	m, err := cs.AddModel(p.ID, ModelInput{UpstreamModel: "gpt-4o"})
	if err != nil {
		t.Fatal(err)
	}
	if m.PublicName != "openai/gpt-4o" {
		t.Fatalf("public name = %s", m.PublicName)
	}

	// public name is unique
	if _, err := cs.AddModel(p.ID, ModelInput{UpstreamModel: "gpt-4o"}); err != ErrDuplicateName {
		t.Fatalf("duplicate public name = %v", err)
	}

	// overridden public name
	m2, err := cs.AddModel(p.ID, ModelInput{UpstreamModel: "gpt-4o-mini", PublicName: "mini"})
	if err != nil || m2.PublicName != "mini" {
		t.Fatalf("m2 = %+v err=%v", m2, err)
	}

	// role grants: role with a provider grant sees both models, a model
	// grant covers exactly one model, users without roles see nothing
	if err := cs.SetRoleGrants("role_full", []ResourceRef{{Type: "provider", ID: p.ID}}); err != nil {
		t.Fatal(err)
	}
	if err := cs.SetRoleGrants("role_mini", []ResourceRef{{Type: "model", ID: m2.ID}}); err != nil {
		t.Fatal(err)
	}
	got := cs.ResolveRoleModels([]string{"role_full"})
	if len(got) != 2 || got[0] != "mini" || got[1] != "openai/gpt-4o" {
		t.Fatalf("ResolveRoleModels(full) = %v", got)
	}
	got = cs.ResolveRoleModels([]string{"role_mini"})
	if len(got) != 1 || got[0] != "mini" {
		t.Fatalf("ResolveRoleModels(mini) = %v", got)
	}
	if all := cs.ResolveRoleModels(nil); len(all) != 0 {
		t.Fatalf("ResolveRoleModels(nil) = %v", all)
	}
	// unknown resources are rejected
	if err := cs.SetRoleGrants("bad", []ResourceRef{{Type: "provider", ID: "prv_999"}}); err == nil {
		t.Fatal("expected error for unknown provider")
	}
	// provider grant covers newly onboarded models automatically
	m3, err := cs.AddModel(p.ID, ModelInput{UpstreamModel: "gpt-4.1", PublicName: "openai/gpt-4.1"})
	if err != nil {
		t.Fatal(err)
	}
	_ = m3
	got = cs.ResolveRoleModels([]string{"role_full"})
	if len(got) != 3 {
		t.Fatalf("provider grant should cover new models: %v", got)
	}
	// clearing grants removes access
	if err := cs.SetRoleGrants("role_mini", nil); err != nil {
		t.Fatal(err)
	}
	if got = cs.ResolveRoleModels([]string{"role_mini"}); len(got) != 0 {
		t.Fatalf("cleared grant still resolves: %v", got)
	}

	// enabled filter
	off := false
	if _, err := cs.UpdateModel(m2.ID, ModelInput{UpstreamModel: "gpt-4o-mini", PublicName: "mini", Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	if _, ok := cs.ModelByPublicName("mini"); ok {
		t.Fatal("disabled model still resolvable")
	}

	// delete provider removes its models
	if err := cs.DeleteProvider(p.ID); err != nil {
		t.Fatal(err)
	}
	if len(cs.ListModels()) != 0 || len(cs.PublicNames()) != 0 {
		t.Fatal("models not removed with provider")
	}
}

func TestSeedOnlyIfEmpty(t *testing.T) {
	cs := NewMemoryConfig()
	if _, err := cs.Seed("env-default", "https://x/v1", "k", []string{"m1", "m2"}); err != nil {
		t.Fatal(err)
	}
	if names := cs.PublicNames(); len(names) != 2 || names[0] != "env-default/m1" {
		t.Fatalf("seeded models = %v", names)
	}
	if all := cs.PublicNames(); len(all) != 2 {
		t.Fatalf("seeded models = %v", all)
	}
	// second seed is a no-op
	if _, err := cs.Seed("env2", "https://y/v1", "k", []string{"m3"}); err != nil {
		t.Fatal(err)
	}
	if len(cs.ListProviders()) != 1 || len(cs.PublicNames()) != 2 {
		t.Fatal("seed changed existing config")
	}
}

func TestSlugify(t *testing.T) {
	if got := Slugify("Mein Provider 42!"); got != "mein-provider-42" {
		t.Fatalf("slug = %q", got)
	}
}

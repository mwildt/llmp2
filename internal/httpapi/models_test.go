package httpapi

import (
	"net/http"
	"testing"

	"github.com/mwildt/llmp2/internal/auth"
	"github.com/mwildt/llmp2/internal/core/events"
	"github.com/mwildt/llmp2/internal/proxy"
	"github.com/mwildt/llmp2/internal/stats"
)

func TestOwnerModelsUsesCurrentCatalog(t *testing.T) {
	bus := events.NewMemoryBus()
	authSvc := auth.NewService(auth.NewMemoryStore())
	if err := authSvc.EnsureBootstrapAdmin("admin@x", "pw"); err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.CreateUser("user@x", "pw", []string{"model:use", "key:manage"}); err != nil {
		t.Fatal(err)
	}
	cfg := proxy.NewMemoryConfig()
	provider, err := cfg.AddProvider(proxy.ProviderInput{Name: "provider", BaseURL: "https://example.invalid"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.AddModel(provider.ID, proxy.ModelInput{UpstreamModel: "model", PublicName: "model"}); err != nil {
		t.Fatal(err)
	}
	role, err := authSvc.CreateRole("role", nil)
	if err != nil {
		t.Fatal(err)
	}
	users := authSvc.ListUsers()
	var user auth.User
	for _, candidate := range users {
		if candidate.Email == "user@x" {
			user = candidate
		}
	}
	if _, err := authSvc.SetUserRoles(user.ID, []string{role.ID}); err != nil {
		t.Fatal(err)
	}
	models := cfg.ListModels()
	if err := cfg.SetRoleGrants(role.ID, []proxy.ResourceRef{{Type: "model", ID: models[0].ID}}); err != nil {
		t.Fatal(err)
	}
	proxySvc := proxy.NewService(authSvc, bus, cfg)
	statsSvc := stats.NewService(bus, "")
	t.Cleanup(statsSvc.Close)
	f := newFixture(t, authSvc, proxySvc, statsSvc, bus)
	f.login("user@x", "pw")

	var response struct {
		Models []string `json:"models"`
	}
	if code := f.do(http.MethodGet, "/api/models", "", &response); code != http.StatusOK {
		t.Fatalf("models status = %d", code)
	}
	if len(response.Models) != 1 || response.Models[0] != "model" {
		t.Fatalf("models = %v", response.Models)
	}
	if err := cfg.SetRoleGrants(role.ID, nil); err != nil {
		t.Fatal(err)
	}
	if code := f.do(http.MethodGet, "/api/models", "", &response); code != http.StatusOK {
		t.Fatalf("models after revocation status = %d", code)
	}
	if len(response.Models) != 0 {
		t.Fatalf("models after revocation = %v", response.Models)
	}
}

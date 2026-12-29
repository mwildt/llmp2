package httpapi

import (
	"net/http"
	"testing"

	"github.com/mwildt/llmp2/internal/auth"
	"github.com/mwildt/llmp2/internal/core/events"
	"github.com/mwildt/llmp2/internal/proxy"
	"github.com/mwildt/llmp2/internal/stats"
)

func TestScopedAuthorities(t *testing.T) {
	bus := events.NewMemoryBus()
	authSvc := auth.NewService(auth.NewMemoryStore())
	if err := authSvc.EnsureBootstrapAdmin("admin@x", "pw"); err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.CreateUser("users@x", "pw", []string{"user:manage"}); err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.CreateUser("keys@x", "pw", []string{"key:manage"}); err != nil {
		t.Fatal(err)
	}
	proxySvc := proxy.NewService(authSvc, bus, proxy.NewMemoryConfig())
	statsSvc := stats.NewService(bus, "")
	t.Cleanup(statsSvc.Close)
	f := newFixture(t, authSvc, proxySvc, statsSvc, bus)

	f.login("users@x", "pw")
	if code := f.do(http.MethodGet, "/api/admin/users", "", nil); code != http.StatusOK {
		t.Fatalf("user manager list users = %d", code)
	}
	if code := f.do(http.MethodGet, "/api/admin/roles", "", nil); code != http.StatusOK {
		t.Fatalf("user manager list roles = %d", code)
	}
	if code := f.do(http.MethodGet, "/api/admin/providers", "", nil); code != http.StatusForbidden {
		t.Fatalf("user manager list providers = %d", code)
	}
	if code := f.do(http.MethodPost, "/api/keys", `{"name":"forbidden"}`, nil); code != http.StatusForbidden {
		t.Fatalf("user manager create key = %d", code)
	}
	f.logout()

	f.login("keys@x", "pw")
	if code := f.do(http.MethodPost, "/api/keys", `{"name":"allowed"}`, nil); code != http.StatusCreated {
		t.Fatalf("key manager create key = %d", code)
	}
	if code := f.do(http.MethodGet, "/api/admin/users", "", nil); code != http.StatusForbidden {
		t.Fatalf("key manager list users = %d", code)
	}
}

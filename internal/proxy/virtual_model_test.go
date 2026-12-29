package proxy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// TestVirtualModelCRUD verifies creation, uniqueness, member validation and
// deletion of virtual models.
func TestVirtualModelCRUD(t *testing.T) {
	cs := NewMemoryConfig()
	pv, _ := cs.AddProvider(ProviderInput{Name: "A", BaseURL: "https://a/v1"})
	m1, _ := cs.AddModel(pv.ID, ModelInput{UpstreamModel: "m1", PublicName: "a/m1", AllowedGroups: []string{"*"}})
	m2, _ := cs.AddModel(pv.ID, ModelInput{UpstreamModel: "m2", PublicName: "a/m2", AllowedGroups: []string{"*"}})

	vm, err := cs.AddVirtualModel(VirtualModelInput{
		PublicName: "team-router", Members: []string{m1.ID, m2.ID}, AllowedGroups: []string{"*"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if vm.PublicName != "team-router" || len(vm.Members) != 2 {
		t.Fatalf("vm = %+v", vm)
	}

	// unique across virtual models and models
	if _, err := cs.AddVirtualModel(VirtualModelInput{PublicName: "team-router", Members: []string{m1.ID}}); err != ErrDuplicateName {
		t.Fatalf("duplicate vm name = %v", err)
	}
	if _, err := cs.AddVirtualModel(VirtualModelInput{PublicName: "a/m1", Members: []string{m1.ID}}); err != ErrDuplicateName {
		t.Fatalf("model name clash = %v", err)
	}
	// unknown member
	if _, err := cs.AddVirtualModel(VirtualModelInput{PublicName: "x", Members: []string{"mdl_999"}}); err == nil {
		t.Fatal("expected error for unknown member")
	}

	// public names include the router
	found := false
	for _, n := range cs.PublicNames() {
		if n == "team-router" {
			found = true
		}
	}
	if !found {
		t.Fatalf("PublicNames = %v", cs.PublicNames())
	}

	// group release
	got := cs.ModelsForGroups([]string{"devs"})
	hasVM := false
	for _, n := range got {
		if n == "team-router" {
			hasVM = true
		}
	}
	if !hasVM {
		t.Fatalf("ModelsForGroups(devs) = %v", got)
	}

	if err := cs.DeleteVirtualModel(vm.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := cs.VirtualModelByPublicName("team-router"); ok {
		t.Fatal("vm still resolvable after delete")
	}
}

// TestVirtualModelRoundRobinAndFailover routes requests through a virtual
// model: round-robin across members, failover on 5xx, max 3 attempts.
func TestVirtualModelRoundRobinAndFailover(t *testing.T) {
	var callCount int64
	called := make(chan string, 16)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		model, _ := req["model"].(string)
		called <- model
		// the very first upstream call fails with 500 -> failover
		if atomic.AddInt64(&callCount, 1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"ok","choices":[]}`))
	}))
	defer up.Close()

	_, p, u := newTestStack(up, nil)
	cfg := p.config
	pv := cfg.ListProviders()[0]
	m1, _ := cfg.AddModel(pv.ID, ModelInput{UpstreamModel: "member-1", PublicName: "rr/one", AllowedGroups: []string{"*"}})
	m2, _ := cfg.AddModel(pv.ID, ModelInput{UpstreamModel: "member-2", PublicName: "rr/two", AllowedGroups: []string{"*"}})
	if _, err := cfg.AddVirtualModel(VirtualModelInput{
		PublicName: "team", Members: []string{m1.ID, m2.ID}, AllowedGroups: []string{"*"},
	}); err != nil {
		t.Fatal(err)
	}

	_, plaintext, _ := p.auth.CreateAPIKey(*u, "k", nil, 0, 0, nil)

	doRequest := func() int {
		body, _ := json.Marshal(map[string]any{"model": "team"})
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body)))
		req.Header.Set("Authorization", "Bearer "+plaintext)
		ctx, _ := p.KeyFromRequest(req)
		w := httptest.NewRecorder()
		p.Forward(w, req, ctx, body)
		return w.Code
	}

	// request 1: rr starts at member-1 which fails with 500 -> failover to member-2
	if code := doRequest(); code != http.StatusOK {
		t.Fatalf("request 1 = %d", code)
	}
	if first, second := <-called, <-called; first != "member-1" || second != "member-2" {
		t.Fatalf("calls = [%s %s], want [member-1 member-2]", first, second)
	}

	// request 2: rr advanced -> member-2 first, succeeds without failover
	if code := doRequest(); code != http.StatusOK {
		t.Fatalf("request 2 = %d", code)
	}
	if next := <-called; next != "member-2" {
		t.Fatalf("third call = %s, want member-2", next)
	}

	// virtual model appears in /v1/models for the key
	req2 := httptest.NewRequest(http.MethodGet, "/", nil)
	req2.Header.Set("Authorization", "Bearer "+plaintext)
	ctx2, _ := p.KeyFromRequest(req2)
	models := p.Models(ctx2)
	if len(models) != 3 { // rr/one, rr/two, team
		t.Fatalf("models = %v", models)
	}
}

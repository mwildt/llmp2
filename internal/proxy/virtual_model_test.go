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
	m1, _ := cs.AddModel(pv.ID, ModelInput{UpstreamModel: "m1", PublicName: "a/m1"})
	m2, _ := cs.AddModel(pv.ID, ModelInput{UpstreamModel: "m2", PublicName: "a/m2"})

	vm, err := cs.AddVirtualModel(VirtualModelInput{
		PublicName: "team-router", Members: []string{m1.ID, m2.ID},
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

	// role grant on the virtual model
	if err := cs.SetRoleGrants("role_dev", []ResourceRef{{Type: "virtual_model", ID: vm.ID}}); err != nil {
		t.Fatal(err)
	}
	got := cs.ResolveRoleModels([]string{"role_dev"})
	if len(got) != 1 || got[0] != "team-router" {
		t.Fatalf("ResolveRoleModels(role_dev) = %v", got)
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
	m1, _ := cfg.AddModel(pv.ID, ModelInput{UpstreamModel: "member-1", PublicName: "rr/one"})
	m2, _ := cfg.AddModel(pv.ID, ModelInput{UpstreamModel: "member-2", PublicName: "rr/two"})
	if _, err := cfg.AddVirtualModel(VirtualModelInput{
		PublicName: "team", Members: []string{m1.ID, m2.ID},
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

// TestHealthAwareRouting verifies that dispatch skips down members, prefers
// stable over unstable ones and answers 503 when all members are down.
func TestHealthAwareRouting(t *testing.T) {
	called := make(chan string, 16)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		model, _ := req["model"].(string)
		called <- model
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"ok","choices":[]}`))
	}))
	defer up.Close()

	_, p, u := newTestStack(up, nil)
	cfg := p.config
	pv := cfg.ListProviders()[0]
	m1, _ := cfg.AddModel(pv.ID, ModelInput{UpstreamModel: "h-one", PublicName: "h/one"})
	m2, _ := cfg.AddModel(pv.ID, ModelInput{UpstreamModel: "h-two", PublicName: "h/two"})
	if _, err := cfg.AddVirtualModel(VirtualModelInput{
		PublicName: "h-team", Members: []string{m1.ID, m2.ID},
	}); err != nil {
		t.Fatal(err)
	}
	_, plaintext, _ := p.auth.CreateAPIKey(*u, "k", nil, 0, 0, nil)

	doRequest := func() int {
		body, _ := json.Marshal(map[string]any{"model": "h-team"})
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body)))
		req.Header.Set("Authorization", "Bearer "+plaintext)
		ctx, _ := p.KeyFromRequest(req)
		w := httptest.NewRecorder()
		p.Forward(w, req, ctx, body)
		return w.Code
	}

	// member-1 unstable, member-2 stable -> member-2 must win the ranking
	p.health.Record(m1.ID, true)
	p.health.Record(m1.ID, true)
	if got := p.health.Status(m1.ID); got != StatusUnstable {
		t.Fatalf("m1 = %s, want unstable", got)
	}
	if code := doRequest(); code != http.StatusOK {
		t.Fatalf("request = %d", code)
	}
	if next := <-called; next != "h-two" {
		t.Fatalf("call = %s, want h-two (stable preferred)", next)
	}

	// both down -> 503 model_unavailable, kein upstream-call
	p.health.Record(m1.ID, true)
	p.health.Record(m1.ID, true)
	p.health.Record(m1.ID, true)
	p.health.Record(m2.ID, true)
	for i := 0; i < 5; i++ {
		p.health.Record(m2.ID, true)
	}
	if got := p.health.Status(m1.ID); got != StatusDown {
		t.Fatalf("m1 = %s, want down", got)
	}
	if got := p.health.Status(m2.ID); got != StatusDown {
		t.Fatalf("m2 = %s, want down", got)
	}
	w := httptest.NewRecorder()
	body, _ := json.Marshal(map[string]any{"model": "h-team"})
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer "+plaintext)
	ctx, _ := p.KeyFromRequest(req)
	p.Forward(w, req, ctx, body)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("code = %d, want 503", w.Code)
	}
	select {
	case m := <-called:
		t.Fatalf("unexpected upstream call to %s while all down", m)
	default:
	}
}

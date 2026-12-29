package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mwildt/llmp2/internal/auth"
	"github.com/mwildt/llmp2/internal/core/events"
	"github.com/mwildt/llmp2/internal/proxy"
	"github.com/mwildt/llmp2/internal/stats"
)

type fixture struct {
	t         *testing.T
	ts        *httptest.Server
	authSvc   *auth.Service
	lastUsers []userSummary
}

type userSummary struct {
	ID    string `json:"id"`
	Email string `json:"email"`
}

func newFixture(t *testing.T, authSvc *auth.Service, proxySvc *proxy.Service, statsSvc *stats.Service, bus events.Bus) *fixture {
	t.Helper()
	ts := httptest.NewServer(New(authSvc, proxySvc, statsSvc, bus, ""))
	ts.Client().Jar, _ = cookiejar.New(nil)
	t.Cleanup(ts.Close)
	return &fixture{t: t, ts: ts, authSvc: authSvc}
}

func (f *fixture) do(method, path, body string, out any) int {
	f.t.Helper()
	var req *http.Request
	if body == "" {
		req, _ = http.NewRequest(method, f.ts.URL+path, nil)
	} else {
		req, _ = http.NewRequest(method, f.ts.URL+path, bytes.NewBufferString(body))
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.ts.Client().Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			f.t.Fatalf("decode response: %v", err)
		}
	}
	return resp.StatusCode
}

func (f *fixture) login(email, password string) {
	f.t.Helper()
	if code := f.do(http.MethodPost, "/api/login", `{"email":"`+email+`","password":"`+password+`"}`, nil); code != http.StatusOK {
		f.t.Fatalf("login %s = %d", email, code)
	}
}

func (f *fixture) logout() {
	f.do(http.MethodPost, "/api/logout", "", nil)
}

func (f *fixture) createUser(email, password string, auths []string) string {
	f.t.Helper()
	body, _ := json.Marshal(map[string]any{"email": email, "password": password, "authorities": auths})
	var out userSummary
	if code := f.do(http.MethodPost, "/api/admin/users", string(body), &out); code != http.StatusCreated {
		f.t.Fatalf("create user = %d", code)
	}
	return out.ID
}

func (f *fixture) userID(email string) string {
	f.t.Helper()
	var users []userSummary
	if code := f.do(http.MethodGet, "/api/admin/users", "", &users); code != http.StatusOK {
		f.t.Fatalf("list users = %d", code)
	}
	for _, u := range users {
		if u.Email == email {
			return u.ID
		}
	}
	f.t.Fatalf("user %s not found", email)
	return ""
}

func TestAdminUserManagement(t *testing.T) {
	bus := events.NewMemoryBus()
	authSvc := auth.NewService(auth.NewMemoryStore())
	if err := authSvc.EnsureBootstrapAdmin("admin@x", "pw"); err != nil {
		t.Fatal(err)
	}
	up := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(up.Close)
	cfg := proxy.NewMemoryConfig()
	pv, _ := cfg.AddProvider(proxy.ProviderInput{Name: "test", BaseURL: up.URL})
	_, _ = cfg.AddModel(pv.ID, proxy.ModelInput{UpstreamModel: "m1", PublicName: "m1"})
	proxySvc := proxy.NewService(authSvc, bus, cfg)
	statsSvc := stats.NewService(bus, "")
	t.Cleanup(statsSvc.Close)
	f := newFixture(t, authSvc, proxySvc, statsSvc, bus)

	// non-admin cannot access admin endpoints
	f.login("admin@x", "pw")
	victim := f.createUser("max@x.de", "pw2", []string{"key:manage"})
	f.logout()
	f.login("max@x.de", "pw2")
	if code := f.do(http.MethodGet, "/api/admin/users", "", nil); code != http.StatusForbidden {
		t.Fatalf("non-admin list users = %d, want 403", code)
	}
	f.logout()

	// admin lists users
	f.login("admin@x", "pw")
	var users []userSummary
	if code := f.do(http.MethodGet, "/api/admin/users", "", &users); code != http.StatusOK || len(users) != 2 {
		t.Fatalf("list users = %d len=%d", code, len(users))
	}

	// change authorities
	body, _ := json.Marshal(map[string]any{"authorities": []string{"model:use", "key:manage"}})
	if code := f.do(http.MethodPut, "/api/admin/users/"+victim+"/authorities", string(body), nil); code != http.StatusOK {
		t.Fatalf("set authorities = %d", code)
	}

	// cannot delete yourself
	self := f.userID("admin@x")
	if code := f.do(http.MethodDelete, "/api/admin/users/"+self, "", nil); code != http.StatusBadRequest {
		t.Fatalf("self delete = %d, want 400", code)
	}

	// GDPR delete removes the user
	if code := f.do(http.MethodDelete, "/api/admin/users/"+victim, "", nil); code != http.StatusNoContent {
		t.Fatalf("delete user = %d", code)
	}
	if code := f.do(http.MethodGet, "/api/admin/users", "", &users); code != http.StatusOK || len(users) != 1 {
		t.Fatalf("users after delete = %d len=%d", code, len(users))
	}
	// deleted user can no longer log in
	f.logout()
	if code := f.do(http.MethodPost, "/api/login", `{"email":"max@x.de","password":"pw2"}`, nil); code != http.StatusUnauthorized {
		t.Fatalf("deleted user login = %d, want 401", code)
	}
}

func TestAdminCreateUserValidation(t *testing.T) {
	bus := events.NewMemoryBus()
	authSvc := auth.NewService(auth.NewMemoryStore())
	_ = authSvc.EnsureBootstrapAdmin("admin@x", "pw")
	up := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(up.Close)
	cfg := proxy.NewMemoryConfig()
	pv, _ := cfg.AddProvider(proxy.ProviderInput{Name: "test", BaseURL: up.URL})
	_, _ = cfg.AddModel(pv.ID, proxy.ModelInput{UpstreamModel: "m1", PublicName: "m1"})
	proxySvc := proxy.NewService(authSvc, bus, cfg)
	statsSvc := stats.NewService(bus, "")
	t.Cleanup(statsSvc.Close)
	f := newFixture(t, authSvc, proxySvc, statsSvc, bus)

	f.login("admin@x", "pw")
	if code := f.do(http.MethodPost, "/api/admin/users", `{"email":"","password":""}`, nil); code != http.StatusBadRequest {
		t.Fatalf("empty body = %d, want 400", code)
	}
	if code := f.do(http.MethodPost, "/api/admin/users", `{"email":"a@x","password":"p","authorities":[]}`, nil); code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	if code := f.do(http.MethodPost, "/api/admin/users", `{"email":"a@x","password":"p","authorities":[]}`, nil); code != http.StatusConflict {
		t.Fatalf("duplicate = %d, want 409", code)
	}
}

func TestAuditTrail(t *testing.T) {
	bus := events.NewMemoryBus()
	authSvc := auth.NewService(auth.NewMemoryStore())
	_ = authSvc.EnsureBootstrapAdmin("admin@x", "pw")
	up := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(up.Close)
	cfg := proxy.NewMemoryConfig()
	pv, _ := cfg.AddProvider(proxy.ProviderInput{Name: "test", BaseURL: up.URL})
	_, _ = cfg.AddModel(pv.ID, proxy.ModelInput{UpstreamModel: "m1", PublicName: "m1"})
	proxySvc := proxy.NewService(authSvc, bus, cfg)
	statsSvc := stats.NewService(bus, "")
	t.Cleanup(statsSvc.Close)
	f := newFixture(t, authSvc, proxySvc, statsSvc, bus)

	f.login("admin@x", "pw")
	f.do(http.MethodPost, "/api/keys", `{"name":"k"}`, nil)
	f.do(http.MethodPost, "/api/login", `{"email":"admin@x","password":"wrong"}`, nil)

	var entries []stats.AuditEntry
	if code := f.do(http.MethodGet, "/api/admin/audit", "", &entries); code != http.StatusOK {
		t.Fatalf("audit = %d", code)
	}
	actions := map[string]int{}
	for _, e := range entries {
		actions[e.Action]++
	}
	if actions["login.success"] == 0 || actions["apikey.created"] == 0 || actions["login.failed"] == 0 {
		t.Fatalf("audit entries = %+v", entries)
	}
	var created struct {
		ID string `json:"id"`
	}
	f.do(http.MethodPost, "/api/keys", `{"name":"revoke-me"}`, &created)
	f.do(http.MethodDelete, "/api/keys/"+created.ID, "", nil)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		f.do(http.MethodGet, "/api/admin/audit", "", &entries)
		if actions["apikey.revoked"] == 0 {
			actions = map[string]int{}
			for _, entry := range entries {
				actions[entry.Action]++
			}
			if actions["apikey.revoked"] > 0 {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("revocation was not audited: %+v", entries)
}

func TestRolesAndModelAccess(t *testing.T) {
	bus := events.NewMemoryBus()
	authSvc := auth.NewService(auth.NewMemoryStore())
	_ = authSvc.EnsureBootstrapAdmin("admin@x", "pw")
	up := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(up.Close)
	cfg := proxy.NewMemoryConfig()
	proxySvc := proxy.NewService(authSvc, bus, cfg)
	statsSvc := stats.NewService(bus, "")
	t.Cleanup(statsSvc.Close)
	f := newFixture(t, authSvc, proxySvc, statsSvc, bus)

	f.login("admin@x", "pw")

	// provider + zwei modelle
	var provider struct{ ID string }
	if code := f.do(http.MethodPost, "/api/admin/providers", `{"name":"Open AI","base_url":"`+up.URL+`"}`, &provider); code != http.StatusCreated {
		t.Fatalf("create provider = %d", code)
	}
	var m1 struct{ ID string }
	if code := f.do(http.MethodPost, "/api/admin/providers/"+provider.ID+"/models", `{"upstream_model":"gpt-4o"}`, &m1); code != http.StatusCreated {
		t.Fatalf("onboard m1 = %d", code)
	}
	var m2 struct{ ID string }
	if code := f.do(http.MethodPost, "/api/admin/providers/"+provider.ID+"/models", `{"upstream_model":"gpt-4o-mini","public_name":"mini"}`, &m2); code != http.StatusCreated {
		t.Fatalf("onboard m2 = %d", code)
	}

	// rolle anlegen und ihr den provider freigeben
	var role struct{ ID string }
	if code := f.do(http.MethodPost, "/api/admin/roles", `{"name":"Projekt_x"}`, &role); code != http.StatusCreated {
		t.Fatalf("create role = %d", code)
	}
	// duplicate -> 409
	if code := f.do(http.MethodPost, "/api/admin/roles", `{"name":"Projekt_x"}`, nil); code != http.StatusConflict {
		t.Fatalf("duplicate role = %d", code)
	}
	grants := `{"resources":[{"type":"provider","id":"` + provider.ID + `"},{"type":"model","id":"` + m2.ID + `"}]}`
	// NOTE: provider grant already covers m2; the model grant shows both ref types work
	if code := f.do(http.MethodPut, "/api/admin/roles/"+role.ID+"/grants", grants, nil); code != http.StatusOK {
		t.Fatalf("set grants = %d", code)
	}

	// user mit rolle: sieht beide modelle
	f.createUser("dev@x.de", "pw", []string{"model:use", "key:manage"})
	if code := f.do(http.MethodPut, "/api/admin/users/"+f.userID("dev@x.de")+"/roles", `{"role_ids":["`+role.ID+`"]}`, nil); code != http.StatusOK {
		t.Fatalf("assign roles = %d", code)
	}
	f.logout()
	f.login("dev@x.de", "pw")
	keyModels := func() []string {
		var created struct{ Key string }
		if code := f.do(http.MethodPost, "/api/keys", `{"name":"k"}`, &created); code != http.StatusCreated {
			t.Fatalf("create key = %d", code)
		}
		req, _ := http.NewRequest(http.MethodGet, f.ts.URL+"/v1/models", nil)
		req.Header.Set("Authorization", "Bearer "+created.Key)
		res, err := f.ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var list struct {
			Data []struct{ ID string } `json:"data"`
		}
		if err := json.NewDecoder(res.Body).Decode(&list); err != nil {
			t.Fatal(err)
		}
		out := make([]string, 0, len(list.Data))
		for _, d := range list.Data {
			out = append(out, d.ID)
		}
		return out
	}
	got := keyModels()
	if len(got) != 2 || got[0] != "mini" || got[1] != "open-ai/gpt-4o" {
		t.Fatalf("models for role user = %v", got)
	}

	// user ohne rolle: sieht keine modelle
	f.logout()
	f.login("admin@x", "pw")
	f.createUser("plain@x.de", "pw", []string{"model:use", "key:manage"})
	f.logout()
	f.login("plain@x.de", "pw")
	got = keyModels()
	if len(got) != 0 {
		t.Fatalf("models for role-less user = %v", got)
	}

	// rolle entziehen -> cache invalidiert -> keine modelle mehr
	f.logout()
	f.login("admin@x", "pw")
	if code := f.do(http.MethodPut, "/api/admin/users/"+f.userID("dev@x.de")+"/roles", `{"role_ids":[]}`, nil); code != http.StatusOK {
		t.Fatalf("unassign roles = %d", code)
	}
	f.logout()
	f.login("dev@x.de", "pw")
	got = keyModels()
	if len(got) != 0 {
		t.Fatalf("models after role removal = %v", got)
	}
}

func TestProviderKeyValidationAndRemoteModels(t *testing.T) {
	// mock provider: /models requires the right key
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer good-key" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"bad key"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"zeta"},{"id":"alpha"}]}`))
	}))
	t.Cleanup(up.Close)

	bus := events.NewMemoryBus()
	authSvc := auth.NewService(auth.NewMemoryStore())
	_ = authSvc.EnsureBootstrapAdmin("admin@x", "pw")
	cfg := proxy.NewMemoryConfig()
	proxySvc := proxy.NewService(authSvc, bus, cfg)
	statsSvc := stats.NewService(bus, "")
	t.Cleanup(statsSvc.Close)
	f := newFixture(t, authSvc, proxySvc, statsSvc, bus)
	f.login("admin@x", "pw")

	// falscher key -> 502 mit meldung
	if code := f.do(http.MethodPost, "/api/admin/providers/validate", `{"base_url":"`+up.URL+`","api_key":"wrong"}`, nil); code != http.StatusBadGateway {
		t.Fatalf("validate wrong key = %d, want 502", code)
	}
	// richtiger key -> 200 + sortierte modelliste
	var res struct {
		OK     bool                `json:"ok"`
		Models []proxy.RemoteModel `json:"models"`
	}
	if code := f.do(http.MethodPost, "/api/admin/providers/validate", `{"base_url":"`+up.URL+`","api_key":"good-key"}`, &res); code != http.StatusOK {
		t.Fatalf("validate good key = %d", code)
	}
	if !res.OK || len(res.Models) != 2 || res.Models[0].ID != "alpha" || res.Models[1].ID != "zeta" {
		t.Fatalf("validate result = %+v", res)
	}

	// provider anlegen und remote-models abrufen
	var provider struct{ ID string }
	if code := f.do(http.MethodPost, "/api/admin/providers", `{"name":"Mock","base_url":"`+up.URL+`","api_key":"good-key"}`, &provider); code != http.StatusCreated {
		t.Fatalf("create provider = %d", code)
	}
	var remote struct {
		Models []proxy.RemoteModel `json:"models"`
	}
	if code := f.do(http.MethodGet, "/api/admin/providers/"+provider.ID+"/remote-models", "", &remote); code != http.StatusOK {
		t.Fatalf("remote models = %d", code)
	}
	if len(remote.Models) != 2 || remote.Models[0].ID != "alpha" {
		t.Fatalf("remote models = %+v", remote)
	}
	// unbekannter provider -> 404
	if code := f.do(http.MethodGet, "/api/admin/providers/prv_999/remote-models", "", nil); code != http.StatusNotFound {
		t.Fatalf("unknown provider remote = %d, want 404", code)
	}
}

func TestModelHealthAPI(t *testing.T) {
	bus := events.NewMemoryBus()
	authSvc := auth.NewService(auth.NewMemoryStore())
	_ = authSvc.EnsureBootstrapAdmin("admin@x", "pw")
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(up.Close)
	cfg := proxy.NewMemoryConfig()
	pv, _ := cfg.AddProvider(proxy.ProviderInput{Name: "test", BaseURL: up.URL})
	m, _ := cfg.AddModel(pv.ID, proxy.ModelInput{UpstreamModel: "m1", PublicName: "m1"})
	proxySvc := proxy.NewService(authSvc, bus, cfg)
	statsSvc := stats.NewService(bus, "")
	t.Cleanup(statsSvc.Close)
	f := newFixture(t, authSvc, proxySvc, statsSvc, bus)

	f.login("admin@x", "pw")

	// anfangs stable
	var list []map[string]any
	if code := f.do(http.MethodGet, "/api/admin/health", "", &list); code != http.StatusOK {
		t.Fatalf("health = %d", code)
	}
	if len(list) != 1 || list[0]["status"] != "stable" {
		t.Fatalf("health = %v", list)
	}

	// 5 fehlgeschlagene requests -> down
	for i := 0; i < 5; i++ {
		proxySvc.Health().Record(m.ID, true)
	}
	if code := f.do(http.MethodGet, "/api/admin/health", "", &list); code != http.StatusOK {
		t.Fatalf("health = %d", code)
	}
	if list[0]["status"] != "down" {
		t.Fatalf("status = %v, want down", list[0]["status"])
	}

	// reset -> stable
	if code := f.do(http.MethodPost, "/api/admin/models/"+m.ID+"/health/reset", "", nil); code != http.StatusOK {
		t.Fatalf("reset = %d", code)
	}
	if code := f.do(http.MethodGet, "/api/admin/health", "", &list); code != http.StatusOK {
		t.Fatalf("health = %d", code)
	}
	if list[0]["status"] != "stable" {
		t.Fatalf("status after reset = %v", list[0]["status"])
	}

	// unbekanntes modell -> 404
	if code := f.do(http.MethodPost, "/api/admin/models/nope/health/reset", "", nil); code != http.StatusNotFound {
		t.Fatalf("reset unknown = %d", code)
	}
}

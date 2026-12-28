package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"testing"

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
	_, _ = cfg.Add(proxy.UpstreamInput{Name: "test", BaseURL: up.URL, Models: []string{"m1"}, APIKey: strPtr("")})
	proxySvc := proxy.NewService(authSvc, bus, cfg)
	statsSvc := stats.NewService(bus)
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
	_, _ = cfg.Add(proxy.UpstreamInput{Name: "test", BaseURL: up.URL, Models: []string{"m1"}, APIKey: strPtr("")})
	proxySvc := proxy.NewService(authSvc, bus, cfg)
	statsSvc := stats.NewService(bus)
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
	_, _ = cfg.Add(proxy.UpstreamInput{Name: "test", BaseURL: up.URL, Models: []string{"m1"}})
	proxySvc := proxy.NewService(authSvc, bus, cfg)
	statsSvc := stats.NewService(bus)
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
}

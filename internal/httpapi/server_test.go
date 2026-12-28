package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mwildt/llmp2/internal/auth"
	"github.com/mwildt/llmp2/internal/core/events"
	"github.com/mwildt/llmp2/internal/proxy"
	"github.com/mwildt/llmp2/internal/stats"
)

func newTestServer(t *testing.T) (*httptest.Server, *bytes.Buffer) {
	t.Helper()
	bus := events.NewMemoryBus()
	authSvc := auth.NewService(auth.NewMemoryStore())
	if err := authSvc.EnsureBootstrapAdmin("admin@x", "pw"); err != nil {
		t.Fatal(err)
	}
	up := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(up.Close)
	cfg := proxy.NewMemoryConfig()
	pv, _ := cfg.AddProvider(proxy.ProviderInput{Name: "test", BaseURL: up.URL})
	_, _ = cfg.AddModel(pv.ID, proxy.ModelInput{UpstreamModel: "m1", PublicName: "m1", AllowedGroups: []string{"*"}})
	proxySvc := proxy.NewService(authSvc, bus, cfg)
	statsSvc := stats.NewService(bus, "")
	t.Cleanup(statsSvc.Close)
	ts := httptest.NewServer(New(authSvc, proxySvc, statsSvc, bus, ""))
	ts.Client().Jar, _ = cookiejar.New(nil)
	t.Cleanup(ts.Close)
	return ts, nil
}

func TestLoginCreateKeyAndUseModels(t *testing.T) {
	ts, _ := newTestServer(t)
	client := ts.Client()

	// unauthenticated access is rejected
	resp, err := client.Get(ts.URL + "/api/me")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("me = %d, want 401", resp.StatusCode)
	}

	// login
	resp, err = client.Post(ts.URL+"/api/login", "application/json",
		strings.NewReader(`{"email":"admin@x","password":"pw"}`))
	if err != nil {
		t.Fatal(err)
	}
	var me map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&me)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login = %d", resp.StatusCode)
	}

	// create key
	resp, err = client.Post(ts.URL+"/api/keys", "application/json",
		strings.NewReader(`{"name":"test-key"}`))
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		Key string `json:"key"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || created.Key == "" {
		t.Fatalf("create key = %d, key present: %v", resp.StatusCode, created.Key != "")
	}

	// use key against /v1/models
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+created.Key)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var models struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&models)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(models.Data) != 1 || models.Data[0].ID != "m1" {
		t.Fatalf("models = %d %+v", resp.StatusCode, models.Data)
	}

	// invalid key is rejected
	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/v1/models", nil)
	req.Header.Set("Authorization", "Bearer sk-llmp2-bogus")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bogus key = %d, want 401", resp.StatusCode)
	}
}

func TestHealthAndSPA(t *testing.T) {
	ts, _ := newTestServer(t)
	client := ts.Client()

	resp, err := client.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz = %d", resp.StatusCode)
	}

	resp, err = client.Get(ts.URL + "/developer")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("spa = %d", resp.StatusCode)
	}
}

func strPtr(s string) *string { return &s }

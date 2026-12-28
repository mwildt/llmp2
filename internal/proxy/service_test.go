package proxy

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mwildt/llmp2/internal/auth"
	"github.com/mwildt/llmp2/internal/core/events"
)

func newTestStack(upstream *httptest.Server, models []string) (*auth.Service, *Service, *auth.User) {
	bus := events.NewMemoryBus()
	authSvc := auth.NewService(auth.NewMemoryStore())
	_ = authSvc.EnsureBootstrapAdmin("admin@x", "pw")
	_, u, _ := authSvc.Authenticate("admin@x", "pw")
	cfg := NewMemoryConfig()
	_, _ = cfg.Add(UpstreamInput{Name: "test", BaseURL: upstream.URL, Models: models, APIKey: strPtr("up-key")})
	p := NewService(authSvc, bus, cfg)
	return authSvc, p, &u
}

func strPtr(s string) *string { return &s }

func TestForwardNonStreamed(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer up-key" {
			t.Errorf("upstream auth = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "x", "choices": []any{}, "usage": map[string]any{"prompt_tokens": 5, "total_tokens": 9},
		})
	}))
	defer up.Close()
	_, p, u := newTestStack(up, []string{"m1"})

	_, plaintext, _ := p.auth.CreateAPIKey(*u, "k", nil, 0, 0, nil)

	body, _ := json.Marshal(map[string]any{"model": "m1", "stream": false})
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer "+plaintext)
	ctx, err := p.KeyFromRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	p.Forward(w, req, ctx, body)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"total_tokens":9`) {
		t.Fatalf("body not passed through: %s", w.Body.String())
	}
}

func TestForwardSSE(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer up.Close()
	_, p, u := newTestStack(up, []string{"m1"})

	_, plaintext, _ := p.auth.CreateAPIKey(*u, "k", nil, 0, 0, nil)
	body, _ := json.Marshal(map[string]any{"model": "m1", "stream": true})
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer "+plaintext)
	ctx, err := p.KeyFromRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	p.Forward(w, req, ctx, body)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "data: [DONE]") {
		t.Fatalf("SSE not streamed through: %q", w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content type = %q", ct)
	}
}

func TestForwardModelNotAllowed(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Fatal("upstream must not be called")
	}))
	defer up.Close()
	_, p, u := newTestStack(up, []string{"m1"})

	_, plaintext, _ := p.auth.CreateAPIKey(*u, "k", []string{"m1"}, 0, 0, nil)
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.Header.Set("Authorization", "Bearer "+plaintext)
	ctx, _ := p.KeyFromRequest(req)
	body, _ := json.Marshal(map[string]any{"model": "m2"})
	w := httptest.NewRecorder()
	p.Forward(w, req, ctx, body)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d", w.Code)
	}
}

func TestModelsFilteredByKey(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer up.Close()
	_, p, u := newTestStack(up, []string{"m1", "m2"})

	_, plaintext, _ := p.auth.CreateAPIKey(*u, "k", []string{"m2"}, 0, 0, nil)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer "+plaintext)
	ctx, _ := p.KeyFromRequest(req)
	models := p.Models(ctx)
	if len(models) != 1 || models[0] != "m2" {
		t.Fatalf("models = %v", models)
	}
	_ = time.Now()
}

func TestForwardFailover(t *testing.T) {
	var calls []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// candidate order is by upstream id; first fails with 500, second succeeds
		calls = append(calls, r.Host)
		if len(calls) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"boom"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"ok","choices":[],"usage":{"prompt_tokens":1,"total_tokens":2}}`))
	}))
	defer up.Close()
	_, p, u := newTestStack(up, []string{"m1"})

	// a second upstream on the same test server
	_, err := p.config.Add(UpstreamInput{Name: "second", BaseURL: up.URL, Models: []string{"m1"}})
	if err != nil {
		t.Fatal(err)
	}

	_, plaintext, _ := p.auth.CreateAPIKey(*u, "k", nil, 0, 0, nil)
	body, _ := json.Marshal(map[string]any{"model": "m1"})
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer "+plaintext)
	ctx, _ := p.KeyFromRequest(req)
	w := httptest.NewRecorder()
	p.Forward(w, req, ctx, body)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"total_tokens":2`) {
		t.Fatalf("body = %s", w.Body.String())
	}
}

func TestForwardFailoverGivesUpOn4xx(t *testing.T) {
	calls := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer up.Close()
	_, p, u := newTestStack(up, []string{"m1"})
	_, _ = p.config.Add(UpstreamInput{Name: "second", BaseURL: up.URL, Models: []string{"m1"}})

	_, plaintext, _ := p.auth.CreateAPIKey(*u, "k", nil, 0, 0, nil)
	body, _ := json.Marshal(map[string]any{"model": "m1"})
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer "+plaintext)
	ctx, _ := p.KeyFromRequest(req)
	w := httptest.NewRecorder()
	p.Forward(w, req, ctx, body)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d", w.Code)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1 (no retry on 4xx)", calls)
	}
}

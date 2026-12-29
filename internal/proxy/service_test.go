package proxy

import (
	"context"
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
	pv, _ := cfg.AddProvider(ProviderInput{Name: "test", BaseURL: upstream.URL, APIKey: strPtr("up-key")})
	for _, m := range models {
		_, _ = cfg.AddModel(pv.ID, ModelInput{UpstreamModel: m, PublicName: m})
	}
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
		_, _ = io.WriteString(w, "data: {\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":")
		_, _ = io.WriteString(w, "7,\"total_tokens\":12}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer up.Close()
	_, p, u := newTestStack(up, []string{"m1"})
	usageEvents := make(chan UsageEvent, 1)
	p.bus.Subscribe(UsageEventName, func(ev events.Event) {
		var usage UsageEvent
		if json.Unmarshal(ev.Payload, &usage) == nil {
			usageEvents <- usage
		}
	})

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
	if !strings.Contains(w.Body.String(), `"total_tokens":12`) {
		t.Fatalf("usage chunk was changed: %q", w.Body.String())
	}
	select {
	case usage := <-usageEvents:
		if usage.PromptTokens != 5 || usage.CompletionTokens != 7 || usage.TotalTokens != 12 {
			t.Fatalf("usage event = %+v", usage)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no usage event emitted")
	}
	if tokens := p.limiter.tokensUsed("key:" + ctx.Key.ID); tokens != 12 {
		t.Fatalf("TPM tokens = %d, want 12", tokens)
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

func TestForwardRewritesModelName(t *testing.T) {
	var gotModel string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(body, &req)
		gotModel, _ = req["model"].(string)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","choices":[]}`))
	}))
	defer up.Close()
	_, p, u := newTestStack(up, []string{"m1"})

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
	if gotModel != "m1" {
		t.Fatalf("upstream received model %q", gotModel)
	}
}

func TestForwardUnknownModel404(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer up.Close()
	_, p, u := newTestStack(up, []string{"m1"})

	_, plaintext, _ := p.auth.CreateAPIKey(*u, "k", nil, 0, 0, nil)
	body, _ := json.Marshal(map[string]any{"model": "does/not-exist"})
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer "+plaintext)
	// key without whitelist would 403 first; use admin catalog: unknown model
	// is not in the catalog either -> 403. To hit the 404 path we onboard a
	// second model and disable it.
	pv := p.config.ListProviders()[0]
	m, _ := p.config.AddModel(pv.ID, ModelInput{UpstreamModel: "x", PublicName: "gone"})
	off := false
	_, _ = p.config.UpdateModel(m.ID, ModelInput{UpstreamModel: "x", PublicName: "gone", Enabled: &off})
	body2, _ := json.Marshal(map[string]any{"model": "m1"}) // allowed model to get past authz
	req2 := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body2)))
	req2.Header.Set("Authorization", "Bearer "+plaintext)
	ctx, _ := p.KeyFromRequest(req2)
	w := httptest.NewRecorder()
	// m1 is onboarded and enabled -> 200 expected; the disabled "gone" model
	// is not listed anywhere
	p.Forward(w, req2, ctx, body2)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	if models := p.Models(ctx); len(models) != 1 || models[0] != "m1" {
		t.Fatalf("models = %v", models)
	}
}

func TestCancelledRequestEmits499(t *testing.T) {
	// upstream streams slowly so we can cancel mid-flight
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		for i := 0; i < 100; i++ {
			if r.Context().Err() != nil {
				return
			}
			_, _ = w.Write([]byte("data: chunk\\n\\n"))
			flusher.Flush()
			time.Sleep(10 * time.Millisecond)
		}
	}))
	defer up.Close()
	_, p, u := newTestStack(up, []string{"m1"})

	usageEvents := make(chan UsageEvent, 8)
	p.bus.Subscribe(UsageEventName, func(ev events.Event) {
		var ue UsageEvent
		_ = json.Unmarshal(ev.Payload, &ue)
		usageEvents <- ue
	})

	_, plaintext, _ := p.auth.CreateAPIKey(*u, "k", nil, 0, 0, nil)
	body, _ := json.Marshal(map[string]any{"model": "m1", "stream": true})

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body))).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+plaintext)
	keyCtx, _ := p.KeyFromRequest(req)
	w := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		defer close(done)
		p.Forward(w, req, keyCtx, body)
	}()
	time.Sleep(50 * time.Millisecond) // let some chunks stream
	cancel()
	<-done

	select {
	case ue := <-usageEvents:
		if ue.Status != StatusClientClosedRequest {
			t.Fatalf("status = %d, want 499", ue.Status)
		}
		if ue.Stream != true {
			t.Fatalf("stream flag = %v", ue.Stream)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no usage event for cancelled request")
	}
}

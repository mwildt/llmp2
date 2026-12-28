package proxy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestThrottleKeyRPM(t *testing.T) {
	calls := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","choices":[]}`))
	}))
	defer up.Close()
	_, p, u := newTestStack(up, []string{"m1"})

	_, plaintext, _ := p.auth.CreateAPIKey(*u, "k", nil, 2, 0, nil) // 2 rpm
	body, _ := json.Marshal(map[string]any{"model": "m1"})
	for i := 0; i < 3; i++ {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body)))
		req.Header.Set("Authorization", "Bearer "+plaintext)
		ctx, _ := p.KeyFromRequest(req)
		w := httptest.NewRecorder()
		p.Forward(w, req, ctx, body)
		if i < 2 && w.Code != http.StatusOK {
			t.Fatalf("request %d = %d", i, w.Code)
		}
		if i == 2 {
			if w.Code != http.StatusTooManyRequests {
				t.Fatalf("request 3 = %d, want 429", w.Code)
			}
			if w.Header().Get("Retry-After") == "" {
				t.Fatal("missing Retry-After")
			}
		}
	}
	if calls != 2 {
		t.Fatalf("upstream calls = %d, want 2", calls)
	}
}

func TestThrottleKeyTPM(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","choices":[],"usage":{"prompt_tokens":10,"total_tokens":20}}`))
	}))
	defer up.Close()
	_, p, u := newTestStack(up, []string{"m1"})

	_, plaintext, _ := p.auth.CreateAPIKey(*u, "k", nil, 0, 30, nil) // 30 tpm
	body, _ := json.Marshal(map[string]any{"model": "m1"})
	// request 1 consumes 20 tokens -> ok; request 2 (20<30) still ok and
	// consumes to 40; request 3 exceeds the 30 token budget -> 429
	codes := []int{}
	for i := 0; i < 3; i++ {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body)))
		req.Header.Set("Authorization", "Bearer "+plaintext)
		ctx, _ := p.KeyFromRequest(req)
		w := httptest.NewRecorder()
		p.Forward(w, req, ctx, body)
		codes = append(codes, w.Code)
	}
	if codes[0] != http.StatusOK || codes[1] != http.StatusOK || codes[2] != http.StatusTooManyRequests {
		t.Fatalf("codes = %v", codes)
	}
}

func TestThrottleProviderRPM(t *testing.T) {
	calls := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","choices":[]}`))
	}))
	defer up.Close()
	_, p, u := newTestStack(up, []string{"m1"})

	// provider limit: 1 rpm
	pv := p.config.ListProviders()[0]
	if _, err := p.config.UpdateProvider(pv.ID, ProviderInput{Name: pv.Name, BaseURL: pv.BaseURL, RPM: 1}); err != nil {
		t.Fatal(err)
	}

	_, plaintext, _ := p.auth.CreateAPIKey(*u, "k", nil, 0, 0, nil)
	body, _ := json.Marshal(map[string]any{"model": "m1"})
	codes := []int{}
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body)))
		req.Header.Set("Authorization", "Bearer "+plaintext)
		ctx, _ := p.KeyFromRequest(req)
		w := httptest.NewRecorder()
		p.Forward(w, req, ctx, body)
		codes = append(codes, w.Code)
	}
	if codes[0] != http.StatusOK || codes[1] != http.StatusTooManyRequests {
		t.Fatalf("codes = %v", codes)
	}
	if calls != 1 {
		t.Fatalf("upstream calls = %d", calls)
	}
}

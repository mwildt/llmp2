// Package proxy implements the chat-proxy module: OpenAI-compatible API
// surface, upstream forwarding with SSE passthrough and usage events.
package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/mwildt/llmp2/internal/auth"
	"github.com/mwildt/llmp2/internal/core/events"
)

// UsageEvent is the fire-and-forget event emitted per proxied request.
type UsageEvent struct {
	RequestID    string    `json:"request_id"`
	KeyID        string    `json:"key_id"`
	UserID       string    `json:"user_id"`
	Email        string    `json:"email"`
	Model        string    `json:"model"`
	PromptTokens int64     `json:"prompt_tokens"`
	TotalTokens  int64     `json:"total_tokens"`
	LatencyMS    int64     `json:"latency_ms"`
	Status       int       `json:"status"`
	Stream       bool      `json:"stream"`
	Timestamp    time.Time `json:"timestamp"`
}

const UsageEventName = "usage.requested"

// Service is the chat-proxy module.
type Service struct {
	auth    *auth.Service
	bus     events.Bus
	client  *http.Client
	config  *ConfigService
	limiter *throttle
	sessions sessionChecker
}

type sessionChecker interface {
	SessionUser(token string) (auth.Session, auth.User, error)
}

// NewService builds a chat-proxy service over the given upstream config.
func NewService(a *auth.Service, bus events.Bus, cfg *ConfigService) *Service {
	s := &Service{
		auth:    a,
		bus:     bus,
		client:  &http.Client{Timeout: 5 * time.Minute},
		config:  cfg,
		limiter: newThrottle(),
	}
	// Capability registry: tell auth which models exist and who may use them.
	a.SetModelCatalog(func(u auth.User) []string {
		if !auth.HasAuthority(u.Authorities, "model", "use") && !auth.HasAuthority(u.Authorities, "model", "*") {
			return nil
		}
		return cfg.Models()
	})
	return s
}

// Config exposes the upstream configuration (admin).
func (s *Service) Config() *ConfigService { return s.config }

// Models returns the models available for a key context.
func (s *Service) Models(ctx auth.KeyContext) []string {
	var out []string
	for _, m := range s.config.Models() {
		if s.auth.CanUseModel(ctx, m) {
			out = append(out, m)
		}
	}
	return out
}

// Forward proxies a /chat/completions request body to the upstream and streams
// the response back. Authorization failures return an error; upstream errors
// are passed through as responses.
func (s *Service) Forward(w http.ResponseWriter, r *http.Request, ctx auth.KeyContext, body []byte) {
	var req struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
	}
	if err := json.Unmarshal(body, &req); err != nil || req.Model == "" {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "request body must contain a model")
		return
	}
	if !s.auth.CanUseModel(ctx, req.Model) {
		writeError(w, http.StatusForbidden, "invalid_request_error", "model "+req.Model+" not allowed for this key")
		return
	}
	if !s.limiter.allowRequest("key:"+ctx.Key.ID, ctx.Key.RPM) {
		writeThrottled(w, "key rate limit exceeded (rpm="+itoa(ctx.Key.RPM)+")")
		return
	}
	if ctx.Key.TPM > 0 && s.limiter.tokensUsed("key:"+ctx.Key.ID) >= int64(ctx.Key.TPM) {
		writeThrottled(w, "key token limit exceeded (tpm="+itoa(ctx.Key.TPM)+")")
		return
	}

	candidates := s.config.Candidates(req.Model)
	if len(candidates) == 0 {
		writeError(w, http.StatusNotFound, "invalid_request_error", "no upstream configured for model "+req.Model)
		return
	}

	start := time.Now()
	up, used, err := s.dispatch(r.Context(), candidates, body)
	if err != nil {
		writeError(w, http.StatusBadGateway, "upstream_error", err.Error())
		s.emit(ctx, req.Model, req.Stream, start, http.StatusBadGateway)
		return
	}
	defer up.Body.Close()
	_ = used

	copyHeaders(w.Header(), up.Header)
	w.Header().Del("Content-Length")
	w.WriteHeader(up.StatusCode)

	usage := extractUsage(up, req.Stream)
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 32*1024)
	for {
		n, readErr := up.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if readErr != nil {
			break
		}
	}
	s.limiter.recordTokens("key:"+ctx.Key.ID, totalTokensOf(usage))
	s.emitWithUsage(ctx, req.Model, req.Stream, usage, start, up.StatusCode)
}

func itoa(n int) string {
	return fmt.Sprintf("%d", n)
}

func totalTokensOf(u usagePayload) int64 {
	if u.Usage == nil {
		return 0
	}
	return u.Usage.TotalTokens
}

func writeThrottled(w http.ResponseWriter, msg string) {
	w.Header().Set("Retry-After", "1")
	writeError(w, http.StatusTooManyRequests, "rate_limit_error", msg)
}

// dispatch tries the candidates in order and fails over on retryable upstream
// failures (network error, 429, 5xx). It only retries before any byte of the
// response has been written to the client, so streaming responses stay intact.
func (s *Service) dispatch(ctx context.Context, candidates []Upstream, body []byte) (*http.Response, Upstream, error) {
	var lastErr error
	for i, u := range candidates {
		if !s.limiter.allowRequest("ups:"+u.ID, u.RPM) && i < len(candidates)-1 {
			continue
		}
		resp, err := s.upstream(ctx, u, body)
		if err != nil {
			lastErr = err
			continue
		}
		if retryable(resp.StatusCode) && i < len(candidates)-1 {
			resp.Body.Close()
			continue
		}
		return resp, u, nil
	}
	if lastErr != nil {
		// all candidates failed on transport level; if the last response was
		// retryable but the last candidate, dispatch returned above, so here
		// we only have transport errors
		return nil, Upstream{}, lastErr
	}
	return nil, Upstream{}, fmt.Errorf("proxy: no upstream available")
}

func retryable(status int) bool {
	return status == http.StatusTooManyRequests || status >= 500
}

func (s *Service) upstream(ctx context.Context, u Upstream, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(u.BaseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if key := s.config.Secret(u.ID); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	return s.client.Do(req)
}

// streamedUsage pulls the usage object the OpenAI API appends to the final SSE
// chunk when stream_options.include_usage is set; otherwise zeros.
type usagePayload struct {
	Usage *struct {
		PromptTokens int64 `json:"prompt_tokens"`
		TotalTokens  int64 `json:"total_tokens"`
	} `json:"usage"`
}

func extractUsage(up *http.Response, isStream bool) usagePayload {
	var u usagePayload
	if up.StatusCode != http.StatusOK {
		return u
	}
	if ct := up.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		return u
	}
	raw, err := io.ReadAll(io.LimitReader(up.Body, 1<<20))
	if err != nil {
		return u
	}
	_ = json.Unmarshal(raw, &u)
	// Rewrite the body for the passthrough below.
	up.Body = io.NopCloser(bytes.NewReader(raw))
	_ = isStream
	return u
}

func (s *Service) emitWithUsage(ctx auth.KeyContext, model string, stream bool, u usagePayload, start time.Time, status int) {
	latency := time.Since(start).Milliseconds()
	ev := UsageEvent{
		KeyID:     ctx.Key.ID,
		UserID:    ctx.Owner.ID,
		Email:     ctx.Owner.Email,
		Model:     model,
		LatencyMS: latency,
		Status:    status,
		Stream:    stream,
		Timestamp: time.Now().UTC(),
	}
	if u.Usage != nil {
		ev.PromptTokens = u.Usage.PromptTokens
		ev.TotalTokens = u.Usage.TotalTokens
	}
	payload, _ := json.Marshal(ev)
	s.bus.Publish(events.Event{Name: UsageEventName, Payload: payload})
}

func (s *Service) emit(ctx auth.KeyContext, model string, stream bool, start time.Time, status int) {
	s.emitWithUsage(ctx, model, stream, usagePayload{}, start, status)
}

func copyHeaders(dst, src http.Header) {
	for _, h := range []string{"Content-Type", "Cache-Control"} {
		if v := src.Get(h); v != "" {
			dst.Set(h, v)
		}
	}
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{"message": msg, "type": code},
	})
}

// KeyFromRequest resolves the bearer key of an API request.
func (s *Service) KeyFromRequest(r *http.Request) (auth.KeyContext, error) {
	return s.auth.CheckKey(auth.SanitizeBearer(r.Header.Get("Authorization")))
}

// ModelNotFoundError reports a missing model id.
var ModelNotFoundError = fmt.Errorf("proxy: model not found")

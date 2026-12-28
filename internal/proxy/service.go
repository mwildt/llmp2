// Package proxy implements the chat-proxy module: OpenAI-compatible API
// surface, upstream forwarding with SSE passthrough and usage events.
package proxy

import (
	"bytes"
	"context"
	"errors"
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
		groups := auth.UserGroups(u)
		if auth.HasAuthority(u.Authorities, "admin", "*") {
			groups = append(groups, "*")
		}
		return cfg.ModelsForGroups(groups)
	})
	return s
}

// Config exposes the upstream configuration (admin).
func (s *Service) Config() *ConfigService { return s.config }

// Models returns the public model names available for a key context.
func (s *Service) Models(ctx auth.KeyContext) []string {
	var out []string
	for _, m := range s.config.PublicNames() {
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

	model, ok := s.config.ModelByPublicName(req.Model)
	if !ok {
		writeError(w, http.StatusNotFound, "invalid_request_error", "no model "+req.Model+" is onboarded or enabled")
		return
	}
	provider, ok := s.config.GetProvider(model.ProviderID)
	if !ok || !provider.Enabled {
		writeError(w, http.StatusBadGateway, "upstream_error", "provider for model "+req.Model+" is unavailable")
		return
	}

	start := time.Now()
	up, err := s.dispatch(r.Context(), provider, model, body)
	if err != nil {
		if errors.Is(err, errProviderThrottled) {
			writeThrottled(w, err.Error())
			s.emit(ctx, req.Model, req.Stream, start, http.StatusTooManyRequests)
			return
		}
		writeError(w, http.StatusBadGateway, "upstream_error", err.Error())
		s.emit(ctx, req.Model, req.Stream, start, http.StatusBadGateway)
		return
	}
	defer up.Body.Close()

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

// dispatch forwards the request to the model's provider, enforcing the
// provider RPM limit and rewriting the public model name to the upstream model.
func (s *Service) dispatch(ctx context.Context, provider Provider, model Model, body []byte) (*http.Response, error) {
	if !s.limiter.allowRequest("prv:"+provider.ID, provider.RPM) {
		return nil, errProviderThrottled
	}
	reqBody, err := rewriteModel(body, model)
	if err != nil {
		return nil, err
	}
	return s.upstream(ctx, provider, reqBody)
}

// errProviderThrottled signals a provider-side RPM limit.
var errProviderThrottled = fmt.Errorf("provider rate limit exceeded (rpm)")

func rewriteModel(body []byte, model Model) ([]byte, error) {
	var req map[string]any
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, err
	}
	req["model"] = model.UpstreamModel
	return json.Marshal(req)
}

func (s *Service) upstream(ctx context.Context, p Provider, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(p.BaseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if key := s.config.Secret(p.ID); key != "" {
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


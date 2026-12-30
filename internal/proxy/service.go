// Package proxy implements the chat-proxy module: OpenAI-compatible API
// surface, upstream forwarding with SSE passthrough and usage events.
package proxy

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/mwildt/llmp2/internal/auth"
	"github.com/mwildt/llmp2/internal/core/events"
)

// UsageEvent is the fire-and-forget event emitted per proxied request.
type UsageEvent struct {
	KeyID            string    `json:"key_id"`
	UserID           string    `json:"user_id"`
	Model            string    `json:"model"` // public model name
	ProviderID       string    `json:"provider_id"`
	ProviderName     string    `json:"provider_name"`
	UpstreamModel    string    `json:"upstream_model"` // real model at the provider
	PromptTokens     int64     `json:"prompt_tokens"`
	CompletionTokens int64     `json:"completion_tokens"`
	TotalTokens      int64     `json:"total_tokens"`
	LatencyMS        int64     `json:"latency_ms"`
	Status           int       `json:"status"`
	Stream           bool      `json:"stream"`
	Timestamp        time.Time `json:"timestamp"`
}

const UsageEventName = "usage.requested"

// StatusClientClosedRequest marks requests the client aborted mid-response
// (nginx convention).
const StatusClientClosedRequest = 499

// Service is the chat-proxy module.
type Service struct {
	auth     *auth.Service
	bus      events.Bus
	client   *http.Client
	config   *ConfigService
	limiter  *throttle
	health   *HealthTracker
	sessions sessionChecker
}

// ModelHealthEventName is published on every health status transition.
const ModelHealthEventName = "model.health_changed"

type sessionChecker interface {
	SessionUser(token string) (auth.Session, auth.User, error)
}

// NewService builds a chat-proxy service over the given upstream config.
func NewService(a *auth.Service, bus events.Bus, cfg *ConfigService) *Service {
	return NewServiceWithRootCAs(a, bus, cfg, nil)
}

func NewServiceWithRootCAs(a *auth.Service, bus events.Bus, cfg *ConfigService, rootCAs *x509.CertPool, options ...HealthOptions) *Service {
	var healthOptions HealthOptions
	if len(options) > 0 {
		healthOptions = options[0]
	}
	client := &http.Client{Timeout: 5 * time.Minute}
	if rootCAs != nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		if transport.TLSClientConfig == nil {
			transport.TLSClientConfig = &tls.Config{}
		} else {
			transport.TLSClientConfig = transport.TLSClientConfig.Clone()
		}
		transport.TLSClientConfig.RootCAs = rootCAs
		client.Transport = transport
	}
	s := &Service{
		auth:    a,
		bus:     bus,
		client:  client,
		config:  cfg,
		limiter: newThrottle(),
		health:  NewHealthTracker(healthOptions),
	}
	cfg.OnChange(a.InvalidateKeyCache)
	s.health.OnChange(func(ch HealthChange) {
		payload, _ := json.Marshal(ch)
		s.bus.Publish(events.Event{Name: ModelHealthEventName, Payload: payload})
		cfg.SaveHealthProjection(ch)
	})
	for modelID, status := range cfg.LoadHealthProjection() {
		s.health.Seed(modelID, status, time.Now().UTC())
	}
	// Capability registry: tell auth which models exist and who may use them.
	a.SetModelCatalog(func(u auth.User) []string {
		if !auth.HasAuthority(u.Authorities, "model", "use") && !auth.HasAuthority(u.Authorities, "model", "*") {
			return nil
		}
		if auth.HasAuthority(u.Authorities, "admin", "*") {
			return cfg.PublicNames()
		}
		return cfg.ResolveRoleModels(u.RoleIDs)
	})
	return s
}

// Config exposes the upstream configuration (admin).
func (s *Service) Config() *ConfigService { return s.config }

// Health returns the model health tracker.
func (s *Service) Health() *HealthTracker { return s.health }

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

	// resolve the public name: a real onboarded model, or a virtual model
	// (router) bundling several models with round-robin or sticky load
	// balancing and failover.
	var candidates []Model
	if m, ok := s.config.ModelByPublicName(req.Model); ok {
		candidates = []Model{m}
	} else if vm, ok := s.config.VirtualModelByPublicName(req.Model); ok {
		candidates = s.config.VirtualModelMembers(vm, sessionKey(r, ctx))
	} else {
		writeError(w, http.StatusNotFound, "invalid_request_error", "no model "+req.Model+" is onboarded or enabled")
		return
	}
	if len(candidates) == 0 {
		writeError(w, http.StatusBadGateway, "upstream_error", "no enabled member for model "+req.Model)
		return
	}

	start := time.Now()
	up, used, err := s.dispatch(r.Context(), candidates, body)
	if err != nil {
		if errors.Is(err, errProviderThrottled) {
			writeThrottled(w, err.Error())
			s.emit(ctx, s.providerOf(used), used, req.Stream, start, http.StatusTooManyRequests)
			return
		}
		if errors.Is(err, errAllDown) {
			writeError(w, http.StatusServiceUnavailable, "model_unavailable", "all candidate models for "+req.Model+" are down")
			s.emit(ctx, s.providerOf(used), used, req.Stream, start, http.StatusServiceUnavailable)
			return
		}
		writeError(w, http.StatusBadGateway, "upstream_error", err.Error())
		s.emit(ctx, s.providerOf(used), used, req.Stream, start, http.StatusBadGateway)
		return
	}
	defer up.Body.Close()
	provider := s.providerOf(used)
	model := used

	copyHeaders(w.Header(), up.Header)
	w.Header().Del("Content-Length")
	w.WriteHeader(up.StatusCode)

	var usage usagePayload
	var tracker *sseUsageTracker
	if strings.HasPrefix(up.Header.Get("Content-Type"), "text/event-stream") {
		tracker = &sseUsageTracker{}
	} else {
		usage = extractUsage(up)
	}
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 32*1024)
	clientGone := false
	for {
		n, readErr := up.Body.Read(buf)
		if n > 0 {
			if tracker != nil {
				tracker.Write(buf[:n])
			}
			if _, werr := w.Write(buf[:n]); werr != nil {
				clientGone = true
				break
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if readErr != nil {
			break
		}
	}
	if tracker != nil {
		usage = tracker.Finish()
	}
	status := up.StatusCode
	if clientGone || r.Context().Err() != nil {
		// the client went away mid-response: 499 is the convention for
		// "client closed request" (nginx). The usage of the tokens actually
		// streamed so far is still recorded.
		status = StatusClientClosedRequest
	}
	s.limiter.recordTokens("key:"+ctx.Key.ID, totalTokensOf(usage))
	s.emitWithUsage(ctx, provider, model, req.Stream, usage, start, status)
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

// SessionHeader is the request header clients use to identify a session for
// sticky routing on virtual models. The value is only used for load
// balancing, never for authentication or authorization.
const SessionHeader = "X-Session-Id"

// sessionKey returns the sticky-routing key of a request: the session header
// if present, otherwise the API key ID so that requests without an explicit
// session still pin to one member per key.
func sessionKey(r *http.Request, ctx auth.KeyContext) string {
	if k := strings.TrimSpace(r.Header.Get(SessionHeader)); k != "" {
		return k
	}
	return ctx.Key.ID
}

// maxDispatchAttempts is the failover budget: at most 3 member attempts
// (round-robin start plus the next members).
const maxDispatchAttempts = 3

// providerOf resolves the provider of a used model; missing providers yield a
// zero value (used only for usage bookkeeping on failures).
func (s *Service) providerOf(m Model) Provider {
	p, ok := s.config.GetProvider(m.ProviderID)
	if !ok {
		return Provider{}
	}
	return p
}

// errAllDown signals that every candidate is down and outside its
// half-open cooldown, so no probe may be routed.
var errAllDown = errors.New("proxy: all candidate models are down")

// rankCandidates orders models by health (stable before unstable); down
// models keep their relative position so the half-open probe can pick them
// once the cooldown has expired.
func (s *Service) rankCandidates(candidates []Model) []Model {
	rank := func(m Model) int {
		switch s.health.Status(m.ID) {
		case StatusUnstable:
			return 1
		case StatusDown:
			return 2
		}
		return 0
	}
	out := append([]Model{}, candidates...)
	sort.SliceStable(out, func(i, j int) bool { return rank(out[i]) < rank(out[j]) })
	return out
}

// dispatch tries the candidate models in order (health-ranked: stable before
// unstable; down is skipped unless its half-open cooldown expired and the
// request doubles as recovery probe) and fails over on transport errors and
// retryable upstream responses (429, 5xx), with at most maxDispatchAttempts
// attempts. Provider RPM limits are enforced per candidate; a throttled
// provider counts as an attempt and fails over.
func (s *Service) dispatch(ctx context.Context, candidates []Model, body []byte) (*http.Response, Model, error) {
	candidates = s.rankCandidates(candidates)
	var lastModel Model
	var lastErr error
	skippedDown := 0
	for i, m := range candidates {
		if i >= maxDispatchAttempts {
			break
		}
		allowed, probe := s.health.AcquireRoute(m.ID)
		if !allowed {
			skippedDown++
			lastErr = errAllDown
			continue
		}
		probeActive := probe
		cancelProbe := func() {
			if probeActive {
				s.health.CancelProbe(m.ID)
				probeActive = false
			}
		}
		record := func(failure bool) {
			s.health.Record(m.ID, failure)
			probeActive = false
		}
		lastModel = m
		provider, ok := s.config.GetProvider(m.ProviderID)
		if !ok || !provider.Enabled {
			cancelProbe()
			lastErr = fmt.Errorf("proxy: provider for model %s unavailable", m.PublicName)
			continue
		}
		if !s.limiter.allowRequest("prv:"+provider.ID, provider.RPM) {
			cancelProbe()
			lastErr = errProviderThrottled
			continue
		}
		reqBody, err := rewriteModel(body, m)
		if err != nil {
			cancelProbe()
			lastErr = err
			continue
		}
		resp, err := s.upstream(ctx, provider, reqBody)
		if err != nil {
			record(true)
			lastErr = err
			continue
		}
		if retryable(resp.StatusCode) {
			record(true)
			if i < maxDispatchAttempts-1 && i < len(candidates)-1 {
				resp.Body.Close()
				lastErr = fmt.Errorf("proxy: upstream responded with %d", resp.StatusCode)
				continue
			}
		} else {
			record(false)
		}
		return resp, m, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("proxy: no usable member")
	}
	if errors.Is(lastErr, errAllDown) && skippedDown == len(candidates) {
		return nil, lastModel, errAllDown
	}
	return nil, lastModel, lastErr
}

func retryable(status int) bool {
	return status == http.StatusTooManyRequests || status >= 500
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
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
		TotalTokens      int64 `json:"total_tokens"`
	} `json:"usage"`
}

func extractUsage(up *http.Response) usagePayload {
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
	return u
}

type sseUsageTracker struct {
	buffer string
	data   []string
	usage  usagePayload
}

func (t *sseUsageTracker) Write(p []byte) {
	t.buffer += string(p)
	for {
		line, rest, ok := strings.Cut(t.buffer, "\n")
		if !ok {
			return
		}
		t.buffer = rest
		t.consumeLine(strings.TrimSuffix(line, "\r"))
	}
}

func (t *sseUsageTracker) Finish() usagePayload {
	if t.buffer != "" {
		t.consumeLine(strings.TrimSuffix(t.buffer, "\r"))
		t.buffer = ""
	}
	t.consumeEvent()
	return t.usage
}

func (t *sseUsageTracker) consumeLine(line string) {
	if line == "" {
		t.consumeEvent()
		return
	}
	if data, ok := strings.CutPrefix(line, "data:"); ok {
		t.data = append(t.data, strings.TrimSpace(data))
	}
}

func (t *sseUsageTracker) consumeEvent() {
	if len(t.data) == 0 {
		return
	}
	payload := strings.Join(t.data, "\n")
	t.data = nil
	if payload == "[DONE]" {
		return
	}
	var candidate usagePayload
	if json.Unmarshal([]byte(payload), &candidate) == nil && candidate.Usage != nil {
		t.usage = candidate
	}
}

func (s *Service) emitWithUsage(ctx auth.KeyContext, provider Provider, model Model, stream bool, u usagePayload, start time.Time, status int) {
	latency := time.Since(start).Milliseconds()
	ev := UsageEvent{
		KeyID:         ctx.Key.ID,
		UserID:        ctx.Owner.ID,
		Model:         model.PublicName,
		ProviderID:    provider.ID,
		ProviderName:  provider.Name,
		UpstreamModel: model.UpstreamModel,
		LatencyMS:     latency,
		Status:        status,
		Stream:        stream,
		Timestamp:     time.Now().UTC(),
	}
	if u.Usage != nil {
		ev.PromptTokens = u.Usage.PromptTokens
		ev.CompletionTokens = u.Usage.CompletionTokens
		ev.TotalTokens = u.Usage.TotalTokens
	}
	payload, _ := json.Marshal(ev)
	s.bus.Publish(events.Event{Name: UsageEventName, Payload: payload})
}

func (s *Service) emit(ctx auth.KeyContext, provider Provider, model Model, stream bool, start time.Time, status int) {
	s.emitWithUsage(ctx, provider, model, stream, usagePayload{}, start, status)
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

// RemoteModel is an entry of a provider's /models listing.
type RemoteModel struct {
	ID string `json:"id"`
}

// ValidateProviderKey checks provider credentials by listing the provider's
// models. It works on raw input (not yet stored) so admins can validate
// before creating the provider.
func (s *Service) ValidateProviderKey(ctx context.Context, baseURL, apiKey string) ([]RemoteModel, error) {
	return s.listRemoteModels(ctx, strings.TrimSuffix(baseURL, "/"), apiKey)
}

// ProviderRemoteModels lists the models of a stored provider using its secret.
func (s *Service) ProviderRemoteModels(ctx context.Context, providerID string) ([]RemoteModel, error) {
	p, ok := s.config.GetProvider(providerID)
	if !ok {
		return nil, ErrUnknownProvider
	}
	return s.listRemoteModels(ctx, strings.TrimSuffix(p.BaseURL, "/"), s.config.Secret(providerID))
}

func (s *Service) listRemoteModels(ctx context.Context, baseURL, apiKey string) ([]RemoteModel, error) {
	if baseURL == "" {
		return nil, fmt.Errorf("proxy: base_url required")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/models", nil)
	if err != nil {
		return nil, err
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, fmt.Errorf("proxy: invalid api key (401)")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("proxy: provider responded with %d", resp.StatusCode)
	}
	var body struct {
		Data []RemoteModel `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, err
	}
	out := body.Data
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

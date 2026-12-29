// Package httpapi wires the HTTP surface: SPA hosting with sessions, the
// developer/admin JSON API and the OpenAI-compatible proxy endpoints.
package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mwildt/llmp2/internal/auth"
	"github.com/mwildt/llmp2/internal/core/events"
	"github.com/mwildt/llmp2/internal/proxy"
	"github.com/mwildt/llmp2/internal/stats"
)

const sessionCookie = "llmp2_session"

// Server holds the wired modules.
type Server struct {
	auth   *auth.Service
	proxy  *proxy.Service
	stats  *stats.Service
	bus    events.Bus
	webDir string
	mux    *http.ServeMux
}

// New builds the server and registers all routes. webDir is the directory
// containing the built SPA dists (web/apps); empty disables static hosting.
func New(a *auth.Service, p *proxy.Service, st *stats.Service, bus events.Bus, webDir string) *Server {
	s := &Server{auth: a, proxy: p, stats: st, bus: bus, webDir: webDir, mux: http.NewServeMux()}
	s.routes()
	return s
}

// spaApps maps URL path prefixes to app directory names under webDir.
var spaApps = map[string]string{
	"":           "login",
	"/developer": "developer",
	"/admin":     "admin",
	"/usage":     "usage",
}

// audit publishes a security-relevant action on the bus.
func (s *Server) audit(actor, action, target string) {
	if s.bus == nil {
		return
	}
	payload, _ := json.Marshal(stats.AuditEntry{At: time.Now().UTC(), Actor: actor, Action: action, Target: target})
	s.bus.Publish(events.Event{Name: stats.AuditEventName, Payload: payload})
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// HTML (especially the import maps in the apps' index.html) must not be
	// heuristically cached by browsers, otherwise frontend updates need a
	// hard reload. Assets under /vendor and the module sources keep default
	// caching.
	if strings.HasSuffix(r.URL.Path, ".html") || r.URL.Path == "/" ||
		r.URL.Path == "/developer" || r.URL.Path == "/admin" || r.URL.Path == "/usage" {
		w.Header().Set("Cache-Control", "no-cache")
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
	s.mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	s.mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

	s.mux.HandleFunc("POST /api/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/logout", s.handleLogout)
	s.mux.HandleFunc("GET /api/me", s.handleMe)

	s.mux.HandleFunc("GET /api/keys", s.requireAuthority("key", "manage", s.handleListKeys))
	s.mux.HandleFunc("POST /api/keys", s.requireAuthority("key", "manage", s.handleCreateKey))
	s.mux.HandleFunc("DELETE /api/keys/{id}", s.requireAuthority("key", "manage", s.handleRevokeKey))
	s.mux.HandleFunc("GET /api/models", s.requireAuthority("key", "manage", s.handleOwnerModels))

	s.mux.HandleFunc("GET /api/stats", s.requireSession(s.handleStats))

	s.mux.HandleFunc("GET /api/admin/audit", s.requireAuthority("audit", "read", s.handleAudit))
	s.mux.HandleFunc("GET /api/admin/prices", s.requireAuthority("price", "read", s.handleListPrices))
	s.mux.HandleFunc("PUT /api/admin/prices/{model}", s.requireAuthority("price", "manage", s.handleSetPrice))

	s.mux.HandleFunc("GET /api/admin/users", s.requireAuthority("user", "manage", s.handleAdminListUsers))
	s.mux.HandleFunc("POST /api/admin/users", s.requireAuthority("user", "manage", s.handleAdminCreateUser))
	s.mux.HandleFunc("PUT /api/admin/users/{id}/authorities", s.requireAuthority("user", "manage", s.handleAdminSetAuthorities))
	s.mux.HandleFunc("DELETE /api/admin/users/{id}", s.requireAuthority("user", "manage", s.handleAdminDeleteUser))
	s.mux.HandleFunc("PUT /api/admin/users/{id}/roles", s.requireAuthority("user", "manage", s.handleAdminSetUserRoles))

	s.mux.HandleFunc("GET /api/admin/providers", s.requireAuthority("provider", "read", s.handleListProviders))
	s.mux.HandleFunc("POST /api/admin/providers", s.requireAuthority("provider", "manage", s.handleCreateProvider))
	s.mux.HandleFunc("PUT /api/admin/providers/{id}", s.requireAuthority("provider", "manage", s.handleUpdateProvider))
	s.mux.HandleFunc("DELETE /api/admin/providers/{id}", s.requireAuthority("provider", "manage", s.handleDeleteProvider))
	s.mux.HandleFunc("POST /api/admin/providers/validate", s.requireAuthority("provider", "manage", s.handleValidateProvider))
	s.mux.HandleFunc("GET /api/admin/providers/{id}/remote-models", s.requireAuthority("provider", "read", s.handleRemoteModels))

	s.mux.HandleFunc("GET /api/admin/models", s.requireAuthority("model", "read", s.handleListModels))
	s.mux.HandleFunc("GET /api/admin/providers/{id}/models", s.requireAuthority("model", "read", s.handleListProviderModels))
	s.mux.HandleFunc("POST /api/admin/providers/{id}/models", s.requireAuthority("model", "manage", s.handleOnboardModel))
	s.mux.HandleFunc("PUT /api/admin/models/{id}", s.requireAuthority("model", "manage", s.handleUpdateModel))
	s.mux.HandleFunc("DELETE /api/admin/models/{id}", s.requireAuthority("model", "manage", s.handleDeleteModel))

	s.mux.HandleFunc("GET /api/admin/roles", s.requireAnyAuthority(s.handleListRoles, [2]string{"role", "read"}, [2]string{"user", "manage"}))
	s.mux.HandleFunc("POST /api/admin/roles", s.requireAuthority("role", "manage", s.handleCreateRole))
	s.mux.HandleFunc("PUT /api/admin/roles/{id}", s.requireAuthority("role", "manage", s.handleUpdateRole))
	s.mux.HandleFunc("DELETE /api/admin/roles/{id}", s.requireAuthority("role", "manage", s.handleDeleteRole))
	s.mux.HandleFunc("GET /api/admin/roles/{id}/grants", s.requireAuthority("role", "read", s.handleGetRoleGrants))
	s.mux.HandleFunc("PUT /api/admin/roles/{id}/grants", s.requireAuthority("role", "manage", s.handleSetRoleGrants))
	s.mux.HandleFunc("GET /api/admin/inventory", s.requireAuthority("role", "read", s.handleInventory))
	s.mux.HandleFunc("GET /api/admin/health", s.requireAuthority("health", "read", s.handleModelHealth))
	s.mux.HandleFunc("POST /api/admin/models/{id}/health/reset", s.requireAuthority("health", "manage", s.handleModelHealthReset))

	s.mux.HandleFunc("GET /api/admin/virtual-models", s.requireAuthority("router", "read", s.handleListVirtualModels))
	s.mux.HandleFunc("POST /api/admin/virtual-models", s.requireAuthority("router", "manage", s.handleCreateVirtualModel))
	s.mux.HandleFunc("PUT /api/admin/virtual-models/{id}", s.requireAuthority("router", "manage", s.handleUpdateVirtualModel))
	s.mux.HandleFunc("DELETE /api/admin/virtual-models/{id}", s.requireAuthority("router", "manage", s.handleDeleteVirtualModel))

	s.mux.HandleFunc("POST /v1/chat/completions", s.handleChatCompletions)
	s.mux.HandleFunc("GET /v1/models", s.handleModels)
	s.mux.HandleFunc("/", s.handleSPA)
}

// --- sessions ---

func (s *Server) session(r *http.Request) (auth.Session, auth.User, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return auth.Session{}, auth.User{}, false
	}
	sess, u, err := s.auth.SessionUser(c.Value)
	if err != nil {
		return auth.Session{}, auth.User{}, false
	}
	return sess, u, true
}

func (s *Server) requireSession(fn func(w http.ResponseWriter, r *http.Request, u auth.User)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, u, ok := s.session(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		fn(w, r, u)
	}
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Email == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "email and password required"})
		return
	}
	sess, u, err := s.auth.Authenticate(req.Email, req.Password)
	if err != nil {
		s.audit(req.Email, "login.failed", "")
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid credentials"})
		return
	}
	s.audit(u.Email, "login.success", "")
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    sess.Token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Expires:  sess.ExpiresAt,
	})
	writeJSON(w, http.StatusOK, map[string]any{"id": u.ID, "email": u.Email, "authorities": u.Authorities})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		if _, u, ok := s.session(r); ok {
			s.audit(u.Email, "logout", "")
		}
		s.auth.Logout(c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	s.requireSession(func(w http.ResponseWriter, _ *http.Request, u auth.User) {
		writeJSON(w, http.StatusOK, map[string]any{"id": u.ID, "email": u.Email, "authorities": u.Authorities})
	})(w, r)
}

// --- api keys (developer) ---

func (s *Server) handleOwnerModels(w http.ResponseWriter, _ *http.Request, u auth.User) {
	writeJSON(w, http.StatusOK, map[string]any{"models": s.auth.AllowedModels(u)})
}

func (s *Server) handleListKeys(w http.ResponseWriter, r *http.Request, u auth.User) {
	keys := s.auth.ListKeysForOwner(u.ID)
	if auth.HasAuthority(u.Authorities, "admin", "*") {
		keys = s.auth.ListAllKeys()
	}
	type keyView struct {
		ID             string     `json:"id"`
		Name           string     `json:"name"`
		Prefix         string     `json:"prefix"`
		ModelWhitelist []string   `json:"model_whitelist"`
		RPM            int        `json:"rpm"`
		TPM            int        `json:"tpm"`
		ExpiresAt      *time.Time `json:"expires_at,omitempty"`
		Revoked        bool       `json:"revoked"`
		CreatedAt      time.Time  `json:"created_at"`
	}
	out := make([]keyView, 0, len(keys))
	for _, k := range keys {
		out = append(out, keyView{
			ID: k.ID, Name: k.Name, Prefix: k.Prefix,
			ModelWhitelist: k.ModelWhitelist, RPM: k.RPM, TPM: k.TPM,
			ExpiresAt: k.ExpiresAt, Revoked: k.Revoked, CreatedAt: k.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateKey(w http.ResponseWriter, r *http.Request, u auth.User) {
	var req struct {
		Name    string     `json:"name"`
		Models  []string   `json:"models"`
		RPM     int        `json:"rpm"`
		TPM     int        `json:"tpm"`
		Expires *time.Time `json:"expires_at"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name required"})
		return
	}
	k, plaintext, err := s.auth.CreateAPIKey(u, req.Name, req.Models, req.RPM, req.TPM, req.Expires)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.audit(u.Email, "apikey.created", k.ID)
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": k.ID, "name": k.Name, "prefix": k.Prefix,
		"model_whitelist": k.ModelWhitelist, "key": plaintext,
	})
}

func (s *Server) handleRevokeKey(w http.ResponseWriter, r *http.Request, u auth.User) {
	id := r.PathValue("id")
	if !auth.HasAuthority(u.Authorities, "admin", "*") {
		owned := false
		for _, kk := range s.auth.ListKeysForOwner(u.ID) {
			if kk.ID == id {
				owned = true
				break
			}
		}
		if !owned {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "not your key"})
			return
		}
	}
	if err := s.auth.RevokeKey(id); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	s.audit(u.Email, "apikey.revoked", id)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) requireAuthority(resource, action string, fn func(w http.ResponseWriter, r *http.Request, u auth.User)) http.HandlerFunc {
	return s.requireAnyAuthority(fn, [2]string{resource, action})
}

func (s *Server) requireAnyAuthority(fn func(w http.ResponseWriter, r *http.Request, u auth.User), authorities ...[2]string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, u, ok := s.session(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		allowed := auth.HasAuthority(u.Authorities, "admin", "*")
		for _, authority := range authorities {
			allowed = allowed || auth.HasAuthority(u.Authorities, authority[0], authority[1])
		}
		if !allowed {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
			return
		}
		fn(w, r, u)
	}
}

func (s *Server) handleAdminListUsers(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	users := s.auth.ListUsers()
	type userView struct {
		ID          string    `json:"id"`
		Email       string    `json:"email"`
		Authorities []string  `json:"authorities"`
		RoleIDs     []string  `json:"role_ids"`
		CreatedAt   time.Time `json:"created_at"`
	}
	out := make([]userView, 0, len(users))
	for _, u := range users {
		out = append(out, userView{ID: u.ID, Email: u.Email, Authorities: u.Authorities, RoleIDs: u.RoleIDs, CreatedAt: u.CreatedAt})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleAdminCreateUser(w http.ResponseWriter, r *http.Request, admin auth.User) {
	var req struct {
		Email       string   `json:"email"`
		Password    string   `json:"password"`
		Authorities []string `json:"authorities"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Email == "" || req.Password == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "email and password required"})
		return
	}
	u, err := s.auth.CreateUser(req.Email, req.Password, req.Authorities)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	s.audit(admin.Email, "user.created", u.ID)
	writeJSON(w, http.StatusCreated, map[string]any{"id": u.ID, "email": u.Email, "authorities": u.Authorities})
}

func (s *Server) handleAdminSetAuthorities(w http.ResponseWriter, r *http.Request, actor auth.User) {
	id := r.PathValue("id")
	u, ok := s.auth.UserByID(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	var req struct {
		Authorities []string `json:"authorities"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "authorities required"})
		return
	}
	u.Authorities = req.Authorities
	if err := s.auth.UpdateUser(u); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.audit(actor.Email, "user.authorities_changed", u.ID)
	writeJSON(w, http.StatusOK, map[string]any{"id": u.ID, "email": u.Email, "authorities": u.Authorities})
}

func (s *Server) handleAdminDeleteUser(w http.ResponseWriter, r *http.Request, admin auth.User) {
	id := r.PathValue("id")
	if id == admin.ID {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cannot delete yourself"})
		return
	}
	user, ok := s.auth.UserByID(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	if err := s.auth.DeleteUser(id); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	if err := s.stats.DeleteUser(id, user.Email); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.audit(admin.Email, "user.deleted", id)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAdminSetUserRoles(w http.ResponseWriter, r *http.Request, actor auth.User) {
	id := r.PathValue("id")
	var req struct {
		RoleIDs []string `json:"role_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "role_ids required"})
		return
	}
	u, err := s.auth.SetUserRoles(id, req.RoleIDs)
	if err != nil {
		if errors.Is(err, auth.ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.audit(actor.Email, "user.roles_changed", u.ID)
	writeJSON(w, http.StatusOK, map[string]any{"id": u.ID, "email": u.Email, "role_ids": u.RoleIDs})
}

func (s *Server) handleListRoles(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	writeJSON(w, http.StatusOK, s.auth.ListRoles())
}

func (s *Server) handleCreateRole(w http.ResponseWriter, r *http.Request, actor auth.User) {
	var req struct {
		Name        string   `json:"name"`
		Authorities []string `json:"authorities"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Name) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name required"})
		return
	}
	role, err := s.auth.CreateRole(req.Name, req.Authorities)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	s.audit(actor.Email, "role.created", role.ID)
	writeJSON(w, http.StatusCreated, role)
}

func (s *Server) handleUpdateRole(w http.ResponseWriter, r *http.Request, actor auth.User) {
	id := r.PathValue("id")
	var req struct {
		Name        string   `json:"name"`
		Authorities []string `json:"authorities"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Name) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name required"})
		return
	}
	role, err := s.auth.UpdateRole(id, req.Name, req.Authorities)
	if err != nil {
		if errors.Is(err, auth.ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
			return
		}
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	s.audit(actor.Email, "role.changed", role.ID)
	writeJSON(w, http.StatusOK, role)
}

func (s *Server) handleDeleteRole(w http.ResponseWriter, r *http.Request, actor auth.User) {
	id := r.PathValue("id")
	if err := s.auth.DeleteRole(id); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	if err := s.proxy.Config().SetRoleGrants(id, nil); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.audit(actor.Email, "role.removed", id)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleGetRoleGrants(w http.ResponseWriter, r *http.Request, _ auth.User) {
	grant, ok := s.proxy.Config().GetRoleGrants(r.PathValue("id"))
	if !ok {
		grant = proxy.RoleGrant{RoleID: r.PathValue("id"), Resources: []proxy.ResourceRef{}}
	}
	writeJSON(w, http.StatusOK, grant)
}

func (s *Server) handleSetRoleGrants(w http.ResponseWriter, r *http.Request, actor auth.User) {
	id := r.PathValue("id")
	var req struct {
		Resources []proxy.ResourceRef `json:"resources"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "resources required"})
		return
	}
	if err := s.proxy.Config().SetRoleGrants(id, req.Resources); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.audit(actor.Email, "role.grants_changed", id)
	writeJSON(w, http.StatusOK, map[string]any{"role_id": id, "resources": req.Resources})
}

func (s *Server) handleModelHealth(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	type healthView struct {
		ModelID string `json:"model_id"`
		Name    string `json:"name"`
		Status  string `json:"status"`
		proxy.HealthReport
	}
	byID := map[string]proxy.Model{}
	for _, m := range s.proxy.Config().ListModels() {
		byID[m.ID] = m
	}
	reports := map[string]proxy.HealthReport{}
	for _, r := range s.proxy.Health().Reports() {
		reports[r.ModelID] = r
	}
	out := make([]healthView, 0, len(byID))
	for id, m := range byID {
		r := reports[id]
		if r.ModelID == "" {
			r = s.proxy.Health().Report(id)
		}
		out = append(out, healthView{ModelID: id, Name: m.PublicName, Status: string(r.Status), HealthReport: r})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleModelHealthReset(w http.ResponseWriter, r *http.Request, actor auth.User) {
	id := r.PathValue("id")
	for _, m := range s.proxy.Config().ListModels() {
		if m.ID == id {
			ch := s.proxy.Health().Reset(id)
			s.audit(actor.Email, "model.health_reset", id)
			writeJSON(w, http.StatusOK, ch)
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
}

func (s *Server) handleInventory(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	writeJSON(w, http.StatusOK, s.proxy.Config().Inventory())
}

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request, _ auth.User) {
	limit := 200
	if l := r.URL.Query().Get("limit"); l != "" {
		if n, err := strconv.Atoi(l); err == nil {
			limit = n
		}
	}
	writeJSON(w, http.StatusOK, s.stats.Audit(limit))
}

// --- pricing (admin) ---

func (s *Server) handleListPrices(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	writeJSON(w, http.StatusOK, s.stats.Prices())
}

func (s *Server) handleSetPrice(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var p stats.Price
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil || p.Model == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "model required"})
		return
	}
	p.Model = r.PathValue("model")
	if err := s.stats.SetPrice(p); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// --- provider & model management (admin) ---

func (s *Server) handleListProviders(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	writeJSON(w, http.StatusOK, s.proxy.Config().ListProviders())
}

func (s *Server) handleCreateProvider(w http.ResponseWriter, r *http.Request, actor auth.User) {
	var in proxy.ProviderInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Name == "" || in.BaseURL == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name and base_url required"})
		return
	}
	p, err := s.proxy.Config().AddProvider(in)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, proxy.ErrDuplicateName) {
			status = http.StatusConflict
		} else if status == http.StatusInternalServerError && err.Error() != "" && strings.Contains(err.Error(), "required") {
			status = http.StatusBadRequest
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	s.audit(actor.Email, "provider.created", p.ID)
	writeJSON(w, http.StatusCreated, p)
}

func (s *Server) handleUpdateProvider(w http.ResponseWriter, r *http.Request, actor auth.User) {
	var in proxy.ProviderInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	p, err := s.proxy.Config().UpdateProvider(r.PathValue("id"), in)
	if err != nil {
		status := http.StatusNotFound
		if errors.Is(err, proxy.ErrDuplicateName) {
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	s.audit(actor.Email, "provider.changed", p.ID)
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleDeleteProvider(w http.ResponseWriter, r *http.Request, actor auth.User) {
	if err := s.proxy.Config().DeleteProvider(r.PathValue("id")); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	s.audit(actor.Email, "provider.removed", r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}

// handleValidateProvider checks provider credentials (base_url + api_key)
// before the provider is created and returns the remote model list.
func (s *Server) handleValidateProvider(w http.ResponseWriter, r *http.Request, actor auth.User) {
	var req struct {
		BaseURL string `json:"base_url"`
		APIKey  string `json:"api_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.BaseURL == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "base_url required"})
		return
	}
	models, err := s.proxy.ValidateProviderKey(r.Context(), req.BaseURL, req.APIKey)
	if err != nil {
		s.audit(actor.Email, "provider.validate_failed", req.BaseURL)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	s.audit(actor.Email, "provider.validate_ok", req.BaseURL)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "models": models})
}

// handleRemoteModels returns the provider's model list for onboarding.
func (s *Server) handleRemoteModels(w http.ResponseWriter, r *http.Request, _ auth.User) {
	models, err := s.proxy.ProviderRemoteModels(r.Context(), r.PathValue("id"))
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, proxy.ErrUnknownProvider) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": models})
}

func (s *Server) handleListModels(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	writeJSON(w, http.StatusOK, s.proxy.Config().ListModels())
}

func (s *Server) handleListProviderModels(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if _, ok := s.proxy.Config().GetProvider(r.PathValue("id")); !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "provider not found"})
		return
	}
	writeJSON(w, http.StatusOK, s.proxy.Config().ListModelsByProvider(r.PathValue("id")))
}

func (s *Server) handleOnboardModel(w http.ResponseWriter, r *http.Request, actor auth.User) {
	var in proxy.ModelInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.UpstreamModel == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "upstream_model required"})
		return
	}
	m, err := s.proxy.Config().AddModel(r.PathValue("id"), in)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, proxy.ErrUnknownProvider) {
			status = http.StatusNotFound
		} else if errors.Is(err, proxy.ErrDuplicateName) {
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	s.audit(actor.Email, "model.onboarded", m.ID)
	writeJSON(w, http.StatusCreated, m)
}

func (s *Server) handleUpdateModel(w http.ResponseWriter, r *http.Request, actor auth.User) {
	var in proxy.ModelInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	m, err := s.proxy.Config().UpdateModel(r.PathValue("id"), in)
	if err != nil {
		status := http.StatusNotFound
		if errors.Is(err, proxy.ErrDuplicateName) {
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	s.audit(actor.Email, "model.changed", m.ID)
	writeJSON(w, http.StatusOK, m)
}

func (s *Server) handleDeleteModel(w http.ResponseWriter, r *http.Request, actor auth.User) {
	if err := s.proxy.Config().DeleteModel(r.PathValue("id")); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	s.audit(actor.Email, "model.removed", r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}

// --- virtual model (router) management (admin) ---

func (s *Server) handleListVirtualModels(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	writeJSON(w, http.StatusOK, s.proxy.Config().ListVirtualModels())
}

func (s *Server) handleCreateVirtualModel(w http.ResponseWriter, r *http.Request, actor auth.User) {
	var in proxy.VirtualModelInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.PublicName == "" || len(in.Members) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "public_name and members required"})
		return
	}
	vm, err := s.proxy.Config().AddVirtualModel(in)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, proxy.ErrDuplicateName) {
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	s.audit(actor.Email, "virtual_model.created", vm.ID)
	writeJSON(w, http.StatusCreated, vm)
}

func (s *Server) handleUpdateVirtualModel(w http.ResponseWriter, r *http.Request, actor auth.User) {
	var in proxy.VirtualModelInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	vm, err := s.proxy.Config().UpdateVirtualModel(r.PathValue("id"), in)
	if err != nil {
		status := http.StatusNotFound
		if errors.Is(err, proxy.ErrDuplicateName) {
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	s.audit(actor.Email, "virtual_model.changed", vm.ID)
	writeJSON(w, http.StatusOK, vm)
}

func (s *Server) handleDeleteVirtualModel(w http.ResponseWriter, r *http.Request, actor auth.User) {
	if err := s.proxy.Config().DeleteVirtualModel(r.PathValue("id")); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	s.audit(actor.Email, "virtual_model.removed", r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}

// --- stats ---

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request, u auth.User) {
	userFilter := u.ID
	if auth.HasAuthority(u.Authorities, "stats", "all") {
		userFilter = ""
	}
	since := time.Now().UTC().AddDate(0, 0, -7)
	if d := r.URL.Query().Get("since"); d != "" {
		if parsed, err := time.Parse(time.RFC3339, d); err == nil {
			since = parsed
		}
	}
	bucket := r.URL.Query().Get("bucket")
	dim := r.URL.Query().Get("dim")
	if dim != "user" && dim != "provider" {
		dim = "model"
	}
	writeJSON(w, http.StatusOK, map[string]any{"aggregates": s.stats.Aggregates(userFilter, since, bucket, dim)})
}

// --- proxy endpoints ---

func (s *Server) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	ctx, err := s.proxy.KeyFromRequest(r)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid api key"})
		return
	}
	var body []byte
	if r.ContentLength >= 0 && r.ContentLength < 8<<20 {
		body = make([]byte, r.ContentLength)
		if _, err := r.Body.Read(body); err != nil && err.Error() != "EOF" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
			return
		}
	} else {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "body too large"})
		return
	}
	s.proxy.Forward(w, r, ctx, body)
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	ctx, err := s.proxy.KeyFromRequest(r)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid api key"})
		return
	}
	type model struct {
		ID     string `json:"id"`
		Object string `json:"object"`
	}
	data := make([]model, 0)
	for _, m := range s.proxy.Models(ctx) {
		data = append(data, model{ID: m, Object: "model"})
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": data})
}

// --- SPA hosting: plain ES modules served directly from webDir (no build step) ---

// staticDirs maps URL prefixes to subdirectories of webDir. The SPAs are
// plain browser ES modules; "lit" is vendored under web/vendor and resolved
// via import maps (see the apps' index.html).
var staticDirs = []struct{ prefix, dir string }{
	{"/vendor/", "vendor"},
	{"/design-system/", "packages/design-system"},
	{"/apps/", "apps"},
}

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if s.webDir != "" {
		for _, sd := range staticDirs {
			if strings.HasPrefix(r.URL.Path, sd.prefix) {
				http.StripPrefix(sd.prefix, http.FileServer(http.Dir(filepath.Join(s.webDir, sd.dir)))).ServeHTTP(w, r)
				return
			}
		}
	}

	prefix := strings.TrimSuffix(r.URL.Path, "/")
	app, ok := spaApps[prefix]
	if !ok {
		http.NotFound(w, r)
		return
	}
	if s.webDir != "" {
		index := filepath.Join(s.webDir, "apps", app, "index.html")
		if _, err := os.Stat(index); err == nil {
			http.ServeFile(w, r, index)
			return
		}
	}

	// fallback placeholder when webDir is not served
	_, u, ok := s.session(r)
	var nav string
	if ok {
		nav = `<nav><a href="/">Login</a> · <a href="/developer">Developer</a> · <a href="/admin">Admin</a> · <a href="/usage">Usage</a></nav>`
		if !auth.HasAuthority(u.Authorities, "admin", "*") {
			nav = `<nav><a href="/">Login</a> · <a href="/developer">Developer</a> · <a href="/usage">Usage</a></nav>`
		}
	} else {
		nav = `<nav><a href="/">Login</a></nav>`
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte("<!doctype html><html><head><title>llmp2</title></head><body><h1>llmp2</h1>" + nav + "<p>Kein Web-Verzeichnis konfiguriert (LLMP2_WEB_DIR).</p></body></html>"))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

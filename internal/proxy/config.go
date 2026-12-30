package proxy

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mwildt/llmp2/internal/core/eventstore"
	_ "modernc.org/sqlite"
)

// Provider is an OpenAI-compatible upstream. The auth key is a secret: it is
// never part of event payloads, only of the mutable state table.
type Provider struct {
	ID        string `json:"id"`
	Name      string `json:"name"` // unique
	Slug      string `json:"slug"` // kuerzel, basis for default model names
	BaseURL   string `json:"base_url"`
	Enabled   bool   `json:"enabled"`
	RPM       int    `json:"rpm"` // per-provider requests-per-minute limit, 0 = unlimited
	APIKeySet bool   `json:"api_key_set"`
}

// ProviderInput is the admin write model. APIKey nil keeps the stored secret.
type ProviderInput struct {
	Name    string  `json:"name"`
	Slug    string  `json:"slug"`
	BaseURL string  `json:"base_url"`
	Enabled *bool   `json:"enabled"`
	RPM     int     `json:"rpm"`
	APIKey  *string `json:"api_key"`
}

// Model is an onboarded model of a provider. UpstreamModel is sent to the
// provider; PublicName is what clients request (default slug/upstream-model).
// AllowedGroups releases the model to user groups ("*" = all users).
type Model struct {
	ID            string `json:"id"`
	PublicName    string `json:"public_name"` // unique
	ProviderID    string `json:"provider_id"`
	UpstreamModel string `json:"upstream_model"`
	Enabled       bool   `json:"enabled"`
}

// ModelInput is the admin write model for onboarding a model.
type ModelInput struct {
	UpstreamModel string `json:"upstream_model"`
	PublicName    string `json:"public_name"` // empty = default slug/upstream_model
	Enabled       *bool  `json:"enabled"`
}

var (
	ErrUnknownProvider = errors.New("proxy: unknown provider")
	ErrDuplicateName   = errors.New("proxy: name already exists")
	ErrUnknownModel    = errors.New("proxy: unknown model")
)

// ConfigService manages provider and model configuration, event-sourced with
// secrets in a separate mutable table. Changes are effective immediately.
type ConfigService struct {
	mu            sync.RWMutex
	providers     map[string]Provider
	secrets       map[string]string
	models        map[string]Model  // by id
	modelsByName  map[string]string // public name -> id
	virtualModels map[string]VirtualModel
	vmByName      map[string]string // virtual public name -> id
	rrCounters    map[string]int
	roleGrants    map[string][]ResourceRef
	db            *sql.DB
	events        eventstore.Store
	nextID        int
	onChange      func()
}

const proxyStateSchema = `
CREATE TABLE IF NOT EXISTS providers (
	id       TEXT PRIMARY KEY,
	name     TEXT NOT NULL UNIQUE,
	slug     TEXT NOT NULL,
	base_url TEXT NOT NULL,
	enabled  INTEGER NOT NULL DEFAULT 1,
	rpm      INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS provider_secrets (
	provider_id TEXT PRIMARY KEY,
	api_key     TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS models (
	id              TEXT PRIMARY KEY,
	public_name     TEXT NOT NULL UNIQUE,
	provider_id     TEXT NOT NULL,
	upstream_model  TEXT NOT NULL,
	allowed_groups  TEXT NOT NULL,
	enabled         INTEGER NOT NULL DEFAULT 1
);
`

// OpenConfigStore opens the proxy config store under dir.
func OpenConfigStore(dir string) (*ConfigService, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "proxy.db")+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(proxyStateSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("proxy: migrate: %w", err)
	}
	if _, err := db.Exec(virtualModelSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("proxy: migrate: %w", err)
	}
	_, _ = db.Exec(`ALTER TABLE virtual_models ADD COLUMN sticky INTEGER NOT NULL DEFAULT 0`)
	if _, err := db.Exec(roleGrantSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("proxy: migrate: %w", err)
	}
	if _, err := db.Exec(healthSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("proxy: migrate: %w", err)
	}
	events, err := eventstore.OpenSqlite(filepath.Join(dir, "proxy_events.db"))
	if err != nil {
		db.Close()
		return nil, err
	}
	cs := &ConfigService{
		providers:     map[string]Provider{},
		secrets:       map[string]string{},
		models:        map[string]Model{},
		modelsByName:  map[string]string{},
		virtualModels: map[string]VirtualModel{},
		vmByName:      map[string]string{},
		rrCounters:    map[string]int{},
		roleGrants:    map[string][]ResourceRef{},
		db:            db,
		events:        events,
	}
	if err := cs.rebuild(); err != nil {
		events.Close()
		db.Close()
		return nil, err
	}
	return cs, nil
}

// NewMemoryConfig returns a config service without persistence (tests).
func NewMemoryConfig() *ConfigService {
	return &ConfigService{
		providers:     map[string]Provider{},
		secrets:       map[string]string{},
		models:        map[string]Model{},
		modelsByName:  map[string]string{},
		virtualModels: map[string]VirtualModel{},
		vmByName:      map[string]string{},
		rrCounters:    map[string]int{},
		roleGrants:    map[string][]ResourceRef{},
	}
}

// Close releases the store's resources.
func (cs *ConfigService) Events() eventstore.Store {
	return cs.events
}

func (cs *ConfigService) Close() error {
	if cs.db == nil {
		return nil
	}
	cs.events.Close() //nolint:errcheck
	return cs.db.Close()
}

func (cs *ConfigService) OnChange(fn func()) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.onChange = fn
}

func (cs *ConfigService) changed() {
	if cs.onChange != nil {
		cs.onChange()
	}
}

func (cs *ConfigService) rebuild() error {
	if cs.db == nil {
		return nil
	}
	rows, err := cs.db.Query(`SELECT id, name, slug, base_url, enabled, rpm FROM providers`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var p Provider
		var enabled int
		if err := rows.Scan(&p.ID, &p.Name, &p.Slug, &p.BaseURL, &enabled, &p.RPM); err != nil {
			return err
		}
		p.Enabled = enabled == 1
		cs.providers[p.ID] = p
		cs.observeID(p.ID)
	}
	rows.Close()
	srows, err := cs.db.Query(`SELECT provider_id, api_key FROM provider_secrets`)
	if err != nil {
		return err
	}
	defer srows.Close()
	for srows.Next() {
		var id, key string
		if err := srows.Scan(&id, &key); err != nil {
			return err
		}
		cs.secrets[id] = key
	}
	for id, p := range cs.providers {
		p.APIKeySet = cs.secrets[id] != ""
		cs.providers[id] = p
	}
	mrows, err := cs.db.Query(`SELECT id, public_name, provider_id, upstream_model, allowed_groups, enabled FROM models`)
	if err != nil {
		return err
	}
	defer mrows.Close()
	for mrows.Next() {
		var m Model
		var groups []byte // legacy column, no longer used
		var enabled int
		if err := mrows.Scan(&m.ID, &m.PublicName, &m.ProviderID, &m.UpstreamModel, &groups, &enabled); err != nil {
			return err
		}
		m.Enabled = enabled == 1
		cs.models[m.ID] = m
		cs.modelsByName[m.PublicName] = m.ID
		cs.observeID(m.ID)
	}
	mrows.Close()
	vrows, err := cs.db.Query(`SELECT id, public_name, members, allowed_groups, enabled, sticky FROM virtual_models`)
	if err != nil {
		return err
	}
	defer vrows.Close()
	for vrows.Next() {
		var vm VirtualModel
		var members, groups []byte // groups is a legacy column, no longer used
		var enabled, sticky int
		if err := vrows.Scan(&vm.ID, &vm.PublicName, &members, &groups, &enabled, &sticky); err != nil {
			return err
		}
		_ = json.Unmarshal(members, &vm.Members)
		vm.Enabled = enabled == 1
		vm.Sticky = sticky == 1
		cs.virtualModels[vm.ID] = vm
		cs.vmByName[vm.PublicName] = vm.ID
		cs.observeID(vm.ID)
	}
	vrows.Close()
	grows, err := cs.db.Query(`SELECT role_id, resources FROM role_grants`)
	if err != nil {
		return err
	}
	defer grows.Close()
	for grows.Next() {
		var roleID string
		var refs []byte
		if err := grows.Scan(&roleID, &refs); err != nil {
			return err
		}
		var parsed []ResourceRef
		_ = json.Unmarshal(refs, &parsed)
		cs.roleGrants[roleID] = parsed
	}
	return nil
}

func (cs *ConfigService) observeID(id string) {
	parts := strings.Split(id, "_")
	n, err := strconv.Atoi(parts[len(parts)-1])
	if err == nil && n > cs.nextID {
		cs.nextID = n
	}
}

func (cs *ConfigService) appendEvent(evType, aggType, id string, payload []byte) error {
	if cs.events == nil {
		return nil
	}
	return cs.events.Append(eventstore.Event{AggregateType: aggType, AggregateID: id, Type: evType, Payload: payload})
}

func marshal(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

// Slugify derives the kuerzel from a name: lowercase, non-alphanumerics
// collapsed to "-".
func Slugify(name string) string {
	s := slugRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(name)), "-")
	return strings.Trim(s, "-")
}

// --- providers ---

// AddProvider creates a provider. Name must be unique.
func (cs *ConfigService) AddProvider(in ProviderInput) (Provider, error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if _, ok := cs.providerByName(in.Name); ok {
		return Provider{}, ErrDuplicateName
	}
	cs.nextID++
	id := fmt.Sprintf("prv_%d", cs.nextID)
	return cs.upsertProvider(id, in, true)
}

// UpdateProvider modifies a provider.
func (cs *ConfigService) UpdateProvider(id string, in ProviderInput) (Provider, error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	p, ok := cs.providers[id]
	if !ok {
		return Provider{}, ErrUnknownProvider
	}
	if in.Name != p.Name {
		if _, dup := cs.providerByName(in.Name); dup {
			return Provider{}, ErrDuplicateName
		}
	}
	return cs.upsertProvider(id, in, false)
}

// DeleteProvider removes a provider, its secret and its models.
func (cs *ConfigService) DeleteProvider(id string) error {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if _, ok := cs.providers[id]; !ok {
		return ErrUnknownProvider
	}
	for mid, m := range cs.models {
		if m.ProviderID == id {
			delete(cs.models, mid)
			delete(cs.modelsByName, m.PublicName)
			if cs.db != nil {
				_, _ = cs.db.Exec(`DELETE FROM models WHERE id = ?`, mid)
			}
		}
	}
	delete(cs.providers, id)
	delete(cs.secrets, id)
	if cs.db != nil {
		if _, err := cs.db.Exec(`DELETE FROM models WHERE provider_id = ?`, id); err != nil {
			return err
		}
		if _, err := cs.db.Exec(`DELETE FROM providers WHERE id = ?`, id); err != nil {
			return err
		}
		if _, err := cs.db.Exec(`DELETE FROM provider_secrets WHERE provider_id = ?`, id); err != nil {
			return err
		}
	}
	return cs.appendEvent("ProviderRemoved", "provider", id, marshal(map[string]time.Time{"at": time.Now().UTC()}))
}

func (cs *ConfigService) providerByName(name string) (Provider, bool) {
	for _, p := range cs.providers {
		if p.Name == name {
			return p, true
		}
	}
	return Provider{}, false
}

func (cs *ConfigService) upsertProvider(id string, in ProviderInput, created bool) (Provider, error) {
	slug := Slugify(in.Slug)
	if slug == "" {
		slug = Slugify(in.Name)
	}
	if slug == "" || in.Name == "" || in.BaseURL == "" {
		return Provider{}, fmt.Errorf("proxy: name, slug and base_url required")
	}
	p := Provider{ID: id, Name: in.Name, Slug: slug, BaseURL: in.BaseURL, Enabled: true, RPM: in.RPM}
	if in.Enabled != nil {
		p.Enabled = *in.Enabled
	}
	apiKey := cs.secrets[id]
	if in.APIKey != nil {
		apiKey = *in.APIKey
	}
	p.APIKeySet = apiKey != ""

	if cs.db != nil {
		var enabled int
		if p.Enabled {
			enabled = 1
		}
		if _, err := cs.db.Exec(`INSERT OR REPLACE INTO providers (id, name, slug, base_url, enabled, rpm) VALUES (?, ?, ?, ?, ?, ?)`,
			p.ID, p.Name, p.Slug, p.BaseURL, enabled, p.RPM); err != nil {
			return Provider{}, err
		}
		if in.APIKey != nil {
			if apiKey == "" {
				if _, err := cs.db.Exec(`DELETE FROM provider_secrets WHERE provider_id = ?`, id); err != nil {
					return Provider{}, err
				}
			} else if _, err := cs.db.Exec(`INSERT OR REPLACE INTO provider_secrets (provider_id, api_key) VALUES (?, ?)`, id, apiKey); err != nil {
				return Provider{}, err
			}
		}
	}
	cs.providers[id] = p
	cs.secrets[id] = apiKey

	evType := "ProviderChanged"
	if created {
		evType = "ProviderAdded"
	}
	// payload contains no api key (secret stays in the state table)
	public := struct {
		Name    string `json:"name"`
		Slug    string `json:"slug"`
		BaseURL string `json:"base_url"`
		Enabled bool   `json:"enabled"`
		RPM     int    `json:"rpm"`
	}{p.Name, p.Slug, p.BaseURL, p.Enabled, p.RPM}
	if err := cs.appendEvent(evType, "provider", id, marshal(public)); err != nil {
		return Provider{}, err
	}
	return p, nil
}

// ListProviders returns all providers sorted by name (secrets masked).
func (cs *ConfigService) ListProviders() []Provider {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	out := make([]Provider, 0, len(cs.providers))
	for _, p := range cs.providers {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// GetProvider returns a provider by id.
func (cs *ConfigService) GetProvider(id string) (Provider, bool) {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	p, ok := cs.providers[id]
	return p, ok
}

// Secret returns the stored api key of a provider.
func (cs *ConfigService) Secret(providerID string) string {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	return cs.secrets[providerID]
}

// --- models ---

// AddModel onboards a model for a provider.
func (cs *ConfigService) AddModel(providerID string, in ModelInput) (Model, error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	p, ok := cs.providers[providerID]
	if !ok {
		return Model{}, ErrUnknownProvider
	}
	if in.UpstreamModel == "" {
		return Model{}, fmt.Errorf("proxy: upstream_model required")
	}
	cs.nextID++
	id := fmt.Sprintf("mdl_%d", cs.nextID)
	publicName := strings.TrimSpace(in.PublicName)
	if publicName == "" {
		publicName = p.Slug + "/" + Slugify(in.UpstreamModel)
	}
	if _, dup := cs.modelsByName[publicName]; dup {
		return Model{}, ErrDuplicateName
	}
	if _, dup := cs.vmByName[publicName]; dup {
		return Model{}, ErrDuplicateName
	}
	return cs.upsertModel(id, providerID, publicName, in, true)
}

// UpdateModel modifies an onboarded model.
func (cs *ConfigService) UpdateModel(id string, in ModelInput) (Model, error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	m, ok := cs.models[id]
	if !ok {
		return Model{}, ErrUnknownModel
	}
	publicName := strings.TrimSpace(in.PublicName)
	if publicName == "" {
		publicName = m.PublicName
	}
	if publicName != m.PublicName {
		if _, dup := cs.modelsByName[publicName]; dup {
			return Model{}, ErrDuplicateName
		}
		if _, dup := cs.vmByName[publicName]; dup {
			return Model{}, ErrDuplicateName
		}
	}
	delete(cs.modelsByName, m.PublicName)
	return cs.upsertModel(id, m.ProviderID, publicName, in, false)
}

// DeleteModel removes an onboarded model.
func (cs *ConfigService) DeleteModel(id string) error {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	m, ok := cs.models[id]
	if !ok {
		return ErrUnknownModel
	}
	delete(cs.models, id)
	delete(cs.modelsByName, m.PublicName)
	if cs.db != nil {
		if _, err := cs.db.Exec(`DELETE FROM models WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return cs.appendEvent("ModelRemoved", "model", id, marshal(map[string]time.Time{"at": time.Now().UTC()}))
}

func (cs *ConfigService) upsertModel(id, providerID, publicName string, in ModelInput, created bool) (Model, error) {
	m := Model{
		ID: id, PublicName: publicName, ProviderID: providerID,
		UpstreamModel: in.UpstreamModel, Enabled: true,
	}
	if in.Enabled != nil {
		m.Enabled = *in.Enabled
	}
	if cs.db != nil {
		var enabled int
		if m.Enabled {
			enabled = 1
		}
		if _, err := cs.db.Exec(`INSERT OR REPLACE INTO models (id, public_name, provider_id, upstream_model, allowed_groups, enabled) VALUES (?, ?, ?, ?, ?, ?)`,
			m.ID, m.PublicName, m.ProviderID, m.UpstreamModel, "[]", enabled); err != nil {
			return Model{}, err
		}
	}
	cs.models[id] = m
	cs.modelsByName[publicName] = id

	evType := "ModelChanged"
	if created {
		evType = "ModelOnboarded"
	}
	if err := cs.appendEvent(evType, "model", id, marshal(m)); err != nil {
		return Model{}, err
	}
	return m, nil
}

// ListModels returns all onboarded models sorted by public name.
func (cs *ConfigService) ListModels() []Model {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	out := make([]Model, 0, len(cs.models))
	for _, m := range cs.models {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PublicName < out[j].PublicName })
	return out
}

// ListModelsByProvider returns the onboarded models of a provider.
func (cs *ConfigService) ListModelsByProvider(providerID string) []Model {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	var out []Model
	for _, m := range cs.models {
		if m.ProviderID == providerID {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PublicName < out[j].PublicName })
	return out
}

// ModelByPublicName resolves an enabled model by its public name.
func (cs *ConfigService) ModelByPublicName(name string) (Model, bool) {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	id, ok := cs.modelsByName[name]
	if !ok {
		return Model{}, false
	}
	m := cs.models[id]
	if !m.Enabled {
		return Model{}, false
	}
	return m, true
}

// PublicNames returns the distinct public names of enabled models and
// virtual models.
func (cs *ConfigService) PublicNames() []string {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	set := map[string]bool{}
	for _, m := range cs.models {
		if m.Enabled {
			set[m.PublicName] = true
		}
	}
	for _, vm := range cs.virtualModels {
		if vm.Enabled {
			set[vm.PublicName] = true
		}
	}
	for _, vm := range cs.virtualModels {
		if vm.Enabled {
			set[vm.PublicName] = true
		}
	}
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Seed adds a fallback provider with one model per configured upstream model
// if the store is empty (env bootstrap).
func (cs *ConfigService) Seed(name, baseURL, apiKey string, models []string) (Provider, error) {
	cs.mu.RLock()
	empty := len(cs.providers) == 0 && len(cs.models) == 0
	cs.mu.RUnlock()
	if !empty {
		list := cs.ListProviders()
		if len(list) > 0 {
			return list[0], nil
		}
		return Provider{}, nil
	}
	enabled := true
	p, err := cs.AddProvider(ProviderInput{Name: name, BaseURL: baseURL, Enabled: &enabled, APIKey: &apiKey})
	if err != nil {
		return Provider{}, err
	}
	for _, m := range models {
		_, _ = cs.AddModel(p.ID, ModelInput{UpstreamModel: m})
	}
	return p, nil
}

// --- virtual models (routers) ---

// VirtualModel exposes several onboarded models under one public name with
// round-robin load balancing and failover. With Sticky enabled, the member
// is chosen deterministically by hash over the session key (X-Session-Id
// header, falling back to the API key ID) so repeat requests of a session
// hit the same member and provider-side prompt caches stay warm.
type VirtualModel struct {
	ID            string   `json:"id"`
	PublicName    string   `json:"public_name"` // unique, also used by clients
	Members       []string `json:"members"`     // onboarded model ids
	AllowedGroups []string `json:"allowed_groups"`
	Enabled       bool     `json:"enabled"`
	Sticky        bool     `json:"sticky"`
}

// VirtualModelInput is the admin write model.
type VirtualModelInput struct {
	PublicName string   `json:"public_name"`
	Members    []string `json:"members"`
	Enabled    *bool    `json:"enabled"`
	Sticky     *bool    `json:"sticky"`
}

var ErrUnknownVirtualModel = errors.New("proxy: unknown virtual model")

const virtualModelSchema = `
CREATE TABLE IF NOT EXISTS virtual_models (
	id             TEXT PRIMARY KEY,
	public_name    TEXT NOT NULL UNIQUE,
	members        TEXT NOT NULL,
	allowed_groups TEXT NOT NULL,
	enabled        INTEGER NOT NULL DEFAULT 1,
	sticky         INTEGER NOT NULL DEFAULT 0
);
`

// AddVirtualModel creates a virtual model. Public name must be unique across
// virtual models and onboarded models.
func (cs *ConfigService) AddVirtualModel(in VirtualModelInput) (VirtualModel, error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if strings.TrimSpace(in.PublicName) == "" || len(in.Members) == 0 {
		return VirtualModel{}, fmt.Errorf("proxy: public_name and members required")
	}
	if _, dup := cs.modelsByName[in.PublicName]; dup {
		return VirtualModel{}, ErrDuplicateName
	}
	if _, dup := cs.vmByName[in.PublicName]; dup {
		return VirtualModel{}, ErrDuplicateName
	}
	for _, mid := range in.Members {
		if _, ok := cs.models[mid]; !ok {
			return VirtualModel{}, fmt.Errorf("proxy: unknown model %q", mid)
		}
	}
	cs.nextID++
	id := fmt.Sprintf("vmdl_%d", cs.nextID)
	return cs.upsertVirtualModel(id, in, true)
}

// UpdateVirtualModel modifies a virtual model.
func (cs *ConfigService) UpdateVirtualModel(id string, in VirtualModelInput) (VirtualModel, error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	vm, ok := cs.virtualModels[id]
	if !ok {
		return VirtualModel{}, ErrUnknownVirtualModel
	}
	publicName := strings.TrimSpace(in.PublicName)
	if publicName == "" {
		publicName = vm.PublicName
	}
	if publicName != vm.PublicName {
		if _, dup := cs.modelsByName[publicName]; dup {
			return VirtualModel{}, ErrDuplicateName
		}
		if _, dup := cs.vmByName[publicName]; dup {
			return VirtualModel{}, ErrDuplicateName
		}
	}
	for _, mid := range in.Members {
		if _, ok := cs.models[mid]; !ok {
			return VirtualModel{}, fmt.Errorf("proxy: unknown model %q", mid)
		}
	}
	delete(cs.vmByName, vm.PublicName)
	return cs.upsertVirtualModel(id, in, false)
}

// DeleteVirtualModel removes a virtual model.
func (cs *ConfigService) DeleteVirtualModel(id string) error {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	vm, ok := cs.virtualModels[id]
	if !ok {
		return ErrUnknownVirtualModel
	}
	delete(cs.virtualModels, id)
	delete(cs.vmByName, vm.PublicName)
	delete(cs.rrCounters, id)
	if cs.db != nil {
		if _, err := cs.db.Exec(`DELETE FROM virtual_models WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return cs.appendEvent("VirtualModelRemoved", "virtual_model", id, marshal(map[string]time.Time{"at": time.Now().UTC()}))
}

func (cs *ConfigService) upsertVirtualModel(id string, in VirtualModelInput, created bool) (VirtualModel, error) {
	vm := VirtualModel{
		ID: id, PublicName: strings.TrimSpace(in.PublicName),
		Members: in.Members, Enabled: true,
	}
	if existing, ok := cs.virtualModels[id]; ok {
		vm.Sticky = existing.Sticky
	}
	if in.Sticky != nil {
		vm.Sticky = *in.Sticky
	}
	if in.Enabled != nil {
		vm.Enabled = *in.Enabled
	}
	if cs.db != nil {
		var enabled, sticky int
		if vm.Enabled {
			enabled = 1
		}
		if vm.Sticky {
			sticky = 1
		}
		if _, err := cs.db.Exec(`INSERT OR REPLACE INTO virtual_models (id, public_name, members, allowed_groups, enabled, sticky) VALUES (?, ?, ?, ?, ?, ?)`,
			vm.ID, vm.PublicName, marshal(vm.Members), "[]", enabled, sticky); err != nil {
			return VirtualModel{}, err
		}
	}
	cs.virtualModels[id] = vm
	cs.vmByName[vm.PublicName] = id

	evType := "VirtualModelChanged"
	if created {
		evType = "VirtualModelCreated"
	}
	if err := cs.appendEvent(evType, "virtual_model", id, marshal(vm)); err != nil {
		return VirtualModel{}, err
	}
	return vm, nil
}

// ListVirtualModels returns all virtual models sorted by public name.
func (cs *ConfigService) ListVirtualModels() []VirtualModel {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	out := make([]VirtualModel, 0, len(cs.virtualModels))
	for _, vm := range cs.virtualModels {
		out = append(out, vm)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PublicName < out[j].PublicName })
	return out
}

// VirtualModelByPublicName resolves an enabled virtual model by name.
func (cs *ConfigService) VirtualModelByPublicName(name string) (VirtualModel, bool) {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	id, ok := cs.vmByName[name]
	if !ok {
		return VirtualModel{}, false
	}
	vm := cs.virtualModels[id]
	if !vm.Enabled {
		return VirtualModel{}, false
	}
	return vm, true
}

// VirtualModelMembers returns the enabled member models of a virtual model,
// rotated so that dispatch fails over to the next members in order. For
// sticky routers the rotation start is derived deterministically from the
// session key (same session always starts at the same member); otherwise the
// round-robin counter advances on each call. The session key is never
// stored: the decision is recomputed per request.
func (cs *ConfigService) VirtualModelMembers(vm VirtualModel, sessionKey string) []Model {
	cs.mu.RLock()
	var members []Model
	for _, mid := range vm.Members {
		if m, ok := cs.models[mid]; ok && m.Enabled {
			members = append(members, m)
		}
	}
	cs.mu.RUnlock()
	if len(members) == 0 {
		return nil
	}
	var start int
	if vm.Sticky && sessionKey != "" {
		start = stickyStart(vm.ID, sessionKey, len(members))
	} else {
		cs.mu.Lock()
		cs.rrCounters[vm.ID]++
		start = (cs.rrCounters[vm.ID] - 1) % len(vm.Members)
		cs.mu.Unlock()
	}
	// rotate by start over the resolved (enabled) member list
	start = start % len(members)
	return append(append([]Model{}, members[start:]...), members[:start]...)
}

// stickyStart maps a session key deterministically to a member index.
func stickyStart(vmID, sessionKey string, n int) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(vmID + ":" + sessionKey))
	return int(h.Sum32() % uint32(n))
}

// --- role grants (role -> resources) ---

// ResourceRef grants a proxy resource to a role. RoleID is an opaque
// identifier owned by the auth module; the proxy never sees role names or
// users.
type ResourceRef struct {
	Type string `json:"type"` // "provider" | "model" | "virtual_model"
	ID   string `json:"id"`
}

// RoleGrant is the resource assignment of one role.
type RoleGrant struct {
	RoleID    string        `json:"role_id"`
	Resources []ResourceRef `json:"resources"`
}

const roleGrantSchema = `
CREATE TABLE IF NOT EXISTS role_grants (
	role_id  TEXT PRIMARY KEY,
	resources TEXT NOT NULL
);
`

// SetRoleGrants replaces the resource assignment of a role.
func (cs *ConfigService) SetRoleGrants(roleID string, refs []ResourceRef) error {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	for _, ref := range refs {
		switch ref.Type {
		case "provider":
			if _, ok := cs.providers[ref.ID]; !ok {
				return fmt.Errorf("proxy: unknown provider %q", ref.ID)
			}
		case "model":
			if _, ok := cs.models[ref.ID]; !ok {
				return fmt.Errorf("proxy: unknown model %q", ref.ID)
			}
		case "virtual_model":
			if _, ok := cs.virtualModels[ref.ID]; !ok {
				return fmt.Errorf("proxy: unknown virtual model %q", ref.ID)
			}
		default:
			return fmt.Errorf("proxy: unknown resource type %q", ref.Type)
		}
	}
	if cs.db != nil {
		if len(refs) == 0 {
			if _, err := cs.db.Exec(`DELETE FROM role_grants WHERE role_id = ?`, roleID); err != nil {
				return err
			}
		} else if _, err := cs.db.Exec(`INSERT OR REPLACE INTO role_grants (role_id, resources) VALUES (?, ?)`,
			roleID, marshal(refs)); err != nil {
			return err
		}
	}
	if len(refs) == 0 {
		delete(cs.roleGrants, roleID)
	} else {
		cs.roleGrants[roleID] = refs
	}
	if err := cs.appendEvent("RoleGrantsChanged", "role_grant", roleID, marshal(refs)); err != nil {
		return err
	}
	cs.changed()
	return nil
}

// GetRoleGrants returns the resource assignment of a role.
func (cs *ConfigService) GetRoleGrants(roleID string) (RoleGrant, bool) {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	refs, ok := cs.roleGrants[roleID]
	return RoleGrant{RoleID: roleID, Resources: refs}, ok
}

// ListRoleGrants returns all grants.
func (cs *ConfigService) ListRoleGrants() []RoleGrant {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	out := make([]RoleGrant, 0, len(cs.roleGrants))
	for roleID, refs := range cs.roleGrants {
		out = append(out, RoleGrant{RoleID: roleID, Resources: refs})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RoleID < out[j].RoleID })
	return out
}

// ResolveRoleModels returns the public model names a set of roles may use:
// provider grants cover all enabled models of the provider (including
// future ones), model and virtual-model grants cover the named resource.
func (cs *ConfigService) ResolveRoleModels(roleIDs []string) []string {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	set := map[string]bool{}
	for _, roleID := range roleIDs {
		refs, ok := cs.roleGrants[roleID]
		if !ok {
			continue
		}
		for _, ref := range refs {
			switch ref.Type {
			case "provider":
				for _, m := range cs.models {
					if m.Enabled && m.ProviderID == ref.ID {
						set[m.PublicName] = true
					}
				}
			case "model":
				if m, ok := cs.models[ref.ID]; ok && m.Enabled {
					set[m.PublicName] = true
				}
			case "virtual_model":
				if vm, ok := cs.virtualModels[ref.ID]; ok && vm.Enabled {
					set[vm.PublicName] = true
				}
			}
		}
	}
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// InventoryEntry describes a grantable resource for the admin UI.
type InventoryEntry struct {
	Type string `json:"type"` // provider | model | virtual_model
	ID   string `json:"id"`
	Name string `json:"name"` // display name
}

// Inventory lists all grantable resources.
func (cs *ConfigService) Inventory() []InventoryEntry {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	var out []InventoryEntry
	for _, p := range cs.providers {
		out = append(out, InventoryEntry{Type: "provider", ID: p.ID, Name: p.Name})
	}
	for _, m := range cs.models {
		out = append(out, InventoryEntry{Type: "model", ID: m.ID, Name: m.PublicName})
	}
	for _, vm := range cs.virtualModels {
		out = append(out, InventoryEntry{Type: "virtual_model", ID: vm.ID, Name: vm.PublicName + " (Router)"})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Type == out[j].Type {
			return out[i].Name < out[j].Name
		}
		return out[i].Type < out[j].Type
	})
	return out
}

// healthSchema persists the last known health status per model so a restart
// does not lose it (counters start fresh, the status is re-evaluated quickly).
const healthSchema = `
CREATE TABLE IF NOT EXISTS health_projection (
	model_id  TEXT PRIMARY KEY,
	status    TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
`

// SaveHealthProjection persists a health transition and appends the event.
func (cs *ConfigService) SaveHealthProjection(change HealthChange) {
	payload := marshal(change)
	_ = cs.appendEvent("ModelHealthChanged", "model_health", change.ModelID, payload)
	if cs.db == nil {
		return
	}
	cs.mu.Lock()
	defer cs.mu.Unlock()
	_, _ = cs.db.Exec(`INSERT OR REPLACE INTO health_projection (model_id, status, updated_at) VALUES (?, ?, ?)`,
		change.ModelID, string(change.To), change.At.UTC().Format(time.RFC3339))
}

// LoadHealthProjection returns the persisted health statuses per model.
func (cs *ConfigService) LoadHealthProjection() map[string]HealthStatus {
	out := map[string]HealthStatus{}
	if cs.db == nil {
		return out
	}
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	rows, err := cs.db.Query(`SELECT model_id, status FROM health_projection`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, status string
		if err := rows.Scan(&id, &status); err != nil {
			continue
		}
		out[id] = HealthStatus(status)
	}
	return out
}

package proxy

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/mwildt/llmp2/internal/core/eventstore"
	_ "modernc.org/sqlite"
)

// Upstream is an OpenAI-compatible provider. APIKey is a secret: it is never
// part of event payloads, only of the mutable state table.
type Upstream struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	BaseURL   string   `json:"base_url"`
	Models    []string `json:"models"`
	Enabled   bool     `json:"enabled"`
	RPM       int      `json:"rpm"` // per-upstream requests-per-minute limit, 0 = unlimited
	APIKeySet bool     `json:"api_key_set"` // projection of secret presence
}

// UpstreamInput is the admin write model.
type UpstreamInput struct {
	Name    string   `json:"name"`
	BaseURL string   `json:"base_url"`
	Models  []string `json:"models"`
	Enabled *bool    `json:"enabled"`
	RPM     int      `json:"rpm"`
	APIKey  *string  `json:"api_key"` // nil = keep existing
}

// ErrUnknownUpstream is returned for unknown upstream ids.
var ErrUnknownUpstream = errors.New("proxy: unknown upstream")

// ConfigService manages upstream configuration, event-sourced (config events)
// with secrets in a separate mutable table. Changes are effective immediately
// (hot reload): reads are served from an in-memory projection.
type ConfigService struct {
	mu        sync.RWMutex
	upstreams map[string]Upstream
	secrets   map[string]string
	groups    map[string]Group
	rrCounters map[string]int
	db        *sql.DB
	events    eventstore.Store
	nextID    int
}

const proxyStateSchema = `
CREATE TABLE IF NOT EXISTS upstreams (
	id       TEXT PRIMARY KEY,
	name     TEXT NOT NULL,
	base_url TEXT NOT NULL,
	models   TEXT NOT NULL,
	enabled  INTEGER NOT NULL DEFAULT 1,
	rpm      INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS upstream_secrets (
	upstream_id TEXT PRIMARY KEY,
	api_key     TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS groups (
	id       TEXT PRIMARY KEY,
	name     TEXT NOT NULL,
	strategy TEXT NOT NULL,
	members  TEXT NOT NULL,
	models   TEXT NOT NULL
);
`

// Strategy defines how a virtual group picks its upstream.
const (
	StrategyPriority   = "priority"   // member order, first wins
	StrategyRoundRobin = "round-robin" // rotating over members
)

// Group is a virtual provider: an ordered set of upstreams serving a set of
// models with a selection strategy.
type Group struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Strategy string   `json:"strategy"`
	Members  []string `json:"members"`
	Models   []string `json:"models"`
}

// ErrUnknownGroup is returned for unknown group ids.
var ErrUnknownGroup = errors.New("proxy: unknown group")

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
	events, err := eventstore.OpenSqlite(filepath.Join(dir, "proxy_events.db"))
	if err != nil {
		db.Close()
		return nil, err
	}
	cs := &ConfigService{
		upstreams: map[string]Upstream{},
		secrets:   map[string]string{},
		groups:    map[string]Group{},
		rrCounters: map[string]int{},
		db:        db,
		events:    events,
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
	return &ConfigService{upstreams: map[string]Upstream{}, secrets: map[string]string{}, groups: map[string]Group{}, rrCounters: map[string]int{}}
}

// Close releases the store's resources.
func (cs *ConfigService) Close() error {
	if cs.db == nil {
		return nil
	}
	cs.events.Close() //nolint:errcheck
	return cs.db.Close()
}

// rebuild loads the projection from the state tables at startup.
func (cs *ConfigService) rebuild() error {
	if cs.db == nil {
		return nil
	}
	rows, err := cs.db.Query(`SELECT id, name, base_url, models, enabled, rpm FROM upstreams`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var u Upstream
		var models []byte
		var enabled int
		if err := rows.Scan(&u.ID, &u.Name, &u.BaseURL, &models, &enabled, &u.RPM); err != nil {
			return err
		}
		_ = json.Unmarshal(models, &u.Models)
		u.Enabled = enabled == 1
		cs.upstreams[u.ID] = u
	}
	rows.Close()
	srows, err := cs.db.Query(`SELECT upstream_id, api_key FROM upstream_secrets`)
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
	for id := range cs.upstreams {
		if u := cs.upstreams[id]; u.APIKeySet != (cs.secrets[id] != "") {
			u.APIKeySet = cs.secrets[id] != ""
			cs.upstreams[id] = u
		}
	}
	grows, err := cs.db.Query(`SELECT id, name, strategy, members, models FROM groups`)
	if err != nil {
		return err
	}
	defer grows.Close()
	for grows.Next() {
		var g Group
		var members, models []byte
		if err := grows.Scan(&g.ID, &g.Name, &g.Strategy, &members, &models); err != nil {
			return err
		}
		_ = json.Unmarshal(members, &g.Members)
		_ = json.Unmarshal(models, &g.Models)
		cs.groups[g.ID] = g
	}
	return nil
}

// Seed adds a fallback upstream if the store is empty (env bootstrap).
func (cs *ConfigService) Seed(name, baseURL, apiKey string, models []string) (Upstream, error) {
	cs.mu.Lock()
	empty := len(cs.upstreams) == 0
	cs.mu.Unlock()
	if !empty {
		return cs.List()[0], nil
	}
	enabled := true
	return cs.Add(UpstreamInput{Name: name, BaseURL: baseURL, Models: models, Enabled: &enabled, APIKey: &apiKey})
}

// Add creates an upstream.
func (cs *ConfigService) Add(in UpstreamInput) (Upstream, error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.nextID++
	id := fmt.Sprintf("ups_%d", cs.nextID)
	return cs.upsert(id, in, true)
}

// Update modifies an upstream.
func (cs *ConfigService) Update(id string, in UpstreamInput) (Upstream, error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if _, ok := cs.upstreams[id]; !ok {
		return Upstream{}, ErrUnknownUpstream
	}
	return cs.upsert(id, in, false)
}

// Delete removes an upstream and its secret.
func (cs *ConfigService) Delete(id string) error {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if _, ok := cs.upstreams[id]; !ok {
		return ErrUnknownUpstream
	}
	delete(cs.upstreams, id)
	delete(cs.secrets, id)
	if cs.db != nil {
		if _, err := cs.db.Exec(`DELETE FROM upstreams WHERE id = ?`, id); err != nil {
			return err
		}
		if _, err := cs.db.Exec(`DELETE FROM upstream_secrets WHERE upstream_id = ?`, id); err != nil {
			return err
		}
	}
	return cs.appendEvent("UpstreamRemoved", id, marshal(map[string]time.Time{"at": time.Now().UTC()}))
}

func (cs *ConfigService) upsert(id string, in UpstreamInput, created bool) (Upstream, error) {
	u := Upstream{ID: id, Name: in.Name, BaseURL: in.BaseURL, Models: in.Models, Enabled: true, RPM: in.RPM}
	if in.Enabled != nil {
		u.Enabled = *in.Enabled
	}
	apiKey := cs.secrets[id]
	if in.APIKey != nil {
		apiKey = *in.APIKey
	}
	u.APIKeySet = apiKey != ""

	if cs.db != nil {
		var enabled int
		if u.Enabled {
			enabled = 1
		}
		if _, err := cs.db.Exec(`INSERT OR REPLACE INTO upstreams (id, name, base_url, models, enabled, rpm) VALUES (?, ?, ?, ?, ?, ?)`,
			u.ID, u.Name, u.BaseURL, marshal(u.Models), enabled, u.RPM); err != nil {
			return Upstream{}, err
		}
		if in.APIKey != nil {
			if apiKey == "" {
				if _, err := cs.db.Exec(`DELETE FROM upstream_secrets WHERE upstream_id = ?`, id); err != nil {
					return Upstream{}, err
				}
			} else if _, err := cs.db.Exec(`INSERT OR REPLACE INTO upstream_secrets (upstream_id, api_key) VALUES (?, ?)`, id, apiKey); err != nil {
				return Upstream{}, err
			}
		}
	}
	cs.upstreams[id] = u
	cs.secrets[id] = apiKey

	evType := "UpstreamChanged"
	if created {
		evType = "UpstreamAdded"
	}
	// payload contains no api key (secret stays in the state table)
	public := struct {
		Name    string   `json:"name"`
		BaseURL string   `json:"base_url"`
		Models  []string `json:"models"`
		Enabled bool     `json:"enabled"`
		RPM     int      `json:"rpm"`
	}{u.Name, u.BaseURL, u.Models, u.Enabled, u.RPM}
	if err := cs.appendEvent(evType, id, marshal(public)); err != nil {
		return Upstream{}, err
	}
	return u, nil
}

// List returns all upstreams sorted by name (secrets masked).
func (cs *ConfigService) List() []Upstream {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	out := make([]Upstream, 0, len(cs.upstreams))
	for _, u := range cs.upstreams {
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Get returns an upstream by id.
func (cs *ConfigService) Get(id string) (Upstream, bool) {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	u, ok := cs.upstreams[id]
	return u, ok
}

// Secret returns the stored api key of an upstream.
func (cs *ConfigService) Secret(id string) string {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	return cs.secrets[id]
}

// Models returns the distinct models of all enabled upstreams.
func (cs *ConfigService) Models() []string {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	set := map[string]bool{}
	for _, u := range cs.upstreams {
		if !u.Enabled {
			continue
		}
		for _, m := range u.Models {
			set[m] = true
		}
	}
	out := make([]string, 0, len(set))
	for m := range set {
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}

// Candidates returns the enabled upstreams serving the model, ordered by the
// routing decision of the group that claims the model (if any).
func (cs *ConfigService) Candidates(model string) []Upstream {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	group := cs.groupForModel(model)
	memberIDs := map[string]bool{}
	if group != nil {
		for _, m := range group.Members {
			memberIDs[m] = true
		}
	}
	var out []Upstream
	for _, u := range cs.upstreams {
		if !u.Enabled || !offers(u, model) {
			continue
		}
		if group != nil && !memberIDs[u.ID] {
			continue
		}
		out = append(out, u)
	}
	if group == nil || len(out) == 0 {
		sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
		return out
	}
	if group.Strategy == StrategyRoundRobin {
		sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
		cs.rrCounters[group.ID]++
		first := (cs.rrCounters[group.ID] - 1) % len(out)
		return append(append([]Upstream{}, out[first:]...), out[:first]...)
	}
	// priority: member order of the group
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return cs.groupMembersOrdered(*group, out)
}

func (cs *ConfigService) groupMembersOrdered(g Group, available []Upstream) []Upstream {
	byID := map[string]Upstream{}
	for _, u := range available {
		byID[u.ID] = u
	}
	var ordered []Upstream
	for _, id := range g.Members {
		if u, ok := byID[id]; ok {
			ordered = append(ordered, u)
		}
	}
	return ordered
}

func (cs *ConfigService) groupForModel(model string) *Group {
	for _, g := range cs.groups {
		for _, m := range g.Models {
			if m == model {
				gg := g
				return &gg
			}
		}
	}
	return nil
}

func offers(u Upstream, model string) bool {
	for _, m := range u.Models {
		if m == model {
			return true
		}
	}
	return false
}

// --- groups ---

// AddGroup creates a virtual group.
func (cs *ConfigService) AddGroup(g Group) (Group, error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.nextID++
	g.ID = fmt.Sprintf("grp_%d", cs.nextID)
	return cs.upsertGroup(g, true)
}

// UpdateGroup modifies a virtual group.
func (cs *ConfigService) UpdateGroup(id string, g Group) (Group, error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if _, ok := cs.groups[id]; !ok {
		return Group{}, ErrUnknownGroup
	}
	g.ID = id
	return cs.upsertGroup(g, false)
}

// DeleteGroup removes a virtual group.
func (cs *ConfigService) DeleteGroup(id string) error {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if _, ok := cs.groups[id]; !ok {
		return ErrUnknownGroup
	}
	delete(cs.groups, id)
	delete(cs.rrCounters, id)
	if cs.db != nil {
		if _, err := cs.db.Exec(`DELETE FROM groups WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return cs.appendEvent("GroupRemoved", id, marshal(map[string]time.Time{"at": time.Now().UTC()}))
}

func (cs *ConfigService) upsertGroup(g Group, created bool) (Group, error) {
	if g.Strategy != StrategyPriority && g.Strategy != StrategyRoundRobin {
		g.Strategy = StrategyPriority
	}
	for _, m := range g.Members {
		if _, ok := cs.upstreams[m]; !ok {
			return Group{}, fmt.Errorf("proxy: group references unknown upstream %q", m)
		}
	}
	if cs.db != nil {
		if _, err := cs.db.Exec(`INSERT OR REPLACE INTO groups (id, name, strategy, members, models) VALUES (?, ?, ?, ?, ?)`,
			g.ID, g.Name, g.Strategy, marshal(g.Members), marshal(g.Models)); err != nil {
			return Group{}, err
		}
	}
	cs.groups[g.ID] = g
	evType := "GroupChanged"
	if created {
		evType = "GroupCreated"
	}
	if err := cs.appendEvent(evType, g.ID, marshal(g)); err != nil {
		return Group{}, err
	}
	return g, nil
}

// ListGroups returns all virtual groups sorted by name.
func (cs *ConfigService) ListGroups() []Group {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	out := make([]Group, 0, len(cs.groups))
	for _, g := range cs.groups {
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (cs *ConfigService) appendEvent(evType, id string, payload []byte) error {
	if cs.events == nil {
		return nil
	}
	return cs.events.Append(eventstore.Event{
		AggregateType: "upstream", AggregateID: id, Type: evType, Payload: payload,
	})
}

func marshal(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

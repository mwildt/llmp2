package auth

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/go-ldap/ldap/v3"
	"github.com/mwildt/llmp2/internal/core/tlsconfig"
)

// LDAPConfig holds the settings of the LDAP identity provider.
type LDAPConfig struct {
	URL               string
	BindDN            string
	BindPassword      string
	BaseDN            string
	GroupBaseDN       string // optional, defaults to BaseDN
	UserFilter        string // default "(uid={0})", {0} = login name
	RequireGroups     []string
	GroupMode         string // "memberOf" (default) | "member"
	RoleMappings      map[string]string
	AuthorityMappings map[string]string
	CAFile            string
	RootCAs           *x509.CertPool
	StartTLS          bool
	TLSSkipVerify     bool
}

// ldapConn abstracts the go-ldap connection so tests can fake the directory.
type ldapConn interface {
	Bind(dn, password string) error
	Search(r *ldap.SearchRequest) (*ldap.SearchResult, error)
	Close() error
}

// LDAPProvider authenticates users against an LDAP directory. On success it
// provisions the user locally (just-in-time) and selectively syncs mapped
// roles/authorities from the user's group memberships.
type LDAPProvider struct {
	cfg   LDAPConfig
	store Store
	dial  func() (ldapConn, error)
}

// NewLDAPProvider validates cfg and returns a provider over the given store.
func NewLDAPProvider(cfg LDAPConfig, store Store) (*LDAPProvider, error) {
	if cfg.URL == "" {
		return nil, errors.New("auth: ldap url required")
	}
	if cfg.BindDN == "" {
		return nil, errors.New("auth: ldap bind dn required")
	}
	if cfg.BindPassword == "" {
		return nil, errors.New("auth: ldap bind password required")
	}
	if cfg.BaseDN == "" {
		return nil, errors.New("auth: ldap base dn required")
	}
	if cfg.UserFilter == "" {
		cfg.UserFilter = "(uid={0})"
	}
	if !strings.Contains(cfg.UserFilter, "{0}") {
		return nil, errors.New("auth: ldap user filter must contain {0}")
	}
	if cfg.GroupMode == "" {
		cfg.GroupMode = "memberOf"
	}
	if cfg.GroupMode != "memberOf" && cfg.GroupMode != "member" {
		return nil, fmt.Errorf("auth: invalid ldap group mode %q", cfg.GroupMode)
	}
	if cfg.GroupBaseDN == "" {
		cfg.GroupBaseDN = cfg.BaseDN
	}
	if cfg.TLSSkipVerify {
		log.Printf("auth: WARNING ldap tls skip verify is enabled (dev only)")
	}
	p := &LDAPProvider{cfg: cfg, store: store}
	p.dial = p.dialLDAP
	return p, nil
}

func (p *LDAPProvider) tlsConfig() *tls.Config {
	return &tls.Config{
		InsecureSkipVerify: p.cfg.TLSSkipVerify, //nolint:gosec // explicit dev-only option
		RootCAs:            p.cfg.RootCAs,
	}
}

// dialLDAP connects to the directory, optionally with StartTLS and a custom CA.
func (p *LDAPProvider) dialLDAP() (ldapConn, error) {
	tlsCfg := p.tlsConfig()
	if tlsCfg.RootCAs == nil && p.cfg.CAFile != "" {
		rootCAs, err := tlsconfig.LoadRootCAs(p.cfg.CAFile)
		if err != nil {
			return nil, fmt.Errorf("auth: ldap ca file: %w", err)
		}
		tlsCfg.RootCAs = rootCAs
	}
	conn, err := ldap.DialURL(p.cfg.URL, ldap.DialWithTLSConfig(tlsCfg))
	if err != nil {
		return nil, err
	}
	if p.cfg.StartTLS {
		if err := conn.StartTLS(tlsCfg); err != nil {
			conn.Close()
			return nil, fmt.Errorf("auth: ldap starttls: %w", err)
		}
	}
	return conn, nil
}

// Authenticate runs the bind flow: service bind, user search, group
// resolution, require-group gate, user bind. On success the user is
// provisioned/synced locally. No bind happens per request, only per login.
func (p *LDAPProvider) Authenticate(_ context.Context, login, password string) (User, error) {
	if login == "" || password == "" {
		// empty passwords must never reach a bind (unauthenticated bind)
		return User{}, ErrInvalidCredentials
	}
	conn, err := p.dial()
	if err != nil {
		return User{}, fmt.Errorf("auth: ldap connect: %w", err)
	}
	defer conn.Close()

	if err := conn.Bind(p.cfg.BindDN, p.cfg.BindPassword); err != nil {
		return User{}, fmt.Errorf("auth: ldap service bind: %w", err)
	}

	filter := strings.ReplaceAll(p.cfg.UserFilter, "{0}", ldap.EscapeFilter(login))
	res, err := conn.Search(ldap.NewSearchRequest(
		p.cfg.BaseDN, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases,
		1, 0, false, filter, []string{"mail", "memberOf"}, nil))
	if err != nil {
		return User{}, fmt.Errorf("auth: ldap user search: %w", err)
	}
	if len(res.Entries) == 0 {
		return User{}, ErrInvalidCredentials
	}
	entry := res.Entries[0]

	groups, err := p.resolveGroups(conn, entry)
	if err != nil {
		return User{}, err
	}

	if len(p.cfg.RequireGroups) > 0 && !memberOfAny(groups, p.cfg.RequireGroups) {
		return User{}, ErrInvalidCredentials
	}

	if err := conn.Bind(entry.DN, password); err != nil {
		return User{}, ErrInvalidCredentials
	}

	email := entry.GetAttributeValue("mail")
	if email == "" {
		email = login
	}
	return p.provision(entry.DN, email, groups)
}

// resolveGroups returns the DNs of the user's groups, either from the
// memberOf attribute (default) or via a group search over member=<user-dn>.
// Only direct memberships are resolved (no nested groups).
func (p *LDAPProvider) resolveGroups(conn ldapConn, entry *ldap.Entry) ([]string, error) {
	if p.cfg.GroupMode != "member" {
		return entry.GetAttributeValues("memberOf"), nil
	}
	filter := fmt.Sprintf("(member=%s)", ldap.EscapeFilter(entry.DN))
	res, err := conn.Search(ldap.NewSearchRequest(
		p.cfg.GroupBaseDN, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases,
		0, 0, false, filter, nil, nil))
	if err != nil {
		return nil, fmt.Errorf("auth: ldap group search: %w", err)
	}
	out := make([]string, 0, len(res.Entries))
	for _, e := range res.Entries {
		out = append(out, e.DN)
	}
	return out, nil
}

// provision creates or updates the local user and selectively syncs mapped
// roles/authorities: only names present in the mappings are LDAP-managed,
// locally assigned ones without mapping stay untouched.
func (p *LDAPProvider) provision(dn, email string, groups []string) (User, error) {
	u, ok := p.store.GetUserByExternalID(ProviderLDAP, dn)
	if !ok {
		// fallback: match by email (e.g. the user DN changed)
		if byMail, found := p.store.GetUserByEmail(email); found {
			if byMail.Provider != ProviderLDAP {
				return User{}, fmt.Errorf("%w: ldap login collides with local account", ErrInvalidCredentials)
			}
			u = byMail
			u.ExternalID = dn
			ok = true
		}
	}
	if !ok {
		u = User{
			ID:         newID("usr"),
			Provider:   ProviderLDAP,
			ExternalID: dn,
			CreatedAt:  time.Now().UTC(),
		}
	}
	u.Email = email
	u.RoleIDs = p.syncRoles(u.RoleIDs, groups)
	u.Authorities = p.syncAuthorities(u.Authorities, groups)

	if ok {
		if err := p.store.UpdateUser(u); err != nil {
			return User{}, err
		}
	} else if err := p.store.CreateUser(u); err != nil {
		return User{}, err
	}
	return u, nil
}

// syncRoles applies the selective role sync for one login.
func (p *LDAPProvider) syncRoles(current []string, groups []string) []string {
	managed := map[string]bool{}
	for _, name := range p.cfg.RoleMappings {
		managed[name] = true
	}
	kept := make([]string, 0, len(current)+len(groups))
	for _, rid := range current {
		if r, ok := p.store.GetRole(rid); ok && managed[r.Name] {
			continue // LDAP-managed: re-evaluated from the groups below
		}
		kept = append(kept, rid)
	}
	for _, g := range groups {
		name, mapped := lookupMapping(p.cfg.RoleMappings, g)
		if !mapped {
			continue
		}
		r, ok := p.store.GetRoleByName(name)
		if !ok {
			log.Printf("auth: ldap role mapping for group %q: role %q not found, skipping", g, name)
			continue
		}
		if !contains(kept, r.ID) {
			kept = append(kept, r.ID)
		}
	}
	return kept
}

// syncAuthorities applies the selective authority sync for one login.
func (p *LDAPProvider) syncAuthorities(current []string, groups []string) []string {
	managed := map[string]bool{}
	for _, a := range p.cfg.AuthorityMappings {
		managed[a] = true
	}
	kept := make([]string, 0, len(current)+len(groups))
	for _, a := range current {
		if !managed[a] {
			kept = append(kept, a)
		}
	}
	for _, g := range groups {
		if a, mapped := lookupMapping(p.cfg.AuthorityMappings, g); mapped && !contains(kept, a) {
			kept = append(kept, a)
		}
	}
	return kept
}

// lookupMapping finds the mapped value for a group DN, comparing
// case-insensitively (DN matching is case-insensitive in LDAP).
func lookupMapping(m map[string]string, groupDN string) (string, bool) {
	for dn, v := range m {
		if strings.EqualFold(dn, groupDN) {
			return v, true
		}
	}
	return "", false
}

// memberOfAny reports whether any of the user's groups matches a required DN.
func memberOfAny(groups, required []string) bool {
	for _, g := range groups {
		for _, r := range required {
			if strings.EqualFold(g, r) {
				return true
			}
		}
	}
	return false
}

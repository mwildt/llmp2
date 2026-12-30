import { LitElement, html, css } from 'lit';
import { canAdmin, hasAdminAuthority } from '@llmp2/design-system';
import '@llmp2/design-system';
import { api } from './api.js';

const KNOWN_AUTHORITIES = [
  'admin:*',
  'user:manage',
  'provider:read',
  'provider:manage',
  'model:read',
  'model:manage',
  'model:*',
  'model:use',
  'router:read',
  'router:manage',
  'role:read',
  'role:manage',
  'price:read',
  'price:manage',
  'health:read',
  'health:manage',
  'audit:read',
  'key:manage',
  'stats:all',
  'stats:own',
];

function toggleInList(list, value) {
  const out = new Set(list || []);
  if (out.has(value)) out.delete(value); else out.add(value);
  return [...out];
}

class AdminApp extends LitElement {
  static properties = {
    user: { type: Object },
    tab: { type: String },
    users: { type: Array },
    providers: { type: Array },
    models: { type: Array },
    prices: { type: Array },
    audit: { type: Array },
    error: { type: String },
    newUser: { type: Object },
    showProviderForm: { type: Boolean },
    showModelForm: { type: Boolean },
    newProvider: { type: Object },
    providerCheck: { type: Object }, // {ok, msg, count} nach Schluessel-Pruefung
    remoteModels: { type: Array },
    virtualModels: { type: Array },
    showVMForm: { type: Boolean },
    newVM: { type: Object },
    remoteModelsLoading: { type: Boolean },
    remoteModelsError: { type: String },
    newModel: { type: Object },
    newModelProvider: { type: String },
    newPrice: { type: Object },
    roles: { type: Array },
    inventory: { type: Array },
    newRole: { type: Object },
    grantsRole: { type: String }, // rollen-id, deren grants gerade editiert werden
    grantsDraft: { type: Object }, // { "type:id": true }
    userRolesEdit: { type: Object }, // { userId, draft: { roleId: true } }
    authoritiesRole: { type: String }, // rollen-id, deren authorities gerade editiert werden
    authoritiesDraft: { type: Array },
    health: { type: Array },
    ready: { type: Boolean },
  };



  static styles = css`
    :host { display: block; min-height: 100vh; background: var(--ll-bg); }
    .tabs { display: flex; gap: 0.5rem; padding: 1rem 1.5rem; max-width: 1200px; margin: 0 auto; }
    .tabs button { background: var(--ll-surface); border: 1px solid var(--ll-border); color: var(--ll-text-muted);
      border-radius: var(--ll-radius); padding: 0.4rem 0.9rem; cursor: pointer; }
    .tabs button[active] { color: var(--ll-text); border-color: var(--ll-primary); }
    .content { padding: 0 1.5rem 2rem; max-width: 1200px; margin: 0 auto; display: grid; gap: 1.25rem; }
    form.inline { display: flex; gap: 0.5rem; align-items: flex-end; flex-wrap: wrap; }
    form.grid { display: grid; gap: 0.75rem; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); align-items: end; }
    form.grid ll-button { justify-self: end; }
    .card-actions { display: flex; gap: 0.5rem; justify-content: flex-end; margin-top: 0.75rem; }
    .error { color: var(--ll-danger); font-size: 0.85rem; }
    .ok { color: var(--ll-success); font-size: 0.85rem; margin-top: 0.5rem; }
    .muted { color: var(--ll-text-muted); font-size: 0.85rem; }
    .badge { display: inline-block; padding: 0.15rem 0.6rem; border-radius: 999px; font-size: 0.75rem;
      border: 1px solid var(--ll-border); }
    .badge.stable { color: var(--ll-success); border-color: var(--ll-success); }
    .badge.unstable { color: var(--ll-warning); border-color: var(--ll-warning); }
    .badge.down { color: var(--ll-danger); border-color: var(--ll-danger); }
    pre { background: var(--ll-bg); padding: 0.75rem; border-radius: var(--ll-radius);
      border: 1px solid var(--ll-border); font-size: 0.8rem; overflow: auto; }
    .boot { display: flex; align-items: center; justify-content: center; gap: 0.75rem;
      min-height: 100vh; color: var(--ll-text-muted); font-size: 0.9rem; }
    .boot .dot { width: 0.6rem; height: 0.6rem; border-radius: 50%; background: var(--ll-primary);
      animation: ll-pulse 1s ease-in-out infinite; }
    @keyframes ll-pulse { 0%, 100% { opacity: 0.25; } 50% { opacity: 1; } }
  `;

  constructor() {
    super();
    this.tab = 'users';
    this.newUser = {};
    this.showProviderForm = false;
    this.showModelForm = false;
    this.newProvider = {};
    this.providerCheck = null;
    this.remoteModels = null;
    this.virtualModels = [];
    this.showVMForm = false;
    this.newVM = {};
    this.remoteModelsLoading = false;
    this.newModel = {};
    this.newPrice = {};
    this.roles = [];
    this.inventory = [];
    this.newRole = {};
    this.grantsRole = '';
    this.grantsDraft = {};
    this.userRolesEdit = null;
    this.authoritiesRole = '';
    this.authoritiesDraft = [];
    this.health = [];
  }

  async connectedCallback() {
    super.connectedCallback();
    try {
      this.user = await api('/api/me');
      this.ready = true;
      const tabs = this.enabledTabs();
      if (!tabs.some((tab) => tab.id === this.tab) && tabs.length) this.tab = tabs[0].id;
      await this.load();
    } catch {}
  }

  can(resource, action) {
    return canAdmin(this.user?.authorities, resource, action);
  }

  enabledTabs() {
    return [
      { id: 'users', label: 'Users', resource: 'user', action: 'manage' },
      { id: 'roles', label: 'Rollen', resource: 'role', action: 'read' },
      { id: 'providers', label: 'Provider', resource: 'provider', action: 'read' },
      { id: 'models', label: 'Modelle', resource: 'model', action: 'read' },
      { id: 'vm', label: 'Router', resource: 'router', action: 'read' },
      { id: 'prices', label: 'Preise', resource: 'price', action: 'read' },
      { id: 'audit', label: 'Audit', resource: 'audit', action: 'read' },
    ].filter((tab) => this.can(tab.resource, tab.action));
  }

  async load() {
    const jobs = [];
    if (this.can('user', 'manage')) jobs.push(api('/api/admin/users').then((v) => (this.users = v)));
    if (this.can('provider', 'read')) jobs.push(api('/api/admin/providers').then((v) => (this.providers = v)));
    if (this.can('model', 'read')) jobs.push(api('/api/admin/models').then((v) => (this.models = v)));
    if (this.can('router', 'read')) jobs.push(api('/api/admin/virtual-models').then((v) => (this.virtualModels = v)));
    if (this.can('price', 'read')) jobs.push(api('/api/admin/prices').then((v) => (this.prices = v)));
    if (this.can('role', 'read') || this.can('user', 'manage')) jobs.push(api('/api/admin/roles').then((v) => (this.roles = v)));
    if (this.can('role', 'read')) jobs.push(api('/api/admin/inventory').then((v) => (this.inventory = v)));
    if (this.can('health', 'read')) jobs.push(api('/api/admin/health').then((v) => (this.health = v)));
    if (this.can('audit', 'read')) jobs.push(api('/api/admin/audit?limit=50').then((v) => (this.audit = v)));
    this.error = '';
    await Promise.all(jobs.map((job) => job.catch((e) => (this.error = e.message))));
  }

  async logout() {
    await api('/api/logout', { method: 'POST' }).catch(() => {});
    window.location.href = '/';
  }

  // --- users ---
  async createUser(e) {
    e.preventDefault();
    try {
      await api('/api/admin/users', { method: 'POST', body: JSON.stringify({
        email: this.newUser.email, password: this.newUser.password,
        authorities: (this.newUser.authorities || '').split(',').map((s) => s.trim()).filter(Boolean),
      }) });
      this.newUser = {};
      await this.load();
    } catch (err) { this.error = err.message; }
  }

  async setAuthorities(u) {
    const val = prompt('Authorities (kommagetrennt):', (u.authorities || []).join(', '));
    if (val === null) return;
    await api('/api/admin/users/' + u.id + '/authorities', { method: 'PUT',
      body: JSON.stringify({ authorities: val.split(',').map((s) => s.trim()).filter(Boolean) }) }).catch(() => {});
    await this.load();
  }

  async deleteUser(u) {
    if (!confirm(`User ${u.email} endgültig löschen (DSGVO)?`)) return;
    await api('/api/admin/users/' + u.id, { method: 'DELETE' }).catch(() => {});
    await this.load();
  }

  // --- rollen ---
  async createRole(e) {
    e.preventDefault();
    try {
      await api('/api/admin/roles', { method: 'POST', body: JSON.stringify({
        name: this.newRole.name,
        authorities: this.newRole.authorities || [],
      }) });
      this.newRole = {};
      await this.load();
    } catch (err) { this.error = err.message; }
  }

  async deleteRole(r) {
    if (!confirm(`Rolle ${r.name} löschen? Sie wird aus allen Usern entfernt.`)) return;
    await api('/api/admin/roles/' + r.id, { method: 'DELETE' }).catch(() => {});
    if (this.grantsRole === r.id) { this.grantsRole = ''; }
    if (this.authoritiesRole === r.id) { this.authoritiesRole = ''; }
    await this.load();
  }

  toggleRoleAuthorityInDraft(auth) {
    this.newRole = { ...this.newRole, authorities: toggleInList(this.newRole.authorities, auth) };
  }

  async editRoleAuthorities(r) {
    if (this.authoritiesRole === r.id) { this.authoritiesRole = ''; return; }
    this.authoritiesDraft = [...(r.authorities || [])];
    this.authoritiesRole = r.id;
  }

  toggleRoleAuthority(auth) {
    this.authoritiesDraft = toggleInList(this.authoritiesDraft, auth);
  }

  async saveRoleAuthorities() {
    const r = (this.roles || []).find((x) => x.id === this.authoritiesRole);
    if (!r) { this.authoritiesRole = ''; return; }
    try {
      await api('/api/admin/roles/' + r.id, { method: 'PUT', body: JSON.stringify({
        name: r.name, authorities: this.authoritiesDraft,
      }) });
      this.authoritiesRole = '';
      await this.load();
    } catch (err) { this.error = err.message; }
  }

  roleNames(user) {
    return (user.role_ids || []).map((rid) => (this.roles || []).find((r) => r.id === rid)?.name || rid);
  }

  async setUserRoles(u) {
    if (this.userRolesEdit?.userId === u.id) { this.userRolesEdit = null; return; }
    const draft = {};
    for (const rid of u.role_ids || []) draft[rid] = true;
    this.userRolesEdit = { userId: u.id, draft: { ...draft } };
  }

  toggleUserRole(rid) {
    if (!this.userRolesEdit) return;
    const draft = { ...this.userRolesEdit.draft };
    if (draft[rid]) delete draft[rid]; else draft[rid] = true;
    this.userRolesEdit = { ...this.userRolesEdit, draft };
  }

  async saveUserRoles() {
    if (!this.userRolesEdit) return;
    const ids = Object.keys(this.userRolesEdit.draft).filter((k) => this.userRolesEdit.draft[k]);
    await api('/api/admin/users/' + this.userRolesEdit.userId + '/roles', { method: 'PUT', body: JSON.stringify({ role_ids: ids }) }).catch((e) => (this.error = e.message));
    this.userRolesEdit = null;
    await this.load();
  }

  async editGrants(r) {
    if (this.grantsRole === r.id) { this.grantsRole = ''; return; }
    try {
      const g = await api('/api/admin/roles/' + r.id + '/grants');
      const draft = {};
      for (const ref of g.resources || []) draft[ref.type + ':' + ref.id] = true;
      this.grantsDraft = draft;
      this.grantsRole = r.id;
    } catch (err) { this.error = err.message; }
  }

  toggleGrant(type, id) {
    const key = type + ':' + id;
    const draft = { ...this.grantsDraft };
    if (draft[key]) delete draft[key]; else draft[key] = true;
    this.grantsDraft = draft;
  }

  async saveGrants(e) {
    e.preventDefault();
    const resources = Object.keys(this.grantsDraft)
      .filter((k) => this.grantsDraft[k])
      .map((k) => { const [type, id] = [k.slice(0, k.indexOf(':')), k.slice(k.indexOf(':') + 1)]; return { type, id }; });
    try {
      await api('/api/admin/roles/' + this.grantsRole + '/grants', { method: 'PUT', body: JSON.stringify({ resources }) });
      this.grantsRole = '';
      await this.load();
    } catch (err) { this.error = err.message; }
  }

  healthOf(modelID) {
    return (this.health || []).find((h) => h.model_id === modelID);
  }

  async resetHealth(m) {
    await api('/api/admin/models/' + m.id + '/health/reset', { method: 'POST' }).catch(() => {});
    await this.load();
  }

  // --- providers ---
  async validateProvider() {
    this.providerCheck = null;
    try {
      const res = await api('/api/admin/providers/validate', { method: 'POST', body: JSON.stringify({
        base_url: this.newProvider.baseURL,
        api_key: this.newProvider.apiKey || '',
      }) });
      this.providerCheck = { ok: true, count: (res.models || []).length };
    } catch (err) {
      this.providerCheck = { ok: false, msg: err.message };
    }
  }

  async onProviderSelected(providerID) {
    this.newModelProvider = providerID;
    this.remoteModels = null;
    this.virtualModels = [];
    this.showVMForm = false;
    this.newVM = {};
    this.remoteModelsLoading = false;
    this.remoteModelsError = '';
    if (!providerID) return;
    this.remoteModelsLoading = true;
    try {
      const res = await api('/api/admin/providers/' + providerID + '/remote-models');
      this.remoteModels = (res.models || []).map((m) => m.id);
    } catch (err) {
      this.remoteModelsError = err.message;
    } finally {
      this.remoteModelsLoading = false;
    }
  }

  resetProviderForm() {
    this.showProviderForm = false;
    this.newProvider = {};
    this.providerCheck = null;
  }

  resetModelForm() {
    this.showModelForm = false;
    this.newModel = {};
    this.newModelProvider = '';
    this.remoteModels = null;
    this.virtualModels = [];
    this.showVMForm = false;
    this.newVM = {};
    this.remoteModelsError = '';
  }

  async createProvider(e) {
    e.preventDefault();
    try {
      await api('/api/admin/providers', { method: 'POST', body: JSON.stringify({
        name: this.newProvider.name,
        slug: this.newProvider.slug || undefined,
        base_url: this.newProvider.baseURL,
        api_key: this.newProvider.apiKey || undefined,
        rpm: Number(this.newProvider.rpm || 0),
      }) });
      this.showProviderForm = false;
    this.showModelForm = false;
    this.newProvider = {};
    this.providerCheck = null;
    this.remoteModels = null;
    this.virtualModels = [];
    this.showVMForm = false;
    this.newVM = {};
    this.remoteModelsLoading = false;
      await this.load();
    } catch (err) { this.error = err.message; }
  }

  async toggleProvider(p) {
    await api('/api/admin/providers/' + p.id, { method: 'PUT', body: JSON.stringify({
      name: p.name, base_url: p.base_url, enabled: !p.enabled, rpm: p.rpm }) }).catch(() => {});
    await this.load();
  }

  async deleteProvider(p) {
    if (!confirm(`Provider ${p.name} inkl. seiner Modelle löschen?`)) return;
    await api('/api/admin/providers/' + p.id, { method: 'DELETE' }).catch(() => {});
    await this.load();
  }

  // --- virtual models (router) ---
  toggleVMMember(mid) {
    const members = new Set(this.newVM.members || []);
    if (members.has(mid)) members.delete(mid); else members.add(mid);
    this.newVM = { ...this.newVM, members: [...members] };
  }

  async createVM(e) {
    e.preventDefault();
    try {
      await api('/api/admin/virtual-models', { method: 'POST', body: JSON.stringify({
        public_name: this.newVM.publicName,
        members: this.newVM.members || [],
        sticky: this.newVM.sticky || false,
      }) });
      this.newVM = {};
      this.showVMForm = false;
      await this.load();
    } catch (err) { this.error = err.message; }
  }

  async deleteVM(vm) {
    if (!confirm(`Router ${vm.public_name} löschen?`)) return;
    await api('/api/admin/virtual-models/' + vm.id, { method: 'DELETE' }).catch(() => {});
    await this.load();
  }

  // --- models ---
  async onboardModel(e) {
    e.preventDefault();
    if (!this.newModelProvider) {
      this.error = 'Bitte einen Provider wählen.';
      return;
    }
    try {
      await api('/api/admin/providers/' + this.newModelProvider + '/models', { method: 'POST', body: JSON.stringify({
        upstream_model: this.newModel.upstreamModel,
        public_name: this.newModel.publicName || undefined,
      }) });
      this.resetModelForm();
      await this.load();
    } catch (err) { this.error = err.message; }
  }


  async deleteModel(m) {
    if (!confirm(`Modell ${m.public_name} löschen?`)) return;
    await api('/api/admin/models/' + m.id, { method: 'DELETE' }).catch(() => {});
    await this.load();
  }

  // --- prices ---
  async setPrice(e) {
    e.preventDefault();
    try {
      await api('/api/admin/prices/' + this.newPrice.model, { method: 'PUT', body: JSON.stringify({
        prompt_per_1m: Number(this.newPrice.promptPer1m || 0),
        completion_per_1m: Number(this.newPrice.completionPer1m || 0),
      }) });
      this.newPrice = {};
      await this.load();
    } catch (err) { this.error = err.message; }
  }

  render() {
    if (!this.ready) return html`<div class="boot"><span class="dot"></span>Session wird geprüft…</div>`;

    const tab = (id, label) => html`<button active=${this.tab === id ? '' : undefined} @click=${() => (this.tab = id)}>${label}</button>`;
    const tabs = this.enabledTabs();
    return html`
      <ll-nav email=${this.user?.email || ''} ?isAdmin=${hasAdminAuthority(this.user?.authorities)} current="/admin"
        @ll-logout=${() => this.logout()}></ll-nav>
      <div class="tabs">${tabs.map((entry) => tab(entry.id, entry.label))}</div>
      <div class="content">
        ${!tabs.length ? html`<p class="muted">Keine administrativen Rechte vorhanden.</p>` : ''}
        ${this.error ? html`<div class="error">${this.error}</div>` : ''}
        ${this.tab === 'users' ? this.renderUsers() : ''}
        ${this.tab === 'roles' ? this.renderRoles() : ''}
        ${this.tab === 'providers' ? this.renderProviders() : ''}
        ${this.tab === 'models' ? this.renderModels() : ''}
        ${this.tab === 'vm' ? this.renderVMs() : ''}
        ${this.tab === 'prices' ? this.renderPrices() : ''}
        ${this.tab === 'audit' ? this.renderAudit() : ''}
      </div>
    `;
  }

  renderUsers() {
    return html`
      <ll-card heading="User anlegen">
        <form class="inline" @submit=${this.createUser}>
          <ll-input label="E-Mail" @ll-input=${(e) => (this.newUser = { ...this.newUser, email: e.detail })}></ll-input>
          <ll-input label="Passwort" type="password" @ll-input=${(e) => (this.newUser = { ...this.newUser, password: e.detail })}></ll-input>
          <ll-input label="Authorities (z.B. model:use,key:manage)" @ll-input=${(e) => (this.newUser = { ...this.newUser, authorities: e.detail })}></ll-input>
          <ll-button type="primary" submit>Anlegen</ll-button>
        </form>
      </ll-card>
      <ll-card heading="Users">
        <ll-table
          .columns=${[{ key: 'email', label: 'E-Mail' }, { key: 'authorities', label: 'Authorities' }, { key: 'roles', label: 'Rollen' }, { key: 'actions', label: '' }]}
          .rows=${(this.users || []).map((u) => ({
            email: u.email,
            authorities: (u.authorities || []).join(', '),
            roles: this.roleNames(u).join(', ') || '–',
            actions: html`<ll-button @ll-click=${() => this.setAuthorities(u)}>Rechte</ll-button>
              <ll-button @ll-click=${() => this.setUserRoles(u)}>Rollen</ll-button>
              <ll-button type="danger" @ll-click=${() => this.deleteUser(u)}>Löschen</ll-button>`,
          }))}>
        </ll-table>
        ${this.userRolesEdit ? html`
        <ll-card heading="Rollen für ${(this.users || []).find((u) => u.id === this.userRolesEdit.userId)?.email}">
          <form @submit=${(e) => { e.preventDefault(); this.saveUserRoles(); }}>
            ${(this.roles || []).map((r) => html`<label style="display:block;margin-bottom:0.35rem">
              <input type="checkbox" style="margin-right:0.5rem"
                .checked=${!!this.userRolesEdit.draft[r.id]}
                @change=${() => this.toggleUserRole(r.id)} />
              ${r.name}
            </label>`)}
            <div class="card-actions">
              <ll-button type="danger" @ll-click=${() => (this.userRolesEdit = null)}>Abbrechen</ll-button>
              <ll-button type="primary" submit>Speichern</ll-button>
            </div>
          </form>
        </ll-card>` : ''}
      </ll-card>
    `;
  }

  renderRoles() {
    const grantLabel = { provider: 'Provider', model: 'Modell', virtual_model: 'Router' };
    const groupByType = {};
    for (const e of this.inventory || []) (groupByType[e.type] = groupByType[e.type] || []).push(e);
    return html`
      ${this.can('role', 'manage') ? html`<ll-card heading="Rolle anlegen">
        <form class="inline" @submit=${this.createRole}>
          <ll-input label="Name (z.B. Projekt_x, Entwickler)" @ll-input=${(e) => (this.newRole = { ...this.newRole, name: e.detail })}></ll-input>
          <div>
            <label class="muted" style="display:block;margin-bottom:0.35rem">Authorities</label>
            ${KNOWN_AUTHORITIES.map((a) => html`<label style="display:block;margin-bottom:0.35rem">
              <input type="checkbox" style="margin-right:0.5rem"
                .checked=${(this.newRole.authorities || []).includes(a)}
                @change=${() => this.toggleRoleAuthorityInDraft(a)} />
              ${a}
            </label>`)}
          </div>
          <ll-button type="primary" submit>Anlegen</ll-button>
        </form>
      </ll-card>` : ''}
      <ll-card heading="Rollen">
        <ll-table
          .columns=${[{ key: 'name', label: 'Name' }, { key: 'authorities', label: 'Authorities' }, { key: 'actions', label: '' }]}
          .rows=${(this.roles || []).map((r) => ({
            name: r.name,
            authorities: (r.authorities || []).join(', ') || '–',
            actions: this.can('role', 'manage') ? html`<ll-button @ll-click=${() => this.editRoleAuthorities(r)}>Rechte</ll-button>
              <ll-button @ll-click=${() => this.editGrants(r)}>Freigaben</ll-button>
              <ll-button type="danger" @ll-click=${() => this.deleteRole(r)}>Löschen</ll-button>` : '',
          }))}>
        </ll-table>
        <p class="muted">Rollen sind Namen mit Authorities. Welches Modell, welcher Provider oder Router einer Rolle gehört, wird über „Freigaben“ gepflegt.</p>
      </ll-card>
      ${this.authoritiesRole ? html`
      <ll-card heading="Authorities für ${(this.roles || []).find((r) => r.id === this.authoritiesRole)?.name}">
        <form @submit=${(e) => { e.preventDefault(); this.saveRoleAuthorities(); }}>
          ${KNOWN_AUTHORITIES.map((a) => html`<label style="display:block;margin-bottom:0.35rem">
            <input type="checkbox" style="margin-right:0.5rem"
              .checked=${this.authoritiesDraft.includes(a)}
              @change=${() => this.toggleRoleAuthority(a)} />
            ${a}
          </label>`)}
          <div class="card-actions">
            <ll-button type="danger" @ll-click=${() => (this.authoritiesRole = '')}>Abbrechen</ll-button>
            <ll-button type="primary" submit>Speichern</ll-button>
          </div>
        </form>
      </ll-card>` : ''}
      ${this.grantsRole ? html`
      <ll-card heading="Freigaben für ${(this.roles || []).find((r) => r.id === this.grantsRole)?.name}">
        <form @submit=${this.saveGrants}>
          ${['provider', 'model', 'virtual_model'].map((type) => groupByType[type] ? html`
            <label class="muted" style="display:block;margin-bottom:0.35rem">${grantLabel[type]}</label>
            ${(groupByType[type] || []).map((entry) => html`<label style="display:block;margin-bottom:0.35rem">
              <input type="checkbox" style="margin-right:0.5rem"
                .checked=${!!this.grantsDraft[type + ':' + entry.id]}
                @change=${() => this.toggleGrant(type, entry.id)} />
              ${entry.name}
            </label>`)}
          ` : '')}
          <div class="card-actions">
            <ll-button type="danger" @ll-click=${() => (this.grantsRole = '')}>Abbrechen</ll-button>
            <ll-button type="primary" submit>Speichern</ll-button>
          </div>
        </form>
      </ll-card>` : ''}
    `;
  }

  renderProviders() {
    return html`
      ${this.can('provider', 'manage') ? html`<ll-card heading="Provider">
        ${this.showProviderForm
          ? html`<form class="grid" @submit=${this.createProvider}>
          <ll-input label="Name (eindeutig)" @ll-input=${(e) => (this.newProvider = { ...this.newProvider, name: e.detail })}></ll-input>
          <ll-input label="Kürzel (optional, Slug)" @ll-input=${(e) => (this.newProvider = { ...this.newProvider, slug: e.detail })}></ll-input>
          <ll-input label="Base-URL (inkl. /v1)" @ll-input=${(e) => (this.newProvider = { ...this.newProvider, baseURL: e.detail })}></ll-input>
          <ll-input label="Auth-Key" type="password" @ll-input=${(e) => (this.newProvider = { ...this.newProvider, apiKey: e.detail })}></ll-input>
          <ll-input label="RPM (0 = ∞)" @ll-input=${(e) => (this.newProvider = { ...this.newProvider, rpm: e.detail })}></ll-input>
          <ll-button @ll-click=${() => this.validateProvider()}>API-Key prüfen</ll-button>
          <ll-button type="primary" submit>Anlegen</ll-button>
        </form>
        ${this.providerCheck
          ? this.providerCheck.ok
            ? html`<div class="ok">API-Key gültig – ${this.providerCheck.count} Modelle gefunden.</div>`
            : html`<div class="error">${this.providerCheck.msg}</div>`
          : ''}
        </form>
        <div class="card-actions">
          <ll-button type="danger" @ll-click=${() => this.resetProviderForm()}>Abbrechen</ll-button>
        </div>`
          : html`<div class="card-actions">
              <ll-button type="primary" @ll-click=${() => (this.showProviderForm = true)}>+ Provider anlegen</ll-button>
            </div>`}
      </ll-card>` : ''}
      <ll-card heading="Provider (Übersicht)">
        <ll-table
          .columns=${[{ key: 'name', label: 'Name' }, { key: 'slug', label: 'Kürzel' }, { key: 'base_url', label: 'Base-URL' },
                      { key: 'key', label: 'Auth-Key' }, { key: 'rpm', label: 'RPM' }, { key: 'status', label: 'Status' }, { key: 'actions', label: '' }]}
          .rows=${(this.providers || []).map((p) => ({
            name: p.name, slug: p.slug, base_url: p.base_url,
            key: p.api_key_set ? 'gesetzt' : '–',
            rpm: p.rpm || '∞',
            status: p.enabled ? 'aktiv' : 'deaktiviert',
            actions: this.can('provider', 'manage') ? html`<ll-button @ll-click=${() => this.toggleProvider(p)}>${p.enabled ? 'Deaktivieren' : 'Aktivieren'}</ll-button>
              <ll-button type="danger" @ll-click=${() => this.deleteProvider(p)}>Löschen</ll-button>` : '',
          }))}>
        </ll-table>
      </ll-card>
    `;
  }

  renderModels() {
    return html`
      ${this.can('model', 'manage') ? html`<ll-card heading="Modell onboarden">
        ${this.showModelForm
          ? html`<form class="grid" @submit=${this.onboardModel}>
          <ll-select label="Provider"
            .options=${(this.providers || []).filter((p) => p.enabled).map((p) => ({ value: p.id, label: p.name }))}
            .value=${this.newModelProvider || ''} placeholder="Provider wählen…"
            @ll-change=${(e) => this.onProviderSelected(e.detail)}></ll-select>
          <ll-select label="Upstream-Modell (vom Provider)"
            .options=${(this.remoteModels || []).map((id) => ({ value: id, label: id }))}
            .value=${this.newModel?.upstreamModel || ''} placeholder=${this.remoteModelsLoading ? 'Modelle werden geladen…' : (this.newModelProvider ? 'Modell wählen…' : 'Zuerst Provider wählen')}
            ?disabled=${!this.remoteModels || this.remoteModelsLoading}
            @ll-change=${(e) => (this.newModel = { ...this.newModel, upstreamModel: e.detail })}></ll-select>
          <ll-input label="Öffentlicher Name (leer = kürzel/upstream)" @ll-input=${(e) => (this.newModel = { ...this.newModel, publicName: e.detail })}></ll-input>
          <ll-button type="primary" submit>Onboarden</ll-button>
        </form>
        ${this.remoteModelsError ? html`<div class="error" style="margin-top:0.5rem">${this.remoteModelsError}</div>` : ''}
        </form>
        <div class="card-actions">
          <ll-button type="danger" @ll-click=${() => this.resetModelForm()}>Abbrechen</ll-button>
        </div>`
          : html`<div class="card-actions">
              <ll-button type="primary" @ll-click=${() => (this.showModelForm = true)}>+ Modell onboarden</ll-button>
            </div>`}
      </ll-card>` : ''}
      <ll-card heading="Modelle (Übersicht)">
        <ll-table
          .columns=${[{ key: 'public_name', label: 'Öffentlicher Name' }, { key: 'upstream_model', label: 'Upstream-Modell' },
                      { key: 'provider', label: 'Provider' }, { key: 'status', label: 'Status' },
                      { key: 'health', label: 'Health' }, { key: 'actions', label: '' }]}
          .rows=${(this.models || []).map((m) => {
            const h = this.healthOf(m.id);
            return {
              public_name: m.public_name,
              upstream_model: m.upstream_model,
              provider: (this.providers || []).find((p) => p.id === m.provider_id)?.name || m.provider_id,
              status: m.enabled ? 'aktiv' : 'deaktiviert',
              health: this.can('health', 'read') ? html`<span class="badge ${(h?.status) || 'stable'}">${(h?.status) || 'stable'}</span>` : '–',
              actions: html`${this.can('health', 'manage') ? html`<ll-button @ll-click=${() => this.resetHealth(m)}>Health-Reset</ll-button>` : ''}
                ${this.can('model', 'manage') ? html`<ll-button type="danger" @ll-click=${() => this.deleteModel(m)}>Löschen</ll-button>` : ''}`,
            };
          })}>
        </ll-table>
        <p class="muted">Welche Nutzer ein Modell sehen dürfen, wird über Rollen geregelt (Tab „Rollen“).</p>
      </ll-card>
    `;
  }

  renderVMs() {
    return html`
      ${this.can('router', 'manage') ? html`<ll-card heading="Router (virtuelles Modell)">
        ${this.showVMForm
          ? html`<form class="grid" @submit=${this.createVM}>
              <ll-input label="Öffentlicher Name" @ll-input=${(e) => (this.newVM = { ...this.newVM, publicName: e.detail })}></ll-input>
              <div>
                <label class="muted">Mitglieder (Round-Robin, Failover max. 3 Versuche)</label>
                ${(this.models || []).map((m) => html`<label style="display:block;margin-top:0.35rem">
                  <input type="checkbox" style="margin-right:0.5rem"
                    .checked=${(this.newVM.members || []).includes(m.id)}
                    @change=${() => this.toggleVMMember(m.id)} />
                  ${m.public_name} <span class="muted">(${m.upstream_model})</span>
                </label>`)}
              </div>
              <label style="display:block">
                <input type="checkbox" style="margin-right:0.5rem"
                  .checked=${this.newVM.sticky || false}
                  @change=${(e) => (this.newVM = { ...this.newVM, sticky: e.target.checked })} />
                Sticky Sessions <span class="muted">(gleiche Session aus X-Session-Id-Header landet immer auf demselben Mitglied – für Provider-Prompt-Caches)</span>
              </label>
              <ll-button type="primary" submit>Anlegen</ll-button>
            </form>
            <div class="card-actions">
              <ll-button type="danger" @ll-click=${() => { this.showVMForm = false; this.newVM = {}; } }>Abbrechen</ll-button>
            </div>`
          : html`<div class="card-actions">
              <ll-button type="primary" @ll-click=${() => (this.showVMForm = true)}>+ Router anlegen</ll-button>
            </div>`}
      </ll-card>` : ''}
      <ll-card heading="Router (Übersicht)">
        <ll-table
          .columns=${[{ key: 'public_name', label: 'Name' }, { key: 'members', label: 'Mitglieder' }, { key: 'strategy', label: 'Strategie' }, { key: 'status', label: 'Status' }, { key: 'actions', label: '' }]}
          .rows=${(this.virtualModels || []).map((vm) => ({
            public_name: vm.public_name,
            members: (vm.members || []).map((mid) => {
              const m = (this.models || []).find((x) => x.id === mid);
              const h = this.healthOf(mid);
              return (m ? m.public_name : mid) + (this.can('health', 'read') ? ' (' + ((h?.status) || 'stable') + ')' : '');
            }).join(', '),
            strategy: vm.sticky ? 'sticky' : 'round-robin',
            status: vm.enabled ? 'aktiv' : 'deaktiviert',
            actions: this.can('router', 'manage') ? html`<ll-button type="danger" @ll-click=${() => this.deleteVM(vm)}>Löschen</ll-button>` : '',
          }))}>
        </ll-table>
        <p class="muted">Ein Router bündelt mehrere Modelle unter einem öffentlichen Namen: Round-Robin-Verteilung, bei Ausfall (Fehler/429/5xx) Failover auf das nächste Modell, max. 3 Versuche. Mit Sticky Sessions wird das Mitglied stattdessen dauerhaft aus der Session bestimmt (Header <code>X-Session-Id</code>, Fallback API-Key), damit Provider-seitige Prompt-Caches greifen.</p>
      </ll-card>
    `;
  }

  renderPrices() {
    return html`
      ${this.can('price', 'manage') ? html`<ll-card heading="Preis setzen (pro 1M Tokens)">
        <form class="grid" @submit=${this.setPrice}>
          <ll-input label="Modell" @ll-input=${(e) => (this.newPrice = { ...this.newPrice, model: e.detail })}></ll-input>
          <ll-input label="Prompt / 1M" @ll-input=${(e) => (this.newPrice = { ...this.newPrice, promptPer1m: e.detail })}></ll-input>
          <ll-input label="Completion / 1M" @ll-input=${(e) => (this.newPrice = { ...this.newPrice, completionPer1m: e.detail })}></ll-input>
          <ll-button type="primary" submit>Speichern</ll-button>
        </form>
      </ll-card>` : ''}
      <ll-card heading="Preise">
        <ll-table
          .columns=${[{ key: 'model', label: 'Modell' }, { key: 'prompt', label: 'Prompt / 1M' }, { key: 'completion', label: 'Completion / 1M' }]}
          .rows=${(this.prices || []).map((p) => ({ model: p.model, prompt: p.prompt_per_1m, completion: p.completion_per_1m }))}>
        </ll-table>
      </ll-card>
    `;
  }

  renderAudit() {
    return html`<ll-card heading="Audit-Trail (letzte 50)">
      <pre>${(this.audit || []).map((a) => `${a.at}  ${a.actor}  ${a.action}  ${a.target}`).join('\n') || '–'}</pre>
    </ll-card>`;
  }
}
customElements.define('ll-admin-app', AdminApp);

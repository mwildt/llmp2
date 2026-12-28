import { LitElement, html, css } from 'lit';
import '@llmp2/design-system';
import { api } from './api.js';

class AdminApp extends LitElement {
  static properties = {
    user: { type: Object },
    tab: { type: String },
    users: { type: Array },
    upstreams: { type: Array },
    groups: { type: Array },
    prices: { type: Array },
    audit: { type: Array },
    error: { type: String },
    newUser: { type: Object },
    newUpstream: { type: Object },
    newGroup: { type: Object },
    newPrice: { type: Object },
  };

  static styles = css`
    :host { display: block; min-height: 100vh; background: var(--ll-bg); }
    .tabs { display: flex; gap: 0.5rem; padding: 1rem 1.5rem; max-width: 1200px; margin: 0 auto; }
    .tabs button { background: var(--ll-surface); border: 1px solid var(--ll-border); color: var(--ll-text-muted);
      border-radius: var(--ll-radius); padding: 0.4rem 0.9rem; cursor: pointer; }
    .tabs button[active] { color: var(--ll-text); border-color: var(--ll-primary); }
    .content { padding: 0 1.5rem 2rem; max-width: 1200px; margin: 0 auto; display: grid; gap: 1.25rem; }
    form.inline { display: flex; gap: 0.5rem; align-items: flex-end; flex-wrap: wrap; }
    .error { color: var(--ll-danger); font-size: 0.85rem; }
    .muted { color: var(--ll-text-muted); font-size: 0.85rem; }
    pre { background: var(--ll-bg); padding: 0.75rem; border-radius: var(--ll-radius);
      border: 1px solid var(--ll-border); font-size: 0.8rem; overflow: auto; }
  `;

  constructor() {
    super();
    this.tab = 'users';
    this.newUser = {};
    this.newUpstream = {};
    this.newGroup = { strategy: 'priority' };
    this.newPrice = {};
  }

  async connectedCallback() {
    super.connectedCallback();
    try {
      this.user = await api('/api/me');
      await this.load();
    } catch {}
  }

  async load() {
    const jobs = {
      users: () => api('/api/admin/users').then((v) => (this.users = v)),
      upstreams: () => api('/api/admin/upstreams').then((v) => (this.upstreams = v)),
      groups: () => api('/api/admin/groups').then((v) => (this.groups = v)),
      prices: () => api('/api/admin/prices').then((v) => (this.prices = v)),
      audit: () => api('/api/admin/audit?limit=50').then((v) => (this.audit = v)),
    };
    this.error = '';
    await Promise.all(Object.values(jobs).map((j) => j().catch((e) => (this.error = e.message))));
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

  // --- upstreams ---
  async createUpstream(e) {
    e.preventDefault();
    try {
      await api('/api/admin/upstreams', { method: 'POST', body: JSON.stringify({
        name: this.newUpstream.name, base_url: this.newUpstream.baseURL,
        api_key: this.newUpstream.apiKey || undefined,
        models: (this.newUpstream.models || '').split(',').map((s) => s.trim()).filter(Boolean),
        rpm: Number(this.newUpstream.rpm || 0),
      }) });
      this.newUpstream = {};
      await this.load();
    } catch (err) { this.error = err.message; }
  }

  async toggleUpstream(u) {
    await api('/api/admin/upstreams/' + u.id, { method: 'PUT', body: JSON.stringify({
      name: u.name, base_url: u.base_url, models: u.models, enabled: !u.enabled, rpm: u.rpm }) }).catch(() => {});
    await this.load();
  }

  async deleteUpstream(u) {
    if (!confirm(`Upstream ${u.name} löschen?`)) return;
    await api('/api/admin/upstreams/' + u.id, { method: 'DELETE' }).catch(() => {});
    await this.load();
  }

  // --- groups ---
  async createGroup(e) {
    e.preventDefault();
    try {
      await api('/api/admin/groups', { method: 'POST', body: JSON.stringify({
        name: this.newGroup.name, strategy: this.newGroup.strategy || 'priority',
        members: (this.newGroup.members || '').split(',').map((s) => s.trim()).filter(Boolean),
        models: (this.newGroup.models || '').split(',').map((s) => s.trim()).filter(Boolean),
      }) });
      this.newGroup = { strategy: 'priority' };
      await this.load();
    } catch (err) { this.error = err.message; }
  }

  async deleteGroup(g) {
    if (!confirm(`Gruppe ${g.name} löschen?`)) return;
    await api('/api/admin/groups/' + g.id, { method: 'DELETE' }).catch(() => {});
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
    const tab = (id, label) => html`<button active=${this.tab === id ? '' : undefined} @click=${() => (this.tab = id)}>${label}</button>`;
    return html`
      <ll-nav email=${this.user?.email || ''} ?isAdmin=${true} current="/admin"
        @ll-logout=${() => this.logout()}></ll-nav>
      <div class="tabs">${tab('users', 'Users')}${tab('upstreams', 'Upstreams')}${tab('groups', 'Gruppen')}${tab('prices', 'Preise')}${tab('audit', 'Audit')}</div>
      <div class="content">
        ${this.error ? html`<div class="error">${this.error}</div>` : ''}
        ${this.tab === 'users' ? this.renderUsers() : ''}
        ${this.tab === 'upstreams' ? this.renderUpstreams() : ''}
        ${this.tab === 'groups' ? this.renderGroups() : ''}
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
          .columns=${[{ key: 'email', label: 'E-Mail' }, { key: 'authorities', label: 'Authorities' }, { key: 'actions', label: '' }]}
          .rows=${(this.users || []).map((u) => ({
            email: u.email,
            authorities: (u.authorities || []).join(', '),
            actions: html`<ll-button @ll-click=${() => this.setAuthorities(u)}>Rechte</ll-button>
              <ll-button type="danger" @ll-click=${() => this.deleteUser(u)}>Löschen</ll-button>`,
          }))}>
        </ll-table>
      </ll-card>
    `;
  }

  renderUpstreams() {
    return html`
      <ll-card heading="Upstream anlegen">
        <form class="inline" @submit=${this.createUpstream}>
          <ll-input label="Name" @ll-input=${(e) => (this.newUpstream = { ...this.newUpstream, name: e.detail })}></ll-input>
          <ll-input label="Base-URL" @ll-input=${(e) => (this.newUpstream = { ...this.newUpstream, baseURL: e.detail })}></ll-input>
          <ll-input label="API-Key" type="password" @ll-input=${(e) => (this.newUpstream = { ...this.newUpstream, apiKey: e.detail })}></ll-input>
          <ll-input label="Modelle (Komma)" @ll-input=${(e) => (this.newUpstream = { ...this.newUpstream, models: e.detail })}></ll-input>
          <ll-input label="RPM (0 = ∞)" @ll-input=${(e) => (this.newUpstream = { ...this.newUpstream, rpm: e.detail })}></ll-input>
          <ll-button type="primary" submit>Anlegen</ll-button>
        </form>
      </ll-card>
      <ll-card heading="Upstreams">
        <ll-table
          .columns=${[{ key: 'name', label: 'Name' }, { key: 'base_url', label: 'Base-URL' }, { key: 'models', label: 'Modelle' },
                      { key: 'rpm', label: 'RPM' }, { key: 'status', label: 'Status' }, { key: 'actions', label: '' }]}
          .rows=${(this.upstreams || []).map((u) => ({
            name: u.name, base_url: u.base_url, models: (u.models || []).join(', '),
            rpm: u.rpm || '∞',
            status: u.enabled ? 'aktiv' : 'deaktiviert',
            actions: html`<ll-button @ll-click=${() => this.toggleUpstream(u)}>${u.enabled ? 'Deaktivieren' : 'Aktivieren'}</ll-button>
              <ll-button type="danger" @ll-click=${() => this.deleteUpstream(u)}>Löschen</ll-button>`,
          }))}>
        </ll-table>
      </ll-card>
    `;
  }

  renderGroups() {
    return html`
      <ll-card heading="Virtuelle Gruppe anlegen">
        <form class="inline" @submit=${this.createGroup}>
          <ll-input label="Name" @ll-input=${(e) => (this.newGroup = { ...this.newGroup, name: e.detail })}></ll-input>
          <ll-input label="Member-IDs (Komma)" @ll-input=${(e) => (this.newGroup = { ...this.newGroup, members: e.detail })}></ll-input>
          <ll-input label="Modelle (Komma)" @ll-input=${(e) => (this.newGroup = { ...this.newGroup, models: e.detail })}></ll-input>
          <ll-input label="Strategie (priority / round-robin)" .value=${this.newGroup.strategy}
            @ll-input=${(e) => (this.newGroup = { ...this.newGroup, strategy: e.detail })}></ll-input>
          <ll-button type="primary" submit>Anlegen</ll-button>
        </form>
      </ll-card>
      <ll-card heading="Virtuelle Gruppen">
        <ll-table
          .columns=${[{ key: 'name', label: 'Name' }, { key: 'strategy', label: 'Strategie' }, { key: 'members', label: 'Member' },
                      { key: 'models', label: 'Modelle' }, { key: 'actions', label: '' }]}
          .rows=${(this.groups || []).map((g) => ({
            name: g.name, strategy: g.strategy,
            members: (g.members || []).join(', '), models: (g.models || []).join(', '),
            actions: html`<ll-button type="danger" @ll-click=${() => this.deleteGroup(g)}>Löschen</ll-button>`,
          }))}>
        </ll-table>
        <p class="muted">Verfügbare Upstream-IDs: ${(this.upstreams || []).map((u) => u.id).join(', ') || '–'}</p>
      </ll-card>
    `;
  }

  renderPrices() {
    return html`
      <ll-card heading="Preis setzen (pro 1M Tokens)">
        <form class="inline" @submit=${this.setPrice}>
          <ll-input label="Modell" @ll-input=${(e) => (this.newPrice = { ...this.newPrice, model: e.detail })}></ll-input>
          <ll-input label="Prompt / 1M" @ll-input=${(e) => (this.newPrice = { ...this.newPrice, promptPer1m: e.detail })}></ll-input>
          <ll-input label="Completion / 1M" @ll-input=${(e) => (this.newPrice = { ...this.newPrice, completionPer1m: e.detail })}></ll-input>
          <ll-button type="primary" submit>Speichern</ll-button>
        </form>
      </ll-card>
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

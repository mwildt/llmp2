import { LitElement, html, css } from 'lit';
import '@llmp2/design-system';
import { api } from './api.js';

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
    pre { background: var(--ll-bg); padding: 0.75rem; border-radius: var(--ll-radius);
      border: 1px solid var(--ll-border); font-size: 0.8rem; overflow: auto; }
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
      providers: () => api('/api/admin/providers').then((v) => (this.providers = v)),
      models: () => api('/api/admin/models').then((v) => (this.models = v)),
      vms: () => api('/api/admin/virtual-models').then((v) => (this.virtualModels = v)),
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
        allowed_groups: (this.newVM.groups || '').split(',').map((x) => x.trim()).filter(Boolean).length
          ? (this.newVM.groups || '').split(',').map((x) => x.trim()).filter(Boolean)
          : ['*'],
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
        allowed_groups: (this.newModel.groups || '').split(',').map((x) => x.trim()).filter(Boolean).length
          ? (this.newModel.groups || '').split(',').map((x) => x.trim()).filter(Boolean)
          : ['*'],
      }) });
      this.resetModelForm();
      await this.load();
    } catch (err) { this.error = err.message; }
  }

  async editModel(m) {
    const groups = prompt('Gruppen (Komma, * = alle):', (m.allowed_groups || []).join(', '));
    if (groups === null) return;
    await api('/api/admin/models/' + m.id, { method: 'PUT', body: JSON.stringify({
      upstream_model: m.upstream_model,
      public_name: m.public_name,
      allowed_groups: groups.split(',').map((x) => x.trim()).filter(Boolean),
    }) }).catch(() => {});
    await this.load();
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
    const tab = (id, label) => html`<button active=${this.tab === id ? '' : undefined} @click=${() => (this.tab = id)}>${label}</button>`;
    return html`
      <ll-nav email=${this.user?.email || ''} ?isAdmin=${true} current="/admin"
        @ll-logout=${() => this.logout()}></ll-nav>
      <div class="tabs">${tab('users', 'Users')}${tab('providers', 'Provider')}${tab('models', 'Modelle')}${tab('vm', 'Router')}${tab('prices', 'Preise')}${tab('audit', 'Audit')}</div>
      <div class="content">
        ${this.error ? html`<div class="error">${this.error}</div>` : ''}
        ${this.tab === 'users' ? this.renderUsers() : ''}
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

  renderProviders() {
    return html`
      <ll-card heading="Provider">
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
      </ll-card>
      <ll-card heading="Provider (Übersicht)">
        <ll-table
          .columns=${[{ key: 'name', label: 'Name' }, { key: 'slug', label: 'Kürzel' }, { key: 'base_url', label: 'Base-URL' },
                      { key: 'key', label: 'Auth-Key' }, { key: 'rpm', label: 'RPM' }, { key: 'status', label: 'Status' }, { key: 'actions', label: '' }]}
          .rows=${(this.providers || []).map((p) => ({
            name: p.name, slug: p.slug, base_url: p.base_url,
            key: p.api_key_set ? 'gesetzt' : '–',
            rpm: p.rpm || '∞',
            status: p.enabled ? 'aktiv' : 'deaktiviert',
            actions: html`<ll-button @ll-click=${() => this.toggleProvider(p)}>${p.enabled ? 'Deaktivieren' : 'Aktivieren'}</ll-button>
              <ll-button type="danger" @ll-click=${() => this.deleteProvider(p)}>Löschen</ll-button>`,
          }))}>
        </ll-table>
      </ll-card>
    `;
  }

  renderModels() {
    return html`
      <ll-card heading="Modell onboarden">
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
          <ll-input label="Gruppen (Komma, leer = alle)" @ll-input=${(e) => (this.newModel = { ...this.newModel, groups: e.detail })}></ll-input>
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
      </ll-card>
      <ll-card heading="Modelle (Übersicht)">
        <ll-table
          .columns=${[{ key: 'public_name', label: 'Öffentlicher Name' }, { key: 'upstream_model', label: 'Upstream-Modell' },
                      { key: 'provider', label: 'Provider' }, { key: 'groups', label: 'Gruppen' }, { key: 'status', label: 'Status' }, { key: 'actions', label: '' }]}
          .rows=${(this.models || []).map((m) => ({
            public_name: m.public_name,
            upstream_model: m.upstream_model,
            provider: (this.providers || []).find((p) => p.id === m.provider_id)?.name || m.provider_id,
            groups: (m.allowed_groups || []).join(', '),
            status: m.enabled ? 'aktiv' : 'deaktiviert',
            actions: html`<ll-button @ll-click=${() => this.editModel(m)}>Gruppen</ll-button>
              <ll-button type="danger" @ll-click=${() => this.deleteModel(m)}>Löschen</ll-button>`,
          }))}>
        </ll-table>
        <p class="muted">Nutzer erhalten Gruppen über die Authority <code>group:&lt;name&gt;</code> (im Tab Users pflegbar); <code>*</code> gibt ein Modell für alle frei.</p>
      </ll-card>
    `;
  }

  renderVMs() {
    return html`
      <ll-card heading="Router (virtuelles Modell)">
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
              <ll-input label="Gruppen (Komma, leer = alle)" @ll-input=${(e) => (this.newVM = { ...this.newVM, groups: e.detail })}></ll-input>
              <ll-button type="primary" submit>Anlegen</ll-button>
            </form>
            <div class="card-actions">
              <ll-button type="danger" @ll-click=${() => { this.showVMForm = false; this.newVM = {}; } }>Abbrechen</ll-button>
            </div>`
          : html`<div class="card-actions">
              <ll-button type="primary" @ll-click=${() => (this.showVMForm = true)}>+ Router anlegen</ll-button>
            </div>`}
      </ll-card>
      <ll-card heading="Router (Übersicht)">
        <ll-table
          .columns=${[{ key: 'public_name', label: 'Name' }, { key: 'members', label: 'Mitglieder' }, { key: 'groups', label: 'Gruppen' }, { key: 'status', label: 'Status' }, { key: 'actions', label: '' }]}
          .rows=${(this.virtualModels || []).map((vm) => ({
            public_name: vm.public_name,
            members: (vm.members || []).map((mid) => (this.models || []).find((m) => m.id === mid)?.public_name || mid).join(', '),
            groups: (vm.allowed_groups || []).join(', '),
            status: vm.enabled ? 'aktiv' : 'deaktiviert',
            actions: html`<ll-button type="danger" @ll-click=${() => this.deleteVM(vm)}>Löschen</ll-button>`,
          }))}>
        </ll-table>
        <p class="muted">Ein Router bündelt mehrere Modelle unter einem öffentlichen Namen: Round-Robin-Verteilung, bei Ausfall (Fehler/429/5xx) Failover auf das nächste Modell, max. 3 Versuche.</p>
      </ll-card>
    `;
  }

  renderPrices() {
    return html`
      <ll-card heading="Preis setzen (pro 1M Tokens)">
        <form class="grid" @submit=${this.setPrice}>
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

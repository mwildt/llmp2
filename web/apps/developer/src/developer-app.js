import { LitElement, html, css } from 'lit';
import { hasAdminAuthority } from '@llmp2/design-system';
import '@llmp2/design-system';
class DeveloperApp extends LitElement {
  static properties = {
    user: { type: Object },
    keys: { type: Array },
    newKey: { type: Object },   // {key, prefix} nach Erstellung
    keyName: { type: String },
    models: { type: Array },
    availableModels: { type: Array },
    keyModels: { type: Array },
    keyExpiry: { type: String },
    keyRPM: { type: String },
    keyTPM: { type: String },
    selectedKey: { type: String },
    testModel: { type: String },
    testPrompt: { type: String },
    testOutput: { type: String },
    error: { type: String },
    ready: { type: Boolean },
  };



  static styles = css`
    :host { display: block; min-height: 100vh; background: var(--ll-bg); }
    .grid { display: grid; grid-template-columns: 1fr 1fr; gap: 1.25rem; padding: 1.5rem; max-width: 1200px; margin: 0 auto; }
    .secret { background: var(--ll-surface-2); padding: 0.75rem; border-radius: var(--ll-radius);
      font-family: monospace; word-break: break-all; margin: 0.75rem 0; border: 1px dashed var(--ll-warning); }
    form { display: grid; gap: 0.5rem; }
    .row { display: flex; gap: 0.5rem; align-items: center; flex-wrap: wrap; }
    .models { display: grid; gap: 0.35rem; max-height: 12rem; overflow: auto; padding: 0.5rem; border: 1px solid var(--ll-border); border-radius: var(--ll-radius); }
    .models label { display: flex; gap: 0.5rem; align-items: center; }
    select { background: var(--ll-bg); color: var(--ll-text); border: 1px solid var(--ll-border);
      border-radius: var(--ll-radius); padding: 0.5rem; }
    .out { background: var(--ll-bg); border: 1px solid var(--ll-border); border-radius: var(--ll-radius);
      padding: 0.75rem; min-height: 3rem; white-space: pre-wrap; font-size: 0.9rem; margin-top: 0.75rem; }
    .error { color: var(--ll-danger); font-size: 0.85rem; margin-top: 0.5rem; }
    .muted { color: var(--ll-text-muted); font-size: 0.85rem; }
    .boot { display: flex; align-items: center; justify-content: center; gap: 0.75rem;
      min-height: 100vh; color: var(--ll-text-muted); font-size: 0.9rem; }
    .boot .dot { width: 0.6rem; height: 0.6rem; border-radius: 50%; background: var(--ll-primary);
      animation: ll-pulse 1s ease-in-out infinite; }
    @keyframes ll-pulse { 0%, 100% { opacity: 0.25; } 50% { opacity: 1; } }
  `;

  async connectedCallback() {
    super.connectedCallback();
    try {
      this.user = await api('/api/me');
      this.ready = true;
      await this.refreshKeys();
      await this.refreshAvailableModels();
      await this.refreshModels();
    } catch {}
  }

  async refreshKeys() { this.keys = await api('/api/keys'); }
  async refreshAvailableModels() {
    const body = await api('/api/models');
    this.availableModels = body.models || [];
    if (!this.keyModels) this.keyModels = [...this.availableModels];
  }
  async refreshModels() {
    if (!this.selectedKey) return;
    const res = await fetch('/v1/models', { credentials: 'same-origin',
      headers: { Authorization: 'Bearer ' + this.selectedKey } });
    if (!res.ok) { this.models = []; return; }
    const body = await res.json();
    this.models = (body.data || []).map((m) => m.id);
    if (this.models.length && !this.models.includes(this.testModel)) this.testModel = this.models[0];
  }

  async createKey(e) {
    e.preventDefault();
    this.error = '';
    try {
      const rpm = Number(this.keyRPM || 0);
      const tpm = Number(this.keyTPM || 0);
      if (!Number.isInteger(rpm) || rpm < 0 || !Number.isInteger(tpm) || tpm < 0) {
        throw new Error('RPM und TPM müssen nicht-negative Ganzzahlen sein.');
      }
      const selected = this.keyModels || [];
      if (this.availableModels?.length && selected.length === 0) {
        throw new Error('Bitte mindestens ein Modell auswählen oder alle Modelle belassen.');
      }
      const allSelected = selected.length === (this.availableModels || []).length;
      const expiresAt = this.keyExpiry ? new Date(this.keyExpiry).toISOString() : null;
      this.newKey = await api('/api/keys', { method: 'POST', body: JSON.stringify({
        name: this.keyName,
        models: allSelected ? [] : selected,
        expires_at: expiresAt,
        rpm,
        tpm,
      }) });
      this.keyName = '';
      this.keyExpiry = '';
      this.keyRPM = '';
      this.keyTPM = '';
      this.keyModels = [...(this.availableModels || [])];
      await this.refreshKeys();
    } catch (err) { this.error = err.message; }
  }

  toggleKeyModel(model, checked) {
    const selected = new Set(this.keyModels || []);
    if (checked) selected.add(model); else selected.delete(model);
    this.keyModels = [...selected];
  }

  async revoke(id) {
    await api('/api/keys/' + id, { method: 'DELETE' }).catch(() => {});
    await this.refreshKeys();
  }

  useKey(k) {
    this.selectedKey = '';
    this.requestUpdate();
    // plaintext is only available right after creation
    this.selectedKey = this.newKey && this.newKey.id === k.id ? this.newKey.key : '';
    this.testOutput = '';
  }

  async sendTest(e) {
    e.preventDefault();
    this.error = '';
    this.testOutput = '';
    try {
      const res = await fetch('/v1/chat/completions', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', Authorization: 'Bearer ' + this.selectedKey },
        body: JSON.stringify({
          model: this.testModel,
          stream: true,
          stream_options: { include_usage: true },
          messages: [{ role: 'user', content: this.testPrompt || 'Sag kurz Hallo.' }],
        }),
      });
      if (!res.ok) {
        const body = await res.text().catch(() => '');
        let msg = 'HTTP ' + res.status;
        try {
          const err = JSON.parse(body)?.error;
          if (err?.message) msg += ' – ' + err.message;
        } catch { if (body) msg += ' – ' + body.slice(0, 200); }
        throw new Error(msg);
      }
      // read SSE stream
      const reader = res.body.getReader();
      const dec = new TextDecoder();
      let buf = '';
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        buf += dec.decode(value, { stream: true });
        const parts = buf.split('\n\n');
        buf = parts.pop();
        for (const part of parts) {
          const line = part.trim();
          if (!line.startsWith('data:')) continue;
          const data = line.slice(5).trim();
          if (data === '[DONE]') continue;
          try {
            const json = JSON.parse(data);
            const delta = json.choices?.[0]?.delta?.content;
            if (delta) this.testOutput = (this.testOutput || '') + delta;
          } catch {}
        }
      }
    } catch (err) { this.error = err.message; }
  }

  async logout() {
    await api('/api/logout', { method: 'POST' }).catch(() => {});
    window.location.href = '/';
  }

  render() {
    if (!this.ready) return html`<div class="boot"><span class="dot"></span>Session wird geprüft…</div>`;

    const admin = this.user && hasAdminAuthority(this.user.authorities);
    return html`
      <ll-nav email=${this.user?.email || ''} ?isAdmin=${!!admin} current="/developer"
        @ll-logout=${() => this.logout()}></ll-nav>
      <div class="grid">
        <ll-card heading="API-Keys">
          <form @submit=${this.createKey}>
            <ll-input label="Name" value=${this.keyName || ''}
              @ll-input=${(e) => (this.keyName = e.detail)}></ll-input>
            <span class="muted">Modelle (Standard: alle erlaubten)</span>
            <div class="models">
              ${(this.availableModels || []).map((model) => html`<label>
                <input type="checkbox" .checked=${(this.keyModels || []).includes(model)}
                  @change=${(e) => this.toggleKeyModel(model, e.target.checked)} />${model}
              </label>`)}
              ${!(this.availableModels || []).length ? html`<span class="muted">Keine Modelle freigegeben.</span>` : ''}
            </div>
            <ll-input label="Ablaufdatum (optional)" type="datetime-local" value=${this.keyExpiry || ''}
              @ll-input=${(e) => (this.keyExpiry = e.detail)}></ll-input>
            <div class="row">
              <ll-input label="RPM (0 = unbegrenzt)" type="number" value=${this.keyRPM || ''}
                @ll-input=${(e) => (this.keyRPM = e.detail)}></ll-input>
              <ll-input label="TPM (0 = unbegrenzt)" type="number" value=${this.keyTPM || ''}
                @ll-input=${(e) => (this.keyTPM = e.detail)}></ll-input>
            </div>
            <ll-button type="primary" submit>Key erstellen</ll-button>
          </form>
          ${this.error ? html`<div class="error">${this.error}</div>` : ''}
          ${this.newKey ? html`<div class="secret">${this.newKey.key}<br />
            <span class="muted">Nur jetzt sichtbar – bitte kopieren.</span></div>` : ''}
          <ll-table style="margin-top:1rem"
            .columns=${[
      { key: 'name', label: 'Name' },
      { key: 'prefix', label: 'Präfix' },
      { key: 'status', label: 'Status' },
      { key: 'action', label: '' },
    ]}
            .rows=${(this.keys || []).map((k) => ({
      name: k.name,
      prefix: 'sk-llmp2-' + k.prefix + '-…',
      status: k.revoked ? 'widerrufen' : 'aktiv',
      action: k.revoked ? '' : html`<ll-button type="danger" @ll-click=${() => this.revoke(k.id)}>Widerrufen</ll-button>`,
    }))}>
          </ll-table>
        </ll-card>

        <ll-card heading="Chat-Test">
          <p class="muted">Zum Testen den Klartext eines soeben erstellten Keys verwenden.</p>
          <form @submit=${this.sendTest}>
            <div class="row">
              <ll-input label="API-Key" .value=${this.selectedKey || ''}
                @ll-input=${(e) => (this.selectedKey = e.detail)}></ll-input>
            </div>
            <div class="row">
              <ll-select label="Modell"
                .options=${(this.models || []).map((m) => ({ value: m, label: m }))}
                .value=${this.testModel || ''} placeholder=${this.selectedKey ? 'Modell wählen…' : 'Zuerst API-Key eingeben'}
                ?disabled=${!(this.models || []).length}
                @ll-change=${(e) => (this.testModel = e.detail)}></ll-select>
              <ll-button @ll-click=${() => this.refreshModels()}>Modelle laden</ll-button>
            </div>
            <ll-input label="Prompt" value=${this.testPrompt || ''}
              @ll-input=${(e) => (this.testPrompt = e.detail)}></ll-input>
            <ll-button type="primary" submit>Senden</ll-button>
          </form>
          <div class="out">${this.testOutput || '…'}</div>
        </ll-card>
      </div>
    `;
  }
}

import { api } from './api.js';
customElements.define('ll-developer-app', DeveloperApp);

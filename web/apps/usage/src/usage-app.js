import { LitElement, html, css } from 'lit';
import '@llmp2/design-system';
import { api, hasAuthority } from './api.js';

class UsageApp extends LitElement {
  static properties = {
    user: { type: Object },
    bucket: { type: String },
    aggregates: { type: Array },
    error: { type: String },
  };

  static styles = css`
    :host { display: block; min-height: 100vh; background: var(--ll-bg); }
    .content { padding: 1.5rem; max-width: 1200px; margin: 0 auto; display: grid; gap: 1.25rem; }
    .controls { display: flex; gap: 0.5rem; align-items: center; flex-wrap: wrap; }
    select { background: var(--ll-surface); color: var(--ll-text); border: 1px solid var(--ll-border);
      border-radius: var(--ll-radius); padding: 0.4rem; }
    .chart { display: grid; gap: 0.4rem; }
    .bar-row { display: grid; grid-template-columns: 220px 1fr 120px; gap: 0.75rem; align-items: center; font-size: 0.85rem; }
    .bar { height: 1.1rem; background: var(--ll-primary); border-radius: 4px; min-width: 2px; }
    .label { color: var(--ll-text-muted); overflow: hidden; text-overflow: ellipsis; }
    .value { text-align: right; }
    .empty { color: var(--ll-text-muted); }
    .error { color: var(--ll-danger); font-size: 0.85rem; }
  `;

  constructor() {
    super();
    this.bucket = 'day';
  }

  async connectedCallback() {
    super.connectedCallback();
    try {
      this.user = await api('/api/me');
      await this.refresh();
    } catch {}
  }

  async refresh() {
    try {
      const body = await api('/api/stats?bucket=' + this.bucket);
      this.aggregates = body.aggregates || [];
      this.error = '';
    } catch (err) { this.error = err.message; }
  }

  async logout() {
    await api('/api/logout', { method: 'POST' }).catch(() => {});
    window.location.href = '/';
  }

  barChart(title, valueFn, formatFn) {
    const rows = this.aggregates || [];
    const max = Math.max(...rows.map(valueFn), 1);
    return html`<ll-card heading=${title}>
      ${rows.length === 0
        ? html`<p class="empty">Keine Daten im Zeitraum.</p>`
        : html`<div class="chart">
            ${rows.map((a) => html`<div class="bar-row">
              <span class="label">${a.bucket.slice(0, 16)} · ${a.model} · ${a.key_id}</span>
              <div class="bar" style="width: ${Math.max((valueFn(a) / max) * 100, 1)}%"></div>
              <span class="value">${formatFn(a)}</span>
            </div>`)}
          </div>`}
    </ll-card>`;
  }

  render() {
    const admin = this.user && hasAuthority(this.user.authorities, 'stats', 'all');
    const fmtInt = (a) => a.total_tokens.toLocaleString('de-DE') + ' Tok';
    const fmtCost = (a) => (a.cost || 0).toFixed(4);
    const fmtLat = (a) => a.avg_latency_ms + ' ms';
    return html`
      <ll-nav email=${this.user?.email || ''} ?isAdmin=${!!(this.user && hasAuthority(this.user.authorities, 'admin', '*'))}
        current="/usage" @ll-logout=${() => this.logout()}></ll-nav>
      <div class="content">
        <div class="controls">
          <select @change=${(e) => { this.bucket = e.target.value; this.refresh(); }}>
            ${['hour', 'day', 'week', 'month'].map((b) =>
              html`<option value=${b} ?selected=${b === this.bucket}>${b}</option>`)}
          </select>
          <ll-button @ll-click=${() => this.refresh()}>Aktualisieren</ll-button>
          <span style="color: var(--ll-text-muted); font-size:0.85rem">
            ${admin ? 'Alle User' : 'Nur eigene Daten'}
          </span>
        </div>
        ${this.error ? html`<div class="error">${this.error}</div>` : ''}
        ${this.barChart('Tokens (total)', (a) => a.total_tokens, fmtInt)}
        ${this.barChart('Kosten', (a) => a.cost || 0, fmtCost)}
        ${this.barChart('Latenz (Ø pro Request)', (a) => a.avg_latency_ms, fmtLat)}
      </div>
    `;
  }
}
customElements.define('ll-usage-app', UsageApp);

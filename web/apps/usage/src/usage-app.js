import { LitElement, html, css } from 'lit';
import { hasAdminAuthority, hasAuthority } from '@llmp2/design-system';
import '@llmp2/design-system';
import { api } from './api.js';

const PALETTE = ['#6c8cff', '#5fd39a', '#ffc46c', '#ff6c6c', '#b78cff', '#6cd9e8', '#e86cb7', '#a3ff6c'];

const DIMENSIONS = [
  { value: 'model', label: 'Modell' },
  { value: 'user', label: 'User' },
  { value: 'provider', label: 'Provider' },
];
const BUCKETS = [
  { value: 'hour', label: 'Stunde' },
  { value: 'day', label: 'Tag' },
  { value: 'week', label: 'Woche' },
  { value: 'month', label: 'Monat' },
];
const RANGES = [
  { value: '1', label: '24 Stunden' },
  { value: '7', label: '7 Tage' },
  { value: '30', label: '30 Tage' },
  { value: '90', label: '90 Tage' },
];
const METRICS = [
  { value: 'total_tokens', label: 'Tokens (total)' },
  { value: 'prompt_tokens', label: 'Tokens (Eingabe)' },
  { value: 'completion_tokens', label: 'Tokens (Ausgabe)' },
  { value: 'requests', label: 'Requests' },
  { value: 'cost', label: 'Kosten' },
  { value: 'avg_latency_ms', label: 'Latenz Ø (ms)' },
  { value: 'errors', label: 'Fehler' },
];

class UsageApp extends LitElement {
  static properties = {
    user: { type: Object },
    dim: { type: String },
    bucket: { type: String },
    range: { type: String },
    metric: { type: String },
    aggregates: { type: Array },
    error: { type: String },
    ready: { type: Boolean },
  };



  static styles = css`
    :host { display: block; min-height: 100vh; background: var(--ll-bg); }
    .content { padding: 1.5rem; max-width: 1200px; margin: 0 auto; display: grid; gap: 1.25rem; }
    .controls { display: grid; grid-template-columns: repeat(auto-fit, minmax(180px, 1fr)); gap: 0.75rem; }
    .chart-card { background: var(--ll-surface); border: 1px solid var(--ll-border); border-radius: var(--ll-radius); padding: 1.25rem; }
    .chart-wrap { position: relative; height: 380px; }
    .summary { display: grid; grid-template-columns: repeat(auto-fit, minmax(150px, 1fr)); gap: 0.75rem; }
    .kpi { background: var(--ll-surface); border: 1px solid var(--ll-border); border-radius: var(--ll-radius); padding: 0.9rem 1rem; }
    .kpi .label { color: var(--ll-text-muted); font-size: 0.8rem; }
    .kpi .value { font-size: 1.35rem; font-weight: 600; margin-top: 0.2rem; }
    .error { color: var(--ll-danger); font-size: 0.85rem; }
    .muted { color: var(--ll-text-muted); font-size: 0.85rem; }
    table { width: 100%; border-collapse: collapse; font-size: 0.9rem; }
    th, td { text-align: right; padding: 0.5rem 0.75rem; border-bottom: 1px solid var(--ll-border); }
    th:first-child, td:first-child { text-align: left; }
    th { color: var(--ll-text-muted); font-weight: 500; }
    tr:hover td { background: var(--ll-surface-2); }
    .boot { display: flex; align-items: center; justify-content: center; gap: 0.75rem;
      min-height: 100vh; color: var(--ll-text-muted); font-size: 0.9rem; }
    .boot .dot { width: 0.6rem; height: 0.6rem; border-radius: 50%; background: var(--ll-primary);
      animation: ll-pulse 1s ease-in-out infinite; }
    @keyframes ll-pulse { 0%, 100% { opacity: 0.25; } 50% { opacity: 1; } }
  `;

  constructor() {
    super();
    this.dim = 'model';
    this.bucket = 'day';
    this.range = '7';
    this.metric = 'total_tokens';
    this.aggregates = [];
  }

  async connectedCallback() {
    super.connectedCallback();
    try {
      this.user = await api('/api/me');
      this.ready = true;
      await this.refresh();
    } catch {}
  }

  async refresh() {
    try {
      const since = new Date(Date.now() - Number(this.range) * 24 * 3600 * 1000).toISOString();
      const body = await api(`/api/stats?dim=${this.dim}&bucket=${this.bucket}&since=${encodeURIComponent(since)}`);
      this.aggregates = body.aggregates || [];
      this.error = '';
      this.renderChart();
    } catch (err) {
      this.error = err.message;
    }
  }

  updated(changed) {
    if (changed.has('aggregates') || changed.has('metric')) this.renderChart();
  }

  // build labels (buckets) and one dataset per dimension value
  chartData() {
    const labelFmt = {
      hour: (d) => new Date(d).toLocaleString('de-DE', { day: '2-digit', month: '2-digit', hour: '2-digit' }) + ' Uhr',
      day: (d) => new Date(d).toLocaleDateString('de-DE'),
      week: (d) => 'KW ' + new Date(d).toLocaleDateString('de-DE', { week: '2-digit' }) + ' · ' + new Date(d).toLocaleDateString('de-DE'),
      month: (d) => new Date(d).toLocaleDateString('de-DE', { month: 'long', year: 'numeric' }),
    }[this.bucket] || ((d) => new Date(d).toLocaleString('de-DE'));

    const buckets = [...new Set(this.aggregates.map((a) => a.bucket))].sort();
    const dims = [...new Set(this.aggregates.map((a) => a.dim))];
    const datasets = dims.map((dim, i) => {
      const byBucket = new Map(this.aggregates.filter((a) => a.dim === dim).map((a) => [a.bucket, a]));
      return {
        label: dim,
        data: buckets.map((b) => byBucket.get(b)?.[this.metric] ?? 0),
        borderColor: PALETTE[i % PALETTE.length],
        backgroundColor: PALETTE[i % PALETTE.length] + '33',
        fill: true,
        tension: 0.3,
        pointRadius: 2.5,
      };
    });
    return { labels: buckets.map(labelFmt), datasets };
  }

  renderChart() {
    const canvas = this.renderRoot.querySelector('canvas');
    if (!canvas || typeof Chart === 'undefined') return;
    const data = this.chartData();
    const metricLabel = METRICS.find((m) => m.value === this.metric)?.label || this.metric;
    if (this._chart) this._chart.destroy();
    this._chart = new Chart(canvas, {
      type: 'line',
      data,
      options: {
        responsive: true,
        maintainAspectRatio: false,
        interaction: { mode: 'index', intersect: false },
        plugins: {
          legend: { labels: { color: '#e8ebf0' } },
          tooltip: { callbacks: { title: (items) => metricLabel + ' – ' + items[0].label } },
        },
        scales: {
          x: { ticks: { color: '#9aa3b2', maxRotation: 0, autoSkipPadding: 12 }, grid: { color: '#2a304033' } },
          y: { ticks: { color: '#9aa3b2' }, grid: { color: '#2a304066' }, beginAtZero: true },
        },
      },
    });
  }

  // summary over the whole range per dimension value
  summary() {
    const map = new Map();
    for (const a of this.aggregates) {
      const s = map.get(a.dim) || { requests: 0, total_tokens: 0, cost: 0, errors: 0 };
      s.requests += a.requests;
      s.total_tokens += a.total_tokens;
      s.cost += a.cost || 0;
      s.errors += a.errors;
      map.set(a.dim, s);
    }
    return [...map.entries()].sort((x, y) => y[1].total_tokens - x[1].total_tokens);
  }

  fmt(n) {
    if (this.metric === 'cost') return (n || 0).toFixed(4);
    return (n || 0).toLocaleString('de-DE');
  }

  async logout() {
    await api('/api/logout', { method: 'POST' }).catch(() => {});
    window.location.href = '/';
  }

  render() {
    if (!this.ready) return html`<div class="boot"><span class="dot"></span>Session wird geprüft…</div>`;

    const isAdmin = this.user && hasAdminAuthority(this.user.authorities);
    const seeAll = this.user && hasAuthority(this.user.authorities, 'stats', 'all');
    const summary = this.summary();
    const sum = summary.reduce((acc, [, s]) => ({
      requests: acc.requests + s.requests,
      total_tokens: acc.total_tokens + s.total_tokens,
      cost: acc.cost + s.cost,
      errors: acc.errors + s.errors,
    }), { requests: 0, total_tokens: 0, cost: 0, errors: 0 });

    return html`
      <ll-nav email=${this.user?.email || ''} ?isAdmin=${!!isAdmin} current="/usage"
        @ll-logout=${() => this.logout()}></ll-nav>
      <div class="content">
        <div class="controls">
          <ll-select label="Gruppierung" .options=${DIMENSIONS} .value=${this.dim}
            @ll-change=${(e) => { this.dim = e.detail; this.refresh(); }}></ll-select>
          <ll-select label="Intervall" .options=${BUCKETS} .value=${this.bucket}
            @ll-change=${(e) => { this.bucket = e.detail; this.refresh(); }}></ll-select>
          <ll-select label="Zeitraum" .options=${RANGES} .value=${this.range}
            @ll-change=${(e) => { this.range = e.detail; this.refresh(); }}></ll-select>
          <ll-select label="Metrik" .options=${METRICS} .value=${this.metric}
            @ll-change=${(e) => { this.metric = e.detail; }}></ll-select>
        </div>
        <p class="muted">${seeAll ? 'Alle User' : 'Nur eigene Daten'} · Requests mit Client-Abbruch zählen als Fehler (499)</p>
        ${this.error ? html`<div class="error">${this.error}</div>` : ''}
        <div class="summary">
          <div class="kpi"><div class="label">Requests</div><div class="value">${sum.requests.toLocaleString('de-DE')}</div></div>
          <div class="kpi"><div class="label">Tokens</div><div class="value">${sum.total_tokens.toLocaleString('de-DE')}</div></div>
          <div class="kpi"><div class="label">Kosten</div><div class="value">${sum.cost.toFixed(4)}</div></div>
          <div class="kpi"><div class="label">Fehler</div><div class="value">${sum.errors.toLocaleString('de-DE')}</div></div>
        </div>
        <div class="chart-card">
          <div class="chart-wrap"><canvas></canvas></div>
        </div>
        <ll-card heading="Auswertung je ${DIMENSIONS.find((d) => d.value === this.dim)?.label}">
          <table>
            <thead><tr>
              <th>${DIMENSIONS.find((d) => d.value === this.dim)?.label}</th>
              <th>Requests</th><th>Tokens</th><th>Kosten</th><th>Fehler</th>
            </tr></thead>
            <tbody>
              ${summary.map(([dim, s]) => html`<tr>
                <td>${dim}</td>
                <td>${s.requests.toLocaleString('de-DE')}</td>
                <td>${s.total_tokens.toLocaleString('de-DE')}</td>
                <td>${s.cost.toFixed(4)}</td>
                <td>${s.errors.toLocaleString('de-DE')}</td>
              </tr>`)}
              ${summary.length === 0 ? html`<tr><td colspan="5" class="muted">Keine Daten im Zeitraum.</td></tr>` : ''}
            </tbody>
          </table>
        </ll-card>
      </div>
    `;
  }
}
customElements.define('ll-usage-app', UsageApp);

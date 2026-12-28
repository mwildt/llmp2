import { LitElement, html, css } from 'lit';
import { baseStyles } from '../tokens.js';

// Minimal table molecule: headers via property, rows as nested <tr> slotted
// into a hidden template is overkill; we accept data-driven rows instead.
export class LlTable extends LitElement {
  static properties = {
    columns: { type: Array }, // [{key, label}]
    rows: { type: Array },    // [{key: value, ...}]
  };
  static styles = [baseStyles, css`
    table { width: 100%; border-collapse: collapse; font-size: 0.9rem; }
    th, td { text-align: left; padding: 0.5rem 0.75rem; border-bottom: 1px solid var(--ll-border); }
    th { color: var(--ll-text-muted); font-weight: 500; }
    tr:hover td { background: var(--ll-surface-2); }
    td::slotted(*) { color: inherit; }
  `];
  render() {
    return html`<table>
      <thead><tr>${(this.columns || []).map((c) => html`<th>${c.label}</th>`)}</tr></thead>
      <tbody>${(this.rows || []).map((row, i) => html`<tr>
        ${(this.columns || []).map((c) => html`<td>${row[c.key] ?? ''}</td>`)}
      </tr>`)}</tbody>
    </table>`;
  }
}
customElements.define('ll-table', LlTable);

import { LitElement, html, css } from 'lit';
import { baseStyles } from '../tokens.js';

// Select atom matching ll-input styling. Options: [{value, label}].
export class LlSelect extends LitElement {
  static properties = {
    label: { type: String },
    options: { type: Array },
    value: { type: String },
    placeholder: { type: String },
    disabled: { type: Boolean },
  };
  static styles = [baseStyles, css`
    label { display: block; margin-bottom: 0.25rem; color: var(--ll-text-muted); font-size: 0.85rem; }
    select {
      width: 100%;
      background: var(--ll-bg);
      color: var(--ll-text);
      border: 1px solid var(--ll-border);
      border-radius: var(--ll-radius);
      padding: 0.5rem 0.75rem;
      cursor: pointer;
    }
    select:focus { outline: 1px solid var(--ll-primary); }
    select:disabled { opacity: 0.5; cursor: not-allowed; }
  `];
  render() {
    return html`<label>${this.label}</label>
      <select .value=${this.value || ''} ?disabled=${this.disabled}
        @change=${(e) => {
          this.value = e.target.value;
          this.dispatchEvent(new CustomEvent('ll-change', { detail: this.value, bubbles: true, composed: true }));
        }}>
        ${this.placeholder ? html`<option value="">${this.placeholder}</option>` : ''}
        ${(this.options || []).map((o) => html`<option value=${o.value} ?selected=${o.value === this.value}>${o.label ?? o.value}</option>`)}
      </select>`;
  }
}
customElements.define('ll-select', LlSelect);

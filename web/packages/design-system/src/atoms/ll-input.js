import { LitElement, html, css } from 'lit';
import { baseStyles } from '../tokens.js';

export class LlInput extends LitElement {
  static properties = {
    label: { type: String },
    type: { type: String },
    value: { type: String },
    placeholder: { type: String },
  };
  static styles = [baseStyles, css`
    label { display: block; margin-bottom: 0.25rem; color: var(--ll-text-muted); font-size: 0.85rem; }
    input {
      width: 100%;
      background: var(--ll-bg);
      color: var(--ll-text);
      border: 1px solid var(--ll-border);
      border-radius: var(--ll-radius);
      padding: 0.5rem 0.75rem;
    }
    input:focus { outline: 1px solid var(--ll-primary); }
  `];
  render() {
    return html`<label>${this.label}</label>
      <input type=${this.type || 'text'} .value=${this.value || ''} placeholder=${this.placeholder || ''}
        @input=${(e) => { this.value = e.target.value; this.dispatchEvent(new CustomEvent('ll-input', { detail: this.value, bubbles: true, composed: true })); }} />`;
  }
}
customElements.define('ll-input', LlInput);

import { LitElement, html, css } from 'lit';
import { baseStyles } from '../tokens.js';

export class LlButton extends LitElement {
  static properties = {
    type: { type: String }, // primary | danger | ghost
    disabled: { type: Boolean, reflect: true },
  };
  static styles = [baseStyles, css`
    button {
      background: var(--ll-surface-2);
      color: var(--ll-text);
      border: 1px solid var(--ll-border);
      border-radius: var(--ll-radius);
      padding: 0.5rem 1rem;
      cursor: pointer;
      transition: filter 0.15s;
    }
    button:hover { filter: brightness(1.15); }
    button[type=primary] { background: var(--ll-primary); color: var(--ll-primary-contrast); border-color: transparent; }
    button[type=danger] { background: transparent; color: var(--ll-danger); border-color: var(--ll-danger); }
    button[type=ghost] { background: transparent; }
    button[disabled] { opacity: 0.5; cursor: not-allowed; }
  `];
  render() {
    return html`<button type=${this.type || 'default'} ?disabled=${this.disabled}
      @click=${(e) => { if (!this.disabled) this.dispatchEvent(new CustomEvent('ll-click', { bubbles: true, composed: true })); }}>
      <slot></slot>
    </button>`;
  }
}
customElements.define('ll-button', LlButton);

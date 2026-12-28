import { LitElement, html, css } from 'lit';
import { baseStyles } from '../tokens.js';

export class LlButton extends LitElement {
  static properties = {
    type: { type: String },   // primary | danger | ghost (visual variant)
    disabled: { type: Boolean, reflect: true },
    submit: { type: Boolean }, // triggers the surrounding form's submit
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
    button[data-variant=primary] { background: var(--ll-primary); color: var(--ll-primary-contrast); border-color: transparent; }
    button[data-variant=danger] { background: transparent; color: var(--ll-danger); border-color: var(--ll-danger); }
    button[data-variant=ghost] { background: transparent; }
    button[disabled] { opacity: 0.5; cursor: not-allowed; }
  `];
  render() {
    return html`<button type="button" data-variant=${this.type || 'default'} ?disabled=${this.disabled}
      @click=${(e) => this.handleClick(e)}>
      <slot></slot>
    </button>`;
  }
  handleClick(e) {
    if (this.disabled) return;
    this.dispatchEvent(new CustomEvent('ll-click', { bubbles: true, composed: true }));
    // Shadow-internal buttons have no form association across the shadow
    // boundary; submit buttons therefore trigger the surrounding form
    // explicitly.
    if (this.submit) {
      const form = e.composedPath().find((n) => n instanceof HTMLFormElement);
      if (form) form.requestSubmit();
    }
  }
}
customElements.define('ll-button', LlButton);

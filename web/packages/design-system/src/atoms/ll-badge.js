import { LitElement, html, css } from 'lit';
import { baseStyles } from '../tokens.js';

export class LlBadge extends LitElement {
  static properties = { tone: { type: String } }; // success | danger | warning | muted
  static styles = [baseStyles, css`
    span {
      display: inline-block;
      padding: 0.15rem 0.5rem;
      border-radius: 999px;
      font-size: 0.75rem;
      background: var(--ll-surface-2);
      color: var(--ll-text-muted);
      border: 1px solid var(--ll-border);
    }
    span[tone=success] { color: var(--ll-success); border-color: var(--ll-success); }
    span[tone=danger] { color: var(--ll-danger); border-color: var(--ll-danger); }
    span[tone=warning] { color: var(--ll-warning); border-color: var(--ll-warning); }
  `];
  render() { return html`<span tone=${this.tone || ''}><slot></slot></span>`; }
}
customElements.define('ll-badge', LlBadge);

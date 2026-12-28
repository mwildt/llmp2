import { LitElement, html, css } from 'lit';
import { baseStyles } from '../tokens.js';

export class LlCard extends LitElement {
  static properties = { heading: { type: String } };
  static styles = [baseStyles, css`
    :host { display: block; }
    .card {
      background: var(--ll-surface);
      border: 1px solid var(--ll-border);
      border-radius: var(--ll-radius);
      padding: 1.25rem;
    }
    h3 { margin: 0 0 1rem; font-size: 1rem; }
    ::slotted(*) { color: inherit; }
  `];
  render() {
    return html`<div class="card">${this.heading ? html`<h3>${this.heading}</h3>` : ''}<slot></slot></div>`;
  }
}
customElements.define('ll-card', LlCard);

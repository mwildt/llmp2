import { LitElement, html, css } from 'lit';
import { baseStyles } from '../tokens.js';

// Shared navigation across all apps. Links point at the path prefixes the
// Go backend serves (/, /developer, /admin, /usage).
export class LlNav extends LitElement {
  static properties = {
    email: { type: String },
    isAdmin: { type: Boolean },
    current: { type: String },
  };
  static styles = [baseStyles, css`
    nav {
      display: flex;
      align-items: center;
      gap: 1rem;
      padding: 0.75rem 1.25rem;
      background: var(--ll-surface);
      border-bottom: 1px solid var(--ll-border);
    }
    .brand { font-weight: 700; color: var(--ll-primary); text-decoration: none; }
    a { color: var(--ll-text-muted); text-decoration: none; padding: 0.25rem 0.5rem; border-radius: var(--ll-radius); }
    a:hover, a[active] { color: var(--ll-text); background: var(--ll-surface-2); }
    .spacer { flex: 1; }
    .email { color: var(--ll-text-muted); font-size: 0.85rem; }
    button { background: none; border: 1px solid var(--ll-border); color: var(--ll-text-muted);
      border-radius: var(--ll-radius); padding: 0.3rem 0.75rem; cursor: pointer; }
    button:hover { color: var(--ll-danger); border-color: var(--ll-danger); }
  `];
  render() {
    const link = (href, label) => html`<a href=${href} active=${this.current === href ? '' : undefined}>${label}</a>`;
    return html`<nav>
      <a class="brand" href="/">llmp2</a>
      ${link('/', 'Login')}
      ${link('/developer', 'Developer')}
      ${this.isAdmin ? link('/admin', 'Admin') : ''}
      ${link('/usage', 'Usage')}
      <span class="spacer"></span>
      ${this.email ? html`<span class="email">${this.email}</span>
        <button @click=${() => this.dispatchEvent(new CustomEvent('ll-logout', { bubbles: true, composed: true }))}>Logout</button>` : ''}
    </nav>`;
  }
}
customElements.define('ll-nav', LlNav);

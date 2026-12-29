import { LitElement, html, css } from 'lit';
import { hasAdminAuthority } from '@llmp2/design-system';
import '@llmp2/design-system';
class LoginApp extends LitElement {
  static properties = {
    email: { type: String },
    password: { type: String },
    user: { type: Object },
    error: { type: String },
    busy: { type: Boolean },
    ready: { type: Boolean },
  };



  static styles = css`
    :host { display: block; min-height: 100vh; background: var(--ll-bg); }
    .page { max-width: 420px; margin: 4rem auto; padding: 0 1rem; }
    .error { color: var(--ll-danger); margin-top: 0.75rem; font-size: 0.9rem; }
    form { display: grid; gap: 0.75rem; }
    .info { margin-top: 1.5rem; color: var(--ll-text-muted); font-size: 0.85rem; line-height: 1.6; }
    .info a { color: var(--ll-primary); }
    .chips { display: flex; flex-wrap: wrap; gap: 0.5rem; margin-top: 0.75rem; }
    .boot { display: flex; align-items: center; justify-content: center; gap: 0.75rem;
      min-height: 100vh; color: var(--ll-text-muted); font-size: 0.9rem; }
    .boot .dot { width: 0.6rem; height: 0.6rem; border-radius: 50%; background: var(--ll-primary);
      animation: ll-pulse 1s ease-in-out infinite; }
    @keyframes ll-pulse { 0%, 100% { opacity: 0.25; } 50% { opacity: 1; } }
  `;

  connectedCallback() {
    super.connectedCallback();
    api('/api/me')
        .then((u) => (this.user = u))
        .catch(() => {})
        .finally(() => (this.ready = true));
  }

  async login(e) {
    e.preventDefault();
    this.busy = true;
    this.error = '';
    try {
      this.user = await api('/api/login', {
        method: 'POST',
        body: JSON.stringify({ email: this.email, password: this.password }),
      });
      this.password = '';
    } catch (err) {
      this.error = 'Login fehlgeschlagen';
    } finally {
      this.busy = false;
    }
  }

  async logout() {
    await api('/api/logout', { method: 'POST' }).catch(() => {});
    this.user = null;
  }

  render() {
    if (!this.ready) return html`<div class="boot"><span class="dot"></span>Session wird geprüft…</div>`;

    const admin = this.user && hasAdminAuthority(this.user.authorities);
    return html`
      <ll-nav email=${this.user?.email || ''} ?isAdmin=${!!admin} current="/"
        @ll-logout=${() => this.logout()}></ll-nav>
      <div class="page">
        ${this.user
        ? html`<ll-card heading="Angemeldet">
              <p>Du bist als <strong>${this.user.email}</strong> angemeldet.</p>
              <div class="chips">
                ${(this.user.authorities || []).slice(0, 12).map((a) => html`<ll-badge>${a}</ll-badge>`)}
              </div>
              <div class="info">
                Weiter zu:
                <a href="/developer">Developer</a> ·
                ${admin ? html`<a href="/admin">Admin</a> · ` : ''}
                <a href="/usage">Usage</a>
              </div>
            </ll-card>`
        : html`<ll-card heading="Anmelden">
              <form @submit=${this.login}>
                <ll-input label="E-Mail" value=${this.email || ''}
                  @ll-input=${(e) => (this.email = e.detail)}></ll-input>
                <ll-input label="Passwort" type="password" value=${this.password || ''}
                  @ll-input=${(e) => (this.password = e.detail)}></ll-input>
                <ll-button type="primary" submit ?disabled=${this.busy}>Login</ll-button>
              </form>
              ${this.error ? html`<div class="error">${this.error}</div>` : ''}
            </ll-card>`}
      </div>
    `;
  }
}

import { api } from './api.js';
customElements.define('ll-login-app', LoginApp);

import { css } from 'lit';

// Atomic design tokens. The variables must live at document level (:root),
// because component styles inside shadow roots cannot define them via :root.
// Importing this module injects the global stylesheet once.
const tokenCSS = `:root {
  --ll-bg: #0f1115;
  --ll-surface: #171a21;
  --ll-surface-2: #1e232d;
  --ll-border: #2a3040;
  --ll-text: #e8ebf0;
  --ll-text-muted: #9aa3b2;
  --ll-primary: #6c8cff;
  --ll-primary-contrast: #ffffff;
  --ll-danger: #ff6c6c;
  --ll-success: #5fd39a;
  --ll-warning: #ffc46c;
  --ll-radius: 8px;
  --ll-font: system-ui, -apple-system, "Segoe UI", sans-serif;
}`;

if (typeof document !== 'undefined' && !document.getElementById('ll-token-style')) {
  const style = document.createElement('style');
  style.id = 'll-token-style';
  style.textContent = tokenCSS;
  document.head.appendChild(style);
}

// Shadow-DOM styles of the components reference the same variables via
// var(--ll-*); they inherit the values from the document root.
export const tokens = css`${tokenCSS}`;

export const baseStyles = css`
  :host {
    font-family: var(--ll-font);
    color: var(--ll-text);
  }
  * { box-sizing: border-box; }
  button, input, select, textarea { font: inherit; }
`;

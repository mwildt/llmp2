import { css } from 'lit';

export const tokens = css`
  :root {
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
  }
`;

export const baseStyles = css`
  ${tokens}
  :host {
    font-family: var(--ll-font);
    color: var(--ll-text);
  }
  * { box-sizing: border-box; }
  button, input, select, textarea { font: inherit; }
`;

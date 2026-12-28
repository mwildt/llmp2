// Shared API helpers (one copy per app; kept dependency-free).
export async function api(path, opts = {}) {
  const res = await fetch(path, {
    headers: { 'Content-Type': 'application/json' },
    credentials: 'same-origin',
    ...opts,
  });
  // 401 redirect: never on the login page itself ('/'), otherwise a
  // reload loop happens (login app calls /api/me on load and expects 401).
  if (res.status === 401 && !path.includes('/api/login') && window.location.pathname !== '/') {
    window.location.href = '/';
    throw new Error('unauthorized');
  }
  if (!res.ok) {
    const body = await res.json().catch(() => ({}));
    throw new Error(body.error || `HTTP ${res.status}`);
  }
  return res.status === 204 ? null : res.json();
}

export function hasAuthority(authorities, resource, action) {
  return (authorities || []).some((a) => {
    const [r, act] = a.split(':');
    return (r === resource || r === '*') && (act === action || act === '*');
  });
}

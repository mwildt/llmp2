const ADMIN_AUTHORITIES = [
  ['admin', '*'],
  ['user', 'manage'],
  ['provider', 'read'], ['provider', 'manage'],
  ['model', 'read'], ['model', 'manage'], ['model', '*'], ['model', 'use'],
  ['router', 'read'], ['router', 'manage'],
  ['role', 'read'], ['role', 'manage'],
  ['price', 'read'], ['price', 'manage'],
  ['health', 'read'], ['health', 'manage'],
  ['audit', 'read'],
];

export function hasAuthority(authorities, resource, action) {
  const wanted = `${resource}:${action}`;
  return (authorities || []).some((authority) => {
    if (authority === wanted) return true;
    const pattern = authority.split(':');
    const candidate = wanted.split(':');
    return pattern.length === candidate.length && pattern.every((part, index) => part === '*' || part === candidate[index]);
  });
}

export function hasAdminAuthority(authorities) {
  return ADMIN_AUTHORITIES.some(([resource, action]) => hasAuthority(authorities, resource, action));
}

export function canAdmin(authorities, resource, action) {
  return hasAuthority(authorities, 'admin', '*') || hasAuthority(authorities, resource, action);
}

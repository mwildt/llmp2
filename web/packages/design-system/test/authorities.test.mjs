import test from 'node:test';
import assert from 'node:assert/strict';
import { canAdmin, hasAdminAuthority } from '../src/authorities.js';

test('ordinary chat and key authorities do not expose admin navigation', () => {
  const authorities = ['model:use', 'key:manage', 'stats:own'];
  assert.equal(hasAdminAuthority(authorities), false);
  assert.equal(canAdmin(authorities, 'provider', 'read'), false);
});

test('scoped read and manage authorities expose only their admin capabilities', () => {
  const reader = ['provider:read'];
  assert.equal(hasAdminAuthority(reader), true);
  assert.equal(canAdmin(reader, 'provider', 'read'), true);
  assert.equal(canAdmin(reader, 'provider', 'manage'), false);

  const manager = ['price:manage'];
  assert.equal(canAdmin(manager, 'price', 'manage'), true);
  assert.equal(canAdmin(manager, 'price', 'read'), false);
});

test('full admin authority grants every admin capability', () => {
  assert.equal(hasAdminAuthority(['admin:*']), true);
  assert.equal(canAdmin(['admin:*'], 'audit', 'read'), true);
});

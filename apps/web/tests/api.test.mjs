import assert from 'node:assert/strict';
import { test, afterEach } from 'node:test';
import { apiRequest, ApiError } from '../app/api.ts';

const originalFetch = globalThis.fetch;
afterEach(() => { globalThis.fetch = originalFetch; });

test('accepts an empty 202 response from a password reset request', async () => {
  globalThis.fetch = async () => new Response(null, { status: 202 });
  assert.equal(await apiRequest('/auth/password-reset/request', { email: 'person@example.test' }), undefined);
});

test('handles empty 204 responses and parses successful JSON', async () => {
  globalThis.fetch = async () => new Response(null, { status: 204 });
  assert.equal(await apiRequest('/auth/logout', {}), undefined);
  globalThis.fetch = async () => Response.json({ user: { id: 'synthetic' } });
  assert.deepEqual(await apiRequest('/auth/me'), { user: { id: 'synthetic' } });
});

test('returns server error messages for unsuccessful responses', async () => {
  globalThis.fetch = async () => Response.json({ error: 'Try again' }, { status: 400 });
  await assert.rejects(apiRequest('/auth/login', {}), /Try again/);
});


test('preserves structured errors for invalid links', async () => {
  globalThis.fetch = async () => Response.json({ error: 'Link is invalid or expired', code: 'invalid_link' }, { status: 400 });
  await assert.rejects(apiRequest('/auth/verification/check', { token: 'synthetic' }), error => error instanceof ApiError && error.status === 400 && error.code === 'invalid_link');
});

test('demo expiry is surfaced as a structured error and lifecycle event', async () => {
  const originalWindow = globalThis.window;
  const seen = [];
  globalThis.window = { dispatchEvent: event => { seen.push(event.type); return true; } };
  globalThis.fetch = async () => Response.json({ error: 'This demo session has expired', code: 'demo_expired' }, { status: 401 });
  try {
    await assert.rejects(apiRequest('/transactions', undefined), error => error instanceof ApiError && error.status === 401 && error.code === 'demo_expired');
    assert.deepEqual(seen, ['pocket-buddy-demo-expired']);
  } finally {
    if (originalWindow === undefined) delete globalThis.window;
    else globalThis.window = originalWindow;
  }
});

test('production auth requests stay same-origin and carry cookies and CSRF headers', async () => {
  const oldNodeEnv = process.env.NODE_ENV;
  process.env.NODE_ENV = 'production';
  let captured;
  globalThis.fetch = async (url, options) => { captured = { url, options }; return new Response(null, { status: 204 }); };
  try {
    const { apiRequest: productionApiRequest } = await import(`../app/api.ts?production=${Date.now()}`);
    await productionApiRequest('/auth/logout', {}, 'synthetic-csrf');
    assert.equal(captured.url, '/api/auth/logout');
    assert.equal(captured.options.credentials, 'include');
    assert.equal(captured.options.headers['X-CSRF-Token'], 'synthetic-csrf');
  } finally {
    if (oldNodeEnv === undefined) delete process.env.NODE_ENV;
    else process.env.NODE_ENV = oldNodeEnv;
  }
});

import assert from 'node:assert/strict';
import { test } from 'node:test';
import config from '../next.config.mjs';
import { frontendResponseHeaders } from '../app/security-headers.ts';

test('frontend security headers preserve app requirements and static asset caching', async () => {
  assert.equal(config.poweredByHeader, false);
  const rules = await config.headers();
  const headers = Object.fromEntries(rules[0].headers.map(({ key, value }) => [key.toLowerCase(), value]));
  assert.match(headers['content-security-policy'], /script-src 'self' 'unsafe-inline'/);
  assert.match(headers['content-security-policy'], /style-src 'self' 'unsafe-inline'/);
  assert.match(headers['content-security-policy'], /img-src 'self' data: blob:/);
  assert.match(headers['content-security-policy'], /connect-src 'self'/);
  assert.match(headers['content-security-policy'], /object-src 'none'/);
  if (process.env.NODE_ENV !== 'development') assert.doesNotMatch(headers['content-security-policy'], /unsafe-eval|ws:\/\//);
  else assert.match(headers['content-security-policy'], /http:\/\/localhost:\*.*ws:\/\/localhost:\*/);
  assert.equal(headers['x-content-type-options'], 'nosniff');
  assert.equal(headers['x-frame-options'], 'DENY');
  assert.equal(headers['referrer-policy'], 'strict-origin-when-cross-origin');
  assert.equal(headers['permissions-policy'], 'camera=(), microphone=(), geolocation=()');
  assert.ok(!headers['cache-control']);
});

test('HTML is private while static assets remain cacheable and HSTS is HTTPS-only', () => {
  assert.deepEqual(frontendResponseHeaders('/reset-password', 'https:'), {
    'Cache-Control': 'private, no-store',
    'Strict-Transport-Security': 'max-age=31536000; includeSubDomains',
  });
  for (const path of ['/_next/static/chunk.js', '/_next/image', '/logo.svg', '/fonts/plus-jakarta.woff2']) {
    assert.equal(frontendResponseHeaders(path, 'https:')['Cache-Control'], undefined);
  }
  assert.equal(frontendResponseHeaders('/sign-up', 'http:')['Strict-Transport-Security'], undefined);
});

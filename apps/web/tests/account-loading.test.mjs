import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { test } from 'node:test';
import { AccountRequestGeneration, accountBelongsToSession, shouldShowAccountLoading } from '../app/account-loading.ts';

const app = await readFile(new URL('../app/pocket-buddy-app.tsx', import.meta.url), 'utf8');

test('initial session restoration keeps the account loading screen visible', () => {
  assert.equal(shouldShowAccountLoading({ sessionReady: false, loading: false, sessionUserId: null, accountUserId: null, dataMode: null, hasError: false }), true);
});

test('successful account initialization removes the account loading screen', () => {
  assert.equal(shouldShowAccountLoading({ sessionReady: true, loading: false, sessionUserId: 'user-a', accountUserId: 'user-a', dataMode: 'account', hasError: false }), false);
  assert.equal(shouldShowAccountLoading({ sessionReady: true, loading: false, sessionUserId: null, accountUserId: null, dataMode: 'demo', hasError: false }), false);
});

test('ordinary pathname navigation cannot restart account initialization', () => {
  assert.match(app, /\}, \[sessionReady, session\?\.user\.id, accountLoadAttempt, accountRequestGeneration, commitSession\]\);/);
  const dependencies = app.match(/\}, \[sessionReady, session\?\.user\.id, accountLoadAttempt, accountRequestGeneration, commitSession\]\);/)?.[0] || '';
  assert.doesNotMatch(dependencies, /pathname/);
  assert.equal(shouldShowAccountLoading({ sessionReady: true, loading: false, sessionUserId: 'user-a', accountUserId: 'user-a', dataMode: 'account', hasError: false }), false);
});

test('navigation retains the delayed RouteProgress indicator', () => {
  assert.match(app, /setTimeout\(\(\) => setRoutePending\(true\), 120\)/);
  assert.match(app, /<RouteProgress active=\{routePending\}\/>/);
});

test('navigation cannot repeat account initialization requests', () => {
  const accountLoader = app.split('async function loadAccount(current: Session) {')[1].split('async function refreshAccount')[0];
  for (const endpoint of ["'/recurring/sync'", "'/settings'", "'/transactions'", "'/transactions/deleted'", "'/categories'", '/budgets?on=${on}', "'/recurring'"]) {
    assert.equal(accountLoader.split(endpoint).length - 1, 1, `${endpoint} should be requested only once by loadAccount`);
  }
  assert.match(app, /loadAccount\(session\)\.then/);
  assert.match(app, /refreshAccount\(current: Session\)/);
});

test('sign out clears account state before another account can become available', () => {
  assert.match(app, /setAccountUserId\(null\); setData\(emptyAccount\); setDataMode\(null\)/);
  assert.equal(accountBelongsToSession('user-a', null), false);
  assert.equal(shouldShowAccountLoading({ sessionReady: true, loading: false, sessionUserId: null, accountUserId: 'user-a', dataMode: 'account', hasError: false }), true);
});

test('a different authenticated user cannot see the previous account data', () => {
  assert.equal(accountBelongsToSession('user-a', 'user-b'), false);
  assert.equal(shouldShowAccountLoading({ sessionReady: true, loading: false, sessionUserId: 'user-b', accountUserId: 'user-a', dataMode: 'account', hasError: false }), true);
  assert.equal(shouldShowAccountLoading({ sessionReady: true, loading: false, sessionUserId: 'user-b', accountUserId: 'user-b', dataMode: 'account', hasError: false }), false);
});

test('expired sessions clear account state and return to sign-in', () => {
  assert.match(app, /error instanceof ApiError && error\.status === 401\) \{\s*setSession\(null\)/);
  assert.match(app, /error instanceof ApiError && error\.status === 401\) \{\s*setDemoExpiredNotice\(error\.code === 'demo_expired'\);\s*commitSession\(null\)/);
  assert.match(app, /await apiRequest<Session>\('\/auth\/me'\)/);
});

test('a stale account request cannot commit after a newer session starts', () => {
  const generation = new AccountRequestGeneration();
  const userARequest = generation.begin();
  const userBRequest = generation.begin();
  assert.equal(userARequest.isCurrent(), false);
  assert.equal(userBRequest.isCurrent(), true);
  userBRequest.cancel();
  assert.equal(userBRequest.isCurrent(), false);
});

test('account initialization failures expose retry and sign-out actions', () => {
  assert.equal(shouldShowAccountLoading({ sessionReady: true, loading: false, sessionUserId: 'user-a', accountUserId: null, dataMode: null, hasError: true }), false);
  assert.match(app, /<Button onClick=\{\(\) => setAccountLoadAttempt/);
  assert.match(app, /<Button onClick=\{signOut\}>Sign out<\/Button>/);
});

test('explicit authentication transitions invalidate older session restoration', () => {
  assert.match(app, /const generation = \+\+sessionRestoreGeneration\.current/);
  assert.match(app, /generation !== sessionRestoreGeneration\.current/);
  assert.match(app, /const commitSession = useCallback/);
});

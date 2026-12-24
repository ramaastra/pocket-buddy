import { spawn, spawnSync } from 'node:child_process';
import { createServer } from 'node:net';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const webOrigin = process.env.WEB_ORIGIN || 'http://localhost:3000';
const apiOrigin = process.env.API_ORIGIN || 'http://localhost:8080';
const browsers = [];
const demoUserIDs = [];
const composeProjectName = process.env.COMPOSE_PROJECT_NAME || '';
let currentStage = 'startup';

function pass(text) { console.log(`PASS ${text}`); }
function check(value, text) { if (!value) throw new Error(text); pass(text); }

async function until(label, read, predicate = Boolean, timeout = 20000) {
  const end = Date.now() + timeout;
  let lastValue;
  while (Date.now() < end) {
    lastValue = await read();
    if (predicate(lastValue)) return lastValue;
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
  throw new Error(`timed out waiting for ${label}; last value: ${JSON.stringify(lastValue)?.slice(0, 500)}`);
}

function cdpClient(url) {
  const socket = new WebSocket(url);
  const pending = new Map();
  let nextId = 0;
  const ready = new Promise((resolve, reject) => {
    socket.addEventListener('open', resolve, { once: true });
    socket.addEventListener('error', () => reject(new Error('Chrome DevTools connection failed')), { once: true });
  });
  socket.addEventListener('message', (event) => {
    let message;
    try { message = JSON.parse(String(event.data)); } catch { return; }
    if (message.method === 'Page.javascriptDialogOpening') {
      socket.send(JSON.stringify({ id: ++nextId, method: 'Page.handleJavaScriptDialog', params: { accept: true } }));
      return;
    }
    if (!pending.has(message.id)) return;
    const call = pending.get(message.id);
    pending.delete(message.id);
    if (message.error) call.reject(new Error(`Chrome DevTools command failed: ${call.method}`));
    else call.resolve(message.result);
  });
  return {
    async send(method, params = {}) {
      await ready;
      const id = ++nextId;
      return new Promise((resolve, reject) => {
        pending.set(id, { method, resolve, reject });
        socket.send(JSON.stringify({ id, method, params }));
      });
    },
    close() { socket.close(); },
  };
}

async function startBrowser(label) {
  const probe = createServer();
  await new Promise((resolve, reject) => { probe.once('error', reject); probe.listen(0, '127.0.0.1', resolve); });
  const port = probe.address().port;
  await new Promise((resolve) => probe.close(resolve));
  const profile = await mkdtemp(join(tmpdir(), `pocket-buddy-demo-${label}-`));
  const child = spawn(process.env.CHROME_BIN || 'google-chrome', [
    '--headless=new', '--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage', '--disable-background-networking',
    '--no-first-run', '--no-default-browser-check', '--remote-allow-origins=*', `--remote-debugging-port=${port}`,
    `--user-data-dir=${profile}`, 'about:blank',
  ], { stdio: 'ignore' });
  const version = await until(`${label} Chrome`, async () => {
    try { const response = await fetch(`http://127.0.0.1:${port}/json/version`, { signal: AbortSignal.timeout(500) }); return response.ok ? response.json() : null; }
    catch { return null; }
  }, Boolean, 15000);
  const tabResponse = await fetch(`http://127.0.0.1:${port}/json/new?about:blank`, { method: 'PUT' });
  if (!tabResponse.ok) throw new Error('could not create Chrome tab');
  const tab = await tabResponse.json();
  const client = cdpClient(tab.webSocketDebuggerUrl || version.webSocketDebuggerUrl);
  await client.send('Page.enable');
  await client.send('Runtime.enable');
  const browser = { child, profile, client };
  browsers.push(browser);
  return browser;
}

async function stopBrowser(browser) {
  browser.client.close();
  if (browser.child.exitCode === null) {
    browser.child.kill('SIGTERM');
    await Promise.race([new Promise((resolve) => browser.child.once('close', resolve)), new Promise((resolve) => setTimeout(resolve, 4000))]);
    if (browser.child.exitCode === null) browser.child.kill('SIGKILL');
  }
  await rm(browser.profile, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 });
}

async function evaluate(browser, expression) {
  const result = await Promise.race([
    browser.client.send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true, userGesture: true, timeout: 8000 }),
    new Promise((_, reject) => setTimeout(() => reject(new Error('browser evaluation timed out')), 10000)),
  ]);
  if (result.exceptionDetails) throw new Error('page script failed');
  return result.result?.value;
}

async function navigate(browser, path) {
  await browser.client.send('Page.navigate', { url: `${webOrigin}${path}` });
  await until(`route ${path}`, () => evaluate(browser, `document.readyState === 'complete' && location.pathname === ${JSON.stringify(path)}`));
}

async function preload(browser, source) {
  await browser.client.send('Page.addScriptToEvaluateOnNewDocument', { source });
}

async function click(browser, label) {
  const didClick = await evaluate(browser, `(() => {
    const button = [...document.querySelectorAll('button')].find((item) => (item.innerText || item.textContent || '').replace(/\\s+/g, ' ').trim() === ${JSON.stringify(label)});
    if (!button || button.disabled) return false;
    button.click(); return true;
  })()`);
  if (!didClick) throw new Error(`button unavailable: ${label}`);
}

async function trustedClick(browser, label) {
  const rect = await evaluate(browser, `(() => {
    const target = [...document.querySelectorAll('a,button')].find((item) => (item.innerText || item.textContent || '').replace(/\\s+/g, ' ').trim() === ${JSON.stringify(label)});
    if (!target) return null;
    const box = target.getBoundingClientRect();
    return { x: box.left + box.width / 2, y: box.top + box.height / 2 };
  })()`);
  if (!rect) throw new Error(`trusted click target unavailable: ${label}`);
  await browser.client.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: rect.x, y: rect.y });
  await browser.client.send('Input.dispatchMouseEvent', { type: 'mousePressed', x: rect.x, y: rect.y, button: 'left', clickCount: 1 });
  await browser.client.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x: rect.x, y: rect.y, button: 'left', clickCount: 1 });
}

async function api(browser, path, method = 'GET', body, csrf) {
  return evaluate(browser, `(async () => {
    const response = await fetch(${JSON.stringify(`${apiOrigin}/api${path}`)}, {
      method: ${JSON.stringify(method)}, credentials: 'include',
      headers: { ...( ${JSON.stringify(body !== undefined)} ? { 'Content-Type': 'application/json' } : {} ), ...( ${JSON.stringify(csrf || '')} ? { 'X-CSRF-Token': ${JSON.stringify(csrf || '')} } : {} ) },
      ...( ${JSON.stringify(body !== undefined)} ? { body: JSON.stringify(${JSON.stringify(body ?? null)}) } : {} ),
    });
    return { status: response.status, body: await response.json().catch(() => ({})) };
  })()`);
}

function updateExpiry(userID) {
  const sql = `UPDATE users SET demo_expires_at=now()-interval '1 second' WHERE id='${userID}' AND account_type='demo'; SELECT demo_expires_at < now() FROM users WHERE id='${userID}' AND account_type='demo'`;
  const result = spawnSync('docker', ['compose', '--env-file', '/dev/null', 'exec', '--no-TTY', 'db', 'psql', '-U', 'pocket_buddy', '-d', 'pocket_buddy', '-v', 'ON_ERROR_STOP=1', '--tuples-only', '--no-align', '--command', sql], { encoding: 'utf8' });
  if (result.status !== 0) throw new Error('could not set synthetic demo expiry in local test database');
  if (!result.stdout.trim().endsWith('t')) throw new Error('synthetic demo account expiry was not updated');
}

function backdateActivity(userID) {
  const sql = `UPDATE sessions SET last_activity_at=now()-interval '2 minutes' WHERE user_id='${userID}'; UPDATE users SET demo_idle_expires_at=now()+interval '20 minutes' WHERE id='${userID}' AND account_type='demo'; SELECT count(*) > 0 FROM sessions WHERE user_id='${userID}' AND last_activity_at < now()-interval '1 minute'`;
  const result = spawnSync('docker', ['compose', '--env-file', '/dev/null', 'exec', '--no-TTY', 'db', 'psql', '-U', 'pocket_buddy', '-d', 'pocket_buddy', '-v', 'ON_ERROR_STOP=1', '--tuples-only', '--no-align', '--command', sql], { encoding: 'utf8' });
  if (result.status !== 0 || !result.stdout.trim().endsWith('t')) throw new Error('could not prepare synthetic activity timestamp');
}

function activityWasRefreshed(userID) {
  const sql = `SELECT last_activity_at > now()-interval '1 minute' FROM sessions WHERE user_id='${userID}' ORDER BY last_activity_at DESC LIMIT 1`;
  const result = spawnSync('docker', ['compose', '--env-file', '/dev/null', 'exec', '--no-TTY', 'db', 'psql', '-U', 'pocket_buddy', '-d', 'pocket_buddy', '-v', 'ON_ERROR_STOP=1', '--tuples-only', '--no-align', '--command', sql], { encoding: 'utf8' });
  if (result.status !== 0) throw new Error('could not read synthetic activity timestamp');
  return result.stdout.trim().endsWith('t');
}

try {
  currentStage = 'local service availability';
  if (!/^pocket-buddy-(ci-|stabilize$)/.test(composeProjectName)) throw new Error('refusing demo browser cleanup without an isolated Pocket Buddy CI/test Compose project');
  const [web, apiHealth] = await Promise.all([fetch(`${webOrigin}/sign-in`), fetch(`${apiOrigin}/api/health`)]);
  check(web.ok && apiHealth.ok, 'local frontend and API are available');

  currentStage = 'first demo browser';
  const first = await startBrowser('first');
  await navigate(first, '/sign-in');
  await until('enabled demo CTA', () => evaluate(first, `JSON.stringify({ text: document.body.innerText.slice(0, 500), url: location.href, demo: document.body.innerText.includes('Sign in as demo') })`), (value) => { try { return JSON.parse(value).demo; } catch { return false; } });
  pass('default unauthenticated route presents sign-in and backend-controlled demo CTA');
  await click(first, 'Sign in as demo');
  await until('first temporary account', () => evaluate(first, `location.pathname === '/' && document.body.innerText.includes('Temporary demo')`));
  const firstMe = await api(first, '/auth/me');
  check(firstMe.status === 200 && firstMe.body.user.accountType === 'demo', 'one-click provisioning creates a backend demo session');
  const firstID = firstMe.body.user.id;
  demoUserIDs.push(firstID);
  const firstCSRF = firstMe.body.csrfToken;
  const firstCategories = await api(first, '/categories');
  const firstTransactions = await api(first, '/transactions?limit=100&page=1');
  check(firstCategories.status === 200 && firstTransactions.status === 200 && firstTransactions.body.transactions.length > 0, 'seed dataset is loaded through financial APIs');
  backdateActivity(firstID);
  if (activityWasRefreshed(firstID)) throw new Error('passive page loading refreshed the synthetic activity timestamp');
  await evaluate(first, `(() => { const original = window.fetch.bind(window); window.__activityProbe = { trusted: false, requests: [] }; window.addEventListener('pointerdown', (event) => { window.__activityProbe.trusted = event.isTrusted; }, { once: true, capture: true }); window.fetch = async (...args) => { const response = await original(...args); if (String(args[0]).includes('/auth/demo/activity')) window.__activityProbe.requests.push(response.status); return response; }; })()`);
  await trustedClick(first, 'Transactions');
  await new Promise((resolve) => setTimeout(resolve, 1000));
  const activityProbe = await evaluate(first, `JSON.stringify({ pathname: location.pathname, probe: window.__activityProbe })`);
  const activityProbeResult = JSON.parse(activityProbe);
  if (!activityProbeResult.probe.trusted || !activityProbeResult.probe.requests.includes(204)) throw new Error(`trusted activity signal was not accepted: ${activityProbe}`);
  if (!activityWasRefreshed(firstID)) throw new Error(`trusted activity was not persisted: ${activityProbe}`);
  pass('trusted user navigation to a read-only page refreshes inactivity without a background heartbeat');

  currentStage = 'second independent browser';
  const second = await startBrowser('second');
  await navigate(second, '/sign-in');
  await until('second demo CTA', () => evaluate(second, `document.body.innerText.includes('Sign in as demo')`));
  await click(second, 'Sign in as demo');
  await until('second temporary account', () => evaluate(second, `location.pathname === '/' && document.body.innerText.includes('Temporary demo')`));
  const secondMe = await api(second, '/auth/me');
  if (secondMe.body.user?.id) demoUserIDs.push(secondMe.body.user.id);
  const secondTransactions = await api(second, '/transactions?limit=100&page=1');
  check(secondMe.status === 200 && secondMe.body.user.id !== firstID, 'independent browsers receive distinct demo accounts');
  check(secondTransactions.status === 200 && secondTransactions.body.transactions.every((row) => !firstTransactions.body.transactions.some((firstRow) => firstRow.id === row.id)), 'sample records are isolated between demo accounts');

  currentStage = 'backend expiry enforcement';
  const expiryProbe = await startBrowser('expiry-probe');
  await navigate(expiryProbe, '/sign-in');
  await until('expiry probe demo CTA', () => evaluate(expiryProbe, `document.body.innerText.includes('Sign in as demo')`));
  await click(expiryProbe, 'Sign in as demo');
  await until('expiry probe account', () => evaluate(expiryProbe, `location.pathname === '/' && document.body.innerText.includes('Temporary demo')`));
  const expiryProbeMe = await api(expiryProbe, '/auth/me');
  if (expiryProbeMe.body.user?.id) demoUserIDs.push(expiryProbeMe.body.user.id);
  updateExpiry(expiryProbeMe.body.user.id);
  const expiredSession = await api(expiryProbe, '/auth/me');
  check(expiredSession.status === 401 && expiredSession.body.code === 'demo_expired', `expired demo session is rejected by the backend (${expiredSession.status}/${expiredSession.body.code || 'no-code'})`);

  currentStage = 'financial mutation, persistence, and cross-account authorization';
  const categoryID = firstCategories.body.categories.find((item) => item.kind === 'expense').id;
  const today = new Date().toISOString().slice(0, 10);
  const created = await api(first, '/transactions', 'POST', { description: 'Browser demo synthetic expense', kind: 'expense', amount: 1234, date: today, categoryId: categoryID, merchant: '', note: '' }, firstCSRF);
  check(created.status === 201, 'financial mutation is saved through the backend API');
  const firstAfterWrite = await api(first, '/transactions?limit=100&page=1');
  const createdID = firstAfterWrite.body.transactions.find((item) => item.description === 'Browser demo synthetic expense')?.id;
  check(Boolean(createdID), 'new transaction is returned by the account API');
  const foreignMutation = await api(second, `/transactions/${createdID}`, 'PUT', { description: 'IDOR attempt', kind: 'expense', amount: 1234, date: today, categoryId: null, merchant: '', note: '' }, secondMe.body.csrfToken);
  check(foreignMutation.status === 404, 'cross-account transaction mutation is rejected');
  await navigate(first, '/');
  await until('reloaded demo shell', () => evaluate(first, `document.body.innerText.includes('Temporary demo')`));
  const afterReload = await api(first, '/transactions?limit=100&page=1');
  check(afterReload.body.transactions.some((item) => item.id === createdID), 'backend transaction survives browser reload');

  currentStage = 'manual reset and cumulative quota';
  console.log('INFO waiting for the demo shell and reset control');
  await until('demo reset control', () => evaluate(first, `!![...document.querySelectorAll('button')].find((item) => (item.innerText || item.textContent || '').includes('Reset sample data') && !item.disabled)`));
  console.log('INFO clicking the reset control');
  await click(first, 'Reset sample data');
  console.log('INFO reset control click returned');
  const resetData = await until('demo reset data', () => api(first, '/transactions?limit=100&page=1'), (result) => result.status === 200 && !result.body.transactions.some((item) => item.id === createdID), 15000);
  check(resetData.status === 200, 'manual reset request completes through the UI and backend');
  const afterReset = await api(first, '/transactions?limit=100&page=1');
  check(afterReset.status === 200 && !afterReset.body.transactions.some((item) => item.id === createdID), 'manual reset restores backend seed and removes visitor transaction');
  const resetCategories = await api(first, '/categories');
  const resetCategoryID = resetCategories.body.categories.find((item) => item.kind === 'expense').id;
  let quotaResponse;
  let acceptedAfterReset = 0;
  for (let index = 0; index <= 100; index += 1) {
    quotaResponse = await api(first, '/transactions', 'POST', { description: `Browser demo cumulative quota ${index}`, kind: 'expense', amount: 1235 + index, date: today, categoryId: resetCategoryID, merchant: '', note: '' }, firstCSRF);
    if (quotaResponse.status === 429) break;
    if (quotaResponse.status !== 201) throw new Error(`unexpected transaction quota response: ${quotaResponse.status}`);
    acceptedAfterReset += 1;
  }
  check(quotaResponse?.status === 429 && quotaResponse.body.code === 'demo_limit_reached', `cumulative transaction quota survives reset and rejects the next write after ${acceptedAfterReset} post-reset writes`);

  currentStage = 'receipt extraction restriction';
  const receipt = await evaluate(first, `(async () => {
    const form = new FormData(); form.append('image', new Blob(['synthetic'], { type: 'image/png' }), 'synthetic.png');
    const response = await fetch(${JSON.stringify(`${apiOrigin}/api/transactions/extract`)}, { method: 'POST', credentials: 'include', headers: { 'X-CSRF-Token': ${JSON.stringify(firstCSRF)} }, body: form });
    return { status: response.status, body: await response.json().catch(() => ({})) };
  })()`);
  check(receipt.status === 403 && receipt.body.code === 'demo_feature_disabled', 'receipt extraction is denied server-side for demo account');
  await navigate(first, '/transactions/new');
  check(!(await evaluate(first, `document.body.innerText.includes('Scan a receipt')`)), 'demo transaction entry does not expose receipt scanning');

  currentStage = 'expiry experience';
  updateExpiry(firstID);
  await navigate(first, '/');
  await until('expired demo notice', () => evaluate(first, `JSON.stringify({ url: location.href, text: document.body.innerText.slice(0, 400) })`), (value) => { try { const state = JSON.parse(value); return state.url.includes('/sign-in') && state.text.includes('Your demo session expired'); } catch { return false; } });
  const stillActive = await api(second, '/auth/me');
  check(stillActive.status === 200, 'expiry of one demo account does not affect another account');

  currentStage = 'authentication database outage and retry';
  const authProbe = await startBrowser('auth-probe');
  await preload(authProbe, `(() => { const original = window.fetch.bind(window); let failOnce = true; window.__pocketBuddyAuthProbe = { calls: 0, mocked: 0 }; window.fetch = (input, init) => { if (String(input).includes('/auth/me')) window.__pocketBuddyAuthProbe.calls += 1; if (failOnce && String(input).includes('/auth/me')) { failOnce = false; window.__pocketBuddyAuthProbe.mocked += 1; return Promise.resolve(new Response(JSON.stringify({ error: 'Authentication is temporarily unavailable', code: 'auth_unavailable' }), { status: 503, headers: { 'Content-Type': 'application/json' } })); } return original(input, init); }; })()`);
  await navigate(authProbe, '/sign-in');
  await until('authentication service-unavailable state', () => evaluate(authProbe, `JSON.stringify({ text: document.body.innerText.slice(0, 500), probe: window.__pocketBuddyAuthProbe })`), (value) => { try { const state = JSON.parse(value); return state.text.includes('Could not check your sign-in status') && state.text.includes('Retry'); } catch { return false; } });
  pass('authentication database outage remains distinct from signed-out state and exposes retry');
  await click(authProbe, 'Retry');
  await until('authentication recovery', () => evaluate(authProbe, `location.pathname === '/sign-in' && document.body.innerText.includes('Sign in as demo')`));
  pass('session restoration retry returns to sign-in after the backend recovers');

  currentStage = 'backend config outage and retry';
  const configProbe = await startBrowser('config-probe');
  await preload(configProbe, `(() => { const original = window.fetch.bind(window); let failOnce = true; window.__pocketBuddyOriginalFetch = original; window.fetch = (input, init) => { if (failOnce && String(input).includes('/auth/config')) { failOnce = false; return Promise.reject(new TypeError('synthetic backend outage')); } return original(input, init); }; })()`);
  await navigate(configProbe, '/sign-in');
  await until('backend outage retry state', () => evaluate(configProbe, `JSON.stringify({ url: location.href, text: document.body.innerText.slice(0, 500) })`), (value) => { try { const state = JSON.parse(value); return state.url.includes('/sign-in') && state.text.includes('Try again'); } catch { return false; } });
  pass('backend configuration outage stays distinct from unauthenticated state and offers retry');
  await evaluate(configProbe, `window.fetch = window.__pocketBuddyOriginalFetch; true`);
  await click(configProbe, 'Try again');
  await until('demo CTA after retry', () => evaluate(configProbe, `document.body.innerText.includes('Sign in as demo')`));
  pass('retry restores backend-controlled demo availability');

  currentStage = 'disabled demo configuration';
  const disabledProbe = await startBrowser('disabled-probe');
  await preload(disabledProbe, `(() => { const original = window.fetch.bind(window); window.fetch = (input, init) => String(input).includes('/auth/config') ? Promise.resolve(new Response(JSON.stringify({ publicRegistrationEnabled: false, demoEnabled: false }), { status: 200, headers: { 'Content-Type': 'application/json' } })) : original(input, init); })()`);
  await navigate(disabledProbe, '/sign-in');
  await until('disabled demo CTA hidden', () => evaluate(disabledProbe, `!document.body.innerText.includes('Sign in as demo') && document.body.innerText.includes('registration is temporarily unavailable')`));
  pass('disabled backend configuration hides the demo CTA and preserves registration restriction');

  currentStage = 'legacy frontend storage check';
  const legacy = await evaluate(disabledProbe, `({ keys: Object.keys(localStorage), text: document.body.innerText })`);
  check(!legacy.keys.some((key) => /demoSnapshot|demo_account|demo_state/i.test(key)) && !/demo@example\.com|Demo123/i.test(legacy.text), 'legacy demo storage and credential prefilling are absent');
} catch (error) {
  console.error(`FAIL ${currentStage}: ${error.message}`);
  process.exitCode = 1;
} finally {
  for (const browser of browsers.reverse()) {
    try { await stopBrowser(browser); } catch { console.error('CLEANUP WARNING: could not close a temporary Chrome profile'); process.exitCode = 1; }
  }
  if (demoUserIDs.length) {
    const ids = demoUserIDs.filter((id) => /^[0-9a-f-]{36}$/i.test(id));
    if (ids.length) {
      const sql = `DELETE FROM users WHERE id IN (${ids.map((id) => `'${id}'`).join(',')}) AND account_type='demo'`;
      const cleanup = spawnSync('docker', ['compose', '--env-file', '/dev/null', 'exec', '--no-TTY', 'db', 'psql', '-U', 'pocket_buddy', '-d', 'pocket_buddy', '-v', 'ON_ERROR_STOP=1', '--command', sql], { encoding: 'utf8' });
      if (cleanup.status !== 0) { console.error('CLEANUP WARNING: could not remove synthetic demo users'); process.exitCode = 1; }
      else pass('synthetic demo accounts removed from the local test database');
    }
  }
}

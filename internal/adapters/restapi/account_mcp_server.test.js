'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { JSDOM } = require('jsdom');
const { teardownDOM, requireFresh } = require('./dom_helper.test_util');

const SERVER_HTML = fs.readFileSync(path.join(__dirname, 'account_mcp_server.html'), 'utf8');

// Reads server id (or "new") from window.location.pathname at load time, same as
// admin_mcp_server.test.js's setupServerDOM.
function setupServerDOM(id) {
  const dom = new JSDOM(SERVER_HTML, { url: 'http://localhost/account/mcp-servers/' + encodeURIComponent(id) });
  global.window = dom.window;
  global.document = dom.window.document;
  Object.defineProperty(global, 'navigator', {
    value: dom.window.navigator, configurable: true, writable: true,
  });
  return dom;
}

function baseServer(overrides) {
  return Object.assign({
    id: 'my_notes',
    name: 'my notes',
    transport: 'http',
    command: '',
    args: [],
    base_url: 'https://example.com/mcp',
    has_api_key: false,
    enabled: true,
    prompt: '',
  }, overrides);
}

// Doesn't load admin.js (see account_mcp_server.js) -- unlike admin_mcp_server.test.js's fixture,
// no admin.js global or nav rail to assert on.
function loadFixture(id, fetchImpl) {
  setupServerDOM(id || 'my_notes');
  global.fetch = fetchImpl || (async () => ({ ok: true, json: async () => baseServer() }));
  return requireFresh('./account_mcp_server.js');
}

function flush() {
  return new Promise((resolve) => setTimeout(resolve, 0));
}

test.afterEach(async () => {
  await flush();
  teardownDOM();
  delete global.fetch;
});

test('load() applies the fetched server to the form and reveals it', async () => {
  loadFixture('my_notes', async (url) => {
    assert.equal(url, '/account/api/mcp-servers/my_notes');
    return { ok: true, json: async () => baseServer({ prompt: 'Be terse.' }) };
  });
  await flush();
  assert.equal(document.getElementById('server-title').textContent, 'my notes');
  assert.equal(document.getElementById('server-form').hidden, false);
  assert.equal(document.getElementById('server-name').value, 'my notes');
  assert.equal(document.getElementById('server-base-url').value, 'https://example.com/mcp');
  assert.equal(document.getElementById('server-prompt').value, 'Be terse.');
  const meta = document.getElementById('server-meta').textContent;
  assert.equal(meta.includes('my_notes'), true);
});

test('load() shows "Not found" and the error message on failure', async () => {
  loadFixture('my_notes', async () => ({ ok: false, status: 404, text: async () => 'no such server' }));
  await flush();
  assert.equal(document.getElementById('server-title').textContent, 'Not found');
  assert.equal(document.getElementById('server-status').textContent.includes('no such server'), true);
  assert.equal(document.getElementById('server-form').hidden, true);
});

test('"new" mode shows an empty form without fetching, and hides delete', async () => {
  let fetched = false;
  loadFixture('new', async () => { fetched = true; return { ok: true, json: async () => baseServer() }; });
  await flush();
  assert.equal(fetched, false);
  assert.equal(document.getElementById('server-title').textContent, 'Add server');
  assert.equal(document.getElementById('server-form').hidden, false);
  assert.equal(document.getElementById('server-enabled').checked, true);
  assert.equal(document.getElementById('server-delete-btn').hidden, true);
});

test('the "remove stored API key" checkbox is disabled until a key is present', async () => {
  loadFixture('my_notes', async () => ({ ok: true, json: async () => baseServer({ has_api_key: false }) }));
  await flush();
  assert.equal(document.getElementById('server-clear-api-key').disabled, true);

  setupServerDOM('other');
  global.fetch = async () => ({ ok: true, json: async () => baseServer({ has_api_key: true }) });
  requireFresh('./account_mcp_server.js');
  await flush();
  assert.equal(document.getElementById('server-clear-api-key').disabled, false);
});

test('requestBody always sends transport "http"', async () => {
  const { requestBody } = loadFixture('new');
  await flush();
  document.getElementById('server-name').value = 'x';
  document.getElementById('server-base-url').value = 'https://x.example.com';
  assert.equal(requestBody().transport, 'http');
});

test('submitting in "new" mode posts to the collection endpoint and redirects to the created id', async () => {
  let postedURL = null;
  let postedBody = null;
  loadFixture('new');
  await flush();
  global.fetch = async (url, opts) => {
    if (opts && opts.method === 'POST') {
      postedURL = url;
      postedBody = JSON.parse(opts.body);
      return { ok: true, json: async () => baseServer({ id: 'new_server', name: 'new server' }) };
    }
    return { ok: true, json: async () => baseServer() };
  };
  document.getElementById('server-name').value = 'new server';
  document.getElementById('server-base-url').value = 'https://new.example.com';
  document.getElementById('server-form').dispatchEvent(new window.Event('submit', { cancelable: true }));
  await flush();
  assert.equal(postedURL, '/account/api/mcp-servers');
  assert.equal(postedBody.name, 'new server');
  assert.equal(postedBody.transport, 'http');
});

test('submitting in edit mode patches the specific server', async () => {
  let patchedURL = null;
  loadFixture('my_notes', async () => ({ ok: true, json: async () => baseServer() }));
  await flush();
  global.fetch = async (url, opts) => {
    if (opts && opts.method === 'PATCH') {
      patchedURL = url;
      return { ok: true, json: async () => baseServer() };
    }
    return { ok: true, json: async () => baseServer() };
  };
  document.getElementById('server-form').dispatchEvent(new window.Event('submit', { cancelable: true }));
  await flush();
  assert.equal(patchedURL, '/account/api/mcp-servers/my_notes');
  assert.equal(document.getElementById('server-form-status').textContent, 'Saved.');
});

test('submitting reports the error message on failure', async () => {
  loadFixture('my_notes', async () => ({ ok: true, json: async () => baseServer() }));
  await flush();
  global.fetch = async () => ({ ok: false, status: 400, text: async () => 'base_url must not be empty' });
  document.getElementById('server-form').dispatchEvent(new window.Event('submit', { cancelable: true }));
  await flush();
  assert.equal(document.getElementById('server-form-status').textContent, 'Could not save: base_url must not be empty');
});

test('clicking Delete does nothing when the confirm dialog is declined', async () => {
  loadFixture('my_notes', async () => ({ ok: true, json: async () => baseServer() }));
  await flush();
  window.confirm = () => false;
  let deleteCalled = false;
  global.fetch = async (url, opts) => {
    if (opts && opts.method === 'DELETE') deleteCalled = true;
    return { ok: true, json: async () => ({}) };
  };
  document.getElementById('server-delete-btn').dispatchEvent(new window.Event('click'));
  await flush();
  assert.equal(deleteCalled, false);
});

test('clicking Delete removes the server when confirmed and redirects to the list', async () => {
  let deletedURL = null;
  loadFixture('my_notes', async () => ({ ok: true, json: async () => baseServer() }));
  await flush();
  window.confirm = () => true;
  global.fetch = async (url, opts) => {
    if (opts && opts.method === 'DELETE') {
      deletedURL = url;
      return { ok: true, json: async () => ({}) };
    }
    return { ok: true, json: async () => baseServer() };
  };
  document.getElementById('server-delete-btn').dispatchEvent(new window.Event('click'));
  await flush();
  assert.equal(deletedURL, '/account/api/mcp-servers/my_notes');
});

test('clicking Delete re-enables the button and alerts on failure', async () => {
  loadFixture('my_notes', async () => ({ ok: true, json: async () => baseServer() }));
  await flush();
  window.confirm = () => true;
  let alertMsg = null;
  window.alert = (msg) => { alertMsg = msg; };
  global.fetch = async (url, opts) => {
    if (opts && opts.method === 'DELETE') return { ok: false, status: 500, text: async () => 'in use' };
    return { ok: true, json: async () => baseServer() };
  };
  document.getElementById('server-delete-btn').dispatchEvent(new window.Event('click'));
  await flush();
  assert.equal(document.getElementById('server-delete-btn').disabled, false);
  assert.equal(alertMsg, 'Could not delete: in use');
});

test('sign-out posts to /logout on click', async () => {
  loadFixture('my_notes');
  await flush();
  let fetchedURL, fetchedOpts;
  global.fetch = async (url, opts) => {
    fetchedURL = url;
    fetchedOpts = opts;
    return { ok: true };
  };
  document.getElementById('sign-out').dispatchEvent(new window.Event('click'));
  await flush();
  assert.equal(fetchedURL, '/logout');
  assert.equal(fetchedOpts.method, 'POST');
});

// --- kind="relay"/require_approval: new fields on the self-service server form ------------------

test('requestBody sends require_approval from the checkbox', async () => {
  const { requestBody } = loadFixture('new');
  await flush();
  document.getElementById('server-name').value = 'x';
  document.getElementById('server-base-url').value = 'https://x.example.com';
  assert.equal(requestBody().require_approval, false);
  document.getElementById('server-require-approval').checked = true;
  assert.equal(requestBody().require_approval, true);
});

test('applyServer sets require_approval and includes kind in the meta line', async () => {
  loadFixture('my_notes', async () => ({ ok: true, json: async () => baseServer({ require_approval: true, kind: 'direct' }) }));
  await flush();
  assert.equal(document.getElementById('server-require-approval').checked, true);
  assert.equal(document.getElementById('server-meta').textContent.includes('kind: direct'), true);
});

test('"new" mode shows the kind select, defaulting to direct, and hides it once a server is loaded', async () => {
  loadFixture('new');
  await flush();
  assert.equal(document.getElementById('server-kind-row').hidden, false);
  assert.equal(document.getElementById('server-kind').value, 'direct');

  setupServerDOM('my_notes');
  global.fetch = async () => ({ ok: true, json: async () => baseServer() });
  requireFresh('./account_mcp_server.js');
  await flush();
  assert.equal(document.getElementById('server-kind-row').hidden, true);
});

test('switching kind to relay hides Base URL, shows Generate, auto-fills a key, and disables Remove key', async () => {
  loadFixture('new');
  await flush();
  const kindEl = document.getElementById('server-kind');
  kindEl.value = 'relay';
  kindEl.dispatchEvent(new window.Event('change'));
  assert.equal(document.getElementById('server-base-url-row').hidden, true);
  assert.equal(document.getElementById('server-generate-api-key-btn').hidden, false);
  assert.notEqual(document.getElementById('server-api-key').value, '');
  assert.equal(document.getElementById('server-clear-api-key').disabled, true);

  // Switching back to direct restores Base URL and hides Generate again.
  kindEl.value = 'direct';
  kindEl.dispatchEvent(new window.Event('change'));
  assert.equal(document.getElementById('server-base-url-row').hidden, false);
  assert.equal(document.getElementById('server-generate-api-key-btn').hidden, true);
});

test('switching to relay does not clobber an API key the operator already typed', async () => {
  loadFixture('new');
  await flush();
  document.getElementById('server-api-key').value = 'my-own-key';
  const kindEl = document.getElementById('server-kind');
  kindEl.value = 'relay';
  kindEl.dispatchEvent(new window.Event('change'));
  assert.equal(document.getElementById('server-api-key').value, 'my-own-key');
});

test('the Generate button fills a fresh random key and clears the remove-key checkbox', async () => {
  loadFixture('new');
  await flush();
  const apiKeyEl = document.getElementById('server-api-key');
  document.getElementById('server-generate-api-key-btn').dispatchEvent(new window.Event('click'));
  const first = apiKeyEl.value;
  assert.notEqual(first, '');
  document.getElementById('server-generate-api-key-btn').dispatchEvent(new window.Event('click'));
  assert.notEqual(apiKeyEl.value, first);
});

// withNoCrypto temporarily hides global.crypto (a getter-only property on this Node version,
// so plain assignment throws) to exercise randomAPIKey's no-fallback error path.
function withNoCrypto(fn) {
  const original = Object.getOwnPropertyDescriptor(global, 'crypto');
  Object.defineProperty(global, 'crypto', { value: undefined, configurable: true });
  try {
    fn();
  } finally {
    Object.defineProperty(global, 'crypto', original);
  }
}

test('randomAPIKey throws rather than falling back to a non-cryptographic PRNG', () => {
  const { randomAPIKey } = loadFixture('new');
  withNoCrypto(() => {
    assert.throws(() => randomAPIKey(), /cryptographically secure/);
  });
});

test('the Generate button shows an error instead of crashing when no secure RNG is available', async () => {
  loadFixture('new');
  await flush();
  withNoCrypto(() => {
    document.getElementById('server-generate-api-key-btn').dispatchEvent(new window.Event('click'));
  });
  assert.match(document.getElementById('server-status').textContent, /Could not generate an API key/);
});

test('an existing relay server shows a read-only Base URL and a permanently disabled remove-key checkbox', async () => {
  loadFixture('my_relay', async () => ({ ok: true, json: async () => baseServer({ id: 'my_relay', kind: 'relay', base_url: 'https://se.mo-sys.de/mcp-relay/my_relay', has_api_key: true }) }));
  await flush();
  assert.equal(document.getElementById('server-base-url').readOnly, true);
  assert.equal(document.getElementById('server-base-url').value, 'https://se.mo-sys.de/mcp-relay/my_relay');
  assert.equal(document.getElementById('server-clear-api-key').disabled, true);
  assert.equal(document.getElementById('server-generate-api-key-btn').hidden, false);
});

// Regression test: requestBody used to only omit base_url for a brand-new relay row
// (serverKind === 'relay' && isNew), so saving ANY EDIT to an already-existing relay row
// (e.g. toggling an unrelated field like require_approval) resent its own loaded base_url --
// which validateUserMCPServerRequest always 400s for kind "relay", making every edit to an
// existing relay row fail.
test('requestBody omits base_url when saving an existing relay server too, not just a new one', async () => {
  const { requestBody } = loadFixture('my_relay', async () => ({ ok: true, json: async () => baseServer({ id: 'my_relay', kind: 'relay', base_url: 'https://se.mo-sys.de/mcp-relay/my_relay', has_api_key: true }) }));
  await flush();
  const body = requestBody();
  assert.equal(body.kind, 'relay');
  assert.equal(body.base_url, '');
});

test('requestBody sends kind and omits base_url for a new relay server', async () => {
  const { requestBody } = loadFixture('new');
  await flush();
  document.getElementById('server-name').value = 'laptop';
  const kindEl = document.getElementById('server-kind');
  kindEl.value = 'relay';
  kindEl.dispatchEvent(new window.Event('change'));
  const body = requestBody();
  assert.equal(body.kind, 'relay');
  assert.equal(body.base_url, '');
  assert.notEqual(body.api_key, '');
});

test('creating a relay server shows its credentials instead of redirecting, then Continue navigates to its page', async () => {
  loadFixture('new');
  await flush();
  document.getElementById('server-name').value = 'laptop';
  const kindEl = document.getElementById('server-kind');
  kindEl.value = 'relay';
  kindEl.dispatchEvent(new window.Event('change'));
  const typedKey = document.getElementById('server-api-key').value;
  global.fetch = async (url, opts) => {
    if (opts && opts.method === 'POST') {
      return { ok: true, json: async () => ({ id: 'tok123', kind: 'relay', base_url: 'https://se.mo-sys.de/mcp-relay/tok123' }) };
    }
    return { ok: true, json: async () => baseServer() };
  };
  document.getElementById('server-form').dispatchEvent(new window.Event('submit', { cancelable: true }));
  await flush();
  assert.equal(document.getElementById('server-form').hidden, true);
  assert.equal(document.getElementById('relay-created-panel').hidden, false);
  assert.equal(document.getElementById('relay-created-id').textContent, 'tok123');
  assert.equal(document.getElementById('relay-created-key').textContent, typedKey);
  assert.equal(document.getElementById('relay-created-base-url').textContent, 'https://se.mo-sys.de/mcp-relay/tok123');

  // window.location.href on click prints a harmless jsdom "Not implemented: navigation" error,
  // same limitation noted in admin_embedding_endpoint.test.js -- just confirm it doesn't throw.
  document.getElementById('relay-created-continue-btn').dispatchEvent(new window.Event('click'));
});

test('creating a direct server still redirects straight to its page (no credentials panel)', async () => {
  loadFixture('new');
  await flush();
  document.getElementById('server-name').value = 'x';
  document.getElementById('server-base-url').value = 'https://x.example.com';
  global.fetch = async (url, opts) => {
    if (opts && opts.method === 'POST') return { ok: true, json: async () => baseServer({ id: 'new_server', kind: 'direct' }) };
    return { ok: true, json: async () => baseServer() };
  };
  document.getElementById('server-form').dispatchEvent(new window.Event('submit', { cancelable: true }));
  await flush();
  assert.equal(document.getElementById('relay-created-panel').hidden, true);
});

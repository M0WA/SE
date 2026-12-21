'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { setupDOM, teardownDOM, requireFresh } = require('./dom_helper.test_util');

const SEARCH_INDEX_HTML = fs.readFileSync(path.join(__dirname, 'admin_search_index.html'), 'utf8');

function baseStatus(overrides) {
  return Object.assign({
    tokenizer_version: 2,
    total_docs: 100,
    outdated_documents: 0,
    outdated: false,
    in_progress: false,
    stale: false,
    cancel_requested: false,
    canceled: false,
    total: 0,
    documents: 0,
    failed: 0,
    skipped: 0,
    hash_embeddings: 0,
    hash_enabled: true,
    started_at: null,
    last_run_at: null,
    completed_version: 0,
    duration_ms: 0,
    last_error: '',
  }, overrides);
}

function loadFixture(fetchImpl) {
  setupDOM(SEARCH_INDEX_HTML);
  const adminHelpers = requireFresh('./admin.js');
  Object.assign(global, adminHelpers);
  global.fetch = fetchImpl || (async () => ({ ok: true, json: async () => baseStatus() }));
  return requireFresh('./admin_search_index.js');
}

test.afterEach(() => {
  teardownDOM();
  delete global.fetch;
});

function tick() {
  return new Promise((resolve) => setTimeout(resolve, 0));
}

function kvValuesByKey(container) {
  const values = {};
  container.querySelectorAll('.kv-row').forEach((row) => {
    values[row.querySelector('.k').textContent] = row.querySelector('.v').textContent;
  });
  return values;
}

const $ = (id) => document.getElementById(id);

test('plural picks the singular only for exactly one', () => {
  const { plural } = loadFixture();
  assert.equal(plural(1, 'document', 'documents'), '1 document');
  assert.equal(plural(0, 'document', 'documents'), '0 documents');
  assert.equal(plural(2, 'document', 'documents'), '2 documents');
});

test('formatDuration renders ms, seconds and minutes', () => {
  const { formatDuration } = loadFixture();
  assert.equal(formatDuration(0), '0 ms');
  assert.equal(formatDuration(999), '999 ms');
  assert.equal(formatDuration(1000), '1 s');
  assert.equal(formatDuration(59000), '59 s');
  assert.equal(formatDuration(61000), '1 min 1 s');
  assert.equal(formatDuration(3600000), '60 min 0 s');
});

test('processedCount adds rebuilt, failed and skipped documents', () => {
  const { processedCount } = loadFixture();
  assert.equal(processedCount({ documents: 5, failed: 2, skipped: 1 }), 8);
});

test('progressPercent rounds, caps at 100 and is 0 for an empty run', () => {
  const { progressPercent } = loadFixture();
  assert.equal(progressPercent({ total: 0, documents: 0, failed: 0, skipped: 0 }), 0);
  assert.equal(progressPercent({ total: 3, documents: 1, failed: 0, skipped: 0 }), 33);
  assert.equal(progressPercent({ total: 4, documents: 5, failed: 0, skipped: 0 }), 100);
});

test('buildProgressBar exposes the percentage to assistive technology', () => {
  const { buildProgressBar } = loadFixture();
  const bar = buildProgressBar(40);
  assert.equal(bar.getAttribute('role'), 'progressbar');
  assert.equal(bar.getAttribute('aria-valuenow'), '40');
  assert.equal(bar.firstChild.style.width, '40%');
});

test('page load fetches the status and renders the summary', async () => {
  const urls = [];
  loadFixture(async (url) => {
    urls.push(url);
    return { ok: true, json: async () => baseStatus({ total_docs: 42, outdated_documents: 0 }) };
  });
  await tick();
  assert.deepEqual(urls, ['/admin/api/search-index']);
  const values = kvValuesByKey($('search-index-summary'));
  assert.equal(values['Tokenizer version'], '2');
  assert.equal(values['Documents'], '42');
  assert.equal(values['Indexed with an older tokenizer'], '0');
  assert.equal($('search-index-notice').hidden, true);
  assert.equal($('search-index-status').textContent, 'No rebuild has run yet on this instance.');
});

test('renderStatus shows the out-of-date notice and an enabled button when documents are outdated', () => {
  const { renderStatus } = loadFixture();
  renderStatus(baseStatus({ outdated: true, outdated_documents: 5 }));
  const notice = $('search-index-notice');
  assert.equal(notice.hidden, false);
  assert.match(notice.textContent, /^5 documents are still indexed with an older tokenizer/);
  assert.equal($('search-index-rebuild-btn').disabled, false);
  assert.equal($('search-index-cancel-btn').hidden, true);
});

test('renderStatus uses the singular in the notice for one outdated document', () => {
  const { renderStatus } = loadFixture();
  renderStatus(baseStatus({ outdated: true, outdated_documents: 1 }));
  assert.match($('search-index-notice').textContent, /^1 document is still indexed/);
});

test('renderStatus disables the button when nothing is outdated and nothing runs', () => {
  const { renderStatus } = loadFixture();
  renderStatus(baseStatus());
  assert.equal($('search-index-rebuild-btn').disabled, true);
  assert.equal($('search-index-notice').hidden, true);
});

test('renderStatus shows live progress, Cancel and no notice while a rebuild runs', () => {
  const { renderStatus } = loadFixture();
  renderStatus(baseStatus({
    outdated: true, outdated_documents: 50, in_progress: true, total: 200, documents: 40, skipped: 10,
    hash_embeddings: 40, started_at: '2026-01-02T03:04:05Z',
  }));
  assert.equal($('search-index-status').textContent, 'Rebuilding…');
  assert.equal($('search-index-rebuild-btn').disabled, true);
  assert.equal($('search-index-cancel-btn').hidden, false);
  assert.equal($('search-index-cancel-btn').disabled, false);
  assert.equal($('search-index-notice').hidden, true);
  const values = kvValuesByKey($('search-index-progress'));
  assert.equal(values['Progress'], '50 / 200 document(s) (25%)');
  assert.equal(values['Rebuilt'], '40');
  assert.equal(values['Skipped'], '10');
  assert.equal(values['Hash vectors refreshed'], '40');
  assert.ok(values['Started']);
  assert.equal(values['Failed so far'], undefined);
  assert.equal($('search-index-progress').querySelector('.progress-bar').getAttribute('aria-valuenow'), '25');
});

test('renderStatus shows failures live and omits optional rows when absent', () => {
  const { renderStatus } = loadFixture();
  renderStatus(baseStatus({ outdated: true, in_progress: true, total: 10, documents: 3, failed: 2, hash_enabled: false }));
  const values = kvValuesByKey($('search-index-progress'));
  assert.equal(values['Failed so far'], '2');
  assert.equal(values['Skipped'], undefined);
  assert.equal(values['Hash vectors refreshed'], undefined);
  assert.equal(values['Started'], undefined);
});

test('renderStatus says canceling and disables Cancel once cancel was requested', () => {
  const { renderStatus } = loadFixture();
  renderStatus(baseStatus({ outdated: true, in_progress: true, cancel_requested: true, total: 10 }));
  assert.match($('search-index-status').textContent, /^Canceling…/);
  assert.equal($('search-index-cancel-btn').disabled, true);
});

test('renderStatus reports an interrupted run, keeps Rebuild enabled and shows Cancel', () => {
  const { renderStatus } = loadFixture();
  renderStatus(baseStatus({ outdated: true, in_progress: true, stale: true, total: 100, documents: 30 }));
  assert.match($('search-index-status').textContent, /^Interrupted:/);
  assert.equal($('search-index-rebuild-btn').disabled, false);
  assert.equal($('search-index-cancel-btn').hidden, false);
  assert.equal($('search-index-notice').hidden, false);
  assert.equal(kvValuesByKey($('search-index-progress'))['Progress'], '30 / 100 document(s) (30%)');
});

test('renderStatus keeps Rebuild enabled for a stale run even with nothing outdated', () => {
  const { renderStatus } = loadFixture();
  renderStatus(baseStatus({ in_progress: true, stale: true, total: 5, documents: 5 }));
  assert.equal($('search-index-rebuild-btn').disabled, false);
});

test('renderStatus shows the last finished run', () => {
  const { renderStatus } = loadFixture();
  renderStatus(baseStatus({
    last_run_at: '2026-01-02T03:04:05Z', documents: 100, skipped: 2, hash_embeddings: 100,
    duration_ms: 61000, completed_version: 2,
  }));
  assert.match($('search-index-status').textContent, /^Last run: /);
  const values = kvValuesByKey($('search-index-result'));
  assert.equal(values['Documents rebuilt'], '100');
  assert.equal(values['Failed'], '0');
  assert.equal(values['Skipped'], '2');
  assert.equal(values['Hash vectors refreshed'], '100');
  assert.equal(values['Duration'], '1 min 1 s');
  assert.equal(values['Index verified at tokenizer version'], '2');
  assert.equal(values['Last error'], undefined);
  assert.equal($('search-index-progress').textContent, '');
});

test('renderStatus omits hash and verified-version rows when they do not apply', () => {
  const { renderStatus } = loadFixture();
  renderStatus(baseStatus({ last_run_at: '2026-01-02T03:04:05Z', hash_enabled: false, completed_version: 0 }));
  const values = kvValuesByKey($('search-index-result'));
  assert.equal(values['Hash vectors refreshed'], undefined);
  assert.equal(values['Index verified at tokenizer version'], undefined);
});

test('renderStatus reports a canceled run', () => {
  const { renderStatus } = loadFixture();
  renderStatus(baseStatus({ last_run_at: '2026-01-02T03:04:05Z', canceled: true, outdated: true, outdated_documents: 3 }));
  assert.match($('search-index-status').textContent, /^Last run: canceled at .*already rebuilt stay rebuilt\.$/);
});

test('renderStatus reports a run with failures and shows the last error', () => {
  const { renderStatus } = loadFixture();
  renderStatus(baseStatus({
    last_run_at: '2026-01-02T03:04:05Z', failed: 2, last_error: 'db locked', outdated: true, outdated_documents: 2,
  }));
  assert.match($('search-index-status').textContent, /finished with errors/);
  assert.equal(kvValuesByKey($('search-index-result'))['Last error'], 'db locked');
});

test('renderStatus reports a run that only has a last error as finished with errors', () => {
  const { renderStatus } = loadFixture();
  renderStatus(baseStatus({ last_run_at: '2026-01-02T03:04:05Z', last_error: 'boom' }));
  assert.match($('search-index-status').textContent, /finished with errors/);
});

test('renderStatus schedules exactly one poll while live, and clears it after', () => {
  const originalSetTimeout = global.setTimeout;
  const originalClearTimeout = global.clearTimeout;
  const scheduled = [];
  let cleared = 0;
  global.setTimeout = (fn, ms) => { scheduled.push(ms); return 'fake-timer'; };
  global.clearTimeout = () => { cleared++; };
  try {
    const { renderStatus } = loadFixture();
    renderStatus(baseStatus({ in_progress: true, outdated: true }));
    renderStatus(baseStatus({ in_progress: true, outdated: true }));
    assert.deepEqual(scheduled, [2000]);
    renderStatus(baseStatus());
    assert.equal(cleared, 1);
  } finally {
    global.setTimeout = originalSetTimeout;
    global.clearTimeout = originalClearTimeout;
  }
});

test('renderStatus does not poll an interrupted run', () => {
  const originalSetTimeout = global.setTimeout;
  const scheduled = [];
  global.setTimeout = (fn, ms) => { scheduled.push(ms); return 'fake-timer'; };
  try {
    const { renderStatus } = loadFixture();
    renderStatus(baseStatus({ in_progress: true, stale: true, outdated: true }));
    assert.deepEqual(scheduled, []);
  } finally {
    global.setTimeout = originalSetTimeout;
  }
});

test('the poll callback reloads the status', async () => {
  const originalSetTimeout = global.setTimeout;
  const callbacks = [];
  global.setTimeout = (fn) => { callbacks.push(fn); return 'fake-timer'; };
  let fetches = 0;
  try {
    const { renderStatus } = loadFixture(async () => { fetches++; return { ok: true, json: async () => baseStatus() }; });
    renderStatus(baseStatus({ in_progress: true, outdated: true }));
    const before = fetches;
    callbacks[callbacks.length - 1]();
    global.setTimeout = originalSetTimeout;
    await tick();
    assert.equal(fetches, before + 1);
  } finally {
    global.setTimeout = originalSetTimeout;
  }
});

test('loadStatus reports the error message on a failed fetch', async () => {
  loadFixture(async () => ({ ok: false, status: 500, text: async () => 'db down' }));
  await tick();
  assert.equal($('search-index-status').textContent, 'Could not load search index status: db down');
});

test('clicking Rebuild posts a start request and then reloads the status', async () => {
  loadFixture();
  await tick();
  let posted = null;
  global.fetch = async (url, opts) => {
    if (opts && opts.method === 'POST') {
      posted = url;
      return { ok: true, json: async () => ({ started: true }) };
    }
    return { ok: true, json: async () => baseStatus({ outdated: true, in_progress: true, total: 10, documents: 1 }) };
  };
  $('search-index-rebuild-btn').dispatchEvent(new window.Event('click'));
  await tick();
  await tick();
  assert.equal(posted, '/admin/api/search-index/rebuild');
  assert.equal($('search-index-status').textContent, 'Rebuilding…');
  assert.equal($('search-index-rebuild-btn').disabled, true);
});

test('clicking Rebuild reports the error and re-enables the button on failure', async () => {
  loadFixture();
  await tick();
  global.fetch = async (url, opts) => {
    if (opts && opts.method === 'POST') {
      return { ok: false, status: 409, text: async () => 'a search index rebuild is already in progress' };
    }
    return { ok: true, json: async () => baseStatus() };
  };
  $('search-index-rebuild-btn').dispatchEvent(new window.Event('click'));
  await tick();
  await tick();
  assert.equal($('search-index-status').textContent, 'Could not start rebuild: a search index rebuild is already in progress');
  assert.equal($('search-index-rebuild-btn').disabled, false);
});

test('clicking Cancel posts a cancel request and reloads the status', async () => {
  loadFixture();
  await tick();
  let posted = null;
  global.fetch = async (url, opts) => {
    if (opts && opts.method === 'POST') {
      posted = url;
      return { ok: true, json: async () => ({ cancel_requested: true }) };
    }
    return { ok: true, json: async () => baseStatus({ outdated: true, in_progress: true, cancel_requested: true, total: 10 }) };
  };
  $('search-index-cancel-btn').dispatchEvent(new window.Event('click'));
  await tick();
  await tick();
  assert.equal(posted, '/admin/api/search-index/cancel');
  assert.match($('search-index-status').textContent, /^Canceling…/);
  assert.equal($('search-index-cancel-btn').disabled, true);
});

test('clicking Cancel reports the error and re-enables the button on failure', async () => {
  loadFixture();
  await tick();
  global.fetch = async (url, opts) => {
    if (opts && opts.method === 'POST') {
      return { ok: false, status: 409, text: async () => 'no search index rebuild is in progress' };
    }
    return { ok: true, json: async () => baseStatus() };
  };
  $('search-index-cancel-btn').dispatchEvent(new window.Event('click'));
  await tick();
  await tick();
  assert.equal($('search-index-status').textContent, 'Could not cancel: no search index rebuild is in progress');
  assert.equal($('search-index-cancel-btn').disabled, false);
});

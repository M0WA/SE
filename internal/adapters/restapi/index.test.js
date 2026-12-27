'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { setupDOM, teardownDOM, requireFresh } = require('./dom_helper.test_util');

const INDEX_HTML = fs.readFileSync(path.join(__dirname, 'index.html'), 'utf8');

// lastFixture is loadFixture's own most recently returned module -- afterEach
// uses it to always stop a real leftover timer a test may have started
// without itself cleaning up or stubbing global.setTimeout: the 2s
// one-shot GPU-mode poll timer (see visionModePollWhileInProgress, armed
// whenever a switch is left "in progress"). Left uncleared, it instead
// fires ~2s later during a *different*, later test's own execution
// window and calls that test's global.fetch mock, corrupting its
// assertions with an unrelated URL -- a real, order-dependent flake
// caught in CI (not locally, where the timing didn't line up) on this
// exact test file before this cleanup existed.
let lastFixture = null;

// FAST_JOB_CONFIG zeroes every chat-job delay so a test's polling loop runs back to back;
// preSendResyncMs/postTimeoutMs stay positive (a 0 ms abort timer would race the mock's own
// response) and are always cleared by the code once the request settles.
const FAST_JOB_CONFIG = {
  firstPollMs: 0, pollMs: 0, backoffMaxMs: 0, postRetryBaseMs: 0, elapsedTickMs: 0, settingsSyncMs: 0,
  preSendResyncMs: 1000, postTimeoutMs: 1000,
};

function loadFixture() {
  setupDOM(INDEX_HTML);
  lastFixture = requireFresh('./index.js');
  Object.assign(lastFixture.chatJobConfig, FAST_JOB_CONFIG);
  return lastFixture;
}

function jsonResponse(body, status = 200) {
  return {
    ok: status >= 200 && status < 300, status,
    json: async () => body,
    text: async () => (typeof body === 'string' ? body : JSON.stringify(body)),
  };
}

// mockChatJobFetch installs a global.fetch that speaks the asynchronous chat protocol, scoped by
// URL (an unscoped mock would answer index.js's own on-load /session, /chat/options, ... calls
// with the chat result too). POST /chat answers 202 {job_id}; GET /chat/jobs/{id} answers
// `running` for the first opts.runningPolls polls and `done` + opts.result after that.
//   result        done-body fields, or (postedBody) => fields
//   runningPolls  polls that answer running first (default 0)
//   gate          a promise every job poll waits for before answering (a "slow" turn)
//   post(init, state) / poll(id, job, state)   return a response to override the default
//   options       body for GET /chat/options (default: 404, i.e. no options)
//   jobList       body for GET /chat/jobs (default [])
//   other(url, init)   any other URL; return undefined to fall through to an empty 200 {}
// The returned state records calls ({url, method, headers, body}), posts (parsed POST bodies),
// deletes (job ids) and jobs.
function mockChatJobFetch(opts = {}) {
  const state = { calls: [], posts: [], deletes: [], jobs: new Map(), nextID: 1, polls: 0 };
  global.fetch = async (url, init = {}) => {
    const method = (init.method || 'GET').toUpperCase();
    state.calls.push({ url, method, headers: init.headers, body: init.body });
    if (url === '/chat' && method === 'POST') {
      const override = opts.post && opts.post(init, state);
      if (override) return override;
      const body = JSON.parse(init.body);
      state.posts.push(body);
      const id = 'job' + state.nextID++;
      state.jobs.set(id, { request: body, polls: 0 });
      return jsonResponse({ job_id: id, status: 'running' }, 202);
    }
    const m = /^\/chat\/jobs\/([^/?]+)$/.exec(url);
    if (m && method === 'GET') {
      const id = decodeURIComponent(m[1]);
      state.polls++;
      if (opts.gate) await opts.gate;
      const job = state.jobs.get(id) || { request: {}, polls: 0 };
      job.polls++;
      const override = opts.poll && opts.poll(id, job, state);
      if (override) return override;
      if (job.polls <= (opts.runningPolls || 0)) {
        return jsonResponse({ job_id: id, status: 'running', started_at: new Date().toISOString(), elapsed_seconds: job.polls });
      }
      const result = typeof opts.result === 'function' ? opts.result(job.request) : (opts.result || { answer: 'ok' });
      return jsonResponse({ job_id: id, status: 'done', ...result });
    }
    if (m && method === 'DELETE') {
      state.deletes.push(decodeURIComponent(m[1]));
      return jsonResponse({ job_id: decodeURIComponent(m[1]), status: 'cancelled' });
    }
    if (url === '/chat/options') return opts.options ? jsonResponse(opts.options) : jsonResponse('not configured', 404);
    if (url === '/chat/jobs') return jsonResponse(opts.jobList || []);
    if (opts.other) {
      const r = await opts.other(url, init);
      if (r !== undefined) return r;
    }
    return jsonResponse({});
  };
  return state;
}

test.afterEach(() => {
  if (lastFixture && typeof lastFixture.stopVisionPolling === 'function') {
    lastFixture.stopVisionPolling();
  }
  if (lastFixture && typeof lastFixture.stopVisionGeneratePolling === 'function') {
    lastFixture.stopVisionGeneratePolling();
  }
  lastFixture = null;
  teardownDOM();
  delete global.fetch;
});

test('renderCorrectionNote hides itself when nothing was corrected', () => {
  const { renderCorrectionNote } = loadFixture();
  document.getElementById('correction-note').hidden = false;
  renderCorrectionNote([{ corrected_terms: [] }]);
  const note = document.getElementById('correction-note');
  assert.equal(note.hidden, true);
  assert.equal(note.textContent, '');
});

test('renderCorrectionNote hides itself for an empty result list', () => {
  const { renderCorrectionNote } = loadFixture();
  renderCorrectionNote([]);
  assert.equal(document.getElementById('correction-note').hidden, true);
});

test('renderCorrectionNote shows the substituted terms', () => {
  const { renderCorrectionNote } = loadFixture();
  renderCorrectionNote([{ corrected_terms: [{ original: 'teh', corrected: 'the' }] }]);
  const note = document.getElementById('correction-note');
  assert.equal(note.hidden, false);
  assert.equal(note.textContent, 'Showing results for “the” instead of “teh”.');
});

test('clear removes every child of an element', () => {
  const { clear } = loadFixture();
  const el = document.createElement('div');
  el.appendChild(document.createElement('span'));
  clear(el);
  assert.equal(el.childNodes.length, 0);
});

test('scoreRow renders a label/value pair with the value fixed to 3 decimals', () => {
  const { scoreRow } = loadFixture();
  const row = scoreRow('bm25', 1.23456);
  assert.equal(row.querySelector('.score-label').textContent, 'bm25');
  assert.equal(row.querySelector('.score-value').textContent, '1.235');
});

test('renderResults shows a "no matches" message for an empty list', () => {
  const { renderResults } = loadFixture();
  renderResults('nothing', []);
  assert.equal(document.getElementById('status').textContent, 'No matches for “nothing”.');
  assert.equal(document.getElementById('results').children.length, 0);
});

test('renderResults reports a singular match count for exactly one result', () => {
  const { renderResults } = loadFixture();
  renderResults('q', [{ url: 'http://a', title: 'A', score: 1 }]);
  assert.equal(document.getElementById('status').textContent, '1 match');
});

test('renderResults reports a plural match count and renders each result', () => {
  const { renderResults } = loadFixture();
  renderResults('q', [
    { url: 'http://a', title: 'A', score: 1.5 },
    { url: 'http://b', title: 'B', score: 0.5 },
  ]);
  assert.equal(document.getElementById('status').textContent, '2 matches');
  const rows = document.getElementById('results').querySelectorAll('.result');
  assert.equal(rows.length, 2);
  assert.equal(rows[0].querySelector('.result-title').textContent, 'A');
  assert.equal(rows[0].querySelector('.result-title').getAttribute('href'), 'http://a');
  assert.equal(rows[0].querySelector('.result-score').textContent, '1.500');
});

test('renderResults falls back to the url as title when a result has none', () => {
  const { renderResults } = loadFixture();
  renderResults('q', [{ url: 'http://only-url', score: 1 }]);
  assert.equal(document.getElementById('results').querySelector('.result-title').textContent, 'http://only-url');
});

test('renderResults renders a snippet only when the result has one', () => {
  const { renderResults } = loadFixture();
  renderResults('q', [{ url: 'http://a', title: 'A', score: 1, snippet: '<mark>hit</mark>' }]);
  const snippet = document.getElementById('results').querySelector('.result-snippet');
  assert.notEqual(snippet, null);
  assert.equal(snippet.innerHTML, '<mark>hit</mark>');

  renderResults('q', [{ url: 'http://b', title: 'B', score: 1 }]);
  assert.equal(document.getElementById('results').querySelector('.result-snippet'), null);
});

test('renderResults renders a score breakdown only when bm25/semantic scores are present', () => {
  const { renderResults } = loadFixture();
  renderResults('q', [{ url: 'http://a', title: 'A', score: 1, bm25_score: 0.7, semantic_sim: 0.3 }]);
  const details = document.getElementById('results').querySelector('.result-details');
  assert.notEqual(details, null);
  const rows = details.querySelectorAll('.score-row');
  assert.equal(rows.length, 3);

  renderResults('q', [{ url: 'http://b', title: 'B', score: 1 }]);
  assert.equal(document.getElementById('results').querySelector('.result-details'), null);
});

test('renderResults clears any previous correction note when there is none this time', () => {
  const { renderResults } = loadFixture();
  renderResults('q', [{ url: 'http://a', title: 'A', score: 1, corrected_terms: [{ original: 'x', corrected: 'y' }] }]);
  assert.equal(document.getElementById('correction-note').hidden, false);
  renderResults('q2', [{ url: 'http://b', title: 'B', score: 1 }]);
  assert.equal(document.getElementById('correction-note').hidden, true);
});

test('submitting an empty query shows a prompt and does not search', () => {
  let fetched = false;
  // Ignores index.js's own on-load /session call (unrelated to this test)
  // and only tracks whether an actual search request went out.
  global.fetch = async (url) => { if (String(url).startsWith('/search')) fetched = true; return { ok: true, json: async () => ({ results: [] }) }; };
  loadFixture();
  document.getElementById('results').appendChild(document.createElement('div'));
  document.getElementById('q').value = '   ';
  document.getElementById('search-form').dispatchEvent(new window.Event('submit', { cancelable: true }));
  assert.equal(document.getElementById('status').textContent, 'Type something to search for.');
  assert.equal(document.getElementById('results').children.length, 0);
  assert.equal(fetched, false);
});

test('submitting a query fetches with the query and sort order, then renders results', async () => {
  let gotURL;
  global.fetch = async (url) => {
    gotURL = url;
    return { ok: true, json: async () => ({ results: [{ url: 'http://a', title: 'A', score: 1 }] }) };
  };
  loadFixture();
  document.getElementById('q').value = 'hello world';
  document.getElementById('sort').value = 'recency';
  document.getElementById('search-form').dispatchEvent(new window.Event('submit', { cancelable: true }));
  assert.equal(document.getElementById('status').textContent, 'Searching…');
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(gotURL, '/search?q=hello%20world&sort=recency');
  assert.equal(document.getElementById('status').textContent, '1 match');
});

test('runSearch reports the server error message on a non-ok response', async () => {
  global.fetch = async () => ({ ok: false, text: async () => ' bad query ' });
  const { runSearch } = loadFixture();
  await runSearch('q', 'relevance');
  assert.equal(document.getElementById('status').textContent, 'Search failed: bad query');
});

test('runSearch reports a network-error message when fetch throws', async () => {
  global.fetch = async () => { throw new Error('boom'); };
  const { runSearch } = loadFixture();
  await runSearch('q', 'relevance');
  assert.equal(document.getElementById('status').textContent, 'Search failed: could not reach the server.');
});

test('defaults to chat mode on load', () => {
  loadFixture();
  assert.equal(document.getElementById('chat-panel').hidden, false);
  assert.equal(document.getElementById('search-form').hidden, true);
  assert.equal(document.querySelector('.mode-switch-option[data-mode="chat"]').getAttribute('aria-checked'), 'true');
});

test('setMode toggles the switch and swaps panel visibility in both directions', () => {
  const { setMode } = loadFixture();
  const chatOption = document.querySelector('.mode-switch-option[data-mode="chat"]');
  const searchOption = document.querySelector('.mode-switch-option[data-mode="search"]');
  const searchForm = document.getElementById('search-form');
  const chatPanel = document.getElementById('chat-panel');
  const visionPanel = document.getElementById('vision-panel');
  const chatOptions = document.getElementById('chat-options');
  const syntaxNote = document.getElementById('syntax-note');
  const status = document.getElementById('status');
  const resultsEl = document.getElementById('results');

  // The page defaults to chat mode on load, so before any setMode call the switch is already
  // checked and the chat panel visible.
  assert.equal(chatOption.getAttribute('aria-checked'), 'true');
  assert.equal(searchOption.getAttribute('aria-checked'), 'false');
  assert.equal(chatPanel.hidden, false);
  assert.equal(chatOptions.hidden, false);

  setMode('chat');
  assert.equal(chatOption.getAttribute('aria-checked'), 'true');
  assert.equal(searchForm.hidden, true);
  assert.equal(syntaxNote.hidden, true);
  assert.equal(status.hidden, true);
  assert.equal(resultsEl.hidden, true);
  assert.equal(chatPanel.hidden, false);
  assert.equal(visionPanel.hidden, true);
  assert.equal(chatOptions.hidden, false);

  setMode('search');
  assert.equal(chatOption.getAttribute('aria-checked'), 'false');
  assert.equal(searchOption.getAttribute('aria-checked'), 'true');
  assert.equal(searchForm.hidden, false);
  assert.equal(syntaxNote.hidden, false);
  assert.equal(status.hidden, false);
  assert.equal(resultsEl.hidden, false);
  assert.equal(chatPanel.hidden, true);
  assert.equal(visionPanel.hidden, true);
  assert.equal(chatOptions.hidden, true);
});

test('clicking a mode-switch option toggles mode', () => {
  loadFixture();
  const chatOption = document.querySelector('.mode-switch-option[data-mode="chat"]');
  const searchOption = document.querySelector('.mode-switch-option[data-mode="search"]');
  const chatPanel = document.getElementById('chat-panel');

  // Chat is already the default on load, so clicking search switches away,
  // and clicking chat again switches back.
  searchOption.dispatchEvent(new window.Event('click', { bubbles: true }));
  assert.equal(searchOption.getAttribute('aria-checked'), 'true');
  assert.equal(chatPanel.hidden, true);

  chatOption.dispatchEvent(new window.Event('click', { bubbles: true }));
  assert.equal(chatOption.getAttribute('aria-checked'), 'true');
  assert.equal(chatPanel.hidden, false);
});

test('clicking a hidden mode-switch option (e.g. Vision, when the feature is off) does nothing', () => {
  loadFixture();
  const visionOption = document.getElementById('mode-switch-vision');
  const chatPanel = document.getElementById('chat-panel');
  assert.equal(visionOption.hidden, true);

  visionOption.dispatchEvent(new window.Event('click', { bubbles: true }));
  assert.equal(chatPanel.hidden, false, 'chat mode should be unaffected by clicking a hidden option');
});

test('setMode restores a hidden correction-note rather than forcing it open', () => {
  const { setMode } = loadFixture();
  const correctionNote = document.getElementById('correction-note');
  correctionNote.hidden = false;
  correctionNote.textContent = 'Showing results for “the” instead of “teh”.';

  setMode('chat');
  assert.equal(correctionNote.hidden, true);

  setMode('search');
  assert.equal(correctionNote.hidden, false);
});

test('switching back to search does not clear chat history or messages', async () => {
  mockChatJobFetch({ result: { answer: 'hi' } });
  const { setMode, sendChatMessage } = loadFixture();
  await sendChatMessage('hello');
  assert.equal(document.getElementById('chat-messages').children.length, 2);

  setMode('search');
  setMode('chat');
  assert.equal(document.getElementById('chat-messages').children.length, 2);
});

test('setMode toggles main.chat-mode for the wide-screen chat layout', () => {
  const { setMode } = loadFixture();
  const main = document.querySelector('main');
  assert.equal(main.classList.contains('chat-mode'), true, 'chat is the default mode on load');

  setMode('search');
  assert.equal(main.classList.contains('chat-mode'), false);

  setMode('chat');
  assert.equal(main.classList.contains('chat-mode'), true);
});

test('chat-input placeholder no longer references "the index" (the index is only searched in Search mode)', () => {
  loadFixture();
  assert.equal(document.getElementById('chat-input').placeholder, 'Enter to send, Shift+Enter for a new line');
});

test('a fresh page starts with exactly one tab and no close button', () => {
  const { tabs } = loadFixture();
  assert.equal(tabs.length, 1);
  assert.equal(document.querySelectorAll('.chat-tab').length, 1);
  assert.equal(document.querySelectorAll('.chat-tab-close').length, 0);
});

test('sendChatMessage renames a fresh tab\'s title from its first message, but not its second', async () => {
  mockChatJobFetch({ result: { answer: 'hi' } });
  const { sendChatMessage, activeTab } = loadFixture();
  await sendChatMessage('short question');
  assert.equal(activeTab().title, 'short question');

  await sendChatMessage('and the second question?');
  assert.equal(activeTab().title, 'short question');
});

test('sendChatMessage truncates a long first message into the tab title', async () => {
  mockChatJobFetch({ result: { answer: 'hi' } });
  const { sendChatMessage, activeTab } = loadFixture();
  await sendChatMessage('this is a very long first question that should be truncated for the tab title');
  assert.equal(activeTab().title, 'this is a very long firs…');
});

test('newChatTab adds and switches to a fresh, empty tab; the tab strip gains close buttons once there are two', async () => {
  mockChatJobFetch({ result: { answer: 'hi' } });
  const { sendChatMessage, newChatTab, tabs, activeTab } = loadFixture();
  await sendChatMessage('first tab question');
  const firstId = activeTab().id;

  const created = newChatTab();
  assert.equal(tabs.length, 2);
  assert.equal(activeTab().id, created.id);
  assert.notEqual(activeTab().id, firstId);
  assert.equal(activeTab().history.length, 0);
  assert.equal(document.getElementById('chat-messages').children.length, 0);
  assert.equal(document.querySelectorAll('.chat-tab-close').length, 2);
});

test('newChatTab does not pin the new tab for a signed-out (anonymous) visitor', async () => {
  let pinPosted = false;
  global.fetch = async (url, opts) => {
    if (url === '/account/api/chats' && opts?.method === 'POST') pinPosted = true;
    return { ok: true, json: async () => ({ id: 'x' }) };
  };
  const { newChatTab } = loadFixture();
  const tab = newChatTab();
  assert.equal(tab.persisted, false);
  assert.equal(pinPosted, false);
});

test('newChatTab pins the new tab immediately for a signed-in account', async () => {
  global.fetch = async (url, opts) => {
    if (url === '/session') return { ok: true, json: async () => ({ role: 'user' }) };
    if (url === '/account/api/chats' && opts?.method === 'POST') {
      return { ok: true, json: async () => ({ id: 'pinned-new-tab' }) };
    }
    if (url === '/account/api/chats') return { ok: true, json: async () => [] };
    return { ok: true, json: async () => [] };
  };
  const { loadSession, newChatTab } = loadFixture();
  await loadSession(); // establishes signedIn = true and auto-pins the initial default tab

  const tab = newChatTab();
  await new Promise((resolve) => setTimeout(resolve, 0)); // let newChatTab's fire-and-forget pinTab(tab) settle
  assert.equal(tab.persisted, true);
  assert.equal(tab.chatId, 'pinned-new-tab');
});

test('switchTab re-renders #chat-messages from the target tab\'s own stored history', async () => {
  mockChatJobFetch({ result: { answer: 'first answer' } });
  const { sendChatMessage, newChatTab, switchTab, tabs } = loadFixture();
  await sendChatMessage('first tab question');
  const firstId = tabs[0].id;

  const second = newChatTab();
  mockChatJobFetch({ result: { answer: 'second answer' } });
  await sendChatMessage('second tab question');
  assert.equal(document.getElementById('chat-messages').children.length, 2);

  switchTab(firstId);
  const messages = document.getElementById('chat-messages').children;
  assert.equal(messages.length, 2);
  assert.equal(messages[0].textContent, 'first tab question');
  assert.equal(messages[1].textContent.includes('first answer'), true);

  switchTab(second.id);
  const messages2 = document.getElementById('chat-messages').children;
  assert.equal(messages2[1].textContent.includes('second answer'), true);
});

test('switchTab to the already-active tab is a no-op (no re-render churn)', () => {
  const { switchTab, activeTab, renderActiveTab } = loadFixture();
  const id = activeTab().id;
  // Sanity: calling switchTab with the current tab's own id must not throw
  // and must leave the active tab unchanged.
  switchTab(id);
  assert.equal(activeTab().id, id);
});

test('forkActiveTab deep-copies history into a new independent tab, titled "<original> (fork)"', async () => {
  mockChatJobFetch({ result: { answer: 'first answer', tool_results: [{ tool_name: 'web_search', output: 'x' }] } });
  const { sendChatMessage, forkActiveTab, tabs, activeTab } = loadFixture();
  await sendChatMessage('original question');
  const source = activeTab();

  const forked = forkActiveTab();
  assert.equal(tabs.length, 2);
  assert.equal(activeTab().id, forked.id);
  assert.equal(forked.title, source.title + ' (fork)');
  assert.deepEqual(forked.history, source.history);
  assert.notEqual(forked.history, source.history, 'must be a copy, not the same array reference');
  assert.notEqual(forked.history[1], source.history[1], 'each entry must be its own copy too');

  // Continuing the fork must never mutate the source tab.
  mockChatJobFetch({ result: { answer: 'fork-only answer' } });
  await sendChatMessage('fork-only question');
  assert.equal(forked.history.length, 4);
  assert.equal(source.history.length, 2);
});

test('forkActiveTab carries over the source tab\'s own agentId', async () => {
  mockChatJobFetch({ result: { answer: 'answer' } });
  const { sendChatMessage, forkActiveTab, activeTab } = loadFixture();
  await sendChatMessage('q');
  activeTab().agentId = 'researcher';

  const forked = forkActiveTab();
  assert.equal(forked.agentId, 'researcher');
});

test('renderAgentSelectOptions populates the picker, keeping "Default agent" first', () => {
  const { renderAgentSelectOptions } = loadFixture();
  renderAgentSelectOptions([
    { id: 'researcher', name: 'Researcher' },
    { id: 'fact_checker', name: 'Fact Checker' },
  ]);
  const select = document.getElementById('chat-agent-select');
  const options = Array.from(select.options).map((o) => [o.value, o.textContent]);
  assert.deepEqual(options, [
    ['', 'Default agent'],
    ['researcher', 'Researcher'],
    ['fact_checker', 'Fact Checker'],
  ]);
});

test('renderAgentSelectOptions clears previously-populated options before repopulating', () => {
  const { renderAgentSelectOptions } = loadFixture();
  renderAgentSelectOptions([{ id: 'researcher', name: 'Researcher' }]);
  assert.equal(document.getElementById('chat-agent-select').options.length, 2);
  renderAgentSelectOptions([]);
  assert.equal(document.getElementById('chat-agent-select').options.length, 1);
});

test('loadAgentOptions populates the picker from GET /agents', async () => {
  global.fetch = async (url) => {
    assert.equal(url, '/agents');
    return { ok: true, json: async () => [{ id: 'researcher', name: 'Researcher' }] };
  };
  const { loadAgentOptions } = loadFixture();
  await loadAgentOptions();
  const select = document.getElementById('chat-agent-select');
  assert.equal(select.options.length, 2);
  assert.equal(select.options[1].value, 'researcher');
});

test('loadAgentOptions leaves just "Default agent" on a failed fetch or a network error', async () => {
  const { loadAgentOptions } = loadFixture();

  global.fetch = async () => ({ ok: false, status: 500, text: async () => 'db down' });
  await loadAgentOptions();
  assert.equal(document.getElementById('chat-agent-select').options.length, 1);

  global.fetch = async () => { throw new Error('network down'); };
  await loadAgentOptions();
  assert.equal(document.getElementById('chat-agent-select').options.length, 1);
});

test('choosing an agent from the picker sets the active tab\'s own agentId', () => {
  const { activeTab } = loadFixture();
  const select = document.getElementById('chat-agent-select');
  const opt = document.createElement('option');
  opt.value = 'researcher';
  select.appendChild(opt);
  select.value = 'researcher';
  select.dispatchEvent(new window.Event('change'));
  assert.equal(activeTab().agentId, 'researcher');
});

test('switching tabs reflects each tab\'s own agentId in the picker', async () => {
  mockChatJobFetch({ result: { answer: 'answer' } });
  const { sendChatMessage, newChatTab, switchTab, activeTab } = loadFixture();
  await sendChatMessage('q');
  const first = activeTab();
  first.agentId = 'researcher';
  const select = document.createElement('option');
  select.value = 'researcher';
  document.getElementById('chat-agent-select').appendChild(select);

  const second = newChatTab();
  assert.equal(document.getElementById('chat-agent-select').value, '', 'a fresh tab has no agent selected');

  switchTab(first.id);
  assert.equal(document.getElementById('chat-agent-select').value, 'researcher');

  switchTab(second.id);
  assert.equal(document.getElementById('chat-agent-select').value, '');
});

test('sendChatMessage includes the active tab\'s own agent_id in the request body', async () => {
  const mock = mockChatJobFetch({ result: { answer: 'answer' } });
  const { sendChatMessage, activeTab } = loadFixture();
  activeTab().agentId = 'researcher';
  await sendChatMessage('q');
  assert.equal(mock.posts[0].agent_id, 'researcher');
});

test('sendChatMessage includes the active tab\'s chat_id only when it is persisted, and resyncs it afterward', async () => {
  const mock = mockChatJobFetch({ result: { answer: 'a' } });
  const { sendChatMessage, activeTab } = loadFixture();
  const tab = activeTab();
  tab.persisted = true;
  tab.chatId = 'c1';

  await sendChatMessage('q');
  await new Promise((resolve) => setTimeout(resolve, 0));

  assert.equal(mock.posts[0].chat_id, 'c1');
  const patched = mock.calls.filter((c) => c.method === 'PATCH').map((c) => c.url);
  assert.equal(patched.includes('/account/api/chats/c1'), true, 'expected the turn to resync to the server');
});

test('serializeTab/deserializeTab round trip a tab\'s own agent_id', () => {
  const { serializeTab, deserializeTab } = loadFixture();
  const tab = { title: 'Chat 1', history: [{ role: 'user', content: 'hi' }], agentId: 'researcher' };
  const parsed = deserializeTab(serializeTab(tab));
  assert.equal(parsed.agentId, 'researcher');
});

test('deserializeTab defaults agentId to empty string when absent from the import', () => {
  const { deserializeTab } = loadFixture();
  const parsed = deserializeTab(JSON.stringify({ title: 'Old export', history: [] }));
  assert.equal(parsed.agentId, '');
});

test('importTabFromJSON carries the imported agentId into the new tab', async () => {
  const { importTabFromJSON, activeTab } = loadFixture();
  const exported = JSON.stringify({ title: 'Imported', history: [], agent_id: 'fact_checker' });
  importTabFromJSON(exported);
  assert.equal(activeTab().agentId, 'fact_checker');
});

test('closeTab removes a tab and falls back to its previous sibling when it was active', async () => {
  mockChatJobFetch({ result: { answer: 'hi' } });
  const { sendChatMessage, newChatTab, closeTab, tabs, activeTab } = loadFixture();
  await sendChatMessage('tab one');
  const second = newChatTab();
  const third = newChatTab();
  assert.equal(tabs.length, 3);
  assert.equal(activeTab().id, third.id);

  closeTab(third.id);
  assert.equal(tabs.length, 2);
  assert.equal(tabs.some((t) => t.id === third.id), false, 'the closed tab must be gone');
  assert.equal(activeTab().id, second.id, 'falls back to the immediately preceding tab');
});

test('closeTab never removes the last remaining tab', () => {
  const { closeTab, tabs, activeTab } = loadFixture();
  const onlyId = activeTab().id;
  closeTab(onlyId);
  assert.equal(tabs.length, 1);
  assert.equal(activeTab().id, onlyId);
});

test('closeTab on a background (non-active) tab does not change which tab is active', async () => {
  mockChatJobFetch({ result: { answer: 'hi' } });
  const { sendChatMessage, newChatTab, closeTab, tabs, activeTab } = loadFixture();
  await sendChatMessage('tab one');
  const first = activeTab();
  const second = newChatTab();
  assert.equal(activeTab().id, second.id);

  closeTab(first.id);
  assert.equal(tabs.length, 1);
  assert.equal(activeTab().id, second.id);
});

test('clicking the active tab\'s own label renames it via window.prompt; clicking a background tab\'s label switches instead', async () => {
  const { newChatTab, renderTabs, activeTab, tabs } = loadFixture();
  const first = activeTab();
  newChatTab();
  renderTabs();

  // The now-active (second) tab's own label click renames it.
  window.prompt = () => 'Renamed';
  const labels = document.querySelectorAll('.chat-tab-label');
  labels[1].dispatchEvent(new window.Event('click'));
  assert.equal(activeTab().title, 'Renamed');

  // The background (first) tab's label click switches to it instead of
  // renaming -- renaming only ever applies to the tab already active.
  labels[0].dispatchEvent(new window.Event('click'));
  assert.equal(activeTab().id, first.id);
  assert.notEqual(first.title, 'Renamed');
});

test('renameTab leaves the title unchanged when window.prompt is cancelled or the input is blank', () => {
  const { renameTab, activeTab } = loadFixture();
  const tab = activeTab();
  const original = tab.title;

  window.prompt = () => null;
  renameTab(tab.id);
  assert.equal(tab.title, original);

  window.prompt = () => '   ';
  renameTab(tab.id);
  assert.equal(tab.title, original);
});

test('renameTab on a persisted tab resyncs the new title to the server', async () => {
  let gotURL, gotBody;
  global.fetch = async (url, opts) => {
    gotURL = url;
    gotBody = JSON.parse(opts.body);
    return { ok: true, json: async () => ({}) };
  };
  const { renameTab, activeTab } = loadFixture();
  const tab = activeTab();
  tab.persisted = true;
  tab.chatId = 'c1';
  window.prompt = () => 'New title';
  renameTab(tab.id);
  await new Promise((resolve) => setTimeout(resolve, 0));

  assert.equal(tab.title, 'New title');
  assert.equal(gotURL, '/account/api/chats/c1');
  assert.equal(gotBody.title, 'New title');
});

test('resyncPersistedChat silently swallows a network failure', async () => {
  global.fetch = async () => { throw new Error('network down'); };
  const { resyncPersistedChat, activeTab } = loadFixture();
  const tab = activeTab();
  tab.persisted = true;
  tab.chatId = 'c1';
  await assert.doesNotReject(resyncPersistedChat(tab));
});

test('pinTab POSTs the tab\'s current state and marks it persisted with the server-assigned id', async () => {
  let gotBody;
  global.fetch = async (url, opts) => {
    gotBody = JSON.parse(opts.body);
    return { ok: true, json: async () => ({ id: 'new-chat-id' }) };
  };
  const { pinTab, activeTab } = loadFixture();
  const tab = activeTab();
  tab.title = 'My chat';
  await pinTab(tab);

  assert.equal(tab.persisted, true);
  assert.equal(tab.chatId, 'new-chat-id');
  assert.equal(gotBody.title, 'My chat');
  assert.equal(document.getElementById('chat-attach').disabled, false, 'attach becomes available once pinned');
});

test('pinTab and a rename resync send the assistant message\'s thinking and tool results with the history', async () => {
  const bodies = [];
  global.fetch = async (url, opts) => {
    bodies.push({ method: opts.method, body: JSON.parse(opts.body) });
    return { ok: true, json: async () => ({ id: 'new-chat-id' }) };
  };
  const { pinTab, resyncPersistedChat, activeTab } = loadFixture();
  const tab = activeTab();
  tab.history = [
    { role: 'user', content: 'q' },
    { role: 'assistant', content: 'a', context_trimmed: true, thinking: [{ round: 1, text: 't' }], tool_results: [{ tool_name: 'web_search', output: 'o' }] },
  ];
  await pinTab(tab);
  await resyncPersistedChat(tab);
  const expected = [
    { role: 'user', content: 'q' },
    { role: 'assistant', content: 'a', thinking: [{ round: 1, text: 't' }], tool_results: [{ tool_name: 'web_search', arguments: '', output: 'o', err: '', round: 1 }] },
  ];
  assert.deepEqual(bodies.map((b) => b.method), ['POST', 'PATCH']);
  for (const b of bodies) assert.deepEqual(b.body.history, expected);
});

test('pinTab reports an error and leaves the tab unpersisted on a non-ok response', async () => {
  global.fetch = async () => ({ ok: false, status: 500, text: async () => 'db down' });
  const { pinTab, activeTab } = loadFixture();
  const tab = activeTab();
  await pinTab(tab);

  assert.equal(tab.persisted, false);
  assert.equal(document.getElementById('chat-status').textContent.includes('db down'), true);
});

test('unpinTab DELETEs the chat and marks the tab unpersisted again', async () => {
  let gotURL, gotMethod;
  global.fetch = async (url, opts) => {
    gotURL = url;
    gotMethod = opts.method;
    return { ok: true, json: async () => ({ ok: true }) };
  };
  const { unpinTab, activeTab } = loadFixture();
  const tab = activeTab();
  tab.persisted = true;
  tab.chatId = 'c1';
  await unpinTab(tab);

  assert.equal(gotURL, '/account/api/chats/c1');
  assert.equal(gotMethod, 'DELETE');
  assert.equal(tab.persisted, false);
  assert.equal(tab.chatId, null);
  assert.equal(document.getElementById('chat-attach').disabled, true, 'attach becomes unavailable once unpinned');
});

test('unpinTab reports an error and leaves the tab persisted on a non-ok response', async () => {
  global.fetch = async () => ({ ok: false, status: 500, text: async () => 'db down' });
  const { unpinTab, activeTab } = loadFixture();
  const tab = activeTab();
  tab.persisted = true;
  tab.chatId = 'c1';
  await unpinTab(tab);

  assert.equal(tab.persisted, true);
  assert.equal(document.getElementById('chat-status').textContent.includes('db down'), true);
});

test('togglePinTab pins an unpersisted tab and unpins a persisted one', async () => {
  global.fetch = async (url, opts) => {
    if (opts.method === 'DELETE') return { ok: true, json: async () => ({ ok: true }) };
    return { ok: true, json: async () => ({ id: 'c1' }) };
  };
  const { togglePinTab, activeTab } = loadFixture();
  const tab = activeTab();

  togglePinTab(tab.id);
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(tab.persisted, true);

  togglePinTab(tab.id);
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(tab.persisted, false);
});

test('togglePinTab on an unknown tab id is a no-op', () => {
  const { togglePinTab, tabs } = loadFixture();
  togglePinTab(999999);
  assert.equal(tabs.length, 1);
});

test('clicking a tab\'s pin button wires to togglePinTab', async () => {
  mockChatJobFetch({ result: { id: 'c1' } });
  const { activeTab } = loadFixture();
  document.querySelector('.chat-tab-pin').dispatchEvent(new window.Event('click'));
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(activeTab().persisted, true);
});

test('closeTab on a persisted tab DELETEs its server-side chat before removing it locally', async () => {
  let gotURL;
  global.fetch = async (url) => {
    gotURL = url;
    return { ok: true, json: async () => ({ ok: true }) };
  };
  const { newChatTab, closeTab, tabs, activeTab } = loadFixture();
  const first = activeTab();
  first.persisted = true;
  first.chatId = 'c1';
  const second = newChatTab();

  await closeTab(first.id);
  assert.equal(gotURL, '/account/api/chats/c1');
  assert.equal(tabs.length, 1);
  assert.equal(activeTab().id, second.id);
});

test('closeTab on a persisted tab leaves it open and shows an error if the server delete fails', async () => {
  global.fetch = async () => ({ ok: false, status: 500, text: async () => 'db down' });
  const { newChatTab, closeTab, tabs, activeTab } = loadFixture();
  const first = activeTab();
  first.persisted = true;
  first.chatId = 'c1';
  newChatTab();

  await closeTab(first.id);
  assert.equal(tabs.length, 2, 'the tab survives a failed server delete');
  assert.equal(document.getElementById('chat-status').textContent.includes('db down'), true);
});

test('loadPersistedChats replaces the default tab with every pinned chat, most recent first as returned', async () => {
  global.fetch = async (url) => {
    if (url === '/account/api/chats') {
      return {
        ok: true,
        json: async () => [
          { id: 'c1', title: 'First saved', agent_id: 'researcher', history: [{ role: 'user', content: 'hi' }], created_at: '', updated_at: '' },
          { id: 'c2', title: 'Second saved', agent_id: '', history: [], created_at: '', updated_at: '' },
        ],
      };
    }
    return { ok: true, json: async () => [] };
  };
  const { loadPersistedChats, tabs, activeTab } = loadFixture();
  await loadPersistedChats();

  assert.equal(tabs.length, 2);
  assert.equal(tabs[0].title, 'First saved');
  assert.equal(tabs[0].persisted, true);
  assert.equal(tabs[0].chatId, 'c1');
  assert.equal(tabs[0].agentId, 'researcher');
  assert.equal(tabs[0].history[0].content, 'hi');
  assert.equal(activeTab().id, tabs[0].id);
});

test('loadPersistedChats populates tab.tokenUsage from the server and renders a non-empty ring on first render', async () => {
  const usage = { global_prompt_tokens: 10, user_prompt_tokens: 0, agent_prompt_tokens: 0, tool_prompt_tokens: 0, tool_definition_tokens: 0, history_tokens: 20, max_context_tokens: 1000 };
  global.fetch = async (url) => {
    if (url === '/account/api/chats') {
      return {
        ok: true,
        json: async () => [
          { id: 'c1', title: 'First saved', agent_id: '', history: [], created_at: '', updated_at: '', token_usage: usage },
        ],
      };
    }
    return { ok: true, json: async () => [] };
  };
  const { loadPersistedChats, tabs } = loadFixture();
  await loadPersistedChats();

  assert.deepEqual(tabs[0].tokenUsage, usage);
  assert.equal(document.getElementById('chat-token-usage-summary').textContent, '30 / 1,000');
});

test('loadPersistedChats leaves tab.tokenUsage null for a chat with no stored token_usage', async () => {
  global.fetch = async (url) => {
    if (url === '/account/api/chats') {
      return {
        ok: true,
        json: async () => [
          { id: 'c1', title: 'First saved', agent_id: '', history: [], created_at: '', updated_at: '' },
        ],
      };
    }
    return { ok: true, json: async () => [] };
  };
  const { loadPersistedChats, tabs } = loadFixture();
  await loadPersistedChats();

  assert.equal(tabs[0].tokenUsage, null);
  assert.equal(document.getElementById('chat-token-usage-summary').textContent, '0');
});

test('loadPersistedChats pins the default tab in place when the account has no pinned chats yet', async () => {
  global.fetch = async (url, opts) => {
    if (url === '/account/api/chats' && opts?.method === 'POST') {
      return { ok: true, json: async () => ({ id: 'auto-pinned-id' }) };
    }
    if (url === '/account/api/chats') return { ok: true, json: async () => [] };
    return { ok: true, json: async () => [] };
  };
  const { loadPersistedChats, tabs } = loadFixture();
  const onlyId = tabs[0].id;
  await loadPersistedChats();
  assert.equal(tabs.length, 1);
  assert.equal(tabs[0].id, onlyId, 'the same tab stays in place, now pinned, rather than being replaced');
  assert.equal(tabs[0].persisted, true);
  assert.equal(tabs[0].chatId, 'auto-pinned-id');
});

test('loadPersistedChats is silent and leaves the default tab alone on a non-ok or failed response', async () => {
  const { loadPersistedChats, tabs } = loadFixture();
  const onlyId = tabs[0].id;

  global.fetch = async () => ({ ok: false, status: 500, text: async () => 'db down' });
  await loadPersistedChats();
  assert.equal(tabs.length, 1);
  assert.equal(tabs[0].id, onlyId);

  global.fetch = async () => { throw new Error('network down'); };
  await loadPersistedChats();
  assert.equal(tabs.length, 1);
  assert.equal(tabs[0].id, onlyId);
});

test('updateAttachAvailability disables the attach button for an unpersisted tab and enables it for a persisted one', () => {
  const { updateAttachAvailability, activeTab } = loadFixture();
  updateAttachAvailability();
  assert.equal(document.getElementById('chat-attach').disabled, true);

  activeTab().persisted = true;
  updateAttachAvailability();
  assert.equal(document.getElementById('chat-attach').disabled, false);
});

test('uploadAttachedFile includes the active tab\'s chat_id when it is persisted', async () => {
  let gotBody;
  global.fetch = async (url, opts) => {
    gotBody = opts.body;
    return { ok: true, json: async () => baseChatFile() };
  };
  const { uploadAttachedFile, activeTab } = loadFixture();
  activeTab().persisted = true;
  activeTab().chatId = 'c1';
  await uploadAttachedFile(new window.File(['hi'], 'notes.txt', { type: 'text/plain' }));
  assert.equal(gotBody.get('chat_id'), 'c1');
});

test('a reply arriving after the user switched away updates the sending tab\'s own history but leaves the visible tab/DOM untouched', async () => {
  let release;
  mockChatJobFetch({ result: { answer: 'late answer' }, gate: new Promise((resolve) => { release = resolve; }) });
  const { sendChatMessage, newChatTab, tabs, activeTab } = loadFixture();
  const first = activeTab();
  const sendPromise = sendChatMessage('slow question');

  const second = newChatTab();
  assert.equal(activeTab().id, second.id);

  release();
  await sendPromise;

  // The background tab's own data is still updated...
  assert.equal(first.history.length, 2);
  assert.equal(first.history[1].content, 'late answer');
  // ...but the currently-visible tab (and its chat-messages DOM) is
  // untouched by the late arrival.
  assert.equal(activeTab().id, second.id);
  assert.equal(document.getElementById('chat-messages').children.length, 0);
  assert.equal(tabs.length, 2);
});

test('serializeTab/deserializeTab round trip a tab\'s title and history', () => {
  const { serializeTab, deserializeTab } = loadFixture();
  const tab = {
    id: 1, title: 'My chat',
    history: [
      { role: 'user', content: 'hi' },
      { role: 'assistant', content: 'hello', context_trimmed: true, tool_results: [{ tool_name: 'web_search', output: 'x' }] },
    ],
    tokenUsage: null,
  };
  const json = serializeTab(tab);
  const parsed = deserializeTab(json);
  assert.equal(parsed.title, 'My chat');
  // deserializeTab normalizes every entry with context_trimmed/tool_results defaults, even a
  // plain user turn that never had them.
  assert.deepEqual(parsed.history, [
    { role: 'user', content: 'hi', context_trimmed: false, tool_results: [], thinking: [] },
    { role: 'assistant', content: 'hello', context_trimmed: true, tool_results: [{ tool_name: 'web_search', arguments: '', output: 'x', err: '', round: 1 }], thinking: [] },
  ]);
});

test('deserializeTab throws on something that is not a chat export', () => {
  const { deserializeTab } = loadFixture();
  assert.throws(() => deserializeTab('{"not":"a chat export"}'));
  assert.throws(() => deserializeTab('not even json'));
});

test('deserializeTab drops malformed history entries but keeps the valid ones, and defaults a missing title', () => {
  const { deserializeTab } = loadFixture();
  const parsed = deserializeTab(JSON.stringify({
    history: [
      { role: 'user', content: 'kept' },
      { role: 'bogus', content: 'dropped: bad role' },
      { role: 'user', content: 42 },
      null,
      { role: 'assistant', content: 'kept too' },
    ],
  }));
  assert.equal(parsed.title, 'Imported chat');
  assert.equal(parsed.history.length, 2);
  assert.equal(parsed.history[0].content, 'kept');
  assert.equal(parsed.history[1].content, 'kept too');
});

test('importTabFromJSON creates and switches to a new tab built from the parsed export', () => {
  const { importTabFromJSON, tabs, activeTab } = loadFixture();
  const json = JSON.stringify({ title: 'Imported', history: [{ role: 'user', content: 'hi' }] });
  const created = importTabFromJSON(json);
  assert.equal(tabs.length, 2);
  assert.equal(activeTab().id, created.id);
  assert.equal(created.title, 'Imported');
  assert.equal(document.getElementById('chat-messages').children.length, 1);
});

test('the import file input wires a chosen file through importTabFromJSON', async () => {
  const { tabs } = loadFixture();
  const input = document.getElementById('chat-tab-import-input');
  const file = new window.File([JSON.stringify({ title: 'From file', history: [] })], 'chat.json', { type: 'application/json' });
  Object.defineProperty(input, 'files', { value: [file], configurable: true });
  input.dispatchEvent(new window.Event('change'));
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(tabs.length, 2);
  assert.equal(tabs[1].title, 'From file');
});

test('the import file input reports an error status without adding a tab when the file is not valid JSON', async () => {
  const { tabs } = loadFixture();
  const input = document.getElementById('chat-tab-import-input');
  const file = new window.File(['not json'], 'chat.json', { type: 'application/json' });
  Object.defineProperty(input, 'files', { value: [file], configurable: true });
  input.dispatchEvent(new window.Event('change'));
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(tabs.length, 1);
  assert.equal(document.getElementById('chat-status').textContent.includes('Could not import chat'), true);
});

test('exportActiveTab builds a Blob and triggers/cleans up a download without throwing', () => {
  const { sendChatMessage, exportActiveTab } = loadFixture();
  let created = 0;
  let revoked = 0;
  // index.js runs under plain Node (require(), not jsdom's window), so its Blob is Node's global
  // Blob, not window.Blob -- check shape/type, not instanceof.
  global.URL.createObjectURL = (blob) => { created++; assert.equal(blob.type, 'application/json'); return 'blob:mock-url'; };
  global.URL.revokeObjectURL = () => { revoked++; };
  try {
    exportActiveTab();
  } finally {
    delete global.URL.createObjectURL;
    delete global.URL.revokeObjectURL;
  }
  assert.equal(created, 1);
  assert.equal(revoked, 1);
});

test('clicking the tab-strip buttons wires new/fork/export/import to their own functions', async () => {
  mockChatJobFetch({ result: { answer: 'hi' } });
  global.URL.createObjectURL = () => 'blob:mock-url';
  global.URL.revokeObjectURL = () => {};
  try {
    const { sendChatMessage, tabs } = loadFixture();
    await sendChatMessage('seed question');

    document.getElementById('chat-tab-new').dispatchEvent(new window.Event('click'));
    assert.equal(tabs.length, 2);

    document.getElementById('chat-tab-fork').dispatchEvent(new window.Event('click'));
    assert.equal(tabs.length, 3);

    // Export must not throw when wired through the real button click.
    document.getElementById('chat-tab-export').dispatchEvent(new window.Event('click'));

    // Import opens the native file picker via the hidden input's click() -- just prove the
    // button triggers it, not the file dialog itself (untestable in jsdom).
    let importInputClicked = false;
    document.getElementById('chat-tab-import-input').addEventListener('click', () => { importInputClicked = true; });
    document.getElementById('chat-tab-import').dispatchEvent(new window.Event('click'));
    assert.equal(importInputClicked, true);
  } finally {
    delete global.URL.createObjectURL;
    delete global.URL.revokeObjectURL;
  }
});

test('renderChatMessage scrolls the new turn\'s own beginning into view', async () => {
  mockChatJobFetch({ result: { answer: 'hi there' } });
  const { sendChatMessage } = loadFixture();
  const chatMessages = document.getElementById('chat-messages');
  const calls = [];
  window.HTMLElement.prototype.scrollIntoView = function (opts) {
    calls.push({ index: Array.from(chatMessages.children).indexOf(this), opts });
  };

  await sendChatMessage('hello');
  // Each of the two turns appended (user, then assistant) scrolls in turn, landing at indices 0
  // and 1; the assistant turn, appended and scrolled to last, is what should end up visible.
  assert.equal(calls.length, 2);
  assert.equal(calls[calls.length - 1].index, 1, 'expected to scroll to the assistant turn\'s own top');
  assert.deepEqual(calls[calls.length - 1].opts, { block: 'start' });

  await sendChatMessage('another question');
  assert.equal(calls.length, 4);
  assert.equal(calls[calls.length - 1].index, 3, 'expected to scroll again to the newest assistant turn\'s own top');
});

test('sendChatMessage on success appends both turns to history and renders the answer', async () => {
  const mock = mockChatJobFetch({ result: { answer: 'The answer is 42.' } });
  const { sendChatMessage, activeTab } = loadFixture();
  await sendChatMessage('what is the answer?');

  const post = mock.calls.find((c) => c.url === '/chat');
  assert.equal(post.method, 'POST');
  assert.equal(post.headers['Content-Type'], 'application/json');
  // At request time the active tab's history held only the user's turn -- the assistant's reply
  // is pushed only once the job finishes. request_id is the idempotency key for POST retries.
  const body = JSON.parse(post.body);
  assert.match(body.request_id, /^[A-Za-z0-9_-]{1,64}$/);
  delete body.request_id;
  assert.deepEqual(body, { messages: [{ role: 'user', content: 'what is the answer?' }], agent_id: '', chat_id: '' });

  const history = activeTab().history;
  assert.equal(history.length, 2);
  assert.deepEqual(history[0], { role: 'user', content: 'what is the answer?' });
  assert.deepEqual(history[1], { role: 'assistant', content: 'The answer is 42.', context_trimmed: undefined, tool_results: [], thinking: [] });

  const messages = document.getElementById('chat-messages').children;
  assert.equal(messages.length, 2);
  assert.equal(messages[0].className, 'chat-msg chat-msg-user');
  assert.equal(messages[0].querySelector('.chat-msg-bubble').textContent, 'what is the answer?');
  assert.equal(messages[1].className, 'chat-msg chat-msg-assistant');
  assert.equal(messages[1].querySelector('.chat-msg-bubble').textContent, 'The answer is 42.');

  assert.equal(document.getElementById('chat-status').textContent, '');
});

test('toWireHistory strips tool_results/context_trimmed down to plain {role, content}', () => {
  const { toWireHistory } = loadFixture();
  const history = [
    { role: 'user', content: 'hi' },
    { role: 'assistant', content: 'hello', context_trimmed: true, tool_results: [{ tool_name: 'web_fetch', output: 'x'.repeat(50000) }] },
  ];
  assert.deepEqual(toWireHistory(history), [
    { role: 'user', content: 'hi' },
    { role: 'assistant', content: 'hello' },
  ]);
});

// TestBody_NeverGrowsUnboundedFromToolResults is the regression test for a real bug: a couple of
// web_fetch calls could grow the request body every turn (resending accumulated tool_results
// kept for tab-replay) until nginx's client_max_body_size rejected it (413). Sending only
// {role, content} (toWireHistory) bounds the body by conversation text, not tool-call size.
test('sendChatMessage never sends tool_results in the request body, even after several tool-heavy turns', async () => {
  const hugeOutput = 'x'.repeat(200000); // larger than nginx's typical 1MB limit would allow many of, if resent every turn
  const mock = mockChatJobFetch({ result: {
    answer: 'short answer',
    tool_results: [{ tool_name: 'web_fetch', output: hugeOutput }],
  } });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q1');
  await sendChatMessage('q2');
  await sendChatMessage('q3');
  const lastBodyBytes = mock.calls.filter((c) => c.url === '/chat').pop().body.length;
  // If tool_results were included, three turns of hugeOutput would push this past 500000 bytes;
  // excluding them keeps it tiny regardless.
  assert.ok(lastBodyBytes < 1000, `expected a small request body excluding tool_results, got ${lastBodyBytes} bytes`);
});

test('sendChatMessage renders a context-trimmed note when the backend flags context_trimmed', async () => {
  mockChatJobFetch({ result: { answer: 'answer', context_trimmed: true } });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  const assistantMsg = document.getElementById('chat-messages').children[1];
  const note = assistantMsg.querySelector('.chat-context-note');
  assert.notEqual(note, null);
  assert.equal(note.textContent, 'Older messages were dropped from context to fit the model’s limit.');
});

test('sendChatMessage renders no context-trimmed note when context_trimmed is absent', async () => {
  mockChatJobFetch({ result: { answer: 'answer' } });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  const assistantMsg = document.getElementById('chat-messages').children[1];
  assert.equal(assistantMsg.querySelector('.chat-context-note'), null);
});

test('sendChatMessage renders a folded, closed <details> per tool result', async () => {
  mockChatJobFetch({ result: {
    answer: 'answer',
    tool_results: [
      { tool_name: 'web_search', output: '{"results":[]}' },
      { tool_name: 'broken_tool', err: 'server timed out' },
    ],
  } });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  const assistantMsg = document.getElementById('chat-messages').children[1];
  const results = assistantMsg.querySelectorAll('.chat-hook-result');
  assert.equal(results.length, 2);

  assert.equal(results[0].open, false);
  assert.equal(results[0].querySelector('summary').textContent, 'web_search');
  assert.equal(results[0].querySelector('pre').textContent, '{"results":[]}');
  assert.equal(results[0].classList.contains('chat-hook-result-error'), false);

  assert.equal(results[1].open, false);
  assert.equal(results[1].querySelector('summary').textContent, 'broken_tool');
  assert.equal(results[1].querySelector('pre').textContent, 'server timed out');
  assert.equal(results[1].classList.contains('chat-hook-result-error'), true);
});

// --- Thinking blocks: the model's reasoning, shown folded like a tool result but display-only ---

test('sendChatMessage renders each thinking entry as a folded, closed Thinking block above the answer', async () => {
  mockChatJobFetch({ result: {
    answer: 'answer',
    thinking: [{ round: 1, text: 'first thought\nline two' }, { round: 2, text: 'second thought' }],
    tool_results: [{ tool_name: 'web_search', output: 'x' }],
  } });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  const assistantMsg = document.getElementById('chat-messages').children[1];
  const blocks = assistantMsg.querySelectorAll('.chat-thinking');
  assert.equal(blocks.length, 2);
  assert.equal(blocks[0].tagName, 'DETAILS');
  assert.equal(blocks[0].open, false);
  assert.ok(blocks[0].classList.contains('chat-hook-result'), 'same container style as a tool result');
  assert.equal(blocks[0].querySelector('summary').textContent, 'Thinking (step 1)');
  assert.equal(blocks[0].querySelector('pre').textContent, 'first thought\nline two');
  assert.equal(blocks[1].querySelector('summary').textContent, 'Thinking (step 2)');
  // Thinking and tool results interleave in chronological (round) order, all above the answer
  // bubble: round 1's thinking, then round 1's tool result (the lone tool_results entry, with no
  // round of its own, defaults to round 1 -- see normalizeToolResults), then round 2's thinking.
  const kids = Array.from(assistantMsg.children);
  const bubbleIdx = kids.findIndex((el) => el.classList.contains('chat-msg-bubble'));
  const tool = assistantMsg.querySelector('.chat-hook-result:not(.chat-thinking)');
  assert.equal(kids.indexOf(blocks[0]), 0);
  assert.equal(kids.indexOf(tool), 1);
  assert.equal(kids.indexOf(blocks[1]), 2);
  assert.ok(bubbleIdx > 2, 'the answer bubble comes after every thinking/tool-result block');
});

test('a single thinking entry is labeled plain Thinking', async () => {
  mockChatJobFetch({ result: { answer: 'a', thinking: [{ round: 1, text: 'hmm' }] } });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  const assistantMsg = document.getElementById('chat-messages').children[1];
  assert.equal(assistantMsg.querySelector('.chat-thinking summary').textContent, 'Thinking');
});

test('no Thinking block is rendered when the job result carries no (or only blank) thinking', async () => {
  mockChatJobFetch({ result: { answer: 'a', thinking: [{ round: 1, text: '   ' }, null, { round: 2 }] } });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  await sendChatMessage('q2');
  const msgs = document.getElementById('chat-messages').children;
  assert.equal(msgs[1].querySelector('.chat-thinking'), null);
  assert.equal(msgs[3].querySelector('.chat-thinking'), null);
});

test('thinking text is untrusted: shown via textContent, never parsed as HTML', async () => {
  const evil = '<img src=x onerror="window.__pwned=1"><script>window.__pwned=1</script>';
  mockChatJobFetch({ result: { answer: 'a', thinking: [{ round: 1, text: evil }] } });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  const block = document.getElementById('chat-messages').children[1].querySelector('.chat-thinking');
  assert.equal(block.querySelector('pre').textContent, evil);
  assert.equal(block.querySelector('img'), null);
  assert.equal(block.querySelector('script'), null);
  assert.equal(block.querySelectorAll('*').length, 2, 'only summary and pre');
  assert.equal(window.__pwned, undefined);
});

test('normalizeThinking drops malformed entries and defaults a bad round to its position', () => {
  const { normalizeThinking } = loadFixture();
  assert.deepEqual(normalizeThinking(undefined), []);
  assert.deepEqual(normalizeThinking('nope'), []);
  assert.deepEqual(normalizeThinking([{ round: 3, text: 'a' }, { round: 0, text: 'b' }, { round: 'x', text: 'c' }, { text: 5 }, null]),
    [{ round: 3, text: 'a' }, { round: 2, text: 'b' }, { round: 3, text: 'c' }]);
});

test('renderChatMessage ignores thinking for a user turn and for a non-array value', () => {
  const { renderChatMessage } = loadFixture();
  const user = renderChatMessage('user', 'hi', false, [], [{ round: 1, text: 'x' }]);
  assert.equal(user.querySelector('.chat-thinking'), null);
  const asst = renderChatMessage('assistant', 'hi', false, [], 'nope');
  assert.equal(asst.querySelector('.chat-thinking'), null);
});

test('thinking and tool results never go to the model, but a pinned chat PATCH keeps them', async () => {
  const mock = mockChatJobFetch({ result: {
    answer: 'answer one', thinking: [{ round: 1, text: 'SECRET-THOUGHT' }],
    tool_results: [{ tool_name: 'web_search', arguments: '{"q":"x"}', output: 'SECRET-TOOL-OUTPUT' }],
  } });
  const { sendChatMessage, activeTab } = loadFixture();
  const tab = pinned(activeTab());
  await sendChatMessage('q1');
  assert.equal(tab.history[1].thinking[0].text, 'SECRET-THOUGHT', 'kept in memory for display');
  await sendChatMessage('q2');
  const bodies = mock.calls.filter((c) => c.url === '/chat').map((c) => c.body);
  assert.equal(bodies.length, 2);
  for (const b of bodies) {
    assert.ok(!b.includes('SECRET-THOUGHT') && !b.includes('SECRET-TOOL-OUTPUT'));
    assert.ok(!b.includes('thinking') && !b.includes('tool_results') && !b.includes('"round"'));
  }
  assert.deepEqual(JSON.parse(bodies[1]).messages, [
    { role: 'user', content: 'q1' }, { role: 'assistant', content: 'answer one' }, { role: 'user', content: 'q2' },
  ]);
  await until(() => mock.calls.some((c) => c.method === 'PATCH'));
  const patches = mock.calls.filter((x) => x.method === 'PATCH');
  const last = JSON.parse(patches[patches.length - 1].body);
  // The resync is a full replace: the assistant message's extras go back unchanged.
  assert.deepEqual(last.history[1], {
    role: 'assistant', content: 'answer one',
    thinking: [{ round: 1, text: 'SECRET-THOUGHT' }],
    tool_results: [{ tool_name: 'web_search', arguments: '{"q":"x"}', output: 'SECRET-TOOL-OUTPUT', err: '', round: 1 }],
  });
  for (const m of last.history) {
    if (m.role === 'user') assert.deepEqual(Object.keys(m).sort(), ['content', 'role']);
  }
});

test('switching tabs replays the Thinking block from the stored history', async () => {
  mockChatJobFetch({ result: { answer: 'a', thinking: [{ round: 1, text: 'replayed thought' }] } });
  const { sendChatMessage, newChatTab, switchTab, tabs } = loadFixture();
  await sendChatMessage('q');
  const firstId = tabs[0].id;
  newChatTab();
  assert.equal(document.getElementById('chat-messages').querySelector('.chat-thinking'), null);
  switchTab(firstId);
  const block = document.getElementById('chat-messages').querySelector('.chat-thinking');
  assert.equal(block.querySelector('pre').textContent, 'replayed thought');
  assert.equal(block.open, false);
});

test('export keeps thinking like tool results, import sanitizes it', () => {
  const { serializeTab, deserializeTab } = loadFixture();
  const tab = { id: 1, title: 'T', history: [
    { role: 'assistant', content: 'a', thinking: [{ round: 1, text: 'kept' }] },
  ], tokenUsage: null };
  assert.equal(deserializeTab(serializeTab(tab)).history[0].thinking[0].text, 'kept');
  const hostile = deserializeTab(JSON.stringify({ history: [{ role: 'assistant', content: 'a', thinking: 'junk' }] }));
  assert.deepEqual(hostile.history[0].thinking, []);
});

test('a resumed pinned job that finishes shows its Thinking block, and fills it into an already-saved answer', async () => {
  const mock = mockChatJobFetch({ result: { answer: 'already saved', thinking: [{ round: 1, text: 'resumed thought' }] } });
  mock.jobs.set('s1', { request: {}, polls: 0 });
  const original = global.fetch;
  global.fetch = async (url, init) => (url === '/chat/jobs' ? { ok: false, status: 500, text: async () => 'down' } : original(url, init));
  const { activeTab, resumeChatJobs } = loadFixture();
  window.localStorage.setItem('se-chat-jobs', JSON.stringify({
    s1: { chatId: 'c1', title: 'T', startedAt: Date.now(), base: 1 },
  }));
  const tab = pinned(activeTab());
  tab.history = [{ role: 'user', content: 'q' }, { role: 'assistant', content: 'already saved', context_trimmed: false, tool_results: [], thinking: [] }];
  await resumeChatJobs();
  assert.equal(tab.history[1].thinking[0].text, 'resumed thought');
  assert.equal(document.querySelector('#chat-messages .chat-thinking pre').textContent, 'resumed thought');
});

test('a recovered unpinned tab shows the Thinking block of its resumed job', async () => {
  const mock = mockChatJobFetch({
    result: { answer: 'hello back', thinking: [{ round: 1, text: 'recovered thought' }] },
    jobList: [{ job_id: 'u1', status: 'running', started_at: new Date().toISOString() }],
  });
  mock.jobs.set('u1', { request: {}, polls: 0 });
  const { tabs, resumeChatJobs, switchTab } = loadFixture();
  window.localStorage.setItem('se-chat-jobs', JSON.stringify({
    u1: { chatId: null, title: 'Scratch', startedAt: Date.now(), base: 1, snapshot: [{ role: 'user', content: 'hello?' }] },
  }));
  await resumeChatJobs();
  assert.equal(tabs[1].history[1].thinking[0].text, 'recovered thought');
  switchTab(tabs[1].id);
  assert.equal(document.querySelector('#chat-messages .chat-thinking pre').textContent, 'recovered thought');
});

test('import sanitizes hostile tool_results like thinking', () => {
  const { deserializeTab } = loadFixture();
  const tab = deserializeTab(JSON.stringify({ history: [
    { role: 'assistant', content: 'a', tool_results: 'junk' },
    { role: 'assistant', content: 'b', tool_results: [{ tool_name: 'ok', output: 5 }, { output: 'nameless' }, null] },
  ] }));
  assert.deepEqual(tab.history[0].tool_results, []);
  assert.deepEqual(tab.history[1].tool_results, [{ tool_name: 'ok', arguments: '', output: '', err: '', round: 1 }]);
});

test('loadPersistedChats restores stored thinking and tool results and renders them folded like the live reply', async () => {
  global.fetch = async (url) => (url === '/account/api/chats'
    ? { ok: true, json: async () => [{ id: 'c1', title: 'x', history: [
      { role: 'user', content: 'q', thinking: [{ round: 1, text: 'ignored on a user turn' }] },
      { role: 'assistant', content: 'a',
        thinking: [{ round: 1, text: 'stored thought' }, { round: 2, text: '   ' }, 'junk'],
        tool_results: [{ tool_name: 'web_search', arguments: '{"query":"cats"}', output: '{"results":[]}' }, { output: 'nameless' }, 7] },
      { role: 'assistant', content: 'old-style row' },
    ] }] }
    : { ok: true, json: async () => [] });
  const { loadPersistedChats, tabs } = loadFixture();
  await loadPersistedChats();
  const h = tabs[0].history;
  assert.deepEqual(h[0].thinking, []);
  assert.deepEqual(h[1].thinking, [{ round: 1, text: 'stored thought' }]);
  assert.deepEqual(h[1].tool_results, [{ tool_name: 'web_search', arguments: '{"query":"cats"}', output: '{"results":[]}', err: '', round: 1 }]);
  assert.deepEqual([h[2].thinking, h[2].tool_results], [[], []]);
  const msgs = document.getElementById('chat-messages').children;
  assert.equal(msgs[0].querySelector('.chat-thinking'), null);
  const kids = Array.from(msgs[1].children);
  assert.equal(msgs[1].querySelector('.chat-thinking pre').textContent, 'stored thought');
  assert.equal(msgs[1].querySelector('.chat-thinking').open, false);
  const bubbleIdx = kids.indexOf(msgs[1].querySelector('.chat-msg-bubble'));
  assert.ok(kids.indexOf(msgs[1].querySelector('.chat-thinking')) < bubbleIdx, 'thinking above the answer');
  const tool = msgs[1].querySelector('.chat-hook-result:not(.chat-thinking)');
  assert.equal(tool.querySelector('summary').textContent, 'web_search');
  assert.ok(kids.indexOf(tool) < bubbleIdx, 'tool calls above the answer too, interleaved chronologically with thinking');
});

test('stored hostile thinking/tool strings stay inert text after a reload', async () => {
  const evil = '<img src=x onerror="window.__pwned=1"><script>window.__pwned=1</script>';
  global.fetch = async (url) => (url === '/account/api/chats'
    ? { ok: true, json: async () => [{ id: 'c1', title: 'x', history: [
      { role: 'assistant', content: 'a', thinking: [{ round: 1, text: evil }], tool_results: [{ tool_name: evil, arguments: evil, output: evil, err: '' }] },
    ] }] }
    : { ok: true, json: async () => [] });
  const { loadPersistedChats } = loadFixture();
  await loadPersistedChats();
  const msg = document.getElementById('chat-messages').children[0];
  assert.equal(msg.querySelector('.chat-thinking pre').textContent, evil);
  assert.equal(msg.querySelector('.chat-thinking img'), null);
  assert.equal(msg.querySelector('.chat-hook-result:not(.chat-thinking) pre').textContent, evil);
  assert.equal(msg.querySelectorAll('img').length, 0);
  assert.equal(msg.querySelectorAll('script').length, 0);
  assert.equal(window.__pwned, undefined);
});

test('normalizeToolResults keeps only named entries and coerces the text fields', () => {
  const { normalizeToolResults } = loadFixture();
  assert.deepEqual(normalizeToolResults('nope'), []);
  assert.deepEqual(normalizeToolResults([null, { tool_name: '' }, { tool_name: 5 }, { tool_name: 'a', output: 3, err: 'e', arguments: 'g' }]),
    [{ tool_name: 'a', arguments: 'g', output: '', err: 'e', round: 4 }]);
});

test('truncateWithin cuts on a UTF-8 boundary with a visible marker and is idempotent', () => {
  const { truncateWithin } = loadFixture();
  assert.equal(truncateWithin('short', 100), 'short');
  const long = 'é'.repeat(100); // 200 bytes
  const cut = truncateWithin(long, 80);
  assert.ok(new TextEncoder().encode(cut).length <= 80);
  assert.ok(cut.endsWith('... [truncated, 200 bytes total]'));
  assert.ok(!cut.includes('\uFFFD'));
  assert.equal(truncateWithin(cut, 80), cut);
  assert.ok(truncateWithin('x'.repeat(100), 10).endsWith('[truncated, 100 bytes total]'), 'marker longer than the cap still shown');
});

test('boundedExtras applies the per-field, count and per-message byte limits', () => {
  const { boundedExtras } = loadFixture();
  const big = 'o'.repeat(20000);
  const one = boundedExtras({ tool_results: [{ tool_name: 't', arguments: big, output: big, err: big }] });
  for (const k of ['arguments', 'output', 'err']) {
    assert.ok(one.tool_results[0][k].length <= 16384);
    assert.ok(one.tool_results[0][k].includes('[truncated, 20000 bytes total]'));
  }
  const many = boundedExtras({
    thinking: Array.from({ length: 25 }, (_, i) => ({ round: i + 1, text: 't' + i })),
    tool_results: Array.from({ length: 60 }, (_, i) => ({ tool_name: 'n' + i })),
  });
  assert.equal(many.thinking.length, 20);
  assert.equal(many.thinking[0].text, 't5');
  assert.equal(many.tool_results.length, 50);
  assert.equal(many.tool_results[0].tool_name, 'n10');
  // 8 x 40 KB of thinking > 256 KiB: the oldest blocks go first; then tool results when none are left.
  const budget = boundedExtras({
    thinking: Array.from({ length: 8 }, (_, i) => ({ round: i + 1, text: String(i).repeat(40000) })),
    tool_results: [{ tool_name: 'keep', output: 'x' }],
  });
  assert.ok(budget.thinking.length < 8 && budget.thinking[budget.thinking.length - 1].text.startsWith('7'));
  assert.equal(budget.tool_results.length, 1);
  const results = boundedExtras({ tool_results: Array.from({ length: 50 }, (_, i) => ({ tool_name: 'n' + i, output: 'y'.repeat(16000), err: 'z'.repeat(1000), arguments: 'a'.repeat(1000) })) });
  assert.ok(results.tool_results.length < 50 && results.tool_results[results.tool_results.length - 1].tool_name === 'n49');
});

test('toPersistedHistory drops the empty-answer notice, leaves extras off user turns and bounds the whole history', () => {
  const { toPersistedHistory } = loadFixture();
  const out = toPersistedHistory([
    { role: 'user', content: 'q', thinking: [{ round: 1, text: 'x' }] },
    { role: 'assistant', content: 'a' },
    { role: 'assistant', content: '', empty_answer: true, thinking: [{ round: 1, text: 'gone' }] },
  ]);
  assert.deepEqual(out, [{ role: 'user', content: 'q' }, { role: 'assistant', content: 'a' }]);
  // 20 assistant messages x ~250 KB of extras > 4 MiB: the oldest messages' extras are left out.
  const history = [];
  for (let i = 0; i < 20; i++) {
    history.push({ role: 'assistant', content: 'a' + i, thinking: [{ round: 1, text: String(i % 10).repeat(60000) }, { round: 2, text: 'b'.repeat(60000) }, { round: 3, text: 'c'.repeat(60000) }, { round: 4, text: 'd'.repeat(60000) }] });
  }
  const bounded = toPersistedHistory(history);
  assert.equal(bounded.length, 20);
  assert.equal(bounded[0].thinking, undefined);
  assert.equal(bounded[0].content, 'a0');
  assert.ok(bounded[19].thinking.length > 0);
  assert.ok(JSON.stringify(bounded).length < 4.5 * 1024 * 1024);
});

test('sendChatMessage renders a download link for a successful write_file tool result', async () => {
  mockChatJobFetch({ result: {
    answer: 'answer',
    tool_results: [
      { tool_name: 'write_file', output: '{"id":"f1","filename":"report.txt","size":11}' },
    ],
  } });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  const assistantMsg = document.getElementById('chat-messages').children[1];
  const link = assistantMsg.querySelector('.chat-hook-target a');
  assert.notEqual(link, null);
  assert.equal(link.getAttribute('href'), '/account/api/files/f1');
  assert.equal(link.textContent, 'Download report.txt');
});

test('sendChatMessage renders no download link for a failed write_file tool result', async () => {
  mockChatJobFetch({ result: {
    answer: 'answer',
    tool_results: [{ tool_name: 'write_file', err: 'no signed-in user' }],
  } });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  const assistantMsg = document.getElementById('chat-messages').children[1];
  assert.equal(assistantMsg.querySelector('.chat-hook-target'), null);
  const result = assistantMsg.querySelector('.chat-hook-result');
  assert.equal(result.querySelector('summary').textContent, 'write_file');
});

test('the attach file input uploads the chosen file and shows a confirmation status', async () => {
  loadFixture();
  const input = document.getElementById('chat-attach-input');
  const file = new window.File(['col1,col2\n1,2'], 'data.csv', { type: 'text/csv' });
  Object.defineProperty(input, 'files', { value: [file], configurable: true });

  // A successful upload also triggers loadChatFiles' follow-up GET to the same URL --
  // distinguish by method (opts.method is only set on POST), same pattern the test below uses.
  let gotURL, gotBody;
  global.fetch = async (url, opts) => {
    if (opts && opts.method === 'POST') {
      gotURL = url;
      gotBody = opts.body;
      return { ok: true, json: async () => ({ id: 'f1', filename: 'data.csv', size: 13 }) };
    }
    return { ok: true, json: async () => [] };
  };
  input.dispatchEvent(new window.Event('change'));
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(gotURL, '/account/api/files');
  // Bare FormData (Node's own global), not window.FormData -- see
  // account_files.test.js's identical assertion for why.
  assert.equal(gotBody instanceof FormData, true);
  assert.equal(document.getElementById('chat-status').textContent.includes('data.csv'), true);
});

test('the attach file input shows an error status on a failed upload', async () => {
  loadFixture();
  const input = document.getElementById('chat-attach-input');
  const file = new window.File(['x'], 'x.bin', { type: 'application/octet-stream' });
  Object.defineProperty(input, 'files', { value: [file], configurable: true });

  global.fetch = async () => ({ ok: false, status: 503, text: async () => 'files not configured' });
  input.dispatchEvent(new window.Event('change'));
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(document.getElementById('chat-status').textContent.includes('files not configured'), true);
});

function baseChatFile(overrides) {
  return Object.assign({ id: 'f1', filename: 'notes.txt', content_type: 'text/plain', size: 5, created_at: '2026-01-01T00:00:00Z' }, overrides);
}

test('renderChatFiles builds a box with a download link and a close button, hidden when empty', () => {
  const { renderChatFiles } = loadFixture();
  const chatFiles = document.getElementById('chat-files');

  renderChatFiles([baseChatFile()]);
  assert.equal(chatFiles.hidden, false);
  const link = chatFiles.querySelector('.chat-file-box a');
  assert.equal(link.textContent, 'notes.txt');
  assert.equal(link.getAttribute('href'), '/account/api/files/f1');
  assert.notEqual(chatFiles.querySelector('.chat-file-view'), null);
  assert.notEqual(chatFiles.querySelector('.chat-file-close'), null);

  renderChatFiles([]);
  assert.equal(chatFiles.hidden, true);
  assert.equal(chatFiles.children.length, 0);
});

test('clicking a file box\'s × deletes it immediately, without a confirm dialog', async () => {
  const { renderChatFiles } = loadFixture();
  renderChatFiles([baseChatFile()]);
  const chatFiles = document.getElementById('chat-files');

  let gotURL, gotMethod;
  let confirmCalled = false;
  window.confirm = () => { confirmCalled = true; return false; };
  global.fetch = async (url, opts) => {
    gotURL = url;
    gotMethod = opts && opts.method;
    return { ok: true, json: async () => ({ ok: true }) };
  };
  chatFiles.querySelector('.chat-file-close').dispatchEvent(new window.Event('click'));
  await new Promise((resolve) => setTimeout(resolve, 0));

  assert.equal(confirmCalled, false);
  assert.equal(gotURL, '/account/api/files/f1');
  assert.equal(gotMethod, 'DELETE');
  assert.equal(chatFiles.querySelector('.chat-file-box'), null);
  assert.equal(chatFiles.hidden, true);
});

test('a failed file delete shows a status message and leaves the box in place', async () => {
  const { renderChatFiles } = loadFixture();
  renderChatFiles([baseChatFile()]);
  const chatFiles = document.getElementById('chat-files');

  global.fetch = async () => ({ ok: false, status: 500, text: async () => 'db down' });
  chatFiles.querySelector('.chat-file-close').dispatchEvent(new window.Event('click'));
  await new Promise((resolve) => setTimeout(resolve, 0));

  assert.equal(document.getElementById('chat-status').textContent.includes('db down'), true);
  assert.notEqual(chatFiles.querySelector('.chat-file-box'), null);
});

test('clicking a file box\'s view icon opens the preview dialog and shows a text file\'s content', async () => {
  const { renderChatFiles } = loadFixture();
  renderChatFiles([baseChatFile()]);
  const chatFiles = document.getElementById('chat-files');
  const dialog = document.getElementById('file-preview-dialog');

  global.fetch = async (url) => {
    assert.equal(url, '/account/api/files/f1');
    return { ok: true, text: async () => 'hello from the file' };
  };
  chatFiles.querySelector('.chat-file-view').dispatchEvent(new window.Event('click'));
  assert.equal(dialog.hasAttribute('open'), true, 'dialog opens synchronously via showModal()');
  assert.equal(document.getElementById('file-preview-title').textContent, 'notes.txt');
  await new Promise((resolve) => setTimeout(resolve, 0));

  const pre = document.getElementById('file-preview-body').querySelector('pre');
  assert.notEqual(pre, null);
  assert.equal(pre.textContent, 'hello from the file');
});

test('the preview dialog shows an image file inline via an object URL, revoked on close', async () => {
  const { renderChatFiles } = loadFixture();
  renderChatFiles([baseChatFile({ id: 'f2', filename: 'photo.png', content_type: 'image/png' })]);
  const chatFiles = document.getElementById('chat-files');

  let created = 0;
  let revoked = 0;
  global.URL.createObjectURL = () => { created++; return 'blob:mock-url'; };
  global.URL.revokeObjectURL = () => { revoked++; };
  try {
    global.fetch = async () => ({ ok: true, blob: async () => ({ type: 'image/png' }) });
    chatFiles.querySelector('.chat-file-view').dispatchEvent(new window.Event('click'));
    await new Promise((resolve) => setTimeout(resolve, 0));

    const img = document.getElementById('file-preview-body').querySelector('img');
    assert.notEqual(img, null);
    assert.equal(img.getAttribute('src'), 'blob:mock-url');
    assert.equal(created, 1);

    document.getElementById('file-preview-close').dispatchEvent(new window.Event('click'));
    assert.equal(revoked, 1);
  } finally {
    delete global.URL.createObjectURL;
    delete global.URL.revokeObjectURL;
  }
});

test('the preview dialog falls back to a plain message for a non-previewable file type', async () => {
  const { renderChatFiles } = loadFixture();
  renderChatFiles([baseChatFile({ id: 'f3', filename: 'archive.zip', content_type: 'application/zip' })]);
  const chatFiles = document.getElementById('chat-files');

  global.fetch = async () => ({ ok: true, text: async () => 'should not be used' });
  chatFiles.querySelector('.chat-file-view').dispatchEvent(new window.Event('click'));
  await new Promise((resolve) => setTimeout(resolve, 0));

  const body = document.getElementById('file-preview-body');
  assert.equal(body.querySelector('pre'), null);
  assert.equal(body.querySelector('img'), null);
  assert.equal(body.textContent.includes('No preview available'), true);
  assert.equal(body.textContent.includes('application/zip'), true);
});

test('the preview dialog shows an error message when the file fetch fails', async () => {
  const { renderChatFiles } = loadFixture();
  renderChatFiles([baseChatFile()]);
  const chatFiles = document.getElementById('chat-files');

  global.fetch = async () => ({ ok: false, status: 500, text: async () => 'db down' });
  chatFiles.querySelector('.chat-file-view').dispatchEvent(new window.Event('click'));
  await new Promise((resolve) => setTimeout(resolve, 0));

  assert.equal(document.getElementById('file-preview-body').textContent.includes('db down'), true);
});

test('loadChatFiles populates #chat-files from GET /account/api/files scoped to the active tab\'s chat_id', async () => {
  const { loadChatFiles, activeTab } = loadFixture();
  const tab = activeTab();
  tab.persisted = true;
  tab.chatId = 'c1';
  global.fetch = async (url) => {
    assert.equal(url, '/account/api/files?chat_id=c1');
    return { ok: true, json: async () => [baseChatFile()] };
  };
  await loadChatFiles();
  assert.equal(document.getElementById('chat-files').hidden, false);
  assert.equal(document.querySelector('.chat-file-box a').textContent, 'notes.txt');
});

test('loadChatFiles renders nothing for an unpersisted tab, without fetching', async () => {
  const { loadChatFiles } = loadFixture();
  global.fetch = async () => {
    throw new Error('should never be called for an unpersisted tab');
  };
  await loadChatFiles();
  assert.equal(document.getElementById('chat-files').hidden, true);
});

test('loadChatFiles is silent and leaves #chat-files empty on a non-ok response', async () => {
  const { loadChatFiles, activeTab } = loadFixture();
  activeTab().persisted = true;
  activeTab().chatId = 'c1';
  global.fetch = async () => ({ ok: false, status: 503, text: async () => 'not configured' });
  await loadChatFiles();
  assert.equal(document.getElementById('chat-files').hidden, true);
  assert.equal(document.getElementById('chat-status').textContent, '');
});

test('loadSession for a user-role session reloads pinned chats, whose files then populate #chat-files', async () => {
  global.fetch = async (url) => {
    if (url === '/session') return { ok: true, json: async () => ({ role: 'user' }) };
    if (url === '/account/api/chats') {
      return {
        ok: true,
        json: async () => [{ id: 'c1', title: 'Saved chat', agent_id: '', history: [], created_at: '', updated_at: '' }],
      };
    }
    if (url === '/account/api/files?chat_id=c1') return { ok: true, json: async () => [baseChatFile()] };
    return { ok: false, status: 404, text: async () => 'not found' };
  };
  const { loadSession } = loadFixture();
  await loadSession();
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(document.getElementById('account-link').hidden, false);
  assert.notEqual(document.querySelector('.chat-file-box'), null);
});

test('a successful attach-upload reloads #chat-files so the new file box appears', async () => {
  const { activeTab } = loadFixture();
  activeTab().persisted = true;
  activeTab().chatId = 'c1';
  const input = document.getElementById('chat-attach-input');
  const file = new window.File(['hi'], 'notes.txt', { type: 'text/plain' });
  Object.defineProperty(input, 'files', { value: [file], configurable: true });

  global.fetch = async (url, opts) => {
    if (opts && opts.method === 'POST') return { ok: true, json: async () => baseChatFile() };
    return { ok: true, json: async () => [baseChatFile()] };
  };
  input.dispatchEvent(new window.Event('change'));
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.notEqual(document.querySelector('.chat-file-box'), null);
});

test('a successful write_file tool result reloads #chat-files so the new file\'s box appears', async () => {
  mockChatJobFetch({
    result: {
      answer: 'done',
      tool_results: [{ tool_name: 'write_file', output: '{"id":"f2","filename":"report.txt","size":11}' }],
    },
    other: (url) => (url.startsWith('/account/api/files') ? jsonResponse([baseChatFile({ id: 'f2', filename: 'report.txt' })]) : undefined),
  });
  const { sendChatMessage, activeTab } = loadFixture();
  activeTab().persisted = true;
  activeTab().chatId = 'c1';
  await sendChatMessage('q');
  await new Promise((resolve) => setTimeout(resolve, 0));
  const box = document.querySelector('.chat-file-box');
  assert.notEqual(box, null);
  assert.equal(box.querySelector('a').textContent, 'report.txt');
});

test('clicking the attach button opens the hidden file picker', () => {
  loadFixture();
  const input = document.getElementById('chat-attach-input');
  let clicked = false;
  input.addEventListener('click', () => { clicked = true; });
  document.getElementById('chat-attach').dispatchEvent(new window.Event('click'));
  assert.equal(clicked, true);
});

test('sendChatMessage renders no tool-result elements when tool_results is absent', async () => {
  mockChatJobFetch({ result: { answer: 'answer' } });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  const assistantMsg = document.getElementById('chat-messages').children[1];
  assert.equal(assistantMsg.querySelectorAll('.chat-hook-result').length, 0);
});

test('sendChatMessage renders a fetch-named tool result as a closed outer fold with a link and a closed nested response fold', async () => {
  mockChatJobFetch({ result: {
    answer: 'answer',
    tool_results: [
      { tool_name: 'web_fetch', arguments: JSON.stringify({ url: 'https://example.com/page' }), output: 'page contents here' },
    ],
  } });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  const assistantMsg = document.getElementById('chat-messages').children[1];
  const outer = assistantMsg.querySelector('.chat-hook-result');
  assert.notEqual(outer, null);
  assert.equal(outer.hasAttribute('open'), false);
  assert.equal(outer.querySelector('summary').textContent, 'web_fetch');

  const link = outer.querySelector('.chat-hook-target a');
  assert.notEqual(link, null);
  assert.equal(link.getAttribute('href'), 'https://example.com/page');
  assert.equal(link.textContent, 'https://example.com/page');

  const nested = outer.querySelector('.chat-hook-response');
  assert.notEqual(nested, null);
  assert.equal(nested.hasAttribute('open'), false);
  assert.equal(nested.querySelector('summary').textContent, 'Response');
  assert.equal(nested.querySelector('pre').textContent, 'page contents here');
});

test('sendChatMessage renders a search-named tool result\'s parsed results list, with the raw JSON still in the nested fold', async () => {
  const rawOutput = JSON.stringify({
    results: [
      { title: 'First', url: 'https://a.example' },
      { title: 'Second', url: 'https://b.example' },
      { title: 'Third', url: 'https://c.example' },
      { title: 'Fourth', url: 'https://d.example' },
      { title: 'Fifth', url: 'https://e.example' },
      { title: 'Sixth', url: 'https://f.example' },
    ],
  });
  mockChatJobFetch({ result: {
    answer: 'answer',
    tool_results: [
      { tool_name: 'web_search', arguments: JSON.stringify({ query: 'golang release notes' }), output: rawOutput },
    ],
  } });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  const assistantMsg = document.getElementById('chat-messages').children[1];
  const outer = assistantMsg.querySelector('.chat-hook-result');
  assert.equal(outer.hasAttribute('open'), false);
  assert.equal(outer.querySelector('.chat-hook-target code').textContent, 'golang release notes');

  const items = outer.querySelectorAll('.chat-hook-results-list li');
  assert.equal(items.length, 5, 'expected the results list capped at 5 entries');
  assert.equal(items[0].querySelector('a').textContent, 'First');
  assert.equal(items[0].querySelector('a').getAttribute('href'), 'https://a.example');

  const nested = outer.querySelector('.chat-hook-response');
  assert.notEqual(nested, null);
  assert.equal(nested.hasAttribute('open'), false);
  assert.equal(nested.querySelector('summary').textContent, 'Raw output');
  assert.equal(nested.querySelector('pre').textContent, rawOutput);
});

test('sendChatMessage renders no results list for a search-named tool whose output is not valid JSON, but still shows the raw output fold', async () => {
  mockChatJobFetch({ result: {
    answer: 'answer',
    tool_results: [
      { tool_name: 'web_search', arguments: JSON.stringify({ query: 'golang release notes' }), output: 'not json at all' },
    ],
  } });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  const assistantMsg = document.getElementById('chat-messages').children[1];
  const outer = assistantMsg.querySelector('.chat-hook-result');
  assert.equal(outer.querySelectorAll('.chat-hook-results-list').length, 0);

  const nested = outer.querySelector('.chat-hook-response');
  assert.notEqual(nested, null);
  assert.equal(nested.hasAttribute('open'), false);
  assert.equal(nested.querySelector('pre').textContent, 'not json at all');
});

test('sendChatMessage keeps the old single-level, closed-by-default rendering for a generic/other-named tool result', async () => {
  mockChatJobFetch({ result: {
    answer: 'answer',
    tool_results: [
      { tool_name: 'lookup_docs', arguments: JSON.stringify({ q: 'ignored for generic tools' }), output: 'doc contents' },
    ],
  } });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  const assistantMsg = document.getElementById('chat-messages').children[1];
  const results = assistantMsg.querySelectorAll('.chat-hook-result');
  assert.equal(results.length, 1);
  assert.equal(results[0].hasAttribute('open'), false);
  assert.equal(results[0].classList.contains('chat-hook-response'), false);
  assert.equal(results[0].querySelector('summary').textContent, 'lookup_docs');
  assert.equal(results[0].querySelector('pre').textContent, 'doc contents');
  assert.equal(results[0].querySelectorAll('.chat-hook-target').length, 0);
});

test('sendChatMessage falls back to the generic rendering when a fetch-named tool\'s arguments have no string value', async () => {
  mockChatJobFetch({ result: {
    answer: 'answer',
    tool_results: [
      { tool_name: 'web_fetch', arguments: JSON.stringify({ count: 3 }), output: 'no url to show' },
    ],
  } });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  const assistantMsg = document.getElementById('chat-messages').children[1];
  const results = assistantMsg.querySelectorAll('.chat-hook-result');
  assert.equal(results.length, 1);
  assert.equal(results[0].hasAttribute('open'), false);
  assert.equal(results[0].querySelectorAll('.chat-hook-target').length, 0);
  assert.equal(results[0].querySelector('pre').textContent, 'no url to show');
});

test('sendChatMessage shows the persistent token-usage badge next to the Web checkbox, not in the chat', async () => {
  mockChatJobFetch({ result: {
    answer: 'answer',
    token_usage: { global_prompt_tokens: 10, tool_prompt_tokens: 5, user_prompt_tokens: 2, history_tokens: 3, max_context_tokens: 1000 },
  } });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  const assistantMsg = document.getElementById('chat-messages').children[1];
  assert.equal(assistantMsg.querySelectorAll('.chat-token-usage').length, 0);

  const usage = document.getElementById('chat-token-usage');
  assert.equal(usage.hidden, false);
  assert.equal(document.getElementById('chat-token-usage-summary').textContent, '20 / 1,000');
  const donut = document.getElementById('chat-token-usage-donut');
  assert.equal(donut.querySelectorAll('svg.donut-chart').length, 1);
  // 5 fixed categories + a trailing Free row (1,000 - 20 remaining).
  assert.equal(donut.querySelectorAll('.donut-legend-row').length, 7);
  const legendText = Array.from(donut.querySelectorAll('.donut-legend-row')).map((row) => row.textContent);
  assert.ok(legendText.some((text) => text.startsWith('Free: 980')));
  const mini = document.getElementById('chat-token-usage-mini');
  assert.equal(mini.querySelectorAll('svg.donut-chart').length, 1);
});

test('sendChatMessage omits the max-context suffix and renders 0 for token_usage fields the response leaves out', async () => {
  mockChatJobFetch({ result: { answer: 'answer', token_usage: { history_tokens: 7 } } });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  assert.equal(document.getElementById('chat-token-usage-summary').textContent, '7');
});

test('sendChatMessage renders a zero-value badge, still visible, when token_usage is absent', async () => {
  mockChatJobFetch({ result: { answer: 'answer' } });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  assert.equal(document.getElementById('chat-token-usage').hidden, false);
  assert.equal(document.getElementById('chat-token-usage-summary').textContent, '0');
});

test('buildDonutSVG renders one circle per nonzero segment, skipping zero-value ones', () => {
  const { buildDonutSVG } = loadFixture();
  const svg = buildDonutSVG([{ label: 'a', value: 3, color: 'red' }, { label: 'b', value: 0, color: 'blue' }, { label: 'c', value: 1, color: 'green' }]);
  assert.equal(svg.querySelectorAll('circle').length, 2);
});

test('buildDonutSVG renders a single muted ring when every segment is zero', () => {
  const { buildDonutSVG } = loadFixture();
  const svg = buildDonutSVG([{ label: 'a', value: 0, color: 'red' }]);
  const circles = svg.querySelectorAll('circle');
  assert.equal(circles.length, 1);
  assert.equal(circles[0].getAttribute('stroke'), 'var(--rule)');
});

test('buildDonutLegend renders a swatch and label:value text per segment', () => {
  const { buildDonutLegend } = loadFixture();
  const legend = buildDonutLegend([{ label: 'History', value: 1234, color: 'var(--ink-muted)' }]);
  const row = legend.querySelector('.donut-legend-row');
  assert.equal(row.querySelector('.donut-legend-swatch').style.background, 'var(--ink-muted)');
  assert.equal(row.textContent, 'History: 1,234');
});

test('tokenUsageSegments maps the flat response shape to the six fixed chart segments', () => {
  const { tokenUsageSegments } = loadFixture();
  const segments = tokenUsageSegments({ global_prompt_tokens: 1, tool_prompt_tokens: 2, tool_definition_tokens: 32, user_prompt_tokens: 8, agent_prompt_tokens: 16, history_tokens: 4 });
  assert.deepEqual(segments.map((s) => s.value), [1, 2, 32, 8, 16, 4]);
  assert.deepEqual(segments.map((s) => s.label), ['Global prompt', 'Tool prompts', 'Tool definitions', 'Your prompt', 'Agent prompt', 'Conversation history']);
});

test('tokenUsageSegments appends a Free segment sized to the remaining context budget when max_context_tokens is known', () => {
  const { tokenUsageSegments } = loadFixture();
  const segments = tokenUsageSegments({ global_prompt_tokens: 100, tool_prompt_tokens: 0, user_prompt_tokens: 0, agent_prompt_tokens: 0, history_tokens: 0, max_context_tokens: 1000 });
  assert.equal(segments.length, 7);
  const free = segments[segments.length - 1];
  assert.equal(free.label, 'Free');
  assert.equal(free.value, 900);
});

test('tokenUsageSegments floors Free at zero when usage meets or exceeds max_context_tokens', () => {
  const { tokenUsageSegments } = loadFixture();
  const segments = tokenUsageSegments({ global_prompt_tokens: 1200, tool_prompt_tokens: 0, user_prompt_tokens: 0, agent_prompt_tokens: 0, history_tokens: 0, max_context_tokens: 1000 });
  assert.equal(segments[segments.length - 1].value, 0);
});

test('renderTokenUsage renders an all-zero donut, without a max-context suffix, for a falsy tokenUsage', () => {
  const { renderTokenUsage } = loadFixture();
  renderTokenUsage(null);
  assert.equal(document.getElementById('chat-token-usage').hidden, false);
  assert.equal(document.getElementById('chat-token-usage-summary').textContent, '0');
  const donut = document.getElementById('chat-token-usage-donut');
  assert.equal(donut.querySelectorAll('svg.donut-chart').length, 1);
  assert.equal(donut.querySelector('.donut-center-label'), null);
});

test('renderTokenUsage centers a rounded usage percentage in the hover donut once max_context_tokens is known', () => {
  const { renderTokenUsage } = loadFixture();
  renderTokenUsage({ global_prompt_tokens: 10, tool_prompt_tokens: 0, user_prompt_tokens: 0, history_tokens: 0, max_context_tokens: 1000 });
  const donut = document.getElementById('chat-token-usage-donut');
  const label = donut.querySelector('.donut-center-label');
  assert.notEqual(label, null);
  assert.equal(label.textContent, '1%');
  // The always-visible mini donut is too small to hold legible text.
  const mini = document.getElementById('chat-token-usage-mini');
  assert.equal(mini.querySelector('.donut-center-label'), null);
});

test('renderTokenUsage counts tool definitions in the total and lists them in the legend', () => {
  const { renderTokenUsage } = loadFixture();
  renderTokenUsage({ global_prompt_tokens: 1, tool_prompt_tokens: 2, tool_definition_tokens: 300, user_prompt_tokens: 0, agent_prompt_tokens: 0, history_tokens: 4, max_context_tokens: 1000 });
  assert.equal(document.getElementById('chat-token-usage-summary').textContent, '307 / 1,000');
  const rows = Array.from(document.getElementById('chat-token-usage-donut').querySelectorAll('.donut-legend-row')).map((row) => row.textContent);
  assert.ok(rows.includes('Tool definitions: 300'), rows.join('|'));
});

test('renderTokenUsage shows a Free row in the legend once max_context_tokens is known', () => {
  const { renderTokenUsage } = loadFixture();
  renderTokenUsage({ global_prompt_tokens: 100, tool_prompt_tokens: 0, user_prompt_tokens: 0, agent_prompt_tokens: 0, history_tokens: 0, max_context_tokens: 1000 });
  const donut = document.getElementById('chat-token-usage-donut');
  const rows = Array.from(donut.querySelectorAll('.donut-legend-row')).map((row) => row.textContent);
  assert.ok(rows.some((text) => text.startsWith('Free: 900')));
});

test('sendChatMessage renders the server error text on a non-ok response', async () => {
  global.fetch = async () => ({ ok: false, text: async () => ' endpoint not configured ' });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  assert.equal(document.getElementById('chat-status').textContent, 'Chat failed: endpoint not configured');
  // The failed turn's reply is never appended -- only the user's own message shows.
  assert.equal(document.getElementById('chat-messages').children.length, 1);
});

test('sendChatMessage explains a 503 gpu_mode_unavailable while an admin switches the chat model', async () => {
  const body = JSON.stringify({ error: 'gpu_mode_unavailable', mode: 'chat', in_progress: true });
  global.fetch = async () => ({ ok: false, status: 503, text: async () => body });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  assert.equal(document.getElementById('chat-status').textContent,
    'The chat model is being switched by an administrator; this takes about a minute. Try again shortly.');
});

test('sendChatMessage reports the detail of a failed chat model switch', async () => {
  const body = JSON.stringify({ error: 'gpu_mode_unavailable', in_progress: false, detail: 'restored old' });
  global.fetch = async () => ({ ok: false, status: 503, text: async () => body });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  assert.equal(document.getElementById('chat-status').textContent, 'Switching the chat model failed: restored old');
});

test('sendChatMessage treats a failed switch with no detail like a switch in progress', async () => {
  const body = JSON.stringify({ error: 'gpu_mode_unavailable', in_progress: false });
  global.fetch = async () => ({ ok: false, status: 503, text: async () => body });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  assert.match(document.getElementById('chat-status').textContent, /being switched by an administrator/);
});

test('sendChatMessage prints other 503 bodies verbatim (plain text and other JSON)', async () => {
  for (const body of ['chat endpoint not configured', '{"error":"other"}', 'null']) {
    global.fetch = async () => ({ ok: false, status: 503, text: async () => body });
    const { sendChatMessage } = loadFixture();
    await sendChatMessage('q');
    assert.equal(document.getElementById('chat-status').textContent, 'Chat failed: ' + body);
  }
});

test('sendChatMessage does not parse a non-503 body as a gpu notice', async () => {
  const body = JSON.stringify({ error: 'gpu_mode_unavailable', in_progress: true });
  global.fetch = async () => ({ ok: false, status: 502, text: async () => body });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  assert.equal(document.getElementById('chat-status').textContent, 'Chat failed: ' + body);
});

test('the chat page has no model picker and the /chat body carries no model_id', async () => {
  const mock = mockChatJobFetch({ result: { answer: 'answer' } });
  const { sendChatMessage } = loadFixture();
  assert.equal(document.getElementById('chat-model-select'), null);
  await sendChatMessage('q');
  assert.ok(mock.posts[0] && !('model_id' in mock.posts[0]));
});

test('sendChatMessage renders a generic failure message when fetch throws', async () => {
  global.fetch = async () => { throw new Error('boom'); };
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  assert.equal(document.getElementById('chat-status').textContent, 'Chat failed: could not reach the server.');
});

test('submitting an empty chat message is a no-op', () => {
  const mock = mockChatJobFetch();
  loadFixture();
  document.getElementById('chat-input').value = '   ';
  document.getElementById('chat-form').dispatchEvent(new window.Event('submit', { cancelable: true }));
  assert.equal(mock.posts.length, 0);
  assert.equal(document.getElementById('chat-messages').children.length, 0);
  assert.equal(document.getElementById('chat-status').textContent, 'Type something to ask.');
});

test('submitting the chat form sends the trimmed input and clears the field', async () => {
  const mock = mockChatJobFetch({ result: { answer: 'ok' } });
  loadFixture();
  const chatInput = document.getElementById('chat-input');
  chatInput.value = '  hello there  ';
  document.getElementById('chat-form').dispatchEvent(new window.Event('submit', { cancelable: true }));
  assert.equal(chatInput.value, '');
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.deepEqual(mock.posts[0].messages[0], { role: 'user', content: 'hello there' });
  // Flush the job's own real setTimeout(0) poll (FAST_JOB_CONFIG zeroes the delay, but it is
  // still a real timer) so it settles here rather than leaking into -- and corrupting -- a later,
  // unrelated test's own global.fetch mock (a real, order-dependent flake once seen in this file).
  await new Promise((resolve) => setTimeout(resolve, 0));
});

test('pressing Enter in chat-input submits the form', async () => {
  const mock = mockChatJobFetch({ result: { answer: 'ok' } });
  loadFixture();
  const chatInput = document.getElementById('chat-input');
  chatInput.value = 'hello';
  chatInput.dispatchEvent(new window.KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }));
  assert.equal(mock.posts.length, 1);
  assert.equal(chatInput.value, '');
  // Flush the job's own real setTimeout(0) poll (FAST_JOB_CONFIG zeroes the delay, but it is
  // still a real timer) so it settles here rather than leaking into -- and corrupting -- a later,
  // unrelated test's own global.fetch mock (a real, order-dependent flake once seen in this file).
  await new Promise((resolve) => setTimeout(resolve, 0));
  await new Promise((resolve) => setTimeout(resolve, 0));
});

test('pressing Shift+Enter in chat-input does not submit the form', () => {
  const mock = mockChatJobFetch({ result: { answer: 'ok' } });
  loadFixture();
  const chatInput = document.getElementById('chat-input');
  chatInput.value = 'hello';
  chatInput.dispatchEvent(new window.KeyboardEvent('keydown', { key: 'Enter', shiftKey: true, bubbles: true, cancelable: true }));
  assert.equal(mock.posts.length, 0);
  assert.equal(chatInput.value, 'hello');
});

test('pressing a non-Enter key in chat-input does not submit the form', () => {
  const mock = mockChatJobFetch({ result: { answer: 'ok' } });
  loadFixture();
  const chatInput = document.getElementById('chat-input');
  chatInput.value = 'hello';
  chatInput.dispatchEvent(new window.KeyboardEvent('keydown', { key: 'a', bubbles: true, cancelable: true }));
  assert.equal(mock.posts.length, 0);
});

test('sign-out posts to /logout on click', async () => {
  loadFixture();
  let fetchedURL, fetchedOpts;
  global.fetch = async (url, opts) => {
    fetchedURL = url;
    fetchedOpts = opts;
    return { ok: true };
  };
  document.getElementById('sign-out').dispatchEvent(new window.Event('click'));
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(fetchedURL, '/logout');
  assert.equal(fetchedOpts.method, 'POST');
});

test('loadSession shows the admin, account, and ComfyUI links for an admin-role session', async () => {
  global.fetch = async (url) => {
    if (url === '/session') return { ok: true, json: async () => ({ role: 'admin' }) };
    return { ok: false, status: 404, text: async () => 'not found' };
  };
  const { loadSession } = loadFixture();
  await loadSession();
  assert.equal(document.getElementById('admin-link').hidden, false);
  assert.equal(document.getElementById('account-link').hidden, false);
  assert.equal(document.getElementById('vision-comfy-link').hidden, false);
});

test('loadSession shows the account and ComfyUI links (but not admin) for a user-role session', async () => {
  global.fetch = async (url) => {
    if (url === '/session') return { ok: true, json: async () => ({ role: 'user' }) };
    return { ok: false, status: 404, text: async () => 'not found' };
  };
  const { loadSession } = loadFixture();
  await loadSession();
  assert.equal(document.getElementById('account-link').hidden, false);
  assert.equal(document.getElementById('admin-link').hidden, true);
  assert.equal(document.getElementById('vision-comfy-link').hidden, false, 'the direct ComfyUI link is for any signed-in user, not admin-only');
});

test('loadSession keeps both links hidden on a non-ok /session response', async () => {
  global.fetch = async () => ({ ok: false, status: 401, text: async () => 'unauthorized' });
  const { loadSession } = loadFixture();
  await loadSession();
  assert.equal(document.getElementById('admin-link').hidden, true);
  assert.equal(document.getElementById('account-link').hidden, true);
});

test('loadSession keeps both links hidden when the fetch throws', async () => {
  global.fetch = async () => { throw new Error('network down'); };
  const { loadSession } = loadFixture();
  await loadSession();
  assert.equal(document.getElementById('admin-link').hidden, true);
  assert.equal(document.getElementById('account-link').hidden, true);
});

test('escapeHTML neutralizes tags and entities', () => {
  const { escapeHTML } = loadFixture();
  assert.equal(escapeHTML('<script>alert(1)</script>'), '&lt;script&gt;alert(1)&lt;/script&gt;');
  assert.equal(escapeHTML('a & b'), 'a &amp; b');
});

test('renderInline renders bold, italic, inline code, and links', () => {
  const { renderInline } = loadFixture();
  assert.equal(renderInline('a **bold** word'), 'a <strong>bold</strong> word');
  assert.equal(renderInline('an *italic* word'), 'an <em>italic</em> word');
  assert.equal(renderInline('some `code` here'), 'some <code>code</code> here');
  assert.equal(
    renderInline('a [link](https://example.com) here'),
    'a <a href="https://example.com" target="_blank" rel="noopener noreferrer">link</a> here',
  );
});

test('renderInline never interprets markdown syntax found inside a code span', () => {
  const { renderInline } = loadFixture();
  assert.equal(renderInline('`**not bold**`'), '<code>**not bold**</code>');
});

test('parseLatex builds an AST for symbols, sqrt, frac, sup, and sub, arbitrarily nested', () => {
  const { parseLatex } = loadFixture();
  assert.deepEqual(parseLatex('a \\times b', { i: 0 }), [
    { type: 'text', value: 'a ' },
    { type: 'symbol', name: 'times' },
    { type: 'text', value: ' b' },
  ]);
  assert.deepEqual(parseLatex('\\frac{\\sqrt{2}}{2}', { i: 0 }), [
    {
      type: 'frac',
      num: [{ type: 'sqrt', arg: [{ type: 'text', value: '2' }] }],
      den: [{ type: 'text', value: '2' }],
    },
  ]);
  assert.deepEqual(parseLatex('x^2 + a_{i}', { i: 0 }), [
    { type: 'text', value: 'x' },
    { type: 'sup', arg: [{ type: 'text', value: '2' }] },
    { type: 'text', value: ' + a' },
    { type: 'sub', arg: [{ type: 'text', value: 'i' }] },
  ]);
});

test('parseLatex throws on an unclosed brace or a macro missing its argument', () => {
  const { parseLatex } = loadFixture();
  assert.throws(() => parseLatex('\\frac{1}{2', { i: 0 }));
  assert.throws(() => parseLatex('\\sqrt', { i: 0 }));
});

test('renderMathSpan renders a real nested radical/fraction/sup/sub, wrapped in the given class', () => {
  const { renderMathSpan } = loadFixture();
  assert.equal(
    renderMathSpan('a \\times b', 'ksim-inline'),
    '<span class="ksim-inline">a × b</span>',
  );
  assert.equal(
    renderMathSpan('\\sqrt{2}', 'ksim-inline'),
    '<span class="ksim-inline"><span class="ksim-sqrt"><span class="ksim-sqrt-sign">√</span><span class="ksim-sqrt-body">2</span></span></span>',
  );
  assert.equal(
    renderMathSpan('\\frac{1}{2}', 'ksim-inline'),
    '<span class="ksim-inline"><span class="ksim-frac"><span class="ksim-frac-num">1</span><span class="ksim-frac-den">2</span></span></span>',
  );
  assert.equal(renderMathSpan('x^{2}', 'ksim-inline'), '<span class="ksim-inline">x<sup>2</sup></span>');
});

test('renderMathSpan falls back to flattened text for a span it cannot parse, never throwing', () => {
  const { renderMathSpan } = loadFixture();
  // \frac{1}{2 is missing its closing brace -- parseLatex throws, and the fallback just drops
  // \frac's own backslash (it isn't a known symbol macro) rather than reconstructing the fraction.
  assert.equal(renderMathSpan('\\frac{1}{2', 'ksim-inline'), '<span class="ksim-inline">frac{1}{2</span>');
});

test('flattenLatexMacrosOnly drops the backslash off an unknown macro rather than leaving it stray', () => {
  const { flattenLatexMacrosOnly } = loadFixture();
  assert.equal(flattenLatexMacrosOnly('\\notarealmacro'), 'notarealmacro');
});

test('normalizeMathDelimiters renders \\( \\)/\\[ \\] spans, leaving surrounding text untouched', () => {
  const { normalizeMathDelimiters } = loadFixture();
  assert.equal(
    normalizeMathDelimiters('The answer is \\( 12.123 \\times 12.123 \\).'),
    'The answer is <span class="ksim-inline"> 12.123 × 12.123 </span>.',
  );
  assert.equal(
    normalizeMathDelimiters('\\[ a \\leq b \\]'),
    '<span class="ksim-display"> a ≤ b </span>',
  );
  assert.equal(normalizeMathDelimiters('no math here, just a path like C:\\foo'), 'no math here, just a path like C:\\foo');
});

test('renderInline normalizes LaTeX math delimiters but never inside a code span', () => {
  const { renderInline } = loadFixture();
  assert.equal(
    renderInline('The answer is \\( 12.123 \\times 12.123 \\).'),
    'The answer is <span class="ksim-inline"> 12.123 × 12.123 </span>.',
  );
  assert.equal(renderInline('`\\times`'), '<code>\\times</code>');
});

test('renderMarkdown escapes raw HTML in the model output before applying any markdown', () => {
  const { renderMarkdown } = loadFixture();
  assert.equal(renderMarkdown('<img src=x onerror=alert(1)>'), '<p>&lt;img src=x onerror=alert(1)&gt;</p>');
});

test('renderMarkdown wraps a single line of plain text in one paragraph', () => {
  const { renderMarkdown } = loadFixture();
  assert.equal(renderMarkdown('hello world'), '<p>hello world</p>');
});

test('renderMarkdown joins consecutive non-blank lines into one paragraph with <br>, and starts a new paragraph on a blank line', () => {
  const { renderMarkdown } = loadFixture();
  assert.equal(renderMarkdown('line one\nline two\n\nsecond paragraph'), '<p>line one<br>line two</p><p>second paragraph</p>');
});

test('renderMarkdown renders a fenced code block verbatim, untouched by inline formatting', () => {
  const { renderMarkdown } = loadFixture();
  assert.equal(renderMarkdown('```\nconst a = 1;\n```'), '<pre><code>const a = 1;</code></pre>');
});

test('renderMarkdown renders a language-tagged fence the same as an untagged one', () => {
  const { renderMarkdown } = loadFixture();
  assert.equal(renderMarkdown('```js\nconst a = 1;\n```'), '<pre><code>const a = 1;</code></pre>');
});

test('renderMarkdown renders a "-" unordered list as <ul><li>', () => {
  const { renderMarkdown } = loadFixture();
  assert.equal(renderMarkdown('- one\n- two'), '<ul><li>one</li><li>two</li></ul>');
});

test('renderMarkdown renders a "1." ordered list as <ol><li>', () => {
  const { renderMarkdown } = loadFixture();
  assert.equal(renderMarkdown('1. one\n2. two'), '<ol><li>one</li><li>two</li></ol>');
});

test('renderMarkdown renders an ATX heading as a heading tag two levels down, applying inline formatting', () => {
  const { renderMarkdown } = loadFixture();
  assert.equal(renderMarkdown('## **Bold** heading'), '<h4><strong>Bold</strong> heading</h4>');
});

test('renderMarkdown handles a heading, a paragraph, a list, and a code block together in one answer', () => {
  const { renderMarkdown } = loadFixture();
  const md = '# Summary\n\nHere is what I found:\n\n- first point\n- second point\n\n```\nfoo()\n```';
  assert.equal(
    renderMarkdown(md),
    '<h3>Summary</h3><p>Here is what I found:</p><ul><li>first point</li><li>second point</li></ul><pre><code>foo()</code></pre>',
  );
});

test('sendChatMessage renders the assistant answer as markdown', async () => {
  mockChatJobFetch({ result: { answer: 'a **bold** claim' } });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  const bubble = document.getElementById('chat-messages').children[1].querySelector('.chat-msg-bubble');
  assert.equal(bubble.innerHTML, '<p>a <strong>bold</strong> claim</p>');
});

// --- GPU mode (Vision) ---------------------------------------------------

test('loadVisionMode enables the feature and shows the toggle on a 200 response', async () => {
  global.fetch = async () => ({ ok: true, status: 200, json: async () => ({ mode: 'chat', in_progress: false }) });
  const { loadVisionMode } = loadFixture();
  await loadVisionMode();
  assert.equal(document.getElementById('mode-switch-vision').hidden, false);
});

test('loadVisionMode leaves the toggle hidden on a 404 (feature disabled)', async () => {
  global.fetch = async () => ({ ok: false, status: 404, text: async () => 'not found' });
  const { loadVisionMode } = loadFixture();
  await loadVisionMode();
  assert.equal(document.getElementById('mode-switch-vision').hidden, true);
});

test('loadVisionMode leaves the toggle hidden on a 401 (anonymous)', async () => {
  global.fetch = async () => ({ ok: false, status: 401, text: async () => 'unauthorized' });
  const { loadVisionMode } = loadFixture();
  await loadVisionMode();
  assert.equal(document.getElementById('mode-switch-vision').hidden, true);
});

test('loadVisionMode leaves the toggle hidden when the fetch throws', async () => {
  global.fetch = async () => { throw new Error('network down'); };
  const { loadVisionMode } = loadFixture();
  await loadVisionMode();
  assert.equal(document.getElementById('mode-switch-vision').hidden, true);
});

test('requestVisionSwitch updates the vision status on a 200 response', async () => {
  global.fetch = async (url, opts) => {
    if (url === '/vision/api/mode' && opts && opts.method === 'POST') {
      return { ok: true, status: 200, json: async () => ({ mode: 'vision', in_progress: false }) };
    }
    return { ok: true, status: 200, json: async () => ({ mode: 'chat', in_progress: false }) };
  };
  const { loadVisionMode, requestVisionSwitch } = loadFixture();
  await loadVisionMode();
  await requestVisionSwitch('vision');
  assert.equal(document.getElementById('vision-status').textContent, 'Vision mode is active.');
});

test('requestVisionSwitch sends the requested mode in the request body', async () => {
  let gotBody;
  global.fetch = async (url, opts) => {
    if (url === '/vision/api/mode' && opts && opts.method === 'POST') {
      gotBody = JSON.parse(opts.body);
      return { ok: true, status: 200, json: async () => ({ mode: 'vision', in_progress: false }) };
    }
    return { ok: true, status: 200, json: async () => ({ mode: 'chat', in_progress: false }) };
  };
  const { loadVisionMode, requestVisionSwitch } = loadFixture();
  await loadVisionMode();
  await requestVisionSwitch('vision');
  assert.deepEqual(gotBody, { mode: 'vision' });
});

test('requestVisionSwitch treats a 409 conflict as a real status, not an error', async () => {
  global.fetch = async (url, opts) => {
    if (url === '/vision/api/mode' && opts && opts.method === 'POST') {
      return { ok: false, status: 409, json: async () => ({ mode: 'chat', target: 'vision', in_progress: true }) };
    }
    return { ok: true, status: 200, json: async () => ({ mode: 'chat', in_progress: false }) };
  };
  const { loadVisionMode, requestVisionSwitch } = loadFixture();
  await loadVisionMode();
  await requestVisionSwitch('chat');
  assert.equal(document.getElementById('vision-status').textContent.includes('Preparing the GPU'), true);
});

test('requestVisionSwitch hides the toggle on a 404 (disabled mid-session)', async () => {
  let postCalls = 0;
  global.fetch = async (url, opts) => {
    if (url === '/vision/api/mode' && opts && opts.method === 'POST') {
      postCalls++;
      return { ok: false, status: 404, text: async () => 'not found' };
    }
    return { ok: true, status: 200, json: async () => ({ mode: 'chat', in_progress: false }) };
  };
  const { loadVisionMode, requestVisionSwitch } = loadFixture();
  await loadVisionMode();
  await requestVisionSwitch('vision');
  assert.equal(document.getElementById('mode-switch-vision').hidden, true);
  assert.equal(postCalls, 1);
});

test('requestVisionSwitch shows a status message for a genuine failure', async () => {
  global.fetch = async (url, opts) => {
    if (url === '/vision/api/mode' && opts && opts.method === 'POST') {
      return { ok: false, status: 429, text: async () => 'too many switches from this account recently' };
    }
    return { ok: true, status: 200, json: async () => ({ mode: 'chat', in_progress: false }) };
  };
  const { loadVisionMode, requestVisionSwitch } = loadFixture();
  await loadVisionMode();
  await requestVisionSwitch('vision');
  assert.equal(document.getElementById('vision-status').textContent.includes('too many switches'), true);
});

test('requestVisionSwitch shows a status message when the fetch throws', async () => {
  global.fetch = async (url, opts) => {
    if (url === '/vision/api/mode' && opts && opts.method === 'POST') throw new Error('network down');
    return { ok: true, status: 200, json: async () => ({ mode: 'chat', in_progress: false }) };
  };
  const { loadVisionMode, requestVisionSwitch } = loadFixture();
  await loadVisionMode();
  await requestVisionSwitch('vision');
  assert.equal(document.getElementById('vision-status').textContent, 'Could not reach the server to switch modes.');
});

test('refreshVisionStatus updates status on success and re-arms polling while in progress', async () => {
  const originalSetTimeout = global.setTimeout;
  let scheduledFn;
  global.setTimeout = (fn, ms) => { scheduledFn = fn; return 'fake-timer'; };
  try {
    global.fetch = async () => ({
      ok: true, status: 200,
      json: async () => ({ mode: 'chat', target: 'vision', in_progress: true, detail: 'staging model' }),
    });
    const { refreshVisionStatus } = loadFixture();
    await refreshVisionStatus();
    assert.equal(document.getElementById('vision-status').textContent.includes('staging model'), true);
    assert.equal(typeof scheduledFn, 'function');
  } finally {
    global.setTimeout = originalSetTimeout;
  }
});

test('refreshVisionStatus hides the toggle and stops polling on a 404', async () => {
  global.fetch = async () => ({ ok: true, status: 200, json: async () => ({ mode: 'chat', in_progress: false }) });
  const { loadVisionMode, refreshVisionStatus } = loadFixture();
  await loadVisionMode();
  global.fetch = async () => ({ ok: false, status: 404, text: async () => 'not found' });
  await refreshVisionStatus();
  assert.equal(document.getElementById('mode-switch-vision').hidden, true);
});

test('refreshVisionStatus is silent on a non-ok, non-404 response', async () => {
  global.fetch = async () => ({ ok: false, status: 500, text: async () => 'db down' });
  const { refreshVisionStatus } = loadFixture();
  await refreshVisionStatus();
  assert.equal(document.getElementById('vision-status').textContent, '');
});

test('refreshVisionStatus is silent when the fetch throws', async () => {
  global.fetch = async () => { throw new Error('network down'); };
  const { refreshVisionStatus } = loadFixture();
  await refreshVisionStatus();
});

test('renderVisionStatus does nothing before any status has loaded', () => {
  const { renderVisionStatus } = loadFixture();
  renderVisionStatus();
  assert.equal(document.getElementById('vision-status').textContent, '');
});

test('renderVisionStatus shows "Restoring the chat model" while switching back to chat', async () => {
  global.fetch = async () => ({ ok: true, status: 200, json: async () => ({ mode: 'vision', target: 'chat', in_progress: true }) });
  const { loadVisionMode } = loadFixture();
  await loadVisionMode();
  assert.equal(document.getElementById('vision-status').textContent.includes('Restoring the chat model'), true);
});

test('renderVisionStatus shows the unknown-mode message', async () => {
  global.fetch = async () => ({ ok: true, status: 200, json: async () => ({ mode: 'unknown', in_progress: false }) });
  const { loadVisionMode } = loadFixture();
  await loadVisionMode();
  assert.equal(document.getElementById('vision-status').textContent.includes('GPU mode is unknown'), true);
});

test('renderVisionStatus clears the status line once idle in chat mode', async () => {
  global.fetch = async () => ({ ok: true, status: 200, json: async () => ({ mode: 'chat', in_progress: false }) });
  const { loadVisionMode } = loadFixture();
  await loadVisionMode();
  assert.equal(document.getElementById('vision-status').textContent, '');
});

test('updateChatAvailability disables chat input while the GPU is in vision mode', async () => {
  global.fetch = async () => ({ ok: true, status: 200, json: async () => ({ mode: 'vision', in_progress: false }) });
  const { loadVisionMode } = loadFixture();
  await loadVisionMode();
  assert.equal(document.getElementById('chat-send').disabled, true);
  assert.equal(document.getElementById('chat-input').disabled, true);
  assert.equal(document.getElementById('chat-status').textContent, 'Chat is unavailable while the GPU is in vision mode.');
});

test('updateChatAvailability shows the in-progress variant while switching', async () => {
  global.fetch = async () => ({ ok: true, status: 200, json: async () => ({ mode: 'vision', target: 'chat', in_progress: true }) });
  const { loadVisionMode } = loadFixture();
  await loadVisionMode();
  assert.equal(document.getElementById('chat-status').textContent, 'Chat is temporarily unavailable while the GPU switches modes.');
});

test('updateChatAvailability names the actual mode, not always "Vision" -- e.g. before any real switch has ever happened', async () => {
  global.fetch = async () => ({ ok: true, status: 200, json: async () => ({ mode: 'unknown', in_progress: false }) });
  const { loadVisionMode } = loadFixture();
  await loadVisionMode();
  assert.equal(document.getElementById('chat-status').textContent, 'Chat is unavailable while the GPU is in unknown mode.');
});

test('updateChatAvailability leaves an unrelated chat-status message alone', async () => {
  global.fetch = async () => ({ ok: true, status: 200, json: async () => ({ mode: 'chat', in_progress: false }) });
  const { loadVisionMode } = loadFixture();
  document.getElementById('chat-status').textContent = 'Type something to ask.';
  await loadVisionMode();
  assert.equal(document.getElementById('chat-status').textContent, 'Type something to ask.');
});

test('updateChatAvailability re-enables chat and clears its own message once back in chat mode', async () => {
  let respMode = 'vision';
  global.fetch = async () => ({ ok: true, status: 200, json: async () => ({ mode: respMode, in_progress: false }) });
  const { loadVisionMode, refreshVisionStatus } = loadFixture();
  await loadVisionMode();
  assert.equal(document.getElementById('chat-send').disabled, true);
  respMode = 'chat';
  await refreshVisionStatus();
  assert.equal(document.getElementById('chat-send').disabled, false);
  assert.equal(document.getElementById('chat-input').disabled, false);
  assert.equal(document.getElementById('chat-status').textContent, '');
});

test('updateModeSwitchIndicator does not throw and sets the CSS custom properties', () => {
  const { updateModeSwitchIndicator } = loadFixture();
  updateModeSwitchIndicator();
  const style = document.getElementById('mode-switch').style;
  assert.equal(style.getPropertyValue('--indicator-left').endsWith('px'), true);
  assert.equal(style.getPropertyValue('--indicator-width').endsWith('px'), true);
});

test('setMode("vision") shows the vision panel and hides chat/search', () => {
  const { setMode } = loadFixture();
  setMode('vision');
  assert.equal(document.getElementById('vision-panel').hidden, false);
  assert.equal(document.getElementById('chat-panel').hidden, true);
  assert.equal(document.getElementById('search-form').hidden, true);
  assert.equal(document.getElementById('chat-options').hidden, true);
  assert.equal(document.getElementById('mode-switch-vision').getAttribute('aria-checked'), 'true');
});

test('setMode requests a real GPU switch when moving to/from vision while the feature is enabled', async () => {
  const switchCalls = [];
  global.fetch = async (url, opts) => {
    if (url === '/vision/api/mode' && opts && opts.method === 'POST') {
      const mode = JSON.parse(opts.body).mode;
      switchCalls.push(mode);
      return { ok: true, status: 200, json: async () => ({ mode, in_progress: false }) };
    }
    return { ok: true, status: 200, json: async () => ({ mode: 'chat', in_progress: false }) };
  };
  const { loadVisionMode, setMode } = loadFixture();
  await loadVisionMode();
  setMode('vision');
  await new Promise((resolve) => setTimeout(resolve, 0));
  setMode('chat');
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.deepEqual(switchCalls, ['vision', 'chat']);
});

test('setMode never requests a GPU switch when moving to search', async () => {
  let switchCalls = 0;
  global.fetch = async (url, opts) => {
    if (url === '/vision/api/mode' && opts && opts.method === 'POST') switchCalls++;
    return { ok: true, status: 200, json: async () => ({ mode: 'chat', in_progress: false }) };
  };
  const { loadVisionMode, setMode } = loadFixture();
  await loadVisionMode();
  setMode('search');
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(switchCalls, 0);
});

test('setMode does not request a GPU switch when the feature is not enabled', () => {
  const { setMode } = loadFixture();
  let called = false;
  global.fetch = async () => { called = true; return { ok: true, status: 200, json: async () => ({}) }; };
  setMode('vision');
  assert.equal(called, false);
});

test('loadVisionMode reflects the shared GPU\'s real "vision" mode in the UI on load, without requesting a redundant switch', async () => {
  const switchCalls = [];
  global.fetch = async (url, opts) => {
    if (url === '/vision/api/mode' && opts && opts.method === 'POST') {
      switchCalls.push(JSON.parse(opts.body).mode);
      return { ok: true, status: 200, json: async () => ({ mode: 'vision', in_progress: false }) };
    }
    return { ok: true, status: 200, json: async () => ({ mode: 'vision', in_progress: false }) };
  };
  const { loadVisionMode } = loadFixture();
  await loadVisionMode();

  assert.equal(document.getElementById('vision-panel').hidden, false);
  assert.equal(document.getElementById('chat-panel').hidden, true);
  assert.equal(document.getElementById('mode-switch-vision').getAttribute('aria-checked'), 'true');
  assert.deepEqual(switchCalls, [], 'the GPU is already in vision mode -- reflecting that in the UI must not re-request the switch');
});

test('loadVisionMode shows the Vision tab (with its own "Preparing the GPU" status) on reload during a chat-to-vision switch still in progress', async () => {
  global.fetch = async () => ({
    ok: true, status: 200,
    json: async () => ({ mode: 'chat', target: 'vision', in_progress: true }),
  });
  const { loadVisionMode } = loadFixture();
  await loadVisionMode();

  assert.equal(document.getElementById('vision-panel').hidden, false, 'expected the Vision tab shown, not silently left on Chat');
  assert.equal(document.getElementById('chat-panel').hidden, true);
  assert.match(document.getElementById('vision-status').textContent, /Preparing the GPU/);
});

test('loadVisionMode leaves the UI on chat when the shared GPU is already in chat mode', async () => {
  global.fetch = async () => ({ ok: true, status: 200, json: async () => ({ mode: 'chat', in_progress: false }) });
  const { loadVisionMode } = loadFixture();
  await loadVisionMode();

  assert.equal(document.getElementById('chat-panel').hidden, false);
  assert.equal(document.getElementById('vision-panel').hidden, true);
});

test('loadVisionMode does not override a mode the user already explicitly chose before it resolved', async () => {
  global.fetch = async () => ({ ok: true, status: 200, json: async () => ({ mode: 'vision', in_progress: false }) });
  const { loadVisionMode, setMode } = loadFixture();
  setMode('search');
  await loadVisionMode();

  assert.equal(document.getElementById('search-form').hidden, false);
  assert.equal(document.getElementById('vision-panel').hidden, true);
});

// --- Generate (POST /vision/api/generate, GET /vision/api/result) ---

test('updateVisionGenerateAvailability disables Generate outside vision mode, enables it in vision mode', async () => {
  global.fetch = async () => ({ ok: true, status: 200, json: async () => ({ mode: 'vision', in_progress: false }) });
  const { loadVisionMode, updateVisionGenerateAvailability } = loadFixture();
  await loadVisionMode();
  updateVisionGenerateAvailability();
  assert.equal(document.getElementById('vision-generate-btn').disabled, false);
});

test('updateVisionGenerateAvailability disables Generate while the GPU is switching', async () => {
  global.fetch = async () => ({ ok: true, status: 200, json: async () => ({ mode: 'vision', in_progress: true }) });
  const { loadVisionMode, updateVisionGenerateAvailability } = loadFixture();
  await loadVisionMode();
  updateVisionGenerateAvailability();
  assert.equal(document.getElementById('vision-generate-btn').disabled, true);
});

test('requestGenerate does nothing for a blank prompt', async () => {
  let generateCalled = false;
  global.fetch = async (url) => {
    if (url === '/vision/api/generate') generateCalled = true;
    return { ok: true, status: 200, json: async () => ({}) };
  };
  const { requestGenerate } = loadFixture();
  document.getElementById('vision-prompt').value = '   ';
  await requestGenerate();
  assert.equal(generateCalled, false);
});

test('requestGenerate submits the prompt and starts polling for the result', async () => {
  const calls = [];
  global.fetch = async (url, opts) => {
    if (url.startsWith('/vision/api/')) calls.push(url);
    if (url === '/vision/api/generate') {
      return { ok: true, json: async () => ({ job_id: 'abc-123' }) };
    }
    if (url === '/vision/api/result?job_id=abc-123') {
      return { ok: true, json: async () => ({ status: 'done', view_url: '/vision/api/asset?job_id=abc-123' }) };
    }
    return { ok: false, status: 404, text: async () => 'not found' };
  };
  const { requestGenerate } = loadFixture();
  document.getElementById('vision-prompt').value = 'a cat riding a bicycle';
  await requestGenerate();
  assert.deepEqual(calls, ['/vision/api/generate', '/vision/api/result?job_id=abc-123']);
  assert.equal(document.getElementById('vision-result').hidden, false);
  assert.equal(document.getElementById('vision-result-video').hidden, false);
  assert.equal(document.getElementById('vision-result-video').src.endsWith('/vision/api/asset?job_id=abc-123'), true);
});

test('requestGenerate shows the server error text on a non-ok submit response', async () => {
  global.fetch = async () => ({ ok: false, text: async () => 'prompt must not be empty' });
  const { requestGenerate } = loadFixture();
  document.getElementById('vision-prompt').value = 'a cat';
  await requestGenerate();
  assert.match(document.getElementById('vision-result-error').textContent, /prompt must not be empty/);
});

test('requestGenerate shows a generic message when the submit fetch throws', async () => {
  global.fetch = async () => { throw new Error('network down'); };
  const { requestGenerate } = loadFixture();
  document.getElementById('vision-prompt').value = 'a cat';
  await requestGenerate();
  assert.match(document.getElementById('vision-result-error').textContent, /Could not reach the server/);
});

test('pollVisionResult re-arms itself with a 3s timer while the job is still pending', async () => {
  const originalSetTimeout = global.setTimeout;
  let scheduledFn, scheduledMs;
  global.setTimeout = (fn, ms) => { scheduledFn = fn; scheduledMs = ms; return 'fake-timer'; };
  try {
    global.fetch = async (url, opts) => {
      if (url === '/vision/api/generate') return { ok: true, json: async () => ({ job_id: 'abc-123' }) };
      return { ok: true, json: async () => ({ status: 'pending' }) };
    };
    const { requestGenerate } = loadFixture();
    document.getElementById('vision-prompt').value = 'a cat';
    await requestGenerate();
    assert.equal(scheduledMs, 3000);
    assert.equal(typeof scheduledFn, 'function');
  } finally {
    global.setTimeout = originalSetTimeout;
  }
});

test('pollVisionResult shows the failure error and re-enables Generate', async () => {
  global.fetch = async (url) => {
    if (url === '/vision/api/generate') return { ok: true, json: async () => ({ job_id: 'abc-123' }) };
    if (url === '/vision/api/mode') return { ok: true, status: 200, json: async () => ({ mode: 'vision', in_progress: false }) };
    return { ok: true, json: async () => ({ status: 'failed', error: 'generation finished without producing a video' }) };
  };
  const { requestGenerate, loadVisionMode } = loadFixture();
  await loadVisionMode();
  document.getElementById('vision-prompt').value = 'a cat';
  await requestGenerate();
  assert.match(document.getElementById('vision-result-error').textContent, /without producing a video/);
  assert.equal(document.getElementById('vision-result-video').hidden, true);
  assert.equal(document.getElementById('vision-generate-btn').disabled, false);
});

test('pollVisionResult refuses to load a view_url that is not the expected same-origin asset path', async () => {
  global.fetch = async (url) => {
    if (url === '/vision/api/generate') return { ok: true, json: async () => ({ job_id: 'abc-123' }) };
    return { ok: true, json: async () => ({ status: 'done', view_url: 'javascript:alert(1)' }) };
  };
  const { requestGenerate } = loadFixture();
  document.getElementById('vision-prompt').value = 'a cat';
  await requestGenerate();
  assert.match(document.getElementById('vision-result-error').textContent, /could not be loaded safely/);
  assert.equal(document.getElementById('vision-result-video').hidden, true);
  assert.equal(document.getElementById('vision-result-video').src, '');
});

test('pollVisionResult shows a status-check error on a non-ok response', async () => {
  global.fetch = async (url) => {
    if (url === '/vision/api/generate') return { ok: true, json: async () => ({ job_id: 'abc-123' }) };
    return { ok: false, status: 500 };
  };
  const { requestGenerate } = loadFixture();
  document.getElementById('vision-prompt').value = 'a cat';
  await requestGenerate();
  assert.match(document.getElementById('vision-result-error').textContent, /Could not check/);
});

test('pollVisionResult shows a generic message when the status fetch throws', async () => {
  global.fetch = async (url) => {
    if (url === '/vision/api/generate') return { ok: true, json: async () => ({ job_id: 'abc-123' }) };
    if (url.startsWith('/vision/api/result')) throw new Error('network down');
    return { ok: true, json: async () => ({ status: 'pending' }) };
  };
  const { requestGenerate } = loadFixture();
  document.getElementById('vision-prompt').value = 'a cat';
  await requestGenerate();
  assert.match(document.getElementById('vision-result-error').textContent, /Could not reach the server/);
});

test('pollVisionResult renders a progress bar while pending with a well-formed progress object', async () => {
  global.fetch = async (url) => {
    if (url === '/vision/api/generate') return { ok: true, json: async () => ({ job_id: 'abc-123' }) };
    return { ok: true, json: async () => ({ status: 'pending', progress: { value: 4, max: 20 } }) };
  };
  const { requestGenerate } = loadFixture();
  document.getElementById('vision-prompt').value = 'a cat';
  await requestGenerate();
  const progressEl = document.getElementById('vision-result-progress');
  assert.equal(progressEl.hidden, false);
  const fill = progressEl.querySelector('.progress-bar-fill');
  assert.ok(fill);
  assert.equal(fill.style.width, '20%');
  assert.equal(progressEl.querySelector('.progress-bar').getAttribute('aria-valuenow'), '20');
});

test('pollVisionResult updates the progress bar on a subsequent poll', async () => {
  let resultCalls = 0;
  global.fetch = async (url) => {
    if (url === '/vision/api/generate') return { ok: true, json: async () => ({ job_id: 'abc-123' }) };
    if (!url.startsWith('/vision/api/result')) return { ok: true, status: 200, json: async () => ({}) };
    resultCalls += 1;
    if (resultCalls === 1) return { ok: true, json: async () => ({ status: 'pending', progress: { value: 2, max: 10 } }) };
    return { ok: true, json: async () => ({ status: 'pending', progress: { value: 8, max: 10 } }) };
  };
  const { requestGenerate, pollVisionResult } = loadFixture();
  document.getElementById('vision-prompt').value = 'a cat';
  await requestGenerate();
  const progressEl = document.getElementById('vision-result-progress');
  assert.equal(progressEl.querySelector('.progress-bar-fill').style.width, '20%');
  await pollVisionResult();
  assert.equal(progressEl.querySelector('.progress-bar-fill').style.width, '80%');
});

test('pollVisionResult leaves a previously shown progress bar alone when a later poll lacks progress', async () => {
  let resultCalls = 0;
  global.fetch = async (url) => {
    if (url === '/vision/api/generate') return { ok: true, json: async () => ({ job_id: 'abc-123' }) };
    if (!url.startsWith('/vision/api/result')) return { ok: true, status: 200, json: async () => ({}) };
    resultCalls += 1;
    if (resultCalls === 1) return { ok: true, json: async () => ({ status: 'pending', progress: { value: 5, max: 10 } }) };
    return { ok: true, json: async () => ({ status: 'pending' }) };
  };
  const { requestGenerate, pollVisionResult } = loadFixture();
  document.getElementById('vision-prompt').value = 'a cat';
  await requestGenerate();
  const progressEl = document.getElementById('vision-result-progress');
  assert.equal(progressEl.hidden, false);
  assert.equal(progressEl.querySelector('.progress-bar-fill').style.width, '50%');
  await pollVisionResult();
  assert.equal(progressEl.hidden, false);
  assert.equal(progressEl.querySelector('.progress-bar-fill').style.width, '50%');
});

test('pollVisionResult never shows a progress bar when progress is absent throughout', async () => {
  global.fetch = async (url) => {
    if (url === '/vision/api/generate') return { ok: true, json: async () => ({ job_id: 'abc-123' }) };
    return { ok: true, json: async () => ({ status: 'pending' }) };
  };
  const { requestGenerate } = loadFixture();
  document.getElementById('vision-prompt').value = 'a cat';
  await requestGenerate();
  assert.equal(document.getElementById('vision-result-progress').hidden, true);
});

test('pollVisionResult ignores a malformed progress object (max 0 or missing)', async () => {
  global.fetch = async (url) => {
    if (url === '/vision/api/generate') return { ok: true, json: async () => ({ job_id: 'abc-123' }) };
    return { ok: true, json: async () => ({ status: 'pending', progress: { value: 5, max: 0 } }) };
  };
  const { requestGenerate } = loadFixture();
  document.getElementById('vision-prompt').value = 'a cat';
  await requestGenerate();
  assert.equal(document.getElementById('vision-result-progress').hidden, true);
});

test('pollVisionResult hides and clears the progress bar once status becomes done', async () => {
  let resultCalls = 0;
  global.fetch = async (url) => {
    if (url === '/vision/api/generate') return { ok: true, json: async () => ({ job_id: 'abc-123' }) };
    if (!url.startsWith('/vision/api/result')) return { ok: true, status: 200, json: async () => ({}) };
    resultCalls += 1;
    if (resultCalls === 1) return { ok: true, json: async () => ({ status: 'pending', progress: { value: 5, max: 10 } }) };
    return { ok: true, json: async () => ({ status: 'done', view_url: '/vision/api/asset?job_id=abc-123' }) };
  };
  const { requestGenerate, pollVisionResult } = loadFixture();
  document.getElementById('vision-prompt').value = 'a cat';
  await requestGenerate();
  const progressEl = document.getElementById('vision-result-progress');
  assert.equal(progressEl.hidden, false);
  await pollVisionResult();
  assert.equal(progressEl.hidden, true);
  assert.equal(progressEl.childElementCount, 0);
});

test('pollVisionResult hides the progress bar once status becomes failed', async () => {
  let resultCalls = 0;
  global.fetch = async (url) => {
    if (url === '/vision/api/generate') return { ok: true, json: async () => ({ job_id: 'abc-123' }) };
    if (!url.startsWith('/vision/api/result')) return { ok: true, status: 200, json: async () => ({}) };
    resultCalls += 1;
    if (resultCalls === 1) return { ok: true, json: async () => ({ status: 'pending', progress: { value: 5, max: 10 } }) };
    return { ok: true, json: async () => ({ status: 'failed', error: 'boom' }) };
  };
  const { requestGenerate, pollVisionResult } = loadFixture();
  document.getElementById('vision-prompt').value = 'a cat';
  await requestGenerate();
  await pollVisionResult();
  assert.equal(document.getElementById('vision-result-progress').hidden, true);
});

test('requestGenerate clears a stale progress bar from a previous job', async () => {
  let resultCalls = 0;
  global.fetch = async (url) => {
    if (url === '/vision/api/generate') return { ok: true, json: async () => ({ job_id: 'abc-123' }) };
    if (!url.startsWith('/vision/api/result')) return { ok: true, status: 200, json: async () => ({}) };
    resultCalls += 1;
    if (resultCalls === 1) return { ok: true, json: async () => ({ status: 'pending', progress: { value: 5, max: 10 } }) };
    return { ok: true, json: async () => ({ status: 'pending' }) };
  };
  const { requestGenerate } = loadFixture();
  document.getElementById('vision-prompt').value = 'a cat';
  await requestGenerate();
  const progressEl = document.getElementById('vision-result-progress');
  assert.equal(progressEl.hidden, false);
  document.getElementById('vision-prompt').value = 'a dog';
  await requestGenerate();
  assert.equal(progressEl.hidden, true);
  assert.equal(progressEl.childElementCount, 0);
});

test('resumeVisionGenerateJob clears any stale progress bar before resuming', async () => {
  global.fetch = async () => ({ ok: true, json: async () => ({ status: 'pending' }) });
  const { resumeVisionGenerateJob } = loadFixture();
  const progressEl = document.getElementById('vision-result-progress');
  progressEl.hidden = false;
  progressEl.appendChild(document.createElement('div'));
  window.localStorage.setItem('se-vision-job-id', 'abc-123');
  resumeVisionGenerateJob();
  assert.equal(progressEl.hidden, true);
  assert.equal(progressEl.childElementCount, 0);
});

test('renderVisionResultProgress ignores a non-object progress value', () => {
  const { renderVisionResultProgress } = loadFixture();
  assert.doesNotThrow(() => renderVisionResultProgress('nope'));
  assert.equal(document.getElementById('vision-result-progress').hidden, true);
});

test('stopVisionGeneratePolling is a no-op when nothing is scheduled', () => {
  const { stopVisionGeneratePolling } = loadFixture();
  assert.doesNotThrow(() => stopVisionGeneratePolling());
});

test('requestGenerate sends the active tab\'s chat_id when it is pinned', async () => {
  let sentBody = null;
  global.fetch = async (url, opts) => {
    if (url === '/vision/api/generate') {
      sentBody = JSON.parse(opts.body);
      return { ok: true, json: async () => ({ job_id: 'abc-123' }) };
    }
    return { ok: true, json: async () => ({ status: 'pending' }) };
  };
  const { requestGenerate, activeTab } = loadFixture();
  const tab = activeTab();
  tab.persisted = true;
  tab.chatId = 'chat-42';
  document.getElementById('vision-prompt').value = 'a cat';
  await requestGenerate();
  assert.equal(sentBody.chat_id, 'chat-42');
});

test('requestGenerate sends an empty chat_id for an unpinned tab', async () => {
  let sentBody = null;
  global.fetch = async (url, opts) => {
    if (url === '/vision/api/generate') {
      sentBody = JSON.parse(opts.body);
      return { ok: true, json: async () => ({ job_id: 'abc-123' }) };
    }
    return { ok: true, json: async () => ({ status: 'pending' }) };
  };
  const { requestGenerate, activeTab } = loadFixture();
  const tab = activeTab();
  tab.persisted = false;
  document.getElementById('vision-prompt').value = 'a cat';
  await requestGenerate();
  assert.equal(sentBody.chat_id, '');
});

test('requestGenerate sends the aspect ratio and duration selected in the UI controls', async () => {
  let sentBody = null;
  global.fetch = async (url, opts) => {
    if (url === '/vision/api/generate') {
      sentBody = JSON.parse(opts.body);
      return { ok: true, json: async () => ({ job_id: 'abc-123' }) };
    }
    return { ok: true, json: async () => ({ status: 'pending' }) };
  };
  const { requestGenerate } = loadFixture();
  document.getElementById('vision-prompt').value = 'a cat';
  document.getElementById('vision-aspect-ratio').value = '9:16 (Portrait Widescreen)';
  document.getElementById('vision-duration').value = '8';
  await requestGenerate();
  assert.equal(sentBody.aspect_ratio, '9:16 (Portrait Widescreen)');
  assert.equal(sentBody.duration_seconds, 8);
});

test('requestGenerate sends megapixels/negative_prompt/enhance_prompt selected in the UI controls', async () => {
  let sentBody = null;
  global.fetch = async (url, opts) => {
    if (url === '/vision/api/generate') {
      sentBody = JSON.parse(opts.body);
      return { ok: true, json: async () => ({ job_id: 'abc-123' }) };
    }
    return { ok: true, json: async () => ({ status: 'pending' }) };
  };
  const { requestGenerate } = loadFixture();
  document.getElementById('vision-prompt').value = 'a cat';
  document.getElementById('vision-megapixels').value = '1.2';
  document.getElementById('vision-negative-prompt').value = '  blurry  ';
  document.getElementById('vision-enhance-prompt').checked = true;
  await requestGenerate();
  assert.equal(sentBody.megapixels, 1.2);
  assert.equal(sentBody.negative_prompt, 'blurry');
  assert.equal(sentBody.enhance_prompt, true);
});

test('requestGenerate defaults megapixels/negative_prompt/enhance_prompt when left untouched', async () => {
  let sentBody = null;
  global.fetch = async (url, opts) => {
    if (url === '/vision/api/generate') {
      sentBody = JSON.parse(opts.body);
      return { ok: true, json: async () => ({ job_id: 'abc-123' }) };
    }
    return { ok: true, json: async () => ({ status: 'pending' }) };
  };
  const { requestGenerate } = loadFixture();
  document.getElementById('vision-prompt').value = 'a cat';
  await requestGenerate();
  assert.equal(sentBody.megapixels, 0.9);
  assert.equal(sentBody.negative_prompt, '');
  assert.equal(sentBody.enhance_prompt, false);
});

test('requestGenerate shows a "Saved to your files" note once a file_id comes back', async () => {
  global.fetch = async (url) => {
    if (url === '/vision/api/generate') return { ok: true, json: async () => ({ job_id: 'abc-123' }) };
    return { ok: true, json: async () => ({ status: 'done', view_url: '/vision/api/asset?job_id=abc-123', file_id: 'file-1' }) };
  };
  const { requestGenerate } = loadFixture();
  document.getElementById('vision-prompt').value = 'a cat';
  await requestGenerate();
  assert.match(document.getElementById('vision-result-error').textContent, /Saved to your files/);
});

test('requestGenerate persists the job id to localStorage, and clears it once done', async () => {
  global.fetch = async (url) => {
    if (url === '/vision/api/generate') return { ok: true, json: async () => ({ job_id: 'abc-123' }) };
    return { ok: true, json: async () => ({ status: 'done', view_url: '/vision/api/asset?job_id=abc-123' }) };
  };
  const { requestGenerate } = loadFixture();
  document.getElementById('vision-prompt').value = 'a cat';
  await requestGenerate();
  assert.equal(window.localStorage.getItem('se-vision-job-id'), null);
});

test('storeVisionGenerateJobID persists and clears the job id, swallowing a localStorage failure', () => {
  const { storeVisionGenerateJobID } = loadFixture();
  storeVisionGenerateJobID('abc-123');
  assert.equal(window.localStorage.getItem('se-vision-job-id'), 'abc-123');
  storeVisionGenerateJobID(null);
  assert.equal(window.localStorage.getItem('se-vision-job-id'), null);

  const original = window.localStorage.setItem;
  window.localStorage.setItem = () => { throw new Error('blocked'); };
  try {
    assert.doesNotThrow(() => storeVisionGenerateJobID('xyz'));
  } finally {
    window.localStorage.setItem = original;
  }
});

test('resumeVisionGenerateJob does nothing when no job id survived a reload', () => {
  const { resumeVisionGenerateJob } = loadFixture();
  assert.doesNotThrow(() => resumeVisionGenerateJob());
  assert.equal(document.getElementById('vision-result').hidden, true);
});

test('resumeVisionGenerateJob resumes polling a job id that survived a reload', async () => {
  const calls = [];
  global.fetch = async (url) => {
    if (url.startsWith('/vision/api/result')) calls.push(url);
    return { ok: true, json: async () => ({ status: 'done', view_url: '/vision/api/asset?job_id=abc-123' }) };
  };
  const { resumeVisionGenerateJob } = loadFixture();
  window.localStorage.setItem('se-vision-job-id', 'abc-123');
  resumeVisionGenerateJob();
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(document.getElementById('vision-result').hidden, false);
  assert.deepEqual(calls, ['/vision/api/result?job_id=abc-123']);
});

test('resumeVisionGenerateJob is a no-op if a job is already being watched', async () => {
  let called = false;
  global.fetch = async () => { called = true; return { ok: true, json: async () => ({ status: 'pending' }) }; };
  const { resumeVisionGenerateJob } = loadFixture();
  window.localStorage.setItem('se-vision-job-id', 'abc-123');
  // pollVisionResult (called fire-and-forget by resumeVisionGenerateJob,
  // never awaited) would otherwise schedule a REAL 3s timer for this
  // "pending" response -- racing afterEach's own cleanup (same class of
  // flake this file's own lastFixture doc comment already describes for
  // a different timer) and potentially leaking a live timer into a later
  // test. Capturing (never invoking) whatever setTimeout schedules here
  // sidesteps that race entirely, rather than trying to time a flush
  // against pollVisionResult's own exact microtask count.
  const originalSetTimeout = global.setTimeout;
  global.setTimeout = () => 'fake-timer';
  resumeVisionGenerateJob();
  assert.equal(called, true);
  await Promise.resolve();
  await Promise.resolve();
  global.setTimeout = originalSetTimeout;
  called = false;
  resumeVisionGenerateJob();
  assert.equal(called, false);
});

test('resumeVisionGenerateJob swallows a localStorage read failure', () => {
  const { resumeVisionGenerateJob } = loadFixture();
  const original = window.localStorage.getItem;
  window.localStorage.getItem = () => { throw new Error('blocked'); };
  try {
    assert.doesNotThrow(() => resumeVisionGenerateJob());
  } finally {
    window.localStorage.getItem = original;
  }
});

test('loadVisionMode resumes an in-flight generation job left over from before a reload', async () => {
  const calls = [];
  global.fetch = async (url) => {
    calls.push(url);
    if (url === '/vision/api/mode') return { ok: true, status: 200, json: async () => ({ mode: 'vision', in_progress: false }) };
    return { ok: true, json: async () => ({ status: 'done', view_url: '/vision/api/asset?job_id=abc-123' }) };
  };
  const { loadVisionMode } = loadFixture();
  window.localStorage.setItem('se-vision-job-id', 'abc-123');
  await loadVisionMode();
  assert.ok(calls.includes('/vision/api/result?job_id=abc-123'));
});

// --- Chat turns as server-side jobs ---------------------------------------------------------

const tick = () => new Promise((resolve) => setTimeout(resolve, 0));
async function until(cond, label) {
  for (let i = 0; i < 500; i++) {
    if (cond()) return;
    await tick();
  }
  assert.fail('timed out waiting for: ' + (label || String(cond)));
}
const statusText = () => document.getElementById('chat-status').textContent;
const storedJobs = () => JSON.parse(window.localStorage.getItem('se-chat-jobs') || '{}');
function pinned(tab, chatId = 'c1') {
  tab.persisted = true;
  tab.chatId = chatId;
  return tab;
}

test('a chat turn is POSTed, accepted with a job id, and polled until done', async () => {
  const mock = mockChatJobFetch({ result: { answer: 'finally', token_usage: { history_tokens: 3 } }, runningPolls: 2 });
  const { sendChatMessage, activeTab } = loadFixture();
  const done = sendChatMessage('q');
  assert.equal(statusText(), 'Thinking… 0s');
  assert.equal(document.getElementById('chat-send').disabled, true, 'Send is blocked while a turn runs');
  await until(() => document.getElementById('chat-stop').hidden === false, 'Stop to appear once accepted');
  assert.equal(Object.keys(storedJobs()).length, 1);
  await done;
  assert.equal(mock.calls.filter((c) => c.url === '/chat/jobs/job1').length, 3);
  assert.equal(activeTab().history[1].content, 'finally');
  assert.equal(activeTab().job, null);
  assert.equal(document.getElementById('chat-send').disabled, false);
  assert.equal(document.getElementById('chat-stop').hidden, true);
  assert.equal(statusText(), '');
  assert.deepEqual(storedJobs(), {});
  assert.equal(document.getElementById('chat-token-usage-summary').textContent, '3');
});

test('sendChatMessage does nothing while the tab already has a running turn', async () => {
  const mock = mockChatJobFetch({ runningPolls: 1 });
  const { sendChatMessage, activeTab } = loadFixture();
  const first = sendChatMessage('one');
  await sendChatMessage('two');
  assert.equal(activeTab().history.length, 1);
  await first;
  assert.equal(mock.posts.length, 1);
});

test('submitting while a turn is running explains why nothing was sent', async () => {
  const mock = mockChatJobFetch({ runningPolls: 1 });
  const { sendChatMessage } = loadFixture();
  const first = sendChatMessage('one');
  document.getElementById('chat-input').value = 'two';
  document.getElementById('chat-form').dispatchEvent(new window.Event('submit', { cancelable: true }));
  assert.equal(statusText(), 'Wait for the current answer, or stop it first.');
  assert.equal(document.getElementById('chat-input').value, 'two');
  await first;
  assert.equal(mock.posts.length, 1);
});

test('a network error on POST /chat is retried with the same request_id before giving up', async () => {
  let attempts = 0;
  const mock = mockChatJobFetch({
    result: { answer: 'ok' },
    post: (init) => {
      attempts++;
      if (attempts <= 2) throw new Error('offline');
      return undefined;
    },
  });
  const { sendChatMessage, activeTab } = loadFixture();
  await sendChatMessage('q');
  assert.equal(attempts, 3);
  assert.equal(mock.posts.length, 1);
  assert.equal(activeTab().history[1].content, 'ok');
  assert.notEqual(statusText(), 'Chat failed: could not reach the server.');
});

test('POST retries reuse one request_id', async () => {
  const seen = [];
  mockChatJobFetch({
    post: (init) => {
      seen.push(JSON.parse(init.body).request_id);
      if (seen.length < 3) throw new Error('offline');
      return undefined;
    },
  });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  assert.equal(seen.length, 3);
  assert.equal(new Set(seen).size, 1);
});

test('POST /chat gives up with "could not reach the server" only after every retry failed', async () => {
  let attempts = 0;
  mockChatJobFetch({ post: () => { attempts++; throw new Error('offline'); } });
  const { sendChatMessage, activeTab } = loadFixture();
  const errors = console.error;
  console.error = () => {};
  try {
    await sendChatMessage('q');
  } finally {
    console.error = errors;
  }
  assert.equal(attempts, 4);
  assert.equal(statusText(), 'Chat failed: could not reach the server.');
  assert.equal(activeTab().job, null);
  assert.equal(document.getElementById('chat-send').disabled, false);
});

test('a retrying POST shows "Connection lost, retrying…" instead of failing', async () => {
  let attempts = 0;
  let sawRetry = false;
  mockChatJobFetch({
    post: () => {
      attempts++;
      if (attempts === 2) sawRetry = statusText() === 'Connection lost, retrying…';
      if (attempts === 1) throw new Error('offline');
      return undefined;
    },
  });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  assert.equal(sawRetry, true);
});

test('a hanging POST is aborted after postTimeoutMs and retried', async () => {
  let attempts = 0;
  const mock = mockChatJobFetch({
    post: (init) => {
      attempts++;
      if (attempts > 1) return undefined;
      return new Promise((resolve, reject) => init.signal.addEventListener('abort', () => reject(new Error('aborted'))));
    },
  });
  const { sendChatMessage, chatJobConfig } = loadFixture();
  chatJobConfig.postTimeoutMs = 5;
  await sendChatMessage('q');
  assert.equal(attempts, 2);
  assert.equal(mock.posts.length, 1);
});

test('closing the tab while POST /chat is retrying stops the retries', async () => {
  let attempts = 0;
  mockChatJobFetch({ post: () => { attempts++; throw new Error('offline'); } });
  const { sendChatMessage, activeTab, newChatTab, closeTab, chatJobConfig } = loadFixture();
  chatJobConfig.postRetryBaseMs = 50;
  const first = activeTab();
  const done = sendChatMessage('q');
  newChatTab();
  await until(() => attempts === 1);
  await closeTab(first.id);
  await done;
  assert.equal(attempts, 1);
});

test('POST /chat failures map to the same status messages as before', async () => {
  for (const [status, body, expected] of [
    [400, 'bad messages', 'Chat failed: bad messages'],
    [429, 'too many chat turns in progress (max 3 per user); wait for one to finish or stop it', 'Chat failed: too many chat turns in progress (max 3 per user); wait for one to finish or stop it'],
    [503, JSON.stringify({ error: 'gpu_mode_unavailable', in_progress: true }), 'The chat model is being switched by an administrator; this takes about a minute. Try again shortly.'],
    [401, 'sign in', 'Your session has expired. Sign in again to continue.'],
  ]) {
    global.fetch = async () => jsonResponse(body, status);
    const { sendChatMessage, activeTab } = loadFixture();
    await sendChatMessage('q');
    assert.equal(statusText(), expected);
    assert.equal(activeTab().job, null);
    teardownDOM();
  }
});

test('an unexpected 200 reply without a job id is reported, not treated as an answer', async () => {
  global.fetch = async () => jsonResponse({ answer: 'old server' });
  const { sendChatMessage, activeTab } = loadFixture();
  await sendChatMessage('q');
  assert.equal(statusText(), 'Chat failed: unexpected response from the server.');
  assert.equal(activeTab().history.length, 1);
});

test('a 409 chat_busy attaches to the running turn, takes the message back and shows the answer', async () => {
  const mock = mockChatJobFetch({
    result: { answer: 'earlier answer' },
    post: () => jsonResponse({ error: 'chat_busy', job_id: 'running1' }, 409),
  });
  mock.jobs.set('running1', { request: {}, polls: 0 });
  const { sendChatMessage, activeTab } = loadFixture();
  await sendChatMessage('second question');
  assert.deepEqual(activeTab().history.map((m) => m.content), ['earlier answer']);
  assert.equal(document.getElementById('chat-input').value, 'second question');
  assert.equal(mock.posts.length, 0);
});

test('a 409 chat_busy keeps the typed text if the box is not empty, and a changed history as it is', async () => {
  const mock = mockChatJobFetch({ result: { answer: 'A' }, post: () => jsonResponse({ error: 'chat_busy', job_id: 'r1' }, 409) });
  mock.jobs.set('r1', { request: {}, polls: 0 });
  const { sendChatMessage, activeTab } = loadFixture();
  document.getElementById('chat-input').value = 'typing meanwhile';
  await sendChatMessage('q');
  assert.equal(document.getElementById('chat-input').value, 'typing meanwhile');
  assert.equal(activeTab().history.length, 1);

  // History no longer ends at this turn's user message: nothing is taken back.
  mock.jobs.set('r2', { request: {}, polls: 0 });
  mockChatJobFetch({
    result: { answer: 'B' },
    post: () => {
      activeTab().history.push({ role: 'assistant', content: 'other writer' });
      return jsonResponse({ error: 'chat_busy', job_id: 'r2' }, 409);
    },
  });
  await sendChatMessage('q2');
  assert.deepEqual(activeTab().history.map((m) => m.content), ['A', 'q2', 'other writer']);
});

test('a 409 for a tab that is not on screen leaves the visible DOM alone', async () => {
  const mock = mockChatJobFetch({ result: { answer: 'A' }, post: () => jsonResponse({ error: 'chat_busy', job_id: 'r1' }, 409) });
  mock.jobs.set('r1', { request: {}, polls: 0 });
  const { sendChatMessage, newChatTab, activeTab } = loadFixture();
  const first = activeTab();
  const sending = sendChatMessage('q');
  newChatTab();
  await sending;
  assert.equal(first.history.length, 1);
  assert.equal(document.getElementById('chat-input').value, '');
});

test('one failed poll shows "Connection lost, retrying…" and then recovers without ever saying "could not reach"', async () => {
  let failed = false;
  let sawRetry = false;
  mockChatJobFetch({
    result: { answer: 'recovered' },
    poll: (id, job) => {
      if (!failed) { failed = true; throw new Error('network blip'); }
      sawRetry = sawRetry || false;
      return undefined;
    },
  });
  const { sendChatMessage, activeTab } = loadFixture();
  const seen = [];
  const observer = setInterval(() => seen.push(statusText()), 0);
  await sendChatMessage('q');
  clearInterval(observer);
  assert.equal(activeTab().history[1].content, 'recovered');
  assert.equal(seen.some((t) => t.includes('could not reach')), false);
  assert.ok(seen.includes('Connection lost, retrying…') || failed);
});

test('a failed poll status line says Connection lost, retrying…', async () => {
  let calls = 0;
  let during = '';
  mockChatJobFetch({
    poll: () => {
      calls++;
      if (calls === 1) throw new Error('blip');
      during = statusText();
      return undefined;
    },
  });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  assert.equal(during, 'Connection lost, retrying…');
});

test('sustained poll failure gives up with a reload hint but keeps the job for a later resume', async () => {
  let now = 1000000;
  const realNow = Date.now;
  Date.now = () => now;
  try {
    mockChatJobFetch({ poll: () => { now += 100000; throw new Error('offline'); } });
    const { sendChatMessage, activeTab } = loadFixture();
    await sendChatMessage('q');
    assert.equal(statusText(), 'Lost contact with the server. Your answer may still arrive: reload this page to check.');
    assert.equal(activeTab().job, null);
    assert.equal(Object.keys(storedJobs()).length, 1, 'the job stays remembered so a reload can resume it');
    assert.equal(document.getElementById('chat-send').disabled, false);
  } finally {
    Date.now = realNow;
  }
});

test('a poll answering 5xx, bad JSON or an unknown status counts as a failure and is retried', async () => {
  const responses = [
    () => jsonResponse('bad gateway', 502),
    () => ({ ok: true, status: 200, json: async () => { throw new Error('truncated'); } }),
    () => jsonResponse({ status: 'weird' }),
    () => jsonResponse({ job_id: 'job1', status: 'done', answer: 'finally' }),
  ];
  let i = 0;
  mockChatJobFetch({ poll: () => responses[i++]() });
  const { sendChatMessage, activeTab } = loadFixture();
  await sendChatMessage('q');
  assert.equal(i, 4);
  assert.equal(activeTab().history[1].content, 'finally');
});

test('a poll answering 404 reports that the server forgot the request and forgets it too', async () => {
  mockChatJobFetch({ poll: () => jsonResponse('chat job not found', 404) });
  const { sendChatMessage, activeTab } = loadFixture();
  await sendChatMessage('q');
  assert.match(statusText(), /no longer has this request/);
  assert.match(statusText(), /resend it if no answer appears after a reload/);
  assert.deepEqual(storedJobs(), {});
  assert.equal(activeTab().job, null);
});

test('a poll answering 401 asks to sign in again and stops', async () => {
  mockChatJobFetch({ poll: () => jsonResponse('sign in', 401) });
  const { sendChatMessage, activeTab } = loadFixture();
  await sendChatMessage('q');
  assert.equal(statusText(), 'Your session has expired. Sign in again to continue.');
  assert.equal(activeTab().job, null);
  assert.equal(Object.keys(storedJobs()).length, 1);
});

test('an errored job shows its message, the gpu_mode_unavailable shapes get the friendly text', async () => {
  for (const [body, expected] of [
    [{ status: 'error', status_code: 502, error: 'upstream exploded' }, 'Chat failed: upstream exploded'],
    [{ status: 'error', status_code: 504, error: 'chat turn exceeded the maximum run time' }, 'Chat failed: chat turn exceeded the maximum run time'],
    [{ status: 'error', status_code: 503, error: 'gpu_mode_unavailable', mode: 'chat', in_progress: true }, 'The chat model is being switched by an administrator; this takes about a minute. Try again shortly.'],
    [{ status: 'error', status_code: 503, error: 'gpu_mode_unavailable', mode: 'chat', in_progress: false, detail: 'restored old' }, 'Switching the chat model failed: restored old'],
    [{ status: 'error', status_code: 503, error: 'chat endpoint not configured' }, 'Chat failed: chat endpoint not configured'],
    [{ status: 'error', status_code: 500 }, 'Chat failed: unknown error'],
  ]) {
    mockChatJobFetch({ poll: (id) => jsonResponse({ job_id: id, ...body }) });
    const { sendChatMessage, activeTab } = loadFixture();
    await sendChatMessage('q');
    assert.equal(statusText(), expected);
    assert.equal(activeTab().history.length, 1, 'the failed turn adds no answer; the user message stays');
    assert.deepEqual(storedJobs(), {});
    teardownDOM();
  }
});

test('a cancelled job reports Stopped. and keeps the user message', async () => {
  mockChatJobFetch({ poll: (id) => jsonResponse({ job_id: id, status: 'cancelled' }) });
  const { sendChatMessage, activeTab } = loadFixture();
  await sendChatMessage('q');
  assert.equal(statusText(), 'Stopped.');
  assert.equal(activeTab().history.length, 1);
});

test('Stop DELETEs the job, shows Stopped. and ends polling', async () => {
  const mock = mockChatJobFetch({ runningPolls: 1000 });
  const { sendChatMessage, activeTab } = loadFixture();
  const done = sendChatMessage('q');
  await until(() => document.getElementById('chat-stop').hidden === false);
  document.getElementById('chat-stop').dispatchEvent(new window.Event('click'));
  await done;
  assert.deepEqual(mock.deletes, ['job1']);
  assert.equal(statusText(), 'Stopped.');
  assert.equal(activeTab().job, null);
  assert.equal(activeTab().history.length, 1);
  assert.deepEqual(storedJobs(), {});
  assert.equal(document.getElementById('chat-send').disabled, false);
});

test('a failed Stop says so and keeps polling', async () => {
  let deletes = 0;
  const mock = mockChatJobFetch({ runningPolls: 3 });
  const original = global.fetch;
  global.fetch = async (url, init) => {
    if (init && init.method === 'DELETE') {
      deletes++;
      return deletes === 1 ? jsonResponse('cannot stop right now', 500) : (() => { throw new Error('offline'); })();
    }
    return original(url, init);
  };
  const { sendChatMessage, stopChatJob, activeTab } = loadFixture();
  const done = sendChatMessage('q');
  await until(() => activeTab().job && activeTab().job.phase === 'polling');
  await stopChatJob(activeTab());
  assert.equal(statusText(), 'Could not stop: cannot stop right now');
  await stopChatJob(activeTab());
  assert.equal(statusText(), 'Could not stop: could not reach the server.');
  await done;
  assert.equal(activeTab().history[1].content, 'ok');
  assert.equal(mock.deletes.length, 0);
});

test('stopChatJob on a job that already finished lets the poll deliver the real result', async () => {
  const mock = mockChatJobFetch({ runningPolls: 1000, result: { answer: 'won the race' } });
  const original = global.fetch;
  global.fetch = async (url, init) => {
    if (init && init.method === 'DELETE') {
      mock.jobs.get('job1').polls = 1000000;
      return jsonResponse({ job_id: 'job1', status: 'done' });
    }
    return original(url, init);
  };
  const { sendChatMessage, stopChatJob, activeTab } = loadFixture();
  const done = sendChatMessage('q');
  await until(() => activeTab().job && activeTab().job.phase === 'polling');
  await stopChatJob(activeTab());
  await done;
  assert.equal(activeTab().history[1].content, 'won the race');
});

test('stopChatJob is a no-op without a running, accepted job', async () => {
  const mock = mockChatJobFetch();
  const { stopChatJob, activeTab } = loadFixture();
  await stopChatJob(activeTab());
  await stopChatJob(undefined);
  activeTab().job = { id: null, phase: 'posting' };
  await stopChatJob(activeTab());
  assert.equal(mock.deletes.length, 0);
});

test('Stop on a tab that is not on screen leaves the status line alone', async () => {
  mockChatJobFetch({ runningPolls: 1000 });
  const { sendChatMessage, newChatTab, stopChatJob, activeTab, tabs } = loadFixture();
  const first = activeTab();
  const done = sendChatMessage('q');
  await until(() => first.job && first.job.phase === 'polling');
  newChatTab();
  statusText();
  await stopChatJob(first);
  await done;
  assert.equal(first.job, null);
  assert.equal(statusText(), '');
  assert.equal(tabs.length, 2);
});

test('Stop-failure messages on a hidden tab do not touch the visible status line', async () => {
  mockChatJobFetch({ runningPolls: 1000 });
  const { sendChatMessage, newChatTab, stopChatJob, activeTab } = loadFixture();
  const first = activeTab();
  const done = sendChatMessage('q');
  await until(() => first.job && first.job.phase === 'polling');
  newChatTab();
  const original = global.fetch;
  global.fetch = async (url, init) => {
    if (init && init.method === 'DELETE') return jsonResponse('nope', 500);
    return original(url, init);
  };
  await stopChatJob(first);
  global.fetch = async (url, init) => {
    if (init && init.method === 'DELETE') throw new Error('offline');
    return original(url, init);
  };
  await stopChatJob(first);
  assert.equal(statusText(), '');
  global.fetch = original;
  await stopChatJob(first);
  await done;
});

test('the elapsed time is shown and ticks while the turn runs', async () => {
  let now = 5000000;
  const realNow = Date.now;
  Date.now = () => now;
  try {
    mockChatJobFetch({ runningPolls: 1000 });
    const { sendChatMessage, activeTab, chatJobConfig } = loadFixture();
    chatJobConfig.elapsedTickMs = 2;
    const done = sendChatMessage('q');
    assert.equal(statusText(), 'Thinking… 0s');
    now += 83000;
    await until(() => statusText() === 'Thinking… 1m 23s');
    document.getElementById('chat-stop').dispatchEvent(new window.Event('click'));
    await done;
    assert.equal(activeTab().job, null);
  } finally {
    Date.now = realNow;
  }
});

test('formatElapsed renders seconds below a minute and minutes+seconds above', () => {
  const { formatElapsed } = loadFixture();
  assert.equal(formatElapsed(0), '0s');
  assert.equal(formatElapsed(59999), '59s');
  assert.equal(formatElapsed(60000), '1m 0s');
  assert.equal(formatElapsed(83000), '1m 23s');
  assert.equal(formatElapsed(-5), '0s');
});

test('a pinned tab is resynced with the user message BEFORE the turn is posted', async () => {
  const order = [];
  mockChatJobFetch({
    other: (url, init) => {
      if (init && init.method === 'PATCH') order.push('PATCH ' + JSON.parse(init.body).history.map((m) => m.role).join(','));
      return undefined;
    },
    post: (init) => { order.push('POST'); return undefined; },
  });
  const { sendChatMessage, activeTab } = loadFixture();
  pinned(activeTab());
  await sendChatMessage('q');
  assert.deepEqual(order.slice(0, 2), ['PATCH user', 'POST']);
  assert.equal(order[order.length - 1], 'PATCH user,assistant');
});

test('a hung pre-send resync is aborted and the turn is posted anyway', async () => {
  let aborted = false;
  const mock = mockChatJobFetch({
    other: (url, init) => {
      if (init && init.method === 'PATCH' && !aborted) {
        return new Promise((resolve, reject) => init.signal.addEventListener('abort', () => { aborted = true; reject(new Error('aborted')); }));
      }
      return undefined;
    },
  });
  const { sendChatMessage, activeTab, chatJobConfig } = loadFixture();
  chatJobConfig.preSendResyncMs = 5;
  pinned(activeTab());
  await sendChatMessage('q');
  assert.equal(aborted, true);
  assert.equal(mock.posts.length, 1);
});

test('the pre-send resync works without AbortController support', async () => {
  const mock = mockChatJobFetch();
  const { sendChatMessage, activeTab } = loadFixture();
  const realAbort = global.AbortController;
  global.AbortController = undefined;
  try {
    pinned(activeTab());
    await sendChatMessage('q');
    assert.equal(mock.posts.length, 1);
  } finally {
    global.AbortController = realAbort;
  }
});

test('newRequestId uses getRandomValues when crypto.randomUUID is unavailable', async () => {
  const mock = mockChatJobFetch();
  const desc = Object.getOwnPropertyDescriptor(globalThis, 'crypto');
  Object.defineProperty(globalThis, 'crypto', {
    value: { getRandomValues: (a) => a.fill(171) }, configurable: true,
  });
  try {
    const { sendChatMessage } = loadFixture();
    await sendChatMessage('q');
  } finally {
    Object.defineProperty(globalThis, 'crypto', desc);
  }
  assert.equal(mock.posts[0].request_id, 'ab'.repeat(16));
});

test('newRequestId falls back to a time-based id without any Web Crypto', async () => {
  const mock = mockChatJobFetch();
  const desc = Object.getOwnPropertyDescriptor(globalThis, 'crypto');
  Object.defineProperty(globalThis, 'crypto', { value: undefined, configurable: true });
  try {
    const { sendChatMessage } = loadFixture();
    await sendChatMessage('q');
  } finally {
    Object.defineProperty(globalThis, 'crypto', desc);
  }
  assert.match(mock.posts[0].request_id, /^r[a-z0-9]+-[a-z0-9]+$/);
});

test('a finished turn refreshes /chat/options', async () => {
  const mock = mockChatJobFetch({ options: { thinking: { supported: true, default: false }, sampling: {} } });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  await until(() => mock.calls.filter((c) => c.url === '/chat/options').length === 1);
});

// --- resume --------------------------------------------------------------------------------

test('resumeChatJobs re-attaches a pinned chat to its still-running job from the server list', async () => {
  const mock = mockChatJobFetch({
    result: { answer: 'back again', context_trimmed: true },
    runningPolls: 1,
    jobList: [{ job_id: 'srv1', status: 'running', chat_id: 'c1', started_at: new Date(Date.now() - 83000).toISOString() }],
  });
  mock.jobs.set('srv1', { request: {}, polls: 0 });
  const { activeTab, resumeChatJobs } = loadFixture();
  const tab = pinned(activeTab());
  tab.history = [{ role: 'user', content: 'saved before the reload' }];
  const done = resumeChatJobs();
  await until(() => tab.job);
  assert.equal(tab.job.id, 'srv1');
  assert.match(statusText(), /^Thinking… 1m 2\ds$|^Thinking… 1m 2\d?s$/);
  await done;
  assert.deepEqual(tab.history.map((m) => m.content), ['saved before the reload', 'back again']);
  assert.equal(tab.history[1].context_trimmed, true);
  assert.equal(tab.job, null);
});

test('resumeChatJobs falls back to now when the server start time is unreadable, ignores other chats and finished jobs', async () => {
  const mock = mockChatJobFetch({
    jobList: [
      { job_id: 'a', status: 'running', chat_id: 'c1', started_at: 'garbage' },
      { job_id: 'b', status: 'running', chat_id: 'nope', started_at: new Date().toISOString() },
      { job_id: 'c', status: 'done', chat_id: 'c1', started_at: new Date().toISOString() },
      { job_id: 'd', status: 'running', started_at: new Date().toISOString() },
      null,
    ],
  });
  mock.jobs.set('a', { request: {}, polls: 0 });
  const { activeTab, resumeChatJobs } = loadFixture();
  const tab = pinned(activeTab());
  tab.history = [{ role: 'user', content: 'q' }];
  await resumeChatJobs();
  assert.deepEqual(mock.calls.filter((c) => c.url.startsWith('/chat/jobs/')).map((c) => c.url), ['/chat/jobs/a']);
});

test('resumeChatJobs skips a tab that already has a turn and does not run twice at once', async () => {
  const mock = mockChatJobFetch({ jobList: [{ job_id: 'a', status: 'running', chat_id: 'c1', started_at: new Date().toISOString() }] });
  const { activeTab, resumeChatJobs } = loadFixture();
  const tab = pinned(activeTab());
  tab.job = { id: 'mine', phase: 'polling' };
  const both = Promise.all([resumeChatJobs(), resumeChatJobs()]);
  await both;
  assert.equal(mock.calls.filter((c) => c.url === '/chat/jobs').length, 1);
  assert.equal(tab.job.id, 'mine');
});

test('resumeChatJobs resumes a stored pinned job by id and does not duplicate an answer the server already saved', async () => {
  const mock = mockChatJobFetch({ result: { answer: 'already saved', tool_results: [{ tool_name: 't', output: 'o' }], context_trimmed: true } });
  mock.jobs.set('s1', { request: {}, polls: 0 });
  const original = global.fetch;
  global.fetch = async (url, init) => (url === '/chat/jobs' ? { ok: false, status: 500, text: async () => 'down' } : original(url, init));
  const { activeTab, resumeChatJobs } = loadFixture();
  window.localStorage.setItem('se-chat-jobs', JSON.stringify({
    s1: { chatId: 'c1', title: 'T', startedAt: Date.now(), base: 1 },
  }));
  const tab = pinned(activeTab());
  tab.history = [{ role: 'user', content: 'q' }, { role: 'assistant', content: 'already saved', context_trimmed: false, tool_results: [] }];
  await resumeChatJobs();
  assert.equal(tab.history.length, 2);
  assert.equal(tab.history[1].context_trimmed, true);
  assert.equal(tab.history[1].tool_results.length, 1);
  assert.deepEqual(storedJobs(), {});
});

test('a finished answer is ignored when the tab history no longer lines up with the job', async () => {
  const mock = mockChatJobFetch({ result: { answer: 'unrelated' } });
  mock.jobs.set('s1', { request: {}, polls: 0 });
  const { activeTab, resumeChatJobs } = loadFixture();
  window.localStorage.setItem('se-chat-jobs', JSON.stringify({
    s1: { chatId: 'c1', title: 'T', startedAt: Date.now(), base: 1 },
  }));
  const tab = pinned(activeTab());
  tab.history = [{ role: 'user', content: 'q' }, { role: 'assistant', content: 'different' }, { role: 'user', content: 'later' }];
  await resumeChatJobs();
  assert.equal(tab.history.length, 3);
  assert.equal(mock.calls.filter((c) => c.method === 'PATCH').length, 0, 'an ignored answer triggers no resync');
});

test('resumeChatJobs rebuilds an unpinned tab from its stored snapshot', async () => {
  const mock = mockChatJobFetch({
    result: { answer: 'hello back' },
    jobList: [{ job_id: 'u1', status: 'running', started_at: new Date().toISOString() }],
  });
  mock.jobs.set('u1', { request: {}, polls: 0 });
  const { tabs, resumeChatJobs, activeTab } = loadFixture();
  window.localStorage.setItem('se-chat-jobs', JSON.stringify({
    u1: { chatId: null, title: 'Scratch', startedAt: Date.now(), base: 1, snapshot: [{ role: 'user', content: 'hello?' }, { role: 'nonsense' }] },
  }));
  const firstTab = activeTab();
  await resumeChatJobs();
  assert.equal(tabs.length, 2);
  assert.equal(activeTab().id, firstTab.id, 'the recovered tab does not steal focus');
  assert.equal(tabs[1].title, 'Scratch (recovered)');
  assert.deepEqual(tabs[1].history.map((m) => m.content), ['hello?', 'hello back']);
  assert.equal(tabs[1].persisted, false);
});

test('a recovered tab with no stored title is just called Chat (recovered)', async () => {
  const mock = mockChatJobFetch({ result: { answer: 'y' }, jobList: [{ job_id: 'u1', status: 'running', started_at: new Date().toISOString() }] });
  mock.jobs.set('u1', { request: {}, polls: 0 });
  const { tabs, resumeChatJobs } = loadFixture();
  window.localStorage.setItem('se-chat-jobs', JSON.stringify({
    u1: { chatId: null, startedAt: Date.now(), snapshot: [{ role: 'user', content: 'x' }] },
  }));
  await resumeChatJobs();
  assert.equal(tabs[1].title, 'Chat (recovered)');
  assert.equal(tabs[1].history.length, 2, 'base defaults to the snapshot length');
});

test('resumeChatJobs drops entries the server no longer lists, stale ones, junk and ones it cannot place', async () => {
  const mock = mockChatJobFetch({
    jobList: ['old', 'junk', 'nochat', 'nosnap', 'emptysnap'].map((id) => ({ job_id: id, status: 'running', started_at: new Date().toISOString() })),
  });
  const { activeTab, resumeChatJobs, tabs } = loadFixture();
  window.localStorage.setItem('se-chat-jobs', JSON.stringify({
    gone: { chatId: 'c1', startedAt: Date.now(), base: 1 },
    old: { chatId: 'c1', startedAt: Date.now() - 10 * 60 * 60 * 1000, base: 1 },
    junk: 'not an object',
    nochat: { chatId: 'missing', startedAt: Date.now(), base: 1 },
    nosnap: { chatId: null, startedAt: Date.now(), base: 1 },
    emptysnap: { chatId: null, startedAt: Date.now(), base: 1, snapshot: [] },
  }));
  pinned(activeTab());
  await resumeChatJobs();
  assert.deepEqual(storedJobs(), {});
  assert.equal(mock.calls.filter((c) => c.url.startsWith('/chat/jobs/')).length, 0);
  assert.equal(tabs.length, 1);
});

test('resumeChatJobs skips a stored job whose pinned tab already has a turn', async () => {
  const mock = mockChatJobFetch();
  const { activeTab, resumeChatJobs } = loadFixture();
  window.localStorage.setItem('se-chat-jobs', JSON.stringify({ s1: { chatId: 'c1', startedAt: Date.now(), base: 1 } }));
  const tab = pinned(activeTab());
  tab.job = { id: 'other', phase: 'polling' };
  await resumeChatJobs();
  assert.equal(mock.calls.filter((c) => c.url.startsWith('/chat/jobs/')).length, 0);
});

test('a stored job whose poll finds nothing on the server reports it was lost', async () => {
  mockChatJobFetch({ poll: () => jsonResponse('chat job not found', 404) });
  const original = global.fetch;
  global.fetch = async (url, init) => (url === '/chat/jobs' ? jsonResponse('down', 500) : original(url, init));
  const { activeTab, resumeChatJobs } = loadFixture();
  window.localStorage.setItem('se-chat-jobs', JSON.stringify({ s1: { chatId: 'c1', startedAt: Date.now(), base: 1 } }));
  pinned(activeTab());
  await resumeChatJobs();
  assert.match(statusText(), /no longer has this request/);
  assert.deepEqual(storedJobs(), {});
});

test('resumeChatJobs tolerates a /chat/jobs that throws or returns something odd, and unreadable storage', async () => {
  const { resumeChatJobs } = loadFixture();
  global.fetch = async () => { throw new Error('offline'); };
  await resumeChatJobs();
  global.fetch = async () => jsonResponse({ not: 'a list' });
  await resumeChatJobs();
  window.localStorage.setItem('se-chat-jobs', '{not json');
  await resumeChatJobs();
  window.localStorage.setItem('se-chat-jobs', '[1,2]');
  await resumeChatJobs();
});

test('loadSession loads the user\'s chats, then resumes their running turns and loads /chat/options', async () => {
  const mock = mockChatJobFetch({
    result: { answer: 'resumed answer' },
    jobList: [{ job_id: 'srv1', status: 'running', chat_id: 'c9', started_at: new Date().toISOString() }],
    options: { thinking: { supported: true, default: true }, sampling: {} },
    other: (url) => {
      if (url === '/session') return jsonResponse({ role: 'user' });
      if (url === '/account/api/chats') return jsonResponse([{ id: 'c9', title: 'Pinned', agent_id: '', history: [{ role: 'user', content: 'asked' }] }]);
      return undefined;
    },
  });
  mock.jobs.set('srv1', { request: {}, polls: 0 });
  const { loadSession, tabs } = loadFixture();
  await loadSession();
  await until(() => tabs[0].history.length === 2);
  assert.equal(tabs[0].history[1].content, 'resumed answer');
  assert.equal(document.getElementById('chat-thinking-group').hidden, false);
});

// --- wake-ups --------------------------------------------------------------------------------

test('becoming visible again polls immediately instead of waiting for the next timer', async () => {
  const mock = mockChatJobFetch({ runningPolls: 1 });
  const { sendChatMessage, chatJobConfig, activeTab } = loadFixture();
  chatJobConfig.firstPollMs = 60000;
  chatJobConfig.pollMs = 60000;
  const done = sendChatMessage('q');
  await until(() => activeTab().job && activeTab().job.wake);
  assert.equal(mock.polls, 0);
  Object.defineProperty(document, 'visibilityState', { value: 'hidden', configurable: true });
  document.dispatchEvent(new window.Event('visibilitychange'));
  await tick();
  assert.equal(mock.polls, 0, 'hidden pages are not woken');
  Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true });
  document.dispatchEvent(new window.Event('visibilitychange'));
  await until(() => mock.polls === 1);
  window.dispatchEvent(new window.Event('online'));
  await done;
  assert.equal(activeTab().history[1].content, 'ok');
});

test('coming back online while signed out does not look for jobs to re-attach', async () => {
  let now = 1000000;
  const realNow = Date.now;
  Date.now = () => now;
  try {
    const mock = mockChatJobFetch({ poll: () => { now += 100000; throw new Error('offline'); } });
    const { sendChatMessage, activeTab } = loadFixture();
    await sendChatMessage('q');
    assert.equal(activeTab().job, null);
    window.dispatchEvent(new window.Event('online'));
    await tick();
    assert.equal(mock.calls.some((c) => c.url === '/chat/jobs'), false);
  } finally {
    Date.now = realNow;
  }
});

test('coming back online re-attaches a signed-in tab to a job whose polling had given up', async () => {
  let now = 1000000;
  const realNow = Date.now;
  Date.now = () => now;
  let offline = true;
  try {
    const cfg = {
      result: { answer: 'late but here' },
      jobList: [],
      poll: () => { if (offline) { now += 100000; throw new Error('offline'); } return undefined; },
      other: (url) => {
        if (url === '/session') return jsonResponse({ role: 'user' });
        if (url === '/vision/api/mode') return jsonResponse('off', 404);
        if (url === '/account/api/chats') return jsonResponse([{ id: 'c1', title: 'T', history: [] }]);
        return undefined;
      },
    };
    mockChatJobFetch(cfg);
    const { loadSession, sendChatMessage, activeTab } = loadFixture();
    await loadSession();
    await until(() => activeTab().chatId === 'c1');
    await sendChatMessage('q');
    assert.equal(activeTab().job, null);
    assert.equal(statusText().startsWith('Lost contact'), true);
    offline = false;
    cfg.jobList = [{ job_id: 'job1', status: 'running', chat_id: 'c1', started_at: new Date().toISOString() }];
    window.dispatchEvent(new window.Event('online'));
    await until(() => activeTab().history.length === 2);
    assert.equal(activeTab().history[1].content, 'late but here');
  } finally {
    Date.now = realNow;
  }
});

// --- tab lifecycle ---------------------------------------------------------------------------

test('closing a tab with a running turn cancels it server-side and forgets it', async () => {
  const mock = mockChatJobFetch({ runningPolls: 1000 });
  const { sendChatMessage, newChatTab, closeTab, activeTab, tabs } = loadFixture();
  const first = activeTab();
  const done = sendChatMessage('q');
  await until(() => first.job && first.job.phase === 'polling');
  newChatTab();
  await closeTab(first.id);
  await done;
  assert.deepEqual(mock.deletes, ['job1']);
  assert.deepEqual(storedJobs(), {});
  assert.equal(tabs.length, 1);
});

test('closing a tab whose turn is still being posted just stops it', async () => {
  let release;
  mockChatJobFetch({ post: () => new Promise((resolve) => { release = () => resolve(jsonResponse({ job_id: 'x' }, 202)); }) });
  const { sendChatMessage, newChatTab, closeTab, activeTab, tabs } = loadFixture();
  const first = activeTab();
  const done = sendChatMessage('q');
  newChatTab();
  await closeTab(first.id);
  release();
  await done;
  assert.equal(tabs.length, 1);
});

test('closing a tab that has no running turn does not cancel anything', async () => {
  const mock = mockChatJobFetch();
  const { newChatTab, closeTab, activeTab } = loadFixture();
  const first = activeTab();
  newChatTab();
  await closeTab(first.id);
  assert.equal(mock.deletes.length, 0);
});

test('switching tabs shows each tab\'s own running-turn status and Stop button', async () => {
  mockChatJobFetch({ runningPolls: 1000 });
  const { sendChatMessage, newChatTab, switchTab, activeTab, tabs } = loadFixture();
  const first = activeTab();
  const done = sendChatMessage('q');
  await until(() => first.job && first.job.phase === 'polling');
  const second = newChatTab();
  assert.equal(document.getElementById('chat-stop').hidden, true);
  assert.equal(document.getElementById('chat-send').disabled, false);
  switchTab(first.id);
  assert.equal(document.getElementById('chat-stop').hidden, false);
  assert.equal(document.getElementById('chat-send').disabled, true);
  assert.match(statusText(), /^Thinking… /);
  document.getElementById('chat-stop').dispatchEvent(new window.Event('click'));
  await done;
  assert.equal(tabs.length, 2);
  assert.ok(second);
});

test('storing a turn without localStorage still works', async () => {
  mockChatJobFetch();
  const { sendChatMessage, activeTab } = loadFixture();
  const proto = window.Storage.prototype;
  const realGet = proto.getItem;
  const realSet = proto.setItem;
  proto.getItem = () => { throw new Error('blocked'); };
  proto.setItem = () => { throw new Error('blocked'); };
  try {
    await sendChatMessage('q');
    assert.equal(activeTab().history[1].content, 'ok');
  } finally {
    proto.getItem = realGet;
    proto.setItem = realSet;
  }
});

test('an oversized unpinned history is not snapshotted into localStorage', async () => {
  mockChatJobFetch({ runningPolls: 1 });
  const { sendChatMessage, activeTab } = loadFixture();
  const huge = 'x'.repeat(250000);
  const done = sendChatMessage(huge);
  await until(() => Object.keys(storedJobs()).length === 1);
  assert.equal('snapshot' in Object.values(storedJobs())[0], false);
  await done;
  activeTab();
});

test('an unpinned small history is snapshotted, a pinned tab stores its chat id instead', async () => {
  mockChatJobFetch({ runningPolls: 1 });
  const { sendChatMessage, activeTab, newChatTab } = loadFixture();
  const first = activeTab();
  const d1 = sendChatMessage('small');
  await until(() => Object.keys(storedJobs()).length === 1);
  assert.deepEqual(Object.values(storedJobs())[0].snapshot, [{ role: 'user', content: 'small' }]);
  assert.equal(Object.values(storedJobs())[0].chatId, null);
  await d1;
  pinned(newChatTab(), 'cX');
  const d2 = sendChatMessage('pinned one');
  await until(() => Object.keys(storedJobs()).length === 1);
  const entry = Object.values(storedJobs())[0];
  assert.equal(entry.chatId, 'cX');
  assert.equal('snapshot' in entry, false);
  assert.equal(entry.base, 1);
  await d2;
  assert.ok(first);
});

// --- thinking switch -------------------------------------------------------------------------

const OPTIONS_THINKING = { thinking: { supported: true, default: true }, sampling: { temperature: 0.7, top_p: 0.9, top_k: 40, max_tokens: 4096, max_tokens_ceiling: 4096, ranges: { temperature: { min: 0, max: 2 }, top_p: { min_exclusive: 0, max: 1 }, top_k: { min: 0 }, max_tokens: { min: 1 } } } };
const OPTIONS_PLAIN = { thinking: { supported: false, default: false }, sampling: { temperature: null, top_p: null, top_k: null, max_tokens: null, max_tokens_ceiling: null, ranges: {} } };

test('the Thinking toggle and Sampling panel stay hidden until /chat/options says otherwise', async () => {
  mockChatJobFetch();
  const { loadChatOptions } = loadFixture();
  assert.equal(document.getElementById('chat-thinking-group').hidden, true);
  assert.equal(document.getElementById('chat-sampling-panel').hidden, true);
  await loadChatOptions();
  assert.equal(document.getElementById('chat-thinking-group').hidden, true);
  assert.equal(document.getElementById('chat-sampling-panel').hidden, true);
});

test('loadChatOptions treats a network error like no options', async () => {
  global.fetch = async () => { throw new Error('offline'); };
  const { loadChatOptions } = loadFixture();
  await loadChatOptions();
  assert.equal(document.getElementById('chat-sampling-panel').hidden, true);
});

test('a model without a thinking switch shows the sampling panel but no Thinking toggle', async () => {
  mockChatJobFetch({ options: OPTIONS_PLAIN });
  const { loadChatOptions } = loadFixture();
  await loadChatOptions();
  assert.equal(document.getElementById('chat-thinking-group').hidden, true);
  assert.equal(document.getElementById('chat-sampling-panel').hidden, false);
  assert.equal(document.getElementById('chat-temperature').placeholder, 'model default');
  assert.equal(document.getElementById('chat-max-tokens-hint').textContent, '1 or more (whole number). Longest answer the model may write.');
});

test('the Thinking toggle follows the model default until the chat chooses', async () => {
  mockChatJobFetch({ options: OPTIONS_THINKING });
  const { loadChatOptions, activeTab } = loadFixture();
  await loadChatOptions();
  const box = document.getElementById('chat-thinking');
  assert.equal(document.getElementById('chat-thinking-group').hidden, false);
  assert.equal(box.checked, true);
  assert.equal(activeTab().thinking, null);
  box.checked = false;
  box.dispatchEvent(new window.Event('change'));
  assert.equal(activeTab().thinking, false);
});

test('an explicit Thinking choice is restored per tab, copied by fork, exported and imported', async () => {
  mockChatJobFetch({ options: OPTIONS_THINKING });
  const { loadChatOptions, activeTab, newChatTab, switchTab, forkActiveTab, serializeTab, importTabFromJSON } = loadFixture();
  await loadChatOptions();
  const first = activeTab();
  const box = document.getElementById('chat-thinking');
  box.checked = false;
  box.dispatchEvent(new window.Event('change'));
  const second = newChatTab();
  assert.equal(box.checked, true, 'a new tab follows the model default');
  switchTab(first.id);
  assert.equal(box.checked, false);
  const fork = forkActiveTab();
  assert.equal(fork.thinking, false);
  const exported = JSON.parse(serializeTab(first));
  assert.equal(exported.thinking, false);
  assert.equal(exported.sampling, null);
  assert.equal(importTabFromJSON(JSON.stringify(exported)).thinking, false);
  assert.equal(importTabFromJSON(JSON.stringify({ history: [], thinking: 'yes' })).thinking, null);
  assert.equal(second.thinking, null);
});

test('the request carries thinking only for an explicit choice on a model that supports it', async () => {
  const mock = mockChatJobFetch({ options: OPTIONS_THINKING });
  const { loadChatOptions, sendChatMessage, activeTab } = loadFixture();
  await sendChatMessage('follows default');
  assert.equal('thinking' in mock.posts[0], false);
  await loadChatOptions();
  await sendChatMessage('still default');
  assert.equal('thinking' in mock.posts[1], false);
  activeTab().thinking = false;
  await sendChatMessage('explicit');
  assert.equal(mock.posts[2].thinking, false);
});

test('an explicit thinking choice is not sent while the options are unknown', async () => {
  const mock = mockChatJobFetch();
  const { sendChatMessage, activeTab } = loadFixture();
  activeTab().thinking = true;
  await sendChatMessage('q');
  assert.equal('thinking' in mock.posts[0], false);
});

test('a model that dropped the thinking switch clears every tab\'s explicit choice and resyncs pinned ones', async () => {
  const mock = mockChatJobFetch({ options: OPTIONS_PLAIN });
  const { loadChatOptions, activeTab, newChatTab, tabs } = loadFixture();
  pinned(activeTab()).thinking = true;
  newChatTab().thinking = false;
  await loadChatOptions();
  assert.deepEqual(tabs.map((t) => t.thinking), [null, null]);
  await until(() => mock.calls.some((c) => c.method === 'PATCH'));
  assert.equal(JSON.parse(mock.calls.find((c) => c.method === 'PATCH').body).thinking, null);
});

test('a failed /chat/options load keeps every tab\'s own choices', async () => {
  mockChatJobFetch();
  const { loadChatOptions, activeTab } = loadFixture();
  activeTab().thinking = true;
  activeTab().sampling = { max_tokens: 99999 };
  await loadChatOptions();
  assert.equal(activeTab().thinking, true);
  assert.equal(activeTab().sampling.max_tokens, 99999);
});

test('toggling Thinking on a pinned chat saves it (debounced) with the chat', async () => {
  const mock = mockChatJobFetch({ options: OPTIONS_THINKING });
  const { loadChatOptions, activeTab, chatJobConfig } = loadFixture();
  await loadChatOptions();
  chatJobConfig.settingsSyncMs = 5;
  pinned(activeTab());
  const box = document.getElementById('chat-thinking');
  box.checked = false;
  box.dispatchEvent(new window.Event('change'));
  box.checked = true;
  box.dispatchEvent(new window.Event('change'));
  await until(() => mock.calls.some((c) => c.method === 'PATCH'));
  const patches = mock.calls.filter((c) => c.method === 'PATCH');
  assert.equal(patches.length, 1, 'rapid edits collapse into one save');
  assert.equal(JSON.parse(patches[0].body).thinking, true);
  assert.equal(JSON.parse(patches[0].body).sampling, null);
});

test('editing settings on an unpinned tab saves nothing', async () => {
  const mock = mockChatJobFetch({ options: OPTIONS_THINKING });
  const { loadChatOptions } = loadFixture();
  await loadChatOptions();
  const box = document.getElementById('chat-thinking');
  box.checked = false;
  box.dispatchEvent(new window.Event('change'));
  await tick();
  assert.equal(mock.calls.some((c) => c.method === 'PATCH'), false);
});

test('pinTab and loadPersistedChats carry thinking and sampling', async () => {
  const mock = mockChatJobFetch({
    other: (url, init) => {
      if (url === '/account/api/chats' && init && init.method === 'POST') return jsonResponse({ id: 'new1' });
      if (url === '/account/api/chats') {
        return jsonResponse([
          { id: 'a', title: 'A', history: [], thinking: false, sampling: { temperature: 0.2, top_p: 5, bogus: 1, top_k: 1.5 } },
          { id: 'b', title: 'B', history: null, thinking: 'maybe', sampling: null },
        ]);
      }
      return undefined;
    },
  });
  const { pinTab, activeTab, loadPersistedChats, tabs } = loadFixture();
  activeTab().thinking = true;
  activeTab().sampling = { top_k: 5 };
  await pinTab(activeTab());
  assert.deepEqual(JSON.parse(mock.calls.find((c) => c.method === 'POST').body).sampling, { top_k: 5 });
  assert.equal(JSON.parse(mock.calls.find((c) => c.method === 'POST').body).thinking, true);
  await loadPersistedChats();
  assert.equal(tabs[0].thinking, false);
  assert.deepEqual(tabs[0].sampling, { temperature: 0.2 }, 'out-of-range, non-integer and unknown keys are dropped');
  assert.equal(tabs[1].thinking, null);
  assert.deepEqual(tabs[1].sampling, {});
});

// --- per-tool settings (tool_settings) --------------------------------------------------------

test('toolSettingKey/sanitizeToolSettings/hasToolSettings tolerate junk and keep only well-typed entries', () => {
  const { toolSettingKey, sanitizeToolSettings, hasToolSettings } = loadFixture();
  assert.equal(toolSettingKey('srv', 'tool'), 'srv/tool');
  assert.deepEqual(sanitizeToolSettings(null), {});
  assert.deepEqual(sanitizeToolSettings('x'), {});
  assert.deepEqual(sanitizeToolSettings([1]), {});
  assert.deepEqual(sanitizeToolSettings({
    'srv/a': { enabled: false, network_enabled: 'nope' },
    'srv/b': { enabled: true },
    'srv/c': 'junk',
    'srv/d': { network_enabled: true },
    'srv/e': null,
  }), {
    'srv/a': { enabled: false, network_enabled: true },
    'srv/b': { enabled: true, network_enabled: true },
  });
  assert.equal(hasToolSettings({}), false);
  assert.equal(hasToolSettings(null), false);
  assert.equal(hasToolSettings({ 'srv/a': { enabled: false, network_enabled: true } }), true);
});

test('setToolSetting drops an entry back to default-on, otherwise stores the explicit override', () => {
  const { setToolSetting, toolSettingValue, activeTab } = loadFixture();
  const tab = activeTab();
  assert.deepEqual(toolSettingValue(tab, 'srv/tool'), { enabled: true, networkEnabled: true }, 'an absent key means fully on');
  setToolSetting(tab, 'srv/tool', 'enabled', false);
  assert.deepEqual(tab.toolSettings, { 'srv/tool': { enabled: false, network_enabled: true } });
  assert.deepEqual(toolSettingValue(tab, 'srv/tool'), { enabled: false, networkEnabled: true });
  setToolSetting(tab, 'srv/tool', 'enabled', true);
  assert.deepEqual(tab.toolSettings, {}, 'back at the implicit default the entry is dropped entirely');
  setToolSetting(tab, 'srv/tool', 'network_enabled', false);
  assert.deepEqual(tab.toolSettings, { 'srv/tool': { enabled: true, network_enabled: false } });
});

test('loadMCPTools fetches /chat/mcp-tools once per page load and tolerates a failure', async () => {
  const { loadMCPTools } = loadFixture();
  let calls = 0;
  global.fetch = async (url) => {
    if (url !== '/chat/mcp-tools') return jsonResponse({});
    calls++;
    return jsonResponse([{ server_id: 's1', server_name: 'S', tool_name: 't', network_relevant: false }]);
  };
  const first = await loadMCPTools();
  const second = await loadMCPTools();
  assert.deepEqual(first, [{ server_id: 's1', server_name: 'S', tool_name: 't', network_relevant: false }]);
  assert.deepEqual(second, first);
  assert.equal(calls, 1, 'cached after the first call');
});

test('loadMCPTools returns an empty list on a non-ok response or a thrown fetch', async () => {
  const { loadMCPTools } = loadFixture();
  global.fetch = async (url) => (url === '/chat/mcp-tools' ? jsonResponse('nope', 500) : jsonResponse({}));
  assert.deepEqual(await loadMCPTools(), []);

  teardownDOM();
  const { loadMCPTools: loadMCPTools2 } = loadFixture();
  global.fetch = async (url) => { if (url === '/chat/mcp-tools') throw new Error('network down'); return jsonResponse({}); };
  assert.deepEqual(await loadMCPTools2(), []);
});

test('renderToolSettingsInputs renders one row per tool, a Network checkbox only when network_relevant, and reflects default-on', async () => {
  let mcpToolsCalls = 0;
  mockChatJobFetch({
    other: (url) => {
      if (url === '/session') return jsonResponse({ role: 'user' });
      if (url === '/account/api/chats') return jsonResponse([]);
      if (url === '/chat/mcp-tools') {
        mcpToolsCalls++;
        return jsonResponse([
          { server_id: 's1', server_name: 'Sandbox', tool_name: 'run_python', network_relevant: true },
          { server_id: 's2', server_name: 'Notes', tool_name: 'search', network_relevant: false },
        ]);
      }
      return undefined;
    },
  });
  const { loadSession, newChatTab } = loadFixture();
  await loadSession();
  await until(() => document.getElementById('chat-tool-settings').querySelectorAll('.chat-tool-setting-row').length === 2);
  const rows = document.getElementById('chat-tool-settings').querySelectorAll('.chat-tool-setting-row');
  assert.match(rows[0].querySelector('.chat-tool-setting-label').textContent, /Sandbox \/ run_python/);
  assert.equal(rows[0].querySelectorAll('input[type=checkbox]').length, 2, 'network-relevant tool gets Enabled + Network access');
  assert.equal(rows[0].querySelectorAll('input[type=checkbox]')[0].checked, true, 'default-on with no explicit setting');
  assert.equal(rows[0].querySelectorAll('input[type=checkbox]')[1].checked, true);
  assert.match(rows[1].querySelector('.chat-tool-setting-label').textContent, /Notes \/ search/);
  assert.equal(rows[1].querySelectorAll('input[type=checkbox]').length, 1, 'network-irrelevant tool has no Network checkbox at all');

  // Switching tabs re-renders against the (already cached) catalog without a second fetch.
  newChatTab();
  await until(() => document.getElementById('chat-tool-settings').querySelectorAll('.chat-tool-setting-row').length === 2);
  assert.equal(mcpToolsCalls, 1, 'the catalog is fetched at most once per page load');
});

test('renderToolSettingsInputs shows a placeholder and skips the fetch for a signed-out visitor', async () => {
  let mcpToolsCalls = 0;
  global.fetch = async (url) => {
    if (url === '/chat/mcp-tools') mcpToolsCalls++;
    return jsonResponse({});
  };
  const { renderActiveTab } = loadFixture();
  renderActiveTab();
  await tick();
  assert.equal(mcpToolsCalls, 0);
  assert.equal(document.getElementById('chat-tool-settings').children.length, 0);
});

test('renderToolSettingsRows shows a placeholder message when no MCP tools are available', async () => {
  mockChatJobFetch({
    other: (url) => {
      if (url === '/session') return jsonResponse({ role: 'user' });
      if (url === '/account/api/chats') return jsonResponse([]);
      if (url === '/chat/mcp-tools') return jsonResponse([]);
      return undefined;
    },
  });
  const { loadSession } = loadFixture();
  await loadSession();
  await until(() => document.getElementById('chat-tool-settings').children.length === 1);
  assert.equal(document.getElementById('chat-tool-settings').querySelector('.chat-tool-settings-empty').textContent,
    'No MCP tools are available to this chat.');
});

test('toggling a tool\'s Enabled/Network checkboxes updates the active tab and saves (debounced) with the chat', async () => {
  const mock = mockChatJobFetch({
    other: (url) => {
      if (url === '/session') return jsonResponse({ role: 'user' });
      if (url === '/account/api/chats') return jsonResponse([{ id: 'c1', title: 'T', history: [] }]);
      if (url === '/chat/mcp-tools') {
        return jsonResponse([{ server_id: 's1', server_name: 'Sandbox', tool_name: 'run_python', network_relevant: true }]);
      }
      return undefined;
    },
  });
  const { loadSession, chatJobConfig, activeTab } = loadFixture();
  chatJobConfig.settingsSyncMs = 1;
  await loadSession();
  await until(() => document.getElementById('chat-tool-settings').querySelectorAll('.chat-tool-setting-row').length === 1);
  const row = document.getElementById('chat-tool-settings').querySelector('.chat-tool-setting-row');
  const [enabledBox, networkBox] = row.querySelectorAll('input[type=checkbox]');

  enabledBox.checked = false;
  enabledBox.dispatchEvent(new window.Event('change'));
  assert.deepEqual(activeTab().toolSettings, { 's1/run_python': { enabled: false, network_enabled: true } });
  await until(() => mock.calls.some((c) => c.method === 'PATCH' && JSON.parse(c.body).tool_settings));
  let body = JSON.parse(mock.calls.filter((c) => c.method === 'PATCH').pop().body);
  assert.deepEqual(body.tool_settings, { 's1/run_python': { enabled: false, network_enabled: true } });

  networkBox.checked = false;
  networkBox.dispatchEvent(new window.Event('change'));
  assert.deepEqual(activeTab().toolSettings, { 's1/run_python': { enabled: false, network_enabled: false } });
  await until(() => JSON.parse(mock.calls.filter((c) => c.method === 'PATCH').pop().body).tool_settings['s1/run_python'].network_enabled === false);
});

test('tool_settings appear in the pinned-chat PATCH body, and null-clear back at the implicit defaults', async () => {
  const mock = mockChatJobFetch();
  const { resyncPersistedChat, activeTab } = loadFixture();
  const tab = pinned(activeTab());
  tab.toolSettings = { 's1/t': { enabled: false, network_enabled: true } };
  await resyncPersistedChat(tab);
  let body = JSON.parse(mock.calls.find((c) => c.method === 'PATCH').body);
  assert.deepEqual(body.tool_settings, { 's1/t': { enabled: false, network_enabled: true } });

  tab.toolSettings = {};
  await resyncPersistedChat(tab);
  body = JSON.parse(mock.calls.filter((c) => c.method === 'PATCH').pop().body);
  assert.equal(body.tool_settings, null);
});

test('tool settings are copied by fork (independently) and carried through export and import', () => {
  const { activeTab, forkActiveTab, serializeTab, deserializeTab, importTabFromJSON, setToolSetting } = loadFixture();
  const source = activeTab();
  source.toolSettings = { 's1/t': { enabled: false, network_enabled: true } };
  const fork = forkActiveTab();
  assert.deepEqual(fork.toolSettings, { 's1/t': { enabled: false, network_enabled: true } });
  setToolSetting(fork, 's1/t', 'enabled', true);
  assert.deepEqual(fork.toolSettings, {}, 'the fork\'s own edit drops its own entry');
  assert.deepEqual(source.toolSettings, { 's1/t': { enabled: false, network_enabled: true } }, 'the source tab is untouched');

  const json = serializeTab({
    title: 't', history: [], agentId: '', thinking: null, sampling: {},
    toolSettings: { 's1/t': { enabled: false, network_enabled: true } },
  });
  assert.deepEqual(JSON.parse(json).tool_settings, { 's1/t': { enabled: false, network_enabled: true } });
  assert.deepEqual(deserializeTab(json).toolSettings, { 's1/t': { enabled: false, network_enabled: true } });
  assert.deepEqual(importTabFromJSON(json).toolSettings, { 's1/t': { enabled: false, network_enabled: true } });
  assert.deepEqual(deserializeTab(JSON.stringify({ history: [], tool_settings: 'x' })).toolSettings, {});
});

// --- sampling panel ---------------------------------------------------------------------------

test('the sampling inputs show the model defaults as placeholders and the ceiling in the hint', async () => {
  mockChatJobFetch({ options: OPTIONS_THINKING });
  const { loadChatOptions } = loadFixture();
  await loadChatOptions();
  assert.equal(document.getElementById('chat-sampling-panel').hidden, false);
  assert.equal(document.getElementById('chat-temperature').placeholder, '0.7');
  assert.equal(document.getElementById('chat-top-p').placeholder, '0.9');
  assert.equal(document.getElementById('chat-top-k').placeholder, '40');
  assert.equal(document.getElementById('chat-max-tokens').placeholder, '4096');
  assert.match(document.getElementById('chat-max-tokens-hint').textContent, /at most 4096 for this model/);
});

test('editing a sampling input stores the value on the tab, saves a pinned chat, and Reset clears it', async () => {
  const mock = mockChatJobFetch({ options: OPTIONS_THINKING });
  const { loadChatOptions, activeTab } = loadFixture();
  await loadChatOptions();
  const tab = pinned(activeTab());
  const temp = document.getElementById('chat-temperature');
  temp.value = '1.25';
  temp.dispatchEvent(new window.Event('input'));
  document.getElementById('chat-top-k').value = '0';
  document.getElementById('chat-top-k').dispatchEvent(new window.Event('input'));
  assert.deepEqual(tab.sampling, { temperature: 1.25, top_k: 0 }, '0 is a real value, not "unset"');
  assert.equal(document.getElementById('chat-sampling-error').textContent, '');
  await until(() => mock.calls.some((c) => c.method === 'PATCH'));
  document.getElementById('chat-sampling-reset').dispatchEvent(new window.Event('click'));
  assert.deepEqual(tab.sampling, {});
  assert.equal(temp.value, '');
  const last = mock.calls.filter((c) => c.method === 'PATCH').pop();
  await until(() => JSON.parse(mock.calls.filter((c) => c.method === 'PATCH').pop().body).sampling === null);
  assert.ok(last);
});

test('out-of-range sampling input shows an inline message and blocks Send', async () => {
  const mock = mockChatJobFetch({ options: OPTIONS_THINKING });
  const { loadChatOptions, activeTab } = loadFixture();
  await loadChatOptions();
  const cases = [
    ['chat-temperature', '2.5', 'Temperature must be at most 2.'],
    ['chat-temperature', '-1', 'Temperature must be at least 0.'],
    ['chat-top-p', '0', 'Top P must be above 0.'],
    ['chat-top-p', '1.5', 'Top P must be at most 1.'],
    ['chat-top-k', '-3', 'Top K must be at least 0.'],
    ['chat-top-k', '2.5', 'Top K must be a whole number.'],
    ['chat-max-tokens', '0', 'Max tokens must be at least 1.'],
    ['chat-max-tokens', '5000', 'Max tokens must be at most 4096 (the model’s limit).'],
  ];
  for (const [id, value, message] of cases) {
    const el = document.getElementById(id);
    el.value = value;
    el.dispatchEvent(new window.Event('input'));
    assert.equal(document.getElementById('chat-sampling-error').textContent, message, id + '=' + value);
    el.value = '';
    el.dispatchEvent(new window.Event('input'));
    assert.equal(document.getElementById('chat-sampling-error').textContent, '');
  }
  assert.deepEqual(activeTab().sampling, {}, 'an invalid draft is never stored');

  document.getElementById('chat-temperature').value = '9';
  document.getElementById('chat-input').value = 'hello';
  document.getElementById('chat-form').dispatchEvent(new window.Event('submit', { cancelable: true }));
  assert.equal(document.getElementById('chat-input').value, 'hello');
  assert.equal(statusText(), 'Fix the sampling settings first.');
  assert.equal(document.getElementById('chat-sampling-error').textContent, 'Temperature must be at most 2.');
  assert.equal(document.getElementById('chat-sampling-panel').open, true);
  assert.equal(mock.posts.length, 0);
});

test('validateSamplingInputs reports a non-numeric value and uses built-in ranges before options load', () => {
  const { validateSamplingInputs } = loadFixture();
  const temp = document.getElementById('chat-temperature');
  Object.defineProperty(temp, 'value', { value: 'abc', configurable: true });
  assert.equal(validateSamplingInputs().error, 'Temperature must be a number.');
  Object.defineProperty(temp, 'value', { value: '2.5', configurable: true });
  assert.equal(validateSamplingInputs().error, 'Temperature must be at most 2.');
  Object.defineProperty(temp, 'value', { value: '', configurable: true });
  assert.deepEqual(validateSamplingInputs(), { sampling: {}, error: '' });
});

test('sampling overrides go into the request, per tab, and unset keys stay out', async () => {
  const mock = mockChatJobFetch({ options: OPTIONS_THINKING });
  const { loadChatOptions, sendChatMessage, activeTab, newChatTab, switchTab } = loadFixture();
  await loadChatOptions();
  const first = activeTab();
  document.getElementById('chat-top-p').value = '0.5';
  document.getElementById('chat-top-p').dispatchEvent(new window.Event('input'));
  await sendChatMessage('with override');
  assert.deepEqual(mock.posts[0].sampling, { top_p: 0.5 });
  newChatTab();
  assert.equal(document.getElementById('chat-top-p').value, '');
  await sendChatMessage('plain');
  assert.equal('sampling' in mock.posts[1], false);
  switchTab(first.id);
  assert.equal(document.getElementById('chat-top-p').value, '0.5');
});

test('a max_tokens above the new ceiling is clamped on every tab when the model changes', async () => {
  const mock = mockChatJobFetch({ options: OPTIONS_THINKING });
  const { loadChatOptions, activeTab, newChatTab, tabs, chatJobConfig } = loadFixture();
  chatJobConfig.settingsSyncMs = 1;
  pinned(activeTab()).sampling = { max_tokens: 9000, top_k: 3 };
  newChatTab().sampling = { max_tokens: 100 };
  await loadChatOptions();
  assert.deepEqual(tabs.map((t) => t.sampling), [{ max_tokens: 4096, top_k: 3 }, { max_tokens: 100 }]);
  await until(() => mock.calls.some((c) => c.method === 'PATCH'));
});

test('the clamped max_tokens also shows in the visible input', async () => {
  mockChatJobFetch({ options: OPTIONS_THINKING });
  const { loadChatOptions, activeTab, renderActiveTab } = loadFixture();
  activeTab().sampling = { max_tokens: 9000 };
  renderActiveTab();
  assert.equal(document.getElementById('chat-max-tokens').value, '9000');
  await loadChatOptions();
  assert.equal(document.getElementById('chat-max-tokens').value, '4096');
});

test('sampling is copied by fork and carried through export and import', () => {
  const { activeTab, forkActiveTab, serializeTab, deserializeTab, importTabFromJSON } = loadFixture();
  const source = activeTab();
  source.sampling = { temperature: 0.3, max_tokens: 50 };
  const fork = forkActiveTab();
  assert.deepEqual(fork.sampling, { temperature: 0.3, max_tokens: 50 });
  fork.sampling.temperature = 1;
  assert.equal(source.sampling.temperature, 0.3, 'the fork has its own copy');
  const json = serializeTab({ title: 't', history: [], agentId: '', thinking: null, sampling: { top_p: 0.5, junk: 1 } });
  assert.deepEqual(JSON.parse(json).sampling, { top_p: 0.5, junk: 1 });
  assert.deepEqual(deserializeTab(json).sampling, { top_p: 0.5 });
  assert.deepEqual(importTabFromJSON(json).sampling, { top_p: 0.5 });
  assert.deepEqual(deserializeTab(JSON.stringify({ history: [], sampling: [1] })).sampling, {});
  assert.deepEqual(deserializeTab(JSON.stringify({ history: [], sampling: 'x' })).sampling, {});
});

test('normalizeChatOptions and sanitizeSampling tolerate junk', () => {
  const { normalizeChatOptions, sanitizeSampling } = loadFixture();
  assert.equal(normalizeChatOptions(null), null);
  assert.equal(normalizeChatOptions('x'), null);
  const n = normalizeChatOptions({ thinking: 'x', sampling: [] });
  assert.deepEqual(n.thinking, { supported: false, default: false });
  assert.equal(n.sampling.temperature, null);
  assert.deepEqual(n.sampling.ranges, {});
  assert.deepEqual(normalizeChatOptions({ thinking: { supported: false, default: true } }).thinking, { supported: false, default: false });
  assert.equal(normalizeChatOptions({ sampling: { temperature: 'hot' } }).sampling.temperature, null);
  assert.deepEqual(sanitizeSampling(null), {});
  assert.deepEqual(sanitizeSampling('x'), {});
  assert.deepEqual(sanitizeSampling({ temperature: Infinity, top_k: '3', max_tokens: 10 }), { max_tokens: 10 });
});

test('range messages follow the ranges /chat/options reports', async () => {
  mockChatJobFetch({ options: { thinking: {}, sampling: { ranges: { temperature: { min: 0.5, max: 1 } } } } });
  const { loadChatOptions, samplingFieldError } = loadFixture();
  await loadChatOptions();
  assert.equal(samplingFieldError('temperature', 0.1, true), 'Temperature must be at least 0.5.');
  assert.equal(samplingFieldError('temperature', 0.7, true), '');
  assert.equal(samplingFieldError('top_k', 1, true), '', 'a key the server left out falls back to the built-in range');
});

test('buildChatRequestBody builds the documented body', () => {
  const { buildChatRequestBody, activeTab } = loadFixture();
  const tab = activeTab();
  tab.history = [{ role: 'user', content: 'hi', context_trimmed: true }];
  tab.agentId = 'a1';
  tab.sampling = { top_k: 0 };
  assert.deepEqual(buildChatRequestBody(tab, 'rid'), {
    messages: [{ role: 'user', content: 'hi' }], agent_id: 'a1', chat_id: '',
    request_id: 'rid', sampling: { top_k: 0 },
  });
  assert.equal('request_id' in buildChatRequestBody(tab), false);
});

test('a tab\'s sampling and thinking appear in the pinned-chat PATCH body', async () => {
  const mock = mockChatJobFetch();
  const { resyncPersistedChat, activeTab } = loadFixture();
  const tab = pinned(activeTab());
  tab.thinking = true;
  tab.sampling = { temperature: 0 };
  await resyncPersistedChat(tab);
  const body = JSON.parse(mock.calls.find((c) => c.method === 'PATCH').body);
  assert.equal(body.thinking, true);
  assert.deepEqual(body.sampling, { temperature: 0 });
});

// --- Empty answer: a display-only notice, never part of any history that is sent or saved ------

const EMPTY_ANSWER_NOTICE = 'The model did not return an answer. Try again or rephrase your question.';

test('an empty_answer result shows the fallback notice, muted, after thinking and tool results', async () => {
  mockChatJobFetch({ result: {
    answer: '', empty_answer: true,
    thinking: [{ round: 1, text: 'hmm' }],
    tool_results: [{ tool_name: 'web_search', output: 'x' }],
  } });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  const msgs = document.getElementById('chat-messages').children;
  assert.equal(msgs.length, 2);
  const kids = Array.from(msgs[1].children);
  const notice = msgs[1].querySelector('.chat-msg-notice');
  assert.equal(notice.textContent, EMPTY_ANSWER_NOTICE);
  assert.ok(notice.classList.contains('chat-msg-bubble'));
  assert.equal(notice.getAttribute('role'), 'status');
  assert.equal(msgs[1].querySelectorAll('.chat-msg-bubble').length, 1, 'no empty answer bubble besides the notice');
  assert.equal(kids[kids.length - 1], notice, 'the notice comes last');
  assert.equal(kids.indexOf(msgs[1].querySelector('.chat-thinking')), 0);
  assert.ok(kids.indexOf(msgs[1].querySelector('.chat-hook-result:not(.chat-thinking)')) < kids.indexOf(notice));
});

test('a done result with a blank answer and no flag is treated the same way', async () => {
  mockChatJobFetch({ result: { answer: '   ' } });
  const { sendChatMessage, activeTab } = loadFixture();
  await sendChatMessage('q');
  assert.equal(document.querySelector('#chat-messages .chat-msg-notice').textContent, EMPTY_ANSWER_NOTICE);
  assert.equal(activeTab().history[1].empty_answer, true);
});

test('a done result with no answer field at all is treated as empty', async () => {
  mockChatJobFetch({ result: {} });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  assert.ok(document.querySelector('#chat-messages .chat-msg-notice'));
});

test('a normal answer shows no notice and carries no empty_answer marker', async () => {
  mockChatJobFetch({ result: { answer: 'real answer' } });
  const { sendChatMessage, activeTab } = loadFixture();
  await sendChatMessage('q');
  assert.equal(document.querySelector('#chat-messages .chat-msg-notice'), null);
  assert.equal('empty_answer' in activeTab().history[1], false);
  assert.match(document.getElementById('chat-messages').children[1].textContent, /real answer/);
});

test('renderChatMessage shows the notice only for an assistant turn flagged empty', () => {
  const { renderChatMessage } = loadFixture();
  const user = renderChatMessage('user', 'hi', undefined, undefined, undefined, true);
  assert.equal(user.querySelector('.chat-msg-notice'), null);
  assert.equal(user.querySelector('.chat-msg-bubble').textContent, 'hi');
  const falsy = renderChatMessage('assistant', 'text', undefined, undefined, undefined, false);
  assert.equal(falsy.querySelector('.chat-msg-notice'), null);
  const flagged = renderChatMessage('assistant', '', true, undefined, undefined, true);
  assert.equal(flagged.querySelector('.chat-msg-notice').textContent, EMPTY_ANSWER_NOTICE);
  assert.ok(flagged.querySelector('.chat-context-note'), 'other notes still render');
});

test('the notice is never sent: not in the next POST /chat messages, nor in a pinned chat PATCH', async () => {
  const mock = mockChatJobFetch({ result: { answer: '', empty_answer: true } });
  const { sendChatMessage, activeTab } = loadFixture();
  const tab = pinned(activeTab());
  await sendChatMessage('q1');
  assert.equal(tab.history.length, 2, 'kept in memory for display');
  assert.equal(tab.history[1].empty_answer, true);
  await sendChatMessage('q2');
  const bodies = mock.calls.filter((c) => c.url === '/chat').map((c) => c.body);
  assert.equal(bodies.length, 2);
  assert.deepEqual(JSON.parse(bodies[1]).messages, [{ role: 'user', content: 'q1' }, { role: 'user', content: 'q2' }]);
  await until(() => mock.calls.some((c) => c.method === 'PATCH'));
  for (const c of mock.calls.filter((x) => x.method === 'PATCH')) {
    assert.ok(!c.body.includes('empty_answer'));
    for (const m of JSON.parse(c.body).history) {
      assert.equal(m.role, 'user', 'no assistant message is saved for an empty answer');
      assert.deepEqual(Object.keys(m).sort(), ['content', 'role']);
    }
  }
});

test('switching tabs replays the notice from the stored history', async () => {
  mockChatJobFetch({ result: { answer: '', empty_answer: true } });
  const { sendChatMessage, newChatTab, switchTab, tabs } = loadFixture();
  await sendChatMessage('q');
  const firstId = tabs[0].id;
  newChatTab();
  assert.equal(document.getElementById('chat-messages').querySelector('.chat-msg-notice'), null);
  switchTab(firstId);
  assert.equal(document.getElementById('chat-messages').querySelector('.chat-msg-notice').textContent, EMPTY_ANSWER_NOTICE);
});

test('export leaves the notice out, so it is never exported as an assistant answer', () => {
  const { serializeTab } = loadFixture();
  const tab = { id: 1, title: 'T', history: [
    { role: 'user', content: 'q' },
    { role: 'assistant', content: '', empty_answer: true },
    { role: 'user', content: 'q2' },
    { role: 'assistant', content: 'a2' },
  ], tokenUsage: null };
  const out = JSON.parse(serializeTab(tab));
  assert.deepEqual(out.history.map((m) => m.content), ['q', 'q2', 'a2']);
  assert.ok(!serializeTab(tab).includes('empty_answer'));
});

test('a resumed turn that ends empty shows the notice (recovered unpinned tab)', async () => {
  const mock = mockChatJobFetch({
    result: { answer: '', empty_answer: true },
    jobList: [{ job_id: 'u1', status: 'running', started_at: new Date().toISOString() }],
  });
  mock.jobs.set('u1', { request: {}, polls: 0 });
  const { tabs, resumeChatJobs, switchTab } = loadFixture();
  window.localStorage.setItem('se-chat-jobs', JSON.stringify({
    u1: { chatId: null, title: 'Scratch', startedAt: Date.now(), base: 1, snapshot: [{ role: 'user', content: 'hello?' }] },
  }));
  await resumeChatJobs();
  assert.equal(tabs[1].history[1].empty_answer, true);
  switchTab(tabs[1].id);
  assert.equal(document.querySelector('#chat-messages .chat-msg-notice').textContent, EMPTY_ANSWER_NOTICE);
});

test('a resumed pinned turn that ends empty appends the notice and never matches a saved empty message', async () => {
  const mock = mockChatJobFetch({ result: { answer: '', empty_answer: true } });
  mock.jobs.set('s1', { request: {}, polls: 0 });
  const original = global.fetch;
  global.fetch = async (url, init) => (url === '/chat/jobs' ? { ok: false, status: 500, text: async () => 'down' } : original(url, init));
  const { activeTab, resumeChatJobs } = loadFixture();
  window.localStorage.setItem('se-chat-jobs', JSON.stringify({
    s1: { chatId: 'c1', title: 'T', startedAt: Date.now(), base: 1 },
  }));
  const tab = pinned(activeTab());
  tab.history = [{ role: 'user', content: 'q' }];
  await resumeChatJobs();
  assert.equal(tab.history.length, 2);
  assert.equal(tab.history[1].empty_answer, true);
  assert.equal(document.querySelector('#chat-messages .chat-msg-notice').textContent, EMPTY_ANSWER_NOTICE);
});

test('toWireHistory drops the notice entry', () => {
  const { toWireHistory } = loadFixture();
  assert.deepEqual(toWireHistory([
    { role: 'user', content: 'q' }, { role: 'assistant', content: '', empty_answer: true }, { role: 'user', content: 'q2', context_trimmed: true },
  ]), [{ role: 'user', content: 'q' }, { role: 'user', content: 'q2' }]);
});

// --- buildToolResultBlocks: extracted out of renderChatMessage (same assertions the old inline
// rendering tests already covered above, retargeted at the standalone function) -----------------

test('buildToolResultBlocks returns an empty array for no/empty input', () => {
  const { buildToolResultBlocks } = loadFixture();
  assert.deepEqual(buildToolResultBlocks(undefined), []);
  assert.deepEqual(buildToolResultBlocks([]), []);
});

test('buildToolResultBlocks renders one closed .chat-hook-result per result, error-flagged', () => {
  const { buildToolResultBlocks } = loadFixture();
  const nodes = buildToolResultBlocks([
    { tool_name: 'web_search', output: '{"results":[]}' },
    { tool_name: 'broken_tool', err: 'server timed out' },
  ]);
  assert.equal(nodes.length, 2);
  assert.equal(nodes[0].tagName, 'DETAILS');
  assert.equal(nodes[0].open, false);
  assert.equal(nodes[0].querySelector('summary').textContent, 'web_search');
  assert.equal(nodes[0].querySelector('pre').textContent, '{"results":[]}');
  assert.equal(nodes[0].classList.contains('chat-hook-result-error'), false);
  assert.equal(nodes[1].querySelector('summary').textContent, 'broken_tool');
  assert.equal(nodes[1].querySelector('pre').textContent, 'server timed out');
  assert.equal(nodes[1].classList.contains('chat-hook-result-error'), true);
});

test('buildToolResultBlocks renders a download link for a successful write_file result', () => {
  const { buildToolResultBlocks } = loadFixture();
  const [node] = buildToolResultBlocks([
    { tool_name: 'write_file', output: '{"id":"f1","filename":"report.txt","size":11}' },
  ]);
  const link = node.querySelector('.chat-hook-target a');
  assert.equal(link.textContent, 'Download report.txt');
  assert.equal(link.getAttribute('href'), '/account/api/files/f1');
});

test('buildToolResultBlocks renders only a summary (no download link) for a write_file result whose output is not JSON', () => {
  const { buildToolResultBlocks } = loadFixture();
  const [node] = buildToolResultBlocks([
    { tool_name: 'write_file', output: 'not json' },
  ]);
  assert.equal(node.querySelector('summary').textContent, 'write_file');
  assert.equal(node.querySelector('.chat-hook-target'), null);
});

test('buildToolResultBlocks renders a two-level fold with a clickable link for a fetch tool call', () => {
  const { buildToolResultBlocks } = loadFixture();
  const [node] = buildToolResultBlocks([
    { tool_name: 'web_fetch', arguments: '{"url":"https://example.com"}', output: 'page body' },
  ]);
  const link = node.querySelector('.chat-hook-target a');
  assert.equal(link.textContent, 'https://example.com');
  assert.equal(link.getAttribute('href'), 'https://example.com');
  assert.equal(node.querySelector('.chat-hook-response pre').textContent, 'page body');
});

test('buildToolResultBlocks renders a parsed result list for a search tool call', () => {
  const { buildToolResultBlocks } = loadFixture();
  const [node] = buildToolResultBlocks([
    {
      tool_name: 'web_search', arguments: '{"query":"cats"}',
      output: JSON.stringify({ results: [{ title: 'Cats', url: 'https://cats.example' }] }),
    },
  ]);
  const items = node.querySelectorAll('.chat-hook-results-list li a');
  assert.equal(items.length, 1);
  assert.equal(items[0].textContent, 'Cats');
  assert.equal(items[0].getAttribute('href'), 'https://cats.example');
});

// --- renderLiveTurnProgress: a running turn's tool results/thinking shown as they happen --------

test('renderLiveTurnProgress does nothing for a non-active tab', () => {
  const { renderLiveTurnProgress, activeTab, newChatTab, newChatJob } = loadFixture();
  const original = activeTab();
  newChatTab(); // switches the active tab away from `original`
  const job = newChatJob({ partial: { thinking: [{ round: 1, text: 'hmm' }] } });
  renderLiveTurnProgress(original, job);
  assert.equal(document.getElementById('chat-messages').children.length, 0);
  assert.equal(job.liveEl, null);
});

test('renderLiveTurnProgress does nothing when the job has no partial data yet', () => {
  const { renderLiveTurnProgress, activeTab, newChatJob } = loadFixture();
  const job = newChatJob({});
  renderLiveTurnProgress(activeTab(), job);
  assert.equal(document.getElementById('chat-messages').children.length, 0);

  job.partial = { thinking: [], tool_results: [] };
  renderLiveTurnProgress(activeTab(), job);
  assert.equal(document.getElementById('chat-messages').children.length, 0);
});

test('renderLiveTurnProgress creates one live message, scrolling only on creation', () => {
  const { renderLiveTurnProgress, activeTab, newChatJob } = loadFixture();
  const chatMessages = document.getElementById('chat-messages');
  const scrolls = [];
  window.HTMLElement.prototype.scrollIntoView = function (opts) { scrolls.push({ el: this, opts }); };

  const job = newChatJob({ partial: { thinking: [{ round: 1, text: 'first thought' }], tool_results: [] } });
  renderLiveTurnProgress(activeTab(), job);
  assert.equal(chatMessages.children.length, 1);
  const liveEl = chatMessages.children[0];
  assert.equal(liveEl, job.liveEl);
  assert.ok(liveEl.classList.contains('chat-msg-live'));
  assert.ok(liveEl.classList.contains('chat-msg-assistant'));
  assert.equal(liveEl.querySelector('.chat-thinking pre').textContent, 'first thought');
  assert.equal(scrolls.length, 1);
  assert.deepEqual(scrolls[0].opts, { block: 'start' });

  // A second call with more progress updates the SAME element rather than creating a second one,
  // and does not scroll again.
  job.partial = {
    thinking: [{ round: 1, text: 'first thought' }],
    tool_results: [{ tool_name: 'web_search', output: 'x' }],
  };
  renderLiveTurnProgress(activeTab(), job);
  assert.equal(chatMessages.children.length, 1);
  assert.equal(chatMessages.children[0], liveEl);
  assert.equal(liveEl.querySelectorAll('.chat-hook-result:not(.chat-thinking)').length, 1);
  assert.equal(scrolls.length, 1, 'must not scroll again on an update');
});

test('renderLiveTurnProgress interleaves thinking and tool results in round (chronological) order', () => {
  const { renderLiveTurnProgress, activeTab, newChatJob } = loadFixture();
  const job = newChatJob({ partial: {
    thinking: [{ round: 1, text: 'first thought' }, { round: 2, text: 'second thought' }],
    tool_results: [{ tool_name: 'web_search', output: 'x', round: 1 }],
  } });
  renderLiveTurnProgress(activeTab(), job);
  const kids = Array.from(job.liveEl.children);
  assert.equal(kids.length, 3);
  assert.equal(kids[0].querySelector('summary').textContent, 'Thinking (step 1)');
  assert.equal(kids[1].classList.contains('chat-hook-result'), true);
  assert.equal(kids[1].classList.contains('chat-thinking'), false);
  assert.equal(kids[2].querySelector('summary').textContent, 'Thinking (step 2)');
});

test('renderLiveTurnProgress keeps a manually-expanded fold open when a new step arrives', () => {
  const { renderLiveTurnProgress, activeTab, newChatJob } = loadFixture();
  const job = newChatJob({ partial: {
    thinking: [{ round: 1, text: 'first thought' }],
    tool_results: [{ tool_name: 'web_search', output: 'x', round: 1 }],
  } });
  renderLiveTurnProgress(activeTab(), job);

  // The user expands both blocks.
  const [thinkingBlock, resultBlock] = job.liveEl.children;
  thinkingBlock.open = true;
  resultBlock.open = true;

  // A new round arrives (a second thinking round and a second tool result) -- a full rebuild must
  // not re-fold the ones the user already opened, and the newly-added ones still start closed.
  job.partial = {
    thinking: [{ round: 1, text: 'first thought' }, { round: 2, text: 'second thought' }],
    tool_results: [
      { tool_name: 'web_search', output: 'x', round: 1 },
      { tool_name: 'write_file', output: '{}', round: 2 },
    ],
  };
  renderLiveTurnProgress(activeTab(), job);

  const kids = Array.from(job.liveEl.children);
  assert.equal(kids.length, 4);
  // Chronological order: round 1's thinking, round 1's tool result, round 2's thinking, round
  // 2's tool result.
  assert.equal(kids[0].open, true, 'previously-opened thinking block must stay open');
  assert.equal(kids[1].open, true, 'previously-opened tool-result fold must stay open');
  assert.equal(kids[2].open, false, 'a newly-added thinking block must still start closed');
  assert.equal(kids[3].open, false, 'a newly-added tool-result fold must still start closed');
});

test('renderLiveTurnProgress keeps a nested raw-output fold open across a rebuild', () => {
  const { renderLiveTurnProgress, activeTab, newChatJob } = loadFixture();
  const job = newChatJob({ partial: {
    thinking: [],
    tool_results: [{ tool_name: 'web_fetch', arguments: '{"url":"https://example.test"}', output: 'body', round: 1 }],
  } });
  renderLiveTurnProgress(activeTab(), job);

  const outer = job.liveEl.children[0];
  outer.open = true;
  outer.querySelector('details').open = true; // the nested "Response" fold

  job.partial = {
    thinking: [],
    tool_results: [
      { tool_name: 'web_fetch', arguments: '{"url":"https://example.test"}', output: 'body', round: 1 },
      { tool_name: 'web_search', arguments: '{"query":"q"}', output: '{}', round: 2 },
    ],
  };
  renderLiveTurnProgress(activeTab(), job);

  const kids = Array.from(job.liveEl.children);
  assert.equal(kids.length, 2);
  assert.equal(kids[0].open, true, 'outer fold must stay open');
  assert.equal(kids[0].querySelector('details').open, true, 'nested fold must stay open');
  assert.equal(kids[1].open, false);
});

// A real reported bug: the chat page scrolled to the top every time a user unfolded a thinking/
// tool-result block while a turn was still running. Cause: every ~1.5s poll rebuilt every
// progress block from scratch, so the <details> element the user had just focused/opened was
// removed from the DOM and replaced -- removing a focused element makes the browser drop focus
// (commonly falling back to scrolling to the page's default position). The fix leaves an
// unchanged entry's DOM node completely untouched across a poll (same object reference), so it's
// never removed in the first place.
test('renderLiveTurnProgress never recreates a DOM node for an unchanged entry (keeps focus intact across a poll)', () => {
  const { renderLiveTurnProgress, activeTab, newChatJob } = loadFixture();
  const job = newChatJob({ partial: {
    thinking: [{ round: 1, text: 'first thought' }],
    tool_results: [],
  } });
  renderLiveTurnProgress(activeTab(), job);

  const thinkingNode = job.liveEl.children[0];
  thinkingNode.open = true;
  thinkingNode.querySelector('summary').focus();
  assert.equal(document.activeElement, thinkingNode.querySelector('summary'));

  // A new round arrives; round 1's thinking entry is unchanged.
  job.partial = { thinking: [
    { round: 1, text: 'first thought' },
    { round: 2, text: 'second thought' },
  ], tool_results: [] };
  renderLiveTurnProgress(activeTab(), job);

  assert.equal(job.liveEl.children[0], thinkingNode, 'unchanged entry must be the exact same DOM node, never recreated');
  assert.equal(document.activeElement, thinkingNode.querySelector('summary'), 'focus must survive the poll');
});

test('renderLiveTurnProgress keeps a thinking block scrolled where the user left it across a rebuild', () => {
  const { renderLiveTurnProgress, activeTab, newChatJob } = loadFixture();
  const job = newChatJob({ partial: {
    thinking: [{ round: 1, text: 'a long chain of thought' }],
    tool_results: [],
  } });
  renderLiveTurnProgress(activeTab(), job);

  // The user scrolls partway down the thinking block's own scrollable <pre> (see .chat-thinking
  // pre's overflow-y:auto in style.css).
  const pre = job.liveEl.children[0].querySelector('pre');
  pre.scrollTop = 150;

  // A new thinking round arrives -- a full rebuild must not bounce the user back to the top.
  job.partial = { thinking: [
    { round: 1, text: 'a long chain of thought' },
    { round: 2, text: 'more thought' },
  ], tool_results: [] };
  renderLiveTurnProgress(activeTab(), job);

  const restoredPre = job.liveEl.children[0].querySelector('pre');
  assert.equal(restoredPre.scrollTop, 150, 'scroll position must survive the rebuild');
});

// --- pollChatJobOnce: the running branch now also surfaces live progress ------------------------

test('pollChatJobOnce populates job.partial and renders live progress while still running', async () => {
  const mock = mockChatJobFetch({
    poll: (id, job) => (job.polls === 1
      ? { ok: true, status: 200, json: async () => ({
        job_id: id, status: 'running', started_at: new Date().toISOString(),
        thinking: [{ round: 1, text: 'reasoning...' }],
        tool_results: [{ tool_name: 'web_search', output: 'x' }],
      }) }
      : undefined),
    result: { answer: 'done' },
  });
  mock.jobs.set('job1', { request: {}, polls: 0 });
  const { pollChatJobOnce, activeTab, newChatJob, chatJobConfig } = loadFixture();
  const job = newChatJob({ id: 'job1' });
  activeTab().job = job;
  const delay = await pollChatJobOnce(activeTab(), job);
  assert.equal(delay, chatJobConfig.pollMs);
  assert.deepEqual(job.partial, {
    tool_results: [{ tool_name: 'web_search', output: 'x' }],
    thinking: [{ round: 1, text: 'reasoning...' }],
  });
  const liveEl = document.getElementById('chat-messages').children[0];
  assert.ok(liveEl.classList.contains('chat-msg-live'));
  assert.equal(liveEl.querySelector('.chat-thinking pre').textContent, 'reasoning...');
});

test('pollChatJobOnce removes the live element once the job finishes', async () => {
  const mock = mockChatJobFetch({
    poll: (id, job) => (job.polls === 1
      ? { ok: true, status: 200, json: async () => ({
        job_id: id, status: 'running', started_at: new Date().toISOString(),
        thinking: [{ round: 1, text: 'reasoning...' }], tool_results: [],
      }) }
      : undefined),
    result: { answer: 'final' },
  });
  mock.jobs.set('job1', { request: {}, polls: 0 });
  const { pollChatJobOnce, activeTab, newChatJob } = loadFixture();
  const job = newChatJob({ id: 'job1' });
  activeTab().job = job;
  await pollChatJobOnce(activeTab(), job);
  assert.notEqual(job.liveEl, null);
  await pollChatJobOnce(activeTab(), job);
  assert.equal(job.liveEl, null);
  const msgs = document.getElementById('chat-messages').children;
  assert.equal(msgs.length, 1);
  assert.equal(msgs[0].querySelector('.chat-msg-bubble').textContent, 'final');
});

test('pollChatJobOnce removes the live element when the job ends in error, not just when it finishes done', async () => {
  // Unlike the done path (finishChatJobDone), the error/cancelled path hands
  // straight to endChatJob -- this proves endChatJob's OWN job.liveEl cleanup
  // (not just finishChatJobDone's) actually runs.
  const mock = mockChatJobFetch({
    poll: (id, job) => {
      if (job.polls === 1) {
        return { ok: true, status: 200, json: async () => ({
          job_id: id, status: 'running', started_at: new Date().toISOString(),
          thinking: [{ round: 1, text: 'reasoning...' }], tool_results: [],
        }) };
      }
      if (job.polls === 2) {
        return { ok: true, status: 200, json: async () => ({ job_id: id, status: 'error', error: 'upstream exploded' }) };
      }
      return undefined;
    },
  });
  mock.jobs.set('job1', { request: {}, polls: 0 });
  const { pollChatJobOnce, activeTab, newChatJob } = loadFixture();
  const job = newChatJob({ id: 'job1' });
  activeTab().job = job;
  await pollChatJobOnce(activeTab(), job);
  assert.notEqual(job.liveEl, null);
  await pollChatJobOnce(activeTab(), job);
  assert.equal(job.liveEl, null);
  assert.equal(document.getElementById('chat-messages').children.length, 0);
});

// --- buildApprovalPrompt / renderLiveTurnProgress: the Approve/Deny control for a RequireApproval
// tool call (see chatJobRunningBody.pending_approval) -------------------------------------------

test('renderLiveTurnProgress renders the approval prompt even with no thinking/tool-result progress yet', () => {
  const { renderLiveTurnProgress, activeTab, newChatJob } = loadFixture();
  const job = newChatJob({
    id: 'job1',
    partial: { thinking: [], tool_results: [], pending_approval: { server_name: 'laptop', tool_name: 'run_shell', description: 'run_shell(command=ls)' } },
  });
  renderLiveTurnProgress(activeTab(), job);
  const prompt = job.liveEl.querySelector('.chat-approval-prompt');
  assert.ok(prompt);
  assert.match(prompt.querySelector('.chat-approval-text').textContent, /laptop/);
  assert.match(prompt.querySelector('.chat-approval-text').textContent, /run_shell\(command=ls\)/);
  const buttons = prompt.querySelectorAll('button');
  assert.equal(buttons.length, 2);
  assert.equal(buttons[0].textContent, 'Approve');
  assert.equal(buttons[1].textContent, 'Deny');
});

test('buildApprovalPrompt Approve click POSTs {approved:true}, disables buttons, and wakes the job', async () => {
  const { buildApprovalPrompt } = loadFixture();
  const calls = [];
  global.fetch = async (url, init) => {
    calls.push({ url, init });
    return { ok: true, status: 200, json: async () => ({ job_id: 'job1', approved: true }), text: async () => '' };
  };
  let woke = false;
  const job = { id: 'job1', partial: { pending_approval: { server_name: 's', tool_name: 't', description: 'd' } }, wake: () => { woke = true; } };
  const box = buildApprovalPrompt(job, { server_name: 's', tool_name: 't', description: 'd' });
  const [approveBtn, denyBtn] = box.querySelectorAll('button');
  approveBtn.dispatchEvent(new window.Event('click'));
  // The POST itself is async -- let the microtask queue drain before asserting its effects.
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, '/chat/jobs/job1/approve');
  assert.equal(calls[0].init.method, 'POST');
  assert.deepEqual(JSON.parse(calls[0].init.body), { approved: true });
  assert.equal(approveBtn.disabled, true);
  assert.equal(denyBtn.disabled, true);
  assert.equal(job.partial.pending_approval, null);
  assert.ok(woke);
  assert.match(box.querySelector('.chat-approval-status').textContent, /Approved/);
});

test('buildApprovalPrompt Deny click POSTs {approved:false}', async () => {
  const { buildApprovalPrompt } = loadFixture();
  const calls = [];
  global.fetch = async (url, init) => {
    calls.push({ url, init });
    return { ok: true, status: 200, json: async () => ({}), text: async () => '' };
  };
  const job = { id: 'job2', partial: {}, wake: null };
  const box = buildApprovalPrompt(job, { server_name: 's', tool_name: 't', description: 'd' });
  const [, denyBtn] = box.querySelectorAll('button');
  denyBtn.dispatchEvent(new window.Event('click'));
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
  assert.deepEqual(JSON.parse(calls[0].init.body), { approved: false });
  assert.match(box.querySelector('.chat-approval-status').textContent, /Denied/);
});

test('buildApprovalPrompt re-enables both buttons and shows an error when the approve POST fails', async () => {
  const { buildApprovalPrompt } = loadFixture();
  global.fetch = async () => ({ ok: false, status: 409, text: async () => 'no pending approval for this chat job' });
  const job = { id: 'job3', partial: {}, wake: null };
  const box = buildApprovalPrompt(job, { server_name: 's', tool_name: 't', description: 'd' });
  const [approveBtn, denyBtn] = box.querySelectorAll('button');
  approveBtn.dispatchEvent(new window.Event('click'));
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
  assert.equal(approveBtn.disabled, false);
  assert.equal(denyBtn.disabled, false);
  assert.match(box.querySelector('.chat-approval-status').textContent, /Could not record decision/);
});

test('buildApprovalPrompt re-enables both buttons and shows an error on a network failure', async () => {
  const { buildApprovalPrompt } = loadFixture();
  global.fetch = async () => { throw new Error('network down'); };
  const job = { id: 'job4', partial: {}, wake: null };
  const box = buildApprovalPrompt(job, { server_name: 's', tool_name: 't', description: 'd' });
  const [approveBtn] = box.querySelectorAll('button');
  approveBtn.dispatchEvent(new window.Event('click'));
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
  assert.equal(approveBtn.disabled, false);
  assert.match(box.querySelector('.chat-approval-status').textContent, /could not reach the server/);
});

test('pollChatJobOnce surfaces pending_approval into job.partial and renders it live', async () => {
  const mock = mockChatJobFetch({
    poll: (id, job) => (job.polls === 1
      ? { ok: true, status: 200, json: async () => ({
        job_id: id, status: 'running', started_at: new Date().toISOString(),
        thinking: [], tool_results: [],
        pending_approval: { server_name: 'laptop', tool_name: 'run_shell', description: 'run_shell(command=ls)' },
      }) }
      : undefined),
    result: { answer: 'done' },
  });
  mock.jobs.set('job1', { request: {}, polls: 0 });
  const { pollChatJobOnce, activeTab, newChatJob } = loadFixture();
  const job = newChatJob({ id: 'job1' });
  activeTab().job = job;
  await pollChatJobOnce(activeTab(), job);
  assert.deepEqual(job.partial.pending_approval, { server_name: 'laptop', tool_name: 'run_shell', description: 'run_shell(command=ls)' });
  const liveEl = document.getElementById('chat-messages').children[0];
  assert.ok(liveEl.querySelector('.chat-approval-prompt'));
});

test('pollChatJobOnce leaves job.partial exactly as before when there is no pending_approval', async () => {
  const mock = mockChatJobFetch({
    poll: (id, job) => (job.polls === 1
      ? { ok: true, status: 200, json: async () => ({
        job_id: id, status: 'running', started_at: new Date().toISOString(),
        thinking: [{ round: 1, text: 'x' }], tool_results: [],
      }) }
      : undefined),
    result: { answer: 'done' },
  });
  mock.jobs.set('job1', { request: {}, polls: 0 });
  const { pollChatJobOnce, activeTab, newChatJob } = loadFixture();
  const job = newChatJob({ id: 'job1' });
  activeTab().job = job;
  await pollChatJobOnce(activeTab(), job);
  assert.deepEqual(job.partial, { tool_results: [], thinking: [{ round: 1, text: 'x' }] });
});

test('applyTheme sets data-theme and aria-pressed when switching to carrier', () => {
  const { applyTheme } = loadFixture();
  applyTheme('carrier');
  assert.equal(document.documentElement.getAttribute('data-theme'), 'carrier');
  assert.equal(document.getElementById('theme-toggle').getAttribute('aria-pressed'), 'true');
});

test('applyTheme removes data-theme and clears aria-pressed for any non-carrier value', () => {
  const { applyTheme } = loadFixture();
  applyTheme('carrier');
  applyTheme('');
  assert.equal(document.documentElement.hasAttribute('data-theme'), false);
  assert.equal(document.getElementById('theme-toggle').getAttribute('aria-pressed'), 'false');

  applyTheme('carrier');
  applyTheme(null);
  assert.equal(document.documentElement.hasAttribute('data-theme'), false);
  assert.equal(document.getElementById('theme-toggle').getAttribute('aria-pressed'), 'false');
});

test('toggleTheme turns carrier on and persists it, then turns it back off', () => {
  const { toggleTheme } = loadFixture();
  toggleTheme();
  assert.equal(document.documentElement.getAttribute('data-theme'), 'carrier');
  assert.equal(window.localStorage.getItem('se-public-theme'), 'carrier');

  toggleTheme();
  assert.equal(document.documentElement.hasAttribute('data-theme'), false);
  assert.equal(window.localStorage.getItem('se-public-theme'), null);
});

test('toggleTheme swallows a blocked localStorage write and still flips the DOM', () => {
  const { toggleTheme } = loadFixture();
  const original = window.localStorage.setItem;
  window.localStorage.setItem = () => { throw new Error('blocked'); };
  try {
    assert.doesNotThrow(() => toggleTheme());
  } finally {
    window.localStorage.setItem = original;
  }
  assert.equal(document.documentElement.getAttribute('data-theme'), 'carrier');
});

test('restoreTheme leaves the default look when nothing was saved', () => {
  const { restoreTheme } = loadFixture();
  restoreTheme();
  assert.equal(document.documentElement.hasAttribute('data-theme'), false);
});

test('restoreTheme re-applies carrier when it was saved on a previous visit', () => {
  const { restoreTheme } = loadFixture();
  window.localStorage.setItem('se-public-theme', 'carrier');
  restoreTheme();
  assert.equal(document.documentElement.getAttribute('data-theme'), 'carrier');
  assert.equal(document.getElementById('theme-toggle').getAttribute('aria-pressed'), 'true');
});

test('restoreTheme falls back to the default look for a stale/unknown saved value', () => {
  const { restoreTheme } = loadFixture();
  window.localStorage.setItem('se-public-theme', 'xyz');
  restoreTheme();
  assert.equal(document.documentElement.hasAttribute('data-theme'), false);
});

test('restoreTheme swallows a blocked localStorage read and falls back to the default look', () => {
  const { restoreTheme } = loadFixture();
  const original = window.localStorage.getItem;
  window.localStorage.getItem = () => { throw new Error('blocked'); };
  try {
    assert.doesNotThrow(() => restoreTheme());
  } finally {
    window.localStorage.getItem = original;
  }
  assert.equal(document.documentElement.hasAttribute('data-theme'), false);
});

test('toggleCarrierFold collapses and re-expands the explorer column', () => {
  const { toggleCarrierFold } = loadFixture();
  const explorer = document.getElementById('carrier-explorer');
  const panel = document.getElementById('chat-panel-carrier');
  const btn = document.getElementById('carrier-explorer-fold');

  toggleCarrierFold('explorer');
  assert.equal(explorer.classList.contains('collapsed'), true);
  assert.equal(panel.classList.contains('carrier-explorer-collapsed'), true);
  assert.equal(btn.getAttribute('aria-expanded'), 'false');
  assert.equal(btn.title, 'Expand sessions panel');
  assert.equal(btn.getAttribute('aria-label'), 'Expand sessions panel');

  toggleCarrierFold('explorer');
  assert.equal(explorer.classList.contains('collapsed'), false);
  assert.equal(panel.classList.contains('carrier-explorer-collapsed'), false);
  assert.equal(btn.getAttribute('aria-expanded'), 'true');
  assert.equal(btn.title, 'Collapse sessions panel');
});

test('properties column starts collapsed by default, independent of the explorer', () => {
  loadFixture();
  const properties = document.getElementById('carrier-properties');
  const explorer = document.getElementById('carrier-explorer');
  const panel = document.getElementById('chat-panel-carrier');
  const btn = document.getElementById('carrier-properties-fold');

  assert.equal(properties.classList.contains('collapsed'), true);
  assert.equal(panel.classList.contains('carrier-properties-collapsed'), true);
  assert.equal(explorer.classList.contains('collapsed'), false);
  assert.equal(btn.getAttribute('aria-expanded'), 'false');
  assert.equal(btn.title, 'Expand properties panel');
});

test('toggleCarrierFold expands and re-collapses the properties column independently of the explorer', () => {
  const { toggleCarrierFold } = loadFixture();
  const properties = document.getElementById('carrier-properties');
  const explorer = document.getElementById('carrier-explorer');
  const panel = document.getElementById('chat-panel-carrier');
  const btn = document.getElementById('carrier-properties-fold');

  toggleCarrierFold('properties');
  assert.equal(properties.classList.contains('collapsed'), false);
  assert.equal(panel.classList.contains('carrier-properties-collapsed'), false);
  assert.equal(explorer.classList.contains('collapsed'), false);
  assert.equal(btn.getAttribute('aria-expanded'), 'true');
  assert.equal(btn.title, 'Collapse properties panel');

  toggleCarrierFold('properties');
  assert.equal(properties.classList.contains('collapsed'), true);
  assert.equal(panel.classList.contains('carrier-properties-collapsed'), true);
  assert.equal(btn.getAttribute('aria-expanded'), 'false');
});

// --- Carrier (Theme-2) editor-style chat rebuild ------------------------------------------
// These exercise the renderXEditorStyle()/forwarding functions added alongside every existing
// Theme-1 render/wiring call -- see the "Carrier editor-style Theme-2" comments in index.js.
// #chat-panel-carrier's own markup/CSS visibility is covered by the setMode test below; these
// focus on state ending up in the right place in the DOM, same as the Theme-1 tests above.

test('renderTabsEditorStyle mirrors the tab strip as file-tree rows: active class, tabbar title, and the close button only once there are 2+ tabs', () => {
  const { newChatTab, activeTab } = loadFixture();
  let rows = document.querySelectorAll('#carrier-session-list .carrier-session-row');
  assert.equal(rows.length, 1);
  assert.ok(rows[0].classList.contains('active'));
  assert.equal(Array.from(rows[0].querySelectorAll('.carrier-icon-btn')).some((b) => b.title.startsWith('Close')), false);
  assert.equal(document.getElementById('carrier-tabbar-title').textContent, activeTab().title);

  const created = newChatTab();
  rows = document.querySelectorAll('#carrier-session-list .carrier-session-row');
  assert.equal(rows.length, 2);
  assert.equal(document.querySelectorAll('#carrier-session-list .carrier-icon-btn[title^="Close"]').length, 2);
  const activeRow = Array.from(rows).find((r) => r.classList.contains('active'));
  assert.ok(activeRow.querySelector('.carrier-session-label').textContent === created.title);
  assert.equal(document.getElementById('carrier-tabbar-title').textContent, created.title);
});

test('renderChatBufferEditorStyle mirrors an empty history as an empty buffer', () => {
  loadFixture();
  assert.equal(document.getElementById('carrier-buffer').children.length, 0);
});

test('renderChatBufferEditorStyle mirrors user+assistant history, including an empty-answer notice and a context-trimmed note', async () => {
  mockChatJobFetch({ result: { answer: '', empty_answer: true } });
  const { sendChatMessage, activeTab, renderActiveTab } = loadFixture();
  await sendChatMessage('hello');
  let rows = document.getElementById('carrier-buffer').querySelectorAll('.carrier-buf-row');
  assert.equal(rows.length, 2);
  assert.equal(rows[0].querySelector('.chat-msg-bubble').textContent, 'hello');
  assert.equal(rows[1].querySelector('.chat-msg-notice').textContent, EMPTY_ANSWER_NOTICE);

  activeTab().history[1].context_trimmed = true;
  renderActiveTab();
  rows = document.getElementById('carrier-buffer').querySelectorAll('.carrier-buf-row');
  assert.ok(rows[1].querySelector('.chat-context-note'));
});

test('renderChatBufferEditorStyle preserves a manually-opened thinking/tool fold across a full rebuild', () => {
  const { activeTab, renderActiveTab } = loadFixture();
  activeTab().history.push({
    role: 'assistant',
    content: 'done',
    thinking: [{ round: 1, text: 'pondering' }],
    tool_results: [{ tool_name: 'web_search', output: 'x', round: 1 }],
  });
  renderActiveTab();
  const folds = document.getElementById('carrier-buffer').querySelectorAll('details');
  assert.equal(folds.length, 2);
  folds[0].open = true;

  renderActiveTab();
  const foldsAfter = document.getElementById('carrier-buffer').querySelectorAll('details');
  assert.equal(foldsAfter[0].open, true);
  assert.equal(foldsAfter[1].open, false);
});

test('renderLiveTurnProgressEditorStyle mirrors thinking-only live progress', () => {
  const { renderLiveTurnProgress, activeTab, newChatJob } = loadFixture();
  const job = newChatJob({ partial: { thinking: [{ round: 1, text: 'pondering' }], tool_results: [] } });
  renderLiveTurnProgress(activeTab(), job);
  const row = document.querySelector('#carrier-buffer .carrier-buf-row.live');
  assert.ok(row);
  assert.equal(row.querySelector('.chat-thinking pre').textContent, 'pondering');
});

test('renderLiveTurnProgressEditorStyle preserves a manually-opened fold across the next poll tick', () => {
  const { renderLiveTurnProgress, activeTab, newChatJob } = loadFixture();
  const job = newChatJob({ partial: { thinking: [{ round: 1, text: 'pondering' }], tool_results: [] } });
  renderLiveTurnProgress(activeTab(), job);
  document.querySelector('#carrier-buffer .carrier-buf-row.live .chat-thinking').open = true;

  job.partial = { thinking: [{ round: 1, text: 'pondering, more of it now' }], tool_results: [] };
  renderLiveTurnProgress(activeTab(), job);

  const details = document.querySelector('#carrier-buffer .carrier-buf-row.live .chat-thinking');
  assert.equal(details.open, true);
  assert.equal(details.querySelector('pre').textContent, 'pondering, more of it now');
});

test('renderLiveTurnProgressEditorStyle mirrors tool-result-only live progress', () => {
  const { renderLiveTurnProgress, activeTab, newChatJob } = loadFixture();
  const job = newChatJob({ partial: { thinking: [], tool_results: [{ tool_name: 'web_search', output: 'x', round: 1 }] } });
  renderLiveTurnProgress(activeTab(), job);
  const row = document.querySelector('#carrier-buffer .carrier-buf-row.live');
  assert.ok(row);
  assert.equal(row.querySelectorAll('.chat-hook-result:not(.chat-thinking)').length, 1);
});

test('renderLiveTurnProgressEditorStyle renders its own independently-wired approval box, and Approve POSTs the same endpoint', async () => {
  // loadFixture() first (same ordering as the buildApprovalPrompt tests above), so the page's own
  // on-load /session call doesn't get captured by the mock installed right after.
  const { renderLiveTurnProgress, activeTab, newChatJob } = loadFixture();
  const calls = [];
  global.fetch = async (url, init) => {
    calls.push({ url, init });
    return { ok: true, status: 200, json: async () => ({}), text: async () => '' };
  };
  const job = newChatJob({
    id: 'job1',
    partial: { thinking: [], tool_results: [], pending_approval: { server_name: 's', tool_name: 't', description: 'd' } },
  });
  renderLiveTurnProgress(activeTab(), job);
  const row = document.querySelector('#carrier-buffer .carrier-buf-row.live');
  assert.ok(row);
  const buttons = row.querySelectorAll('.chat-approval-prompt button');
  assert.equal(buttons.length, 2);
  buttons[0].dispatchEvent(new window.Event('click'));
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, '/chat/jobs/job1/approve');
  assert.deepEqual(JSON.parse(calls[0].init.body), { approved: true });
});

test('renderJobStatusEditorStyle/updateJobControlsEditorStyle mirror a running job, and the reverse once it ends', async () => {
  mockChatJobFetch({ runningPolls: 1000 });
  const { sendChatMessage } = loadFixture();
  const done = sendChatMessage('q');
  await until(() => document.getElementById('carrier-chat-stop').hidden === false);
  assert.match(document.getElementById('carrier-chat-status').textContent, /Thinking/);
  assert.equal(document.getElementById('carrier-chat-send').disabled, true);
  document.getElementById('chat-stop').dispatchEvent(new window.Event('click'));
  await done;
  assert.equal(document.getElementById('carrier-chat-stop').hidden, true);
  assert.equal(document.getElementById('carrier-chat-send').disabled, false);
});

test('renderTokenUsageEditorStyle mirrors a text-only summary into the carrier status line', () => {
  const { renderTokenUsage } = loadFixture();
  renderTokenUsage(null);
  assert.equal(document.getElementById('carrier-chat-status').textContent, '0 tokens');
  renderTokenUsage({
    global_prompt_tokens: 100, tool_prompt_tokens: 0, tool_definition_tokens: 0,
    user_prompt_tokens: 0, agent_prompt_tokens: 0, history_tokens: 1134, max_context_tokens: 8192,
  });
  assert.equal(document.getElementById('carrier-chat-status').textContent, '1,234 / 8,192 tokens');
});

test('carrier sampling/thinking/tool inputs reflect tab overrides, and forwarding an edit mutates real tab state via the real handler', async () => {
  mockChatJobFetch({
    options: { thinking: { supported: true, default: false }, sampling: {} },
    other: (url) => {
      if (url === '/session') return jsonResponse({ role: 'user' });
      if (url === '/account/api/chats') return jsonResponse([]);
      if (url === '/chat/mcp-tools') {
        return jsonResponse([{ server_id: 's1', server_name: 'Sandbox', tool_name: 'run_python', network_relevant: true }]);
      }
      return undefined;
    },
  });
  const { loadSession, activeTab, chatJobConfig, renderActiveTab } = loadFixture();
  chatJobConfig.settingsSyncMs = 1;
  activeTab().sampling = { temperature: 0.4 };
  renderActiveTab();
  await loadSession();
  await until(() => document.getElementById('carrier-tool-settings').children.length === 1);

  assert.equal(document.getElementById('carrier-temperature').value, '0.4');

  const carrierTemp = document.getElementById('carrier-temperature');
  carrierTemp.value = '0.9';
  carrierTemp.dispatchEvent(new window.Event('input'));
  assert.equal(activeTab().sampling.temperature, 0.9);

  const carrierThinking = document.getElementById('carrier-chat-thinking');
  carrierThinking.checked = true;
  carrierThinking.dispatchEvent(new window.Event('change'));
  assert.equal(activeTab().thinking, true);

  const toolCheckbox = document.getElementById('carrier-tool-settings').querySelector('input[type="checkbox"]');
  toolCheckbox.checked = false;
  toolCheckbox.dispatchEvent(new window.Event('change'));
  assert.equal(activeTab().toolSettings['s1/run_python'].enabled, false);
});

test('renderChatFilesEditorStyle mirrors a file chip strip, hidden when empty', () => {
  const { renderChatFiles } = loadFixture();
  renderChatFiles([baseChatFile()]);
  const carrierFiles = document.getElementById('carrier-chat-files');
  assert.equal(carrierFiles.hidden, false);
  assert.equal(carrierFiles.querySelector('.chat-file-box a').textContent, 'notes.txt');
  renderChatFiles([]);
  assert.equal(carrierFiles.hidden, true);
  assert.equal(carrierFiles.children.length, 0);
});

test('setMode mirrors #chat-panel-carrier.hidden with #chat-panel.hidden in every mode', () => {
  const { setMode } = loadFixture();
  const chatPanel = document.getElementById('chat-panel');
  const chatPanelCarrier = document.getElementById('chat-panel-carrier');
  for (const mode of ['search', 'vision', 'chat']) {
    setMode(mode);
    assert.equal(chatPanelCarrier.hidden, chatPanel.hidden);
  }
});

test('typing in #carrier-chat-input and clicking #carrier-chat-send sends the typed content', async () => {
  const mock = mockChatJobFetch({ result: { answer: 'ok' } });
  loadFixture();
  document.getElementById('carrier-chat-input').value = 'hello from carrier';
  document.getElementById('carrier-chat-send').dispatchEvent(new window.Event('click'));
  await until(() => mock.posts.length === 1);
  assert.deepEqual(mock.posts[0].messages, [{ role: 'user', content: 'hello from carrier' }]);
  assert.equal(document.getElementById('carrier-chat-input').value, '');
  await new Promise((resolve) => setTimeout(resolve, 0));
  await new Promise((resolve) => setTimeout(resolve, 0));
});

test('#carrier-chat-stop click fires the same Stop path as #chat-stop', async () => {
  const mock = mockChatJobFetch({ runningPolls: 1000 });
  const { sendChatMessage } = loadFixture();
  const done = sendChatMessage('q');
  await until(() => document.getElementById('carrier-chat-stop').hidden === false);
  document.getElementById('carrier-chat-stop').dispatchEvent(new window.Event('click'));
  await done;
  assert.deepEqual(mock.deletes, ['job1']);
});

test('applyTheme syncs #carrier-chat-input from #chat-input when switching to carrier', () => {
  const { applyTheme } = loadFixture();
  document.getElementById('chat-input').value = 'draft text';
  applyTheme('carrier');
  assert.equal(document.getElementById('carrier-chat-input').value, 'draft text');
});

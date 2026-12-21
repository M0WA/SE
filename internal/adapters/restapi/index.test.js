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

function loadFixture() {
  setupDOM(INDEX_HTML);
  lastFixture = requireFresh('./index.js');
  return lastFixture;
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
  global.fetch = async () => ({ ok: true, json: async () => ({ answer: 'hi' }) });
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
  global.fetch = async () => ({ ok: true, json: async () => ({ answer: 'hi' }) });
  const { sendChatMessage, activeTab } = loadFixture();
  await sendChatMessage('short question');
  assert.equal(activeTab().title, 'short question');

  await sendChatMessage('and the second question?');
  assert.equal(activeTab().title, 'short question');
});

test('sendChatMessage truncates a long first message into the tab title', async () => {
  global.fetch = async () => ({ ok: true, json: async () => ({ answer: 'hi' }) });
  const { sendChatMessage, activeTab } = loadFixture();
  await sendChatMessage('this is a very long first question that should be truncated for the tab title');
  assert.equal(activeTab().title, 'this is a very long firs…');
});

test('newChatTab adds and switches to a fresh, empty tab; the tab strip gains close buttons once there are two', async () => {
  global.fetch = async () => ({ ok: true, json: async () => ({ answer: 'hi' }) });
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
  global.fetch = async () => ({ ok: true, json: async () => ({ answer: 'first answer' }) });
  const { sendChatMessage, newChatTab, switchTab, tabs } = loadFixture();
  await sendChatMessage('first tab question');
  const firstId = tabs[0].id;

  const second = newChatTab();
  global.fetch = async () => ({ ok: true, json: async () => ({ answer: 'second answer' }) });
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
  global.fetch = async () => ({ ok: true, json: async () => ({ answer: 'first answer', tool_results: [{ tool_name: 'web_search', output: 'x' }] }) });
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
  global.fetch = async () => ({ ok: true, json: async () => ({ answer: 'fork-only answer' }) });
  await sendChatMessage('fork-only question');
  assert.equal(forked.history.length, 4);
  assert.equal(source.history.length, 2);
});

test('forkActiveTab carries over the source tab\'s own agentId', async () => {
  global.fetch = async () => ({ ok: true, json: async () => ({ answer: 'answer' }) });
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
  global.fetch = async () => ({ ok: true, json: async () => ({ answer: 'answer' }) });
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
  let gotBody;
  global.fetch = async (url, opts) => {
    gotBody = JSON.parse(opts.body);
    return { ok: true, json: async () => ({ answer: 'answer' }) };
  };
  const { sendChatMessage, activeTab } = loadFixture();
  activeTab().agentId = 'researcher';
  await sendChatMessage('q');
  assert.equal(gotBody.agent_id, 'researcher');
});

test('sendChatMessage includes the active tab\'s chat_id only when it is persisted, and resyncs it afterward', async () => {
  let gotBody;
  const patched = [];
  global.fetch = async (url, opts) => {
    if (url === '/chat') { gotBody = JSON.parse(opts.body); return { ok: true, json: async () => ({ answer: 'a' }) }; }
    patched.push(url);
    return { ok: true, json: async () => ({}) };
  };
  const { sendChatMessage, activeTab } = loadFixture();
  const tab = activeTab();
  tab.persisted = true;
  tab.chatId = 'c1';

  await sendChatMessage('q');
  await new Promise((resolve) => setTimeout(resolve, 0));

  assert.equal(gotBody.chat_id, 'c1');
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
  global.fetch = async () => ({ ok: true, json: async () => ({ answer: 'hi' }) });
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
  global.fetch = async () => ({ ok: true, json: async () => ({ answer: 'hi' }) });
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
  global.fetch = async () => ({ ok: true, json: async () => ({ id: 'c1' }) });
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
  let resolveFetch;
  global.fetch = () => new Promise((resolve) => { resolveFetch = resolve; });
  const { sendChatMessage, newChatTab, tabs, activeTab } = loadFixture();
  const first = activeTab();
  const sendPromise = sendChatMessage('slow question');

  const second = newChatTab();
  assert.equal(activeTab().id, second.id);

  resolveFetch({ ok: true, json: async () => ({ answer: 'late answer' }) });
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
    { role: 'user', content: 'hi', context_trimmed: false, tool_results: [] },
    { role: 'assistant', content: 'hello', context_trimmed: true, tool_results: [{ tool_name: 'web_search', output: 'x' }] },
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
  global.fetch = async () => ({ ok: true, json: async () => ({ answer: 'hi' }) });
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
  global.fetch = async () => ({ ok: true, json: async () => ({ answer: 'hi there' }) });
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
  let gotURL, gotOpts;
  global.fetch = async (url, opts) => {
    gotURL = url;
    gotOpts = opts;
    return {
      ok: true,
      json: async () => ({ answer: 'The answer is 42.' }),
    };
  };
  const { sendChatMessage, activeTab } = loadFixture();
  await sendChatMessage('what is the answer?');

  assert.equal(gotURL, '/chat');
  assert.equal(gotOpts.method, 'POST');
  assert.equal(gotOpts.headers['Content-Type'], 'application/json');
  // At request time the active tab's history held only the user's turn -- the assistant's reply
  // is pushed only once the response comes back.
  assert.deepEqual(JSON.parse(gotOpts.body), { messages: [{ role: 'user', content: 'what is the answer?' }], web_search: true, agent_id: '', model_id: '', chat_id: '' });

  const history = activeTab().history;
  assert.equal(history.length, 2);
  assert.deepEqual(history[0], { role: 'user', content: 'what is the answer?' });
  assert.deepEqual(history[1], { role: 'assistant', content: 'The answer is 42.', context_trimmed: undefined, tool_results: [] });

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
  let lastBodyBytes = 0;
  global.fetch = async (url, opts) => {
    lastBodyBytes = opts.body.length;
    return {
      ok: true,
      json: async () => ({
        answer: 'short answer',
        tool_results: [{ tool_name: 'web_fetch', output: hugeOutput }],
      }),
    };
  };
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q1');
  await sendChatMessage('q2');
  await sendChatMessage('q3');
  // If tool_results were included, three turns of hugeOutput would push this past 500000 bytes;
  // excluding them keeps it tiny regardless.
  assert.ok(lastBodyBytes < 1000, `expected a small request body excluding tool_results, got ${lastBodyBytes} bytes`);
});

test('sendChatMessage renders a context-trimmed note when the backend flags context_trimmed', async () => {
  global.fetch = async () => ({ ok: true, json: async () => ({ answer: 'answer', context_trimmed: true }) });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  const assistantMsg = document.getElementById('chat-messages').children[1];
  const note = assistantMsg.querySelector('.chat-context-note');
  assert.notEqual(note, null);
  assert.equal(note.textContent, 'Older messages were dropped from context to fit the model’s limit.');
});

test('sendChatMessage renders no context-trimmed note when context_trimmed is absent', async () => {
  global.fetch = async () => ({ ok: true, json: async () => ({ answer: 'answer' }) });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  const assistantMsg = document.getElementById('chat-messages').children[1];
  assert.equal(assistantMsg.querySelector('.chat-context-note'), null);
});

test('sendChatMessage renders a folded, closed <details> per tool result', async () => {
  global.fetch = async () => ({
    ok: true,
    json: async () => ({
      answer: 'answer',
      tool_results: [
        { tool_name: 'web_search', output: '{"results":[]}' },
        { tool_name: 'broken_tool', err: 'server timed out' },
      ],
    }),
  });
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

test('sendChatMessage renders a download link for a successful write_file tool result', async () => {
  global.fetch = async () => ({
    ok: true,
    json: async () => ({
      answer: 'answer',
      tool_results: [
        { tool_name: 'write_file', output: '{"id":"f1","filename":"report.txt","size":11}' },
      ],
    }),
  });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  const assistantMsg = document.getElementById('chat-messages').children[1];
  const link = assistantMsg.querySelector('.chat-hook-target a');
  assert.notEqual(link, null);
  assert.equal(link.getAttribute('href'), '/account/api/files/f1');
  assert.equal(link.textContent, 'Download report.txt');
});

test('sendChatMessage renders no download link for a failed write_file tool result', async () => {
  global.fetch = async () => ({
    ok: true,
    json: async () => ({
      answer: 'answer',
      tool_results: [{ tool_name: 'write_file', err: 'no signed-in user' }],
    }),
  });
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
  global.fetch = async (url) => {
    if (url === '/chat') {
      return {
        ok: true,
        json: async () => ({
          answer: 'done',
          tool_results: [{ tool_name: 'write_file', output: '{"id":"f2","filename":"report.txt","size":11}' }],
        }),
      };
    }
    return { ok: true, json: async () => [baseChatFile({ id: 'f2', filename: 'report.txt' })] };
  };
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
  global.fetch = async () => ({ ok: true, json: async () => ({ answer: 'answer' }) });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  const assistantMsg = document.getElementById('chat-messages').children[1];
  assert.equal(assistantMsg.querySelectorAll('.chat-hook-result').length, 0);
});

test('sendChatMessage renders a fetch-named tool result as a closed outer fold with a link and a closed nested response fold', async () => {
  global.fetch = async () => ({
    ok: true,
    json: async () => ({
      answer: 'answer',
      tool_results: [
        { tool_name: 'web_fetch', arguments: JSON.stringify({ url: 'https://example.com/page' }), output: 'page contents here' },
      ],
    }),
  });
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
  global.fetch = async () => ({
    ok: true,
    json: async () => ({
      answer: 'answer',
      tool_results: [
        { tool_name: 'web_search', arguments: JSON.stringify({ query: 'golang release notes' }), output: rawOutput },
      ],
    }),
  });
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
  global.fetch = async () => ({
    ok: true,
    json: async () => ({
      answer: 'answer',
      tool_results: [
        { tool_name: 'web_search', arguments: JSON.stringify({ query: 'golang release notes' }), output: 'not json at all' },
      ],
    }),
  });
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
  global.fetch = async () => ({
    ok: true,
    json: async () => ({
      answer: 'answer',
      tool_results: [
        { tool_name: 'lookup_docs', arguments: JSON.stringify({ q: 'ignored for generic tools' }), output: 'doc contents' },
      ],
    }),
  });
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
  global.fetch = async () => ({
    ok: true,
    json: async () => ({
      answer: 'answer',
      tool_results: [
        { tool_name: 'web_fetch', arguments: JSON.stringify({ count: 3 }), output: 'no url to show' },
      ],
    }),
  });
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
  global.fetch = async () => ({
    ok: true,
    json: async () => ({
      answer: 'answer',
      token_usage: { global_prompt_tokens: 10, tool_prompt_tokens: 5, user_prompt_tokens: 2, history_tokens: 3, max_context_tokens: 1000 },
    }),
  });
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
  assert.equal(donut.querySelectorAll('.donut-legend-row').length, 6);
  const legendText = Array.from(donut.querySelectorAll('.donut-legend-row')).map((row) => row.textContent);
  assert.ok(legendText.some((text) => text.startsWith('Free: 980')));
  const mini = document.getElementById('chat-token-usage-mini');
  assert.equal(mini.querySelectorAll('svg.donut-chart').length, 1);
});

test('sendChatMessage omits the max-context suffix and renders 0 for token_usage fields the response leaves out', async () => {
  global.fetch = async () => ({
    ok: true,
    json: async () => ({ answer: 'answer', token_usage: { history_tokens: 7 } }),
  });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  assert.equal(document.getElementById('chat-token-usage-summary').textContent, '7');
});

test('sendChatMessage renders a zero-value badge, still visible, when token_usage is absent', async () => {
  global.fetch = async () => ({ ok: true, json: async () => ({ answer: 'answer' }) });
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

test('tokenUsageSegments maps the flat response shape to the five fixed chart segments', () => {
  const { tokenUsageSegments } = loadFixture();
  const segments = tokenUsageSegments({ global_prompt_tokens: 1, tool_prompt_tokens: 2, user_prompt_tokens: 8, agent_prompt_tokens: 16, history_tokens: 4 });
  assert.deepEqual(segments.map((s) => s.value), [1, 2, 8, 16, 4]);
  assert.deepEqual(segments.map((s) => s.label), ['Global prompt', 'Tool prompts', 'Your prompt', 'Agent prompt', 'Conversation history']);
});

test('tokenUsageSegments appends a Free segment sized to the remaining context budget when max_context_tokens is known', () => {
  const { tokenUsageSegments } = loadFixture();
  const segments = tokenUsageSegments({ global_prompt_tokens: 100, tool_prompt_tokens: 0, user_prompt_tokens: 0, agent_prompt_tokens: 0, history_tokens: 0, max_context_tokens: 1000 });
  assert.equal(segments.length, 6);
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

test('sendChatMessage explains a 503 gpu_mode_unavailable while the chat model reloads', async () => {
  const body = JSON.stringify({ error: 'gpu_mode_unavailable', mode: 'chat', in_progress: true });
  global.fetch = async () => ({ ok: false, status: 503, text: async () => body });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  assert.match(document.getElementById('chat-status').textContent, /being switched or reloaded; this takes about a minute/);
});

test('sendChatMessage reports the detail of a failed chat model switch', async () => {
  const body = JSON.stringify({ error: 'gpu_mode_unavailable', in_progress: false, detail: 'restored old' });
  global.fetch = async () => ({ ok: false, status: 503, text: async () => body });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  assert.equal(document.getElementById('chat-status').textContent, 'Switching the chat model failed: restored old');
});

test('sendChatMessage treats a failed switch with no detail like a reload in progress', async () => {
  const body = JSON.stringify({ error: 'gpu_mode_unavailable', in_progress: false });
  global.fetch = async () => ({ ok: false, status: 503, text: async () => body });
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  assert.match(document.getElementById('chat-status').textContent, /being switched or reloaded/);
});

test('sendChatMessage prints other 503 bodies verbatim (plain text and other JSON)', async () => {
  for (const body of ['chat endpoint not configured', '{"error":"other"}', 'null']) {
    global.fetch = async () => ({ ok: false, status: 503, text: async () => body });
    const { sendChatMessage } = loadFixture();
    await sendChatMessage('q');
    assert.equal(document.getElementById('chat-status').textContent, 'Chat failed: ' + body);
  }
});

test('sendChatMessage renders a generic failure message when fetch throws', async () => {
  global.fetch = async () => { throw new Error('boom'); };
  const { sendChatMessage } = loadFixture();
  await sendChatMessage('q');
  assert.equal(document.getElementById('chat-status').textContent, 'Chat failed: could not reach the server.');
});

test('submitting an empty chat message is a no-op', () => {
  let fetched = false;
  global.fetch = async (url) => { if (url === '/chat') fetched = true; return { ok: true, json: async () => ({ answer: '' }) }; };
  loadFixture();
  document.getElementById('chat-input').value = '   ';
  document.getElementById('chat-form').dispatchEvent(new window.Event('submit', { cancelable: true }));
  assert.equal(fetched, false);
  assert.equal(document.getElementById('chat-messages').children.length, 0);
  assert.equal(document.getElementById('chat-status').textContent, 'Type something to ask.');
});

test('submitting the chat form sends the trimmed input and clears the field', async () => {
  let sent;
  global.fetch = async (url, opts) => { sent = JSON.parse(opts.body); return { ok: true, json: async () => ({ answer: 'ok' }) }; };
  loadFixture();
  const chatInput = document.getElementById('chat-input');
  chatInput.value = '  hello there  ';
  document.getElementById('chat-form').dispatchEvent(new window.Event('submit', { cancelable: true }));
  assert.equal(chatInput.value, '');
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.deepEqual(sent.messages[0], { role: 'user', content: 'hello there' });
});

test('pressing Enter in chat-input submits the form', () => {
  let fetched = false;
  global.fetch = async (url) => { if (url === '/chat') fetched = true; return { ok: true, json: async () => ({ answer: 'ok' }) }; };
  loadFixture();
  const chatInput = document.getElementById('chat-input');
  chatInput.value = 'hello';
  chatInput.dispatchEvent(new window.KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }));
  assert.equal(fetched, true);
  assert.equal(chatInput.value, '');
});

test('pressing Shift+Enter in chat-input does not submit the form', () => {
  let fetched = false;
  global.fetch = async (url) => { if (url === '/chat') fetched = true; return { ok: true, json: async () => ({ answer: 'ok' }) }; };
  loadFixture();
  const chatInput = document.getElementById('chat-input');
  chatInput.value = 'hello';
  chatInput.dispatchEvent(new window.KeyboardEvent('keydown', { key: 'Enter', shiftKey: true, bubbles: true, cancelable: true }));
  assert.equal(fetched, false);
  assert.equal(chatInput.value, 'hello');
});

test('pressing a non-Enter key in chat-input does not submit the form', () => {
  let fetched = false;
  global.fetch = async (url) => { if (url === '/chat') fetched = true; return { ok: true, json: async () => ({ answer: 'ok' }) }; };
  loadFixture();
  const chatInput = document.getElementById('chat-input');
  chatInput.value = 'hello';
  chatInput.dispatchEvent(new window.KeyboardEvent('keydown', { key: 'a', bubbles: true, cancelable: true }));
  assert.equal(fetched, false);
});

test('the "web" checkbox is checked by default, and sends web_search accordingly per question', async () => {
  const { sendChatMessage } = loadFixture();
  let sent;
  global.fetch = async (url, opts) => { sent = JSON.parse(opts.body); return { ok: true, json: async () => ({ answer: 'ok' }) }; };
  const chatWebSearch = document.getElementById('chat-web-search');
  assert.equal(chatWebSearch.checked, true);

  await sendChatMessage('first question');
  assert.equal(sent.web_search, true);

  chatWebSearch.checked = false;
  await sendChatMessage('second question');
  assert.equal(sent.web_search, false);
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
  global.fetch = async () => ({ ok: true, json: async () => ({ answer: 'a **bold** claim' }) });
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

// ---- model picker ----

function modelSelect() { return document.getElementById('chat-model-select'); }
const twoModels = () => [
  { id: '', name: 'Default (llama-3)', default: true },
  { id: 'big', name: 'Big', default: false },
];

test('renderModelSelectOptions: default entry relabels the "" option and shows the picker for 2+ entries', () => {
  const { renderModelSelectOptions } = loadFixture();
  renderModelSelectOptions(twoModels());
  const opts = Array.from(modelSelect().options).map((o) => [o.value, o.textContent]);
  assert.deepEqual(opts, [['', 'Default (llama-3)'], ['big', 'Big']]);
  assert.equal(modelSelect().hidden, false);
});

test('renderModelSelectOptions hides the picker for 0 or 1 entries and resets stale options', () => {
  const { renderModelSelectOptions } = loadFixture();
  renderModelSelectOptions(twoModels());
  renderModelSelectOptions([{ id: '', name: 'Default (llama-3)', default: true }]);
  assert.equal(modelSelect().hidden, true);
  assert.equal(modelSelect().options.length, 1);
  renderModelSelectOptions([]);
  assert.equal(modelSelect().hidden, true);
  assert.equal(modelSelect().options[0].textContent, 'Default model');
});

test('renderModelSelectOptions falls back to the default when the tab\'s model is no longer offered', () => {
  const { renderModelSelectOptions, activeTab } = loadFixture();
  activeTab().modelId = 'gone';
  renderModelSelectOptions(twoModels());
  assert.equal(activeTab().modelId, '');
  assert.equal(modelSelect().value, '');
});

test('renderModelSelectOptions keeps a still-offered model selected', () => {
  const { renderModelSelectOptions, activeTab } = loadFixture();
  activeTab().modelId = 'big';
  renderModelSelectOptions(twoModels());
  assert.equal(activeTab().modelId, 'big');
  assert.equal(modelSelect().value, 'big');
});

test('loadModelOptions fetches /chat/models', async () => {
  global.fetch = async (url) => {
    if (url === '/chat/models') return { ok: true, json: async () => twoModels() };
    return { ok: true, json: async () => [] };
  };
  const { loadModelOptions } = loadFixture();
  await loadModelOptions();
  assert.equal(modelSelect().options.length, 2);
  assert.equal(modelSelect().hidden, false);
});

test('loadModelOptions treats a non-array body as no models', async () => {
  global.fetch = async (url) => ({ ok: true, json: async () => (url === '/chat/models' ? {} : []) });
  const { loadModelOptions } = loadFixture();
  await loadModelOptions();
  assert.equal(modelSelect().hidden, true);
});

test('loadModelOptions leaves the picker hidden on a failed fetch or network error', async () => {
  const { loadModelOptions } = loadFixture();
  global.fetch = async () => ({ ok: false, status: 500, text: async () => 'db down' });
  await loadModelOptions();
  assert.equal(modelSelect().hidden, true);
  global.fetch = async () => { throw new Error('network down'); };
  await loadModelOptions();
  assert.equal(modelSelect().hidden, true);
});

test('choosing a model sets the tab\'s modelId and resyncs a persisted tab', async () => {
  const calls = [];
  global.fetch = async (url, opts) => {
    if (url === '/chat/models') return { ok: true, json: async () => twoModels() };
    calls.push([url, opts && opts.method, opts && opts.body && JSON.parse(opts.body)]);
    return { ok: true, json: async () => ({}) };
  };
  const { renderModelSelectOptions, activeTab } = loadFixture();
  renderModelSelectOptions(twoModels());
  const tab = activeTab();
  tab.persisted = true;
  tab.chatId = 'c9';
  modelSelect().value = 'big';
  modelSelect().dispatchEvent(new window.Event('change'));
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(tab.modelId, 'big');
  const patch = calls.find((c) => c[0] === '/account/api/chats/c9');
  assert.equal(patch[2].model_id, 'big');
});

test('switching tabs reflects each tab\'s own modelId; a stale one falls back to the default', () => {
  const { renderModelSelectOptions, newChatTab, switchTab, activeTab } = loadFixture();
  renderModelSelectOptions(twoModels());
  const first = activeTab();
  first.modelId = 'big';
  const second = newChatTab();
  assert.equal(modelSelect().value, '');
  switchTab(first.id);
  assert.equal(modelSelect().value, 'big');
  second.modelId = 'removed';
  switchTab(second.id);
  assert.equal(modelSelect().value, '');
  assert.equal(second.modelId, '');
});

test('sendChatMessage includes the tab\'s model_id in the request body', async () => {
  let gotBody;
  global.fetch = async (url, opts) => {
    if (url === '/chat') gotBody = JSON.parse(opts.body);
    return { ok: true, json: async () => ({ answer: 'answer' }) };
  };
  const { sendChatMessage, activeTab, renderModelSelectOptions } = loadFixture();
  renderModelSelectOptions(twoModels());
  activeTab().modelId = 'big';
  await sendChatMessage('q');
  assert.equal(gotBody.model_id, 'big');
});

test('sendChatMessage omits model_id when the model list never loaded', async () => {
  let gotBody;
  global.fetch = async (url, opts) => {
    if (url === '/chat') gotBody = JSON.parse(opts.body);
    return { ok: true, json: async () => ({ answer: 'answer' }) };
  };
  const { sendChatMessage, activeTab } = loadFixture();
  activeTab().modelId = 'stale';
  await sendChatMessage('q');
  assert.equal(gotBody.model_id, '');
});

test('a 400 for a chosen model resets to the default, refreshes the picker and hints', async () => {
  let modelFetches = 0;
  global.fetch = async (url) => {
    if (url === '/chat') return { ok: false, status: 400, text: async () => 'model not available\n' };
    if (url === '/chat/models') {
      modelFetches++;
      // The load-time fetch still offers 'big'; the refresh after the 400 no longer does.
      return { ok: true, json: async () => (modelFetches === 1 ? twoModels() : [{ id: '', name: 'Default (llama-3)', default: true }]) };
    }
    return { ok: false, status: 404, json: async () => ({}), text: async () => '' };
  };
  const { sendChatMessage, activeTab, renderModelSelectOptions } = loadFixture();
  renderModelSelectOptions(twoModels());
  activeTab().modelId = 'big';
  await sendChatMessage('q');
  assert.equal(activeTab().modelId, '');
  assert.equal(modelFetches, 2);
  assert.match(document.getElementById('chat-status').textContent, /no longer available, switched to default/);
});

test('a 400 for a chosen model on a background tab leaves the status line alone', async () => {
  global.fetch = async (url) => {
    if (url === '/chat') return { ok: false, status: 400, text: async () => 'model not available\n' };
    if (url === '/chat/models') return { ok: true, json: async () => twoModels() };
    return { ok: false, status: 404, json: async () => ({}), text: async () => '' };
  };
  const { sendChatMessage, activeTab, newChatTab, renderModelSelectOptions } = loadFixture();
  renderModelSelectOptions(twoModels());
  const first = activeTab();
  first.modelId = 'big';
  const pending = sendChatMessage('q');
  newChatTab();
  await pending;
  assert.equal(first.modelId, '');
});

test('forkActiveTab carries over modelId', async () => {
  global.fetch = async () => ({ ok: true, json: async () => ({ answer: 'a' }) });
  const { forkActiveTab, activeTab } = loadFixture();
  activeTab().modelId = 'big';
  assert.equal(forkActiveTab().modelId, 'big');
});

test('export/import round trips model_id and defaults to empty', () => {
  const { serializeTab, deserializeTab, importTabFromJSON, activeTab } = loadFixture();
  const parsed = deserializeTab(serializeTab({ title: 't', history: [], agentId: '', modelId: 'big' }));
  assert.equal(parsed.modelId, 'big');
  assert.equal(JSON.parse(serializeTab({ title: 't', history: [] })).model_id, '');
  assert.equal(deserializeTab(JSON.stringify({ history: [] })).modelId, '');
  importTabFromJSON(JSON.stringify({ title: 'I', history: [], model_id: 'big' }));
  assert.equal(activeTab().modelId, 'big');
});

test('loadPersistedChats restores model_id', async () => {
  global.fetch = async (url) => {
    if (url === '/account/api/chats') {
      return { ok: true, json: async () => [{ id: 'c1', title: 'T', model_id: 'big', history: [] }, { id: 'c2', title: 'U', history: [] }] };
    }
    if (url === '/chat/models') return { ok: true, json: async () => twoModels() };
    return { ok: true, json: async () => [] };
  };
  const { loadPersistedChats, tabs } = loadFixture();
  await loadPersistedChats();
  assert.equal(tabs[0].modelId, 'big');
  assert.equal(tabs[1].modelId, '');
});

test('choosing a model tells the user it loads on the next message', () => {
  global.fetch = async () => ({ ok: true, json: async () => ({}) });
  const { renderModelSelectOptions } = loadFixture();
  renderModelSelectOptions(twoModels());
  modelSelect().value = 'big';
  modelSelect().dispatchEvent(new window.Event('change'));
  assert.match(document.getElementById('chat-status').textContent, /loads when you send your next message/);
});

test('a slow /chat reply shows the model-reload hint, cleared once the answer arrives', async () => {
  let release;
  global.fetch = (url) => {
    if (url !== '/chat') return Promise.resolve({ ok: true, json: async () => ({}) });
    return new Promise((resolve) => { release = () => resolve({ ok: true, json: async () => ({ answer: 'late' }) }); });
  };
  const realSetTimeout = global.setTimeout;
  const timers = [];
  global.setTimeout = (fn, ms) => { timers.push([fn, ms]); return timers.length; };
  try {
    const { sendChatMessage } = loadFixture();
    const pending = sendChatMessage('q');
    const hint = timers.find((t) => t[1] === 8000);
    assert.ok(hint, 'a reload-hint timer is armed');
    hint[0]();
    assert.match(document.getElementById('chat-status').textContent, /may be reloading/);
    release();
    await pending;
    assert.equal(document.getElementById('chat-status').textContent, '');
  } finally {
    global.setTimeout = realSetTimeout;
  }
});

test('the reload hint does not overwrite the status when the tab is no longer visible', async () => {
  let release;
  global.fetch = (url) => {
    if (url !== '/chat') return Promise.resolve({ ok: true, json: async () => ({}) });
    return new Promise((resolve) => { release = () => resolve({ ok: true, json: async () => ({ answer: 'late' }) }); });
  };
  const realSetTimeout = global.setTimeout;
  const timers = [];
  global.setTimeout = (fn, ms) => { timers.push([fn, ms]); return timers.length; };
  try {
    const { sendChatMessage, newChatTab } = loadFixture();
    const pending = sendChatMessage('q');
    newChatTab();
    document.getElementById('chat-status').textContent = 'other tab';
    timers.find((t) => t[1] === 8000)[0]();
    assert.equal(document.getElementById('chat-status').textContent, 'other tab');
    release();
    await pending;
  } finally {
    global.setTimeout = realSetTimeout;
  }
});

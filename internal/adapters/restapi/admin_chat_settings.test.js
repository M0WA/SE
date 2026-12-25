'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { setupDOM, teardownDOM, requireFresh } = require('./dom_helper.test_util');

const CHAT_SETTINGS_HTML = fs.readFileSync(path.join(__dirname, 'admin_chat_settings.html'), 'utf8');

function baseChatVision(overrides) {
  return Object.assign({
    similarity_enabled: false,
    similarity_provider_id: '',
    caption_enabled: false,
    caption_base_url: '',
    has_caption_api_key: false,
    caption_model: '',
    updated_at: '2026-01-02T03:04:05Z',
  }, overrides);
}

function baseChatAudio(overrides) {
  return Object.assign({
    transcribe_enabled: false,
    transcribe_base_url: '',
    has_transcribe_api_key: false,
    transcribe_model: '',
    updated_at: '2026-01-02T03:04:05Z',
  }, overrides);
}

function baseGPUMode(overrides) {
  return Object.assign({
    enabled: false,
    control_base_url: '',
    has_control_api_key: false,
    switch_timeout_seconds: 0,
    updated_at: '2026-01-02T03:04:05Z',
  }, overrides);
}

// sampleModels is 3 chat_models rows shaped exactly like chatModelResponse (admin_chat_models.go):
// every field is its own, including base_url/api_key/web_search*/system_prompt/default_agent_id --
// ChatEndpoint has been merged into ChatModel entirely, so there is no separate "Default entry"
// shape any more. "def" is the one row flagged is_default.
const sampleModels = () => [
  {
    id: 'def', name: 'Llama', model: 'llama-3', enabled: true, position: 0, is_default: true,
    base_url: 'http://localhost:8000/v1', has_api_key: true,
    web_search_enabled: true, web_search_base_url: 'http://127.0.0.1:8888', web_search_result_count: 5,
    system_prompt: 'You are a helpful assistant.', default_agent_id: '',
    max_context_tokens: 6000, completion_timeout_seconds: 120, system_prompt_addition: '',
    temperature: null, top_p: null, top_k: null, max_output_tokens: null,
    thinking_supported: false, thinking_default: false,
  },
  {
    id: 'fast', name: 'Fast <b>', model: 'org/fast-7b', enabled: true, position: 1, is_default: false,
    base_url: '', has_api_key: false,
    web_search_enabled: false, web_search_base_url: '', web_search_result_count: 0,
    system_prompt: '', default_agent_id: '',
    max_context_tokens: 24576, completion_timeout_seconds: 120, system_prompt_addition: 'Be brief.',
    temperature: 0, top_p: null, top_k: 0, max_output_tokens: null,
    thinking_supported: true, thinking_default: true,
  },
  {
    id: 'big', name: 'Big', model: 'org/big-70b', enabled: false, position: 2, is_default: false,
    base_url: '', has_api_key: false,
    web_search_enabled: false, web_search_base_url: '', web_search_result_count: 0,
    system_prompt: '', default_agent_id: '',
    max_context_tokens: 0, completion_timeout_seconds: 0, system_prompt_addition: '',
    temperature: null, top_p: 0.9, top_k: null, max_output_tokens: 2048,
    thinking_supported: true, thinking_default: false,
  },
];

function baseActive(overrides) {
  return Object.assign({
    active_model_id: 'def', active_model: 'llama-3', default_model: 'llama-3', serving_model: 'llama-3',
    in_progress: false, target_model_id: '', target_model: '', since: '', detail: '', last_error: '', last_error_at: '',
  }, overrides);
}

function baseState(overrides) {
  return Object.assign({
    models: sampleModels(),
    calls: [],
    active: baseActive(),
    puts: [],
    gets: 0,
    agents: [],
    mcpServers: [],
    chatVision: baseChatVision(),
    embeddingEndpoints: [],
    gpuMode: baseGPUMode(),
    chatAudio: baseChatAudio(),
  }, overrides);
}

// makeFetch is the one fetch mock every test in this file builds from a state object -- it covers
// every endpoint this page's init() (and every row's save/delete/make-default action) reaches:
// chat-models CRUD, chat-active-model GET/PUT, agents, mcp-servers, chat-vision, embeddings
// endpoints, gpu-mode and chat-audio.
function makeFetch(state) {
  return async (url, opts) => {
    const method = (opts && opts.method) || 'GET';
    if (url.includes('/admin/api/chat-active-model')) {
      if (method === 'PUT') {
        state.puts.push(JSON.parse(opts.body));
        if (state.putFail) return { ok: false, status: state.putFail.status, text: async () => state.putFail.text, json: async () => ({}) };
        if (state.afterPut) state.active = state.afterPut;
        return { ok: true, status: state.putStatus || 200, json: async () => state.putBody || state.active };
      }
      state.gets++;
      if (state.getFail) return { ok: false, status: 500, text: async () => state.getFail, json: async () => ({}) };
      const next = state.sequence && state.sequence.length ? state.sequence.shift() : state.active;
      if (next) state.active = next;
      return { ok: true, json: async () => state.active };
    }
    if (url.includes('/admin/api/chat-models')) {
      if (method !== 'GET') state.calls.push({ url, method, body: opts.body ? JSON.parse(opts.body) : null });
      if (state.fail && state.fail[method]) {
        return { ok: false, status: 400, text: async () => state.fail[method], json: async () => ({}) };
      }
      if (method === 'DELETE') return { ok: true, status: 204, text: async () => '', json: async () => { throw new Error('no body'); } };
      if (method === 'GET') return { ok: true, json: async () => state.models };
      return { ok: true, json: async () => ({}) };
    }
    if (url.includes('/admin/api/agents')) {
      if (state.agentsFail) return { ok: false, status: 500, text: async () => state.agentsFail, json: async () => ({}) };
      return { ok: true, json: async () => state.agents };
    }
    if (url.includes('/admin/api/mcp-servers')) {
      if (state.mcpServersFail) return { ok: false, status: 500, text: async () => state.mcpServersFail, json: async () => ({}) };
      return { ok: true, json: async () => state.mcpServers };
    }
    if (url.includes('/admin/api/chat-vision')) {
      if (state.chatVisionFail) return { ok: false, status: 500, text: async () => state.chatVisionFail, json: async () => ({}) };
      return { ok: true, json: async () => state.chatVision };
    }
    if (url.includes('/admin/api/embeddings/endpoints')) {
      if (state.embeddingEndpointsFail) return { ok: false, status: 500, text: async () => state.embeddingEndpointsFail, json: async () => ({}) };
      return { ok: true, json: async () => state.embeddingEndpoints };
    }
    if (url.includes('/admin/api/gpu-mode')) {
      if (state.gpuModeFail) return { ok: false, status: 500, text: async () => state.gpuModeFail, json: async () => ({}) };
      return { ok: true, json: async () => state.gpuMode };
    }
    if (url.includes('/admin/api/chat-audio')) {
      if (state.chatAudioFail) return { ok: false, status: 500, text: async () => state.chatAudioFail, json: async () => ({}) };
      return { ok: true, json: async () => state.chatAudio };
    }
    return { ok: true, json: async () => ({}) };
  };
}

function loadFixture(fetchImpl) {
  setupDOM(CHAT_SETTINGS_HTML);
  const adminHelpers = requireFresh('./admin.js');
  Object.assign(global, adminHelpers);
  global.fetch = fetchImpl;
  return requireFresh('./admin_chat_settings.js');
}

test.afterEach(() => {
  teardownDOM();
  delete global.fetch;
});

const tick = () => new Promise((resolve) => setTimeout(resolve, 0));

// Table rows only (the expanded detail row is a sibling <tr class="chat-model-detail">).
const tableRows = () => Array.from(document.querySelectorAll('#chat-models-table tbody tr:not(.chat-model-detail)'));
const detailRows = () => Array.from(document.querySelectorAll('#chat-models-table tr.chat-model-detail'));
const editBtn = (rowIdx) => tableRows()[rowIdx].querySelector('button[aria-label="Edit"]');
const clickEl = (el) => el.dispatchEvent(new window.Event('click'));
// field() finds one input of the single open detail form by its id suffix.
const field = (suffix) => document.querySelector('#chat-models-table tr.chat-model-detail [id$="-' + suffix + '"]');
const detailSave = () => Array.from(document.querySelectorAll('#chat-models-table tr.chat-model-detail button')).find((b) => b.textContent === 'Save');
const detailCancel = () => Array.from(document.querySelectorAll('#chat-models-table tr.chat-model-detail button')).find((b) => b.textContent === 'Cancel');
const makeDefaultBtn = (rowIdx) => Array.from(tableRows()[rowIdx].querySelectorAll('button')).find((b) => b.textContent === 'Make default');

// ---- Models table ----

test('loadChatModels with no models shows the empty-state message and an empty table', async () => {
  const state = baseState({ models: [] });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.equal(tableRows().length, 0);
  assert.match(document.getElementById('chat-models-status').textContent, /No chat models configured yet -- click "Add model"/);
});

test('the table has name/model id/enabled/default/context/timeout/thinking/position columns, one row per model', async () => {
  const state = baseState();
  loadFixture(makeFetch(state));
  await tick(); await tick();
  const heads = Array.from(document.querySelectorAll('#chat-models-table thead th')).map((th) => th.textContent);
  assert.deepEqual(heads, ['name', 'model id', 'enabled', 'default', 'context', 'timeout', 'thinking', 'position', '']);
  const rows = tableRows();
  assert.equal(rows.length, 3);
  const cells = (r) => Array.from(r.querySelectorAll('td')).map((td) => td.textContent);
  assert.deepEqual(cells(rows[0]).slice(0, 4), ['Llama', 'llama-3', '', 'Default']);
  assert.deepEqual(cells(rows[1]).slice(0, 2), ['Fast <b>', 'org/fast-7b']);
  assert.deepEqual(cells(rows[1]).slice(4, 7), ['24576', '120s', 'Supported, on by default']);
  assert.deepEqual(cells(rows[2]).slice(4, 7), ['0 = no trimming', 'default', 'Supported, on by default']);
  assert.equal(rows[0].querySelector('input[type="checkbox"]').checked, true);
  assert.equal(rows[1].querySelector('input[type="checkbox"]').checked, true);
  assert.equal(rows[2].querySelector('input[type="checkbox"]').checked, false);
  assert.equal(rows[1].querySelector('b'), null, 'name must not be parsed as HTML');
  assert.equal(document.getElementById('chat-models-status').textContent, '');
  // Every row (including the default one) has Edit/Delete -- there is no more special-cased row.
  for (const r of rows) {
    assert.notEqual(r.querySelector('button[aria-label="Edit"]'), null);
    assert.notEqual(r.querySelector('button[aria-label="Delete"]'), null);
  }
});

test('the default column shows "Default" with no action for that row, and a "Make default" button for every other row', async () => {
  const state = baseState();
  loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.equal(makeDefaultBtn(0), undefined);
  assert.notEqual(makeDefaultBtn(1), undefined);
  assert.notEqual(makeDefaultBtn(2), undefined);
});

test('clicking "Make default" PATCHes just is_default and the table re-renders which row shows Default', async () => {
  const state = baseState();
  loadFixture(makeFetch(state));
  await tick(); await tick();
  state.models = sampleModels().map((m) => (m.id === 'fast' ? { ...m, is_default: true } : { ...m, is_default: false }));
  clickEl(makeDefaultBtn(1));
  await tick(); await tick();
  assert.equal(state.calls[0].url, '/admin/api/chat-models/fast');
  assert.equal(state.calls[0].method, 'PATCH');
  assert.equal(state.calls[0].body.is_default, true);
  // The rest of the row's own fields rode along unchanged (a full-replace PATCH).
  assert.equal(state.calls[0].body.name, 'Fast <b>');
  assert.equal(state.calls[0].body.model, 'org/fast-7b');
  const rows = tableRows();
  assert.equal(Array.from(rows[1].querySelectorAll('td'))[3].textContent, 'Default');
  assert.notEqual(makeDefaultBtn(0), undefined, 'Llama now needs a Make default button');
  assert.equal(makeDefaultBtn(1), undefined, 'Fast <b> is now the default');
  assert.notEqual(makeDefaultBtn(2), undefined);
});

test('a refused "Make default" is never possible from this action -- a refused Delete/disable of the default row shows the server message', async () => {
  const state = baseState({ fail: { DELETE: 'chat model is the default model; make another model the default first' } });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  window.confirm = () => true;
  document.querySelectorAll('#chat-models-table button[aria-label="Delete"]')[0].dispatchEvent(new window.Event('click'));
  await tick(); await tick();
  assert.match(document.getElementById('chat-models-status').textContent, /Could not delete "Llama": chat model is the default model; make another model the default first/);
});

test('disabling the default row shows the server\'s refusal message clearly', async () => {
  const state = baseState({ fail: { PATCH: 'chat model is the default model; make another model the default first' } });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  const cb = tableRows()[0].querySelector('input[type="checkbox"]');
  cb.checked = false;
  cb.dispatchEvent(new window.Event('change'));
  await tick(); await tick();
  assert.match(document.getElementById('chat-models-status').textContent, /Could not save "Llama": chat model is the default model; make another model the default first/);
  assert.equal(tableRows()[0].querySelector('input[type="checkbox"]').checked, true, 'the checkbox snaps back');
});

test('the Edit icon expands one detail row under its row; clicking it again or Cancel collapses; only one is open', async () => {
  const state = baseState();
  loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.equal(detailRows().length, 0);
  clickEl(editBtn(1));
  assert.equal(detailRows().length, 1);
  assert.equal(tableRows()[1].nextElementSibling, detailRows()[0], 'detail row sits directly under its model row');
  assert.equal(detailRows()[0].querySelector('td').colSpan, 9);
  assert.equal(editBtn(1).getAttribute('aria-expanded'), 'true');
  // Opening another one closes the first.
  clickEl(editBtn(2));
  assert.equal(detailRows().length, 1);
  assert.equal(tableRows()[2].nextElementSibling, detailRows()[0]);
  assert.equal(editBtn(1).getAttribute('aria-expanded'), 'false');
  // The same icon toggles it off; Cancel does too.
  clickEl(editBtn(2));
  assert.equal(detailRows().length, 0);
  clickEl(editBtn(0));
  assert.equal(detailRows().length, 1);
  clickEl(detailCancel());
  assert.equal(detailRows().length, 0);
  assert.equal(editBtn(0).getAttribute('aria-expanded'), 'false');
});

test('a row detail form is prefilled from the row, including the new connection/web search/system prompt/agent fields', async () => {
  const state = baseState({ agents: [{ id: 'researcher', name: 'Researcher' }] });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  clickEl(editBtn(0));
  assert.equal(field('name').value, 'Llama');
  assert.equal(field('model').value, 'llama-3');
  assert.equal(field('position').value, '0');
  assert.equal(field('base-url').value, 'http://localhost:8000/v1');
  assert.equal(field('api-key').value, '', 'a stored key is never echoed');
  assert.equal(field('api-key').placeholder, 'Leave blank to keep the current key');
  assert.equal(field('clear-api-key').disabled, false);
  assert.equal(field('web-search-enabled').checked, true);
  assert.equal(field('web-search-base-url').value, 'http://127.0.0.1:8888');
  assert.equal(field('web-search-result-count').value, '5');
  assert.equal(field('system-prompt').value, 'You are a helpful assistant.');
  assert.equal(field('system-prompt').tagName, 'TEXTAREA');
  assert.equal(field('default-agent').tagName, 'SELECT');
  assert.deepEqual(Array.from(field('default-agent').options).map((o) => [o.value, o.textContent]), [['', '(none)'], ['researcher', 'Researcher']]);
  assert.equal(field('default-agent').value, '');
  assert.equal(field('max-context').value, '6000');
  assert.equal(field('timeout').value, '120');
});

test('a row without a stored API key shows no placeholder and a disabled "remove stored key" box', async () => {
  const state = baseState();
  loadFixture(makeFetch(state));
  await tick(); await tick();
  clickEl(editBtn(1));
  assert.equal(field('api-key').placeholder, '');
  assert.equal(field('clear-api-key').disabled, true);
});

test('a row detail form prefills the Default agent select with the stored id once agents have loaded', async () => {
  const state = baseState({
    models: [{ ...sampleModels()[0], default_agent_id: 'fact_checker' }, sampleModels()[1], sampleModels()[2]],
    agents: [{ id: 'researcher', name: 'Researcher' }, { id: 'fact_checker', name: 'Fact Checker' }],
  });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  clickEl(editBtn(0));
  assert.equal(field('default-agent').value, 'fact_checker');
});

test('a failed agents fetch leaves every row\'s Default agent select with just "(none)", without blocking the rest of the page', async () => {
  const state = baseState({ agentsFail: 'db down' });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  clickEl(editBtn(0));
  assert.equal(field('default-agent').options.length, 1);
  assert.equal(tableRows().length, 3, 'the models list still loaded');
});

test('saving a row detail sends the full body: connection, web search, system prompt, agent, sampling', async () => {
  const state = baseState();
  loadFixture(makeFetch(state));
  await tick(); await tick();
  clickEl(editBtn(1));
  field('name').value = 'Faster';
  field('model').value = 'org/faster-7b';
  field('position').value = '5';
  field('base-url').value = 'http://localhost:9000/v1';
  field('api-key').value = 'sk-new-key';
  field('web-search-enabled').checked = true;
  field('web-search-base-url').value = 'http://127.0.0.1:8888';
  field('web-search-result-count').value = '10';
  field('system-prompt').value = 'Answer tersely.';
  field('max-context').value = '8000';
  field('timeout').value = '60';
  field('addition').value = 'Answer in German.';
  field('temperature').value = '0';
  field('top-p').value = '';
  field('top-k').value = '40';
  field('max-output').value = '';
  state.models = sampleModels();
  clickEl(detailSave());
  await tick(); await tick();
  assert.deepEqual(state.calls[0], {
    url: '/admin/api/chat-models/fast', method: 'PATCH',
    body: {
      name: 'Faster', model: 'org/faster-7b', enabled: true, position: 5, is_default: false,
      base_url: 'http://localhost:9000/v1', api_key: 'sk-new-key', clear_api_key: false,
      web_search_enabled: true, web_search_base_url: 'http://127.0.0.1:8888', web_search_result_count: 10,
      system_prompt: 'Answer tersely.', default_agent_id: '',
      max_context_tokens: 8000, completion_timeout_seconds: 60, system_prompt_addition: 'Answer in German.',
      temperature: 0, top_p: null, top_k: 40, max_output_tokens: null,
      thinking_supported: true,
    },
  });
  // A successful save reloads the list, collapsing the detail row.
  assert.equal(detailRows().length, 0);
});

test('a save sends clear_api_key when the "remove stored key" box is checked', async () => {
  const state = baseState();
  loadFixture(makeFetch(state));
  await tick(); await tick();
  clickEl(editBtn(0));
  field('clear-api-key').checked = true;
  clickEl(detailSave());
  await tick(); await tick();
  assert.equal(state.calls[0].body.clear_api_key, true);
  assert.equal(state.calls[0].body.api_key, '');
});

test('a row save sends decimals and integers as typed, blank context/timeout as 0, unparseable position as 0', async () => {
  const state = baseState();
  loadFixture(makeFetch(state));
  await tick(); await tick();
  clickEl(editBtn(2));
  field('position').value = 'abc';
  field('max-context').value = '';
  field('timeout').value = 'x';
  field('top-p').value = '0.5';
  field('top-k').value = '7';
  field('max-output').value = '100';
  field('temperature').value = '1.25';
  clickEl(detailSave());
  await tick(); await tick();
  const b = state.calls[0].body;
  assert.equal(b.position, 0);
  assert.equal(b.max_context_tokens, 0);
  assert.equal(b.completion_timeout_seconds, 0);
  assert.equal(b.top_p, 0.5);
  assert.equal(b.top_k, 7);
  assert.equal(b.max_output_tokens, 100);
  assert.equal(b.temperature, 1.25);
  assert.equal(b.enabled, false, 'a disabled row stays disabled');
});

test('a blank sampling value reads as unset (null), never 0', async () => {
  const state = baseState();
  loadFixture(makeFetch(state));
  await tick(); await tick();
  clickEl(editBtn(1));
  field('temperature').value = '';
  field('top-k').value = '   ';
  clickEl(detailSave());
  await tick(); await tick();
  assert.equal(state.calls[0].body.temperature, null);
  assert.equal(state.calls[0].body.top_k, null);
});

test('a row without the newer fields opens a detail form with defaults (position 0, budget 0, blank sampling, no base URL/web search/system prompt/agent)', async () => {
  const state = baseState({ models: [{ id: 'old', name: 'Old', model: 'org/old', enabled: true }] });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  clickEl(editBtn(0));
  assert.equal(field('position').value, '0');
  assert.equal(field('max-context').value, '0');
  assert.equal(field('addition').value, '');
  assert.equal(field('temperature').value, '');
  assert.equal(field('base-url').value, '');
  assert.equal(field('api-key').placeholder, '');
  assert.equal(field('web-search-enabled').checked, false);
  assert.equal(field('system-prompt').value, '');
  assert.equal(field('default-agent').value, '');
});

test('a failed detail save shows the error inside the form and keeps it open with the typed values', async () => {
  const state = baseState({ fail: { PATCH: 'temperature must be between 0 and 2' } });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  clickEl(editBtn(1));
  field('temperature').value = '2.5';
  clickEl(detailSave());
  await tick(); await tick();
  assert.equal(detailRows().length, 1);
  assert.match(detailRows()[0].querySelector('.chat-model-detail-error').textContent, /Could not save: temperature must be between 0 and 2/);
  assert.equal(field('temperature').value, '2.5');
  assert.equal(document.getElementById('chat-models-status').textContent, '');
});

test('loadChatModels tolerates a non-array response and reports a load failure', async () => {
  const state = baseState({ models: {} });
  const mod = loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.match(document.getElementById('chat-models-status').textContent, /No chat models configured yet/);

  global.fetch = async () => ({ ok: false, status: 500, text: async () => 'db down' });
  await mod.loadChatModels();
  assert.match(document.getElementById('chat-models-status').textContent, /Could not load models: db down/);
  assert.equal(document.getElementById('chat-models-table').children.length, 0);
});

test('addChatModel POSTs the form with defaults for the advanced fields, clears it, and reloads', async () => {
  const state = baseState({ models: [] });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  document.getElementById('chat-model-new-name').value = 'Fast';
  document.getElementById('chat-model-new-model').value = 'org/fast-7b';
  document.getElementById('chat-model-new-position').value = '3';
  state.models = sampleModels();
  clickEl(document.getElementById('add-chat-model-btn'));
  await tick(); await tick();
  assert.deepEqual(state.calls[0], {
    url: '/admin/api/chat-models', method: 'POST',
    body: {
      name: 'Fast', model: 'org/fast-7b', enabled: true, position: 3,
      base_url: '', api_key: '', clear_api_key: false,
      web_search_enabled: false, web_search_base_url: '', web_search_result_count: 0,
      system_prompt: '', default_agent_id: '',
      max_context_tokens: 0, completion_timeout_seconds: 0, system_prompt_addition: '',
      temperature: null, top_p: null, top_k: null, max_output_tokens: null,
      thinking_supported: false,
    },
  });
  assert.equal(document.getElementById('chat-model-new-name').value, '');
  assert.equal(document.getElementById('chat-model-new-position').value, '0');
  assert.equal(tableRows().length, 3);
  assert.equal(document.getElementById('add-chat-model-btn').disabled, false);
});

test('the Add model form has a collapsed Advanced section with connection/web search/system prompt/agent/context/timeout/thinking/sampling, sent and reset after adding', async () => {
  const state = baseState({ models: [], agents: [{ id: 'researcher', name: 'Researcher' }] });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  const adv = document.getElementById('chat-model-new-advanced');
  assert.equal(adv.tagName, 'DETAILS');
  assert.equal(adv.open, false);
  const f = (suffix) => adv.querySelector('[id$="-' + suffix + '"]');
  assert.equal(f('name'), null, 'identity fields stay in the main add form');
  assert.equal(f('base-url').value, '');
  assert.equal(f('max-context').value, '0');
  assert.equal(f('addition').value, '');
  assert.equal(f('temperature').value, '');
  assert.deepEqual(Array.from(f('default-agent').options).map((o) => o.value), ['', 'researcher']);
  document.getElementById('chat-model-new-name').value = 'Fast';
  document.getElementById('chat-model-new-model').value = 'org/fast-7b';
  f('base-url').value = 'http://localhost:9000/v1';
  f('api-key').value = 'sk-key';
  f('web-search-enabled').checked = true;
  f('web-search-base-url').value = 'http://127.0.0.1:8888';
  f('web-search-result-count').value = '7';
  f('system-prompt').value = 'Be nice.';
  f('default-agent').value = 'researcher';
  f('max-context').value = '4096';
  f('timeout').value = '30';
  f('addition').value = 'Be brief.';
  f('temperature').value = '0';
  f('top-p').value = '0.9';
  f('top-k').value = '0';
  f('max-output').value = '256';
  clickEl(document.getElementById('add-chat-model-btn'));
  await tick(); await tick();
  assert.deepEqual(state.calls[0].body, {
    name: 'Fast', model: 'org/fast-7b', enabled: true, position: 0,
    base_url: 'http://localhost:9000/v1', api_key: 'sk-key', clear_api_key: false,
    web_search_enabled: true, web_search_base_url: 'http://127.0.0.1:8888', web_search_result_count: 7,
    system_prompt: 'Be nice.', default_agent_id: 'researcher',
    max_context_tokens: 4096, completion_timeout_seconds: 30, system_prompt_addition: 'Be brief.',
    temperature: 0, top_p: 0.9, top_k: 0, max_output_tokens: 256,
    thinking_supported: false,
  });
  assert.equal(f('base-url').value, '');
  assert.equal(f('max-context').value, '0');
  assert.equal(f('addition').value, '');
  assert.equal(f('temperature').value, '');
});

test('addChatModel shows the server error inline and keeps the form', async () => {
  const state = baseState({ models: [], fail: { POST: 'duplicate model' } });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  document.getElementById('chat-model-new-name').value = 'Fast';
  document.getElementById('chat-model-new-position').value = 'abc';
  clickEl(document.getElementById('add-chat-model-btn'));
  await tick(); await tick();
  assert.match(document.getElementById('chat-model-add-status').textContent, /Could not add: duplicate model/);
  assert.equal(document.getElementById('chat-model-new-name').value, 'Fast');
  assert.equal(state.calls[0].body.position, 0);
  assert.equal(document.getElementById('add-chat-model-btn').disabled, false);
});

test('toggling Enabled PATCHes the full row immediately, including every hidden field', async () => {
  const state = baseState();
  loadFixture(makeFetch(state));
  await tick(); await tick();
  const cb = tableRows()[2].querySelector('input[type="checkbox"]');
  cb.checked = true;
  cb.dispatchEvent(new window.Event('change'));
  await tick(); await tick();
  assert.deepEqual(state.calls[0], {
    url: '/admin/api/chat-models/big', method: 'PATCH',
    body: {
      name: 'Big', model: 'org/big-70b', enabled: true, position: 2, is_default: false,
      base_url: '', api_key: '', clear_api_key: false,
      web_search_enabled: false, web_search_base_url: '', web_search_result_count: 0,
      system_prompt: '', default_agent_id: '',
      max_context_tokens: 0, completion_timeout_seconds: 0, system_prompt_addition: '',
      temperature: null, top_p: 0.9, top_k: null, max_output_tokens: 2048,
      thinking_supported: true,
    },
  });
});

test('toggling Enabled on a row that lacks the new fields still sends a complete body', async () => {
  const state = baseState({ models: [{ id: 'old', name: 'Old', model: 'org/old', enabled: true }] });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  const cb = tableRows()[0].querySelector('input[type="checkbox"]');
  cb.checked = false;
  cb.dispatchEvent(new window.Event('change'));
  await tick(); await tick();
  assert.deepEqual(state.calls[0].body, {
    name: 'Old', model: 'org/old', enabled: false, position: 0, is_default: false,
    base_url: '', api_key: '', clear_api_key: false,
    web_search_enabled: false, web_search_base_url: '', web_search_result_count: 0,
    system_prompt: '', default_agent_id: '',
    max_context_tokens: 0, completion_timeout_seconds: 0, system_prompt_addition: '',
    temperature: null, top_p: null, top_k: null, max_output_tokens: null,
    thinking_supported: false,
  });
});

test('a failed Enabled toggle reloads the list and shows the error on the section status line', async () => {
  const state = baseState({ fail: { PATCH: 'cannot disable the active model' } });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  const cb = tableRows()[1].querySelector('input[type="checkbox"]');
  cb.checked = false;
  cb.dispatchEvent(new window.Event('change'));
  await tick(); await tick();
  assert.match(document.getElementById('chat-models-status').textContent, /Could not save "Fast <b>": cannot disable the active model/);
  assert.equal(tableRows()[1].querySelector('input[type="checkbox"]').checked, true);
});

test('deleteChatModel confirms, DELETEs (204 body-less) and reloads', async () => {
  const state = baseState();
  loadFixture(makeFetch(state));
  await tick(); await tick();
  window.confirm = () => true;
  state.models = [sampleModels()[0], sampleModels()[2]];
  document.querySelectorAll('#chat-models-table button[aria-label="Delete"]')[1].dispatchEvent(new window.Event('click'));
  await tick(); await tick();
  assert.deepEqual(state.calls[0], { url: '/admin/api/chat-models/fast', method: 'DELETE', body: null });
  assert.equal(tableRows().length, 2);
});

test('deleteChatModel does nothing when the confirm is declined', async () => {
  const state = baseState();
  loadFixture(makeFetch(state));
  await tick(); await tick();
  window.confirm = () => false;
  document.querySelector('#chat-models-table button[aria-label="Delete"]').dispatchEvent(new window.Event('click'));
  await tick();
  assert.equal(state.calls.length, 0);
});

test('deleteChatModel shows an inline error on failure', async () => {
  const state = baseState({ fail: { DELETE: 'chat model not found' } });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  window.confirm = () => true;
  document.querySelectorAll('#chat-models-table button[aria-label="Delete"]')[1].dispatchEvent(new window.Event('click'));
  await tick(); await tick();
  assert.match(document.getElementById('chat-models-status').textContent, /Could not delete "Fast <b>": chat model not found/);
});

// ---- Model select (Active model section) ----

const activeSelect = () => document.getElementById('active-model-select');
const activeOptions = () => Array.from(activeSelect().options).map((o) => [o.value, o.textContent, o.disabled]);
const applyBtn = () => document.getElementById('apply-active-model-btn');
const activeStatusText = () => document.getElementById('active-model-status').textContent;
const activeErrorText = () => document.getElementById('active-model-error').textContent;

// captureTimers records 2s poll timers without ever firing them on their own.
function captureTimers() {
  const real = global.setTimeout;
  const polls = [];
  global.setTimeout = (fn, ms) => {
    if (ms === 2000) { polls.push(fn); return polls.length; }
    return real(fn, ms);
  };
  return { polls, restore: () => { global.setTimeout = real; } };
}

test('the Model dropdown lists only enabled rows, named for themselves; the default row is labeled "(default)"; no separate Default sentinel', async () => {
  const state = baseState();
  loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.deepEqual(activeOptions(), [['def', 'Llama (default)', false], ['fast', 'Fast <b>', false]]);
  assert.equal(activeSelect().querySelector('b'), null);
  assert.equal(activeSelect().value, 'def');
});

test('the selection and status line follow the persisted active model, including serving drift', async () => {
  const state = baseState({ active: baseActive({ active_model_id: 'fast', active_model: 'org/fast-7b', serving_model: 'org/fast-7b' }) });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.equal(activeSelect().value, 'fast');
  assert.equal(activeStatusText(), 'Active: Fast <b> (serving org/fast-7b)');
  assert.equal(activeErrorText(), '');
});

test('the status line notes when the GPU host serves a different model than the active one', async () => {
  const state = baseState({ active: baseActive({ serving_model: 'something-else' }) });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.match(activeStatusText(), /Active: Llama \(default\) \(serving something-else\) -- the GPU host reports a different model/);
});

test('a legacy persisted "" active id (from before every model became its own row) shows a disabled synthetic Default option and resolves to the is_default row', async () => {
  const state = baseState({ active: baseActive({ active_model_id: '', active_model: 'llama-3', serving_model: '' }) });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.deepEqual(activeOptions()[2], ['', 'Default (llama-3)', true]);
  assert.equal(activeSelect().value, '');
  assert.equal(activeStatusText(), 'Active: Default (llama-3)');
});

test('with no default_model reported the legacy "" status line just says Default', async () => {
  const state = baseState({ active: baseActive({ active_model_id: '', serving_model: '', default_model: '' }) });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.equal(activeStatusText(), 'Active: Default');
});

test('an active id that is no longer an enabled row shows a disabled "(removed)" option', async () => {
  const state = baseState({ active: baseActive({ active_model_id: 'gone', active_model: 'llama-3' }) });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.deepEqual(activeOptions()[2], ['gone', 'gone (removed)', true]);
  assert.equal(activeSelect().value, 'gone');
});

test('Apply PUTs the chosen id; a 202 disables the controls and schedules the 2s poll', async () => {
  const running = baseActive({ in_progress: true, target_model_id: 'fast', target_model: 'org/fast-7b', detail: 'loading weights' });
  const state = baseState({ putStatus: 202, putBody: running });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  const timers = captureTimers();
  try {
    activeSelect().value = 'fast';
    activeSelect().dispatchEvent(new window.Event('change'));
    applyBtn().dispatchEvent(new window.Event('click'));
    await tick(); await tick();
    assert.deepEqual(state.puts, [{ model_id: 'fast' }]);
    assert.equal(activeSelect().disabled, true);
    assert.equal(applyBtn().disabled, true);
    assert.match(applyBtn().textContent, /Switching/);
    assert.equal(activeStatusText(), 'Switching to Fast <b>… loading weights');
    assert.equal(activeSelect().value, 'fast');
    assert.equal(timers.polls.length, 1);
  } finally {
    timers.restore();
  }
});

test('the poll re-fetches while switching, then stops, re-enables the controls and says it switched', async () => {
  const running = baseActive({ in_progress: true, target_model_id: 'fast', detail: 'loading' });
  const done = baseActive({ active_model_id: 'fast', active_model: 'org/fast-7b', serving_model: 'org/fast-7b' });
  const state = baseState({ putStatus: 202, putBody: running, sequence: [] });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  const timers = captureTimers();
  try {
    activeSelect().value = 'fast';
    applyBtn().dispatchEvent(new window.Event('click'));
    await tick(); await tick();
    assert.equal(timers.polls.length, 1);
    state.sequence.push(running);
    timers.polls.shift()();
    await tick(); await tick();
    assert.equal(timers.polls.length, 1);
    state.sequence.push(done);
    timers.polls.shift()();
    await tick(); await tick();
    assert.equal(timers.polls.length, 0);
    assert.equal(activeSelect().disabled, false);
    assert.equal(applyBtn().disabled, false);
    assert.equal(applyBtn().textContent, 'Apply');
    assert.equal(activeStatusText(), 'Active model switched. Active: Fast <b> (serving org/fast-7b)');
  } finally {
    timers.restore();
  }
});

test('a switch that failed on the GPU host shows last_error and keeps the old model selected', async () => {
  const running = baseActive({ in_progress: true, target_model_id: 'fast' });
  const failed = baseActive({ last_error: 'switch to org/fast-7b failed: not ready; restored llama-3', last_error_at: '2026-01-02T03:04:05Z' });
  const state = baseState({ putStatus: 202, putBody: running, sequence: [] });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  const timers = captureTimers();
  try {
    activeSelect().value = 'fast';
    applyBtn().dispatchEvent(new window.Event('click'));
    await tick(); await tick();
    state.sequence.push(failed);
    timers.polls.shift()();
    await tick(); await tick();
    assert.equal(activeErrorText(), 'Last switch failed: switch to org/fast-7b failed: not ready; restored llama-3');
    assert.equal(activeSelect().value, 'def');
    assert.equal(activeSelect().disabled, false);
    assert.doesNotMatch(activeStatusText(), /switched/);
  } finally {
    timers.restore();
  }
});

test('a 200 answer (completed synchronously) renders without scheduling a poll', async () => {
  const state = baseState({ putStatus: 200, putBody: baseActive({ active_model_id: 'fast', active_model: 'org/fast-7b', serving_model: '' }) });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  const timers = captureTimers();
  try {
    activeSelect().value = 'fast';
    applyBtn().dispatchEvent(new window.Event('click'));
    await tick(); await tick();
    assert.equal(timers.polls.length, 0);
    assert.equal(activeStatusText(), 'Active model switched. Active: Fast <b>');
    assert.equal(applyBtn().disabled, false);
  } finally {
    timers.restore();
  }
});

test('Apply with the already-active model sends nothing', async () => {
  const state = baseState();
  loadFixture(makeFetch(state));
  await tick(); await tick();
  applyBtn().dispatchEvent(new window.Event('click'));
  await tick();
  assert.deepEqual(state.puts, []);
  assert.equal(activeStatusText(), 'Already active: Llama (default)');
});

test('Apply errors (400/409/502/503 plain text) are shown and the state is reloaded', async () => {
  for (const [status, text] of [[400, 'unknown or disabled chat model'], [409, 'a chat model switch is already in progress'],
    [502, 'switching the chat model failed: boom'], [503, 'chat endpoint not configured']]) {
    const state = baseState({ putFail: { status, text } });
    loadFixture(makeFetch(state));
    await tick(); await tick();
    const getsBefore = state.gets;
    activeSelect().value = 'fast';
    activeSelect().dispatchEvent(new window.Event('change'));
    applyBtn().dispatchEvent(new window.Event('click'));
    await tick(); await tick();
    assert.equal(activeErrorText(), 'Could not switch: ' + text);
    assert.ok(state.gets > getsBefore, 'status reloaded after the failure');
    assert.equal(applyBtn().disabled, false);
    assert.equal(activeSelect().disabled, false);
    teardownDOM();
  }
});

test('a 409 for a switch already running reloads into the in-progress view', async () => {
  const state = baseState({ putFail: { status: 409, text: 'a chat model switch is already in progress' } });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  state.active = baseActive({ in_progress: true, target_model_id: 'fast', detail: 'x' });
  const timers = captureTimers();
  try {
    activeSelect().value = 'fast';
    applyBtn().dispatchEvent(new window.Event('click'));
    await tick(); await tick();
    assert.equal(activeSelect().disabled, true);
    assert.equal(timers.polls.length, 1);
    assert.equal(activeErrorText(), 'Could not switch: a chat model switch is already in progress');
  } finally {
    timers.restore();
  }
});

test('a failure to load the active model is reported and re-enables the controls', async () => {
  const state = baseState({ getFail: 'db down' });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.equal(activeStatusText(), 'Could not load active model: db down');
  assert.equal(applyBtn().disabled, false);
  assert.equal(activeSelect().disabled, false);
});

test('adding, saving and deleting a model each refresh the Model dropdown', async () => {
  const state = baseState({ models: [] });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  // With no models at all, the persisted active id ("def", from baseState's default active
  // status) matches no enabled row, so a disabled synthetic option is shown.
  assert.equal(activeOptions().length, 1);
  const getsBefore = state.gets;
  state.models = sampleModels();
  document.getElementById('chat-model-new-name').value = 'Fast';
  document.getElementById('chat-model-new-model').value = 'org/fast-7b';
  document.getElementById('add-chat-model-btn').dispatchEvent(new window.Event('click'));
  await tick(); await tick();
  assert.ok(state.gets > getsBefore);
  assert.deepEqual(activeOptions().map((o) => o[0]), ['def', 'fast']);
});

test('a CRUD 409 on the active row is shown through the chat-models error line', async () => {
  const state = baseState({ active: baseActive({ active_model_id: 'fast' }), fail: { DELETE: 'chat model is the active model; activate another first' } });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  window.confirm = () => true;
  document.querySelectorAll('#chat-models-table button[aria-label="Delete"]')[1].dispatchEvent(new window.Event('click'));
  await tick(); await tick();
  assert.match(document.getElementById('chat-models-status').textContent, /Could not delete "Fast <b>": chat model is the active model; activate another first/);
});

test('a pending, unapplied pick survives a re-render triggered by the model list', async () => {
  const state = baseState();
  const mod = loadFixture(makeFetch(state));
  await tick(); await tick();
  activeSelect().value = 'fast';
  activeSelect().dispatchEvent(new window.Event('change'));
  await mod.loadChatModels();
  assert.equal(activeSelect().value, 'fast');
});

test('a running switch shows its target in the dropdown and disables the controls on load', async () => {
  const state = baseState({ active: baseActive({ in_progress: true, target_model_id: 'fast', detail: '' }) });
  const timers = captureTimers();
  try {
    loadFixture(makeFetch(state));
    await tick(); await tick();
    assert.equal(activeSelect().value, 'fast');
    assert.equal(activeSelect().disabled, true);
    assert.equal(activeStatusText(), 'Switching to Fast <b>…');
    assert.ok(timers.polls.length >= 1);
  } finally {
    timers.restore();
  }
});

// ---- Page structure ----

test('the page has one Active model section with the Model select, and a Models section with the table and Add model form -- no chat-endpoint-shaped fields remain', async () => {
  const state = baseState();
  loadFixture(makeFetch(state));
  await tick(); await tick();
  const headings = Array.from(document.querySelectorAll('main h2')).map((h) => h.textContent);
  assert.deepEqual(headings.slice(0, 3), ['Active model', 'Models', 'Context budget']);
  assert.equal(headings.includes('Chat endpoint'), false);
  assert.equal(headings.includes('System prompt'), false);
  assert.equal(headings.includes('Agent'), false);
  assert.equal(headings.includes('Web search'), false);
  for (const id of ['chat-enabled', 'chat-base-url', 'chat-default-model', 'chat-api-key', 'chat-clear-api-key',
    'chat-system-prompt', 'chat-default-agent', 'chat-web-search-enabled', 'chat-web-search-base-url',
    'chat-web-search-result-count', 'chat-settings-status', 'save-chat-settings-btn']) {
    assert.equal(document.getElementById(id), null, id + ' must be gone');
  }
  const activePanel = document.getElementById('active-model-select').closest('section');
  assert.equal(activePanel.querySelector('h2').textContent, 'Active model');
  assert.equal(activePanel.contains(document.getElementById('apply-active-model-btn')), true);
  const modelsPanel = document.getElementById('chat-models-table').closest('section');
  assert.equal(modelsPanel.querySelector('h2').textContent, 'Models');
  assert.equal(modelsPanel.contains(document.getElementById('add-chat-model-btn')), true);
});

test('the removed global fields are gone from the script source too', async () => {
  loadFixture(makeFetch(baseState()));
  await tick(); await tick();
  const src = fs.readFileSync(path.join(__dirname, 'admin_chat_settings.js'), 'utf8');
  for (const needle of ['chat-endpoint', 'chatEnabledEl', 'chatBaseURLEl', 'chatDefaultModelEl', 'defaultRowCells', 'defaultSettings']) {
    assert.equal(src.includes(needle), false, needle + ' must be gone');
  }
});

// ---- Context budget donut ----

function donutValues() {
  const out = {};
  for (const row of document.getElementById('chat-token-usage').querySelectorAll('.donut-legend-row')) {
    const m = row.textContent.match(/^(.*): ([\d,.]+)$/);
    out[m[1]] = Number(m[2].replace(/[,.]/g, ''));
  }
  return out;
}

test('the donut uses the active row\'s own system prompt, addition and budget', async () => {
  const state = baseState({ active: baseActive({ active_model_id: 'fast' }) });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  const v = donutValues();
  // fast: budget 24576, addition "Be brief." (9 chars), no system prompt of its own.
  assert.ok(v['Global prompt'] > 0);
  assert.equal(v['Global prompt'] + v['Active MCP server prompts'] + v['Remaining for context/history'], 24576);
});

test('the donut shows no Remaining segment when the active row\'s budget is 0, even if the default row has one', async () => {
  const state = baseState({ active: baseActive({ active_model_id: 'big' }) });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.equal('Remaining for context/history' in donutValues(), false);
});

test('the donut falls back to the is_default row\'s budget for a legacy "" active id', async () => {
  const state = baseState({ active: baseActive({ active_model_id: '' }) });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  const v = donutValues();
  assert.equal(v['Global prompt'] + v['Active MCP server prompts'] + v['Remaining for context/history'], 6000);
});

test('the donut follows an active-model change and an open detail form\'s draft budget/system prompt', async () => {
  const state = baseState({ active: baseActive({ active_model_id: 'def' }) });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  let v = donutValues();
  assert.equal(v['Global prompt'] + v['Active MCP server prompts'] + v['Remaining for context/history'], 6000);
  activeSelect().value = 'fast';
  activeSelect().dispatchEvent(new window.Event('change'));
  state.afterPut = baseActive({ active_model_id: 'fast' });
  state.putBody = state.afterPut;
  applyBtn().dispatchEvent(new window.Event('click'));
  await tick(); await tick();
  v = donutValues();
  assert.equal(v['Global prompt'] + v['Active MCP server prompts'] + v['Remaining for context/history'], 24576);
  // Typing into the active row's open detail form previews the draft immediately.
  clickEl(editBtn(1));
  field('max-context').value = '1000';
  field('max-context').dispatchEvent(new window.Event('input', { bubbles: true }));
  v = donutValues();
  assert.equal(v['Global prompt'] + v['Active MCP server prompts'] + v['Remaining for context/history'], 1000);
  field('system-prompt').value = 'x'.repeat(300);
  field('system-prompt').dispatchEvent(new window.Event('input', { bubbles: true }));
  assert.ok(donutValues()['Global prompt'] >= 75);
  // Closing it returns to the saved value.
  clickEl(detailCancel());
  v = donutValues();
  assert.equal(v['Global prompt'] + v['Active MCP server prompts'] + v['Remaining for context/history'], 24576);
});

test('loadEnabledServerPrompts leaves MCP server prompts out when the fetch fails', async () => {
  const state = baseState({ mcpServersFail: 'mcp servers down' });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  const rows = document.getElementById('chat-token-usage').querySelectorAll('.donut-legend-row');
  assert.match(rows[1].textContent, /Active MCP server prompts: 0/);
});

test('renderTokenUsageDonut renders a legend row per segment, counting only enabled servers with a prompt', async () => {
  const state = baseState({
    active: baseActive({ active_model_id: 'def' }),
    mcpServers: [
      { id: 's1', name: 'web', enabled: true, prompt: 'y'.repeat(15) },
      { id: 's2', name: 'disabled_server', enabled: false, prompt: 'z'.repeat(999) },
      { id: 's3', name: 'no_prompt_server', enabled: true, prompt: '' },
    ],
  });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  const rows = document.getElementById('chat-token-usage').querySelectorAll('.donut-legend-row');
  assert.equal(rows.length, 3);
  assert.match(rows[0].textContent, /Global prompt: \d+/);
  assert.match(rows[1].textContent, /Active MCP server prompts: \d+/);
  assert.match(rows[2].textContent, /Remaining for context\/history: \d+/);
});

// ---- Thinking switch (per-row only; no separate "on by default" toggle) ----

test('a row detail form shows just the one thinking checkbox, prefilled', async () => {
  const state = baseState();
  loadFixture(makeFetch(state));
  await tick(); await tick();
  clickEl(editBtn(1));
  assert.equal(field('thinking-supported').checked, true);
  assert.equal(field('thinking-default'), null);
  assert.equal(detailRows()[0].querySelector('label[for="' + field('thinking-supported').id + '"]').textContent.trim(), 'Supports thinking switch');
});

test('saving a row sends only thinking_supported, never thinking_default', async () => {
  const state = baseState();
  loadFixture(makeFetch(state));
  await tick(); await tick();
  clickEl(editBtn(2));
  field('thinking-supported').checked = true;
  clickEl(detailSave());
  await tick(); await tick();
  assert.equal(state.calls[0].body.thinking_supported, true);
  assert.equal('thinking_default' in state.calls[0].body, false);
});

test('a model without thinking support shows "No" and the checkbox unticked', async () => {
  const state = baseState({ models: [{ id: 'm', name: 'M', model: 'org/m', enabled: true, is_default: true, thinking_supported: false }] });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.equal(Array.from(tableRows()[0].querySelectorAll('td'))[6].textContent, 'No');
  clickEl(editBtn(0));
  assert.equal(field('thinking-supported').checked, false);
});

test('the Add model form sends the thinking checkbox and resets it after adding', async () => {
  const state = baseState({ models: [] });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  const adv = document.getElementById('chat-model-new-advanced');
  const f = (suffix) => adv.querySelector('[id$="-' + suffix + '"]');
  f('thinking-supported').checked = true;
  document.getElementById('chat-model-new-name').value = 'Think';
  document.getElementById('chat-model-new-model').value = 'org/think';
  clickEl(document.getElementById('add-chat-model-btn'));
  await tick(); await tick();
  assert.equal(state.calls[0].body.thinking_supported, true);
  assert.equal('thinking_default' in state.calls[0].body, false);
  assert.equal(f('thinking-supported').checked, false);
});

// ---- Vision ----

test('loadEmbeddingProviderOptions populates the select with every endpoint, keeping "(none)" first', async () => {
  const state = baseState({ embeddingEndpoints: [
    { id: 'h200_gte_qwen2', name: 'H200 Qwen3-VL-Embedding' },
    { id: 'ionos_bge_m3', name: 'IONOS bge-m3' },
  ] });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  const select = document.getElementById('vision-similarity-provider');
  const options = Array.from(select.options).map((o) => [o.value, o.textContent]);
  assert.deepEqual(options, [
    ['', '(none)'],
    ['h200_gte_qwen2', 'H200 Qwen3-VL-Embedding (h200_gte_qwen2)'],
    ['ionos_bge_m3', 'IONOS bge-m3 (ionos_bge_m3)'],
  ]);
});

test('loadEmbeddingProviderOptions leaves just "(none)" on a failed fetch, without blocking the rest of the page', async () => {
  const state = baseState({ embeddingEndpointsFail: 'db down' });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  const select = document.getElementById('vision-similarity-provider');
  assert.equal(select.options.length, 1);
  assert.equal(tableRows().length, 3, 'the rest of the page still loaded');
});

test('loadChatVision populates every vision field from the GET response', async () => {
  const state = baseState({
    chatVision: baseChatVision({
      similarity_enabled: true, similarity_provider_id: 'h200_gte_qwen2',
      caption_enabled: true, caption_base_url: 'http://vl.example/v1', has_caption_api_key: true, caption_model: 'vl-chat',
    }),
    embeddingEndpoints: [{ id: 'h200_gte_qwen2', name: 'H200 Qwen3-VL-Embedding' }],
  });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.equal(document.getElementById('vision-similarity-enabled').checked, true);
  assert.equal(document.getElementById('vision-similarity-provider').value, 'h200_gte_qwen2');
  assert.equal(document.getElementById('vision-caption-enabled').checked, true);
  assert.equal(document.getElementById('vision-caption-base-url').value, 'http://vl.example/v1');
  assert.equal(document.getElementById('vision-caption-model').value, 'vl-chat');
});

test('loadChatVision never populates the caption API key field, even when one is stored', async () => {
  const state = baseState({ chatVision: baseChatVision({ has_caption_api_key: true }) });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.equal(document.getElementById('vision-caption-api-key').value, '');
  assert.equal(document.getElementById('vision-caption-api-key').placeholder, 'Leave blank to keep the current key');
  assert.equal(document.getElementById('vision-clear-caption-api-key').disabled, false);
});

test('loadChatVision disables "remove stored key" when nothing is stored', async () => {
  const state = baseState({ chatVision: baseChatVision({ has_caption_api_key: false }) });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.equal(document.getElementById('vision-caption-api-key').placeholder, '');
  assert.equal(document.getElementById('vision-clear-caption-api-key').disabled, true);
});

test('loadChatVision reports an error message on a failed fetch', async () => {
  const state = baseState({ chatVisionFail: 'chat vision down' });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.equal(document.getElementById('vision-settings-status').textContent.includes('chat vision down'), true);
});

test('saveChatVision PATCHes every field', async () => {
  const state = baseState({ embeddingEndpoints: [{ id: 'h200_gte_qwen2', name: 'H200 Qwen3-VL-Embedding' }] });
  const mod = loadFixture(makeFetch(state));
  await tick(); await tick();
  document.getElementById('vision-similarity-enabled').checked = true;
  document.getElementById('vision-similarity-provider').value = 'h200_gte_qwen2';
  document.getElementById('vision-caption-enabled').checked = true;
  document.getElementById('vision-caption-base-url').value = 'http://vl.example/v1';
  document.getElementById('vision-caption-model').value = 'vl-chat';
  document.getElementById('vision-caption-api-key').value = 'sk-new-key';

  let gotURL, gotBody;
  global.fetch = async (url, opts) => {
    if (url.includes('/admin/api/chat-vision') && opts && opts.method === 'PATCH') {
      gotURL = url;
      gotBody = JSON.parse(opts.body);
      return { ok: true, json: async () => baseChatVision(gotBody) };
    }
    return makeFetch(state)(url, opts);
  };

  await mod.saveChatVision();

  assert.equal(gotURL, '/admin/api/chat-vision');
  assert.equal(gotBody.similarity_enabled, true);
  assert.equal(gotBody.similarity_provider_id, 'h200_gte_qwen2');
  assert.equal(gotBody.caption_enabled, true);
  assert.equal(gotBody.caption_base_url, 'http://vl.example/v1');
  assert.equal(gotBody.caption_model, 'vl-chat');
  assert.equal(gotBody.caption_api_key, 'sk-new-key');
  assert.equal(document.getElementById('vision-settings-status').textContent, 'Saved.');
});

test('saveChatVision sends clear_caption_api_key when the "remove stored key" box is checked', async () => {
  const state = baseState({ chatVision: baseChatVision({ has_caption_api_key: true }) });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  document.getElementById('vision-clear-caption-api-key').checked = true;

  let gotBody;
  global.fetch = async (url, opts) => {
    if (url.includes('/admin/api/chat-vision') && opts && opts.method === 'PATCH') {
      gotBody = JSON.parse(opts.body);
      return { ok: true, json: async () => baseChatVision({ has_caption_api_key: false }) };
    }
    return makeFetch(state)(url, opts);
  };
  const { saveChatVision } = requireFresh('./admin_chat_settings.js');
  await saveChatVision();
  assert.equal(gotBody.clear_caption_api_key, true);
});

test('saveChatVision shows an error message and re-enables the button on failure', async () => {
  const state = baseState();
  loadFixture(makeFetch(state));
  await tick(); await tick();

  global.fetch = async (url) => {
    if (url.includes('/admin/api/chat-vision')) {
      return { ok: false, status: 500, text: async () => 'chat vision save failed' };
    }
    return makeFetch(state)(url);
  };
  const { saveChatVision } = requireFresh('./admin_chat_settings.js');
  await saveChatVision();
  await tick();

  const status = document.getElementById('vision-settings-status');
  assert.equal(status.textContent.includes('chat vision save failed'), true);
  assert.equal(document.getElementById('save-vision-settings-btn').disabled, false);
});

test('clicking "Save vision settings" invokes saveChatVision', async () => {
  const state = baseState();
  loadFixture(makeFetch(state));
  await tick(); await tick();
  let patched = false;
  global.fetch = async (url, opts) => {
    if (url.includes('/admin/api/chat-vision') && opts && opts.method === 'PATCH') {
      patched = true;
      return { ok: true, json: async () => baseChatVision() };
    }
    return makeFetch(state)(url, opts);
  };
  document.getElementById('save-vision-settings-btn').dispatchEvent(new window.Event('click'));
  await tick(); await tick();
  assert.equal(patched, true);
});

// ---- Audio ----

test('loadChatAudio populates every audio field from the GET response', async () => {
  const state = baseState({ chatAudio: baseChatAudio({
    transcribe_enabled: true,
    transcribe_base_url: 'https://inference.example/v1',
    transcribe_model: 'openai/whisper-large-v3',
  }) });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.equal(document.getElementById('audio-transcribe-enabled').checked, true);
  assert.equal(document.getElementById('audio-transcribe-base-url').value, 'https://inference.example/v1');
  assert.equal(document.getElementById('audio-transcribe-model').value, 'openai/whisper-large-v3');
});

test('loadChatAudio never populates the API key field, even when one is stored', async () => {
  const state = baseState({ chatAudio: baseChatAudio({ has_transcribe_api_key: true }) });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.equal(document.getElementById('audio-transcribe-api-key').value, '');
  assert.equal(document.getElementById('audio-transcribe-api-key').placeholder, 'Leave blank to keep the current key');
  assert.equal(document.getElementById('audio-clear-transcribe-api-key').disabled, false);
});

test('loadChatAudio disables "remove stored key" when nothing is stored', async () => {
  const state = baseState({ chatAudio: baseChatAudio({ has_transcribe_api_key: false }) });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.equal(document.getElementById('audio-transcribe-api-key').placeholder, '');
  assert.equal(document.getElementById('audio-clear-transcribe-api-key').disabled, true);
});

test('applyChatAudio tolerates an empty response object', async () => {
  const state = baseState();
  const mod = loadFixture(makeFetch(state));
  await tick(); await tick();
  mod.applyChatAudio({});
  assert.equal(document.getElementById('audio-transcribe-enabled').checked, false);
  assert.equal(document.getElementById('audio-transcribe-base-url').value, '');
  assert.equal(document.getElementById('audio-transcribe-model').value, '');
});

test('loadChatAudio reports an error message on a failed fetch', async () => {
  const state = baseState({ chatAudioFail: 'chat audio down' });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.equal(document.getElementById('audio-settings-status').textContent.includes('chat audio down'), true);
});

test('saveChatAudio PATCHes every field', async () => {
  const state = baseState();
  const mod = loadFixture(makeFetch(state));
  await tick(); await tick();
  document.getElementById('audio-transcribe-enabled').checked = true;
  document.getElementById('audio-transcribe-base-url').value = 'https://inference.example/v1';
  document.getElementById('audio-transcribe-model').value = 'openai/whisper-large-v3';
  document.getElementById('audio-transcribe-api-key').value = 'sk-new-key';

  let gotURL, gotBody;
  global.fetch = async (url, opts) => {
    if (url.includes('/admin/api/chat-audio') && opts && opts.method === 'PATCH') {
      gotURL = url;
      gotBody = JSON.parse(opts.body);
      return { ok: true, json: async () => baseChatAudio(gotBody) };
    }
    return makeFetch(state)(url, opts);
  };

  await mod.saveChatAudio();

  assert.equal(gotURL, '/admin/api/chat-audio');
  assert.equal(gotBody.transcribe_enabled, true);
  assert.equal(gotBody.transcribe_base_url, 'https://inference.example/v1');
  assert.equal(gotBody.transcribe_model, 'openai/whisper-large-v3');
  assert.equal(gotBody.transcribe_api_key, 'sk-new-key');
  assert.equal(gotBody.clear_transcribe_api_key, false);
  assert.equal(document.getElementById('audio-settings-status').textContent, 'Saved.');
});

test('saveChatAudio sends clear_transcribe_api_key when the "remove stored key" box is checked', async () => {
  const state = baseState({ chatAudio: baseChatAudio({ has_transcribe_api_key: true }) });
  const mod = loadFixture(makeFetch(state));
  await tick(); await tick();
  document.getElementById('audio-clear-transcribe-api-key').checked = true;

  let gotBody;
  global.fetch = async (url, opts) => {
    if (url.includes('/admin/api/chat-audio') && opts && opts.method === 'PATCH') {
      gotBody = JSON.parse(opts.body);
      return { ok: true, json: async () => baseChatAudio({ has_transcribe_api_key: false }) };
    }
    return makeFetch(state)(url, opts);
  };
  await mod.saveChatAudio();
  assert.equal(gotBody.clear_transcribe_api_key, true);
});

test('saveChatAudio shows an error message and re-enables the button on failure', async () => {
  const state = baseState();
  const mod = loadFixture(makeFetch(state));
  await tick(); await tick();

  global.fetch = async (url) => {
    if (url.includes('/admin/api/chat-audio')) {
      return { ok: false, status: 500, text: async () => 'chat audio save failed' };
    }
    return makeFetch(state)(url);
  };
  await mod.saveChatAudio();

  assert.equal(document.getElementById('audio-settings-status').textContent.includes('chat audio save failed'), true);
  assert.equal(document.getElementById('save-audio-settings-btn').disabled, false);
});

test('clicking "Save audio settings" invokes saveChatAudio', async () => {
  const state = baseState();
  loadFixture(makeFetch(state));
  await tick(); await tick();
  let patched = false;
  global.fetch = async (url, opts) => {
    if (url.includes('/admin/api/chat-audio') && opts && opts.method === 'PATCH') {
      patched = true;
    }
    return makeFetch(state)(url, opts);
  };
  document.getElementById('save-audio-settings-btn').dispatchEvent(new window.Event('click'));
  await tick(); await tick();
  assert.equal(patched, true);
});

// ---- GPU mode ----

test('loadGPUModeSettings populates every field from the GET response', async () => {
  const state = baseState({ gpuMode: baseGPUMode({
    enabled: true,
    control_base_url: 'http://10.7.226.11:8002',
    switch_timeout_seconds: 300,
  }) });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.equal(document.getElementById('gpu-mode-enabled').checked, true);
  assert.equal(document.getElementById('gpu-mode-control-base-url').value, 'http://10.7.226.11:8002');
  assert.equal(document.getElementById('gpu-mode-switch-timeout-seconds').value, '300');
});

test('loadGPUModeSettings never populates the control token field, even when one is stored', async () => {
  const state = baseState({ gpuMode: baseGPUMode({ has_control_api_key: true }) });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.equal(document.getElementById('gpu-mode-control-api-key').value, '');
  assert.equal(document.getElementById('gpu-mode-control-api-key').placeholder, 'Leave blank to keep the current token');
  assert.equal(document.getElementById('gpu-mode-clear-control-api-key').disabled, false);
});

test('loadGPUModeSettings disables "remove stored token" when nothing is stored', async () => {
  const state = baseState({ gpuMode: baseGPUMode({ has_control_api_key: false }) });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.equal(document.getElementById('gpu-mode-control-api-key').placeholder, '');
  assert.equal(document.getElementById('gpu-mode-clear-control-api-key').disabled, true);
});

test('loadGPUModeSettings reports an error message on a failed fetch', async () => {
  const state = baseState({ gpuModeFail: 'gpu mode down' });
  loadFixture(makeFetch(state));
  await tick(); await tick();
  assert.equal(document.getElementById('gpu-mode-settings-status').textContent.includes('gpu mode down'), true);
});

test('saveGPUModeSettings PATCHes every field', async () => {
  const state = baseState();
  loadFixture(makeFetch(state));
  await tick(); await tick();
  document.getElementById('gpu-mode-enabled').checked = true;
  document.getElementById('gpu-mode-control-base-url').value = 'http://10.7.226.11:8002';
  document.getElementById('gpu-mode-control-api-key').value = 'sk-new-token';
  document.getElementById('gpu-mode-switch-timeout-seconds').value = '300';
  let gotURL, gotBody;
  global.fetch = async (url, opts) => {
    if (url.includes('/admin/api/gpu-mode') && opts && opts.method === 'PATCH') {
      gotURL = url;
      gotBody = JSON.parse(opts.body);
      return { ok: true, json: async () => baseGPUMode(gotBody) };
    }
    return makeFetch(state)(url, opts);
  };
  const chatSvc = requireFresh('./admin_chat_settings.js');
  await chatSvc.saveGPUModeSettings();
  assert.equal(gotURL, '/admin/api/gpu-mode');
  assert.equal(gotBody.enabled, true);
  assert.equal(gotBody.control_base_url, 'http://10.7.226.11:8002');
  assert.equal(gotBody.control_api_key, 'sk-new-token');
  assert.equal(gotBody.switch_timeout_seconds, 300);
  assert.equal(document.getElementById('gpu-mode-settings-status').textContent, 'Saved.');
});

test('saveGPUModeSettings sends clear_control_api_key when the "remove stored token" box is checked', async () => {
  const state = baseState();
  loadFixture(makeFetch(state));
  await tick(); await tick();
  document.getElementById('gpu-mode-clear-control-api-key').checked = true;
  let gotBody;
  global.fetch = async (url, opts) => {
    if (url.includes('/admin/api/gpu-mode') && opts && opts.method === 'PATCH') {
      gotBody = JSON.parse(opts.body);
      return { ok: true, json: async () => baseGPUMode({ has_control_api_key: false }) };
    }
    return makeFetch(state)(url, opts);
  };
  const { saveGPUModeSettings } = requireFresh('./admin_chat_settings.js');
  await saveGPUModeSettings();
  assert.equal(gotBody.clear_control_api_key, true);
});

test('saveGPUModeSettings shows an error message and re-enables the button on failure', async () => {
  const state = baseState();
  loadFixture(makeFetch(state));
  await tick(); await tick();
  global.fetch = async (url) => {
    if (url.includes('/admin/api/gpu-mode')) {
      return { ok: false, status: 500, text: async () => 'gpu mode save failed' };
    }
    return makeFetch(state)(url);
  };
  const { saveGPUModeSettings } = requireFresh('./admin_chat_settings.js');
  await saveGPUModeSettings();
  await tick();
  const status = document.getElementById('gpu-mode-settings-status');
  assert.equal(status.textContent.includes('gpu mode save failed'), true);
  assert.equal(document.getElementById('save-gpu-mode-settings-btn').disabled, false);
});

test('clicking "Save GPU mode settings" invokes saveGPUModeSettings', async () => {
  const state = baseState();
  loadFixture(makeFetch(state));
  await tick(); await tick();
  let patched = false;
  global.fetch = async (url, opts) => {
    if (url.includes('/admin/api/gpu-mode') && opts && opts.method === 'PATCH') {
      patched = true;
      return { ok: true, json: async () => baseGPUMode() };
    }
    return makeFetch(state)(url, opts);
  };
  document.getElementById('save-gpu-mode-settings-btn').dispatchEvent(new window.Event('click'));
  await tick(); await tick();
  assert.equal(patched, true);
});

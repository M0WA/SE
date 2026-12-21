'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { setupDOM, teardownDOM, requireFresh } = require('./dom_helper.test_util');

const CHAT_SETTINGS_HTML = fs.readFileSync(path.join(__dirname, 'admin_chat_settings.html'), 'utf8');

function baseChatEndpoint(overrides) {
  return Object.assign({
    base_url: 'http://localhost:8000/v1',
    has_api_key: true,
    model: 'llama-3',
    enabled: true,
    system_prompt: 'You are a helpful assistant.',
    completion_timeout_seconds: 120,
    max_context_tokens: 6000,
    web_search_enabled: true,
    web_search_base_url: 'http://127.0.0.1:8888',
    web_search_result_count: 5,
    updated_at: '2026-01-02T03:04:05Z',
  }, overrides);
}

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

function baseGPUMode(overrides) {
  return Object.assign({
    enabled: false,
    control_base_url: '',
    has_control_api_key: false,
    switch_timeout_seconds: 0,
    updated_at: '2026-01-02T03:04:05Z',
  }, overrides);
}

function loadFixture(chatEndpoint, fetchImpl, mcpServers, agents, chatVision, embeddingEndpoints, gpuMode) {
  setupDOM(CHAT_SETTINGS_HTML);
  const adminHelpers = requireFresh('./admin.js');
  Object.assign(global, adminHelpers);
  global.fetch = fetchImpl || (async (url) => {
    if (url.includes('/admin/api/chat-endpoint')) {
      return { ok: true, json: async () => chatEndpoint || baseChatEndpoint() };
    }
    if (url.includes('/admin/api/chat-vision')) {
      return { ok: true, json: async () => chatVision || baseChatVision() };
    }
    if (url.includes('/admin/api/gpu-mode')) {
      return { ok: true, json: async () => gpuMode || baseGPUMode() };
    }
    if (url.includes('/admin/api/agents')) {
      return { ok: true, json: async () => agents || [] };
    }
    if (url.includes('/admin/api/mcp-servers')) {
      return { ok: true, json: async () => mcpServers || [] };
    }
    if (url.includes('/admin/api/embeddings/endpoints')) {
      return { ok: true, json: async () => embeddingEndpoints || [] };
    }
    return { ok: true, json: async () => ({}) };
  });
  return requireFresh('./admin_chat_settings.js');
}

test.afterEach(() => {
  teardownDOM();
  delete global.fetch;
});

test('loadChatEndpoint populates every chat field from the GET response', async () => {
  loadFixture();
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(document.getElementById('chat-enabled').checked, true);
  assert.equal(document.getElementById('chat-base-url').value, 'http://localhost:8000/v1');
  assert.equal(document.getElementById('chat-default-model').value, 'llama-3');
  assert.equal(document.getElementById('chat-completion-timeout-seconds').value, '120');
  assert.equal(document.getElementById('chat-system-prompt').value, 'You are a helpful assistant.');
  assert.equal(document.getElementById('chat-max-context-tokens').value, '6000');
  assert.equal(document.getElementById('chat-web-search-enabled').checked, true);
  assert.equal(document.getElementById('chat-web-search-base-url').value, 'http://127.0.0.1:8888');
  assert.equal(document.getElementById('chat-web-search-result-count').value, '5');
});

test('loadAgentOptions populates the select with every agent, keeping "(none)" first', async () => {
  loadFixture(undefined, undefined, undefined, [
    { id: 'researcher', name: 'Researcher' },
    { id: 'fact_checker', name: 'Fact Checker' },
  ]);
  await new Promise((resolve) => setTimeout(resolve, 0));
  const select = document.getElementById('chat-default-agent');
  const options = Array.from(select.options).map((o) => [o.value, o.textContent]);
  assert.deepEqual(options, [
    ['', '(none)'],
    ['researcher', 'Researcher'],
    ['fact_checker', 'Fact Checker'],
  ]);
});

test('loadChatEndpoint selects the stored default_agent_id once options are populated', async () => {
  loadFixture(baseChatEndpoint({ default_agent_id: 'fact_checker' }), undefined, undefined, [
    { id: 'researcher', name: 'Researcher' },
    { id: 'fact_checker', name: 'Fact Checker' },
  ]);
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(document.getElementById('chat-default-agent').value, 'fact_checker');
});

test('loadAgentOptions leaves just "(none)" on a failed fetch, without blocking the rest of the page', async () => {
  loadFixture(baseChatEndpoint(), async (url) => {
    if (url.includes('/admin/api/agents')) return { ok: false, status: 500, text: async () => 'db down' };
    if (url.includes('/admin/api/chat-endpoint')) return { ok: true, json: async () => baseChatEndpoint() };
    return { ok: true, json: async () => [] };
  });
  await new Promise((resolve) => setTimeout(resolve, 0));
  const select = document.getElementById('chat-default-agent');
  assert.equal(select.options.length, 1);
  assert.equal(select.options[0].value, '');
  assert.equal(document.getElementById('chat-base-url').value, 'http://localhost:8000/v1');
});

test('loadAgentOptions clears previously-populated options before repopulating', async () => {
  const { loadAgentOptions } = loadFixture(undefined, undefined, undefined, [{ id: 'researcher', name: 'Researcher' }]);
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(document.getElementById('chat-default-agent').options.length, 2);
  global.fetch = async (url) => {
    if (url.includes('/admin/api/agents')) return { ok: true, json: async () => [] };
    return { ok: true, json: async () => ({}) };
  };
  await loadAgentOptions();
  assert.equal(document.getElementById('chat-default-agent').options.length, 1);
});

test('loadChatEndpoint defaults web search off when nothing is stored', async () => {
  loadFixture(baseChatEndpoint({ web_search_enabled: false, web_search_base_url: '', web_search_result_count: 0 }));
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(document.getElementById('chat-web-search-enabled').checked, false);
  assert.equal(document.getElementById('chat-web-search-base-url').value, '');
  assert.equal(document.getElementById('chat-web-search-result-count').value, '0');
});

test('loadChatEndpoint never populates the API key field, even when one is stored', async () => {
  loadFixture();
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(document.getElementById('chat-api-key').value, '');
  assert.equal(document.getElementById('chat-api-key').placeholder, 'Leave blank to keep the current key');
  assert.equal(document.getElementById('chat-clear-api-key').disabled, false);
});

test('loadChatEndpoint disables "remove stored key" when nothing is stored', async () => {
  loadFixture(baseChatEndpoint({ has_api_key: false }));
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(document.getElementById('chat-api-key').placeholder, '');
  assert.equal(document.getElementById('chat-clear-api-key').disabled, true);
});

test('loadChatEndpoint defaults max-context-tokens to 0 when unset', async () => {
  loadFixture(baseChatEndpoint({ max_context_tokens: 0 }));
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(document.getElementById('chat-max-context-tokens').value, '0');
});

test('loadChatEndpoint defaults system prompt to empty when unset', async () => {
  loadFixture(baseChatEndpoint({ system_prompt: '' }));
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(document.getElementById('chat-system-prompt').value, '');
});

test('loadChatEndpoint reports an error message on a failed fetch', async () => {
  loadFixture(undefined, async () => ({ ok: false, status: 500, text: async () => 'chat endpoint down' }));
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(document.getElementById('chat-settings-status').textContent.includes('chat endpoint down'), true);
});

test('saveChatEndpoint PATCHes every field, including max_context_tokens', async () => {
  loadFixture();
  await new Promise((resolve) => setTimeout(resolve, 0));
  document.getElementById('chat-enabled').checked = true;
  document.getElementById('chat-base-url').value = 'http://localhost:9000/v1';
  document.getElementById('chat-default-model').value = 'gpt-oss';
  document.getElementById('chat-completion-timeout-seconds').value = '240';
  document.getElementById('chat-api-key').value = 'sk-new-key';
  document.getElementById('chat-system-prompt').value = 'Answer tersely.';
  document.getElementById('chat-max-context-tokens').value = '8000';
  document.getElementById('chat-web-search-enabled').checked = true;
  document.getElementById('chat-web-search-base-url').value = 'http://127.0.0.1:8888';
  document.getElementById('chat-web-search-result-count').value = '3';

  let gotURL, gotBody;
  global.fetch = async (url, opts) => {
    if (url.includes('/admin/api/chat-endpoint') && opts && opts.method === 'PATCH') {
      gotURL = url;
      gotBody = JSON.parse(opts.body);
      return { ok: true, json: async () => baseChatEndpoint({ base_url: 'http://localhost:9000/v1' }) };
    }
    return { ok: true, json: async () => baseChatEndpoint() };
  };

  const { saveChatEndpoint } = requireFresh('./admin_chat_settings.js');
  await saveChatEndpoint();

  assert.equal(gotURL, '/admin/api/chat-endpoint');
  assert.equal(gotBody.base_url, 'http://localhost:9000/v1');
  assert.equal(gotBody.model, 'gpt-oss');
  assert.equal(gotBody.completion_timeout_seconds, 240);
  assert.equal(gotBody.api_key, 'sk-new-key');
  assert.equal(gotBody.system_prompt, 'Answer tersely.');
  assert.equal(gotBody.max_context_tokens, 8000);
  assert.equal(gotBody.web_search_enabled, true);
  assert.equal(gotBody.web_search_base_url, 'http://127.0.0.1:8888');
  assert.equal(gotBody.web_search_result_count, 3);
  assert.equal(document.getElementById('chat-settings-status').textContent, 'Saved.');
});

// Doesn't re-require the module mid-test (unlike most save tests here) -- loadAgentOptions()
// clears the select synchronously at load, which would race a requireFresh() and wipe a
// just-set value. Reuses the original module's saveChatEndpoint instead (global.fetch is still
// looked up dynamically, so reassigning it still works).
test('saveChatEndpoint includes the selected default_agent_id', async () => {
  const chatSvc = loadFixture(undefined, undefined, undefined, [{ id: 'fact_checker', name: 'Fact Checker' }]);
  await new Promise((resolve) => setTimeout(resolve, 0));
  document.getElementById('chat-default-agent').value = 'fact_checker';

  let gotBody;
  global.fetch = async (url, opts) => {
    if (url.includes('/admin/api/chat-endpoint') && opts && opts.method === 'PATCH') {
      gotBody = JSON.parse(opts.body);
      return { ok: true, json: async () => baseChatEndpoint({ default_agent_id: 'fact_checker' }) };
    }
    return { ok: true, json: async () => baseChatEndpoint() };
  };
  await chatSvc.saveChatEndpoint();
  assert.equal(gotBody.default_agent_id, 'fact_checker');
});

test('saveChatEndpoint sends clear_api_key when the "remove stored key" box is checked', async () => {
  loadFixture();
  await new Promise((resolve) => setTimeout(resolve, 0));
  document.getElementById('chat-clear-api-key').checked = true;

  let gotBody;
  global.fetch = async (url, opts) => {
    if (url.includes('/admin/api/chat-endpoint') && opts && opts.method === 'PATCH') {
      gotBody = JSON.parse(opts.body);
      return { ok: true, json: async () => baseChatEndpoint({ has_api_key: false }) };
    }
    return { ok: true, json: async () => baseChatEndpoint() };
  };
  const { saveChatEndpoint } = requireFresh('./admin_chat_settings.js');
  await saveChatEndpoint();
  assert.equal(gotBody.clear_api_key, true);
});

test('saveChatEndpoint defaults max_context_tokens to 0 for an unparseable value', async () => {
  loadFixture();
  await new Promise((resolve) => setTimeout(resolve, 0));
  document.getElementById('chat-max-context-tokens').value = 'abc';

  let gotBody;
  global.fetch = async (url, opts) => {
    if (url.includes('/admin/api/chat-endpoint') && opts && opts.method === 'PATCH') {
      gotBody = JSON.parse(opts.body);
      return { ok: true, json: async () => baseChatEndpoint() };
    }
    return { ok: true, json: async () => baseChatEndpoint() };
  };
  const { saveChatEndpoint } = requireFresh('./admin_chat_settings.js');
  await saveChatEndpoint();
  assert.equal(gotBody.max_context_tokens, 0);
});

test('saveChatEndpoint defaults completion_timeout_seconds to 0 for an unparseable value', async () => {
  loadFixture();
  await new Promise((resolve) => setTimeout(resolve, 0));
  document.getElementById('chat-completion-timeout-seconds').value = 'abc';

  let gotBody;
  global.fetch = async (url, opts) => {
    if (url.includes('/admin/api/chat-endpoint') && opts && opts.method === 'PATCH') {
      gotBody = JSON.parse(opts.body);
      return { ok: true, json: async () => baseChatEndpoint() };
    }
    return { ok: true, json: async () => baseChatEndpoint() };
  };
  const { saveChatEndpoint } = requireFresh('./admin_chat_settings.js');
  await saveChatEndpoint();
  assert.equal(gotBody.completion_timeout_seconds, 0);
});

test('saveChatEndpoint shows an error message and re-enables the button on failure', async () => {
  loadFixture();
  await new Promise((resolve) => setTimeout(resolve, 0));

  global.fetch = async (url) => {
    if (url.includes('/admin/api/chat-endpoint')) {
      return { ok: false, status: 500, text: async () => 'chat endpoint save failed' };
    }
    return { ok: true, json: async () => baseChatEndpoint() };
  };
  const { saveChatEndpoint } = requireFresh('./admin_chat_settings.js');
  await saveChatEndpoint();
  // requireFresh auto-invokes loadChatEndpoint()/loadEnabledServerPrompts() as a dangling promise
  // -- flush it before teardownDOM deletes global.document, or its tail can fire against a
  // torn-down DOM.
  await new Promise((resolve) => setTimeout(resolve, 0));

  const status = document.getElementById('chat-settings-status');
  assert.equal(status.textContent.includes('chat endpoint save failed'), true);
  assert.equal(document.getElementById('save-chat-settings-btn').disabled, false);
});

test('renderTokenUsageDonut renders a chart and a legend row per segment, including active MCP server prompts', async () => {
  loadFixture(baseChatEndpoint({ system_prompt: 'x'.repeat(30), max_context_tokens: 1000 }), undefined, [
    { id: 's1', name: 'web', enabled: true, prompt: 'y'.repeat(15) },
    { id: 's2', name: 'disabled_server', enabled: false, prompt: 'z'.repeat(999) },
    { id: 's3', name: 'no_prompt_server', enabled: true, prompt: '' },
  ]);
  await new Promise((resolve) => setTimeout(resolve, 0));

  const container = document.getElementById('chat-token-usage');
  assert.equal(container.querySelectorAll('svg.donut-chart').length, 1);
  const rows = container.querySelectorAll('.donut-legend-row');
  // Global prompt, active MCP server prompts (only s1 counts -- s2 is
  // disabled, s3 has no prompt), and "remaining" since max_context_tokens > 0.
  assert.equal(rows.length, 3);
  assert.match(rows[0].textContent, /Global prompt: \d+/);
  assert.match(rows[1].textContent, /Active MCP server prompts: \d+/);
  assert.match(rows[2].textContent, /Remaining for context\/history: \d+/);
});

test('renderTokenUsageDonut omits the "remaining" segment when no max context tokens is configured', async () => {
  loadFixture(baseChatEndpoint({ system_prompt: 'x'.repeat(30), max_context_tokens: 0 }));
  await new Promise((resolve) => setTimeout(resolve, 0));
  const rows = document.getElementById('chat-token-usage').querySelectorAll('.donut-legend-row');
  assert.equal(rows.length, 2);
});

test('editing the system prompt or max context tokens re-renders the donut live', async () => {
  loadFixture(baseChatEndpoint({ system_prompt: '', max_context_tokens: 0 }));
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(document.getElementById('chat-token-usage').querySelectorAll('.donut-legend-row').length, 2);

  document.getElementById('chat-max-context-tokens').value = '500';
  document.getElementById('chat-max-context-tokens').dispatchEvent(new window.Event('input'));
  assert.equal(document.getElementById('chat-token-usage').querySelectorAll('.donut-legend-row').length, 3);

  document.getElementById('chat-system-prompt').value = 'hello';
  document.getElementById('chat-system-prompt').dispatchEvent(new window.Event('input'));
  const globalRow = document.getElementById('chat-token-usage').querySelectorAll('.donut-legend-row')[0];
  assert.match(globalRow.textContent, /Global prompt: [1-9]\d*/);
});

test('renderTokenUsageDonut leaves MCP server prompts out when the servers fetch fails', async () => {
  loadFixture(baseChatEndpoint(), async (url) => {
    if (url.includes('/admin/api/chat-endpoint')) {
      return { ok: true, json: async () => baseChatEndpoint() };
    }
    return { ok: false, status: 500, text: async () => 'mcp servers down' };
  });
  await new Promise((resolve) => setTimeout(resolve, 0));
  const rows = document.getElementById('chat-token-usage').querySelectorAll('.donut-legend-row');
  assert.match(rows[1].textContent, /Active MCP server prompts: 0/);
});

test('clicking "Save chat settings" invokes saveChatEndpoint', async () => {
  loadFixture();
  await new Promise((resolve) => setTimeout(resolve, 0));
  let patched = false;
  global.fetch = async (url, opts) => {
    if (url.includes('/admin/api/chat-endpoint') && opts && opts.method === 'PATCH') {
      patched = true;
      return { ok: true, json: async () => baseChatEndpoint() };
    }
    return { ok: true, json: async () => baseChatEndpoint() };
  };
  document.getElementById('save-chat-settings-btn').dispatchEvent(new window.Event('click'));
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(patched, true);
});

test('loadEmbeddingProviderOptions populates the select with every endpoint, keeping "(none)" first', async () => {
  loadFixture(undefined, undefined, undefined, undefined, undefined, [
    { id: 'h200_gte_qwen2', name: 'H200 Qwen3-VL-Embedding' },
    { id: 'ionos_bge_m3', name: 'IONOS bge-m3' },
  ]);
  await new Promise((resolve) => setTimeout(resolve, 0));
  const select = document.getElementById('vision-similarity-provider');
  const options = Array.from(select.options).map((o) => [o.value, o.textContent]);
  assert.deepEqual(options, [
    ['', '(none)'],
    ['h200_gte_qwen2', 'H200 Qwen3-VL-Embedding (h200_gte_qwen2)'],
    ['ionos_bge_m3', 'IONOS bge-m3 (ionos_bge_m3)'],
  ]);
});

test('loadEmbeddingProviderOptions leaves just "(none)" on a failed fetch, without blocking the rest of the page', async () => {
  loadFixture(baseChatEndpoint(), async (url) => {
    if (url.includes('/admin/api/embeddings/endpoints')) return { ok: false, status: 500, text: async () => 'db down' };
    if (url.includes('/admin/api/chat-endpoint')) return { ok: true, json: async () => baseChatEndpoint() };
    if (url.includes('/admin/api/chat-vision')) return { ok: true, json: async () => baseChatVision() };
    return { ok: true, json: async () => [] };
  });
  await new Promise((resolve) => setTimeout(resolve, 0));
  const select = document.getElementById('vision-similarity-provider');
  assert.equal(select.options.length, 1);
  assert.equal(document.getElementById('chat-base-url').value, 'http://localhost:8000/v1');
});

test('loadChatVision populates every vision field from the GET response', async () => {
  loadFixture(undefined, undefined, undefined, undefined, baseChatVision({
    similarity_enabled: true, similarity_provider_id: 'h200_gte_qwen2',
    caption_enabled: true, caption_base_url: 'http://vl.example/v1', has_caption_api_key: true, caption_model: 'vl-chat',
  }), [{ id: 'h200_gte_qwen2', name: 'H200 Qwen3-VL-Embedding' }]);
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(document.getElementById('vision-similarity-enabled').checked, true);
  assert.equal(document.getElementById('vision-similarity-provider').value, 'h200_gte_qwen2');
  assert.equal(document.getElementById('vision-caption-enabled').checked, true);
  assert.equal(document.getElementById('vision-caption-base-url').value, 'http://vl.example/v1');
  assert.equal(document.getElementById('vision-caption-model').value, 'vl-chat');
});

test('loadChatVision never populates the caption API key field, even when one is stored', async () => {
  loadFixture(undefined, undefined, undefined, undefined, baseChatVision({ has_caption_api_key: true }));
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(document.getElementById('vision-caption-api-key').value, '');
  assert.equal(document.getElementById('vision-caption-api-key').placeholder, 'Leave blank to keep the current key');
  assert.equal(document.getElementById('vision-clear-caption-api-key').disabled, false);
});

test('loadChatVision disables "remove stored key" when nothing is stored', async () => {
  loadFixture(undefined, undefined, undefined, undefined, baseChatVision({ has_caption_api_key: false }));
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(document.getElementById('vision-caption-api-key').placeholder, '');
  assert.equal(document.getElementById('vision-clear-caption-api-key').disabled, true);
});

test('loadChatVision reports an error message on a failed fetch', async () => {
  loadFixture(baseChatEndpoint(), async (url) => {
    if (url.includes('/admin/api/chat-vision')) return { ok: false, status: 500, text: async () => 'chat vision down' };
    if (url.includes('/admin/api/chat-endpoint')) return { ok: true, json: async () => baseChatEndpoint() };
    return { ok: true, json: async () => [] };
  });
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(document.getElementById('vision-settings-status').textContent.includes('chat vision down'), true);
});

// Doesn't re-require the module mid-test (mirrors "saveChatEndpoint includes
// the selected default_agent_id" above) -- loadEmbeddingProviderOptions()
// clears the select synchronously at load, which would race a
// requireFresh() and wipe the just-set provider value. Reuses the
// original module's saveChatVision instead (global.fetch is still looked
// up dynamically, so reassigning it still works).
test('saveChatVision PATCHes every field', async () => {
  const chatSvc = loadFixture(undefined, undefined, undefined, undefined, undefined, [{ id: 'h200_gte_qwen2', name: 'H200 Qwen3-VL-Embedding' }]);
  await new Promise((resolve) => setTimeout(resolve, 0));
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
    return { ok: true, json: async () => baseChatVision() };
  };

  await chatSvc.saveChatVision();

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
  loadFixture();
  await new Promise((resolve) => setTimeout(resolve, 0));
  document.getElementById('vision-clear-caption-api-key').checked = true;

  let gotBody;
  global.fetch = async (url, opts) => {
    if (url.includes('/admin/api/chat-vision') && opts && opts.method === 'PATCH') {
      gotBody = JSON.parse(opts.body);
      return { ok: true, json: async () => baseChatVision({ has_caption_api_key: false }) };
    }
    return { ok: true, json: async () => baseChatVision() };
  };
  const { saveChatVision } = requireFresh('./admin_chat_settings.js');
  await saveChatVision();
  assert.equal(gotBody.clear_caption_api_key, true);
});

test('saveChatVision shows an error message and re-enables the button on failure', async () => {
  loadFixture();
  await new Promise((resolve) => setTimeout(resolve, 0));

  global.fetch = async (url) => {
    if (url.includes('/admin/api/chat-vision')) {
      return { ok: false, status: 500, text: async () => 'chat vision save failed' };
    }
    return { ok: true, json: async () => baseChatVision() };
  };
  const { saveChatVision } = requireFresh('./admin_chat_settings.js');
  await saveChatVision();
  await new Promise((resolve) => setTimeout(resolve, 0));

  const status = document.getElementById('vision-settings-status');
  assert.equal(status.textContent.includes('chat vision save failed'), true);
  assert.equal(document.getElementById('save-vision-settings-btn').disabled, false);
});

test('clicking "Save vision settings" invokes saveChatVision', async () => {
  loadFixture();
  await new Promise((resolve) => setTimeout(resolve, 0));
  let patched = false;
  global.fetch = async (url, opts) => {
    if (url.includes('/admin/api/chat-vision') && opts && opts.method === 'PATCH') {
      patched = true;
      return { ok: true, json: async () => baseChatVision() };
    }
    return { ok: true, json: async () => baseChatVision() };
  };
  document.getElementById('save-vision-settings-btn').dispatchEvent(new window.Event('click'));
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(patched, true);
});

test('loadGPUModeSettings populates every field from the GET response', async () => {
  loadFixture(undefined, undefined, undefined, undefined, undefined, undefined, baseGPUMode({
    enabled: true,
    control_base_url: 'http://10.7.226.11:8002',
    switch_timeout_seconds: 300,
  }));
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(document.getElementById('gpu-mode-enabled').checked, true);
  assert.equal(document.getElementById('gpu-mode-control-base-url').value, 'http://10.7.226.11:8002');
  assert.equal(document.getElementById('gpu-mode-switch-timeout-seconds').value, '300');
});

test('loadGPUModeSettings never populates the control token field, even when one is stored', async () => {
  loadFixture(undefined, undefined, undefined, undefined, undefined, undefined, baseGPUMode({ has_control_api_key: true }));
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(document.getElementById('gpu-mode-control-api-key').value, '');
  assert.equal(document.getElementById('gpu-mode-control-api-key').placeholder, 'Leave blank to keep the current token');
  assert.equal(document.getElementById('gpu-mode-clear-control-api-key').disabled, false);
});

test('loadGPUModeSettings disables "remove stored token" when nothing is stored', async () => {
  loadFixture(undefined, undefined, undefined, undefined, undefined, undefined, baseGPUMode({ has_control_api_key: false }));
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(document.getElementById('gpu-mode-control-api-key').placeholder, '');
  assert.equal(document.getElementById('gpu-mode-clear-control-api-key').disabled, true);
});

test('loadGPUModeSettings reports an error message on a failed fetch', async () => {
  loadFixture(undefined, async (url) => {
    if (url.includes('/admin/api/gpu-mode')) return { ok: false, status: 500, text: async () => 'gpu mode down' };
    return { ok: true, json: async () => ({}) };
  });
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(document.getElementById('gpu-mode-settings-status').textContent.includes('gpu mode down'), true);
});

test('saveGPUModeSettings PATCHes every field', async () => {
  loadFixture();
  await new Promise((resolve) => setTimeout(resolve, 0));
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
    return { ok: true, json: async () => baseGPUMode() };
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
  loadFixture();
  await new Promise((resolve) => setTimeout(resolve, 0));
  document.getElementById('gpu-mode-clear-control-api-key').checked = true;
  let gotBody;
  global.fetch = async (url, opts) => {
    if (url.includes('/admin/api/gpu-mode') && opts && opts.method === 'PATCH') {
      gotBody = JSON.parse(opts.body);
      return { ok: true, json: async () => baseGPUMode({ has_control_api_key: false }) };
    }
    return { ok: true, json: async () => baseGPUMode() };
  };
  const { saveGPUModeSettings } = requireFresh('./admin_chat_settings.js');
  await saveGPUModeSettings();
  assert.equal(gotBody.clear_control_api_key, true);
});

test('saveGPUModeSettings shows an error message and re-enables the button on failure', async () => {
  loadFixture();
  await new Promise((resolve) => setTimeout(resolve, 0));
  global.fetch = async (url) => {
    if (url.includes('/admin/api/gpu-mode')) {
      return { ok: false, status: 500, text: async () => 'gpu mode save failed' };
    }
    return { ok: true, json: async () => baseGPUMode() };
  };
  const { saveGPUModeSettings } = requireFresh('./admin_chat_settings.js');
  await saveGPUModeSettings();
  await new Promise((resolve) => setTimeout(resolve, 0));
  const status = document.getElementById('gpu-mode-settings-status');
  assert.equal(status.textContent.includes('gpu mode save failed'), true);
  assert.equal(document.getElementById('save-gpu-mode-settings-btn').disabled, false);
});

test('clicking "Save GPU mode settings" invokes saveGPUModeSettings', async () => {
  loadFixture();
  await new Promise((resolve) => setTimeout(resolve, 0));
  let patched = false;
  global.fetch = async (url, opts) => {
    if (url.includes('/admin/api/gpu-mode') && opts && opts.method === 'PATCH') {
      patched = true;
      return { ok: true, json: async () => baseGPUMode() };
    }
    return { ok: true, json: async () => baseGPUMode() };
  };
  document.getElementById('save-gpu-mode-settings-btn').dispatchEvent(new window.Event('click'));
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(patched, true);
});

// ---- Models section ----

const tick = () => new Promise((resolve) => setTimeout(resolve, 0));

function modelsFetch(state) {
  // state.models: list returned by GET; state.calls: recorded non-GET calls; state.fail: {method: status}.
  return async (url, opts) => {
    const method = (opts && opts.method) || 'GET';
    if (url.includes('/admin/api/chat-models')) {
      if (method !== 'GET') {
        state.calls.push({ url, method, body: opts.body ? JSON.parse(opts.body) : null });
      }
      if (state.fail && state.fail[method]) {
        return { ok: false, status: 400, text: async () => state.fail[method], json: async () => ({}) };
      }
      if (method === 'DELETE') return { ok: true, status: 204, text: async () => '', json: async () => { throw new Error('no body'); } };
      if (method === 'GET') return { ok: true, json: async () => state.models };
      return { ok: true, json: async () => ({}) };
    }
    if (url.includes('/admin/api/chat-endpoint')) return { ok: true, json: async () => baseChatEndpoint() };
    if (url.includes('/admin/api/chat-vision')) return { ok: true, json: async () => baseChatVision() };
    if (url.includes('/admin/api/gpu-mode')) return { ok: true, json: async () => baseGPUMode() };
    return { ok: true, json: async () => [] };
  };
}

const sampleModels = () => [
  { id: 'fast', name: 'Fast <b>', model: 'org/fast-7b', enabled: true, position: 1 },
  { id: 'big', name: 'Big', model: 'org/big-70b', enabled: false, position: 2 },
];

test('loadChatModels shows the empty-state message with no models', async () => {
  const state = { models: [], calls: [] };
  loadFixture(null, modelsFetch(state));
  await tick(); await tick();
  assert.equal(document.getElementById('chat-models-table').children.length, 0);
  assert.match(document.getElementById('chat-models-status').textContent, /No selectable models yet -- the instance uses the endpoint's own model/);
});

test('loadChatModels renders one editable row per model and escapes names', async () => {
  const state = { models: sampleModels(), calls: [] };
  loadFixture(null, modelsFetch(state));
  await tick(); await tick();
  const rows = document.querySelectorAll('#chat-models-table tbody tr');
  assert.equal(rows.length, 2);
  const first = rows[0].querySelectorAll('input');
  assert.equal(first[0].value, 'Fast <b>');
  assert.equal(first[1].value, 'org/fast-7b');
  assert.equal(first[2].checked, true);
  assert.equal(first[3].value, '1');
  assert.equal(rows[1].querySelectorAll('input')[2].checked, false);
  assert.equal(rows[0].querySelector('b'), null, 'name must not be parsed as HTML');
  assert.equal(document.getElementById('chat-models-status').textContent, '');
});

test('loadChatModels tolerates a non-array response and reports a load failure', async () => {
  const state = { models: {}, calls: [] };
  const mod = loadFixture(null, modelsFetch(state));
  await tick(); await tick();
  assert.match(document.getElementById('chat-models-status').textContent, /No selectable models yet -- the instance uses the endpoint's own model/);

  global.fetch = async () => ({ ok: false, status: 500, text: async () => 'db down' });
  await mod.loadChatModels();
  assert.match(document.getElementById('chat-models-status').textContent, /Could not load models: db down/);
});

test('addChatModel POSTs the form, clears it, and reloads', async () => {
  const state = { models: [], calls: [] };
  loadFixture(null, modelsFetch(state));
  await tick(); await tick();
  document.getElementById('chat-model-new-name').value = 'Fast';
  document.getElementById('chat-model-new-model').value = 'org/fast-7b';
  document.getElementById('chat-model-new-position').value = '3';
  state.models = sampleModels();
  document.getElementById('add-chat-model-btn').dispatchEvent(new window.Event('click'));
  await tick(); await tick();
  assert.deepEqual(state.calls[0], {
    url: '/admin/api/chat-models', method: 'POST',
    body: { name: 'Fast', model: 'org/fast-7b', enabled: true, position: 3 },
  });
  assert.equal(document.getElementById('chat-model-new-name').value, '');
  assert.equal(document.getElementById('chat-model-new-position').value, '0');
  assert.equal(document.querySelectorAll('#chat-models-table tbody tr').length, 2);
  assert.equal(document.getElementById('add-chat-model-btn').disabled, false);
});

test('addChatModel shows the server error inline and keeps the form', async () => {
  const state = { models: [], calls: [], fail: { POST: 'duplicate model' } };
  loadFixture(null, modelsFetch(state));
  await tick(); await tick();
  document.getElementById('chat-model-new-name').value = 'Fast';
  document.getElementById('chat-model-new-position').value = 'abc';
  document.getElementById('add-chat-model-btn').dispatchEvent(new window.Event('click'));
  await tick(); await tick();
  assert.match(document.getElementById('chat-model-add-status').textContent, /Could not add: duplicate model/);
  assert.equal(document.getElementById('chat-model-new-name').value, 'Fast');
  assert.equal(state.calls[0].body.position, 0);
  assert.equal(document.getElementById('add-chat-model-btn').disabled, false);
});

test('toggling Enabled PATCHes the full row immediately', async () => {
  const state = { models: sampleModels(), calls: [] };
  loadFixture(null, modelsFetch(state));
  await tick(); await tick();
  const row = document.querySelectorAll('#chat-models-table tbody tr')[1];
  const cb = row.querySelectorAll('input')[2];
  cb.checked = true;
  cb.dispatchEvent(new window.Event('change'));
  await tick(); await tick();
  assert.deepEqual(state.calls[0], {
    url: '/admin/api/chat-models/big', method: 'PATCH',
    body: { name: 'Big', model: 'org/big-70b', enabled: true, position: 2 },
  });
});

function saveButton(root) {
  return Array.from(root.querySelectorAll('button')).find((b) => b.textContent === 'Save');
}

test('the row Save button PATCHes edited fields; a bad position falls back to 0', async () => {
  const state = { models: sampleModels(), calls: [] };
  loadFixture(null, modelsFetch(state));
  await tick(); await tick();
  const row = document.querySelectorAll('#chat-models-table tbody tr')[0];
  const inputs = row.querySelectorAll('input');
  inputs[0].value = 'Faster';
  inputs[3].value = '';
  saveButton(row).dispatchEvent(new window.Event('click'));
  await tick(); await tick();
  assert.equal(state.calls[0].body.name, 'Faster');
  assert.equal(state.calls[0].body.position, 0);
});

test('a failed row save shows an inline error', async () => {
  const state = { models: sampleModels(), calls: [], fail: { PATCH: 'model already listed' } };
  loadFixture(null, modelsFetch(state));
  await tick(); await tick();
  saveButton(document.querySelector('#chat-models-table')).dispatchEvent(new window.Event('click'));
  await tick(); await tick();
  assert.match(document.getElementById('chat-models-status').textContent, /Could not save "Fast <b>": model already listed/);
  // The table was reloaded (still rendered) after the failure.
  assert.equal(document.querySelectorAll('#chat-models-table tbody tr').length, 2);
});

test('deleteChatModel confirms, DELETEs (204 body-less) and reloads', async () => {
  const state = { models: sampleModels(), calls: [] };
  loadFixture(null, modelsFetch(state));
  await tick(); await tick();
  window.confirm = () => true;
  state.models = [sampleModels()[1]];
  document.querySelector('#chat-models-table button[aria-label="Delete"]').dispatchEvent(new window.Event('click'));
  await tick(); await tick();
  assert.deepEqual(state.calls[0], { url: '/admin/api/chat-models/fast', method: 'DELETE', body: null });
  assert.equal(document.querySelectorAll('#chat-models-table tbody tr').length, 1);
});

test('deleteChatModel does nothing when the confirm is declined', async () => {
  const state = { models: sampleModels(), calls: [] };
  loadFixture(null, modelsFetch(state));
  await tick(); await tick();
  window.confirm = () => false;
  document.querySelector('#chat-models-table button[aria-label="Delete"]').dispatchEvent(new window.Event('click'));
  await tick();
  assert.equal(state.calls.length, 0);
});

test('deleteChatModel shows an inline error on failure', async () => {
  const state = { models: sampleModels(), calls: [], fail: { DELETE: 'chat model not found' } };
  loadFixture(null, modelsFetch(state));
  await tick(); await tick();
  window.confirm = () => true;
  document.querySelector('#chat-models-table button[aria-label="Delete"]').dispatchEvent(new window.Event('click'));
  await tick(); await tick();
  assert.match(document.getElementById('chat-models-status').textContent, /Could not delete "Fast <b>": chat model not found/);
});

// ---- Model select (Chat endpoint section) ----

const baseActive = (overrides) => Object.assign({
  active_model_id: '', active_model: 'llama-3', default_model: 'llama-3', serving_model: 'llama-3',
  in_progress: false, target_model_id: '', target_model: '', since: '', detail: '', last_error: '', last_error_at: '',
}, overrides);

// activeFetch scopes the mock by URL (loadSession-style unscoped mocks break other loaders): the
// chat-models list and the active-model GET/PUT are real, everything else answers like modelsFetch.
function activeFetch(state) {
  const base = modelsFetch(state);
  return async (url, opts) => {
    if (url.includes('/admin/api/chat-active-model')) {
      const method = (opts && opts.method) || 'GET';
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
    return base(url, opts);
  };
}

function activeState(overrides) {
  return Object.assign({ models: sampleModels(), calls: [], puts: [], gets: 0, active: baseActive() }, overrides);
}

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

test('the Model dropdown lists Default plus enabled models only, names as plain text', async () => {
  const state = activeState();
  loadFixture(null, activeFetch(state));
  await tick(); await tick();
  assert.deepEqual(activeOptions(), [['', 'Default (llama-3)', false], ['fast', 'Fast <b>', false]]);
  assert.equal(activeSelect().querySelector('b'), null);
  assert.equal(activeSelect().value, '');
});

test('the selection and status line follow the persisted active model, including serving drift', async () => {
  const state = activeState({ active: baseActive({ active_model_id: 'fast', active_model: 'org/fast-7b', serving_model: 'org/fast-7b' }) });
  loadFixture(null, activeFetch(state));
  await tick(); await tick();
  assert.equal(activeSelect().value, 'fast');
  assert.equal(activeStatusText(), 'Active: Fast <b> (serving org/fast-7b)');
  assert.equal(activeErrorText(), '');
});

test('the status line notes when the GPU host serves a different model than the active one', async () => {
  const state = activeState({ active: baseActive({ serving_model: 'something-else' }) });
  loadFixture(null, activeFetch(state));
  await tick(); await tick();
  assert.match(activeStatusText(), /Active: Default \(llama-3\) \(serving something-else\) -- the GPU host reports a different model/);
});

test('with GPU mode off the status line has no serving part', async () => {
  const state = activeState({ active: baseActive({ serving_model: '', default_model: '' }) });
  loadFixture(null, activeFetch(state));
  await tick(); await tick();
  assert.equal(activeStatusText(), 'Active: Default');
  assert.deepEqual(activeOptions()[0], ['', 'Default', false]);
});

test('an active id that is no longer an enabled row shows a disabled "(removed)" option', async () => {
  const state = activeState({ active: baseActive({ active_model_id: 'gone', active_model: 'llama-3' }) });
  loadFixture(null, activeFetch(state));
  await tick(); await tick();
  assert.deepEqual(activeOptions()[2], ['gone', 'gone (removed)', true]);
  assert.equal(activeSelect().value, 'gone');
});

test('Apply PUTs the chosen id; a 202 disables the controls and schedules the 2s poll', async () => {
  const running = baseActive({ in_progress: true, target_model_id: 'fast', target_model: 'org/fast-7b', detail: 'loading weights' });
  const state = activeState({ putStatus: 202, putBody: running });
  loadFixture(null, activeFetch(state));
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
  const state = activeState({ putStatus: 202, putBody: running, sequence: [] });
  loadFixture(null, activeFetch(state));
  await tick(); await tick();
  const timers = captureTimers();
  try {
    activeSelect().value = 'fast';
    applyBtn().dispatchEvent(new window.Event('click'));
    await tick(); await tick();
    assert.equal(timers.polls.length, 1);
    // First poll: still running -> another poll is scheduled.
    state.sequence.push(running);
    timers.polls.shift()();
    await tick(); await tick();
    assert.equal(timers.polls.length, 1);
    // Second poll: finished -> no further poll, controls enabled, success note.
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
  const state = activeState({ putStatus: 202, putBody: running, sequence: [] });
  loadFixture(null, activeFetch(state));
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
    assert.equal(activeSelect().value, '');
    assert.equal(activeSelect().disabled, false);
    assert.doesNotMatch(activeStatusText(), /switched/);
  } finally {
    timers.restore();
  }
});

test('a 200 answer (completed synchronously) renders without scheduling a poll', async () => {
  const state = activeState({ putStatus: 200, putBody: baseActive({ active_model_id: 'fast', active_model: 'org/fast-7b', serving_model: '' }) });
  loadFixture(null, activeFetch(state));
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
  const state = activeState();
  loadFixture(null, activeFetch(state));
  await tick(); await tick();
  applyBtn().dispatchEvent(new window.Event('click'));
  await tick();
  assert.deepEqual(state.puts, []);
  assert.equal(activeStatusText(), 'Already active: Default (llama-3)');
});

test('Apply errors (400/409/502/503 plain text) are shown and the state is reloaded', async () => {
  for (const [status, text] of [[400, 'unknown or disabled chat model'], [409, 'a chat model switch is already in progress'],
    [502, 'switching the chat model failed: boom'], [503, 'chat endpoint not configured']]) {
    const state = activeState({ putFail: { status, text } });
    loadFixture(null, activeFetch(state));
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
  const state = activeState({
    putFail: { status: 409, text: 'a chat model switch is already in progress' },
  });
  loadFixture(null, activeFetch(state));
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
  const state = activeState({ getFail: 'db down' });
  loadFixture(null, activeFetch(state));
  await tick(); await tick();
  assert.equal(activeStatusText(), 'Could not load active model: db down');
  assert.equal(applyBtn().disabled, false);
  assert.equal(activeSelect().disabled, false);
});

test('adding, saving and deleting a model each refresh the Model dropdown', async () => {
  const state = activeState({ models: [], calls: [] });
  loadFixture(null, activeFetch(state));
  await tick(); await tick();
  assert.equal(activeOptions().length, 1);
  const getsBefore = state.gets;
  state.models = sampleModels();
  document.getElementById('chat-model-new-name').value = 'Fast';
  document.getElementById('chat-model-new-model').value = 'org/fast-7b';
  document.getElementById('add-chat-model-btn').dispatchEvent(new window.Event('click'));
  await tick(); await tick();
  assert.ok(state.gets > getsBefore);
  assert.deepEqual(activeOptions().map((o) => o[0]), ['', 'fast']);
});

test('a CRUD 409 on the active row is shown through the chat-models error line', async () => {
  const state = activeState({ active: baseActive({ active_model_id: 'fast' }) });
  state.fail = { DELETE: 'chat model is the active model; activate another first' };
  loadFixture(null, activeFetch(state));
  await tick(); await tick();
  window.confirm = () => true;
  document.querySelector('#chat-models-table button[aria-label="Delete"]').dispatchEvent(new window.Event('click'));
  await tick(); await tick();
  assert.match(document.getElementById('chat-models-status').textContent, /Could not delete "Fast <b>": chat model is the active model/);
});

test('a pending, unapplied pick survives a re-render triggered by the model list', async () => {
  const state = activeState();
  const mod = loadFixture(null, activeFetch(state));
  await tick(); await tick();
  activeSelect().value = 'fast';
  activeSelect().dispatchEvent(new window.Event('change'));
  await mod.loadChatModels();
  assert.equal(activeSelect().value, 'fast');
});

test('a running switch shows its target in the dropdown and disables the controls on load', async () => {
  const state = activeState({ active: baseActive({ in_progress: true, target_model_id: 'fast', detail: '' }) });
  const timers = captureTimers();
  try {
    loadFixture(null, activeFetch(state));
    await tick(); await tick();
    assert.equal(activeSelect().value, 'fast');
    assert.equal(activeSelect().disabled, true);
    assert.equal(activeStatusText(), 'Switching to Fast <b>…');
    assert.ok(timers.polls.length >= 1);
  } finally {
    timers.restore();
  }
});

// ---- Page structure: one Model select, one Models section ----

test('the page has one Model select in Chat endpoint, a Models section right after it, and no old Active model/Selectable models sections or chat-model field', async () => {
  loadFixture();
  await tick(); await tick();
  const headings = Array.from(document.querySelectorAll('main h2')).map((h) => h.textContent);
  assert.deepEqual(headings.slice(0, 3), ['Chat endpoint', 'Models', 'System prompt']);
  assert.equal(headings.includes('Active model'), false);
  assert.equal(headings.includes('Selectable models'), false);
  assert.equal(document.getElementById('chat-model'), null);
  const endpointPanel = document.getElementById('active-model-select').closest('section');
  assert.equal(endpointPanel.querySelector('h2').textContent, 'Chat endpoint');
  assert.equal(endpointPanel.contains(document.getElementById('apply-active-model-btn')), true);
  assert.equal(endpointPanel.contains(document.getElementById('active-model-status')), true);
  assert.equal(endpointPanel.contains(document.getElementById('active-model-error')), true);
  const modelsPanel = document.getElementById('chat-models-table').closest('section');
  assert.equal(modelsPanel.querySelector('h2').textContent, 'Models');
  assert.equal(modelsPanel.contains(document.getElementById('chat-default-model')), true);
  assert.equal(modelsPanel.contains(document.getElementById('add-chat-model-btn')), true);
});

test('the Default model id field loads from the endpoint and saving sends it without touching the active model', async () => {
  const state = activeState({ active: baseActive({ active_model_id: 'fast', active_model: 'org/fast-7b' }) });
  const inner = activeFetch(state);
  let patched = null;
  loadFixture(null, async (url, opts) => {
    if (url.includes('/admin/api/chat-endpoint') && opts && opts.method === 'PATCH') {
      patched = JSON.parse(opts.body);
      return { ok: true, json: async () => baseChatEndpoint({ model: 'new-default' }) };
    }
    return inner(url, opts);
  });
  await tick(); await tick();
  const el = document.getElementById('chat-default-model');
  assert.equal(el.value, 'llama-3');
  el.value = 'new-default';
  const getsBefore = state.gets;
  document.getElementById('save-chat-settings-btn').dispatchEvent(new window.Event('click'));
  await tick(); await tick(); await tick();
  assert.equal(patched.model, 'new-default');
  assert.equal(state.puts.length, 0);
  // Saving refreshes the active-model status so the "Default (<id>)" label follows the new default.
  assert.equal(state.gets > getsBefore, true);
  assert.equal(activeSelect().value, 'fast');
});

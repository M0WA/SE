  const chatTokenUsageEl = document.getElementById('chat-token-usage');

  const visionSimilarityEnabledEl = document.getElementById('vision-similarity-enabled');
  const visionSimilarityProviderEl = document.getElementById('vision-similarity-provider');
  const visionCaptionEnabledEl = document.getElementById('vision-caption-enabled');
  const visionCaptionBaseURLEl = document.getElementById('vision-caption-base-url');
  const visionCaptionModelEl = document.getElementById('vision-caption-model');
  const visionCaptionAPIKeyEl = document.getElementById('vision-caption-api-key');
  const visionClearCaptionAPIKeyEl = document.getElementById('vision-clear-caption-api-key');
  const saveVisionSettingsBtn = document.getElementById('save-vision-settings-btn');
  const visionSettingsStatusEl = document.getElementById('vision-settings-status');

  const audioTranscribeEnabledEl = document.getElementById('audio-transcribe-enabled');
  const audioTranscribeBaseURLEl = document.getElementById('audio-transcribe-base-url');
  const audioTranscribeModelEl = document.getElementById('audio-transcribe-model');
  const audioTranscribeAPIKeyEl = document.getElementById('audio-transcribe-api-key');
  const audioClearTranscribeAPIKeyEl = document.getElementById('audio-clear-transcribe-api-key');
  const saveAudioSettingsBtn = document.getElementById('save-audio-settings-btn');
  const audioSettingsStatusEl = document.getElementById('audio-settings-status');

  const gpuModeEnabledEl = document.getElementById('gpu-mode-enabled');
  const gpuModeControlBaseURLEl = document.getElementById('gpu-mode-control-base-url');
  const gpuModeControlAPIKeyEl = document.getElementById('gpu-mode-control-api-key');
  const gpuModeClearControlAPIKeyEl = document.getElementById('gpu-mode-clear-control-api-key');
  const gpuModeSwitchTimeoutSecondsEl = document.getElementById('gpu-mode-switch-timeout-seconds');
  const saveGPUModeSettingsBtn = document.getElementById('save-gpu-mode-settings-btn');
  const gpuModeSettingsStatusEl = document.getElementById('gpu-mode-settings-status');

  // enabledServerPrompts is populated once at load, then re-rendered on every per-row system-prompt
  // edit, so the context-budget split updates live without needing a save.
  let enabledServerPrompts = [];
  // agentOptionsCache is populated once at load: every configured agent (including disabled ones,
  // so one can be pre-selected before enabling), used to build the "Default agent" select inside
  // every row's own detail form (buildSettingsForm) -- there is no more single page-level select.
  let agentOptionsCache = [];

  // nullable maps a missing/undefined JSON value to null, so a row without a sampling key reads as
  // "unset" rather than undefined.
  function nullable(v) {
    return v === undefined || v === null ? null : v;
  }

  // The active model's budget, system prompt and system-prompt addition, as the donut and the
  // server see them: the active row's own values -- or, for a legacy persisted "" (or a stale,
  // no-longer-enabled id), whichever row is flagged IsDefault, matching the server's own fallback
  // (domain.ResolveActiveChatModel). The open detail form's draft wins over the saved value, so
  // the chart previews an edit live.
  function activeRow() {
    const id = activeStatus ? activeStatus.active_model_id || '' : '';
    return chatModelsCache.find((m) => m.id === id) || (id === '' ? chatModelsCache.find((m) => m.is_default) : undefined);
  }

  function activeSettings() {
    const row = activeRow();
    const key = row ? row.id : '';
    if (openDetail && openDetail.key === key) {
      const d = readSettings(openDetail.inputs);
      return { max: d.max_context_tokens, prompt: d.system_prompt || '', addition: d.system_prompt_addition || '' };
    }
    if (row) return { max: row.max_context_tokens || 0, prompt: row.system_prompt || '', addition: row.system_prompt_addition || '' };
    return { max: 0, prompt: '', addition: '' };
  }

  // renderTokenUsageDonut is the settings-page counterpart of index.js's per-turn donut: with no
  // live turn to read, it estimates each piece from the active row's own fields via admin.js's
  // estimateTokensClient. Prompts are shown against the active model's max conversation length as
  // "remaining" budget; at 0 budget, it just compares the two prompt pieces.
  function renderTokenUsageDonut() {
    clear(chatTokenUsageEl);
    const active = activeSettings();
    const globalTokens = estimateTokensClient(active.prompt) + estimateTokensClient(active.addition);
    const toolTokens = enabledServerPrompts.reduce((sum, p) => sum + estimateTokensClient(p), 0);
    const segments = [
      { label: 'Global prompt', value: globalTokens, color: 'var(--chart-1)' },
      { label: 'Active MCP server prompts', value: toolTokens, color: 'var(--chart-2)' },
    ];
    if (active.max > 0) {
      segments.push({ label: 'Remaining for context/history', value: Math.max(0, active.max - globalTokens - toolTokens), color: 'var(--rule)' });
    }
    chatTokenUsageEl.appendChild(buildDonutSVG(segments));
    chatTokenUsageEl.appendChild(buildDonutLegend(segments));
  }

  // loadAgentOptions populates agentOptionsCache from every configured agent. Best-effort: a
  // failure just leaves it empty, so every row's "Default agent" select falls back to "(none)".
  async function loadAgentOptions() {
    try {
      agentOptionsCache = await getJSON('/admin/api/agents');
    } catch (err) {
      agentOptionsCache = [];
    }
  }

  // loadEnabledServerPrompts fetches the MCP servers list purely to feed the context-budget
  // preview -- best-effort: a failure leaves the server-prompt slice at 0 rather than blocking
  // the page.
  async function loadEnabledServerPrompts() {
    try {
      const servers = await getJSON('/admin/api/mcp-servers');
      enabledServerPrompts = servers.filter((s) => s.enabled && s.prompt).map((s) => s.prompt);
    } catch (err) {
      // Best-effort, per this function's doc comment above -- leave the
      // server-prompt slice at 0 rather than surfacing the error, but log
      // it for anyone debugging from the console.
      console.error('loading MCP server prompts for context-budget preview failed:', err);
      enabledServerPrompts = [];
    }
    renderTokenUsageDonut();
  }

  // ---- Model select (Active model section): the one chat model every user talks to (admin-only switch) ----
  const activeModelSelectEl = document.getElementById('active-model-select');
  const applyActiveModelBtn = document.getElementById('apply-active-model-btn');
  const activeModelStatusEl = document.getElementById('active-model-status');
  const activeModelErrorEl = document.getElementById('active-model-error');

  // chatModelsCache is the last list loadChatModels fetched (every row, enabled or not).
  let chatModelsCache = [];
  // activeStatus is the last GET /admin/api/chat-active-model body, null until one loaded.
  let activeStatus = null;
  let activeModelPollTimer = null;
  // activeModelDirty: the admin picked something not applied yet -- a re-render must keep it.
  let activeModelDirty = false;

  function chatModelLabel(id) {
    const row = chatModelsCache.find((m) => m.id === id);
    return row ? row.name + (row.is_default ? ' (default)' : '') : id;
  }

  // activeModelName displays id: a real row's own name, or for "" (a legacy persisted value from
  // before every model became its own row -- see domain.ChatModel's own doc comment on the
  // migration) the row flagged IsDefault's model id, same fallback the server itself applies
  // (domain.ResolveActiveChatModel). "" is never offered as a selectable choice below (see
  // renderActiveModelSelect) -- a NEW switch always names a real row -- but it can still be the
  // persisted value from before this migration, so it must still render sensibly.
  function activeModelName(id, st) {
    if (id === '') return st.default_model ? 'Default (' + st.default_model + ')' : 'Default';
    return chatModelLabel(id);
  }

  function addActiveModelOption(value, text, disabled) {
    const opt = document.createElement('option');
    opt.value = value;
    opt.textContent = text;
    opt.disabled = !!disabled;
    activeModelSelectEl.appendChild(opt);
  }

  // renderActiveModelSelect rebuilds the dropdown from every enabled row (the one flagged
  // IsDefault is labeled "(default)"), named for itself -- no separate leading "Default" sentinel
  // option, since every model (including the default one) is now a real, independently selectable
  // row. Names are admin-typed, so they only ever go in via textContent. A selected id that no
  // longer matches an enabled row (a stale id, or a legacy "" from before this migration -- see
  // activeModelName) gets a disabled synthetic option so the select never shows a wrong value.
  function renderActiveModelSelect(st) {
    const keep = activeModelDirty ? activeModelSelectEl.value : null;
    clear(activeModelSelectEl);
    const enabled = chatModelsCache.filter((m) => m.enabled);
    for (const m of enabled) addActiveModelOption(m.id, chatModelLabel(m.id));
    let want = st.in_progress ? st.target_model_id : st.active_model_id;
    if (keep !== null) want = keep;
    want = want || '';
    if (!enabled.some((m) => m.id === want)) {
      const label = want === '' ? activeModelName('', st) : want + ' (removed)';
      addActiveModelOption(want, label, true);
    }
    activeModelSelectEl.value = want;
  }

  // renderActiveModelStatus fills the status line (what is active/being switched to) and, for a
  // finished failed switch, the error line.
  function renderActiveModelStatus(st, prefix) {
    activeModelStatusEl.style.color = 'var(--ink-muted)';
    activeModelErrorEl.textContent = '';
    if (st.in_progress) {
      const detail = st.detail ? ' ' + st.detail : '';
      activeModelStatusEl.textContent = 'Switching to ' + activeModelName(st.target_model_id || '', st) + '…' + detail;
      return;
    }
    let text = (prefix || '') + 'Active: ' + activeModelName(st.active_model_id || '', st);
    if (st.serving_model) {
      text += ' (serving ' + st.serving_model + ')';
      if (st.active_model && st.serving_model !== st.active_model) {
        text += ' -- the GPU host reports a different model; it is reloaded on the next chat turn';
      }
    }
    activeModelStatusEl.textContent = text;
    if (st.last_error) activeModelErrorEl.textContent = 'Last switch failed: ' + st.last_error;
  }

  // renderActiveModel draws the whole section from activeStatus; controls stay disabled while a
  // switch runs (the server would answer 409 anyway).
  function renderActiveModel(prefix) {
    const st = activeStatus;
    renderActiveModelSelect(st);
    renderActiveModelStatus(st, prefix);
    activeModelSelectEl.disabled = !!st.in_progress;
    if (st.in_progress) setButtonLoading(applyActiveModelBtn, true, 'Switching…');
    else setButtonLoading(applyActiveModelBtn, false);
    // The donut shows the active model's budget, so it follows every active-model change.
    renderTokenUsageDonut();
  }

  // handleActiveModelStatus stores st, redraws, and keeps polling every 2s while it reports a
  // running switch. prefix is a one-off note shown in front of the status line.
  function handleActiveModelStatus(st, prefix) {
    activeStatus = st;
    renderActiveModel(prefix);
    activeModelPollTimer = pollWhileInProgress(!!st.in_progress, activeModelPollTimer, () => {
      activeModelPollTimer = null;
      void loadActiveModel();
    });
  }

  async function loadActiveModel() {
    const prev = activeStatus;
    try {
      const st = await getJSON('/admin/api/chat-active-model');
      const finished = prev?.in_progress && !st.in_progress && !st.last_error;
      handleActiveModelStatus(st, finished ? 'Active model switched. ' : '');
    } catch (err) {
      activeModelPollTimer = pollWhileInProgress(false, activeModelPollTimer, null);
      activeModelSelectEl.disabled = false;
      setButtonLoading(applyActiveModelBtn, false);
      activeModelStatusEl.style.color = 'var(--accent)';
      activeModelStatusEl.textContent = 'Could not load active model: ' + err.message;
    }
  }

  async function applyActiveModel() {
    const value = activeModelSelectEl.value;
    activeModelErrorEl.textContent = '';
    if (activeStatus && !activeStatus.in_progress && value === (activeStatus.active_model_id || '')) {
      activeModelDirty = false;
      activeModelStatusEl.textContent = 'Already active: ' + activeModelName(value, activeStatus);
      return;
    }
    setButtonLoading(applyActiveModelBtn, true, 'Switching…');
    activeModelSelectEl.disabled = true;
    try {
      const st = await putJSON('/admin/api/chat-active-model', { model_id: value });
      activeModelDirty = false;
      handleActiveModelStatus(st, st.in_progress ? '' : 'Active model switched. ');
    } catch (err) {
      // Resync from the server (a 409 means a switch is already running), then show why.
      activeModelDirty = false;
      await loadActiveModel();
      activeModelErrorEl.textContent = 'Could not switch: ' + err.message;
    }
  }

  activeModelSelectEl.addEventListener('change', () => { activeModelDirty = true; });
  applyActiveModelBtn.addEventListener('click', applyActiveModel);

  const chatModelsStatusEl = document.getElementById('chat-models-status');
  const chatModelsTableEl = document.getElementById('chat-models-table');
  const chatModelNewNameEl = document.getElementById('chat-model-new-name');
  const chatModelNewModelEl = document.getElementById('chat-model-new-model');
  const chatModelNewPositionEl = document.getElementById('chat-model-new-position');
  const chatModelNewAdvancedEl = document.getElementById('chat-model-new-advanced');
  const addChatModelBtn = document.getElementById('add-chat-model-btn');
  const chatModelAddStatusEl = document.getElementById('chat-model-add-status');

  // chatModelsLoaded: the models list fetched successfully at least once.
  let chatModelsLoaded = false;
  // openDetail is the one expanded detail row: { key, tr, inputs } -- key is the model id. Reset
  // on every render; null when nothing is expanded.
  let openDetail = null;
  let detailSeq = 0;
  const DETAIL_COLUMNS = 9;

  function setChatModelsError(msg) {
    chatModelsStatusEl.style.color = 'var(--accent)';
    chatModelsStatusEl.textContent = msg;
  }

  // deleteChatModelRequest is a local DELETE helper: admin.js's deleteRequest always parses a JSON
  // body, but this endpoint answers 204 No Content.
  async function deleteChatModelRequest(url) {
    await checkResponse(await fetch(url, { method: 'DELETE' }));
  }

  // chatModelBody builds the COMPLETE PATCH/POST body from a row: PATCH is a full replace, so
  // every field has to be sent or it resets to 0/''/null/false. Sampling stays null when unset
  // (null is "backend default"; 0 is a real value). api_key/clear_api_key follow the shared
  // redacted-secret convention (admin_embedding_endpoint.js's requestBody): m.api_key is only ever
  // set by a just-read detail form (readSettings) -- the cached row from the server never carries
  // one (see chatModelResponse's has_api_key), so a plain re-save (e.g. toggling Enabled) sends
  // api_key: '' + clear_api_key: false, which the server's resolveUpdatedAPIKey convention reads
  // as "leave the stored key alone."
  function chatModelBody(m) {
    return {
      name: m.name,
      model: m.model,
      enabled: m.enabled,
      position: m.position || 0,
      is_default: !!m.is_default,
      base_url: m.base_url || '',
      api_key: m.api_key || '',
      clear_api_key: !!m.clear_api_key,
      web_search_enabled: !!m.web_search_enabled,
      web_search_base_url: m.web_search_base_url || '',
      web_search_result_count: m.web_search_result_count || 0,
      system_prompt: m.system_prompt || '',
      default_agent_id: m.default_agent_id || '',
      max_context_tokens: m.max_context_tokens || 0,
      completion_timeout_seconds: m.completion_timeout_seconds || 0,
      system_prompt_addition: m.system_prompt_addition || '',
      temperature: nullable(m.temperature),
      top_p: nullable(m.top_p),
      top_k: nullable(m.top_k),
      max_output_tokens: nullable(m.max_output_tokens),
      thinking_supported: !!m.thinking_supported,
    };
  }

  // saveChatModelRow PATCHes one row (full replace: the cached row merged with overrides), then
  // reloads the list. With errEl (the detail form's own error line) a failure stays in that form,
  // which stays open; without it (the Enabled checkbox) the list is reloaded so the toggle snaps
  // back, and the error goes to the section's status line.
  async function saveChatModelRow(m, overrides, errEl) {
    chatModelsStatusEl.textContent = '';
    if (errEl) errEl.textContent = '';
    try {
      await patchJSON('/admin/api/chat-models/' + encodeURIComponent(m.id), chatModelBody({ ...m, ...overrides }));
      await loadChatModels();
    } catch (err) {
      if (errEl) {
        errEl.textContent = 'Could not save: ' + err.message;
        return;
      }
      // Resync the row from the server so a failed toggle doesn't look saved, then re-show the error
      // (a successful reload clears the status line).
      await loadChatModels();
      setChatModelsError('Could not save "' + m.name + '": ' + err.message);
    }
  }

  async function deleteChatModel(m) {
    if (!window.confirm('Remove the "' + m.name + '" model from the list?')) return;
    chatModelsStatusEl.textContent = '';
    try {
      await deleteChatModelRequest('/admin/api/chat-models/' + encodeURIComponent(m.id));
      await loadChatModels();
    } catch (err) {
      setChatModelsError('Could not delete "' + m.name + '": ' + err.message);
    }
  }

  // ---- Detail form (one per expanded row, and inside the Add model form's Advanced section) ----

  function hintButton(text) {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'hint';
    btn.setAttribute('aria-label', 'More information');
    const icon = document.createElement('span');
    icon.className = 'hint-icon';
    icon.setAttribute('aria-hidden', 'true');
    icon.textContent = 'i';
    const bubble = document.createElement('span');
    bubble.className = 'hint-bubble';
    bubble.textContent = text;
    btn.appendChild(icon);
    btn.appendChild(bubble);
    return btn;
  }

  function detailInput(id, type, value, attrs) {
    const el = document.createElement(type === 'textarea' ? 'textarea' : 'input');
    if (type !== 'textarea') el.type = type;
    el.id = id;
    el.className = 'field';
    for (const k of Object.keys(attrs)) el.setAttribute(k, attrs[k]);
    el.value = value === null || value === undefined ? '' : String(value);
    return el;
  }

  // detailRow wraps an input in the page's standard label + info-bubble form row.
  function detailRow(input, label, hint, wide) {
    const row = document.createElement('div');
    row.className = wide ? 'form-row form-row-wide' : 'form-row';
    const labelRow = document.createElement('div');
    labelRow.className = 'label-row';
    const lab = document.createElement('label');
    lab.htmlFor = input.id;
    lab.textContent = label;
    labelRow.appendChild(lab);
    labelRow.appendChild(hintButton(hint));
    row.appendChild(labelRow);
    row.appendChild(input);
    return row;
  }

  const HINT_CONTEXT = '0 = auto-detect on save from the model; only works while the backend serves this model, otherwise stays 0 = no trimming. Bounds how much conversation (leading prompts plus message history, estimated by character count) is sent per turn; older messages are dropped first. Auto-detect stores 75% of the model\'s own max context length, reserving the rest for its reply.';
  const HINT_TIMEOUT = '0 = 600s (10 min) built-in default, at most 1800. How long a single completion call may take before it is given up on (every call of a turn, including tool-calling rounds, is bounded independently). A whole chat turn is additionally capped at 10 minutes, whatever this is set to.';
  const HINT_THINKING_SUPPORTED = 'Tick when this model\'s chat template understands the enable_thinking switch (e.g. Qwen3-style reasoning models). The chat page then shows a Thinking toggle, on by default, and every request to this model carries chat_template_kwargs {"enable_thinking": true/false}. Leave unticked for a model without one -- nothing is sent and the toggle stays hidden.';
  const HINT_ADDITION = 'Appended as a second system message, right after this row\'s own System prompt. Empty = none.';
  const HINT_MAX_OUTPUT = 'Sent as max_tokens. Reasoning models spend thinking tokens against this limit, so too low a value can cut the answer off.';
  const HINT_BASE_URL = 'OpenAI-compatible chat-completions API base URL, e.g. http://localhost:8000/v1 -- POSTed to <base_url>/chat/completions.';
  const HINT_API_KEY = 'Sent as an Authorization: Bearer header. Optional for a local server. Leave blank when editing to keep the currently stored key.';
  const HINT_CLEAR_API_KEY = 'Removes the stored key on save instead of keeping it.';
  const HINT_WEB_SEARCH_ENABLED = 'When on (as this row\'s default, or the chat page\'s own per-question Web toggle while this row is active), every MCP server gated to web search becomes available to the model -- it decides whether to invoke a "web_search"/"web_fetch" tool, not this setting.';
  const HINT_WEB_SEARCH_BASE_URL = 'A self-hosted SearXNG instance\'s base URL, e.g. http://127.0.0.1:8888 -- passed to every active "stdio" MCP server as the WEB_SEARCH_BASE_URL environment variable while this row is active, so a "web_search" tool knows which instance to query.';
  const HINT_WEB_SEARCH_RESULT_COUNT = 'Caps how many results the "web_search" tool returns per call while this row is active, passed to every active "stdio" MCP server as the WEB_SEARCH_RESULT_COUNT environment variable. 0 means no cap. Keep this generous (50 or more): too small a cap can leave the model with only a couple of same-domain results, and if that domain blocks fetching, it has nothing else to fall back to.';
  const HINT_SYSTEM_PROMPT = 'Injected as a system message before every turn this row serves, on every question -- never shown in the chat itself, and never dropped even when older messages are trimmed to fit the context budget.';
  const HINT_DEFAULT_AGENT = 'Selects an admin-defined agent (Settings -> Chat -> Agents) whose own specialization system prompt is injected on every turn this row serves, in addition to the System prompt above -- overridable per question from the chat page itself. "(none)" means no agent specialization at all.';

  // agentSelectInput builds the "Default agent" <select> for one detail form from
  // agentOptionsCache -- "(none)" first, then every configured agent (admin-typed names, so only
  // ever set via textContent).
  function agentSelectInput(id, selected) {
    const el = document.createElement('select');
    el.id = id;
    el.className = 'field';
    const none = document.createElement('option');
    none.value = '';
    none.textContent = '(none)';
    el.appendChild(none);
    for (const a of agentOptionsCache) {
      const opt = document.createElement('option');
      opt.value = a.id;
      opt.textContent = a.name;
      el.appendChild(opt);
    }
    el.value = selected || '';
    return el;
  }

  // buildSettingsForm builds the field grid for one model: v is a plain values object with every
  // domain.ChatModel-shaped field this form edits (name/model/position/base_url/has_api_key/
  // web_search_*/system_prompt/default_agent_id/max_context_tokens/.../max_output_tokens).
  // opts.identity adds Display name / Model id / Position (the Add-model form keeps those as
  // separate top-level fields instead). Every row -- there is no more separate "Default entry"
  // shape -- gets its own connection, web search, system prompt and agent fields. Returns
  // { el, inputs }; inputs are read back with readSettings.
  function buildSettingsForm(prefix, v, opts) {
    const grid = document.createElement('div');
    grid.className = 'chat-model-detail-grid';
    const inputs = {};
    const add = (key, input, label, hint, wide) => {
      inputs[key] = input;
      grid.appendChild(detailRow(input, label, hint, wide));
    };
    const checkRow = (key, id, checked, label, hint) => {
      const input = document.createElement('input');
      input.type = 'checkbox';
      input.id = id;
      input.checked = !!checked;
      inputs[key] = input;
      const row = document.createElement('div');
      row.className = 'form-row form-row-check';
      const lab = document.createElement('label');
      lab.htmlFor = id;
      lab.appendChild(input);
      lab.appendChild(document.createTextNode(' ' + label));
      row.appendChild(lab);
      row.appendChild(hintButton(hint));
      grid.appendChild(row);
      return input;
    };
    if (opts.identity) {
      add('name', detailInput(prefix + '-name', 'text', v.name, { maxlength: '100' }), 'Display name', 'Label shown in the Model dropdown (up to 100 characters).');
      add('model', detailInput(prefix + '-model', 'text', v.model, { maxlength: '200' }), 'Model id', 'Sent as the request\'s model field to this row\'s own chat endpoint (up to 200 characters). Must be unique in this list. The active model\'s id can\'t be changed.');
      add('position', detailInput(prefix + '-position', 'number', v.position || 0, { step: '1' }), 'Position', 'Ascending sort order in the Model dropdown; ties sort by name.');
    }
    add('baseURL', detailInput(prefix + '-base-url', 'text', v.base_url || '', { placeholder: 'http://localhost:8000/v1' }), 'Base URL', HINT_BASE_URL);
    add('apiKey', detailInput(prefix + '-api-key', 'password', '', { autocomplete: 'new-password', placeholder: v.has_api_key ? 'Leave blank to keep the current key' : '' }), 'API key', HINT_API_KEY);
    checkRow('clearAPIKey', prefix + '-clear-api-key', false, 'Remove the stored API key', HINT_CLEAR_API_KEY).disabled = !v.has_api_key;
    checkRow('webSearchEnabled', prefix + '-web-search-enabled', v.web_search_enabled, 'Search the web', HINT_WEB_SEARCH_ENABLED);
    add('webSearchBaseURL', detailInput(prefix + '-web-search-base-url', 'text', v.web_search_base_url || '', { placeholder: 'http://127.0.0.1:8888' }), 'SearXNG base URL', HINT_WEB_SEARCH_BASE_URL);
    add('webSearchResultCount', detailInput(prefix + '-web-search-result-count', 'number', v.web_search_result_count || 0, { step: '1', min: '0' }), 'Web search result count', HINT_WEB_SEARCH_RESULT_COUNT);
    add('systemPrompt', detailInput(prefix + '-system-prompt', 'textarea', v.system_prompt || '', { rows: '8' }), 'System prompt', HINT_SYSTEM_PROMPT, true);
    add('defaultAgent', agentSelectInput(prefix + '-default-agent', v.default_agent_id), 'Default agent', HINT_DEFAULT_AGENT);
    add('maxContext', detailInput(prefix + '-max-context', 'number', v.max_context_tokens || 0, { step: '1', min: '0' }), 'Max context tokens', HINT_CONTEXT);
    add('timeout', detailInput(prefix + '-timeout', 'number', v.completion_timeout_seconds || 0, { step: '1', min: '0', max: '1800' }), 'Completion timeout (s)', HINT_TIMEOUT);
    checkRow('thinkingSupported', prefix + '-thinking-supported', v.thinking_supported, 'Supports thinking switch', HINT_THINKING_SUPPORTED);
    add('addition', detailInput(prefix + '-addition', 'textarea', v.system_prompt_addition || '', { rows: '6' }), 'System prompt addition', HINT_ADDITION, true);
    const sampling = document.createElement('fieldset');
    sampling.className = 'chat-model-sampling';
    const legend = document.createElement('legend');
    legend.textContent = 'Sampling (blank = backend default)';
    sampling.appendChild(legend);
    const addSampling = (key, input, label, hint) => {
      inputs[key] = input;
      sampling.appendChild(detailRow(input, label, hint));
    };
    addSampling('temperature', detailInput(prefix + '-temperature', 'number', v.temperature, { step: '0.05', min: '0', max: '2' }), 'Temperature', 'Randomness, 0 to 2. Blank = the backend\'s own default. 0 is a real value (greedy), not "unset".');
    addSampling('topP', detailInput(prefix + '-top-p', 'number', v.top_p, { step: '0.05', min: '0.05', max: '1' }), 'Top-p', 'Nucleus sampling, greater than 0 and at most 1. Blank = the backend\'s own default.');
    addSampling('topK', detailInput(prefix + '-top-k', 'number', v.top_k, { step: '1', min: '0' }), 'Top-k', 'Keep only the k most likely tokens (0 or more; sent as top_k). Blank = the backend\'s own default. 0 is sent as 0 (most backends treat it as off).');
    addSampling('maxOutput', detailInput(prefix + '-max-output', 'number', v.max_output_tokens, { step: '1', min: '1' }), 'Max output tokens', HINT_MAX_OUTPUT);
    grid.appendChild(sampling);
    return { el: grid, inputs };
  }

  // blank -> null, never 0: a 0 temperature/top-k is a real, explicit value.
  function nullableNumber(el, parse) {
    const raw = el.value.trim();
    if (raw === '') return null;
    // A type=number input never holds unparseable text (the browser sanitizes it to ''), so parse
    // cannot yield NaN here.
    return parse(raw);
  }

  // readSettings reads a form built by buildSettingsForm back into API fields. Context/timeout
  // blank -> 0; sampling blank -> null. api_key blank means "unchanged" server-side (see
  // chatModelBody's doc comment) unless clear_api_key is set.
  function readSettings(inputs) {
    return {
      base_url: inputs.baseURL.value,
      api_key: inputs.apiKey.value,
      clear_api_key: inputs.clearAPIKey.checked,
      web_search_enabled: inputs.webSearchEnabled.checked,
      web_search_base_url: inputs.webSearchBaseURL.value,
      web_search_result_count: Number.parseInt(inputs.webSearchResultCount.value, 10) || 0,
      system_prompt: inputs.systemPrompt.value,
      default_agent_id: inputs.defaultAgent.value,
      max_context_tokens: Number.parseInt(inputs.maxContext.value, 10) || 0,
      completion_timeout_seconds: Number.parseInt(inputs.timeout.value, 10) || 0,
      temperature: nullableNumber(inputs.temperature, Number),
      top_p: nullableNumber(inputs.topP, Number),
      top_k: nullableNumber(inputs.topK, (r) => Number.parseInt(r, 10)),
      max_output_tokens: nullableNumber(inputs.maxOutput, (r) => Number.parseInt(r, 10)),
      thinking_supported: inputs.thinkingSupported.checked,
      system_prompt_addition: inputs.addition.value,
    };
  }

  function closeDetail() {
    if (!openDetail) return;
    openDetail.tr.remove();
    openDetail.btn.setAttribute('aria-expanded', 'false');
    openDetail = null;
    renderTokenUsageDonut();
  }

  function textButton(label, onClick) {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.textContent = label;
    btn.addEventListener('click', onClick);
    return btn;
  }

  // toggleDetail expands the detail <tr> directly under rowTr (one open at a time; toggling the
  // open one closes it). save(errEl, inputs) does the persisting.
  function toggleDetail(key, rowTr, btn, values, opts, save) {
    const wasOpen = openDetail && openDetail.key === key;
    closeDetail();
    if (wasOpen) return;
    const form = buildSettingsForm('chat-model-detail-' + (detailSeq++), values, opts);
    const tr = document.createElement('tr');
    tr.className = 'chat-model-detail';
    const td = document.createElement('td');
    td.colSpan = DETAIL_COLUMNS;
    td.appendChild(form.el);
    const errEl = document.createElement('span');
    errEl.className = 'error-text chat-model-detail-error';
    const actions = document.createElement('div');
    actions.className = 'chat-model-detail-actions';
    actions.appendChild(textButton('Save', () => save(errEl, form.inputs)));
    const cancel = textButton('Cancel', closeDetail);
    cancel.className = 'text-button';
    actions.appendChild(cancel);
    actions.appendChild(errEl);
    td.appendChild(actions);
    tr.appendChild(td);
    rowTr.after(tr);
    btn.setAttribute('aria-expanded', 'true');
    openDetail = { key, tr, btn, inputs: form.inputs };
    // Editing a field previews the budget in the donut straight away.
    td.addEventListener('input', renderTokenUsageDonut);
    renderTokenUsageDonut();
  }

  function textCell(text) {
    const td = document.createElement('td');
    td.textContent = text;
    return td;
  }

  const contextSummary = (n) => (n > 0 ? String(n) : '0 = no trimming');
  const timeoutSummary = (n) => (n > 0 ? n + 's' : 'default');
  // thinkingSummary is the Models table's Thinking cell: whether the model has the switch --
  // always on by default when it does, no separate per-model setting for that.
  const thinkingSummary = (supported) => (supported ? 'Supported, on by default' : 'No');

  function editButton(onClick) {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'text-button';
    setIconLabel(btn, 'edit', 'Edit');
    btn.setAttribute('aria-expanded', 'false');
    btn.addEventListener('click', onClick);
    return btn;
  }

  // makeDefaultButton is the Default column's one clear action for a non-default row: PATCHes
  // just is_default -- the server (demoteOtherDefault) atomically clears it on whichever other
  // row currently holds it, so there is never a moment with zero or two default rows (see
  // domain.ChatModel.IsDefault's own doc comment). A free-typed checkbox someone could tick on
  // every row (or none) would not give that atomicity; a single "make this one the default" action
  // per row does.
  function makeDefaultButton(m) {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'text-button';
    btn.textContent = 'Make default';
    btn.addEventListener('click', () => saveChatModelRow(m, { is_default: true }));
    return btn;
  }

  // defaultCell is the Models table's "default" column: the row flagged IsDefault just says so
  // (no action -- it already is); every other row gets makeDefaultButton.
  function defaultCell(m) {
    const td = document.createElement('td');
    if (m.is_default) {
      td.textContent = 'Default';
    } else {
      td.appendChild(makeDefaultButton(m));
    }
    return td;
  }

  function chatModelRowCells(m) {
    const enabled = document.createElement('input');
    enabled.type = 'checkbox';
    enabled.checked = !!m.enabled;
    enabled.setAttribute('aria-label', 'Enabled');
    // Toggling Enabled saves immediately (full body: the saved row with only enabled changed). A
    // refusal (disabling the active or the default row) reloads the list so the checkbox snaps
    // back, and shows the server's own refusal message on the section status line (see
    // saveChatModelRow) -- msgChatModelIsActive/msgChatModelIsDefault, never a raw unexplained
    // failure.
    enabled.addEventListener('change', () => saveChatModelRow(m, { enabled: enabled.checked }));
    const enabledCell = document.createElement('td');
    enabledCell.appendChild(enabled);
    const actions = document.createElement('td');
    actions.className = 'actions';
    const editBtn = editButton(() => {
      toggleDetail(m.id, editBtn.closest('tr'), editBtn, m, { identity: true },
        (errEl, inputs) => saveChatModelRow(m, Object.assign(readSettings(inputs), {
          name: inputs.name.value,
          model: inputs.model.value,
          position: Number.parseInt(inputs.position.value, 10) || 0,
        }), errEl));
    });
    actions.appendChild(editBtn);
    const delBtn = document.createElement('button');
    delBtn.type = 'button';
    delBtn.className = 'text-button';
    setIconLabel(delBtn, 'delete', 'Delete');
    // A refusal (deleting the active or the default row) shows the server's own message on the
    // section status line (see deleteChatModel) -- same refusal-surfacing convention as Enabled
    // above, never a raw unexplained failure.
    delBtn.addEventListener('click', () => deleteChatModel(m));
    actions.appendChild(delBtn);
    return [
      textCell(m.name), textCell(m.model), enabledCell, defaultCell(m),
      textCell(contextSummary(m.max_context_tokens || 0)), textCell(timeoutSummary(m.completion_timeout_seconds || 0)),
      textCell(thinkingSummary(m.thinking_supported)),
      textCell(String(m.position || 0)), actions,
    ];
  }

  // renderModelsTable draws every configured row, one line each (no more separate always-first
  // "Default" row -- the one flagged IsDefault renders through this same path, see defaultCell);
  // an expanded detail row is a sibling <tr> inserted on demand. Any re-render collapses it.
  function renderModelsTable() {
    openDetail = null;
    clear(chatModelsTableEl);
    chatModelsTableEl.appendChild(buildTable(
      [{ label: 'name' }, { label: 'model id' }, { label: 'enabled' }, { label: 'default' }, { label: 'context' }, { label: 'timeout' }, { label: 'thinking' }, { label: 'position' }, { label: '' }],
      chatModelsCache,
      chatModelRowCells,
    ));
  }

  function renderChatModels(models) {
    chatModelsCache = models;
    chatModelsLoaded = true;
    renderModelsTable();
    if (models.length === 0) {
      chatModelsStatusEl.style.color = 'var(--ink-muted)';
      chatModelsStatusEl.textContent = 'No chat models configured yet -- click "Add model" below to add one.';
    }
    renderTokenUsageDonut();
  }

  async function loadChatModels() {
    try {
      const models = await getJSON('/admin/api/chat-models');
      chatModelsStatusEl.textContent = '';
      renderChatModels(Array.isArray(models) ? models : []);
    } catch (err) {
      chatModelsCache = [];
      chatModelsLoaded = false;
      openDetail = null;
      clear(chatModelsTableEl);
      setChatModelsError('Could not load models: ' + err.message);
    }
    // The Model dropdown (Active model) lists these rows, so it follows every change to them.
    await loadActiveModel();
  }

  // The Add model form keeps its detail fields in a collapsed <details> (same builder as a row's
  // detail form); rebuilt after every successful add so it starts from defaults again. Built only
  // once agentOptionsCache has loaded (see init below), so the "Default agent" select starts
  // populated.
  let addInputs = null;
  function renderAddAdvanced() {
    clear(chatModelNewAdvancedEl.querySelector('.chat-model-new-advanced-body'));
    const form = buildSettingsForm('chat-model-new', {}, { identity: false });
    addInputs = form.inputs;
    chatModelNewAdvancedEl.querySelector('.chat-model-new-advanced-body').appendChild(form.el);
  }

  async function addChatModel() {
    setButtonLoading(addChatModelBtn, true, 'Adding…');
    chatModelAddStatusEl.textContent = '';
    try {
      await postJSON('/admin/api/chat-models', {
        name: chatModelNewNameEl.value,
        model: chatModelNewModelEl.value,
        enabled: true,
        position: Number.parseInt(chatModelNewPositionEl.value, 10) || 0,
        ...readSettings(addInputs),
      });
      chatModelNewNameEl.value = '';
      chatModelNewModelEl.value = '';
      chatModelNewPositionEl.value = '0';
      renderAddAdvanced();
      await loadChatModels();
    } catch (err) {
      chatModelAddStatusEl.style.color = 'var(--accent)';
      chatModelAddStatusEl.textContent = 'Could not add: ' + err.message;
    } finally {
      setButtonLoading(addChatModelBtn, false);
    }
  }

  addChatModelBtn.addEventListener('click', addChatModel);

  // loadEmbeddingProviderOptions populates "Embedding provider" from every configured HTTP
  // embedding endpoint, mirroring loadAgentOptions' pattern -- best-effort: a failure just leaves
  // the built-in "(none)" option.
  async function loadEmbeddingProviderOptions() {
    while (visionSimilarityProviderEl.options.length > 1) visionSimilarityProviderEl.remove(1);
    try {
      const endpoints = await getJSON('/admin/api/embeddings/endpoints');
      for (const e of endpoints) {
        const opt = document.createElement('option');
        opt.value = e.id;
        opt.textContent = e.name + ' (' + e.id + ')';
        visionSimilarityProviderEl.appendChild(opt);
      }
    } catch (err) {
      // Leave just the "(none)" option in place.
    }
  }

  // applyChatVision mirrors admin_embedding_endpoint.js's API-key masking convention exactly.
  function applyChatVision(v) {
    visionSimilarityEnabledEl.checked = !!v.similarity_enabled;
    visionSimilarityProviderEl.value = v.similarity_provider_id || '';
    visionCaptionEnabledEl.checked = !!v.caption_enabled;
    visionCaptionBaseURLEl.value = v.caption_base_url || '';
    visionCaptionModelEl.value = v.caption_model || '';
    visionCaptionAPIKeyEl.value = '';
    visionCaptionAPIKeyEl.placeholder = v.has_caption_api_key ? 'Leave blank to keep the current key' : '';
    visionClearCaptionAPIKeyEl.checked = false;
    visionClearCaptionAPIKeyEl.disabled = !v.has_caption_api_key;
  }

  // The chat-vision fetch and loadEmbeddingProviderOptions hit disjoint endpoints -- run
  // concurrently -- disjoint endpoints should never be fetched in sequence. loadEmbeddingProviderOptions must finish
  // before applyChatVision sets the select (Promise.allSettled guarantees this).
  async function loadChatVision() {
    const [visionResult] = await Promise.allSettled([
      getJSON('/admin/api/chat-vision'),
      loadEmbeddingProviderOptions(),
    ]);
    if (visionResult.status === 'fulfilled') {
      applyChatVision(visionResult.value);
    } else {
      visionSettingsStatusEl.style.color = 'var(--accent)';
      visionSettingsStatusEl.textContent = 'Could not load vision settings: ' + visionResult.reason.message;
    }
  }

  async function saveChatVision() {
    setButtonLoading(saveVisionSettingsBtn, true, 'Saving…');
    visionSettingsStatusEl.textContent = '';
    try {
      await patchJSON('/admin/api/chat-vision', {
        similarity_enabled: visionSimilarityEnabledEl.checked,
        similarity_provider_id: visionSimilarityProviderEl.value,
        caption_enabled: visionCaptionEnabledEl.checked,
        caption_base_url: visionCaptionBaseURLEl.value,
        caption_model: visionCaptionModelEl.value,
        caption_api_key: visionCaptionAPIKeyEl.value,
        clear_caption_api_key: visionClearCaptionAPIKeyEl.checked,
      });
      visionSettingsStatusEl.style.color = 'var(--ink-muted)';
      visionSettingsStatusEl.textContent = 'Saved.';
      // Re-fetch so the API-key field reflects the masked state, same post-save refresh as
      // saveChatModelRow, same convention throughout this file.
      await loadChatVision();
    } catch (err) {
      visionSettingsStatusEl.style.color = 'var(--accent)';
      visionSettingsStatusEl.textContent = 'Could not save: ' + err.message;
    } finally {
      setButtonLoading(saveVisionSettingsBtn, false);
    }
  }

  saveVisionSettingsBtn.addEventListener('click', saveChatVision);

  // applyChatAudio mirrors applyChatVision's API-key masking convention exactly.
  function applyChatAudio(a) {
    audioTranscribeEnabledEl.checked = !!a.transcribe_enabled;
    audioTranscribeBaseURLEl.value = a.transcribe_base_url || '';
    audioTranscribeModelEl.value = a.transcribe_model || '';
    audioTranscribeAPIKeyEl.value = '';
    audioTranscribeAPIKeyEl.placeholder = a.has_transcribe_api_key ? 'Leave blank to keep the current key' : '';
    audioClearTranscribeAPIKeyEl.checked = false;
    audioClearTranscribeAPIKeyEl.disabled = !a.has_transcribe_api_key;
  }

  async function loadChatAudio() {
    try {
      applyChatAudio(await getJSON('/admin/api/chat-audio'));
    } catch (err) {
      audioSettingsStatusEl.style.color = 'var(--accent)';
      audioSettingsStatusEl.textContent = 'Could not load audio settings: ' + err.message;
    }
  }

  async function saveChatAudio() {
    setButtonLoading(saveAudioSettingsBtn, true, 'Saving…');
    audioSettingsStatusEl.textContent = '';
    try {
      await patchJSON('/admin/api/chat-audio', {
        transcribe_enabled: audioTranscribeEnabledEl.checked,
        transcribe_base_url: audioTranscribeBaseURLEl.value,
        transcribe_model: audioTranscribeModelEl.value,
        transcribe_api_key: audioTranscribeAPIKeyEl.value,
        clear_transcribe_api_key: audioClearTranscribeAPIKeyEl.checked,
      });
      audioSettingsStatusEl.style.color = 'var(--ink-muted)';
      audioSettingsStatusEl.textContent = 'Saved.';
      // Re-fetch so the API-key field reflects the masked state, same post-save refresh as
      // saveChatVision.
      await loadChatAudio();
    } catch (err) {
      audioSettingsStatusEl.style.color = 'var(--accent)';
      audioSettingsStatusEl.textContent = 'Could not save: ' + err.message;
    } finally {
      setButtonLoading(saveAudioSettingsBtn, false);
    }
  }

  saveAudioSettingsBtn.addEventListener('click', saveChatAudio);

  // applyGPUModeSettings mirrors admin_embedding_endpoint.js's API-key masking convention exactly.
  function applyGPUModeSettings(g) {
    gpuModeEnabledEl.checked = !!g.enabled;
    gpuModeControlBaseURLEl.value = g.control_base_url || '';
    gpuModeControlAPIKeyEl.value = '';
    gpuModeControlAPIKeyEl.placeholder = g.has_control_api_key ? 'Leave blank to keep the current token' : '';
    gpuModeClearControlAPIKeyEl.checked = false;
    gpuModeClearControlAPIKeyEl.disabled = !g.has_control_api_key;
    gpuModeSwitchTimeoutSecondsEl.value = g.switch_timeout_seconds || 0;
  }

  async function loadGPUModeSettings() {
    try {
      applyGPUModeSettings(await getJSON('/admin/api/gpu-mode'));
    } catch (err) {
      gpuModeSettingsStatusEl.style.color = 'var(--accent)';
      gpuModeSettingsStatusEl.textContent = 'Could not load GPU mode settings: ' + err.message;
    }
  }

  async function saveGPUModeSettings() {
    setButtonLoading(saveGPUModeSettingsBtn, true, 'Saving…');
    gpuModeSettingsStatusEl.textContent = '';
    try {
      await patchJSON('/admin/api/gpu-mode', {
        enabled: gpuModeEnabledEl.checked,
        control_base_url: gpuModeControlBaseURLEl.value,
        control_api_key: gpuModeControlAPIKeyEl.value,
        clear_control_api_key: gpuModeClearControlAPIKeyEl.checked,
        switch_timeout_seconds: Number.parseInt(gpuModeSwitchTimeoutSecondsEl.value, 10) || 0,
      });
      gpuModeSettingsStatusEl.style.color = 'var(--ink-muted)';
      gpuModeSettingsStatusEl.textContent = 'Saved.';
      // Re-fetch so the API-key field reflects the masked state, same post-save refresh as
      // saveChatVision, same convention throughout this file.
      await loadGPUModeSettings();
    } catch (err) {
      gpuModeSettingsStatusEl.style.color = 'var(--accent)';
      gpuModeSettingsStatusEl.textContent = 'Could not save: ' + err.message;
    } finally {
      setButtonLoading(saveGPUModeSettingsBtn, false);
    }
  }

  saveGPUModeSettingsBtn.addEventListener('click', saveGPUModeSettings);

  // initChatModels loads everything the Models section's forms need before building them:
  // agentOptionsCache (every detail form's "Default agent" select) and enabledServerPrompts (the
  // context-budget donut) are disjoint fetches, run concurrently -- then the Add-model form is
  // built (so its own Default agent select starts populated) and the models list itself loads.
  async function initChatModels() {
    await Promise.allSettled([loadAgentOptions(), loadEnabledServerPrompts()]);
    renderAddAdvanced();
    await loadChatModels();
  }

  renderAdminNav();
  wireSignOut();
  void initChatModels();
  void loadChatVision();
  void loadChatAudio();
  void loadGPUModeSettings();

  // Node test-runner export only; no-op in a browser <script> tag.
  if (typeof module !== 'undefined' && module.exports) {
    module.exports = {
      renderTokenUsageDonut, loadAgentOptions, loadEnabledServerPrompts, initChatModels,
      applyChatVision, loadChatVision, saveChatVision, loadEmbeddingProviderOptions,
      applyChatAudio, loadChatAudio, saveChatAudio,
      applyGPUModeSettings, loadGPUModeSettings, saveGPUModeSettings,
      renderChatModels, loadChatModels, addChatModel, deleteChatModel, saveChatModelRow,
      loadActiveModel, applyActiveModel, renderActiveModel,
    };
  }

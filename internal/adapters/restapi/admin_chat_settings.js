  const chatEnabledEl = document.getElementById('chat-enabled');
  const chatBaseURLEl = document.getElementById('chat-base-url');
  const chatDefaultModelEl = document.getElementById('chat-default-model');
  const chatCompletionTimeoutSecondsEl = document.getElementById('chat-completion-timeout-seconds');
  const chatAPIKeyEl = document.getElementById('chat-api-key');
  const chatClearAPIKeyEl = document.getElementById('chat-clear-api-key');
  const chatSystemPromptEl = document.getElementById('chat-system-prompt');
  const chatMaxContextTokensEl = document.getElementById('chat-max-context-tokens');
  const chatWebSearchEnabledEl = document.getElementById('chat-web-search-enabled');
  const chatWebSearchBaseURLEl = document.getElementById('chat-web-search-base-url');
  const chatWebSearchResultCountEl = document.getElementById('chat-web-search-result-count');
  const chatDefaultAgentEl = document.getElementById('chat-default-agent');
  const chatSettingsStatusEl = document.getElementById('chat-settings-status');
  const saveChatSettingsBtn = document.getElementById('save-chat-settings-btn');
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

  const gpuModeEnabledEl = document.getElementById('gpu-mode-enabled');
  const gpuModeControlBaseURLEl = document.getElementById('gpu-mode-control-base-url');
  const gpuModeControlAPIKeyEl = document.getElementById('gpu-mode-control-api-key');
  const gpuModeClearControlAPIKeyEl = document.getElementById('gpu-mode-clear-control-api-key');
  const gpuModeSwitchTimeoutSecondsEl = document.getElementById('gpu-mode-switch-timeout-seconds');
  const saveGPUModeSettingsBtn = document.getElementById('save-gpu-mode-settings-btn');
  const gpuModeSettingsStatusEl = document.getElementById('gpu-mode-settings-status');

  // enabledServerPrompts is populated once by loadChatEndpoint, then re-rendered on every prompt
  // textarea change, so the split updates live without needing a save.
  let enabledServerPrompts = [];

  // renderTokenUsageDonut is the settings-page counterpart of index.js's per-turn donut: with no
  // live turn to read, it estimates each piece from the form via admin.js's estimateTokensClient.
  // Prompts are shown against max conversation length as "remaining" budget; at 0 budget, it just
  // compares the two prompt pieces.
  function renderTokenUsageDonut() {
    clear(chatTokenUsageEl);
    const globalTokens = estimateTokensClient(chatSystemPromptEl.value);
    const toolTokens = enabledServerPrompts.reduce((sum, p) => sum + estimateTokensClient(p), 0);
    const maxTokens = Number.parseInt(chatMaxContextTokensEl.value, 10) || 0;
    const segments = [
      { label: 'Global prompt', value: globalTokens, color: 'var(--chart-1)' },
      { label: 'Active MCP server prompts', value: toolTokens, color: 'var(--chart-2)' },
    ];
    if (maxTokens > 0) {
      segments.push({ label: 'Remaining for context/history', value: Math.max(0, maxTokens - globalTokens - toolTokens), color: 'var(--rule)' });
    }
    chatTokenUsageEl.appendChild(buildDonutSVG(segments));
    chatTokenUsageEl.appendChild(buildDonutLegend(segments));
  }

  chatSystemPromptEl.addEventListener('input', renderTokenUsageDonut);
  chatMaxContextTokensEl.addEventListener('input', renderTokenUsageDonut);

  // applyChatEndpoint mirrors admin_embedding_endpoint.js's API-key masking: the server never
  // echoes a stored key, so the field starts blank; has_api_key only drives the placeholder/
  // remove-key UI.
  function applyChatEndpoint(c) {
    chatEnabledEl.checked = !!c.enabled;
    chatBaseURLEl.value = c.base_url || '';
    chatDefaultModelEl.value = c.model || '';
    chatCompletionTimeoutSecondsEl.value = c.completion_timeout_seconds || 0;
    chatAPIKeyEl.value = '';
    chatAPIKeyEl.placeholder = c.has_api_key ? 'Leave blank to keep the current key' : '';
    chatClearAPIKeyEl.checked = false;
    chatClearAPIKeyEl.disabled = !c.has_api_key;
    chatSystemPromptEl.value = c.system_prompt || '';
    chatMaxContextTokensEl.value = c.max_context_tokens || 0;
    chatWebSearchEnabledEl.checked = !!c.web_search_enabled;
    chatWebSearchBaseURLEl.value = c.web_search_base_url || '';
    chatWebSearchResultCountEl.value = c.web_search_result_count || 0;
    chatDefaultAgentEl.value = c.default_agent_id || '';
  }

  // loadAgentOptions populates "Default agent" from every configured agent, including disabled
  // ones (so one can be pre-selected before enabling). Best-effort: a failure just leaves the
  // built-in "(none)" option.
  async function loadAgentOptions() {
    while (chatDefaultAgentEl.options.length > 1) chatDefaultAgentEl.remove(1);
    try {
      const agents = await getJSON('/admin/api/agents');
      for (const a of agents) {
        const opt = document.createElement('option');
        opt.value = a.id;
        opt.textContent = a.name;
        chatDefaultAgentEl.appendChild(opt);
      }
    } catch (err) {
      // Leave just the "(none)" option in place.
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
  }

  // The chat-endpoint fetch, loadEnabledServerPrompts, and loadAgentOptions hit disjoint endpoints
  // -- run concurrently, not three round-trips in sequence. loadAgentOptions must finish before
  // applyChatEndpoint sets the select (Promise.allSettled guarantees this).
  async function loadChatEndpoint() {
    const [endpointResult] = await Promise.allSettled([
      getJSON('/admin/api/chat-endpoint'),
      loadEnabledServerPrompts(),
      loadAgentOptions(),
    ]);
    if (endpointResult.status === 'fulfilled') {
      applyChatEndpoint(endpointResult.value);
    } else {
      chatSettingsStatusEl.style.color = 'var(--accent)';
      chatSettingsStatusEl.textContent = 'Could not load chat settings: ' + endpointResult.reason.message;
    }
    renderTokenUsageDonut();
  }

  async function saveChatEndpoint() {
    setButtonLoading(saveChatSettingsBtn, true, 'Saving…');
    chatSettingsStatusEl.textContent = '';
    try {
      await patchJSON('/admin/api/chat-endpoint', {
        base_url: chatBaseURLEl.value,
        api_key: chatAPIKeyEl.value,
        clear_api_key: chatClearAPIKeyEl.checked,
        model: chatDefaultModelEl.value,
        completion_timeout_seconds: Number.parseInt(chatCompletionTimeoutSecondsEl.value, 10) || 0,
        enabled: chatEnabledEl.checked,
        system_prompt: chatSystemPromptEl.value,
        max_context_tokens: Number.parseInt(chatMaxContextTokensEl.value, 10) || 0,
        web_search_enabled: chatWebSearchEnabledEl.checked,
        web_search_base_url: chatWebSearchBaseURLEl.value,
        web_search_result_count: Number.parseInt(chatWebSearchResultCountEl.value, 10) || 0,
        default_agent_id: chatDefaultAgentEl.value,
      });
      chatSettingsStatusEl.style.color = 'var(--ink-muted)';
      chatSettingsStatusEl.textContent = 'Saved.';
      // Re-fetch so the API-key field reflects the masked state, not what was just typed --
      // same post-save refresh as admin_embedding_endpoint.js.
      await loadChatEndpoint();
      // The Model dropdown's "Default (<id>)" label shows the endpoint's model id, so refresh it too.
      await loadActiveModel();
    } catch (err) {
      chatSettingsStatusEl.style.color = 'var(--accent)';
      chatSettingsStatusEl.textContent = 'Could not save: ' + err.message;
    } finally {
      setButtonLoading(saveChatSettingsBtn, false);
    }
  }

  saveChatSettingsBtn.addEventListener('click', saveChatEndpoint);

  // ---- Model select (Chat endpoint section): the one chat model every user talks to (admin-only switch) ----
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
    return row ? row.name : id;
  }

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

  // renderActiveModelSelect rebuilds the dropdown: Default, then every enabled row. Names are
  // admin-typed, so they only ever go in via textContent. A selected id that is no longer an
  // enabled row gets a disabled "(removed)" option so the select never shows a wrong value.
  function renderActiveModelSelect(st) {
    const keep = activeModelDirty ? activeModelSelectEl.value : null;
    clear(activeModelSelectEl);
    addActiveModelOption('', activeModelName('', st));
    const enabled = chatModelsCache.filter((m) => m.enabled);
    for (const m of enabled) addActiveModelOption(m.id, m.name);
    let want = st.in_progress ? st.target_model_id : st.active_model_id;
    if (keep !== null) want = keep;
    want = want || '';
    if (want !== '' && !enabled.some((m) => m.id === want)) {
      addActiveModelOption(want, want + ' (removed)', true);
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
      const finished = prev && prev.in_progress && !st.in_progress && !st.last_error;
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
  const addChatModelBtn = document.getElementById('add-chat-model-btn');
  const chatModelAddStatusEl = document.getElementById('chat-model-add-status');

  function setChatModelsError(msg) {
    chatModelsStatusEl.style.color = 'var(--accent)';
    chatModelsStatusEl.textContent = msg;
  }

  // deleteChatModelRequest is a local DELETE helper: admin.js's deleteRequest always parses a JSON
  // body, but this endpoint answers 204 No Content.
  async function deleteChatModelRequest(url) {
    await checkResponse(await fetch(url, { method: 'DELETE' }));
  }

  function chatModelBody(m) {
    return { name: m.name, model: m.model, enabled: m.enabled, position: m.position };
  }

  // saveChatModelRow PATCHes one row (full replace) from its inline inputs, then reloads the list.
  async function saveChatModelRow(m, inputs) {
    chatModelsStatusEl.textContent = '';
    try {
      await patchJSON('/admin/api/chat-models/' + encodeURIComponent(m.id), chatModelBody({
        name: inputs.name.value,
        model: inputs.model.value,
        enabled: inputs.enabled.checked,
        position: Number.parseInt(inputs.position.value, 10) || 0,
      }));
      await loadChatModels();
    } catch (err) {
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

  function chatModelInput(type, value, label) {
    const el = document.createElement('input');
    el.type = type;
    el.className = 'field';
    el.value = value;
    el.setAttribute('aria-label', label);
    return el;
  }

  function chatModelRowCells(m) {
    const inputs = {
      name: chatModelInput('text', m.name, 'Display name'),
      model: chatModelInput('text', m.model, 'Model id'),
      enabled: chatModelInput('checkbox', '', 'Enabled'),
      position: chatModelInput('number', String(m.position || 0), 'Position'),
    };
    inputs.enabled.className = '';
    inputs.enabled.checked = !!m.enabled;
    // Toggling Enabled saves immediately, along with any other pending edits in this row.
    inputs.enabled.addEventListener('change', () => saveChatModelRow(m, inputs));
    const cell = (el) => {
      const td = document.createElement('td');
      td.appendChild(el);
      return td;
    };
    const actions = document.createElement('td');
    actions.className = 'actions';
    const saveBtn = document.createElement('button');
    saveBtn.type = 'button';
    saveBtn.className = 'text-button';
    saveBtn.textContent = 'Save';
    saveBtn.addEventListener('click', () => saveChatModelRow(m, inputs));
    actions.appendChild(saveBtn);
    const delBtn = document.createElement('button');
    delBtn.type = 'button';
    delBtn.className = 'text-button';
    setIconLabel(delBtn, 'delete', 'Delete');
    delBtn.addEventListener('click', () => deleteChatModel(m));
    actions.appendChild(delBtn);
    return [cell(inputs.name), cell(inputs.model), cell(inputs.enabled), cell(inputs.position), actions];
  }

  function renderChatModels(models) {
    clear(chatModelsTableEl);
    if (models.length === 0) {
      chatModelsStatusEl.style.color = 'var(--ink-muted)';
      chatModelsStatusEl.textContent = 'No selectable models yet -- the instance uses the endpoint\'s own model.';
      return;
    }
    chatModelsTableEl.appendChild(buildTable(
      [{ label: 'name' }, { label: 'model id' }, { label: 'enabled' }, { label: 'position' }, { label: '' }],
      models,
      chatModelRowCells,
    ));
  }

  async function loadChatModels() {
    try {
      const models = await getJSON('/admin/api/chat-models');
      chatModelsStatusEl.textContent = '';
      chatModelsCache = Array.isArray(models) ? models : [];
      renderChatModels(chatModelsCache);
    } catch (err) {
      chatModelsCache = [];
      clear(chatModelsTableEl);
      setChatModelsError('Could not load models: ' + err.message);
    }
    // The Model dropdown (Chat endpoint) lists these rows, so it follows every change to them.
    await loadActiveModel();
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
      });
      chatModelNewNameEl.value = '';
      chatModelNewModelEl.value = '';
      chatModelNewPositionEl.value = '0';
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

  // applyChatVision mirrors applyChatEndpoint's API-key masking convention exactly.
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
  // concurrently, same reasoning as loadChatEndpoint. loadEmbeddingProviderOptions must finish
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
      // saveChatEndpoint.
      await loadChatVision();
    } catch (err) {
      visionSettingsStatusEl.style.color = 'var(--accent)';
      visionSettingsStatusEl.textContent = 'Could not save: ' + err.message;
    } finally {
      setButtonLoading(saveVisionSettingsBtn, false);
    }
  }

  saveVisionSettingsBtn.addEventListener('click', saveChatVision);

  // applyGPUModeSettings mirrors applyChatEndpoint's API-key masking convention exactly.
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
      // saveChatEndpoint/saveChatVision.
      await loadGPUModeSettings();
    } catch (err) {
      gpuModeSettingsStatusEl.style.color = 'var(--accent)';
      gpuModeSettingsStatusEl.textContent = 'Could not save: ' + err.message;
    } finally {
      setButtonLoading(saveGPUModeSettingsBtn, false);
    }
  }

  saveGPUModeSettingsBtn.addEventListener('click', saveGPUModeSettings);

  renderAdminNav();
  wireSignOut();
  void loadChatEndpoint();
  void loadChatModels();
  void loadChatVision();
  void loadGPUModeSettings();

  // Node test-runner export only; no-op in a browser <script> tag.
  if (typeof module !== 'undefined' && module.exports) {
    module.exports = {
      applyChatEndpoint, loadChatEndpoint, saveChatEndpoint, renderTokenUsageDonut, loadAgentOptions,
      applyChatVision, loadChatVision, saveChatVision, loadEmbeddingProviderOptions,
      applyGPUModeSettings, loadGPUModeSettings, saveGPUModeSettings,
      renderChatModels, loadChatModels, addChatModel, deleteChatModel, saveChatModelRow,
      loadActiveModel, applyActiveModel, renderActiveModel,
    };
  }

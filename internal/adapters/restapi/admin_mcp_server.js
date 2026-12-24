  const id = decodeURIComponent(window.location.pathname.split('/').pop());
  const isNew = id === 'new';

  const titleEl = document.getElementById('server-title');
  const metaEl = document.getElementById('server-meta');
  const statusEl = document.getElementById('server-status');
  const form = document.getElementById('server-form');
  const nameEl = document.getElementById('server-name');
  const kindRowEl = document.getElementById('server-kind-row');
  const kindEl = document.getElementById('server-kind');
  const transportRowEl = document.getElementById('server-transport-row');
  const transportEl = document.getElementById('server-transport');
  const commandRowEl = document.getElementById('server-command-row');
  const commandEl = document.getElementById('server-command');
  const argsRowEl = document.getElementById('server-args-row');
  const argsEl = document.getElementById('server-args');
  const baseURLRowEl = document.getElementById('server-base-url-row');
  const baseURLEl = document.getElementById('server-base-url');
  const apiKeyRowEl = document.getElementById('server-api-key-row');
  const apiKeyEl = document.getElementById('server-api-key');
  const generateAPIKeyBtn = document.getElementById('server-generate-api-key-btn');
  const clearAPIKeyRowEl = document.getElementById('server-clear-api-key-row');
  const clearAPIKeyEl = document.getElementById('server-clear-api-key');
  const promptEl = document.getElementById('server-prompt');
  const enabledEl = document.getElementById('server-enabled');
  const gatedEl = document.getElementById('server-web-gated');
  const networkGatedRowEl = document.getElementById('server-network-gated-row');
  const networkGatedEl = document.getElementById('server-network-gated');
  const requireApprovalEl = document.getElementById('server-require-approval');
  const saveBtn = document.getElementById('server-save-btn');
  const deleteBtn = document.getElementById('server-delete-btn');
  const formStatusEl = document.getElementById('server-form-status');
  const listToolsBtn = document.getElementById('server-list-tools-btn');
  const listToolsStatusEl = document.getElementById('server-list-tools-status');
  const listToolsResultEl = document.getElementById('server-list-tools-result');
  const relayCreatedPanelEl = document.getElementById('relay-created-panel');
  const relayCreatedIdEl = document.getElementById('relay-created-id');
  const relayCreatedKeyEl = document.getElementById('relay-created-key');
  const relayCreatedBaseURLEl = document.getElementById('relay-created-base-url');
  const relayCreatedContinueBtn = document.getElementById('relay-created-continue-btn');

  // serverKind is the authoritative kind for THIS page load -- same convention as
  // account_mcp_server.js's own serverKind: the select's own value while creating a new server
  // (kind is only ever chosen at creation time), or the existing row's own kind once loaded.
  let serverKind = 'direct';
  // createdRelayID remembers a just-created relay row's id so relay-created-continue-btn can
  // navigate to its edit page once the admin has copied its credentials.
  let createdRelayID = null;

  // randomAPIKey mints a bearer token client-side -- same as account_mcp_server.js's own helper
  // (see its doc comment for why there's no Math.random() fallback).
  function randomAPIKey() {
    if (typeof crypto === 'undefined' || typeof crypto.getRandomValues !== 'function') {
      throw new TypeError('this browser has no cryptographically secure random number generator');
    }
    const bytes = crypto.getRandomValues(new Uint8Array(32));
    return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
  }

  // updateTransportVisibility shows only the fields relevant to the selected Kind/Transport --
  // matching mcpclient.connect's own switch for "direct" (Command/Arguments for stdio, Base URL/
  // API key for http), and the relay-specific fields (Generate button, hidden/locked Base URL,
  // no Transport/Command/Arguments/network-gating at all -- a relay row is always plain http,
  // see validateMCPServerRequest) for "relay".
  function updateTransportVisibility() {
    const isRelay = serverKind === 'relay';
    const isStdio = transportEl.value === 'stdio' && !isRelay;
    transportRowEl.hidden = isRelay;
    commandRowEl.hidden = !isStdio;
    argsRowEl.hidden = !isStdio;
    networkGatedRowEl.hidden = !isStdio;
    baseURLRowEl.hidden = isRelay ? isNew : isStdio;
    baseURLEl.readOnly = isRelay && !isNew;
    apiKeyRowEl.hidden = isStdio;
    clearAPIKeyRowEl.hidden = isStdio || isRelay;
    generateAPIKeyBtn.hidden = !isRelay;
    if (isRelay) clearAPIKeyEl.disabled = true;
  }
  transportEl.addEventListener('change', updateTransportVisibility);
  kindEl.addEventListener('change', () => {
    serverKind = kindEl.value;
    if (serverKind === 'relay' && !apiKeyEl.value) {
      try {
        apiKeyEl.value = randomAPIKey();
      } catch (err) {
        statusEl.textContent = 'Could not generate an API key: ' + err.message;
      }
    }
    updateTransportVisibility();
  });
  generateAPIKeyBtn.addEventListener('click', () => {
    try {
      apiKeyEl.value = randomAPIKey();
      apiKeyEl.placeholder = '';
      clearAPIKeyEl.checked = false;
    } catch (err) {
      statusEl.textContent = 'Could not generate an API key: ' + err.message;
    }
  });

  if (isNew) {
    titleEl.textContent = 'Add server';
    document.title = 'se. — add mcp server';
    metaEl.hidden = true;
    deleteBtn.hidden = true;
    enabledEl.checked = true;
    clearAPIKeyEl.disabled = true;
    serverKind = kindEl.value;
    updateTransportVisibility();
    form.hidden = false;
  } else {
    deleteBtn.hidden = false;
    kindRowEl.hidden = true;
  }

  function applyServer(s) {
    titleEl.textContent = s.name;
    document.title = 'se. — ' + s.name;
    serverKind = s.kind || 'direct';
    metaEl.textContent = 'ID: ' + s.id + ' · kind: ' + serverKind;

    nameEl.value = s.name;
    transportEl.value = s.transport;
    commandEl.value = s.command || '';
    argsEl.value = (s.args || []).join('\n');
    baseURLEl.value = s.base_url || '';
    // Server never echoes a stored API key (see mcpServerResponse); field starts blank, and
    // blank on save keeps it (see requestBody). has_api_key only drives the placeholder/
    // remove-checkbox UI, so the admin never sees the actual value.
    apiKeyEl.value = '';
    apiKeyEl.placeholder = s.has_api_key ? '(unchanged — a key is already set)' : '';
    clearAPIKeyEl.checked = false;
    clearAPIKeyEl.disabled = !s.has_api_key;
    promptEl.value = s.prompt || '';
    enabledEl.checked = s.enabled;
    gatedEl.checked = s.web_gated;
    networkGatedEl.checked = !!s.network_gated;
    requireApprovalEl.checked = !!s.require_approval;

    updateTransportVisibility();
    form.hidden = false;
  }

  function requestBody() {
    return {
      name: nameEl.value,
      transport: serverKind === 'relay' ? 'http' : transportEl.value,
      kind: serverKind,
      command: serverKind === 'relay' ? '' : commandEl.value,
      args: serverKind === 'relay' ? [] : argsEl.value.split('\n').map((a) => a.trim()).filter((a) => a !== ''),
      // A "relay" row's base_url is computed server-side and must not be sent at all on create
      // (validateMCPServerRequest rejects a non-empty one); on an existing relay row the field is
      // read-only anyway, so resending its own displayed value is harmless.
      base_url: serverKind === 'relay' && isNew ? '' : baseURLEl.value,
      api_key: apiKeyEl.value,
      clear_api_key: clearAPIKeyEl.checked,
      prompt: promptEl.value,
      enabled: enabledEl.checked,
      web_gated: gatedEl.checked,
      network_gated: serverKind === 'relay' ? false : networkGatedEl.checked,
      require_approval: requireApprovalEl.checked,
    };
  }

  // showRelayCreatedPanel is account_mcp_server.js's own helper, same purpose here: a one-time
  // display of a just-created relay row's credentials.
  function showRelayCreatedPanel(created, apiKey) {
    createdRelayID = created.id;
    form.hidden = true;
    relayCreatedIdEl.textContent = created.id;
    relayCreatedKeyEl.textContent = apiKey;
    relayCreatedBaseURLEl.textContent = created.base_url;
    relayCreatedPanelEl.hidden = false;
  }

  relayCreatedContinueBtn.addEventListener('click', () => {
    if (createdRelayID) window.location.href = '/admin/mcp-servers/' + encodeURIComponent(createdRelayID);
  });

  // candidateBody is what the "List tools" probe sees for a not-yet-saved server -- just the
  // fields connect+tools/list needs. id (blank for new) lets the server fall back to the real
  // stored key when api_key is blank -- mirrors admin_embedding_endpoint.js's candidateBody.
  function candidateBody() {
    return {
      id: isNew ? '' : id,
      name: nameEl.value,
      transport: serverKind === 'relay' ? 'http' : transportEl.value,
      command: serverKind === 'relay' ? '' : commandEl.value,
      args: serverKind === 'relay' ? [] : argsEl.value.split('\n').map((a) => a.trim()).filter((a) => a !== ''),
      base_url: baseURLEl.value,
      api_key: apiKeyEl.value,
    };
  }

  // listTools connects using the form's current fields and shows the tools actually exposed --
  // runs automatically after an existing server loads, and on demand via the button, so the
  // admin never has to save first to find out.
  async function listTools() {
    setButtonLoading(listToolsBtn, true, 'Listing…');
    listToolsStatusEl.textContent = '';
    clear(listToolsResultEl);
    try {
      const r = await postJSON('/admin/api/mcp-servers/test', candidateBody());
      if (r.error) {
        listToolsStatusEl.textContent = 'Could not list tools: ' + r.error;
      } else if (!r.tools || r.tools.length === 0) {
        listToolsStatusEl.textContent = 'No tools reported -- fill in the fields above and try again.';
      } else {
        listToolsStatusEl.textContent = r.tools.length + ' tool(s) exposed by this server.';
        r.tools.forEach((t) => listItem(listToolsResultEl, t.name + (t.description ? ' — ' + t.description : '')));
      }
    } catch (err) {
      listToolsStatusEl.textContent = 'Could not list tools: ' + err.message;
    } finally {
      setButtonLoading(listToolsBtn, false);
    }
  }
  listToolsBtn.addEventListener('click', listTools);

  async function load() {
    if (isNew) return;
    try {
      applyServer(await getJSON('/admin/api/mcp-servers/' + encodeURIComponent(id)));
      void listTools();
    } catch (err) {
      titleEl.textContent = 'Not found';
      statusEl.textContent = 'Could not load this server: ' + err.message;
      form.hidden = true;
    }
  }

  form.addEventListener('submit', async (e) => {
    e.preventDefault();
    setButtonLoading(saveBtn, true, 'Saving…');
    formStatusEl.textContent = '';
    try {
      if (isNew) {
        const body = requestBody();
        const created = await postJSON('/admin/api/mcp-servers', body);
        if (created.kind === 'relay') {
          showRelayCreatedPanel(created, body.api_key);
          return;
        }
        window.location.href = '/admin/mcp-servers/' + encodeURIComponent(created.id);
        return;
      }
      await patchJSON('/admin/api/mcp-servers/' + encodeURIComponent(id), requestBody());
      formStatusEl.textContent = 'Saved.';
      await load();
    } catch (err) {
      formStatusEl.textContent = 'Could not save: ' + err.message;
    } finally {
      setButtonLoading(saveBtn, false);
    }
  });

  deleteBtn.addEventListener('click', async () => {
    if (!window.confirm('Delete the "' + nameEl.value + '" server? Its tools will no longer be offered to the chat model.')) return;
    deleteBtn.disabled = true;
    try {
      await deleteRequest('/admin/api/mcp-servers/' + encodeURIComponent(id));
      window.location.href = '/admin/mcp-servers';
    } catch (err) {
      deleteBtn.disabled = false;
      window.alert('Could not delete: ' + err.message);
    }
  });

  renderAdminNav();
  wireSignOut();
  void load();

  // Node test-runner export only; no-op in a browser <script> tag.
  if (typeof module !== 'undefined' && module.exports) {
    module.exports = { applyServer, requestBody, candidateBody, listTools, load, updateTransportVisibility, randomAPIKey, showRelayCreatedPanel };
  }

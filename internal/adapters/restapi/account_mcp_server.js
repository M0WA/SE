  const id = decodeURIComponent(window.location.pathname.split('/').pop());
  const isNew = id === 'new';

  const titleEl = document.getElementById('server-title');
  const metaEl = document.getElementById('server-meta');
  const statusEl = document.getElementById('server-status');
  const form = document.getElementById('server-form');
  const nameEl = document.getElementById('server-name');
  const kindRowEl = document.getElementById('server-kind-row');
  const kindEl = document.getElementById('server-kind');
  const baseURLRowEl = document.getElementById('server-base-url-row');
  const baseURLEl = document.getElementById('server-base-url');
  const apiKeyEl = document.getElementById('server-api-key');
  const generateAPIKeyBtn = document.getElementById('server-generate-api-key-btn');
  const clearAPIKeyEl = document.getElementById('server-clear-api-key');
  const promptEl = document.getElementById('server-prompt');
  const enabledEl = document.getElementById('server-enabled');
  const gatedEl = document.getElementById('server-gated-by-web-search');
  const requireApprovalEl = document.getElementById('server-require-approval');
  const saveBtn = document.getElementById('server-save-btn');
  const deleteBtn = document.getElementById('server-delete-btn');
  const formStatusEl = document.getElementById('server-form-status');
  const relayCreatedPanelEl = document.getElementById('relay-created-panel');
  const relayCreatedIdEl = document.getElementById('relay-created-id');
  const relayCreatedKeyEl = document.getElementById('relay-created-key');
  const relayCreatedBaseURLEl = document.getElementById('relay-created-base-url');
  const relayCreatedContinueBtn = document.getElementById('relay-created-continue-btn');

  // serverKind is the authoritative kind for THIS page load: the select's own value while
  // creating a new server (kind is only ever chosen at creation time), or the existing row's own
  // kind once loaded -- see account_mcp_servers.go's own doc comment on why Kind/BaseURL are
  // never editable past creation. requestBody() always resends this, same as transport:'http'.
  let serverKind = 'direct';
  // createdRelayID remembers a just-created relay row's id so relay-created-continue-btn can
  // navigate to its edit page once the operator has copied its credentials.
  let createdRelayID = null;

  // randomAPIKey mints a bearer token client-side -- a "relay" server's API key is never a
  // password a person needs to remember, just an opaque secret a local-mcp-agent config pastes
  // in verbatim, so generating a strong one beats asking the operator to type one. No
  // Math.random() fallback: every browser this page actually supports has
  // crypto.getRandomValues, and silently degrading a security secret to a non-cryptographic PRNG
  // if it were somehow missing is worse than refusing outright -- callers show the error.
  function randomAPIKey() {
    if (typeof crypto === 'undefined' || typeof crypto.getRandomValues !== 'function') {
      throw new Error('this browser has no cryptographically secure random number generator');
    }
    const bytes = crypto.getRandomValues(new Uint8Array(32));
    return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
  }

  // updateKindVisibility shows/hides the fields that only make sense for one kind: a "relay" row
  // has no client-set Base URL (computed server-side, see relayBaseURLFor) and its API key can
  // never be cleared (msgRelayAPIKeyRequired) -- only replaced.
  function updateKindVisibility() {
    const isRelay = serverKind === 'relay';
    baseURLRowEl.hidden = isRelay && isNew;
    baseURLEl.readOnly = isRelay && !isNew;
    generateAPIKeyBtn.hidden = !isRelay;
    if (isRelay) clearAPIKeyEl.disabled = true;
  }

  // Doesn't load admin.js (see account.js) -- these are small local duplicates of the helpers it needs.
  async function getJSON(url) {
    const resp = await fetch(url);
    if (!resp.ok) throw new Error(await resp.text() || resp.statusText);
    return resp.json();
  }
  async function postJSON(url, body) {
    const resp = await fetch(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    });
    if (!resp.ok) throw new Error(await resp.text() || resp.statusText);
    return resp.json();
  }
  async function patchJSON(url, body) {
    const resp = await fetch(url, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    });
    if (!resp.ok) throw new Error(await resp.text() || resp.statusText);
    return resp.json();
  }
  async function deleteRequest(url) {
    const resp = await fetch(url, { method: 'DELETE' });
    if (!resp.ok) throw new Error(await resp.text() || resp.statusText);
    return resp.json();
  }
  function setButtonLoading(btn, loading, loadingLabel) {
    if (loading) {
      if (btn.dataset.originalLabel === undefined) btn.dataset.originalLabel = btn.textContent;
      btn.disabled = true;
      btn.textContent = loadingLabel || btn.dataset.originalLabel;
    } else {
      btn.disabled = false;
      if (btn.dataset.originalLabel !== undefined) {
        btn.textContent = btn.dataset.originalLabel;
        delete btn.dataset.originalLabel;
      }
    }
  }

  if (isNew) {
    titleEl.textContent = 'Add server';
    document.title = 'se. — add mcp server';
    metaEl.hidden = true;
    deleteBtn.hidden = true;
    enabledEl.checked = true;
    clearAPIKeyEl.disabled = true;
    serverKind = kindEl.value;
    updateKindVisibility();
    form.hidden = false;
  } else {
    deleteBtn.hidden = false;
    kindRowEl.hidden = true;
  }

  kindEl.addEventListener('change', () => {
    serverKind = kindEl.value;
    if (serverKind === 'relay' && !apiKeyEl.value) {
      try {
        apiKeyEl.value = randomAPIKey();
      } catch (err) {
        statusEl.textContent = 'Could not generate an API key: ' + err.message;
      }
    }
    updateKindVisibility();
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

  function applyServer(s) {
    titleEl.textContent = s.name;
    document.title = 'se. — ' + s.name;
    serverKind = s.kind || 'direct';
    metaEl.textContent = 'ID: ' + s.id + ' · kind: ' + serverKind;

    nameEl.value = s.name;
    baseURLEl.value = s.base_url || '';
    // Server never echoes a stored API key (see mcpServerResponse); field starts blank, and blank on save
    // keeps it (see requestBody). has_api_key only drives the placeholder/remove-checkbox UI.
    apiKeyEl.value = '';
    apiKeyEl.placeholder = s.has_api_key ? '(unchanged — a key is already set)' : '';
    clearAPIKeyEl.checked = false;
    clearAPIKeyEl.disabled = !s.has_api_key;
    promptEl.value = s.prompt || '';
    enabledEl.checked = s.enabled;
    gatedEl.checked = s.gated_by_web_search;
    requireApprovalEl.checked = !!s.require_approval;

    updateKindVisibility();
    form.hidden = false;
  }

  function requestBody() {
    return {
      name: nameEl.value,
      transport: 'http',
      kind: serverKind,
      // A "relay" row's base_url is computed server-side and must not be sent at all on create
      // (validateUserMCPServerRequest rejects a non-empty one); on an existing relay row the
      // field is read-only anyway, so resending its own displayed value is harmless.
      base_url: serverKind === 'relay' && isNew ? '' : baseURLEl.value,
      api_key: apiKeyEl.value,
      clear_api_key: clearAPIKeyEl.checked,
      prompt: promptEl.value,
      enabled: enabledEl.checked,
      gated_by_web_search: gatedEl.checked,
      require_approval: requireApprovalEl.checked,
    };
  }

  async function load() {
    if (isNew) return;
    try {
      applyServer(await getJSON('/account/api/mcp-servers/' + encodeURIComponent(id)));
    } catch (err) {
      titleEl.textContent = 'Not found';
      statusEl.textContent = 'Could not load this server: ' + err.message;
      form.hidden = true;
    }
  }

  // showRelayCreatedPanel replaces the form with a one-time display of a just-created relay
  // row's credentials -- the API key just POSTed (the response never echoes it back, same
  // redacted convention as has_api_key) plus the server-computed id/base_url, so the operator can
  // copy all three into their local-mcp-agent config before navigating anywhere else.
  function showRelayCreatedPanel(created, apiKey) {
    createdRelayID = created.id;
    form.hidden = true;
    relayCreatedIdEl.textContent = created.id;
    relayCreatedKeyEl.textContent = apiKey;
    relayCreatedBaseURLEl.textContent = created.base_url;
    relayCreatedPanelEl.hidden = false;
  }

  relayCreatedContinueBtn.addEventListener('click', () => {
    if (createdRelayID) window.location.href = '/account/mcp-servers/' + encodeURIComponent(createdRelayID);
  });

  form.addEventListener('submit', async (e) => {
    e.preventDefault();
    setButtonLoading(saveBtn, true, 'Saving…');
    formStatusEl.textContent = '';
    try {
      if (isNew) {
        const body = requestBody();
        const created = await postJSON('/account/api/mcp-servers', body);
        if (created.kind === 'relay') {
          showRelayCreatedPanel(created, body.api_key);
          return;
        }
        window.location.href = '/account/mcp-servers/' + encodeURIComponent(created.id);
        return;
      }
      await patchJSON('/account/api/mcp-servers/' + encodeURIComponent(id), requestBody());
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
      await deleteRequest('/account/api/mcp-servers/' + encodeURIComponent(id));
      window.location.href = '/account/mcp-servers';
    } catch (err) {
      deleteBtn.disabled = false;
      window.alert('Could not delete: ' + err.message);
    }
  });

  // Mirrors account.js's own inline sign-out (see its comment) -- this page
  // doesn't load admin.js either.
  document.getElementById('sign-out').addEventListener('click', async () => {
    try {
      await fetch('/logout', { method: 'POST' });
    } finally {
      window.location = '/';
    }
  });

  void load();

  // Node test-runner export only; no-op in a browser <script> tag.
  if (typeof module !== 'undefined' && module.exports) {
    module.exports = { applyServer, requestBody, load, updateKindVisibility, randomAPIKey, showRelayCreatedPanel };
  }

  const form = document.getElementById('search-form');
  const input = document.getElementById('q');
  const status = document.getElementById('status');
  const correctionNote = document.getElementById('correction-note');
  const results = document.getElementById('results');
  const syntaxNote = document.getElementById('syntax-note');

  const mainEl = document.querySelector('main');
  const modeSwitch = document.getElementById('mode-switch');
  const modeSwitchIndicator = document.getElementById('mode-switch-indicator');
  const modeSwitchVisionOption = document.getElementById('mode-switch-vision');
  const chatOptions = document.getElementById('chat-options');
  const chatPanel = document.getElementById('chat-panel');
  // chatPanelCarrier is the editor-style Theme-2 sibling of chatPanel (see
  // index.html) -- its own .hidden is mirrored from chatPanel's everywhere
  // setMode touches chatPanel.hidden, additive only, never replacing those
  // calls (see setMode below).
  const chatPanelCarrier = document.getElementById('chat-panel-carrier');
  const visionPanel = document.getElementById('vision-panel');
  const visionStatusEl = document.getElementById('vision-status');
  const visionGenerateSection = document.getElementById('vision-generate');
  const visionPromptEl = document.getElementById('vision-prompt');
  const visionNegativePromptEl = document.getElementById('vision-negative-prompt');
  const visionAspectRatioEl = document.getElementById('vision-aspect-ratio');
  const visionMegapixelsEl = document.getElementById('vision-megapixels');
  const visionDurationEl = document.getElementById('vision-duration');
  const visionEnhancePromptEl = document.getElementById('vision-enhance-prompt');
  const visionGenerateBtn = document.getElementById('vision-generate-btn');
  const visionResultEl = document.getElementById('vision-result');
  const visionResultVideo = document.getElementById('vision-result-video');
  const visionResultProgressEl = document.getElementById('vision-result-progress');
  const visionResultError = document.getElementById('vision-result-error');
  const visionComfyLink = document.getElementById('vision-comfy-link');
  const chatTabList = document.getElementById('chat-tab-list');
  const chatTabNewBtn = document.getElementById('chat-tab-new');
  const chatTabForkBtn = document.getElementById('chat-tab-fork');
  const chatTabExportBtn = document.getElementById('chat-tab-export');
  const chatTabImportBtn = document.getElementById('chat-tab-import');
  const chatTabImportInput = document.getElementById('chat-tab-import-input');
  const chatMessages = document.getElementById('chat-messages');
  const chatFiles = document.getElementById('chat-files');
  const chatStatus = document.getElementById('chat-status');
  const chatForm = document.getElementById('chat-form');
  const chatInput = document.getElementById('chat-input');
  const chatSend = document.getElementById('chat-send');
  const chatAttachBtn = document.getElementById('chat-attach');
  const chatAttachInput = document.getElementById('chat-attach-input');
  const chatThinkingGroup = document.getElementById('chat-thinking-group');
  const chatThinking = document.getElementById('chat-thinking');
  const chatStop = document.getElementById('chat-stop');
  const chatSamplingPanel = document.getElementById('chat-sampling-panel');
  const chatSamplingReset = document.getElementById('chat-sampling-reset');
  const chatSamplingError = document.getElementById('chat-sampling-error');
  const chatToolSettings = document.getElementById('chat-tool-settings');
  const chatMaxTokensHint = document.getElementById('chat-max-tokens-hint');
  const chatSamplingInputs = {
    temperature: document.getElementById('chat-temperature'),
    top_p: document.getElementById('chat-top-p'),
    top_k: document.getElementById('chat-top-k'),
    max_tokens: document.getElementById('chat-max-tokens'),
  };
  const chatAgentSelect = document.getElementById('chat-agent-select');
  const chatTokenUsage = document.getElementById('chat-token-usage');
  const chatTokenUsageMini = document.getElementById('chat-token-usage-mini');
  const chatTokenUsageSummary = document.getElementById('chat-token-usage-summary');
  const chatTokenUsageDonut = document.getElementById('chat-token-usage-donut');
  const adminLink = document.getElementById('admin-link');
  const accountLink = document.getElementById('account-link');
  const filePreviewDialog = document.getElementById('file-preview-dialog');
  const filePreviewTitle = document.getElementById('file-preview-title');
  const filePreviewBody = document.getElementById('file-preview-body');
  const filePreviewClose = document.getElementById('file-preview-close');

  // --- Carrier editor-style Theme-2 chat elements (index.html's #chat-panel-carrier) ---
  // Mirrors of the #chat-* elements above -- additive, never replacing their
  // own Theme-1 handling (see the renderXEditorStyle()/forwarding functions below).
  const carrierSessionList = document.getElementById('carrier-session-list');
  const carrierTabbarTitle = document.getElementById('carrier-tabbar-title');
  const carrierTabNewBtn = document.getElementById('carrier-tab-new');
  const carrierTabForkBtn = document.getElementById('carrier-tab-fork');
  const carrierTabExportBtn = document.getElementById('carrier-tab-export');
  const carrierTabImportBtn = document.getElementById('carrier-tab-import');
  const carrierAttachBtn = document.getElementById('carrier-attach');
  const carrierBuffer = document.getElementById('carrier-buffer');
  const carrierChatStatus = document.getElementById('carrier-chat-status');
  const carrierChatFiles = document.getElementById('carrier-chat-files');
  const carrierChatInput = document.getElementById('carrier-chat-input');
  const carrierChatSend = document.getElementById('carrier-chat-send');
  const carrierChatStop = document.getElementById('carrier-chat-stop');
  const carrierChatThinking = document.getElementById('carrier-chat-thinking');
  const carrierThinkingGroup = document.getElementById('carrier-thinking-group');
  const carrierSamplingInputs = {
    temperature: document.getElementById('carrier-temperature'),
    top_p: document.getElementById('carrier-top-p'),
    top_k: document.getElementById('carrier-top-k'),
    max_tokens: document.getElementById('carrier-max-tokens'),
  };
  const carrierSamplingReset = document.getElementById('carrier-sampling-reset');
  const carrierSamplingError = document.getElementById('carrier-sampling-error');
  const carrierToolSettings = document.getElementById('carrier-tool-settings');
  const carrierAgentSelect = document.getElementById('carrier-agent-select');
  const carrierExplorer = document.getElementById('carrier-explorer');
  const carrierProperties = document.getElementById('carrier-properties');
  const carrierExplorerFoldBtn = document.getElementById('carrier-explorer-fold');
  const carrierPropertiesFoldBtn = document.getElementById('carrier-properties-fold');

  // tabs holds every open conversation this session -- forking deep-copies history into an
  // independent tab. Session-only in-memory (Export/Import is the escape hatch to keep one).
  // activeTabId is the rendered tab; nextTabId is a plain incrementing counter, not a timestamp,
  // so ids stay small and deterministic in tests.
  // signedIn is set once loadSession() confirms an admin/user role -- gates auto-pinning a new
  // chat tab (see newChatTab/loadPersistedChats), since pinning requires a real account.
  let signedIn = false;
  let nextTabId = 1;
  function makeTab(overrides) {
    const id = nextTabId++;
    return {
      id: id, title: 'Chat ' + id, history: [], tokenUsage: null, agentId: '',
      // persisted/chatId: whether this tab is pinned to a server-side PersistedChat row -- only
      // a persisted tab may attach files or survive a page reload.
      persisted: false, chatId: null,
      // thinking: null follows the model's default, a boolean is this chat's explicit choice.
      // sampling holds only the keys this chat overrides (temperature/top_p/top_k/max_tokens);
      // an unset key follows the model.
      // toolSettings holds only the "<server_id>/<tool_name>" entries this chat explicitly
      // overrides away from the default-on state (see domain.ChatToolSetting's own doc comment);
      // an absent key means both Enabled and Network access are on. Each entry mirrors the wire
      // shape directly ({enabled, network_enabled}), same convention as sampling's keys matching
      // the API field names verbatim. job is the in-flight /chat turn (see the job section).
      thinking: null, sampling: {}, toolSettings: {}, job: null,
      ...overrides,
    };
  }
  const tabs = [makeTab()];
  let activeTabId = tabs[0].id;

  function activeTab() {
    return tabs.find((t) => t.id === activeTabId);
  }

  // pinIconSVG returns the pin glyph for a tab's pin button -- filled once persisted, outline
  // otherwise, same inline-SVG-over-emoji reasoning as #chat-attach's paperclip.
  function pinIconSVG(filled) {
    return '<svg width="24" height="24" viewBox="0 0 24 24" fill="' + (filled ? 'currentColor' : 'none') +
      '" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' +
      '<path d="M12 17v5"/><path d="M9 10.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24V16a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1v-.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 10.76V7a1 1 0 0 1 1-1 2 2 0 0 0 0-4H8a2 2 0 0 0 0 4 1 1 0 0 1 1 1z"/></svg>';
  }

  // deriveTabTitle shortens a tab's first message into a tab label -- only applied on a
  // brand-new tab's first turn, so a forked/imported tab's inherited title is never overwritten.
  function deriveTabTitle(content) {
    const trimmed = content.trim().replace(/\s+/g, ' ');
    return trimmed.length > 24 ? trimmed.slice(0, 24) + '…' : trimmed;
  }

  // renderAgentSelectOptions populates the agent picker from every enabled agent, keeping
  // "Default agent" (falls back to the active chat model's own DefaultAgentID server-side) first.
  function renderAgentSelectOptions(agents) {
    while (chatAgentSelect.options.length > 1) chatAgentSelect.remove(1);
    for (const a of agents) {
      const opt = document.createElement('option');
      opt.value = a.id;
      opt.textContent = a.name;
      chatAgentSelect.appendChild(opt);
    }
    renderAgentSelectOptionsEditorStyle(agents);
  }

  // renderAgentSelectOptionsEditorStyle is the Carrier (Theme-2) mirror of
  // renderAgentSelectOptions() above -- additive only, called right alongside it.
  function renderAgentSelectOptionsEditorStyle(agents) {
    while (carrierAgentSelect.options.length > 1) carrierAgentSelect.remove(1);
    for (const a of agents) {
      const opt = document.createElement('option');
      opt.value = a.id;
      opt.textContent = a.name;
      carrierAgentSelect.appendChild(opt);
    }
  }

  // loadAgentOptions fetches the picker's options once on load -- best-effort: a failure just
  // leaves "Default agent" selected rather than blocking the page.
  async function loadAgentOptions() {
    try {
      const resp = await fetch('/agents');
      if (!resp.ok) return;
      renderAgentSelectOptions(await resp.json());
    } catch (err) {
      // Leave just "Default agent" in place.
    }
  }

  chatAgentSelect.addEventListener('change', () => {
    activeTab().agentId = chatAgentSelect.value;
  });

  // buildDonutSVG/buildDonutLegend render a per-turn token-usage chart -- a small local
  // duplicate of admin.js's copy, not a shared import: this public page is served by
  // search-server, while admin.js only routes to admin-server (see searchengine.conf) -- not
  // worth restructuring routing for a ~30-line helper.
  function buildDonutSVG(segments, opts) {
    opts = opts || {};
    const size = opts.size || 72;
    const strokeWidth = opts.strokeWidth || 12;
    const r = (size - strokeWidth) / 2;
    const c = size / 2;
    const circumference = 2 * Math.PI * r;
    const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    svg.setAttribute('viewBox', '0 0 ' + size + ' ' + size);
    svg.setAttribute('width', String(size));
    svg.setAttribute('height', String(size));
    svg.classList.add('donut-chart');

    const total = segments.reduce((sum, s) => sum + Math.max(0, s.value), 0);
    if (total <= 0) {
      const bg = document.createElementNS('http://www.w3.org/2000/svg', 'circle');
      bg.setAttribute('cx', String(c));
      bg.setAttribute('cy', String(c));
      bg.setAttribute('r', String(r));
      bg.setAttribute('fill', 'none');
      bg.setAttribute('stroke', 'var(--rule)');
      bg.setAttribute('stroke-width', String(strokeWidth));
      svg.appendChild(bg);
    } else {
      let offset = 0;
      for (const seg of segments) {
        const value = Math.max(0, seg.value);
        if (value === 0) continue;
        const dash = (value / total) * circumference;
        const circle = document.createElementNS('http://www.w3.org/2000/svg', 'circle');
        circle.setAttribute('cx', String(c));
        circle.setAttribute('cy', String(c));
        circle.setAttribute('r', String(r));
        circle.setAttribute('fill', 'none');
        circle.setAttribute('stroke', seg.color);
        circle.setAttribute('stroke-width', String(strokeWidth));
        circle.setAttribute('stroke-dasharray', dash + ' ' + (circumference - dash));
        circle.setAttribute('stroke-dashoffset', String(-offset));
        circle.setAttribute('transform', 'rotate(-90 ' + c + ' ' + c + ')');
        const title = document.createElementNS('http://www.w3.org/2000/svg', 'title');
        title.textContent = seg.label + ': ' + seg.value;
        circle.appendChild(title);
        svg.appendChild(circle);
        offset += dash;
      }
    }

    // opts.centerText (e.g. "42%") sits in the ring's hole -- only passed by the larger hover
    // donut, never the 14px mini one, too small for legible text.
    if (opts.centerText) {
      const text = document.createElementNS('http://www.w3.org/2000/svg', 'text');
      text.setAttribute('x', String(c));
      text.setAttribute('y', String(c));
      text.setAttribute('text-anchor', 'middle');
      text.setAttribute('dominant-baseline', 'central');
      text.classList.add('donut-center-label');
      text.textContent = opts.centerText;
      svg.appendChild(text);
    }
    return svg;
  }

  function buildDonutLegend(segments) {
    const list = document.createElement('div');
    list.className = 'donut-legend';
    for (const seg of segments) {
      const row = document.createElement('div');
      row.className = 'donut-legend-row';
      const swatch = document.createElement('span');
      swatch.className = 'donut-legend-swatch';
      swatch.style.background = seg.color;
      row.appendChild(swatch);
      const label = document.createElement('span');
      label.textContent = seg.label + ': ' + seg.value.toLocaleString();
      row.appendChild(label);
      list.appendChild(row);
    }
    return list;
  }

  // tokenUsageSegments turns the backend's flat token_usage breakdown into the shape
  // buildDonutSVG/buildDonutLegend expect -- a fixed split (global/agent/MCP prompts, tool
  // definitions, your prompt, history) shared by every turn, plus a trailing "Free" segment for whatever's left of
  // max_context_tokens. Without that segment, buildDonutSVG normalizes the ring to the SUM OF
  // ITS OWN segments -- always a full circle of used-token colors, even a turn into a
  // 200k-token window, which misleadingly reads as "context nearly full" from the very first
  // message. Free is omitted (not zero-valued) when max_context_tokens isn't known yet, since
  // there's no capacity to measure it against. A falsy u (before any turn completes) returns the
  // same shape, all zeros.
  function tokenUsageSegments(u) {
    u = u || {};
    const segments = [
      { label: 'Global prompt', value: u.global_prompt_tokens || 0, color: 'var(--chart-1)' },
      { label: 'Tool prompts', value: u.tool_prompt_tokens || 0, color: 'var(--chart-2)' },
      { label: 'Tool definitions', value: u.tool_definition_tokens || 0, color: 'var(--chart-5)' },
      { label: 'Your prompt', value: u.user_prompt_tokens || 0, color: 'var(--chart-3)' },
      { label: 'Agent prompt', value: u.agent_prompt_tokens || 0, color: 'var(--chart-4)' },
      { label: 'Conversation history', value: u.history_tokens || 0, color: 'var(--ink-muted)' },
    ];
    if (u.max_context_tokens) {
      const used = segments.reduce((sum, s) => sum + s.value, 0);
      segments.push({ label: 'Free', value: Math.max(0, u.max_context_tokens - used), color: 'var(--rule)' });
    }
    return segments;
  }

  // renderTokenUsage updates the persistent token-usage summary next to the Web checkbox --
  // unlike the old per-turn folded donut it replaces, it stays visible for the whole session: a
  // falsy tokenUsage renders an empty/zero donut instead of hiding the badge, keeping the
  // toolbar's layout stable from page load. The hover donut gets a centered percentage label
  // once max_context_tokens is known; the mini one doesn't (too small for legible text).
  function renderTokenUsage(tokenUsage) {
    const u = tokenUsage || {};
    const total = (u.global_prompt_tokens || 0) + (u.tool_prompt_tokens || 0) + (u.tool_definition_tokens || 0) +
      (u.user_prompt_tokens || 0) + (u.agent_prompt_tokens || 0) + (u.history_tokens || 0);
    const segments = tokenUsageSegments(u);
    clear(chatTokenUsageMini);
    chatTokenUsageMini.appendChild(buildDonutSVG(segments, { size: 14, strokeWidth: 4 }));
    chatTokenUsageSummary.textContent = total.toLocaleString() +
      (u.max_context_tokens ? ' / ' + u.max_context_tokens.toLocaleString() : '');
    clear(chatTokenUsageDonut);
    const donutOpts = u.max_context_tokens
      ? { centerText: Math.round((total / u.max_context_tokens) * 100) + '%' }
      : undefined;
    chatTokenUsageDonut.appendChild(buildDonutSVG(segments, donutOpts));
    chatTokenUsageDonut.appendChild(buildDonutLegend(segments));
    renderTokenUsageEditorStyle(tokenUsage);
  }

  // renderTokenUsageEditorStyle is the Carrier (Theme-2) mirror of renderTokenUsage() above --
  // text-only summary (no duplicated donut SVG, a deliberate simplification) into the
  // editor-style status line. Additive only -- called right alongside renderTokenUsage().
  function renderTokenUsageEditorStyle(tokenUsage) {
    const u = tokenUsage || {};
    const total = (u.global_prompt_tokens || 0) + (u.tool_prompt_tokens || 0) + (u.tool_definition_tokens || 0) +
      (u.user_prompt_tokens || 0) + (u.agent_prompt_tokens || 0) + (u.history_tokens || 0);
    carrierChatStatus.textContent = total.toLocaleString() +
      (u.max_context_tokens ? ' / ' + u.max_context_tokens.toLocaleString() : '') + ' tokens';
  }

  // renderCorrectionNote shows a quiet note when search fuzzy-corrected a misspelled term
  // (corrected_terms) -- the displayed query is never silently rewritten, this just names the
  // substituted term(s).
  function renderCorrectionNote(list) {
    const corrected = list[0]?.corrected_terms || [];
    if (corrected.length === 0) {
      correctionNote.hidden = true;
      correctionNote.textContent = '';
      return;
    }
    correctionNote.textContent = 'Showing results for ' +
      corrected.map((c) => '“' + c.corrected + '”').join(', ') +
      ' instead of ' + corrected.map((c) => '“' + c.original + '”').join(', ') + '.';
    correctionNote.hidden = false;
  }

  function clear(el) {
    while (el.firstChild) el.firstChild.remove();
  }

  // captureDetailsOpenStates/restoreDetailsOpenStates preserve a user's manual fold/unfold of
  // thinking/tool-result <details> across a full rebuild-from-state render -- the carrier
  // (Theme-2) buffer rebuilds its <details> elements from scratch on every history/live-progress
  // update (see renderChatBufferEditorStyle/renderLiveTurnProgressEditorStyle) rather than
  // Theme 1's tail-diffed DOM reuse, so without this, every poll tick or new message silently
  // re-closed anything the user had opened. Matched by position in document order: good enough
  // since a rebuild only ever tail-appends new blocks, never reorders or removes earlier ones.
  function captureDetailsOpenStates(container) {
    return Array.from(container.querySelectorAll('details')).map((d) => d.open);
  }

  function restoreDetailsOpenStates(container, states) {
    const nodes = container.querySelectorAll('details');
    for (let i = 0; i < nodes.length && i < states.length; i++) {
      if (states[i]) nodes[i].open = true;
    }
  }

  function scoreRow(label, value) {
    const row = document.createElement('div');
    row.className = 'score-row';
    const k = document.createElement('span');
    k.className = 'score-label';
    k.textContent = label;
    const v = document.createElement('span');
    v.className = 'score-value';
    v.textContent = Number(value).toFixed(3);
    row.appendChild(k);
    row.appendChild(v);
    return row;
  }

  function renderResults(query, list) {
    clear(results);
    renderCorrectionNote(list);
    if (list.length === 0) {
      status.textContent = 'No matches for “' + query + '”.';
      return;
    }
    status.textContent = list.length === 1 ? '1 match' : list.length + ' matches';
    for (const r of list) {
      const row = document.createElement('div');
      row.className = 'result';

      const head = document.createElement('div');
      head.className = 'result-head';

      const title = document.createElement('a');
      title.className = 'result-title';
      title.href = r.url;
      title.target = '_blank';
      title.rel = 'noopener noreferrer';
      title.textContent = r.title || r.url;
      head.appendChild(title);

      const score = document.createElement('span');
      score.className = 'result-score';
      score.textContent = Number(r.score).toFixed(3);
      head.appendChild(score);

      row.appendChild(head);

      const url = document.createElement('div');
      url.className = 'result-url';
      url.textContent = r.url;
      row.appendChild(url);

      if (r.snippet) {
        const snippet = document.createElement('div');
        snippet.className = 'result-snippet';
        snippet.innerHTML = r.snippet;
        row.appendChild(snippet);
      }

      if (r.bm25_score !== undefined && r.semantic_sim !== undefined) {
        const details = document.createElement('details');
        details.className = 'result-details';
        const summary = document.createElement('summary');
        summary.textContent = 'Details';
        details.appendChild(summary);
        details.appendChild(scoreRow('bm25', r.bm25_score));
        details.appendChild(scoreRow('semantic', r.semantic_sim));
        details.appendChild(scoreRow('final', r.score));
        row.appendChild(details);
      }

      results.appendChild(row);
    }
  }

  async function runSearch(query, sort) {
    clear(results);
    correctionNote.hidden = true;
    status.textContent = 'Searching…';
    try {
      const resp = await fetch('/search?q=' + encodeURIComponent(query) + '&sort=' + encodeURIComponent(sort));
      if (!resp.ok) {
        const msg = await resp.text();
        status.textContent = 'Search failed: ' + msg.trim();
        return;
      }
      const data = await resp.json();
      renderResults(query, data.results || []);
    } catch (err) {
      // Any failure (network error, refused connection, malformed JSON) is reported the same
      // way -- no more specific message is worth showing than "could not reach the server," but
      // log the real error for anyone debugging from the console.
      console.error('search request failed:', err);
      status.textContent = 'Search failed: could not reach the server.';
    }
  }

  // escapeHTML neutralizes raw HTML in model output before any markdown transform, so
  // renderMarkdown's innerHTML use can never inject a model-emitted tag/script -- every markdown
  // pattern runs strictly after this, on already-inert text.
  function escapeHTML(text) {
    return text.replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;');
  }

  // LATEX_MACROS translates the handful of LaTeX macros a model actually reaches for when
  // answering an everyday arithmetic/algebra question into their plain-text/Unicode equivalent --
  // used both for a bare symbol macro (\times) and as the fallback when parseLatex/renderLatex
  // below can't make sense of a math span at all.
  const LATEX_MACROS = {
    times: '×', cdot: '·', div: '÷', pm: '±', mp: '∓',
    leq: '≤', le: '≤', geq: '≥', ge: '≥', neq: '≠', ne: '≠',
    approx: '≈', infty: '∞', sum: '∑', int: '∫', partial: '∂',
    alpha: 'α', beta: 'β', gamma: 'γ', delta: 'δ', epsilon: 'ε', theta: 'θ',
    lambda: 'λ', mu: 'μ', pi: 'π', sigma: 'σ', phi: 'φ', omega: 'ω',
  };

  // parseLatex is a small recursive-descent parser for the subset of LaTeX a chat model
  // realistically reaches for in an everyday arithmetic/algebra answer: symbol macros (\times),
  // \sqrt{...}, \frac{...}{...}, and ^/_ (braced or single-character). No dependency on a real
  // LaTeX engine (KaTeX/MathJax) -- this is a small hand-written parser producing real nested
  // markup (a radical with an overline, a stacked fraction, real <sup>/<sub>), not a flat
  // Unicode approximation. pos is {i: 0}, threaded through recursive calls so nested groups
  // share one cursor. Stops at an unescaped "}" (the caller consumes it) or the end of the
  // string. Malformed input (an unclosed brace, a \sqrt/\frac with no following "{") throws --
  // renderMathSpan below catches that and falls back to the plain-text rendering for that one
  // span, never the whole message.
  function parseLatex(s, pos) {
    const nodes = [];
    let text = '';
    const flush = () => { if (text) { nodes.push({ type: 'text', value: text }); text = ''; } };
    while (pos.i < s.length && s[pos.i] !== '}') {
      const c = s[pos.i];
      if (c === '{') {
        flush();
        pos.i++;
        const children = parseLatex(s, pos);
        if (s[pos.i] !== '}') throw new Error('unclosed {');
        pos.i++;
        nodes.push({ type: 'group', children });
      } else if (c === '\\') {
        flush();
        pos.i++;
        const m = /^[a-zA-Z]+/.exec(s.slice(pos.i));
        if (!m) {
          text += c; // a lone backslash with no following letters -- keep it literal
        } else {
          pos.i += m[0].length;
          if (m[0] === 'sqrt') {
            nodes.push({ type: 'sqrt', arg: parseArg(s, pos) });
          } else if (m[0] === 'frac') {
            const num = parseArg(s, pos);
            const den = parseArg(s, pos);
            nodes.push({ type: 'frac', num, den });
          } else {
            nodes.push({ type: 'symbol', name: m[0] });
          }
        }
      } else if (c === '^' || c === '_') {
        flush();
        pos.i++;
        nodes.push({ type: c === '^' ? 'sup' : 'sub', arg: parseArg(s, pos) });
      } else {
        text += c;
        pos.i++;
      }
    }
    flush();
    return nodes;
  }

  // parseArg consumes one macro argument: a braced group ("{...}", possibly empty) or, lacking
  // one, a single literal character (covers "x^2"/"a_i" without braces). Throws on end-of-input
  // with no argument at all (e.g. a trailing "\sqrt").
  function parseArg(s, pos) {
    if (s[pos.i] === '{') {
      pos.i++;
      const children = parseLatex(s, pos);
      if (s[pos.i] !== '}') throw new Error('unclosed {');
      pos.i++;
      return children;
    }
    if (pos.i >= s.length) throw new Error('expected an argument');
    const ch = s[pos.i];
    pos.i++;
    return [{ type: 'text', value: ch }];
  }

  // renderLatexNodes turns parseLatex's AST back into an HTML string -- text nodes are emitted
  // as-is (the caller already ran escapeHTML over the whole message before any of this), macros
  // not in LATEX_MACROS fall back to their bare name (same "never leave a stray backslash"
  // reasoning the old flat renderer had).
  function renderLatexNodes(nodes) {
    return nodes.map(renderLatexNode).join('');
  }
  function renderLatexNode(node) {
    switch (node.type) {
      case 'text': return node.value;
      case 'group': return renderLatexNodes(node.children);
      case 'symbol': return node.name in LATEX_MACROS ? LATEX_MACROS[node.name] : node.name;
      case 'sqrt': return '<span class="ksim-sqrt"><span class="ksim-sqrt-sign">√</span>' +
        '<span class="ksim-sqrt-body">' + renderLatexNodes(node.arg) + '</span></span>';
      case 'frac': return '<span class="ksim-frac"><span class="ksim-frac-num">' + renderLatexNodes(node.num) +
        '</span><span class="ksim-frac-den">' + renderLatexNodes(node.den) + '</span></span>';
      case 'sup': return '<sup>' + renderLatexNodes(node.arg) + '</sup>';
      case 'sub': return '<sub>' + renderLatexNodes(node.arg) + '</sub>';
      default: return '';
    }
  }

  // flattenLatexMacrosOnly is renderMathSpan's fallback for a span parseLatex/renderLatexNodes
  // couldn't make sense of -- the old flat approach, good enough to at least not show raw
  // backslashes even when the structured render fails.
  function flattenLatexMacrosOnly(s) {
    return s.replace(/\\([a-zA-Z]+)/g, (_, name) => (name in LATEX_MACROS ? LATEX_MACROS[name] : name));
  }

  // renderMathSpan renders one math expression's own source (already stripped of its \( \)/\[ \]
  // delimiters) into an HTML string, wrapped in wrapperClass. Falls back to
  // flattenLatexMacrosOnly, never throws -- a model's occasional malformed LaTeX degrades to
  // readable flattened text, not a broken message.
  function renderMathSpan(src, wrapperClass) {
    try {
      const pos = { i: 0 };
      const nodes = parseLatex(src, pos);
      if (pos.i !== src.length) throw new Error('trailing unparsed input');
      return '<span class="' + wrapperClass + '">' + renderLatexNodes(nodes) + '</span>';
    } catch {
      return '<span class="' + wrapperClass + '">' + flattenLatexMacrosOnly(src) + '</span>';
    }
  }

  // normalizeMathDelimiters finds \( ... \)/\[ ... \] spans in a model's answer (e.g. "what is
  // 12.123 x 12.123?" answered as "\[ 12.123 \times 12.123 = 146.967129 \]") and renders each
  // one via renderMathSpan -- \( \) don't nest, so matching non-greedily to the next closer is
  // correct. Text outside any math span is left completely untouched (unlike the old
  // whole-message flatten, a bare \alpha typed outside \(\)/\[\] is more likely something else
  // entirely -- a path, a regex -- than intentional math, so it's not touched here).
  function normalizeMathDelimiters(text) {
    text = text.replace(/\\\(([\s\S]*?)\\\)/g, (_, inner) => renderMathSpan(inner, 'ksim-inline'));
    text = text.replace(/\\\[([\s\S]*?)\\\]/g, (_, inner) => renderMathSpan(inner, 'ksim-display'));
    return text;
  }

  // renderInline applies span-level markdown to already-escaped text -- code spans are pulled
  // to placeholders first (restored at the end) so bold/italic/link/math patterns never touch
  // inside them. Bold is matched before italic so **x** never ends up as <em>*x</em>.
  function renderInline(text) {
    const codeSpans = [];
    text = text.replace(/`([^`\n]+)`/g, (_, code) => {
      codeSpans.push(code);
      return 'SPAN' + (codeSpans.length - 1) + 'END';
    });
    text = normalizeMathDelimiters(text);
    text = text.replace(/\[([^\][]+)\]\((https?:\/\/[^\s)]+)\)/g, '<a href="$2" target="_blank" rel="noopener noreferrer">$1</a>');
    text = text.replace(/\*\*([^*\n]+)\*\*/g, '<strong>$1</strong>');
    text = text.replace(/\*([^*\n]+)\*/g, '<em>$1</em>');
    text = text.replace(/SPAN(\d+)END/g, (_, i) => '<code>' + codeSpans[Number(i)] + '</code>');
    return text;
  }

  // renderMarkdown turns a model's plain-text-with-markdown answer into safe HTML: fenced code
  // blocks are pulled out first, then remaining lines are classified as heading/list-item/
  // paragraph, matching CommonMark closely enough without a full parser. Known gap: a fence
  // opened+closed on one line renders as literal text, not a code block.
  function renderMarkdown(raw) {
    const codeBlocks = [];
    // `(?=([a-zA-Z0-9]*))\1` matches what `[a-zA-Z0-9]*` would (JS lacks atomic/possessive
    // quantifiers) but pins its length, avoiding backtracking -- unterminated input otherwise
    // lets it overlap with the following `[\s\S]*?` and re-try every split, quadratic in answer
    // length. The language tag can't contain a backtick, so pinning changes no match.
    const text = escapeHTML(raw).replace(/```(?=([a-zA-Z0-9]*))\1\n?([\s\S]*?)```/g, (_, _tag, code) => {
      codeBlocks.push(code.replace(/\n$/, ''));
      return '\nBLOCKFENCE' + (codeBlocks.length - 1) + '\n';
    });

    const html = [];
    let list = null; // { tag: 'ul'|'ol', items: string[] }
    let para = [];

    function flushPara() {
      if (para.length === 0) return;
      html.push('<p>' + renderInline(para.join('\n')).replaceAll('\n', '<br>') + '</p>');
      para = [];
    }
    function flushList() {
      if (!list) return;
      const items = list.items.map((item) => '<li>' + renderInline(item) + '</li>').join('');
      html.push('<' + list.tag + '>' + items + '</' + list.tag + '>');
      list = null;
    }

    for (const rawLine of text.split('\n')) {
      const line = rawLine.trim();
      const blockMatch = line.match(/^BLOCKFENCE(\d+)$/);
      const headingMatch = line.match(/^(#{1,6})\s+(.*)$/);
      const ulMatch = line.match(/^[-*]\s+(.*)$/);
      const olMatch = line.match(/^\d+\.\s+(.*)$/);
      if (blockMatch) {
        flushPara();
        flushList();
        html.push('<pre><code>' + codeBlocks[Number(blockMatch[1])] + '</code></pre>');
      } else if (line === '') {
        flushPara();
        flushList();
      } else if (headingMatch) {
        flushPara();
        flushList();
        const level = Math.min(headingMatch[1].length + 2, 6);
        html.push('<h' + level + '>' + renderInline(headingMatch[2]) + '</h' + level + '>');
      } else if (ulMatch) {
        flushPara();
        if (list?.tag !== 'ul') { flushList(); list = { tag: 'ul', items: [] }; }
        list.items.push(ulMatch[1]);
      } else if (olMatch) {
        flushPara();
        if (list?.tag !== 'ol') { flushList(); list = { tag: 'ol', items: [] }; }
        list.items.push(olMatch[1]);
      } else {
        flushList();
        para.push(line);
      }
    }
    flushPara();
    flushList();
    return html.join('');
  }

  // firstArgumentValue extracts the first string value from a tool call's Arguments object --
  // MCP tools can take multiple structured arguments, but simple tools like web_search/web_fetch
  // take one, so this heuristic decides whether the fetch/search two-level rendering applies.
  // No string value found falls through to generic single-level rendering instead of guessing
  // wrong.
  function firstArgumentValue(argumentsJSON) {
    try {
      const parsed = JSON.parse(argumentsJSON || '');
      if (parsed && typeof parsed === 'object') {
        for (const v of Object.values(parsed)) {
          if (typeof v === 'string') return v;
        }
      }
    } catch (e) {
      // Not valid JSON (or empty) -- fall through to the generic rendering.
    }
    return '';
  }

  // buildToolResponseFold builds the nested, closed-by-default <details> holding a tool result's
  // raw output/error -- shared by the fetch/search renderings below. Reuses .chat-hook-result's
  // styling rather than duplicating it.
  function buildToolResponseFold(tr, summaryText) {
    const nested = document.createElement('details');
    nested.className = 'chat-hook-result chat-hook-response' + (tr.err ? ' chat-hook-result-error' : '');
    const summary = document.createElement('summary');
    summary.textContent = summaryText;
    nested.appendChild(summary);
    const pre = document.createElement('pre');
    pre.textContent = tr.err || tr.output;
    nested.appendChild(pre);
    return nested;
  }

  // normalizeThinking keeps only well-formed {round, text} entries from a job result's (or an
  // imported export's) "thinking" array: non-empty string text, positive integer round (defaults
  // to the entry's position). Anything else is dropped rather than rendered.
  function normalizeThinking(raw) {
    if (!Array.isArray(raw)) return [];
    const out = [];
    raw.forEach((t, i) => {
      if (!t || typeof t.text !== 'string' || t.text.trim() === '') return;
      out.push({ round: Number.isInteger(t.round) && t.round > 0 ? t.round : i + 1, text: t.text });
    });
    return out;
  }

  // normalizeToolResults keeps only well-formed tool-result entries from a stored chat's, an
  // imported export's or a job result's "tool_results": an object with a non-empty string
  // tool_name; arguments/output/err become strings ('' when absent or not a string). round
  // defaults to the entry's position (same convention as normalizeThinking's round), covering
  // data from before this field existed. Anything else is dropped rather than rendered.
  function normalizeToolResults(raw) {
    if (!Array.isArray(raw)) return [];
    const out = [];
    raw.forEach((t, i) => {
      if (!t || typeof t.tool_name !== 'string' || t.tool_name === '') return;
      out.push({
        tool_name: t.tool_name,
        arguments: typeof t.arguments === 'string' ? t.arguments : '',
        output: typeof t.output === 'string' ? t.output : '',
        err: typeof t.err === 'string' ? t.err : '',
        round: Number.isInteger(t.round) && t.round > 0 ? t.round : i + 1,
      });
    });
    return out;
  }

  // Size limits for the display-only thinking/tool-result extras the page sends to a pinned chat
  // (PATCH/POST /account/api/chats). They mirror the server's (domain.SanitizeHistoryExtras): the
  // server enforces them again, the page just never sends more than it keeps.
  const EXTRAS_LIMITS = {
    thinkingBlockBytes: 65536 + 128, thinkingBlocks: 20, toolResults: 50, toolFieldBytes: 16384,
    toolNameBytes: 256, messageBytes: 256 * 1024, historyBytes: 4 * 1024 * 1024,
  };

  // truncateWithin caps s at maxBytes UTF-8 bytes INCLUDING a visible "... [truncated, N bytes
  // total]" marker, cut on a character boundary; text within the cap (including already-truncated
  // text) is returned unchanged, so repeated saves never nest markers.
  function truncateWithin(s, maxBytes) {
    const bytes = new TextEncoder().encode(s);
    if (bytes.length <= maxBytes) return s;
    const note = '... [truncated, ' + bytes.length + ' bytes total]';
    let keep = Math.max(0, maxBytes - new TextEncoder().encode(note).length);
    while (keep > 0 && (bytes[keep] & 0xC0) === 0x80) keep--;
    return new TextDecoder().decode(bytes.subarray(0, keep)) + note;
  }

  function extrasBytes(thinking, toolResults) {
    const enc = new TextEncoder();
    let n = 0;
    for (const b of thinking) n += enc.encode(b.text).length;
    for (const r of toolResults) n += enc.encode(r.tool_name + r.arguments + r.output + r.err).length;
    return n;
  }

  // boundedExtras returns an assistant message's display-only extras within EXTRAS_LIMITS, as
  // {thinking, tool_results}: each text truncated, only the newest entries kept past the count
  // caps, and the oldest dropped (thinking blocks first, then tool results) past the byte budget.
  function boundedExtras(m) {
    let thinking = normalizeThinking(m.thinking).map((b) => ({ round: b.round, text: truncateWithin(b.text, EXTRAS_LIMITS.thinkingBlockBytes) }));
    let results = normalizeToolResults(m.tool_results).map((r) => ({
      tool_name: truncateWithin(r.tool_name, EXTRAS_LIMITS.toolNameBytes),
      arguments: truncateWithin(r.arguments, EXTRAS_LIMITS.toolFieldBytes),
      output: truncateWithin(r.output, EXTRAS_LIMITS.toolFieldBytes),
      err: truncateWithin(r.err, EXTRAS_LIMITS.toolFieldBytes),
      round: r.round,
    }));
    thinking = thinking.slice(-EXTRAS_LIMITS.thinkingBlocks);
    results = results.slice(-EXTRAS_LIMITS.toolResults);
    while (thinking.length + results.length > 0 && extrasBytes(thinking, results) > EXTRAS_LIMITS.messageBytes) {
      if (thinking.length > 0) thinking = thinking.slice(1);
      else results = results.slice(1);
    }
    return { thinking: thinking, tool_results: results };
  }

  // buildThinkingBlock builds one folded "Thinking" block: the same closed-by-default <details>
  // look as a tool result (.chat-hook-result), so it never clutters the answer. The model's
  // reasoning is untrusted output, so it only ever goes in through textContent. It is display
  // only: it is never part of the history sent back to the model (see toWireHistory).
  function buildThinkingBlock(entry, total) {
    const details = document.createElement('details');
    details.className = 'chat-hook-result chat-thinking';
    const summary = document.createElement('summary');
    summary.textContent = total > 1 ? 'Thinking (step ' + entry.round + ')' : 'Thinking';
    details.appendChild(summary);
    const pre = document.createElement('pre');
    pre.textContent = entry.text;
    details.appendChild(pre);
    return details;
  }

  // EMPTY_ANSWER_MESSAGE is the display-only notice shown in place of an answer when the model
  // returned nothing (the server already retried once). It is never part of a history sent to
  // the server (see toWireHistory) and never exported (see serializeTab).
  const EMPTY_ANSWER_MESSAGE = 'The model did not return an answer. Try again or rephrase your question.';

  // buildEmptyAnswerNotice builds that notice as an assistant-side bubble, styled muted/italic
  // (.chat-msg-notice) so it reads as a system note rather than something the model said.
  function buildEmptyAnswerNotice() {
    const notice = document.createElement('div');
    notice.className = 'chat-msg-bubble chat-msg-notice';
    notice.setAttribute('role', 'status');
    notice.textContent = EMPTY_ANSWER_MESSAGE;
    return notice;
  }

  // buildToolResultBlocks builds one closed-by-default .chat-hook-result <details> element per
  // tool call result, in order -- extracted out of renderChatMessage so the exact same rendering
  // (write_file download link / two-level fetch fold / search result list / generic fallback) can
  // be reused for a still-running turn's live progress (see renderLiveTurnProgress), not just a
  // finished message. Pure DOM-node building: callers decide where the returned nodes get
  // appended. Behavior/DOM structure/classes are unchanged from the inline block this replaced.
  // buildWriteFileResultBlock renders write_file's {id, filename, size} output as a real
  // download link (/account/api/files/{id}, same as the Your files page) rather than just raw
  // JSON, so a produced artifact is immediately clickable -- extracted out of
  // buildToolResultBlocks to keep that function's own cognitive complexity down.
  function buildWriteFileResultBlock(tr) {
    let parsed = null;
    try {
      parsed = JSON.parse(tr.output);
    } catch (e) {
      parsed = null;
    }
    const details = document.createElement('details');
    details.className = 'chat-hook-result';
    const summary = document.createElement('summary');
    summary.textContent = tr.tool_name;
    details.appendChild(summary);
    if (parsed?.id && parsed?.filename) {
      const target = document.createElement('div');
      target.className = 'chat-hook-target';
      const link = document.createElement('a');
      link.href = '/account/api/files/' + encodeURIComponent(parsed.id);
      link.textContent = 'Download ' + parsed.filename;
      target.appendChild(link);
      details.appendChild(target);
      // Also refresh #chat-files so a model-created file shows up as
      // its own box below the transcript, not just this inline link.
      void loadChatFiles();
    }
    details.appendChild(buildToolResponseFold(tr, 'Raw output'));
    return details;
  }

  // buildFetchResultBlock is a two-level fold: outer <details> closed by default like every
  // tool result -- expanding shows the fetched link, with raw response/error in a further-nested
  // fold. Extracted out of buildToolResultBlocks.
  function buildFetchResultBlock(tr, input) {
    const details = document.createElement('details');
    details.className = 'chat-hook-result' + (tr.err ? ' chat-hook-result-error' : '');
    const summary = document.createElement('summary');
    summary.textContent = tr.tool_name;
    details.appendChild(summary);

    const target = document.createElement('div');
    target.className = 'chat-hook-target';
    const link = document.createElement('a');
    link.href = input;
    link.textContent = input;
    link.target = '_blank';
    link.rel = 'noopener noreferrer';
    target.appendChild(link);
    details.appendChild(target);

    details.appendChild(buildToolResponseFold(tr, tr.err ? 'Error' : 'Response'));
    return details;
  }

  // buildSearchResultBlock is the same closed-by-default outer fold as buildFetchResultBlock,
  // but for a query string (not a link) -- a parsed result list shows once expanded, raw JSON
  // still in the nested fold. Extracted out of buildToolResultBlocks.
  function buildSearchResultBlock(tr, input) {
    const details = document.createElement('details');
    details.className = 'chat-hook-result' + (tr.err ? ' chat-hook-result-error' : '');
    const summary = document.createElement('summary');
    summary.textContent = tr.tool_name;
    details.appendChild(summary);

    const target = document.createElement('div');
    target.className = 'chat-hook-target';
    const code = document.createElement('code');
    code.textContent = input;
    target.appendChild(code);
    details.appendChild(target);

    let parsed = null;
    try {
      parsed = JSON.parse(tr.output);
    } catch (e) {
      parsed = null;
    }
    if (parsed && Array.isArray(parsed.results) &&
        parsed.results.every((r) => r && typeof r.title === 'string' && typeof r.url === 'string')) {
      const list = document.createElement('ul');
      list.className = 'chat-hook-results-list';
      for (const r of parsed.results.slice(0, 5)) {
        const li = document.createElement('li');
        const a = document.createElement('a');
        a.href = r.url;
        a.textContent = r.title || r.url;
        a.target = '_blank';
        a.rel = 'noopener noreferrer';
        li.appendChild(a);
        list.appendChild(li);
      }
      details.appendChild(list);
    }

    details.appendChild(buildToolResponseFold(tr, tr.err ? 'Error' : 'Raw output'));
    return details;
  }

  // buildGenericResultBlock is the fallback: single-level, closed-by-default rendering, for any
  // non-fetch/search tool or one without a single string argument. Extracted out of
  // buildToolResultBlocks.
  function buildGenericResultBlock(tr) {
    const details = document.createElement('details');
    details.className = 'chat-hook-result' + (tr.err ? ' chat-hook-result-error' : '');
    const summary = document.createElement('summary');
    summary.textContent = tr.tool_name;
    details.appendChild(summary);
    const pre = document.createElement('pre');
    pre.textContent = tr.err ? tr.err : tr.output;
    details.appendChild(pre);
    return details;
  }

  function buildToolResultBlocks(toolResults) {
    const nodes = [];
    if (!toolResults || toolResults.length === 0) return nodes;
    for (const tr of toolResults) {
      const name = (tr.tool_name || '').toLowerCase();
      const input = firstArgumentValue(tr.arguments);
      if (name === 'write_file' && !tr.err) {
        nodes.push(buildWriteFileResultBlock(tr));
      } else if (name.includes('fetch') && input) {
        nodes.push(buildFetchResultBlock(tr, input));
      } else if (name.includes('search') && input) {
        nodes.push(buildSearchResultBlock(tr, input));
      } else {
        nodes.push(buildGenericResultBlock(tr));
      }
    }
    return nodes;
  }

  // buildInterleavedProgressBlocks merges one turn's thinking blocks and tool-result blocks into
  // a single list in true chronological order, instead of two separate groups (every thinking
  // block, then every tool result) -- entry.round/tr.round number the same completion-call
  // sequence (see domain.ReasoningBlock.Round/domain.ToolCallResult.Round's own doc comments), so
  // a stable sort by round reproduces the actual order of events: one round's thinking (if any)
  // always comes before that round's own tool-call results, which come before the next round's.
  function buildInterleavedProgressBlocks(thinking, toolResults) {
    const items = thinking.map((entry) => ({ round: entry.round, build: () => buildThinkingBlock(entry, thinking.length) }));
    for (const tr of toolResults) items.push({ round: tr.round, build: () => buildToolResultBlocks([tr])[0] });
    items.sort((a, b) => a.round - b.round);
    return items.map((it) => it.build());
  }

  // renderChatMessage appends one {role, content} turn to #chat-messages. User/assistant are
  // told apart by alignment/tint, not a label. Assistant text is rendered as markdown (escaped
  // first); user text is shown as plain text, since typed markdown isn't meant to be
  // reinterpreted. contextTrimmed (assistant-only) surfaces the backend's context_trimmed flag --
  // since the client resends full history but the backend silently drops the oldest messages to
  // fit budget, without this note a user couldn't tell the answer was generated on a partial
  // conversation. toolResults/thinking (assistant-only) are interleaved in chronological order
  // (see buildInterleavedProgressBlocks) above the answer -- below the user's prompt and above
  // the response, matching the order the turn actually happened in, not grouped by kind.
  // emptyAnswer (assistant-only, display-only) replaces the answer bubble with the empty-answer
  // notice, shown after the thinking/tool-result blocks. Token usage is NOT rendered here -- see
  // renderTokenUsage's persistent summary instead.
  function renderChatMessage(role, content, contextTrimmed, toolResults, thinking, emptyAnswer) {
    const msg = document.createElement('div');
    msg.className = role === 'user' ? 'chat-msg chat-msg-user' : 'chat-msg chat-msg-assistant';

    if (role === 'assistant' && ((Array.isArray(thinking) && thinking.length > 0) || (toolResults && toolResults.length > 0))) {
      for (const node of buildInterleavedProgressBlocks(thinking || [], toolResults || [])) msg.appendChild(node);
    }

    const showNotice = role === 'assistant' && emptyAnswer === true;
    if (!showNotice) {
      const bubble = document.createElement('div');
      bubble.className = 'chat-msg-bubble';
      if (role === 'assistant') {
        bubble.innerHTML = renderMarkdown(content);
      } else {
        bubble.textContent = content;
      }
      msg.appendChild(bubble);
    }

    if (role === 'assistant' && contextTrimmed) {
      const note = document.createElement('div');
      note.className = 'chat-context-note';
      note.textContent = 'Older messages were dropped from context to fit the model’s limit.';
      msg.appendChild(note);
    }

    if (showNotice) msg.appendChild(buildEmptyAnswerNotice());

    chatMessages.appendChild(msg);
    // Scroll the page so the new turn's beginning lands at the top of the viewport -- scrolling
    // to msg's own top ({block: 'start'}), not its bottom/scrollIntoView()'s default (nearest,
    // which can land on the end), means a long answer is always read from its first line.
    // #chat-messages has no scroll/max-height of its own (see its CSS comment) -- the whole page
    // is the only scrolling container, so this is the browser's own default scroll target.
    msg.scrollIntoView({ block: 'start' });
    return msg;
  }

  // renderActiveTab fully re-renders #chat-messages from the active tab's stored history,
  // replaying every past turn -- needed on any tab switch, since #chat-messages holds no state
  // between switches. Each entry keeps its own context_trimmed/tool_results, so switching back
  // shows exactly what it showed before.
  function renderActiveTab() {
    clear(chatMessages);
    const tab = activeTab();
    for (const m of tab.history) {
      if (m.role === 'user') {
        renderChatMessage('user', m.content);
      } else if (m.role === 'assistant') {
        renderChatMessage('assistant', m.content, m.context_trimmed, m.tool_results, m.thinking, m.empty_answer);
      }
    }
    chatStatus.textContent = '';
    renderTokenUsage(tab.tokenUsage);
    // Reflect this tab's chosen agent in the picker -- falls back to "Default agent" if none was
    // selected, or it names an agent with no matching option (e.g. imported, or since deleted).
    chatAgentSelect.value = tab.agentId || '';
    // This tab's own thinking choice, sampling overrides and in-flight turn (if any).
    renderThinkingControl();
    renderSamplingInputs();
    renderToolSettingsInputs();
    if (tab.job) renderJobStatus(tab);
    updateJobControls();
    renderChatBufferEditorStyle();
  }

  // renderChatBufferEditorStyle is the Carrier (Theme-2) mirror of renderActiveTab()'s own
  // #chat-messages rebuild: rebuilds #carrier-buffer as one .carrier-buf-row per history entry
  // (gutter line number via the CSS `bufline` counter), reusing the exact same
  // buildInterleavedProgressBlocks/renderMarkdown/buildEmptyAnswerNotice helpers Theme 1 uses --
  // no duplicated markdown/math/fold logic. Also mirrors the agent picker's value. Additive only
  // -- called right alongside renderActiveTab(), never replacing it.
  function renderChatBufferEditorStyle() {
    const openStates = captureDetailsOpenStates(carrierBuffer);
    clear(carrierBuffer);
    const tab = activeTab();
    if (!tab) return;
    for (const m of tab.history) {
      if (m.role !== 'user' && m.role !== 'assistant') continue;
      const row = document.createElement('div');
      row.className = 'carrier-buf-row';
      const gutter = document.createElement('div');
      gutter.className = 'carrier-buf-gutter';
      row.appendChild(gutter);

      const content = document.createElement('div');
      content.className = 'carrier-buf-content';

      const roleLabel = document.createElement('span');
      roleLabel.className = 'carrier-buf-role';
      roleLabel.textContent = m.role === 'user' ? '>' : '#';
      content.appendChild(roleLabel);

      if (m.role === 'assistant' && ((Array.isArray(m.thinking) && m.thinking.length > 0) || (m.tool_results && m.tool_results.length > 0))) {
        for (const node of buildInterleavedProgressBlocks(m.thinking || [], m.tool_results || [])) content.appendChild(node);
      }

      if (m.role === 'assistant' && m.empty_answer === true) {
        content.appendChild(buildEmptyAnswerNotice());
      } else {
        const bubble = document.createElement('span');
        bubble.className = 'chat-msg-bubble';
        if (m.role === 'assistant') {
          bubble.innerHTML = renderMarkdown(m.content);
        } else {
          bubble.textContent = m.content;
        }
        content.appendChild(bubble);
      }

      if (m.role === 'assistant' && m.context_trimmed) {
        const note = document.createElement('div');
        note.className = 'chat-context-note';
        note.textContent = 'Older messages were dropped from context to fit the model’s limit.';
        content.appendChild(note);
      }

      row.appendChild(content);
      carrierBuffer.appendChild(row);
    }
    restoreDetailsOpenStates(carrierBuffer, openStates);
    carrierAgentSelect.value = chatAgentSelect.value;
  }

  // renderTabs rebuilds the tab strip from `tabs` -- called after any change to the list or
  // active tab. The close button is omitted while only one tab remains, so at least one stays
  // open; closing needs no confirmation, since history was already exportable beforehand.
  function renderTabs() {
    clear(chatTabList);
    for (const tab of tabs) {
      const item = document.createElement('div');
      item.className = 'chat-tab' + (tab.id === activeTabId ? ' chat-tab-active' : '');
      item.setAttribute('role', 'tab');
      item.setAttribute('aria-selected', String(tab.id === activeTabId));

      const switchBtn = document.createElement('button');
      switchBtn.type = 'button';
      switchBtn.className = 'chat-tab-label';
      switchBtn.textContent = tab.title;
      // Clicking the label switches to that tab -- unless already active, where switching is a
      // no-op, so the click renames it instead (renameTab).
      switchBtn.title = tab.id === activeTabId ? 'Rename "' + tab.title + '"' : tab.title;
      switchBtn.addEventListener('click', () => {
        if (tab.id === activeTabId) {
          renameTab(tab.id);
        } else {
          switchTab(tab.id);
        }
      });
      item.appendChild(switchBtn);

      const pinBtn = document.createElement('button');
      pinBtn.type = 'button';
      pinBtn.className = 'chat-tab-action chat-tab-pin' + (tab.persisted ? ' chat-tab-pin-active' : '');
      pinBtn.title = tab.persisted ? 'Unpin (this chat and its files will be deleted)' : 'Pin to save this chat and allow file attachments';
      pinBtn.setAttribute('aria-label', pinBtn.title);
      pinBtn.innerHTML = pinIconSVG(tab.persisted);
      pinBtn.addEventListener('click', () => togglePinTab(tab.id));
      item.appendChild(pinBtn);

      if (tabs.length > 1) {
        const closeBtn = document.createElement('button');
        closeBtn.type = 'button';
        closeBtn.className = 'chat-tab-close';
        closeBtn.textContent = '×';
        closeBtn.title = 'Close ' + tab.title;
        closeBtn.setAttribute('aria-label', 'Close ' + tab.title);
        closeBtn.addEventListener('click', () => closeTab(tab.id));
        item.appendChild(closeBtn);
      }
      chatTabList.appendChild(item);
    }
    renderTabsEditorStyle();
  }

  // renderTabsEditorStyle is the Carrier (Theme-2) mirror of renderTabs() above: rebuilds
  // #carrier-session-list as file-tree-style rows instead of a tab strip. Additive only -- called
  // right alongside renderTabs(), never replacing it, so Theme 1's own #chat-tab-list is never
  // touched by this. Reuses pinIconSVG/togglePinTab/renameTab/closeTab/switchTab directly rather
  // than duplicating their logic.
  function renderTabsEditorStyle() {
    clear(carrierSessionList);
    for (const tab of tabs) {
      const row = document.createElement('li');
      row.className = 'carrier-session-row' + (tab.id === activeTabId ? ' active' : '');
      row.setAttribute('role', 'tab');
      row.setAttribute('aria-selected', String(tab.id === activeTabId));

      const glyph = document.createElement('span');
      glyph.className = 'carrier-session-glyph';
      glyph.setAttribute('aria-hidden', 'true');
      glyph.textContent = tab.id === activeTabId ? '●' : '▫';
      row.appendChild(glyph);

      const label = document.createElement('button');
      label.type = 'button';
      label.className = 'carrier-session-label';
      label.textContent = tab.title;
      label.title = tab.id === activeTabId ? 'Rename "' + tab.title + '"' : tab.title;
      label.addEventListener('click', () => {
        if (tab.id === activeTabId) {
          renameTab(tab.id);
        } else {
          switchTab(tab.id);
        }
      });
      row.appendChild(label);

      const actions = document.createElement('span');
      actions.className = 'carrier-session-actions';

      const pinBtn = document.createElement('button');
      pinBtn.type = 'button';
      pinBtn.className = 'carrier-icon-btn';
      pinBtn.title = tab.persisted ? 'Unpin (this chat and its files will be deleted)' : 'Pin to save this chat and allow file attachments';
      pinBtn.setAttribute('aria-label', pinBtn.title);
      pinBtn.innerHTML = pinIconSVG(tab.persisted);
      pinBtn.addEventListener('click', () => togglePinTab(tab.id));
      actions.appendChild(pinBtn);

      const renameBtn = document.createElement('button');
      renameBtn.type = 'button';
      renameBtn.className = 'carrier-icon-btn';
      renameBtn.title = 'Rename "' + tab.title + '"';
      renameBtn.setAttribute('aria-label', renameBtn.title);
      renameBtn.textContent = '✎';
      renameBtn.addEventListener('click', () => renameTab(tab.id));
      actions.appendChild(renameBtn);

      if (tabs.length > 1) {
        const closeBtn = document.createElement('button');
        closeBtn.type = 'button';
        closeBtn.className = 'carrier-icon-btn';
        closeBtn.textContent = '×';
        closeBtn.title = 'Close ' + tab.title;
        closeBtn.setAttribute('aria-label', 'Close ' + tab.title);
        closeBtn.addEventListener('click', () => closeTab(tab.id));
        actions.appendChild(closeBtn);
      }

      row.appendChild(actions);
      carrierSessionList.appendChild(row);
    }
    const active = activeTab();
    carrierTabbarTitle.textContent = active ? active.title : '';
  }

  function switchTab(id) {
    if (id === activeTabId) return;
    activeTabId = id;
    renderTabs();
    renderActiveTab();
    refreshTabFileState();
  }

  // newChatTab starts a fresh tab and, for a signed-in account, pins it immediately -- chats are
  // pinned by default now; unpinning is still a manual, explicit action via the pin button.
  function newChatTab() {
    const tab = makeTab();
    tabs.push(tab);
    activeTabId = tab.id;
    renderTabs();
    renderActiveTab();
    refreshTabFileState();
    if (signedIn) void pinTab(tab);
    return tab;
  }

  // forkActiveTab deep-copies the active tab's history (each message shallow-copied, so editing
  // the fork's tool_results can't mutate the source) into a new tab and switches to it. A fork
  // always starts unpinned, even from a pinned chat -- pinning is a separate action, so a fork
  // never silently shares the source's saved files.
  function forkActiveTab() {
    const source = activeTab();
    const tab = makeTab({
      title: source.title + ' (fork)',
      history: source.history.map((m) => ({ ...m })),
      tokenUsage: source.tokenUsage,
      agentId: source.agentId,
      thinking: source.thinking,
      sampling: { ...source.sampling },
      toolSettings: { ...source.toolSettings },
    });
    tabs.push(tab);
    activeTabId = tab.id;
    renderTabs();
    renderActiveTab();
    refreshTabFileState();
    return tab;
  }

  // renameTab prompts for a new title and applies it locally -- for a persisted tab, also
  // resyncs it to the server so it survives a reload. An unpersisted tab's title is session-only;
  // nothing is sent.
  function renameTab(id) {
    const tab = tabs.find((t) => t.id === id);
    if (!tab) return;
    const next = window.prompt('Rename this chat', tab.title);
    if (next === null) return;
    const trimmed = next.trim();
    if (!trimmed || trimmed === tab.title) return;
    tab.title = trimmed;
    renderTabs();
    void resyncPersistedChat(tab);
  }

  // pinnedChatBody is the PATCH/POST body for a tab's server-side row. thinking is null (follow
  // the model) or a boolean; sampling is null (follow the model) or only the overridden keys.
  // PATCH is a full replace, so what is absent here is cleared on the server. History goes out via
  // toPersistedHistory: {role, content} plus the bounded display-only thinking/tool_results of
  // assistant messages, so a resync never wipes what the server stored. (The model never sees
  // them: POST /chat uses toWireHistory.)
  function pinnedChatBody(tab) {
    return {
      title: tab.title, agent_id: tab.agentId || '', history: toPersistedHistory(tab.history),
      thinking: tab.thinking, sampling: hasSampling(tab.sampling) ? tab.sampling : null,
      tool_settings: hasToolSettings(tab.toolSettings) ? tab.toolSettings : null,
    };
  }

  // resyncPersistedChat pushes tab's title/agent/history/settings to its server-side row -- called after
  // every turn/rename of a persisted tab. Best-effort: a failed resync leaves the in-memory tab
  // correct; the next successful one catches the server up.
  async function resyncPersistedChat(tab, fetchOpts) {
    if (!tab.persisted || !tab.chatId) return;
    try {
      await fetch('/account/api/chats/' + encodeURIComponent(tab.chatId), {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(pinnedChatBody(tab)),
        ...fetchOpts,
      });
    } catch (err) {
      // Non-critical: see doc comment above.
    }
  }

  // pinTab creates this tab's server-side PersistedChat row -- from then on it survives a
  // reload and may attach files.
  async function pinTab(tab) {
    try {
      const resp = await fetch('/account/api/chats', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(pinnedChatBody(tab)),
      });
      if (!resp.ok) throw new Error(await resp.text() || resp.statusText);
      const data = await resp.json();
      tab.persisted = true;
      tab.chatId = data.id;
      renderTabs();
      refreshTabFileState();
    } catch (err) {
      chatStatus.textContent = 'Could not pin chat: ' + err.message;
    }
  }

  // unpinTab deletes this tab's server-side row (and every attached file, see
  // handleAccountDeleteChat's cascade) but leaves the tab open, back to session-only.
  async function unpinTab(tab) {
    if (!tab.chatId) return;
    try {
      const resp = await fetch('/account/api/chats/' + encodeURIComponent(tab.chatId), { method: 'DELETE' });
      if (!resp.ok) throw new Error(await resp.text() || resp.statusText);
      tab.persisted = false;
      tab.chatId = null;
      renderTabs();
      refreshTabFileState();
    } catch (err) {
      chatStatus.textContent = 'Could not unpin chat: ' + err.message;
    }
  }

  function togglePinTab(id) {
    const tab = tabs.find((t) => t.id === id);
    if (!tab) return;
    if (tab.persisted) {
      void unpinTab(tab);
    } else {
      void pinTab(tab);
    }
  }

  // closeTab removes a tab from the strip. A persisted tab first deletes its server-side row
  // (cascading to attached files) before removing it locally; the tab stays in place if that
  // delete fails, so a chat is never silently orphaned server-side. An unpersisted tab is simply
  // discarded.
  async function closeTab(id) {
    if (tabs.length <= 1) return;
    const tab = tabs.find((t) => t.id === id);
    if (!tab) return;
    if (tab.persisted && tab.chatId) {
      try {
        const resp = await fetch('/account/api/chats/' + encodeURIComponent(tab.chatId), { method: 'DELETE' });
        if (!resp.ok) throw new Error(await resp.text() || resp.statusText);
      } catch (err) {
        chatStatus.textContent = 'Could not close "' + tab.title + '": ' + err.message;
        return;
      }
    }
    const idx = tabs.findIndex((t) => t.id === id);
    if (idx === -1) return;
    abandonChatJob(tab);
    tabs.splice(idx, 1);
    if (activeTabId === id) {
      activeTabId = tabs[Math.max(0, idx - 1)].id;
      renderActiveTab();
      refreshTabFileState();
    }
    renderTabs();
  }

  // abandonChatJob stops following tab's running turn (the tab is going away) and asks the server
  // to cancel it, best-effort -- nobody is left to read the answer.
  function abandonChatJob(tab) {
    const job = tab.job;
    if (!job) return;
    if (job.id) {
      forgetChatJob(job.id);
      void fetch('/chat/jobs/' + encodeURIComponent(job.id), { method: 'DELETE' }).catch(() => {});
    }
    endChatJob(tab, job);
  }

  // serializeTab/deserializeTab are the pure JSON shape Export/Import trade in -- kept separate
  // from the DOM-triggering functions below so the format is testable without a real file round
  // trip.
  function serializeTab(tab) {
    return JSON.stringify({
      title: tab.title, history: tab.history.filter((m) => !m.empty_answer), agent_id: tab.agentId || '',
      thinking: tab.thinking, sampling: hasSampling(tab.sampling) ? tab.sampling : null,
      tool_settings: hasToolSettings(tab.toolSettings) ? tab.toolSettings : null,
    }, null, 2);
  }

  // deserializeTab validates/normalizes an imported chat export -- tolerant of a hand-edited/
  // partial file (drops unrecognizable entries rather than rejecting the whole import), but
  // throws if there's no history array at all.
  function deserializeTab(jsonText) {
    const parsed = JSON.parse(jsonText);
    if (!parsed || typeof parsed !== 'object' || !Array.isArray(parsed.history)) {
      throw new Error('not a valid chat export');
    }
    const history = parsed.history
      .filter((m) => m && (m.role === 'user' || m.role === 'assistant') && typeof m.content === 'string')
      .map((m) => ({
        role: m.role,
        content: m.content,
        context_trimmed: !!m.context_trimmed,
        tool_results: normalizeToolResults(m.tool_results),
        thinking: normalizeThinking(m.thinking),
      }));
    const title = typeof parsed.title === 'string' && parsed.title ? parsed.title : 'Imported chat';
    const agentId = typeof parsed.agent_id === 'string' ? parsed.agent_id : '';
    const thinking = typeof parsed.thinking === 'boolean' ? parsed.thinking : null;
    return {
      title: title, history: history, agentId: agentId, thinking: thinking,
      sampling: sanitizeSampling(parsed.sampling),
      toolSettings: sanitizeToolSettings(parsed.tool_settings),
    };
  }

  // exportActiveTab downloads the active tab as JSON via a throwaway <a download> link -- the
  // standard no-server-round-trip way to save browser data.
  function exportActiveTab() {
    const tab = activeTab();
    const blob = new Blob([serializeTab(tab)], { type: 'application/json' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = (tab.title || 'chat').replace(/[^a-z0-9-_]+/gi, '_') + '.json';
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(url);
  }

  function importTabFromJSON(jsonText) {
    const parsedTab = deserializeTab(jsonText);
    const tab = makeTab({
      title: parsedTab.title, history: parsedTab.history, tokenUsage: null, agentId: parsedTab.agentId,
      thinking: parsedTab.thinking, sampling: parsedTab.sampling,
      toolSettings: parsedTab.toolSettings,
    });
    tabs.push(tab);
    activeTabId = tab.id;
    renderTabs();
    renderActiveTab();
    refreshTabFileState();
    return tab;
  }

  chatTabNewBtn.addEventListener('click', newChatTab);
  chatTabForkBtn.addEventListener('click', forkActiveTab);
  chatTabExportBtn.addEventListener('click', exportActiveTab);
  chatTabImportBtn.addEventListener('click', () => chatTabImportInput.click());
  // Carrier (Theme-2) mirror of the four buttons above -- real file inputs (chatTabImportInput/
  // chatAttachInput below) are not duplicated, these just forward into them.
  carrierTabNewBtn.addEventListener('click', newChatTab);
  carrierTabForkBtn.addEventListener('click', forkActiveTab);
  carrierTabExportBtn.addEventListener('click', exportActiveTab);
  carrierTabImportBtn.addEventListener('click', () => chatTabImportInput.click());
  chatTabImportInput.addEventListener('change', async () => {
    const file = chatTabImportInput.files[0];
    chatTabImportInput.value = '';
    if (!file) return;
    try {
      importTabFromJSON(await file.text());
    } catch (err) {
      chatStatus.textContent = 'Could not import chat: ' + err.message;
    }
  });

  // uploadAttachedFile posts to /account/api/files (same endpoint as Your files) -- the model
  // discovers/reads it via the file-operations MCP server's tools, not injected into the message
  // text. 404/503 usually means no regular-user session or the feature isn't configured. Only a
  // pinned tab can reach this (updateAttachAvailability disables the button otherwise); the
  // backend also rejects an upload with no chat_id as defense in depth.
  async function uploadAttachedFile(file) {
    const tab = activeTab();
    const body = new FormData();
    body.append('file', file);
    if (tab?.chatId) body.append('chat_id', tab.chatId);
    const resp = await fetch('/account/api/files', { method: 'POST', body });
    if (!resp.ok) throw new Error(await resp.text() || resp.statusText);
    return resp.json();
  }

  chatAttachBtn.addEventListener('click', () => chatAttachInput.click());
  // Carrier (Theme-2) mirror -- forwards into the same real hidden file input.
  carrierAttachBtn.addEventListener('click', () => chatAttachInput.click());
  chatAttachInput.addEventListener('change', async () => {
    const file = chatAttachInput.files[0];
    chatAttachInput.value = '';
    if (!file) return;
    try {
      const uploaded = await uploadAttachedFile(file);
      chatStatus.textContent = 'Attached "' + uploaded.filename + '" -- ask about it and the model will read it.';
      void loadChatFiles();
    } catch (err) {
      chatStatus.textContent = 'Could not attach file: ' + err.message;
    }
  });

  // viewIconSVG is the same eye glyph as admin.js's ICON_SVGS.view, duplicated locally rather
  // than loading admin.js on this public page for one icon -- same reasoning as buildDonutSVG
  // above. stroke="currentColor" keeps it matching the surrounding button's color/hover/focus.
  function viewIconSVG() {
    return '<svg viewBox="0 0 24 24" width="24" height="24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M1 12s4-8 11-8 11 8 11 8-4 8-11 8-11-8-11-8z"/><circle cx="12" cy="12" r="3"/></svg>';
  }

  // isPreviewableImage/isPreviewableText decide how viewChatFile renders a file's content --
  // anything else (a PDF, a zip, ...) falls back to a plain "no preview" message plus its
  // existing download link, rather than guessing at how to display it.
  function isPreviewableImage(contentType) {
    return (contentType || '').startsWith('image/');
  }
  function isPreviewableText(contentType) {
    return (contentType || '').startsWith('text/') || /^application\/(json|javascript|xml|x-yaml|yaml)\b/.test(contentType || '');
  }

  // previewObjectURL tracks the last image preview's blob: URL so it can be revoked before the
  // next preview creates a new one (or the dialog is closed) -- otherwise each view leaks memory.
  let previewObjectURL = null;
  function revokePreviewObjectURL() {
    if (previewObjectURL) {
      URL.revokeObjectURL(previewObjectURL);
      previewObjectURL = null;
    }
  }

  // viewChatFile opens #file-preview-dialog (a native <dialog>, so Escape-to-close and backdrop
  // focus-trapping come for free) and fills it with the file's own content: text is fetched and
  // shown in a <pre>, an image is shown inline, anything else gets a plain fallback message.
  async function viewChatFile(f) {
    filePreviewTitle.textContent = f.filename;
    clear(filePreviewBody);
    filePreviewBody.textContent = 'Loading…';
    filePreviewDialog.showModal();
    try {
      const resp = await fetch('/account/api/files/' + encodeURIComponent(f.id));
      if (!resp.ok) throw new Error(await resp.text() || resp.statusText);
      clear(filePreviewBody);
      if (isPreviewableImage(f.content_type)) {
        revokePreviewObjectURL();
        const blob = await resp.blob();
        previewObjectURL = URL.createObjectURL(blob);
        const img = document.createElement('img');
        img.className = 'file-preview-image';
        img.src = previewObjectURL;
        img.alt = f.filename;
        filePreviewBody.appendChild(img);
      } else if (isPreviewableText(f.content_type)) {
        const pre = document.createElement('pre');
        pre.textContent = await resp.text();
        filePreviewBody.appendChild(pre);
      } else {
        const p = document.createElement('p');
        p.textContent = 'No preview available for this file type (' + (f.content_type || 'unknown') + '). Use the filename link to download it instead.';
        filePreviewBody.appendChild(p);
      }
    } catch (err) {
      clear(filePreviewBody);
      filePreviewBody.textContent = 'Could not load file: ' + err.message;
    }
  }

  filePreviewClose.addEventListener('click', () => filePreviewDialog.close());
  filePreviewDialog.addEventListener('close', revokePreviewObjectURL);

  // renderChatFileBox builds one box for #chat-files -- a real download link (works like any
  // link: open in new tab, copy address), a "view" icon that opens the content preview dialog,
  // and a "×" that deletes outright, no confirmation -- a quick, low-friction remove, unlike the
  // Your files page's more deliberate delete.
  function renderChatFileBox(f) {
    const box = document.createElement('div');
    box.className = 'chat-file-box';
    box.dataset.fileId = f.id;
    const link = document.createElement('a');
    link.href = '/account/api/files/' + encodeURIComponent(f.id);
    link.textContent = f.filename;
    link.title = 'Download ' + f.filename;
    box.appendChild(link);
    const viewBtn = document.createElement('button');
    viewBtn.type = 'button';
    viewBtn.className = 'chat-file-view';
    viewBtn.innerHTML = viewIconSVG();
    viewBtn.title = 'View ' + f.filename;
    viewBtn.setAttribute('aria-label', 'View ' + f.filename);
    viewBtn.addEventListener('click', () => viewChatFile(f));
    box.appendChild(viewBtn);
    const closeBtn = document.createElement('button');
    closeBtn.type = 'button';
    closeBtn.className = 'chat-file-close';
    closeBtn.textContent = '×';
    closeBtn.title = 'Delete ' + f.filename;
    closeBtn.setAttribute('aria-label', 'Delete ' + f.filename);
    closeBtn.addEventListener('click', () => deleteChatFile(f.id));
    box.appendChild(closeBtn);
    return box;
  }

  // renderChatFiles fully replaces #chat-files' contents after every load/upload/create/delete,
  // same "small list, re-render it" convention as account_files.js. Hidden entirely (not just
  // empty) when there are no files.
  function renderChatFiles(files) {
    clear(chatFiles);
    files.forEach((f) => chatFiles.appendChild(renderChatFileBox(f)));
    chatFiles.hidden = files.length === 0;
    renderChatFilesEditorStyle(files);
  }

  // renderChatFilesEditorStyle is the Carrier (Theme-2) mirror of renderChatFiles() above --
  // reuses renderChatFileBox a second time (a DOM node can't be shared between two parents).
  // Additive only -- called right alongside renderChatFiles().
  function renderChatFilesEditorStyle(files) {
    clear(carrierChatFiles);
    files.forEach((f) => carrierChatFiles.appendChild(renderChatFileBox(f)));
    carrierChatFiles.hidden = files.length === 0;
  }

  // loadChatFiles is best-effort and silent on failure (like loadSession) -- an admin session or
  // unconfigured Files both 404/503, and #chat-files just stays hidden. Scoped to the active
  // tab's chat_id -- an unpersisted tab has none, so it short-circuits to empty rather than
  // fetching the account's entire file list (that's what Your files is for).
  async function loadChatFiles() {
    const tab = activeTab();
    if (!tab?.persisted || !tab?.chatId) {
      renderChatFiles([]);
      return;
    }
    try {
      const resp = await fetch('/account/api/files?chat_id=' + encodeURIComponent(tab.chatId));
      if (!resp.ok) return;
      renderChatFiles(await resp.json());
    } catch (err) {
      // Non-critical: the strip simply stays empty/hidden.
    }
  }

  // updateAttachAvailability enables the attach button only for a pinned tab -- account_files.go
  // requires a chat_id on upload, and an unpinned tab has none.
  function updateAttachAvailability() {
    const tab = activeTab();
    const persisted = !!tab?.persisted;
    chatAttachBtn.disabled = !persisted;
    chatAttachBtn.title = persisted ? 'Attach a file for the model to inspect' : 'Pin this chat first to attach files';
    chatAttachBtn.setAttribute('aria-label', chatAttachBtn.title);
  }

  // refreshTabFileState re-evaluates attach availability and reloads the file strip for the
  // active tab -- called after anything that changes the active tab or its persisted state.
  function refreshTabFileState() {
    updateAttachAvailability();
    void loadChatFiles();
  }

  // loadPersistedChats reloads every pinned chat on page load, replacing the default empty tab
  // (most-recently-updated first, per ListChats) -- only for a confirmed role=user session.
  // Chats are pinned by default: with no existing pinned chats yet, the default tab is pinned in
  // place instead of staying session-only. An assistant message's stored display-only
  // tool_results/thinking come back with it, so a reloaded turn shows its Thinking and tool-call
  // folds like the live reply did (older chats stored none); context_trimmed is not stored.
  async function loadPersistedChats() {
    try {
      const resp = await fetch('/account/api/chats');
      if (!resp.ok) return;
      const chats = await resp.json();
      if (!Array.isArray(chats) || chats.length === 0) {
        await pinTab(tabs[0]);
        return;
      }
      tabs.length = 0;
      for (const c of chats) {
        tabs.push(makeTab({
          title: c.title,
          history: (c.history || []).map((m) => ({
            role: m.role, content: m.content, context_trimmed: false,
            tool_results: m.role === 'assistant' ? normalizeToolResults(m.tool_results) : [],
            thinking: m.role === 'assistant' ? normalizeThinking(m.thinking) : [],
          })),
          agentId: c.agent_id || '',
          persisted: true,
          chatId: c.id,
          thinking: typeof c.thinking === 'boolean' ? c.thinking : null,
          sampling: sanitizeSampling(c.sampling),
          toolSettings: sanitizeToolSettings(c.tool_settings),
          tokenUsage: c.token_usage || null,
        }));
      }
      activeTabId = tabs[0].id;
      renderTabs();
      renderActiveTab();
      refreshTabFileState();
    } catch (err) {
      // Non-critical: the default empty tab is left in place.
    }
  }

  async function deleteChatFile(id) {
    try {
      const resp = await fetch('/account/api/files/' + encodeURIComponent(id), { method: 'DELETE' });
      if (!resp.ok) throw new Error(await resp.text() || resp.statusText);
      const box = chatFiles.querySelector('[data-file-id="' + id + '"]');
      if (box) box.remove();
      if (chatFiles.children.length === 0) chatFiles.hidden = true;
    } catch (err) {
      chatStatus.textContent = 'Could not delete file: ' + err.message;
    }
  }

  // toWireHistory strips client-side rendering metadata (context_trimmed/tool_results/thinking,
  // kept only so renderActiveTab can replay folds) down to the {role, content} pairs the model
  // is given: POST /chat bodies and the job snapshot. Sending the untrimmed entries was a real
  // bug: tool_results carries each web_fetch's full untruncated page text, so even a few tool
  // calls made the resent payload grow every turn until nginx's client_max_body_size rejected it
  // (413). Thinking and tool results are display-only and must never reach the model.
  // The empty-answer notice entry (empty_answer: true) is display-only and is dropped here, so it
  // never reaches the model, the pinned-chat resync or a job snapshot.
  function toWireHistory(history) {
    return history.filter((m) => !m.empty_answer).map((m) => ({ role: m.role, content: m.content }));
  }

  // toPersistedHistory is the history a PINNED chat is saved with (PATCH/POST
  // /account/api/chats): the wire shape plus, on assistant messages, the bounded display-only
  // thinking/tool_results so they survive a reload. A resync sends them back unchanged -- PATCH is
  // a full replace, so leaving them out would wipe what the server stored. The same total budget
  // as the server's applies: past it the oldest messages' extras are left out. Only the PATCH/POST
  // body ever carries them; POST /chat uses toWireHistory.
  function toPersistedHistory(history) {
    const out = history.filter((m) => !m.empty_answer).map((m) => {
      const msg = { role: m.role, content: m.content };
      if (m.role !== 'assistant') return msg;
      const extras = boundedExtras(m);
      if (extras.thinking.length > 0) msg.thinking = extras.thinking;
      if (extras.tool_results.length > 0) msg.tool_results = extras.tool_results;
      return msg;
    });
    let total = 0;
    for (const m of out) total += extrasBytes(m.thinking || [], m.tool_results || []);
    for (let i = 0; total > EXTRAS_LIMITS.historyBytes && i < out.length; i++) {
      total -= extrasBytes(out[i].thinking || [], out[i].tool_results || []);
      delete out[i].thinking;
      delete out[i].tool_results;
    }
    return out;
  }

  // gpuUnavailableMessage turns the 503 {"error":"gpu_mode_unavailable","in_progress":...,
  // "detail":...} body (an administrator is switching the chat model, so the GPU host is reloading
  // it, or that reload failed) into a readable status line; null for any other body so the caller
  // prints it verbatim.
  function gpuUnavailableMessage(body) {
    let parsed;
    try { parsed = JSON.parse(body); } catch (_) { return null; }
    if (parsed?.error !== 'gpu_mode_unavailable') return null;
    if (parsed.in_progress || !parsed.detail) {
      return 'The chat model is being switched by an administrator; this takes about a minute. Try again shortly.';
    }
    return 'Switching the chat model failed: ' + parsed.detail;
  }

  // chatFailureMessage is the status line for a non-2xx /chat reply.
  function chatFailureMessage(status, body) {
    const friendly = status === 503 ? gpuUnavailableMessage(body) : null;
    return friendly || 'Chat failed: ' + body.trim();
  }

  // --- Per-chat options: thinking switch + sampling overrides --------------------------------
  // chatModelOptions mirrors GET /chat/options for the ACTIVE model (never named): whether it has
  // a thinking switch (and its default) and the sampling defaults/ranges/ceiling. null means "not
  // loaded or not available" -- the Thinking toggle and Sampling panel stay hidden then, but a
  // tab's own stored choices are NOT dropped (only a successful answer that says the model does
  // not support something drops it, see applyChatOptions).
  let chatModelOptions = null;
  const SAMPLING_KEYS = ['temperature', 'top_p', 'top_k', 'max_tokens'];
  // Mirrors domain.ChatTemperatureMax/ChatTopPMax/... -- only used until /chat/options supplies
  // the authoritative ranges (and when importing a file with no options loaded yet).
  const SAMPLING_FALLBACK_RANGES = {
    temperature: { min: 0, max: 2 },
    top_p: { min_exclusive: 0, max: 1 },
    top_k: { min: 0 },
    max_tokens: { min: 1 },
  };
  const SAMPLING_INTEGER_KEYS = { top_k: true, max_tokens: true };
  const SAMPLING_LABELS = { temperature: 'Temperature', top_p: 'Top P', top_k: 'Top K', max_tokens: 'Max tokens' };

  function samplingRange(key) {
    const r = chatModelOptions?.sampling?.ranges?.[key];
    return r && typeof r === 'object' ? r : SAMPLING_FALLBACK_RANGES[key];
  }

  // samplingFieldError returns '' for an acceptable value of one sampling key, else a message --
  // the same rules as domain.ChatSampling.Validate (the server re-checks and answers 400).
  // withCeiling additionally enforces the model's max_tokens ceiling from /chat/options.
  function samplingFieldError(key, value, withCeiling) {
    const label = SAMPLING_LABELS[key];
    const r = samplingRange(key);
    if (typeof value !== 'number' || !Number.isFinite(value)) return label + ' must be a number.';
    if (SAMPLING_INTEGER_KEYS[key] && !Number.isInteger(value)) return label + ' must be a whole number.';
    if (typeof r.min === 'number' && value < r.min) return label + ' must be at least ' + r.min + '.';
    if (typeof r.min_exclusive === 'number' && value <= r.min_exclusive) return label + ' must be above ' + r.min_exclusive + '.';
    if (typeof r.max === 'number' && value > r.max) return label + ' must be at most ' + r.max + '.';
    const ceiling = chatModelOptions?.sampling?.ceiling;
    if (withCeiling && key === 'max_tokens' && typeof ceiling === 'number' && value > ceiling) {
      return label + ' must be at most ' + ceiling + ' (the model\u2019s limit).';
    }
    return '';
  }

  // sanitizeSampling keeps only well-typed, in-range values of the four known keys -- used for
  // data from outside this page (an imported file, a stored chat).
  function sanitizeSampling(raw) {
    const out = {};
    if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return out;
    for (const key of SAMPLING_KEYS) {
      if (typeof raw[key] === 'number' && samplingFieldError(key, raw[key], false) === '') out[key] = raw[key];
    }
    return out;
  }

  function hasSampling(sampling) {
    return Object.keys(sampling || {}).length > 0;
  }

  // toolSettingKey matches domain.PersistedChat.ToolSettings' own key shape --
  // a tool name alone isn't unique across servers.
  function toolSettingKey(serverID, toolName) {
    return serverID + '/' + toolName;
  }

  // sanitizeToolSettings keeps only well-typed entries (an object with a boolean `enabled`;
  // `network_enabled` defaults true if missing/mistyped) -- used for data from outside this page
  // (an imported file, a stored chat), same role as sanitizeSampling.
  function sanitizeToolSettings(raw) {
    const out = {};
    if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return out;
    for (const key of Object.keys(raw)) {
      const v = raw[key];
      if (v && typeof v === 'object' && typeof v.enabled === 'boolean') {
        out[key] = { enabled: v.enabled, network_enabled: typeof v.network_enabled === 'boolean' ? v.network_enabled : true };
      }
    }
    return out;
  }

  function hasToolSettings(toolSettings) {
    return Object.keys(toolSettings || {}).length > 0;
  }

  // toolSettingValue is one tool's effective setting for tab -- an absent key means fully on
  // (Enabled and Network access both true), per ChatToolSetting's own default-on rule.
  function toolSettingValue(tab, key) {
    const s = tab.toolSettings[key];
    return { enabled: s?.enabled !== false, networkEnabled: s?.network_enabled !== false };
  }

  // setToolSetting applies one checkbox change for tool key on tab -- field is 'enabled' or
  // 'network_enabled'. Back at the implicit default (both true), the entry is dropped entirely
  // rather than stored as an explicit {true, true}, keeping tab.toolSettings minimal and matching
  // what a client that never touched this tool would send.
  function setToolSetting(tab, key, field, value) {
    const current = toolSettingValue(tab, key);
    const next = {
      enabled: field === 'enabled' ? value : current.enabled,
      network_enabled: field === 'network_enabled' ? value : current.networkEnabled,
    };
    if (next.enabled && next.network_enabled) {
      delete tab.toolSettings[key];
    } else {
      tab.toolSettings[key] = next;
    }
    scheduleSettingsSync(tab);
  }

  // normalizeChatOptions turns a /chat/options body into the shape this file uses; null when the
  // body is not an object at all. Anything missing/mistyped counts as "not supported / no default".
  function normalizeChatOptions(raw) {
    if (!raw || typeof raw !== 'object') return null;
    const t = raw.thinking && typeof raw.thinking === 'object' ? raw.thinking : {};
    const s = raw.sampling && typeof raw.sampling === 'object' ? raw.sampling : {};
    const num = (v) => (typeof v === 'number' && Number.isFinite(v) ? v : null);
    return {
      thinking: { supported: t.supported === true, default: t.supported === true && t.default === true },
      sampling: {
        temperature: num(s.temperature), top_p: num(s.top_p), top_k: num(s.top_k), max_tokens: num(s.max_tokens),
        ceiling: num(s.max_tokens_ceiling),
        ranges: s.ranges && typeof s.ranges === 'object' ? s.ranges : {},
      },
    };
  }

  // loadChatOptions fetches /chat/options (called once signed in and after every finished turn --
  // an admin may have switched the active model meanwhile). A failure just hides the controls.
  async function loadChatOptions() {
    try {
      const resp = await fetch('/chat/options', { cache: 'no-store' });
      chatModelOptions = resp.ok ? normalizeChatOptions(await resp.json()) : null;
    } catch {
      chatModelOptions = null;
    }
    applyChatOptions();
  }

  // settingsSyncTimers debounces the pinned-chat resync after a thinking/sampling edit -- keyed
  // by tab id rather than stored on the tab, so a tab stays plain JSON-able data.
  const settingsSyncTimers = new Map();
  function scheduleSettingsSync(tab) {
    if (!tab.persisted || !tab.chatId) return;
    clearTimeout(settingsSyncTimers.get(tab.id));
    settingsSyncTimers.set(tab.id, setTimeout(() => {
      settingsSyncTimers.delete(tab.id);
      void resyncPersistedChat(tab);
    }, chatJobConfig.settingsSyncMs));
  }

  function renderThinkingControl() {
    const tab = activeTab();
    if (!tab) return;
    chatThinking.checked = tab.thinking !== null ? tab.thinking : !!chatModelOptions?.thinking.default;
    renderThinkingControlEditorStyle();
  }

  // renderThinkingControlEditorStyle is the Carrier (Theme-2) mirror of renderThinkingControl()
  // above -- additive only, called right alongside it.
  function renderThinkingControlEditorStyle() {
    const tab = activeTab();
    if (!tab) return;
    carrierChatThinking.checked = tab.thinking !== null ? tab.thinking : !!chatModelOptions?.thinking.default;
  }

  function renderSamplingInputs() {
    const tab = activeTab();
    if (!tab) return;
    for (const key of SAMPLING_KEYS) {
      chatSamplingInputs[key].value = tab.sampling[key] === undefined ? '' : String(tab.sampling[key]);
    }
    chatSamplingError.textContent = '';
    renderSamplingInputsEditorStyle();
  }

  // renderSamplingInputsEditorStyle is the Carrier (Theme-2) mirror of renderSamplingInputs()
  // above -- additive only, called right alongside it.
  function renderSamplingInputsEditorStyle() {
    const tab = activeTab();
    if (!tab) return;
    for (const key of SAMPLING_KEYS) {
      carrierSamplingInputs[key].value = tab.sampling[key] === undefined ? '' : String(tab.sampling[key]);
    }
    carrierSamplingError.textContent = '';
  }

  // mcpToolsCache/mcpToolsPromise cache GET /chat/mcp-tools' catalog for the whole page load --
  // the tool catalog doesn't change mid-session, so it's fetched at most once no matter how many
  // times renderToolSettingsInputs runs (every tab switch). mcpToolsPromise dedupes a call that
  // lands while an earlier fetch is still in flight.
  let mcpToolsCache = null;
  let mcpToolsPromise = null;
  function loadMCPTools() {
    if (mcpToolsCache !== null) return Promise.resolve(mcpToolsCache);
    // Guards the very first renderActiveTab() at script load (before any sign-in/fetch mock is
    // in place in a few test fixtures) -- a real page always has fetch; this only short-circuits
    // to "no tools yet" rather than throwing, same spirit as loadChatOptions' own try/catch.
    if (typeof fetch !== 'function') return Promise.resolve([]);
    if (!mcpToolsPromise) {
      mcpToolsPromise = fetch('/chat/mcp-tools', { cache: 'no-store' })
        .then((resp) => (resp.ok ? resp.json() : []))
        .catch(() => [])
        .then((tools) => {
          mcpToolsCache = Array.isArray(tools) ? tools : [];
          mcpToolsPromise = null;
          return mcpToolsCache;
        });
    }
    return mcpToolsPromise;
  }

  // buildToolSettingRow renders one GET /chat/mcp-tools entry as a label plus an Enabled
  // checkbox, and (only when network_relevant) a Network access checkbox right after it --
  // omitted entirely otherwise, not just disabled, since it's not meaningful for a non-stdio tool.
  function buildToolSettingRow(tab, tool) {
    const key = toolSettingKey(tool.server_id, tool.tool_name);
    const current = toolSettingValue(tab, key);

    const row = document.createElement('div');
    row.className = 'chat-tool-setting-row';

    const label = document.createElement('span');
    label.className = 'chat-tool-setting-label';
    label.textContent = tool.server_name + ' / ' + tool.tool_name;
    row.appendChild(label);

    const enabledLabel = document.createElement('label');
    const enabledInput = document.createElement('input');
    enabledInput.type = 'checkbox';
    enabledInput.checked = current.enabled;
    enabledInput.addEventListener('change', () => setToolSetting(tab, key, 'enabled', enabledInput.checked));
    enabledLabel.appendChild(enabledInput);
    enabledLabel.appendChild(document.createTextNode('Enabled'));
    row.appendChild(enabledLabel);

    if (tool.network_relevant) {
      const networkLabel = document.createElement('label');
      const networkInput = document.createElement('input');
      networkInput.type = 'checkbox';
      networkInput.checked = current.networkEnabled;
      networkInput.addEventListener('change', () => setToolSetting(tab, key, 'network_enabled', networkInput.checked));
      networkLabel.appendChild(networkInput);
      networkLabel.appendChild(document.createTextNode('Network access'));
      row.appendChild(networkLabel);
    }

    return row;
  }

  // renderToolSettingsRows rebuilds #chat-tool-settings from the (cached) tool catalog, reflecting
  // the currently active tab's own toolSettings -- called once the catalog has loaded.
  function renderToolSettingsRows(tools) {
    const tab = activeTab();
    if (!tab) return;
    clear(chatToolSettings);
    if (tools.length === 0) {
      const empty = document.createElement('span');
      empty.className = 'chat-tool-settings-empty';
      empty.textContent = 'No MCP tools are available to this chat.';
      chatToolSettings.appendChild(empty);
      renderToolSettingsRowsEditorStyle(tools);
      return;
    }
    for (const tool of tools) chatToolSettings.appendChild(buildToolSettingRow(tab, tool));
    renderToolSettingsRowsEditorStyle(tools);
  }

  // renderToolSettingsRowsEditorStyle is the Carrier (Theme-2) mirror of renderToolSettingsRows()
  // above -- reuses buildToolSettingRow a second time (a DOM node can't be shared between two
  // parents). Additive only -- called right alongside renderToolSettingsRows(), from both of its
  // own branches (empty catalog / real rows).
  function renderToolSettingsRowsEditorStyle(tools) {
    const tab = activeTab();
    if (!tab) return;
    clear(carrierToolSettings);
    if (tools.length === 0) {
      const empty = document.createElement('span');
      empty.className = 'chat-tool-settings-empty';
      empty.textContent = 'No MCP tools are available to this chat.';
      carrierToolSettings.appendChild(empty);
      return;
    }
    for (const tool of tools) carrierToolSettings.appendChild(buildToolSettingRow(tab, tool));
  }

  // renderToolSettingsInputs is called at the same point renderThinkingControl/
  // renderSamplingInputs are (tab switch/activation) -- it fetches the tool catalog at most once
  // per page load (see loadMCPTools) and (re)renders every row against whichever tab is active
  // once that fetch resolves, so a tab switch that lands while the first fetch is still in
  // flight still ends up showing the right tab's own settings. Gated on signedIn, same as
  // GET /chat/mcp-tools' own auth requirement (requireAuthAPI) -- a signed-out visitor would
  // only get a 401, so there is nothing to render yet and no point making the call.
  function renderToolSettingsInputs() {
    if (!signedIn || !activeTab()) return;
    void loadMCPTools().then((tools) => renderToolSettingsRows(tools));
  }

  // applyChatOptions reflects chatModelOptions in the UI and reconciles every tab with it: a
  // model without the thinking switch drops each tab's explicit choice, and a max_tokens above the
  // model's ceiling is clamped down (pinned tabs are resynced so the stored copy follows).
  // normalizeTabForChatOptions drops a tab's thinking choice if the active model no longer
  // supports it, and clamps its max_tokens override to the model's new ceiling -- extracted out
  // of applyChatOptions to keep that function's own cognitive complexity down. Returns true when
  // the tab actually changed (so the caller knows to resync it).
  function normalizeTabForChatOptions(tab, o) {
    let changed = false;
    if (!o.thinking.supported && tab.thinking !== null) {
      tab.thinking = null;
      changed = true;
    }
    if (o.sampling.ceiling !== null && tab.sampling.max_tokens > o.sampling.ceiling) {
      tab.sampling = { ...tab.sampling, max_tokens: o.sampling.ceiling };
      if (tab.id === activeTabId) chatSamplingInputs.max_tokens.value = String(o.sampling.ceiling);
      changed = true;
    }
    return changed;
  }

  function applyChatOptions() {
    const o = chatModelOptions;
    chatThinkingGroup.hidden = !o?.thinking.supported;
    chatSamplingPanel.hidden = !o;
    if (o) {
      for (const tab of tabs) {
        if (normalizeTabForChatOptions(tab, o)) scheduleSettingsSync(tab);
      }
    }
    for (const key of SAMPLING_KEYS) {
      const def = o?.sampling[key];
      chatSamplingInputs[key].placeholder = typeof def === 'number' ? String(def) : 'model default';
    }
    const ceiling = o?.sampling.ceiling;
    chatMaxTokensHint.textContent = '1 or more (whole number). Longest answer the model may write' +
      (typeof ceiling === 'number' ? '; at most ' + ceiling + ' for this model.' : '.');
    renderThinkingControl();
  }

  // validateSamplingInputs reads the four inputs: empty means "follow the model", anything else
  // must pass samplingFieldError. Returns {sampling, error} -- the first error wins and blocks Send.
  function validateSamplingInputs() {
    const sampling = {};
    for (const key of SAMPLING_KEYS) {
      const raw = chatSamplingInputs[key].value.trim();
      if (raw === '') continue;
      const value = Number(raw);
      const error = samplingFieldError(key, value, true);
      if (error) return { sampling: {}, error };
      sampling[key] = value;
    }
    return { sampling, error: '' };
  }

  function onSamplingInput() {
    const tab = activeTab();
    const result = validateSamplingInputs();
    chatSamplingError.textContent = result.error;
    if (result.error) return;
    tab.sampling = result.sampling;
    scheduleSettingsSync(tab);
  }

  for (const key of SAMPLING_KEYS) chatSamplingInputs[key].addEventListener('input', onSamplingInput);
  chatSamplingReset.addEventListener('click', () => {
    const tab = activeTab();
    tab.sampling = {};
    renderSamplingInputs();
    scheduleSettingsSync(tab);
  });
  chatThinking.addEventListener('change', () => {
    const tab = activeTab();
    tab.thinking = chatThinking.checked;
    scheduleSettingsSync(tab);
  });
  // Carrier (Theme-2) forwarding wiring below -- each carrier input forwards its value/event into
  // the real Theme-1 control and dispatches its native event, so the one real handler above
  // (scheduleSettingsSync/tab mutation) runs exactly once, never duplicated.
  for (const key of SAMPLING_KEYS) {
    carrierSamplingInputs[key].addEventListener('input', () => {
      chatSamplingInputs[key].value = carrierSamplingInputs[key].value;
      chatSamplingInputs[key].dispatchEvent(new window.Event('input'));
    });
  }
  carrierSamplingReset.addEventListener('click', () => chatSamplingReset.click());
  carrierChatThinking.addEventListener('change', () => {
    chatThinking.checked = carrierChatThinking.checked;
    chatThinking.dispatchEvent(new window.Event('change'));
  });
  carrierAgentSelect.addEventListener('change', () => {
    chatAgentSelect.value = carrierAgentSelect.value;
    chatAgentSelect.dispatchEvent(new window.Event('change'));
  });
  // buildChatRequestBody is the POST /chat body for tab's current state. thinking goes out only
  // as an explicit choice for a model that has the switch; sampling only with the keys set.
  function buildChatRequestBody(tab, requestId) {
    const body = {
      messages: toWireHistory(tab.history), agent_id: tab.agentId || '',
      // chat_id, only for a pinned tab -- scopes this turn's file-access token to this chat, so the
      // file-operations MCP server only sees this chat's files, and tells the server which saved
      // chat to keep up to date while the turn runs.
      chat_id: tab.persisted ? (tab.chatId || '') : '',
    };
    if (requestId) body.request_id = requestId;
    if (tab.thinking !== null && chatModelOptions?.thinking.supported) body.thinking = tab.thinking;
    if (hasSampling(tab.sampling)) body.sampling = { ...tab.sampling };
    return body;
  }

  // --- Chat turns as server-side jobs ---------------------------------------------------------
  // POST /chat only validates and starts a job (202 {job_id}); the answer is fetched by polling
  // GET /chat/jobs/{id}. The turn itself runs server-side regardless of this page, so a phone that
  // drops the connection, locks its screen or reloads loses nothing: polling resumes and renders
  // the answer. Jobs live in the cmd/search process's memory (lost on a restart -> 404).
  //
  // Per tab: tab.job = {id, startedAt, base, phase, failures, firstFailureAt, wake, ticker,
  // stopped}. phase: 'posting' (POST in flight / retrying) -> 'polling' -> job cleared (finished,
  // stopped, or given up -- a given-up job stays in localStorage so a reload or `online` resumes).
  // base is tab.history.length once the user's message is in: the answer belongs at that index.
  // Tunables live in one mutable object so tests can zero the delays.
  const chatJobConfig = {
    firstPollMs: 500, pollMs: 1500, backoffMaxMs: 15000, giveUpAfterMs: 120000,
    postRetries: 3, postRetryBaseMs: 1000, postTimeoutMs: 20000, preSendResyncMs: 5000,
    elapsedTickMs: 1000, settingsSyncMs: 600,
    // A stored job older than this is dropped unseen: the server keeps a job for at most
    // chatJobMaxRuntime (10 min) + chatJobTTL (30 min) after it started.
    storedJobMaxAgeMs: 45 * 60 * 1000,
  };
  const CHAT_JOBS_STORAGE_KEY = 'se-chat-jobs';
  const CHAT_JOB_SNAPSHOT_MAX_CHARS = 200000;
  const SIGN_IN_MESSAGE = 'Your session has expired. Sign in again to continue.';
  const JOB_LOST_MESSAGE = 'The server no longer has this request (it may have restarted). ' +
    'If this chat is pinned your message is saved; resend it if no answer appears after a reload.';
  const GAVE_UP_MESSAGE = 'Lost contact with the server. Your answer may still arrive: reload this page to check.';

  function readStoredChatJobs() {
    try {
      const parsed = JSON.parse(window.localStorage.getItem(CHAT_JOBS_STORAGE_KEY) || '{}');
      return parsed && typeof parsed === 'object' && !Array.isArray(parsed) ? parsed : {};
    } catch {
      return {};
    }
  }

  function writeStoredChatJobs(map) {
    try {
      if (Object.keys(map).length === 0) {
        window.localStorage.removeItem(CHAT_JOBS_STORAGE_KEY);
      } else {
        window.localStorage.setItem(CHAT_JOBS_STORAGE_KEY, JSON.stringify(map));
      }
    } catch (err) {
      // Best-effort -- a reload just won't resume the job in that case.
    }
  }

  // rememberChatJob records a running job so a reload can resume it. An unpinned tab has no
  // server-side copy of its history, so (size permitting) a snapshot is kept to rebuild the tab.
  function rememberChatJob(tab, job) {
    const entry = { chatId: tab.persisted ? tab.chatId : null, title: tab.title, startedAt: job.startedAt, base: job.base };
    if (!entry.chatId) {
      const snapshot = toWireHistory(tab.history);
      if (JSON.stringify(snapshot).length <= CHAT_JOB_SNAPSHOT_MAX_CHARS) entry.snapshot = snapshot;
    }
    const map = readStoredChatJobs();
    map[job.id] = entry;
    writeStoredChatJobs(map);
  }

  function forgetChatJob(id) {
    const map = readStoredChatJobs();
    if (!(id in map)) return;
    delete map[id];
    writeStoredChatJobs(map);
  }

  // newRequestId mints the idempotency key sent as request_id: reused across POST retries so a
  // request that reached the server but whose answer was lost never starts a second turn.
  function newRequestId() {
    if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') return crypto.randomUUID();
    if (typeof crypto !== 'undefined' && typeof crypto.getRandomValues === 'function') {
      const bytes = crypto.getRandomValues(new Uint8Array(16));
      return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
    }
    // No Web Crypto at all: the key only has to be unique per request from this page, not secret.
    requestIdCounter += 1;
    return 'r' + Date.now().toString(36) + '-' + requestIdCounter.toString(36);
  }
  let requestIdCounter = 0;

  function newChatJob(fields) {
    return {
      id: null, phase: 'posting', startedAt: Date.now(), base: 0,
      failures: 0, firstFailureAt: 0, wake: null, ticker: null, stopped: false,
      partial: null, liveEl: null,
      ...fields,
    };
  }

  // chatJobSleep waits ms, or less: job.wake() (a page that became visible again, a network that
  // came back) ends the wait early so the next request goes out immediately.
  function chatJobSleep(job, ms) {
    return new Promise((resolve) => {
      const timer = setTimeout(done, ms);
      function done() {
        clearTimeout(timer);
        job.wake = null;
        resolve();
      }
      job.wake = done;
    });
  }

  function formatElapsed(ms) {
    const total = Math.max(0, Math.floor(ms / 1000));
    return total < 60 ? total + 's' : Math.floor(total / 60) + 'm ' + (total % 60) + 's';
  }

  function jobStatusText(job) {
    if (job.failures > 0) return 'Connection lost, retrying…';
    return 'Thinking… ' + formatElapsed(Date.now() - job.startedAt);
  }

  // renderJobStatus shows tab's running-turn status -- only when it is the visible tab.
  function renderJobStatus(tab) {
    if (tab.id === activeTabId && tab.job) chatStatus.textContent = jobStatusText(tab.job);
    renderJobStatusEditorStyle(tab);
  }

  // renderJobStatusEditorStyle is the Carrier (Theme-2) mirror of renderJobStatus() above --
  // same activeTabId guard duplicated inside, so it's a no-op when tab isn't the visible one.
  // Additive only -- called right alongside renderJobStatus().
  function renderJobStatusEditorStyle(tab) {
    if (tab.id === activeTabId && tab.job) carrierChatStatus.textContent = jobStatusText(tab.job);
  }

  // buildApprovalPrompt builds the inline Approve/Deny control shown while a RequireApproval
  // tool call is blocked waiting on a human decision (see chatJobRunningBody.pending_approval,
  // runChatJob's OnApprovalNeeded closure). server_name/tool_name/description are the backend's
  // own human-readable rendering (buildApprovalDescription) -- this never reformats them itself.
  // Clicking either button disables both at once (no double-submit), POSTs
  // /chat/jobs/{id}/approve with {approved}, then wakes the poll loop so the turn's next state
  // (resumed, or its final answer) shows up immediately rather than waiting for the next
  // scheduled poll. A network/non-OK response re-enables both buttons with an inline error,
  // same recovery pattern as stopChatJob.
  function buildApprovalPrompt(job, pendingApproval) {
    const box = document.createElement('div');
    box.className = 'chat-approval-prompt';
    box.setAttribute('role', 'alert');

    const text = document.createElement('p');
    text.className = 'chat-approval-text';
    text.textContent = '"' + pendingApproval.server_name + '" wants to run ' + pendingApproval.description;
    box.appendChild(text);

    const statusEl = document.createElement('p');
    statusEl.className = 'chat-approval-status';
    box.appendChild(statusEl);

    const buttons = document.createElement('div');
    buttons.className = 'chat-approval-buttons';
    const approveBtn = document.createElement('button');
    approveBtn.type = 'button';
    approveBtn.textContent = 'Approve';
    const denyBtn = document.createElement('button');
    denyBtn.type = 'button';
    denyBtn.className = 'text-button';
    denyBtn.textContent = 'Deny';
    buttons.appendChild(approveBtn);
    buttons.appendChild(denyBtn);
    box.appendChild(buttons);

    async function resolve(approved) {
      approveBtn.disabled = true;
      denyBtn.disabled = true;
      statusEl.textContent = approved ? 'Approving…' : 'Denying…';
      try {
        const resp = await fetch('/chat/jobs/' + encodeURIComponent(job.id) + '/approve', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ approved }),
        });
        if (!resp.ok) {
          statusEl.textContent = 'Could not record decision: ' + (await resp.text()).trim();
          approveBtn.disabled = false;
          denyBtn.disabled = false;
          return;
        }
        // Optimistically drop it from job.partial so a render before the next poll lands
        // doesn't show a now-resolved prompt again.
        if (job.partial) job.partial.pending_approval = null;
        statusEl.textContent = approved ? 'Approved — resuming…' : 'Denied — resuming…';
        if (job.wake) job.wake();
      } catch {
        statusEl.textContent = 'Could not record decision: could not reach the server.';
        approveBtn.disabled = false;
        denyBtn.disabled = false;
      }
    }
    approveBtn.addEventListener('click', () => void resolve(true));
    denyBtn.addEventListener('click', () => void resolve(false));
    return box;
  }

  // renderLiveTurnProgress shows a still-running turn's tool results/thinking as they happen,
  // reusing the exact same rendering (buildThinkingBlock/buildToolResultBlocks) a finished message
  // uses -- only touches the DOM for the currently visible tab, same discipline as renderJobStatus.
  // Also renders the Approve/Deny control (buildApprovalPrompt) whenever job.partial carries a
  // pending_approval, even if there is no thinking/tool-result progress yet to show alongside it.
  // job.liveEl is created once (on the first call that has anything to show) and reused/cleared on
  // every later call, so repeated ~1.5s polls update the same element instead of piling up new
  // ones. Scrolls into view only on creation, not on every update, so the user's own scroll
  // position during a long turn isn't yanked on each poll.
  // liveProgressSignature is a cheap content fingerprint for one thinking/tool-result entry --
  // identical signature across two polls means "render this exactly as before", distinct from
  // "same round, different/grown content".
  function liveProgressSignature(kind, entry) {
    return kind === 'think'
      ? 'think\u0000' + entry.text
      : 'tool\u0000' + entry.tool_name + '\u0000' + entry.arguments + '\u0000' + entry.output + '\u0000' + entry.err;
  }

  // renderLiveTurnProgress appends/updates the live, in-progress assistant message for one
  // polling job. Unlike a finished turn (rendered once by renderChatMessage), this runs on every
  // ~1.5s poll while thinking/tool_results keep arriving, so it must reconcile against what's
  // already on screen rather than rebuild from scratch: recreating a <details> element a user
  // just unfolded moves focus off it (the DOM node is gone), and a focused element's removal
  // makes the browser fall back to the page's default scroll position -- which looked like "the
  // chat jumps to the top every time I unfold something" (a real reported bug). Thinking/
  // toolResults only ever grow during one turn, with earlier entries' position and content
  // unchanged (round is a stable key) -- so each entry already on screen whose signature
  // (liveProgressSignature) hasn't changed is left mounted untouched: same element, same open/
  // scroll/focus state, no DOM removal at all. Only an entry whose content actually changed (the
  // current round's thinking text, still streaming in) or a brand-new entry gets rebuilt -- and
  // even then its open/scroll state is migrated onto the replacement.
  function renderLiveTurnProgress(tab, job) {
    if (tab.id !== activeTabId) return;
    const partial = job.partial;
    const thinking = normalizeThinking(partial?.thinking);
    const toolResults = normalizeToolResults(partial?.tool_results);
    const pendingApproval = partial?.pending_approval || null;
    if (!partial || (thinking.length === 0 && toolResults.length === 0 && !pendingApproval)) return;
    const isNew = !job.liveEl;
    if (isNew) {
      job.liveEl = document.createElement('div');
      job.liveEl.className = 'chat-msg chat-msg-assistant chat-msg-live';
      chatMessages.appendChild(job.liveEl);
      job.liveProgressNodes = [];
    }
    const msg = job.liveEl;

    const items = thinking.map((t) => ({ kind: 'think', round: t.round, entry: t }));
    for (const tr of toolResults) items.push({ kind: 'tool', round: tr.round, entry: tr });
    items.sort((a, b) => a.round - b.round);

    const prevNodes = job.liveProgressNodes || [];
    const nodes = items.map((it, i) => {
      const sig = liveProgressSignature(it.kind, it.entry);
      const prev = prevNodes[i];
      if (prev?.sig === sig) return prev; // untouched: same node, same slot
      const node = {
        sig,
        el: it.kind === 'think' ? buildThinkingBlock(it.entry, thinking.length) : buildToolResultBlocks([it.entry])[0],
      };
      if (prev) {
        // Same slot, content changed (e.g. the current round's thinking text grew) -- migrate
        // whatever open/scroll state the replaced element had onto its replacement.
        if (prev.el.open) node.el.open = true;
        const prevNested = prev.el.querySelector('details');
        if (prevNested?.open) {
          const nested = node.el.querySelector('details');
          if (nested) nested.open = true;
        }
        const prevPre = prev.el.querySelector('pre');
        const newPre = node.el.querySelector('pre');
        if (prevPre && newPre) newPre.scrollTop = prevPre.scrollTop;
      }
      return node;
    });

    // Tail-diff against the DOM: find the first slot that differs, remove only the old nodes
    // from there on, then append the new ones -- every earlier, unchanged node is never touched.
    let firstDiff = 0;
    while (firstDiff < prevNodes.length && firstDiff < nodes.length && prevNodes[firstDiff] === nodes[firstDiff]) {
      firstDiff++;
    }
    for (let i = firstDiff; i < prevNodes.length; i++) prevNodes[i].el.remove();
    for (let i = firstDiff; i < nodes.length; i++) msg.appendChild(nodes[i].el);
    job.liveProgressNodes = nodes;

    if (job.liveApprovalEl) {
      job.liveApprovalEl.remove();
      job.liveApprovalEl = null;
    }
    if (pendingApproval) {
      job.liveApprovalEl = buildApprovalPrompt(job, pendingApproval);
      msg.appendChild(job.liveApprovalEl);
    }
    if (isNew) msg.scrollIntoView({ block: 'start' });
    renderLiveTurnProgressEditorStyle(tab, job);
  }

  // renderLiveTurnProgressEditorStyle is the Carrier (Theme-2) mirror of renderLiveTurnProgress()
  // above -- a deliberately simplified, full-rebuild-per-poll equivalent (not tail-diffed: that
  // diffing exists purely to preserve DOM focus/scroll state across polls in Theme 1, a
  // nice-to-have, not a correctness requirement). Reuses buildThinkingBlock/buildToolResultBlocks,
  // and calls buildApprovalPrompt a second time (a fresh, independently-wired approval box -- same
  // function, called twice, since a DOM node can't be shared between two parents). Additive only
  // -- called right alongside renderLiveTurnProgress().
  function renderLiveTurnProgressEditorStyle(tab, job) {
    if (tab.id !== activeTabId) return;
    const partial = job.partial;
    const thinking = normalizeThinking(partial?.thinking);
    const toolResults = normalizeToolResults(partial?.tool_results);
    const pendingApproval = partial?.pending_approval || null;
    if (!partial || (thinking.length === 0 && toolResults.length === 0 && !pendingApproval)) return;

    if (!job.carrierLiveRow) {
      job.carrierLiveRow = document.createElement('div');
      job.carrierLiveRow.className = 'carrier-buf-row live';
      const gutter = document.createElement('div');
      gutter.className = 'carrier-buf-gutter';
      job.carrierLiveRow.appendChild(gutter);
      const content = document.createElement('div');
      content.className = 'carrier-buf-content';
      job.carrierLiveRow.appendChild(content);
      carrierBuffer.appendChild(job.carrierLiveRow);
    }
    const content = job.carrierLiveRow.querySelector('.carrier-buf-content');
    const openStates = captureDetailsOpenStates(content);
    clear(content);

    const items = thinking.map((t) => ({ round: t.round, build: () => buildThinkingBlock(t, thinking.length) }));
    for (const tr of toolResults) items.push({ round: tr.round, build: () => buildToolResultBlocks([tr])[0] });
    items.sort((a, b) => a.round - b.round);
    for (const it of items) content.appendChild(it.build());
    restoreDetailsOpenStates(content, openStates);

    if (pendingApproval) content.appendChild(buildApprovalPrompt(job, pendingApproval));
  }

  // updateJobControls reflects the active tab's job in the compose row: Stop appears once the
  // server has accepted the turn, and Send is blocked until the turn ends.
  function updateJobControls() {
    const job = activeTab()?.job;
    chatStop.hidden = !(job?.id && job.phase === 'polling');
    updateChatAvailability();
    updateJobControlsEditorStyle();
  }

  // updateJobControlsEditorStyle is the Carrier (Theme-2) mirror of updateJobControls() above --
  // mirrors the same job-derived Stop visibility, and the Send/Input disabled state
  // updateChatAvailability() just computed onto chatSend/chatInput. Additive only -- called
  // right alongside updateJobControls().
  function updateJobControlsEditorStyle() {
    const job = activeTab()?.job;
    carrierChatStop.hidden = !(job?.id && job.phase === 'polling');
    carrierChatSend.disabled = chatSend.disabled;
    carrierChatInput.disabled = chatInput.disabled;
  }

  function startJobTicker(tab, job) {
    if (chatJobConfig.elapsedTickMs > 0) {
      job.ticker = setInterval(() => renderJobStatus(tab), chatJobConfig.elapsedTickMs);
    }
  }

  // endChatJob detaches job from tab: stops its ticker and any pending wait, optionally replacing
  // the status line (only touching the DOM when tab is the visible one).
  function endChatJob(tab, job, message) {
    if (job.liveEl) {
      job.liveEl.remove();
      job.liveEl = null;
    }
    // Carrier (Theme-2) mirror of the liveEl cleanup above -- additive only.
    if (job.carrierLiveRow) {
      job.carrierLiveRow.remove();
      job.carrierLiveRow = null;
    }
    if (job.ticker) clearInterval(job.ticker);
    job.ticker = null;
    job.stopped = true;
    if (job.wake) job.wake();
    if (tab.job === job) tab.job = null;
    if (tab.id === activeTabId) {
      if (message !== undefined) chatStatus.textContent = message;
      updateJobControls();
    }
  }

  // chatJobErrorMessage renders a finished-with-error job body: the gpu_mode_unavailable shapes
  // get the same friendly text POST /chat's own 503 does, anything else is shown verbatim.
  function chatJobErrorMessage(data) {
    const friendly = data.status_code === 503 ? gpuUnavailableMessage(JSON.stringify(data)) : null;
    return friendly || 'Chat failed: ' + String(data.error || 'unknown error').trim();
  }

  // finishChatJobDone adds a finished job's answer to its tab. base says where it belongs: at
  // history.length === base the answer is simply appended; at base+1 with the same assistant text
  // the server already saved it into this pinned chat (and the page reloaded since), so only the
  // UI-only fields are filled in; any other length means the history moved on, so it is left alone.
  // appendOrPatchFinishedHistory reconciles the server's final message with tab.history: a
  // normal turn appends it fresh (h.length === job.base); a turn whose live progress already
  // rendered the same answer (a race between the live-progress render and this finish) patches
  // that existing entry's extras instead of duplicating it. Extracted out of finishChatJobDone to
  // keep that function's own cognitive complexity down. Returns {appended, patched}.
  function appendOrPatchFinishedHistory(h, job, message) {
    if (h.length === job.base) {
      h.push(message);
      return { appended: true, patched: false };
    }
    if (!message.empty_answer && h.length === job.base + 1 && h[h.length - 1].role === 'assistant' && h[h.length - 1].content === message.content) {
      h[h.length - 1].context_trimmed = message.context_trimmed;
      h[h.length - 1].tool_results = message.tool_results;
      h[h.length - 1].thinking = message.thinking;
      return { appended: false, patched: true };
    }
    return { appended: false, patched: false };
  }

  function finishChatJobDone(tab, job, data) {
    // The live in-progress element (if any) is about to be superseded by the real final message.
    if (job.liveEl) {
      job.liveEl.remove();
      job.liveEl = null;
    }
    const content = typeof data.answer === 'string' ? data.answer : '';
    const message = {
      role: 'assistant', content: content,
      context_trimmed: data.context_trimmed, tool_results: normalizeToolResults(data.tool_results),
      thinking: normalizeThinking(data.thinking),
    };
    // An empty answer (the server flags it with empty_answer; a blank answer alone is treated the
    // same) is kept in the in-memory history as a display-only notice entry: it replays on tab
    // switches but toWireHistory/serializeTab never send or export it, and the server never
    // stored it.
    if (data.empty_answer === true || content.trim() === '') message.empty_answer = true;
    const { appended, patched } = appendOrPatchFinishedHistory(tab.history, job, message);
    tab.tokenUsage = data.token_usage;
    forgetChatJob(job.id);
    endChatJob(tab, job);
    if (appended || patched) void resyncPersistedChat(tab);
    if (tab.id === activeTabId) {
      if (appended) {
        renderChatMessage('assistant', message.content, message.context_trimmed, message.tool_results, message.thinking, message.empty_answer);
        // Carrier (Theme-2) mirror of the direct renderChatMessage() call above -- see the same
        // comment at sendChatMessage's own user-turn call site.
        renderChatBufferEditorStyle();
        renderTokenUsage(tab.tokenUsage);
      } else {
        renderActiveTab();
      }
      chatStatus.textContent = '';
    }
    void loadChatOptions();
  }

  // notePollFailure records one failed poll (network error, 5xx, unreadable body) and returns the
  // delay before the next try -- exponential with jitter, capped. A single failure never gives up;
  // only contact lost for more than giveUpAfterMs does, keeping the job in localStorage.
  function notePollFailure(tab, job) {
    const now = Date.now();
    job.failures++;
    if (job.failures === 1) job.firstFailureAt = now;
    if (now - job.firstFailureAt > chatJobConfig.giveUpAfterMs) {
      endChatJob(tab, job, GAVE_UP_MESSAGE);
      return null;
    }
    renderJobStatus(tab);
    const delay = chatJobConfig.pollMs * Math.pow(2, job.failures - 1) + Math.random() * chatJobConfig.pollMs * 0.25;
    return Math.min(delay, chatJobConfig.backoffMaxMs);
  }

  // pollChatJobOnce makes one GET /chat/jobs/{id}. Returns the delay until the next poll, or null
  // once the job is over (finished, failed, cancelled, lost) or this page stopped caring.
  async function pollChatJobOnce(tab, job) {
    let resp;
    try {
      resp = await fetch('/chat/jobs/' + encodeURIComponent(job.id), { cache: 'no-store' });
    } catch (err) {
      return job.stopped ? null : notePollFailure(tab, job);
    }
    if (job.stopped || tab.job !== job) return null;
    if (resp.status === 401) {
      endChatJob(tab, job, SIGN_IN_MESSAGE);
      return null;
    }
    if (resp.status === 404) {
      forgetChatJob(job.id);
      endChatJob(tab, job, JOB_LOST_MESSAGE);
      return null;
    }
    let data = null;
    if (resp.ok) {
      try {
        data = await resp.json();
      } catch (err) {
        data = null;
      }
    }
    if (job.stopped || tab.job !== job) return null;
    if (!data || !['running', 'done', 'error', 'cancelled'].includes(data.status)) return notePollFailure(tab, job);
    job.failures = 0;
    job.firstFailureAt = 0;
    if (data.status === 'running') return applyRunningChatJobPoll(tab, job, data);
    if (data.status === 'done') {
      finishChatJobDone(tab, job, data);
      return null;
    }
    forgetChatJob(job.id);
    endChatJob(tab, job, data.status === 'error' ? chatJobErrorMessage(data) : 'Stopped.');
    return null;
  }

  // applyRunningChatJobPoll handles a poll's "running" status: renders the job status line and
  // this round's live progress snapshot. Extracted out of pollChatJobOnce to keep that function's
  // own cognitive complexity down. Always returns the next poll delay.
  function applyRunningChatJobPoll(tab, job, data) {
    renderJobStatus(tab);
    job.partial = { tool_results: data.tool_results, thinking: data.thinking };
    // Only set when the backend actually has one pending (see
    // chatJobRunningBody.pending_approval) -- keeps job.partial's shape identical to before
    // this field existed whenever there is nothing to approve.
    if (data.pending_approval) job.partial.pending_approval = data.pending_approval;
    renderLiveTurnProgress(tab, job);
    return chatJobConfig.pollMs;
  }

  // pollChatJob polls tab.job until it ends -- one sequential loop per job, so a slow response
  // never overlaps the next poll. It resolves when the job is over.
  async function pollChatJob(tab) {
    const job = tab.job;
    if (!job?.id) return;
    job.phase = 'polling';
    updateJobControls();
    let delay = chatJobConfig.firstPollMs;
    while (tab.job === job && !job.stopped) {
      await chatJobSleep(job, delay);
      if (tab.job !== job || job.stopped) return;
      delay = await pollChatJobOnce(tab, job);
      if (delay === null) return;
    }
  }

  // stopChatJob cancels tab's running turn (DELETE /chat/jobs/{id}). The user's message stays. A
  // job that had already finished answers with its own status instead of "cancelled" -- then the
  // poll loop is woken to fetch the real result.
  async function stopChatJob(tab) {
    const job = tab?.job;
    if (!job?.id || job.phase !== 'polling') return;
    let status = '';
    try {
      const resp = await fetch('/chat/jobs/' + encodeURIComponent(job.id), { method: 'DELETE' });
      if (!resp.ok) {
        const text = await resp.text();
        if (tab.id === activeTabId) chatStatus.textContent = 'Could not stop: ' + text.trim();
        return;
      }
      status = (await resp.json()).status;
    } catch {
      if (tab.id === activeTabId) chatStatus.textContent = 'Could not stop: could not reach the server.';
      return;
    }
    if (status !== 'cancelled') {
      if (job.wake) job.wake();
      return;
    }
    forgetChatJob(job.id);
    endChatJob(tab, job, 'Stopped.');
  }

  // resyncBeforeSend pushes a pinned tab (user message included) to its saved copy BEFORE the
  // turn starts, as belt and braces next to the server's own save at job start. Bounded, so a
  // hung request cannot hold the turn back.
  async function resyncBeforeSend(tab) {
    const controller = typeof AbortController === 'function' ? new AbortController() : null;
    const timer = controller ? setTimeout(() => controller.abort(), chatJobConfig.preSendResyncMs) : null;
    try {
      await resyncPersistedChat(tab, controller ? { signal: controller.signal } : undefined);
    } finally {
      clearTimeout(timer);
    }
  }

  // postChatOnce makes one POST /chat. 202/409 answer JSON bodies; any other status is returned
  // with its text. Throws on a network error, a timeout or an unreadable body -- the caller retries
  // with the same request_id, which the server de-duplicates.
  async function postChatOnce(payload) {
    const controller = typeof AbortController === 'function' ? new AbortController() : null;
    const timer = controller ? setTimeout(() => controller.abort(), chatJobConfig.postTimeoutMs) : null;
    try {
      const resp = await fetch('/chat', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: payload,
        signal: controller ? controller.signal : undefined,
      });
      if (resp.ok || resp.status === 409) return { status: resp.status, ok: resp.ok, data: await resp.json() };
      return { status: resp.status, ok: false, text: await resp.text() };
    } finally {
      clearTimeout(timer);
    }
  }

  // handleChatPostNetworkFailure reacts to one postChatOnce() network/timeout error: gives up
  // (ending the job) once retries are exhausted or the job was stopped/replaced meanwhile, else
  // backs off and reports that the caller should retry. Extracted out of postChatTurn to keep that
  // function's own cognitive complexity down.
  async function handleChatPostNetworkFailure(tab, job, err, attempt) {
    if (job.stopped || tab.job !== job) return 'stop';
    if (attempt >= chatJobConfig.postRetries) {
      // Nothing was created, or the retries could not tell -- a network-level failure has no
      // server text, so a generic message is all there is; log the real error for debugging.
      console.error('chat request failed:', err);
      endChatJob(tab, job, 'Chat failed: could not reach the server.');
      return 'stop';
    }
    job.failures++;
    renderJobStatus(tab);
    await chatJobSleep(job, Math.min(chatJobConfig.postRetryBaseMs * Math.pow(2, attempt), chatJobConfig.backoffMaxMs));
    if (job.stopped || tab.job !== job) return 'stop';
    return 'retry';
  }

  // handleChatBusyResult reacts to a 409 chat_busy response: this chat already has a running turn
  // (another tab/device, or one resumed after a reload), so this attempt was not accepted -- its
  // message goes back to the input and the page just waits for the turn that is running. Extracted
  // out of postChatTurn to keep that function's own cognitive complexity down.
  function handleChatBusyResult(tab, job, content, result) {
    const h = tab.history;
    if (h.length === job.base && h[h.length - 1]?.role === 'user' && h[h.length - 1].content === content) {
      h.pop();
      job.base = h.length;
      if (tab.id === activeTabId) {
        renderActiveTab();
        if (!chatInput.value) chatInput.value = content;
      }
    }
    return result.data.job_id;
  }

  // postChatTurn POSTs the turn, retrying network failures (same request_id) with backoff. Returns
  // the accepted job id, or null after having reported why there is none.
  async function postChatTurn(tab, job, body, content) {
    const payload = JSON.stringify(body);
    for (let attempt = 0; ; attempt++) {
      let result;
      try {
        result = await postChatOnce(payload);
      } catch (err) {
        if ((await handleChatPostNetworkFailure(tab, job, err, attempt)) === 'stop') return null;
        continue;
      }
      job.failures = 0;
      if (result.status === 401) {
        endChatJob(tab, job, SIGN_IN_MESSAGE);
        return null;
      }
      if (result.status === 409 && result.data?.error === 'chat_busy' && typeof result.data.job_id === 'string') {
        return handleChatBusyResult(tab, job, content, result);
      }
      if (!result.ok) {
        endChatJob(tab, job, chatFailureMessage(result.status, result.text));
        return null;
      }
      if (typeof result.data?.job_id !== 'string' || !result.data.job_id) {
        endChatJob(tab, job, 'Chat failed: unexpected response from the server.');
        return null;
      }
      return result.data.job_id;
    }
  }

  // sendChatMessage appends the user's turn, renders it, then starts it server-side with the full
  // history and polls until it finishes (the returned promise resolves when the turn is over).
  // tab is captured once up front, so a late reply updates the RIGHT tab's history, but
  // only touches the visible DOM if that tab is still on screen -- a slow background answer can
  // never clobber whatever's currently shown.
  async function sendChatMessage(content) {
    const tab = activeTab();
    if (tab.job) return;
    tab.history.push({ role: 'user', content });
    if (tab.history.length === 1) tab.title = deriveTabTitle(content);
    renderChatMessage('user', content);
    // Carrier (Theme-2) mirror of the direct renderChatMessage() call above -- a full rebuild of
    // #carrier-buffer from tab.history (same renderChatBufferEditorStyle() renderActiveTab()
    // itself uses), so the new user turn shows up there too without waiting for a tab switch.
    renderChatBufferEditorStyle();
    renderTabs();
    const job = newChatJob({ base: tab.history.length });
    tab.job = job;
    startJobTicker(tab, job);
    renderJobStatus(tab);
    updateJobControls();
    if (tab.persisted && tab.chatId) await resyncBeforeSend(tab);
    if (job.stopped || tab.job !== job) return;
    const jobID = await postChatTurn(tab, job, buildChatRequestBody(tab, newRequestId()), content);
    if (!jobID || job.stopped || tab.job !== job) return;
    job.id = jobID;
    job.phase = 'polling';
    rememberChatJob(tab, job);
    await pollChatJob(tab);
  }

  // attachChatJob starts polling an already-running job (found after a reload) for tab.
  function attachChatJob(tab, id, startedAt, base) {
    const job = newChatJob({ id, startedAt, base, phase: 'polling' });
    tab.job = job;
    startJobTicker(tab, job);
    renderJobStatus(tab);
    return pollChatJob(tab);
  }

  // resumeChatJobs re-attaches to turns still running (or finished) server-side after a page
  // reload or a given-up poll: first the server's own list of this user's running jobs, matched to
  // pinned tabs by chat_id; then whatever localStorage remembers that is not covered -- a pinned
  // tab's job by id, an unpinned tab's job by rebuilding a "(recovered)" tab from the stored
  // snapshot. Entries the server no longer lists, or older than the server keeps jobs, are dropped.
  // Resolves when every resumed job is over.
  // attachServerRunningJob attaches a still-running server job to the pinned tab it belongs
  // to (matched by chat_id), if that tab isn't already tracking a job and this job isn't already
  // attached -- extracted out of resumeChatJobs to keep that function's own cognitive complexity
  // down. Returns the poll promise, or undefined if there was nothing to attach.
  function attachServerRunningJob(j, attached) {
    if (j?.status !== 'running' || !j.chat_id || attached.has(j.job_id)) return undefined;
    const tab = tabs.find((t) => t.persisted && t.chatId === j.chat_id && !t.job);
    if (!tab) return undefined;
    attached.add(j.job_id);
    const started = Date.parse(j.started_at);
    return attachChatJob(tab, j.job_id, Number.isNaN(started) ? Date.now() : started, tab.history.length);
  }

  // attachStoredChatJob attaches one localStorage-remembered job not already covered by
  // attachServerRunningJob: to its pinned tab by chat_id, or by rebuilding a "(recovered)" tab
  // from the stored snapshot for an unpinned one. Drops (forgetChatJob) anything stale, server-
  // unconfirmed, or with no usable snapshot. Extracted out of resumeChatJobs. Returns the poll
  // promise, or undefined if there was nothing to attach.
  function attachStoredChatJob(id, entry, attached, serverJobs) {
    if (attached.has(id)) return undefined;
    const fresh = entry && typeof entry === 'object' && Date.now() - entry.startedAt <= chatJobConfig.storedJobMaxAgeMs;
    if (!fresh || (serverJobs && !serverJobs.some((j) => j?.job_id === id))) {
      forgetChatJob(id);
      return undefined;
    }
    let tab = entry.chatId ? tabs.find((t) => t.persisted && t.chatId === entry.chatId) : null;
    if (tab?.job) return undefined;
    if (!tab) {
      const snapshot = Array.isArray(entry.snapshot) ? entry.snapshot.filter((m) => m && (m.role === 'user' || m.role === 'assistant') && typeof m.content === 'string') : [];
      if (entry.chatId || snapshot.length === 0) {
        forgetChatJob(id);
        return undefined;
      }
      tab = makeTab({
        title: (typeof entry.title === 'string' && entry.title ? entry.title : 'Chat') + ' (recovered)',
        history: snapshot.map((m) => ({ role: m.role, content: m.content, context_trimmed: false, tool_results: [], thinking: [] })),
      });
      tabs.push(tab);
      renderTabs();
    }
    attached.add(id);
    return attachChatJob(tab, id, entry.startedAt, Number.isInteger(entry.base) ? entry.base : tab.history.length);
  }

  let resumingChatJobs = false;
  async function resumeChatJobs() {
    if (resumingChatJobs) return;
    resumingChatJobs = true;
    const polls = [];
    try {
      let serverJobs = null;
      try {
        const resp = await fetch('/chat/jobs', { cache: 'no-store' });
        if (resp.ok) {
          const list = await resp.json();
          if (Array.isArray(list)) serverJobs = list;
        }
      } catch {
        // Deliberately swallowed: serverJobs is already null, and the loop below treats that the
        // same as an empty list (serverJobs || []) -- a failed /chat/jobs fetch here just means
        // this resume pass re-attaches nothing this time, not a hard failure worth surfacing.
        serverJobs = null;
      }
      const attached = new Set(tabs.filter((t) => t.job?.id).map((t) => t.job.id));
      for (const j of serverJobs || []) {
        const poll = attachServerRunningJob(j, attached);
        if (poll !== undefined) polls.push(poll);
      }
      for (const [id, entry] of Object.entries(readStoredChatJobs())) {
        const poll = attachStoredChatJob(id, entry, attached, serverJobs);
        if (poll !== undefined) polls.push(poll);
      }
    } finally {
      resumingChatJobs = false;
    }
    await Promise.all(polls);
  }

  // wakeChatJobs makes every waiting poll go out now (phone timers freeze in the background and
  // the network may just have come back), and re-attaches jobs a poll gave up on.
  function wakeChatJobs() {
    for (const tab of tabs) {
      if (tab.job?.wake) tab.job.wake();
    }
    const live = new Set(tabs.filter((t) => t.job?.id).map((t) => t.job.id));
    if (signedIn && Object.keys(readStoredChatJobs()).some((id) => !live.has(id))) void resumeChatJobs();
  }

  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'visible') wakeChatJobs();
  });
  window.addEventListener('online', wakeChatJobs);
  chatStop.addEventListener('click', () => { void stopChatJob(activeTab()); });
  // Carrier (Theme-2) mirror -- forwards into the real Stop button's own click handler.
  carrierChatStop.addEventListener('click', () => chatStop.click());

  // --- GPU mode (Vision) --------------------------------------------------
  // visionEnabled is set once loadVisionMode()'s first GET /vision/api/mode
  // call actually returns 200 -- never assumed true, since most deployments
  // never turn this feature on at all (domain.GPUModeSettings.Enabled
  // defaults false). A 401 (anonymous -- loadVisionMode is only ever called
  // once loadSession confirms a signed-in role) or 404 (disabled) both leave
  // it false and the Vision mode-switch option stays hidden. visionStatus
  // mirrors the server's own GPUModeStatus wire shape (mode/target/
  // in_progress/detail). visionPollTimer re-fetches every 2s while a switch
  // is in progress, mirroring admin.js's own pollWhileInProgress -- kept as
  // a local copy rather than imported, since index.js is a separate bundle.
  let visionEnabled = false;
  let visionStatus = null;
  let visionPollTimer = null;

  function visionModePollWhileInProgress(inProgress, pollTimer, reload) {
    if (inProgress) {
      return pollTimer || setTimeout(reload, 2000);
    }
    if (pollTimer) clearTimeout(pollTimer);
    return null;
  }

  // updateChatAvailability disables sending a new chat message while the
  // shared GPU isn't in chat mode (switching or parked in Vision) --
  // handleChat itself still enforces this server-side (503
  // gpu_mode_unavailable) regardless; this is purely so a signed-in user
  // sees why before wasting a submit.
  function updateChatAvailability() {
    const blocked = visionEnabled && visionStatus && visionStatus.mode !== 'chat';
    chatSend.disabled = !!blocked || !!activeTab()?.job;
    chatInput.disabled = !!blocked;
    if (blocked) {
      chatStatus.textContent = visionStatus.in_progress
        ? 'Chat is temporarily unavailable while the GPU switches modes.'
        : 'Chat is unavailable while the GPU is in ' + visionStatus.mode + ' mode.';
    } else if (chatStatus.textContent.startsWith('Chat is')) {
      chatStatus.textContent = '';
    }
  }

  // renderVisionStatus applies the last-fetched visionStatus everywhere it's
  // reflected: the vision panel's own status line and chat's own
  // availability. Safe to call before anything has loaded (visionStatus
  // still null).
  function renderVisionStatus() {
    updateChatAvailability();
    if (!visionStatus) return;
    const inProgress = !!visionStatus.in_progress;
    visionStatusEl.classList.toggle('vision-pending', inProgress);
    if (inProgress) {
      const verb = visionStatus.target === 'vision' ? 'Preparing the GPU' : 'Restoring the chat model';
      const hint = visionStatus.target === 'vision' ? 'usually takes about a minute' : 'can take a few minutes';
      visionStatusEl.textContent = verb + ' — this ' + hint + (visionStatus.detail ? ' (' + visionStatus.detail + ')' : '…');
    } else if (visionStatus.mode === 'vision') {
      visionStatusEl.textContent = 'Vision mode is active.';
    } else if (visionStatus.mode === 'unknown') {
      visionStatusEl.textContent = 'GPU mode is unknown — select Vision or Chat to set it explicitly.';
    } else {
      visionStatusEl.textContent = '';
    }
    updateVisionGenerateAvailability();
  }

  // updateVisionGenerateAvailability keeps the Generate button's own
  // enabled/title state in sync with the live GPU mode -- generation is
  // only meaningful while the shared GPU is actually in Vision mode and
  // not itself mid-switch.
  function updateVisionGenerateAvailability() {
    const canGenerate = visionEnabled && visionStatus?.mode === 'vision' && !visionStatus.in_progress;
    visionGenerateBtn.disabled = !canGenerate;
    visionGenerateBtn.title = canGenerate ? '' : 'Switch to Vision mode first';
  }

  // visionGenerateJobID/visionGeneratePollTimer track the one generation
  // job this tab is currently watching -- a new submission replaces
  // whichever job was being polled before. visionGenerateJobID is also
  // mirrored into localStorage (VISION_JOB_STORAGE_KEY) so a page reload
  // while a job is still pending can resume watching it instead of
  // silently losing track -- see resumeVisionGenerateJob below. A job
  // that can genuinely never resolve (e.g. ComfyUI has restarted since
  // it was submitted, which happens on every chat<->vision mode switch)
  // is cmd/gpu-control's own responsibility to report as "failed" rather
  // than "pending" forever (see its GenerateResult doc comment) -- this
  // file trusts that and just polls until a terminal status comes back,
  // with no local staleness guess of its own.
  const VISION_JOB_STORAGE_KEY = 'se-vision-job-id';
  let visionGenerateJobID = null;
  let visionGeneratePollTimer = null;

  function storeVisionGenerateJobID(jobID) {
    try {
      if (jobID) {
        window.localStorage.setItem(VISION_JOB_STORAGE_KEY, jobID);
      } else {
        window.localStorage.removeItem(VISION_JOB_STORAGE_KEY);
      }
    } catch (err) {
      // Best-effort -- a reload just won't resume the job in that case.
    }
  }

  // buildVisionProgressBar draws the same monochrome track/fill pair as
  // admin_search_index.js's own buildProgressBar -- this file doesn't share
  // admin.js's bundle, so it keeps its own small copy rather than reaching
  // across that boundary.
  function buildVisionProgressBar(pct) {
    const bar = document.createElement('div');
    bar.className = 'progress-bar';
    bar.setAttribute('role', 'progressbar');
    bar.setAttribute('aria-valuemin', '0');
    bar.setAttribute('aria-valuemax', '100');
    bar.setAttribute('aria-valuenow', String(pct));
    const fill = document.createElement('div');
    fill.className = 'progress-bar-fill';
    fill.style.width = pct + '%';
    bar.appendChild(fill);
    return bar;
  }

  // renderVisionResultProgress shows a live sampling-progress bar from the
  // {value, max} object GET /vision/api/result's own "progress" field
  // carries while a job is pending and ComfyUI has reported at least one
  // step -- absent otherwise (job not yet sampling, finished, or
  // cmd/gpu-control's own websocket link to ComfyUI is down). A malformed
  // or missing object is never treated as an error: the caller simply
  // leaves whatever was last shown rather than clearing it on every poll,
  // so two 3s-apart polls that both happen to lack progress don't flicker
  // the bar away and back.
  function renderVisionResultProgress(progress) {
    if (!progress || typeof progress !== 'object' || !Number.isFinite(progress.max) || progress.max <= 0) return;
    const pct = Math.max(0, Math.min(100, Math.round((100 * progress.value) / progress.max)));
    while (visionResultProgressEl.firstChild) visionResultProgressEl.firstChild.remove();
    visionResultProgressEl.appendChild(buildVisionProgressBar(pct));
    visionResultProgressEl.hidden = false;
  }

  // hideVisionResultProgress hides and clears the progress bar -- called
  // once a job reaches a terminal status, and as part of resetting the
  // result area for a freshly submitted or freshly resumed job so a stale
  // bar from a previous job is never shown.
  function hideVisionResultProgress() {
    visionResultProgressEl.hidden = true;
    while (visionResultProgressEl.firstChild) visionResultProgressEl.firstChild.remove();
  }

  // resumeVisionGenerateJob re-arms polling for whatever job id survived
  // a page reload (if any) -- called once Vision mode is confirmed
  // active (see loadVisionMode), same gating the Generate button itself
  // uses, so this never polls on a deployment where Vision isn't even
  // enabled.
  function resumeVisionGenerateJob() {
    let jobID = null;
    try {
      jobID = window.localStorage.getItem(VISION_JOB_STORAGE_KEY);
    } catch (err) {
      return;
    }
    if (!jobID || visionGenerateJobID) return;
    visionGenerateJobID = jobID;
    visionResultEl.hidden = false;
    hideVisionResultProgress();
    visionResultError.textContent = 'Generating — this can take a few minutes…';
    void pollVisionResult();
  }

  // stopVisionGeneratePolling clears the polling timer above -- exported
  // for index.test.js's own central afterEach, same reason
  // stopVisionPolling is (see its own doc comment).
  function stopVisionGeneratePolling() {
    if (visionGeneratePollTimer) {
      clearTimeout(visionGeneratePollTimer);
      visionGeneratePollTimer = null;
    }
  }

  // pollVisionResult re-fetches visionGenerateJobID's own status every 3s
  // while still "pending" -- ComfyUI's own text-to-video generation
  // realistically takes at least tens of seconds, so this is deliberately
  // much coarser than visionModePollWhileInProgress's 2s mode-switch poll.
  async function pollVisionResult() {
    if (!visionGenerateJobID) return;
    try {
      const resp = await fetch('/vision/api/result?job_id=' + encodeURIComponent(visionGenerateJobID));
      if (!resp.ok) {
        visionResultError.textContent = 'Could not check the generation status.';
        updateVisionGenerateAvailability();
        return;
      }
      const data = await resp.json();
      if (data.status === 'pending') {
        renderVisionResultProgress(data.progress);
        visionGeneratePollTimer = setTimeout(pollVisionResult, 3000);
        return;
      }
      hideVisionResultProgress();
      storeVisionGenerateJobID(null);
      // view_url is never assigned to the video element's src as-is (a DOM
      // XSS sink if anything upstream were ever compromised or buggy) --
      // instead its job_id is extracted and re-encoded into a freshly
      // built same-origin path, matching exactly what handleVisionResult's
      // own doc comment says it always builds this as.
      const viewURLMatch = typeof data.view_url === 'string'
        ? /^\/vision\/api\/asset\?job_id=([A-Za-z0-9_-]+)$/.exec(data.view_url)
        : null;
      if (data.status === 'done' && viewURLMatch) {
        visionResultError.textContent = data.file_id ? 'Saved to your files.' : '';
        visionResultVideo.src = '/vision/api/asset?job_id=' + encodeURIComponent(viewURLMatch[1]);
        visionResultVideo.hidden = false;
      } else if (data.status === 'done') {
        visionResultVideo.hidden = true;
        visionResultError.textContent = 'Generation finished but the result could not be loaded safely.';
      } else {
        visionResultVideo.hidden = true;
        visionResultError.textContent = data.error || 'Generation failed.';
      }
      updateVisionGenerateAvailability();
    } catch {
      visionResultError.textContent = 'Could not reach the server to check the generation status.';
      updateVisionGenerateAvailability();
    }
  }

  // requestGenerate is the Generate button's own click handler -- submits
  // the prompt box's current text as a new job, then starts polling for
  // its result. A blank prompt is simply ignored (the server would 400 it
  // anyway); no separate validation message, since the button itself is
  // only enabled while Vision mode is active, not while a prompt exists.
  async function requestGenerate() {
    const prompt = visionPromptEl.value.trim();
    if (!prompt) return;
    stopVisionGeneratePolling();
    visionGenerateBtn.disabled = true;
    visionResultEl.hidden = false;
    visionResultVideo.hidden = true;
    hideVisionResultProgress();
    visionResultError.textContent = 'Submitting…';
    try {
      const tab = activeTab();
      const chatID = tab?.persisted ? (tab.chatId || '') : '';
      const aspectRatio = visionAspectRatioEl ? visionAspectRatioEl.value : '';
      const durationSeconds = visionDurationEl ? Number.parseInt(visionDurationEl.value, 10) || 0 : 0;
      const megapixels = visionMegapixelsEl ? Number.parseFloat(visionMegapixelsEl.value) || 0 : 0;
      const negativePrompt = visionNegativePromptEl ? visionNegativePromptEl.value.trim() : '';
      const enhancePrompt = visionEnhancePromptEl ? visionEnhancePromptEl.checked : false;
      const resp = await fetch('/vision/api/generate', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          prompt, chat_id: chatID, aspect_ratio: aspectRatio, duration_seconds: durationSeconds,
          megapixels, negative_prompt: negativePrompt, enhance_prompt: enhancePrompt,
        }),
      });
      if (!resp.ok) {
        const text = await resp.text();
        visionResultError.textContent = 'Could not start generation: ' + text;
        updateVisionGenerateAvailability();
        return;
      }
      const data = await resp.json();
      visionGenerateJobID = data.job_id;
      storeVisionGenerateJobID(data.job_id);
      visionResultError.textContent = 'Generating — this can take a few minutes…';
      await pollVisionResult();
    } catch {
      visionResultError.textContent = 'Could not reach the server to start generation.';
      updateVisionGenerateAvailability();
    }
  }

  visionGenerateBtn.addEventListener('click', requestGenerate);

  // refreshVisionStatus is visionPollTimer's own reload callback -- a plain
  // GET, re-armed by visionModePollWhileInProgress below.
  async function refreshVisionStatus() {
    try {
      const resp = await fetch('/vision/api/mode');
      if (resp.status === 404) {
        visionEnabled = false;
        modeSwitchVisionOption.hidden = true;
        updateModeSwitchIndicator();
        visionPollTimer = null;
        return;
      }
      if (!resp.ok) return;
      visionStatus = await resp.json();
      renderVisionStatus();
      visionPollTimer = visionModePollWhileInProgress(!!visionStatus.in_progress, visionPollTimer, refreshVisionStatus);
    } catch (err) {
      // Transient network hiccup -- next poll tick (still armed) retries.
    }
  }

  // requestVisionSwitch asks the server to move the shared GPU to target
  // ("chat" or "vision") -- called only when the user explicitly picks that
  // mode-switch option (see setMode), never automatically on page load.
  // Idempotent server-side when already there (200); a 409 (busy with a
  // different target) still carries a real status body, same as 200 --
  // only a genuine failure (400/401/404/429/502) falls back to a plain
  // status message.
  async function requestVisionSwitch(target) {
    try {
      const resp = await fetch('/vision/api/mode', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ mode: target }),
      });
      if (resp.status === 404) {
        visionEnabled = false;
        modeSwitchVisionOption.hidden = true;
        updateModeSwitchIndicator();
        return;
      }
      if (resp.status === 200 || resp.status === 409) {
        visionStatus = await resp.json();
        renderVisionStatus();
        visionPollTimer = visionModePollWhileInProgress(!!visionStatus.in_progress, visionPollTimer, refreshVisionStatus);
        return;
      }
      const text = await resp.text();
      visionStatusEl.textContent = 'Could not switch: ' + text;
    } catch {
      // err's own message isn't shown -- a plain, stable status line reads
      // better here than a raw fetch/network exception's own wording.
      visionStatusEl.textContent = 'Could not reach the server to switch modes.';
    }
  }

  // loadVisionMode is the one-time, page-load feature-detection check --
  // called only once loadSession confirms a signed-in session. Leaves
  // visionEnabled false (Vision option stays hidden) for anything other
  // than a clean 200.
  async function loadVisionMode() {
    try {
      const resp = await fetch('/vision/api/mode');
      if (resp.status !== 200) return;
      visionEnabled = true;
      modeSwitchVisionOption.hidden = false;
      visionStatus = await resp.json();
      // Reflect the shared GPU's real current mode in the UI here, rather
      // than leaving the page's initial "chat" default in place -- Chat
      // vs. Vision is one global setting, not a per-browser preference, so
      // a reload (or a second signed-in device) should show what the GPU
      // actually is, not always reset to Chat. Only correct it while the
      // user hasn't already made an explicit choice of their own
      // (currentMode still at its initial default) and suppress the
      // switch-request side effect, since the GPU is already there.
      // Also true mid-switch *into* vision (mode still "chat", target
      // "vision") -- not just once it's already fully "vision" -- since
      // otherwise a reload during exactly that window silently bounced
      // back to the Chat tab, losing the visible "Preparing the GPU…"
      // status even though nothing about the real switch changed (it's
      // still running; only the page reflecting it got reset).
      const gpuIsOrIsBecomingVision = visionStatus.mode === 'vision' ||
        (visionStatus.in_progress && visionStatus.target === 'vision');
      if (currentMode === 'chat' && gpuIsOrIsBecomingVision) {
        setMode('vision', { suppressSwitch: true });
      }
      renderVisionStatus();
      updateModeSwitchIndicator();
      visionPollTimer = visionModePollWhileInProgress(!!visionStatus.in_progress, visionPollTimer, refreshVisionStatus);
      resumeVisionGenerateJob();
    } catch (err) {
      // Best-effort -- feature stays hidden on any network failure.
    }
  }

  // stopVisionPolling clears the 2s one-shot poll timer (loadVisionMode/
  // requestVisionSwitch/refreshVisionStatus all arm it via
  // visionModePollWhileInProgress while a switch is in progress). Exported
  // purely for index.test.js's own central afterEach -- without it, a
  // test that leaves a switch "in progress" (without stubbing
  // global.setTimeout) leaks a real timer that can fire during a *later*
  // test's own execution window and call that test's global.fetch mock,
  // corrupting its assertions.
  function stopVisionPolling() {
    if (visionPollTimer) {
      clearTimeout(visionPollTimer);
      visionPollTimer = null;
    }
  }

  // updateModeSwitchIndicator positions the sliding indicator from the
  // checked, visible option's own real layout (via --indicator-left/
  // --indicator-width custom properties -- see style.css) rather than a
  // fixed 50%/33% split, since the Vision option can be hidden entirely.
  function updateModeSwitchIndicator() {
    const options = Array.from(modeSwitch.querySelectorAll('.mode-switch-option')).filter((el) => !el.hidden);
    const active = options.find((el) => el.getAttribute('aria-checked') === 'true') || options[0];
    if (!active) return;
    const containerRect = modeSwitch.getBoundingClientRect();
    const activeRect = active.getBoundingClientRect();
    modeSwitch.style.setProperty('--indicator-left', (activeRect.left - containerRect.left) + 'px');
    modeSwitch.style.setProperty('--indicator-width', activeRect.width + 'px');
  }

  // setMode swaps between the three independent views (chat/vision/search).
  // Only #correction-note has its own hidden-state (set by
  // renderCorrectionNote), so it's saved/restored around search rather than
  // forced open; everything else is unconditionally shown/hidden. Switching
  // to/from chat or vision (but never search, which doesn't touch the GPU
  // at all) requests the actual GPU switch -- never on the initial page-load
  // call, since visionEnabled is still false at that point (it's only set
  // once loadVisionMode's async check resolves), and never when
  // opts.suppressSwitch is set (loadVisionMode uses this to reflect the
  // shared GPU's real mode in the UI on load without re-requesting a
  // switch it's already in -- see loadVisionMode). Chat vs. Vision is a
  // single global setting shared by every client (there's one physical
  // GPU), so there's nothing to remember per-browser the way a plain UI
  // preference would be: the server's own GET /vision/api/mode is always
  // the one true answer, not a local guess that could go stale or differ
  // from what another signed-in device already set.
  let correctionNoteHiddenBeforeChat = true;
  let currentMode = 'chat';

  function setMode(mode, opts) {
    const previousMode = currentMode;
    currentMode = mode;

    modeSwitch.querySelectorAll('.mode-switch-option').forEach((el) => {
      el.setAttribute('aria-checked', String(el.dataset.mode === mode));
    });
    if (mainEl) mainEl.classList.toggle('chat-mode', mode === 'chat');

    if (mode === 'search') {
      form.hidden = false;
      if (syntaxNote) syntaxNote.hidden = false;
      status.hidden = false;
      correctionNote.hidden = correctionNoteHiddenBeforeChat;
      results.hidden = false;
      chatPanel.hidden = true;
      chatPanelCarrier.hidden = true;
      visionPanel.hidden = true;
      chatOptions.hidden = true;
    } else {
      // Saved every time chat/vision is entered (not just when leaving
      // search), matching the original two-mode behavior exactly: whatever
      // hidden-state correction-note currently holds survives any number of
      // chat<->vision bounces and is re-applied the next time search is
      // shown again.
      correctionNoteHiddenBeforeChat = correctionNote.hidden;
      form.hidden = true;
      if (syntaxNote) syntaxNote.hidden = true;
      status.hidden = true;
      correctionNote.hidden = true;
      results.hidden = true;
      chatOptions.hidden = mode !== 'chat';
      chatPanel.hidden = mode !== 'chat';
      chatPanelCarrier.hidden = mode !== 'chat';
      visionPanel.hidden = mode !== 'vision';
    }

    updateModeSwitchIndicator();
    const suppressSwitch = !!opts?.suppressSwitch;
    if (!suppressSwitch && visionEnabled && mode !== previousMode && (mode === 'chat' || mode === 'vision')) {
      void requestVisionSwitch(mode);
    }
  }

  modeSwitch.addEventListener('click', (e) => {
    const option = e.target.closest('.mode-switch-option');
    if (!option || option.hidden) return;
    setMode(option.dataset.mode);
  });

  renderTabs();
  renderActiveTab();
  updateAttachAvailability();
  setMode('chat');
  void loadAgentOptions();

  chatForm.addEventListener('submit', (e) => {
    e.preventDefault();
    if (chatInput.disabled) return;
    const content = chatInput.value.trim();
    if (!content) {
      chatStatus.textContent = 'Type something to ask.';
      return;
    }
    if (activeTab().job) {
      chatStatus.textContent = 'Wait for the current answer, or stop it first.';
      return;
    }
    const sampling = validateSamplingInputs();
    if (sampling.error) {
      chatSamplingError.textContent = sampling.error;
      chatSamplingPanel.open = true;
      chatStatus.textContent = 'Fix the sampling settings first.';
      return;
    }
    chatInput.value = '';
    // Carrier (Theme-2) mirror -- the composer send path above only ever cleared #chat-input;
    // a send from the carrier textarea (which copies into #chat-input, see carrierChatSend's
    // own click handler below) left its own value sitting there, stale, after sending.
    carrierChatInput.value = '';
    void sendChatMessage(content);
  });

  // chat-input is a <textarea> (for multi-line questions) -- unlike <input>, it never submits
  // on Enter by itself, so this wires the standard chat convention by hand: Enter sends,
  // Shift+Enter newlines.
  chatInput.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      chatForm.requestSubmit();
    }
  });

  // Carrier (Theme-2) composer mirror -- Send copies the typed text into the real #chat-input
  // and submits the real #chat-form (so every existing validation/sendChatMessage path above
  // runs unchanged); Enter-to-send mirrors the same convention onto the carrier textarea.
  carrierChatSend.addEventListener('click', () => {
    chatInput.value = carrierChatInput.value;
    chatForm.requestSubmit();
  });
  carrierChatInput.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      carrierChatSend.click();
    }
  });

  const sortSelect = document.getElementById('sort');

  form.addEventListener('submit', (e) => {
    e.preventDefault();
    const query = input.value.trim();
    if (!query) {
      status.textContent = 'Type something to search for.';
      clear(results);
      correctionNote.hidden = true;
      return;
    }
    void runSearch(query, sortSelect.value);
  });

  // loadSession asks which role the session has and shows #admin-link/#account-link
  // accordingly -- both start hidden, so any failure leaves both hidden rather than risk
  // showing the admin link to a non-admin. An admin account gets both: admin rights are
  // additive on top of full self-service, never a trade-off, so #account-link and persisted
  // chats work the same for every signed-in account. Non-critical: failures are swallowed
  // silently, unlike runSearch/sendChatMessage, which surface errors since those are direct
  // user actions.
  async function loadSession() {
    try {
      const resp = await fetch('/session');
      if (!resp.ok) return;
      const data = await resp.json();
      if (data.role === 'admin') {
        adminLink.hidden = false;
      }
      if (data.role === 'admin' || data.role === 'user') {
        accountLink.hidden = false;
        visionComfyLink.hidden = false;
        signedIn = true;
        // renderActiveTab() already ran once before signedIn flipped true (the initial page-load
        // render, with no session confirmed yet), so the active tab's tool-settings catalog was
        // never fetched then -- loadPersistedChats' own pinTab(tabs[0]) branch (a brand-new
        // account with no pinned chats yet) never calls renderActiveTab() either, since it only
        // marks the existing default tab persisted rather than replacing it. Render explicitly
        // here so every signed-in load gets the catalog fetched/rendered once, regardless of
        // which loadPersistedChats branch runs (its own replace-tabs branch's renderActiveTab()
        // call just re-renders it again afterward, a no-op thanks to loadMCPTools' cache).
        renderToolSettingsInputs();
        void (async () => {
          await loadPersistedChats();
          await resumeChatJobs();
        })();
        void loadChatOptions();
        void loadVisionMode();
      }
    } catch (err) {
      // Non-critical: both links simply stay hidden.
    }
  }

  // --- Public-page opt-in alternate theme ("Carrier // Dot-Matrix BBS") ---
  // Purely cosmetic and page-local: applies/clears <html>'s data-theme
  // attribute, which index.html's own [data-theme="carrier"] CSS (inline,
  // not style.css) hooks to re-map this page's existing --paper/--ink/...
  // tokens. Opt-in and per-browser only (localStorage, never synced to the
  // account), so a visitor who never clicks the toggle sees today's look
  // unchanged, same as a fresh reload with nothing in storage yet.
  const THEME_STORAGE_KEY = 'se-public-theme';
  const THEME_CARRIER = 'carrier';

  // applyTheme sets (theme === THEME_CARRIER) or clears (anything else,
  // including '' or null) the data-theme attribute that drives the themed
  // CSS, and mirrors the choice onto #theme-toggle's aria-pressed for
  // screen readers. Takes no action on localStorage itself -- callers
  // (toggleTheme/restoreTheme) own persistence -- so it's safe to call from
  // either without a double-write.
  function applyTheme(theme) {
    if (theme === THEME_CARRIER) {
      document.documentElement.setAttribute('data-theme', THEME_CARRIER);
    } else {
      document.documentElement.removeAttribute('data-theme');
    }
    const toggle = document.getElementById('theme-toggle');
    if (toggle) toggle.setAttribute('aria-pressed', theme === THEME_CARRIER ? 'true' : 'false');
    // Keeps the two composer textareas' content in sync at the moment of a theme switch --
    // the only two-way sync point needed, since the rest of Theme 2 is one-directional
    // state->DOM (see the renderXEditorStyle functions above).
    carrierChatInput.value = chatInput.value;
  }

  // toggleTheme flips between the default look and Carrier and persists the
  // new choice. Swallows a blocked/full localStorage write (private
  // browsing, quota) the same way storeVisionGenerateJobID does -- a failed
  // save should never stop the toggle from working for this page view, it
  // just won't survive a reload.
  function toggleTheme() {
    const next = document.documentElement.getAttribute('data-theme') === THEME_CARRIER ? '' : THEME_CARRIER;
    applyTheme(next);
    try {
      if (next) {
        window.localStorage.setItem(THEME_STORAGE_KEY, next);
      } else {
        window.localStorage.removeItem(THEME_STORAGE_KEY);
      }
    } catch (err) {
      // Non-critical: see comment above.
    }
  }

  // restoreTheme re-applies whatever theme a previous visit on this browser
  // saved. Called once at page load (see loadSession's call site). Swallows
  // a blocked/unavailable localStorage read the same way
  // resumeVisionGenerateJob does -- falls through to the default look.
  function restoreTheme() {
    let saved = null;
    try {
      saved = window.localStorage.getItem(THEME_STORAGE_KEY);
    } catch (err) {
      // Non-critical: see comment above.
    }
    applyTheme(saved === THEME_CARRIER ? THEME_CARRIER : '');
  }

  // toggleCarrierFold collapses/expands one of the editor-style panel's two
  // side columns (explorer or properties) -- mirrors console-editor-
  // hybrid.html's own toggleFold, wired via addEventListener (not an inline
  // onclick) since this page's CSP has no script-src 'unsafe-inline' (see
  // the theme-toggle CSP fix above this one in git history). Which modifier
  // class to flip on #chat-panel-carrier is derived from which, rather than
  // hardcoded per button, so both fold buttons share one function.
  function toggleCarrierFold(which) {
    const panel = which === 'explorer' ? carrierExplorer : carrierProperties;
    const btn = which === 'explorer' ? carrierExplorerFoldBtn : carrierPropertiesFoldBtn;
    const collapsed = panel.classList.toggle('collapsed');
    chatPanelCarrier.classList.toggle('carrier-' + which + '-collapsed', collapsed);
    btn.setAttribute('aria-expanded', String(!collapsed));
    const label = (collapsed ? 'Expand ' : 'Collapse ') + (which === 'explorer' ? 'sessions panel' : 'properties panel');
    btn.title = label;
    btn.setAttribute('aria-label', label);
  }

  void loadSession();
  restoreTheme();
  document.getElementById('theme-toggle').addEventListener('click', toggleTheme);
  carrierExplorerFoldBtn.addEventListener('click', () => toggleCarrierFold('explorer'));
  carrierPropertiesFoldBtn.addEventListener('click', () => toggleCarrierFold('properties'));

  // Mirrors admin.js's wireSignOut -- this page doesn't load admin.js (it's the public site), so
  // the same few lines are inlined rather than pulling in the whole script for one function.
  document.getElementById('sign-out').addEventListener('click', async () => {
    try {
      await fetch('/logout', { method: 'POST' });
    } finally {
      window.location = '/';
    }
  });

  // Exports for the Node test runner only -- `typeof module` is undefined in
  // a browser's <script> tag. See index.test.js.
  if (typeof module !== 'undefined' && module.exports) {
    module.exports = {
      renderCorrectionNote, clear, scoreRow, renderResults, runSearch,
      tabs, makeTab, activeTab, renderChatMessage, normalizeThinking, normalizeToolResults, truncateWithin, boundedExtras, toPersistedHistory, buildThinkingBlock,
      buildToolResultBlocks, buildApprovalPrompt, renderLiveTurnProgress, pollChatJobOnce, newChatJob,
      renderActiveTab, renderTabs,
      switchTab, newChatTab, forkActiveTab, closeTab, renameTab,
      pinTab, unpinTab, togglePinTab, resyncPersistedChat, loadPersistedChats,
      pinIconSVG, updateAttachAvailability, refreshTabFileState,
      serializeTab, deserializeTab, exportActiveTab, importTabFromJSON,
      toWireHistory, sendChatMessage, setMode,
      escapeHTML, renderInline, renderMarkdown, normalizeMathDelimiters,
      parseLatex, renderLatexNodes, renderMathSpan, flattenLatexMacrosOnly,
      buildDonutSVG, buildDonutLegend, tokenUsageSegments, renderTokenUsage,
      loadSession, renderAgentSelectOptions, loadAgentOptions,
      uploadAttachedFile, renderChatFiles, loadChatFiles, deleteChatFile,
      loadVisionMode, requestVisionSwitch, refreshVisionStatus, renderVisionStatus,
      updateChatAvailability, updateModeSwitchIndicator, visionModePollWhileInProgress,
      stopVisionPolling,
      updateVisionGenerateAvailability, requestGenerate, pollVisionResult, stopVisionGeneratePolling,
      storeVisionGenerateJobID, resumeVisionGenerateJob,
      renderVisionResultProgress, hideVisionResultProgress, buildVisionProgressBar,
      loadChatOptions, applyChatOptions, pollChatJob, stopChatJob, resumeChatJobs, chatJobConfig,
      validateSamplingInputs, buildChatRequestBody, normalizeChatOptions, sanitizeSampling,
      samplingFieldError, wakeChatJobs, formatElapsed,
      toolSettingKey, sanitizeToolSettings, hasToolSettings, toolSettingValue, setToolSetting,
      loadMCPTools, renderToolSettingsInputs, renderToolSettingsRows, buildToolSettingRow,
      applyTheme, toggleTheme, restoreTheme,
      renderTabsEditorStyle, renderChatBufferEditorStyle, renderLiveTurnProgressEditorStyle,
      renderJobStatusEditorStyle, updateJobControlsEditorStyle, renderTokenUsageEditorStyle,
      renderThinkingControlEditorStyle, renderSamplingInputsEditorStyle,
      renderToolSettingsRowsEditorStyle, renderChatFilesEditorStyle,
      renderAgentSelectOptionsEditorStyle,
      toggleCarrierFold,
    };
  }

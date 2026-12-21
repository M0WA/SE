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
  const chatWebSearch = document.getElementById('chat-web-search');
  const chatAgentSelect = document.getElementById('chat-agent-select');
  const chatModelSelect = document.getElementById('chat-model-select');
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
      id: id, title: 'Chat ' + id, history: [], tokenUsage: null, agentId: '', modelId: '',
      // persisted/chatId: whether this tab is pinned to a server-side PersistedChat row -- only
      // a persisted tab may attach files or survive a page reload.
      persisted: false, chatId: null,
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
  // "Default agent" (falls back to ChatEndpoint.DefaultAgentID server-side) first.
  function renderAgentSelectOptions(agents) {
    while (chatAgentSelect.options.length > 1) chatAgentSelect.remove(1);
    for (const a of agents) {
      const opt = document.createElement('option');
      opt.value = a.id;
      opt.textContent = a.name;
      chatAgentSelect.appendChild(opt);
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

  // modelOptionsLoaded gates the stale-model fallback: until GET /chat/models has answered, the
  // picker has no options, so a restored tab's stored model must not be mistaken for a removed one.
  let modelOptionsLoaded = false;

  // syncModelSelect reflects tab's model in the picker; once the options are known, a model that
  // is no longer offered (disabled/removed since it was chosen) falls back to the default.
  function syncModelSelect(tab) {
    chatModelSelect.value = tab.modelId || '';
    if (modelOptionsLoaded && chatModelSelect.value !== (tab.modelId || '')) {
      tab.modelId = '';
      chatModelSelect.value = '';
    }
  }

  // renderModelSelectOptions populates the model picker from GET /chat/models. The server's
  // first entry (id "") is the endpoint's default and relabels the built-in "" option; every other
  // entry is an enabled allow-list model. The picker stays hidden unless there is a real choice
  // (2+ entries). A tab whose stored model is no longer offered falls back to the default.
  function renderModelSelectOptions(models) {
    while (chatModelSelect.options.length > 1) chatModelSelect.remove(1);
    chatModelSelect.options[0].textContent = 'Default model';
    for (const m of models) {
      if (m.id === '') {
        chatModelSelect.options[0].textContent = m.name;
        continue;
      }
      const opt = document.createElement('option');
      opt.value = m.id;
      opt.textContent = m.name;
      chatModelSelect.appendChild(opt);
    }
    chatModelSelect.hidden = models.length < 2;
    modelOptionsLoaded = true;
    syncModelSelect(activeTab());
  }

  // loadModelOptions fetches the picker's options once on load -- best-effort: a failure leaves
  // the picker hidden rather than blocking the page.
  async function loadModelOptions() {
    try {
      const resp = await fetch('/chat/models');
      if (!resp.ok) return;
      const models = await resp.json();
      renderModelSelectOptions(Array.isArray(models) ? models : []);
    } catch (err) {
      // Leave the picker hidden.
    }
  }

  // MODEL_SWITCH_NOTICE is shown when the picker changes: nothing is loaded until the next message
  // is sent, and a switch to another backend then takes 1-2 minutes with no other visible sign.
  const MODEL_SWITCH_NOTICE = 'Model selected. It loads when you send your next message; a switch can take up to 2 minutes.';
  const MODEL_RELOAD_HINT = 'Still working: the chat model may be reloading, this can take up to 2 minutes…';
  const MODEL_RELOAD_HINT_DELAY_MS = 8000;

  chatModelSelect.addEventListener('change', () => {
    const tab = activeTab();
    tab.modelId = chatModelSelect.value;
    chatStatus.textContent = MODEL_SWITCH_NOTICE;
    void resyncPersistedChat(tab);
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
  // buildDonutSVG/buildDonutLegend expect -- a fixed split (global/agent/MCP prompts, your
  // prompt, history) shared by every turn, plus a trailing "Free" segment for whatever's left of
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
    const total = (u.global_prompt_tokens || 0) + (u.tool_prompt_tokens || 0) +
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

  // renderChatMessage appends one {role, content} turn to #chat-messages. User/assistant are
  // told apart by alignment/tint, not a label. Assistant text is rendered as markdown (escaped
  // first); user text is shown as plain text, since typed markdown isn't meant to be
  // reinterpreted. contextTrimmed (assistant-only) surfaces the backend's context_trimmed flag --
  // since the client resends full history but the backend silently drops the oldest messages to
  // fit budget, without this note a user couldn't tell the answer was generated on a partial
  // conversation. toolResults (assistant-only) is one closed-by-default <details> per MCP tool
  // call, keeping raw output/error available without cluttering the answer. Token usage is NOT
  // rendered here -- see renderTokenUsage's persistent summary instead.
  function renderChatMessage(role, content, contextTrimmed, toolResults) {
    const msg = document.createElement('div');
    msg.className = role === 'user' ? 'chat-msg chat-msg-user' : 'chat-msg chat-msg-assistant';

    const bubble = document.createElement('div');
    bubble.className = 'chat-msg-bubble';
    if (role === 'assistant') {
      bubble.innerHTML = renderMarkdown(content);
    } else {
      bubble.textContent = content;
    }
    msg.appendChild(bubble);

    if (role === 'assistant' && contextTrimmed) {
      const note = document.createElement('div');
      note.className = 'chat-context-note';
      note.textContent = 'Older messages were dropped from context to fit the model’s limit.';
      msg.appendChild(note);
    }

    if (role === 'assistant' && toolResults && toolResults.length > 0) {
      for (const tr of toolResults) {
        const name = (tr.tool_name || '').toLowerCase();
        const input = firstArgumentValue(tr.arguments);

        if (name === 'write_file' && !tr.err) {
          // write_file returns {id, filename, size} -- render a real download link
          // (/account/api/files/{id}, same as the Your files page) rather than just raw JSON, so
          // a produced artifact is immediately clickable.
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
          msg.appendChild(details);
        } else if (name.includes('fetch') && input) {
          // Two-level fold: outer <details> closed by default like every tool result --
          // expanding shows the fetched link, with raw response/error in a further-nested fold.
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
          msg.appendChild(details);
        } else if (name.includes('search') && input) {
          // Same closed-by-default outer fold, but for a query string (not a link) -- a parsed
          // result list shows once expanded, raw JSON still in the nested fold.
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
          msg.appendChild(details);
        } else {
          // Generic fallback: single-level, closed-by-default rendering, for any non-fetch/search
          // tool or one without a single string argument.
          const details = document.createElement('details');
          details.className = 'chat-hook-result' + (tr.err ? ' chat-hook-result-error' : '');
          const summary = document.createElement('summary');
          summary.textContent = tr.tool_name;
          details.appendChild(summary);
          const pre = document.createElement('pre');
          pre.textContent = tr.err ? tr.err : tr.output;
          details.appendChild(pre);
          msg.appendChild(details);
        }
      }
    }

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
        renderChatMessage('assistant', m.content, m.context_trimmed, m.tool_results);
      }
    }
    chatStatus.textContent = '';
    renderTokenUsage(tab.tokenUsage);
    // Reflect this tab's chosen agent in the picker -- falls back to "Default agent" if none was
    // selected, or it names an agent with no matching option (e.g. imported, or since deleted).
    chatAgentSelect.value = tab.agentId || '';
    // Same for the model picker: an unknown/disabled model id falls back to the default option.
    syncModelSelect(tab);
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
      modelId: source.modelId,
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

  // resyncPersistedChat pushes tab's title/agent/history to its server-side row -- called after
  // every turn/rename of a persisted tab. Best-effort: a failed resync leaves the in-memory tab
  // correct; the next successful one catches the server up.
  async function resyncPersistedChat(tab) {
    if (!tab.persisted || !tab.chatId) return;
    try {
      await fetch('/account/api/chats/' + encodeURIComponent(tab.chatId), {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ title: tab.title, agent_id: tab.agentId || '', model_id: tab.modelId || '', history: tab.history }),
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
        body: JSON.stringify({ title: tab.title, agent_id: tab.agentId || '', model_id: tab.modelId || '', history: tab.history }),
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
    tabs.splice(idx, 1);
    if (activeTabId === id) {
      activeTabId = tabs[Math.max(0, idx - 1)].id;
      renderActiveTab();
      refreshTabFileState();
    }
    renderTabs();
  }

  // serializeTab/deserializeTab are the pure JSON shape Export/Import trade in -- kept separate
  // from the DOM-triggering functions below so the format is testable without a real file round
  // trip.
  function serializeTab(tab) {
    return JSON.stringify({ title: tab.title, history: tab.history, agent_id: tab.agentId || '', model_id: tab.modelId || '' }, null, 2);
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
        tool_results: Array.isArray(m.tool_results) ? m.tool_results : [],
      }));
    const title = typeof parsed.title === 'string' && parsed.title ? parsed.title : 'Imported chat';
    const agentId = typeof parsed.agent_id === 'string' ? parsed.agent_id : '';
    const modelId = typeof parsed.model_id === 'string' ? parsed.model_id : '';
    return { title: title, history: history, agentId: agentId, modelId: modelId };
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
    const tab = makeTab({ title: parsedTab.title, history: parsedTab.history, tokenUsage: null, agentId: parsedTab.agentId, modelId: parsedTab.modelId });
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
  // place instead of staying session-only. History round-trips only {role, content};
  // context_trimmed/tool_results are UI-only and never stored, so a reloaded turn's tool-result
  // folds simply don't reappear.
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
          history: (c.history || []).map((m) => ({ role: m.role, content: m.content, context_trimmed: false, tool_results: [] })),
          agentId: c.agent_id || '',
          modelId: c.model_id || '',
          persisted: true,
          chatId: c.id,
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

  // toWireHistory strips client-side rendering metadata (context_trimmed/tool_results, kept
  // only so renderActiveTab can replay folds) down to the {role, content} pairs the backend
  // reads. Sending the untrimmed entries was a real bug: tool_results carries each web_fetch's
  // full untruncated page text, so even a few tool calls made the resent payload grow every turn
  // until nginx's client_max_body_size rejected it (413).
  function toWireHistory(history) {
    return history.map((m) => ({ role: m.role, content: m.content }));
  }

  // handleChatHttpError reports a non-2xx /chat reply. A 400 for a tab that has a chosen model
  // means that model was disabled/removed while the page was open: drop it, refresh the picker,
  // and tell the user their next send uses the default.
  // gpuUnavailableMessage turns the 503 {"error":"gpu_mode_unavailable","in_progress":...,
  // "detail":...} body (the GPU host is reloading its chat model, or the reload failed) into a
  // readable status line; null for any other body so the caller prints it verbatim.
  function gpuUnavailableMessage(body) {
    let parsed;
    try { parsed = JSON.parse(body); } catch (_) { return null; }
    if (parsed?.error !== 'gpu_mode_unavailable') return null;
    if (parsed.in_progress || !parsed.detail) {
      return 'The chat model is being switched or reloaded; this takes about a minute. Try again shortly.';
    }
    return 'Switching the chat model failed: ' + parsed.detail;
  }

  async function handleChatHttpError(tab, resp) {
    const msg = await resp.text();
    if (resp.status === 503) {
      const friendly = gpuUnavailableMessage(msg);
      if (friendly) {
        if (tab.id === activeTabId) chatStatus.textContent = friendly;
        return;
      }
    }
    if (resp.status === 400 && tab.modelId) {
      tab.modelId = '';
      await loadModelOptions();
      if (tab.id === activeTabId) chatStatus.textContent = 'Model no longer available, switched to default. Send again.';
      return;
    }
    if (tab.id === activeTabId) chatStatus.textContent = 'Chat failed: ' + msg.trim();
  }

  // showChatAnswer renders a finished answer, but only if its tab is still the visible one.
  function showChatAnswer(tab, data) {
    if (tab.id !== activeTabId) return;
    renderChatMessage('assistant', data.answer, data.context_trimmed, data.tool_results || []);
    renderTokenUsage(tab.tokenUsage);
    chatStatus.textContent = '';
  }

  // sendChatMessage appends the user's turn, renders it, then POSTs full history to /chat --
  // mirrors runSearch's ok/non-ok/network-failure pattern. web_search is read fresh each call,
  // so toggling it mid-conversation only affects the current question. tab is captured once up
  // front (not re-read after the await), so a late reply updates the RIGHT tab's history, but
  // only touches the visible DOM if that tab is still on screen -- a slow background answer can
  // never clobber whatever's currently shown.
  async function sendChatMessage(content) {
    const tab = activeTab();
    tab.history.push({ role: 'user', content });
    if (tab.history.length === 1) tab.title = deriveTabTitle(content);
    renderChatMessage('user', content);
    renderTabs();
    chatStatus.textContent = 'Thinking…';
    // A slow first reply usually means the backend is reloading after a model switch; say so.
    const hintTimer = setTimeout(() => {
      if (tab.id === activeTabId) chatStatus.textContent = MODEL_RELOAD_HINT;
    }, MODEL_RELOAD_HINT_DELAY_MS);
    try {
      const resp = await fetch('/chat', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          messages: toWireHistory(tab.history), web_search: chatWebSearch.checked, agent_id: tab.agentId || '',
          // model_id only once the picker's options are known: until then (or after a failed fetch)
          // a stored id can't be validated or changed by the user, and a stale one would 400 forever.
          model_id: (modelOptionsLoaded ? tab.modelId : '') || '',
          // chat_id, only for a pinned tab -- scopes this turn's file-access token to this chat,
          // so the file-operations MCP server only sees this chat's files.
          chat_id: tab.persisted ? (tab.chatId || '') : '',
        }),
      });
      if (!resp.ok) {
        await handleChatHttpError(tab, resp);
        return;
      }
      const data = await resp.json();
      tab.history.push({
        role: 'assistant', content: data.answer,
        context_trimmed: data.context_trimmed, tool_results: data.tool_results || [],
      });
      tab.tokenUsage = data.token_usage;
      void resyncPersistedChat(tab);
      showChatAnswer(tab, data);
    } catch (err) {
      // A network-level failure has no server response text to include, unlike the !resp.ok
      // branch -- a generic message is all there is for the user, but log the real error for
      // anyone debugging from the console.
      console.error('chat request failed:', err);
      if (tab.id === activeTabId) chatStatus.textContent = 'Chat failed: could not reach the server.';
    } finally {
      clearTimeout(hintTimer);
    }
  }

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
    chatSend.disabled = !!blocked;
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
        visionGeneratePollTimer = setTimeout(pollVisionResult, 3000);
        return;
      }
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
  void loadModelOptions();

  chatForm.addEventListener('submit', (e) => {
    e.preventDefault();
    if (chatInput.disabled) return;
    const content = chatInput.value.trim();
    if (!content) {
      chatStatus.textContent = 'Type something to ask.';
      return;
    }
    chatInput.value = '';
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
        void loadPersistedChats();
        void loadVisionMode();
      }
    } catch (err) {
      // Non-critical: both links simply stay hidden.
    }
  }

  void loadSession();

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
      tabs, makeTab, activeTab, renderChatMessage, renderActiveTab, renderTabs,
      switchTab, newChatTab, forkActiveTab, closeTab, renameTab,
      pinTab, unpinTab, togglePinTab, resyncPersistedChat, loadPersistedChats,
      pinIconSVG, updateAttachAvailability, refreshTabFileState,
      serializeTab, deserializeTab, exportActiveTab, importTabFromJSON,
      toWireHistory, sendChatMessage, setMode,
      escapeHTML, renderInline, renderMarkdown, normalizeMathDelimiters,
      parseLatex, renderLatexNodes, renderMathSpan, flattenLatexMacrosOnly,
      buildDonutSVG, buildDonutLegend, tokenUsageSegments, renderTokenUsage,
      loadSession, renderAgentSelectOptions, loadAgentOptions, renderModelSelectOptions, loadModelOptions,
      uploadAttachedFile, renderChatFiles, loadChatFiles, deleteChatFile,
      loadVisionMode, requestVisionSwitch, refreshVisionStatus, renderVisionStatus,
      updateChatAvailability, updateModeSwitchIndicator, visionModePollWhileInProgress,
      stopVisionPolling,
      updateVisionGenerateAvailability, requestGenerate, pollVisionResult, stopVisionGeneratePolling,
      storeVisionGenerateJobID, resumeVisionGenerateJob,
    };
  }

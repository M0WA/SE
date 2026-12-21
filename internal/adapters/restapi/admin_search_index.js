  const noticeEl = document.getElementById('search-index-notice');
  const summaryEl = document.getElementById('search-index-summary');
  const rebuildBtn = document.getElementById('search-index-rebuild-btn');
  const cancelBtn = document.getElementById('search-index-cancel-btn');
  const statusEl = document.getElementById('search-index-status');
  const progressEl = document.getElementById('search-index-progress');
  const resultEl = document.getElementById('search-index-result');

  // pollTimer keeps polling while a rebuild is in progress, no matter which admin-server instance
  // (or earlier page load) started it -- same cross-process pattern as admin_embeddings.js.
  let pollTimer = null;

  function plural(n, one, many) {
    return n + ' ' + (n === 1 ? one : many);
  }

  function formatDuration(ms) {
    if (ms < 1000) return ms + ' ms';
    const secs = Math.round(ms / 1000);
    if (secs < 60) return secs + ' s';
    const mins = Math.floor(secs / 60);
    return mins + ' min ' + (secs % 60) + ' s';
  }

  // processedCount is how many of the run's documents have been dealt with so far: rebuilt,
  // failed (stays outdated, retried by the next run) or skipped (already current or deleted).
  function processedCount(s) {
    return s.documents + s.failed + s.skipped;
  }

  function progressPercent(s) {
    if (s.total <= 0) return 0;
    return Math.min(100, Math.round((100 * processedCount(s)) / s.total));
  }

  // buildProgressBar draws a monochrome track with an accent fill, labelled for screen readers.
  function buildProgressBar(pct) {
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

  function renderSummary(s) {
    clear(summaryEl);
    kvRow(summaryEl, 'Tokenizer version', String(s.tokenizer_version));
    kvRow(summaryEl, 'Documents', String(s.total_docs));
    kvRow(summaryEl, 'Indexed with an older tokenizer', String(s.outdated_documents));
  }

  // renderNotice shows the "your index is out of date" banner. During a live run it is replaced
  // by the progress display below, so it stays hidden then.
  function renderNotice(s) {
    clear(noticeEl);
    const show = s.outdated && !(s.in_progress && !s.stale);
    noticeEl.hidden = !show;
    if (!show) return;
    noticeEl.textContent = plural(s.outdated_documents, 'document is', 'documents are') +
      ' still indexed with an older tokenizer (this release uses version ' + s.tokenizer_version +
      '). Searches in languages without spaces between words, such as Chinese, Japanese, Korean and Thai, ' +
      'will not find them until the search index is rebuilt.';
  }

  function renderProgress(s) {
    clear(progressEl);
    progressEl.appendChild(buildProgressBar(progressPercent(s)));
    kvRow(progressEl, 'Progress', processedCount(s) + ' / ' + s.total + ' document(s) (' + progressPercent(s) + '%)');
    kvRow(progressEl, 'Rebuilt', String(s.documents));
    if (s.failed > 0) kvRow(progressEl, 'Failed so far', String(s.failed));
    if (s.skipped > 0) kvRow(progressEl, 'Skipped', String(s.skipped));
    if (s.hash_enabled) kvRow(progressEl, 'Hash vectors refreshed', String(s.hash_embeddings));
    if (s.started_at) kvRow(progressEl, 'Started', new Date(s.started_at).toLocaleString());
  }

  function renderResult(s) {
    clear(resultEl);
    kvRow(resultEl, 'Documents rebuilt', String(s.documents));
    kvRow(resultEl, 'Failed', String(s.failed));
    kvRow(resultEl, 'Skipped', String(s.skipped));
    if (s.hash_enabled) kvRow(resultEl, 'Hash vectors refreshed', String(s.hash_embeddings));
    kvRow(resultEl, 'Duration', formatDuration(s.duration_ms));
    if (s.completed_version > 0) kvRow(resultEl, 'Index verified at tokenizer version', String(s.completed_version));
    if (s.last_error) kvRow(resultEl, 'Last error', s.last_error);
  }

  function lastRunLabel(s) {
    const when = new Date(s.last_run_at).toLocaleString();
    if (s.canceled) return 'Last run: canceled at ' + when + '. Documents already rebuilt stay rebuilt.';
    if (s.failed > 0 || s.last_error) return 'Last run: finished with errors at ' + when + '. Failed documents stay outdated; rebuilding again retries them.';
    return 'Last run: ' + when;
  }

  function renderStatus(s) {
    renderSummary(s);
    renderNotice(s);

    const live = s.in_progress && !s.stale;
    setButtonLoading(rebuildBtn, live, 'Rebuilding…');
    // Nothing to do when nothing is outdated -- except a dead run's leftover state, which a new
    // click takes over.
    if (!s.in_progress && !s.outdated) rebuildBtn.disabled = true;
    cancelBtn.hidden = !s.in_progress;
    cancelBtn.disabled = Boolean(s.cancel_requested);

    clear(progressEl);
    clear(resultEl);
    if (live) {
      statusEl.textContent = s.cancel_requested
        ? 'Canceling… the run stops after the current batch of documents.'
        : 'Rebuilding…';
      renderProgress(s);
    } else if (s.in_progress) {
      statusEl.textContent = 'Interrupted: the process running this rebuild stopped. Click "Rebuild search index" to continue with the remaining documents.';
      renderProgress(s);
    } else if (!s.last_run_at) {
      statusEl.textContent = 'No rebuild has run yet on this instance.';
    } else {
      statusEl.textContent = lastRunLabel(s);
      renderResult(s);
    }

    pollTimer = pollWhileInProgress(live, pollTimer, () => { pollTimer = null; void loadStatus(); });
  }

  async function loadStatus() {
    try {
      renderStatus(await getJSON('/admin/api/search-index'));
    } catch (err) {
      statusEl.textContent = 'Could not load search index status: ' + err.message;
    }
  }

  // The rebuild runs server-side in the background -- this click only starts it and switches to
  // polling loadStatus, since a corpus-wide rebuild can take minutes to hours.
  rebuildBtn.addEventListener('click', async () => {
    setButtonLoading(rebuildBtn, true, 'Rebuilding…');
    statusEl.textContent = 'Starting…';
    clear(resultEl);
    try {
      await postJSON('/admin/api/search-index/rebuild', {});
      await loadStatus();
    } catch (err) {
      statusEl.textContent = 'Could not start rebuild: ' + err.message;
      setButtonLoading(rebuildBtn, false);
    }
  });

  cancelBtn.addEventListener('click', async () => {
    cancelBtn.disabled = true;
    try {
      await postJSON('/admin/api/search-index/cancel', {});
      await loadStatus();
    } catch (err) {
      statusEl.textContent = 'Could not cancel: ' + err.message;
      cancelBtn.disabled = false;
    }
  });

  renderAdminNav();
  wireSignOut();
  void loadStatus();

  // Exports for the Node test runner only -- `typeof module` is undefined in
  // a browser's <script> tag, so this is a no-op there. See admin_search_index.test.js.
  if (typeof module !== 'undefined' && module.exports) {
    module.exports = {
      plural, formatDuration, processedCount, progressPercent, buildProgressBar,
      renderStatus, loadStatus,
    };
  }

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Checks for the unicode tokenizer and the admin "Rebuild search index"
// job (see internal/domain/tokenizer.go and internal/application/
// search_reindex_job.go). Everything here is reversible: documents are
// uploaded and deleted again, and a rebuild only re-tokenizes stored text.

const (
	pathAdminSearchIndex       = "/admin/api/search-index"
	pathAdminSearchIndexBuild  = "/admin/api/search-index/rebuild"
	pathAdminSearchIndexCancel = "/admin/api/search-index/cancel"
)

// searchIndexStatusKeys is the exact key set GET /admin/api/search-index
// answers with (every key always present -- 0/false/null are meaningful).
var searchIndexStatusKeys = []string{
	"cancel_requested", "canceled", "completed_version", "documents", "duration_ms",
	"failed", "hash_embeddings", "hash_enabled", "in_progress", "last_error", "last_run_at",
	"outdated", "outdated_documents", "skipped", "stale", "started_at", "tokenizer_version",
	"total", "total_docs",
}

type searchIndexStatus struct {
	TokenizerVersion  int  `json:"tokenizer_version"`
	TotalDocs         int  `json:"total_docs"`
	OutdatedDocuments int  `json:"outdated_documents"`
	Outdated          bool `json:"outdated"`
	InProgress        bool `json:"in_progress"`
	Stale             bool `json:"stale"`
	CancelRequested   bool `json:"cancel_requested"`
	Failed            int  `json:"failed"`
}

// getSearchIndexStatus fetches the status, optionally also returning its raw
// top-level keys so a contract check can compare them exactly.
func (c *client) getSearchIndexStatus() (searchIndexStatus, []string, error) {
	status, body, err := c.getJSONRaw(pathAdminSearchIndex)
	if err != nil {
		return searchIndexStatus{}, nil, err
	}
	if status != http.StatusOK {
		return searchIndexStatus{}, nil, fmt.Errorf("expected 200 from GET %s, got %d: %s", pathAdminSearchIndex, status, truncate(body, 200))
	}
	var parsed searchIndexStatus
	if err := json.Unmarshal(body, &parsed); err != nil {
		return searchIndexStatus{}, nil, fmt.Errorf("decoding %s: %w", pathAdminSearchIndex, err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return searchIndexStatus{}, nil, fmt.Errorf("decoding %s keys: %w", pathAdminSearchIndex, err)
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return parsed, keys, nil
}

// checkAdminSearchIndexStatusContract is read-only: it proves the status
// endpoint's exact key set and internal consistency, that the wrong method is
// rejected, and -- only when no rebuild is running, so it never disturbs a
// real one -- that cancelling an idle job answers 409 without changing
// anything.
func (c *client) checkAdminSearchIndexStatusContract() error {
	st, keys, err := c.getSearchIndexStatus()
	if err != nil {
		return err
	}
	if strings.Join(keys, ",") != strings.Join(searchIndexStatusKeys, ",") {
		return fmt.Errorf("unexpected key set %v, want %v", keys, searchIndexStatusKeys)
	}
	if st.TokenizerVersion < 2 {
		return fmt.Errorf("expected tokenizer_version >= 2 (the unicode tokenizer), got %d", st.TokenizerVersion)
	}
	if st.Outdated != (st.OutdatedDocuments > 0) {
		return fmt.Errorf("outdated=%v is inconsistent with outdated_documents=%d", st.Outdated, st.OutdatedDocuments)
	}
	if st.OutdatedDocuments > st.TotalDocs && st.TotalDocs > 0 {
		return fmt.Errorf("outdated_documents=%d exceeds total_docs=%d", st.OutdatedDocuments, st.TotalDocs)
	}
	if st.Stale && !st.InProgress {
		return fmt.Errorf("stale=true requires in_progress=true")
	}

	// A method the route does not register is a 405 (the mux uses method-qualified patterns).
	status, body, err := c.doJSONRaw(http.MethodPost, pathAdminSearchIndex, struct{}{})
	if err != nil {
		return err
	}
	if status != http.StatusMethodNotAllowed {
		return fmt.Errorf("expected 405 for POST %s, got %d: %s", pathAdminSearchIndex, status, truncate(body, 200))
	}
	status, body, err = c.getJSONRaw(pathAdminSearchIndexBuild)
	if err != nil {
		return err
	}
	if status != http.StatusMethodNotAllowed {
		return fmt.Errorf("expected 405 for GET %s, got %d: %s", pathAdminSearchIndexBuild, status, truncate(body, 200))
	}

	if st.InProgress {
		return nil // someone's real rebuild is running: do not touch it.
	}
	status, body, err = c.doJSONRaw(http.MethodPost, pathAdminSearchIndexCancel, struct{}{})
	if err != nil {
		return err
	}
	if status != http.StatusConflict {
		return fmt.Errorf("expected 409 cancelling an idle rebuild, got %d: %s", status, truncate(body, 200))
	}
	return nil
}

// checkUnauthenticatedSearchIndexRejected proves all three endpoints demand a
// session (401 with no cookie), a different cookie-less client from the one
// the admin session lives in.
func (c *client) checkUnauthenticatedSearchIndexRejected() error {
	fresh, err := c.freshClient()
	if err != nil {
		return err
	}
	for _, ep := range []struct{ method, path string }{
		{http.MethodGet, pathAdminSearchIndex},
		{http.MethodPost, pathAdminSearchIndexBuild},
		{http.MethodPost, pathAdminSearchIndexCancel},
	} {
		status, body, err := fresh.doJSONRaw(ep.method, ep.path, struct{}{})
		if err != nil {
			return err
		}
		if status != http.StatusUnauthorized {
			return fmt.Errorf("expected 401 for unauthenticated %s %s, got %d: %s", ep.method, ep.path, status, truncate(body, 200))
		}
	}
	return nil
}

// checkUserForbiddenFromSearchIndex proves a logged-in regular user gets 403
// on every search-index endpoint -- in particular that it can neither read the
// status nor start/cancel a rebuild.
func (c *client) checkUserForbiddenFromSearchIndex() error {
	for _, ep := range []struct{ method, path string }{
		{http.MethodGet, pathAdminSearchIndex},
		{http.MethodPost, pathAdminSearchIndexBuild},
		{http.MethodPost, pathAdminSearchIndexCancel},
	} {
		status, body, err := c.doJSONRaw(ep.method, ep.path, struct{}{})
		if err != nil {
			return err
		}
		if status != http.StatusForbidden {
			return fmt.Errorf("expected 403 for a regular user on %s %s, got %d: %s", ep.method, ep.path, status, truncate(body, 200))
		}
	}
	return nil
}

// checkSearchNoSearchableTerms proves a non-blank query that reduces to
// nothing searchable (a single Latin letter) is a 400 with the explanatory
// text, not an empty result list.
func (c *client) checkSearchNoSearchableTerms() error {
	status, body, err := c.getJSONRaw("/search?q=" + url.QueryEscape("a"))
	if err != nil {
		return err
	}
	if status != http.StatusBadRequest {
		return fmt.Errorf("expected 400 for a one-letter query, got %d: %s", status, truncate(body, 200))
	}
	if !strings.Contains(string(body), "no searchable terms") {
		return fmt.Errorf("expected the 'no searchable terms' explanation, got %q", truncate(body, 300))
	}
	return nil
}

// unicodeSearchCase is one script's upload text and a query that must find it.
type unicodeSearchCase struct {
	script string
	text   string
	query  string
}

// unicodeSearchCases use made-up marker phrases so a real crawled page can
// never be mistaken for the upload: each query is matched by URL, not by
// "any result".
var unicodeSearchCases = []unicodeSearchCase{
	{"zh", "端到端检验标记词汇，这是一份中文测试文档。", "端到端检验标记"},
	{"ja", "えいびーしーけんしょうひょうじ、にほんごのてすとぶんしょです。", "けんしょうひょうじ"},
	{"ko", "종단간검증표식어휘 입니다. 한국어 시험 문서입니다.", "종단간검증표식"},
	{"th", "ทดสอบตรวจสอบปลายทางเครื่องหมาย เป็นเอกสารทดสอบภาษาไทย", "ตรวจสอบปลายทาง"},
	{"ru", "Сквозная проверка маркерное слово, тестовый документ на русском.", "сквозная проверка"},
}

// checkSearchUnicodeScripts uploads one small document per script (the text
// is indexed by the unicode tokenizer on save), searches it by a phrase in
// that script through the public /search route, and requires the uploaded
// document among the results. Every upload is deleted again on the way out,
// found or not.
func (c *client) checkSearchUnicodeScripts() error {
	var failures []string
	for _, tc := range unicodeSearchCases {
		if err := c.checkOneUnicodeScript(tc); err != nil {
			failures = append(failures, tc.script+": "+err.Error())
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("%s", strings.Join(failures, "; "))
	}
	return nil
}

func (c *client) checkOneUnicodeScript(tc unicodeSearchCase) error {
	job, err := c.uploadDocumentJob("e2e-check-"+tc.script+".txt", contentTypeText, []byte(tc.text), true)
	if err != nil {
		return err
	}
	defer c.deleteRequest(pathAdminDocumentJobs + job.ID)
	job, err = c.awaitDocumentJob(job.ID)
	if err != nil {
		return err
	}
	var doc struct {
		URL  string `json:"url"`
		Text string `json:"text"`
	}
	status, err := c.getJSON("/admin/api/documents/"+job.DocID, &doc)
	if err != nil {
		return err
	}
	if status != http.StatusOK || doc.URL == "" {
		return fmt.Errorf("expected 200 and a url fetching the indexed document, got %d url=%q", status, doc.URL)
	}
	if doc.Text != tc.text {
		return fmt.Errorf("the stored text did not round-trip: %q", doc.Text)
	}

	var out struct {
		Results []struct {
			URL     string  `json:"url"`
			BM25    float64 `json:"bm25_score"`
			Snippet string  `json:"snippet"`
		} `json:"results"`
	}
	status, err = c.getJSON("/search?q="+url.QueryEscape(tc.query), &out)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("expected 200 searching %q, got %d", tc.query, status)
	}
	for _, r := range out.Results {
		if r.URL == doc.URL {
			if r.BM25 <= 0 {
				return fmt.Errorf("found %q but with bm25_score %v (a lexical hit must score > 0)", tc.query, r.BM25)
			}
			return nil
		}
	}
	return fmt.Errorf("query %q did not return the uploaded document among %d results", tc.query, len(out.Results))
}

// rebuildWaitLimit bounds how long the rebuild check waits for a run to end
// on its own before asking it to stop.
const (
	rebuildWaitLimit  = 60 * time.Second
	rebuildStopLimit  = 60 * time.Second
	rebuildPollPeriod = 500 * time.Millisecond
)

// waitSearchIndexIdle polls until in_progress is false or the limit passes.
func (c *client) waitSearchIndexIdle(limit time.Duration) (searchIndexStatus, bool, error) {
	deadline := time.Now().Add(limit)
	for {
		st, _, err := c.getSearchIndexStatus()
		if err != nil {
			return st, false, err
		}
		if !st.InProgress {
			return st, true, nil
		}
		if time.Now().After(deadline) {
			return st, false, nil
		}
		time.Sleep(rebuildPollPeriod)
	}
}

// checkAdminSearchIndexRebuild starts a real rebuild (safe: it only
// re-tokenizes stored text of documents still on an older tokenizer version,
// and does nothing when none are), requires 202, requires a second start to be
// refused with 409 while the first still runs, and then waits for the run to
// end. A run that is still going after rebuildWaitLimit is cancelled and
// waited for, so the check never leaves a rebuild running. It skips when
// someone else's rebuild is already in progress.
func (c *client) checkAdminSearchIndexRebuild() error {
	before, _, err := c.getSearchIndexStatus()
	if err != nil {
		return err
	}
	if before.InProgress && !before.Stale {
		return skip("a search index rebuild is already running; not starting another")
	}

	status, body, err := c.doJSONRaw(http.MethodPost, pathAdminSearchIndexBuild, struct{}{})
	if err != nil {
		return err
	}
	if status != http.StatusAccepted {
		return fmt.Errorf("expected 202 starting a rebuild, got %d: %s", status, truncate(body, 200))
	}
	// From here on, never leave the run going, whatever else fails.
	defer c.stopSearchIndexRebuild()

	// The in-progress status is persisted before the 202, so the very next poll sees it -- unless
	// the run already finished (nothing outdated), in which case a second start is a fresh no-op.
	st, _, err := c.getSearchIndexStatus()
	if err != nil {
		return err
	}
	if st.InProgress && !st.Stale {
		status, body, err = c.doJSONRaw(http.MethodPost, pathAdminSearchIndexBuild, struct{}{})
		if err != nil {
			return err
		}
		// 202 is tolerated only when the run finished between the two requests.
		if status != http.StatusConflict && status != http.StatusAccepted {
			return fmt.Errorf("expected 409 starting a second rebuild while one runs, got %d: %s", status, truncate(body, 200))
		}
	}

	final, idle, err := c.waitSearchIndexIdle(rebuildWaitLimit)
	if err != nil {
		return err
	}
	if !idle {
		if _, err := c.stopSearchIndexRebuildWait(); err != nil {
			return err
		}
		return nil // cancelled a long run: starting, 409 and cancelling all worked.
	}
	if final.Failed > 0 {
		return fmt.Errorf("rebuild finished with %d failed document(s)", final.Failed)
	}
	return nil
}

// stopSearchIndexRebuild cancels a rebuild that may still be running and waits
// for it to end, ignoring errors -- a best-effort cleanup for defer.
func (c *client) stopSearchIndexRebuild() {
	_, _ = c.stopSearchIndexRebuildWait()
}

// stopSearchIndexRebuildWait asks a running rebuild to stop and waits until it has.
func (c *client) stopSearchIndexRebuildWait() (searchIndexStatus, error) {
	st, _, err := c.getSearchIndexStatus()
	if err != nil || !st.InProgress {
		return st, err
	}
	status, body, err := c.doJSONRaw(http.MethodPost, pathAdminSearchIndexCancel, struct{}{})
	if err != nil {
		return st, err
	}
	// 409 means it ended between the poll and the cancel -- fine.
	if status != http.StatusAccepted && status != http.StatusConflict {
		return st, fmt.Errorf("expected 202 cancelling the rebuild, got %d: %s", status, truncate(body, 200))
	}
	final, idle, err := c.waitSearchIndexIdle(rebuildStopLimit)
	if err != nil {
		return final, err
	}
	if !idle {
		return final, fmt.Errorf("the rebuild was still running %s after a cancel request", rebuildStopLimit)
	}
	return final, nil
}

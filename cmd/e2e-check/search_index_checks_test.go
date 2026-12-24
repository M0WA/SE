package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSearchIndex is a stateful stand-in for the search-index admin
// endpoints, the document upload endpoints and /search.
type fakeSearchIndex struct {
	mu         sync.Mutex
	role       string // role of requests carrying the session cookie: "admin" or "user"
	inProgress int    // remaining status polls that still report in_progress
	failed     int
	idleCancel int // status override for a cancel on an idle job (0 = 409)
	badKeys    bool
	version    int
	outdated   int
	startCode  int // override for the rebuild POST (0 = 202/409)
	searchHit  bool
	bm25       float64
	docs       map[string]string // job id -> text
	deleted    int
	cancels    int
}

func (f *fakeSearchIndex) status() map[string]any {
	m := map[string]any{
		"tokenizer_version": f.version, "total_docs": 10, "outdated_documents": f.outdated,
		"outdated": f.outdated > 0, "in_progress": f.inProgress > 0, "stale": false,
		"cancel_requested": false, "canceled": false, "total": 0, "documents": 0, "failed": f.failed,
		"skipped": 0, "hash_embeddings": 0, "hash_enabled": true, "started_at": nil, "last_run_at": nil,
		"completed_version": 0, "duration_ms": 0, "last_error": "",
	}
	if f.badKeys {
		delete(m, "stale")
	}
	return m
}

// guard wraps h so it 401s without a session cookie and 403s for a
// non-admin role, matching the real admin API's auth rules.
func (f *fakeSearchIndex) guard(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, err := r.Cookie("s"); err != nil {
			http.Error(w, "no session", http.StatusUnauthorized)
			return
		}
		if f.role != "admin" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h(w, r)
	}
}

// handleStatus answers the search-index status GET, advancing an
// in-progress rebuild by one poll each time it's read.
func (f *fakeSearchIndex) handleStatus(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = json.NewEncoder(w).Encode(f.status())
	if f.inProgress > 0 {
		f.inProgress--
	}
}

// handleBuild starts a simulated rebuild, or rejects one already running.
func (f *fakeSearchIndex) handleBuild(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startCode != 0 {
		http.Error(w, "x", f.startCode)
		return
	}
	if f.inProgress > 0 {
		http.Error(w, "already in progress", http.StatusConflict)
		return
	}
	f.inProgress = 3
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.Write([]byte(`{"started":true}`))
}

// handleCancel cancels a running rebuild, or answers the idle-cancel status
// override (409 by default) when none is running.
func (f *fakeSearchIndex) handleCancel(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancels++
	if f.inProgress == 0 {
		code := http.StatusConflict
		if f.idleCancel != 0 {
			code = f.idleCancel
		}
		http.Error(w, "not running", code)
		return
	}
	f.inProgress = 0
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.Write([]byte(`{"cancel_requested":true}`))
}

// handleDocumentUpload stores an uploaded document's body keyed by a
// generated job id, the same shape the real document-jobs endpoint returns.
func (f *fakeSearchIndex) handleDocumentUpload(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	file, _, _ := r.FormFile("file")
	body, _ := io.ReadAll(file)
	id := fmt.Sprintf("job%d", len(f.docs)+1)
	f.docs[id] = string(body)
	_ = json.NewEncoder(w).Encode(map[string]string{"id": id, "status": "queued"})
}

func (f *fakeSearchIndex) handleDocumentJobStatus(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := r.PathValue("id")
	if _, ok := f.docs[id]; !ok {
		http.NotFound(w, r)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"id": id, "status": "done", "doc_id": "doc-" + id})
}

func (f *fakeSearchIndex) handleDocumentJobDelete(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted++
}

func (f *fakeSearchIndex) handleDocument(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := strings.TrimPrefix(r.PathValue("id"), "doc-")
	_ = json.NewEncoder(w).Encode(map[string]string{"url": "upload://" + id, "text": f.docs[id]})
}

// handleSearch answers /search: a bad query reports the same "no searchable
// terms" 400 the real server does, otherwise every upload whose text
// contains the query (case-insensitively) is "found".
func (f *fakeSearchIndex) handleSearch(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	q := r.URL.Query().Get("q")
	if q == "a" {
		http.Error(w, "query has no searchable terms: use words of at least 2 characters", http.StatusBadRequest)
		return
	}
	results := []map[string]any{}
	if f.searchHit {
		for id, text := range f.docs {
			// The fake "indexes" every upload under every query that is a substring of its text.
			if strings.Contains(strings.ToLower(text), strings.ToLower(q)) {
				results = append(results, map[string]any{"url": "upload://" + id, "bm25_score": f.bm25})
			}
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"query": q, "results": results})
}

func (f *fakeSearchIndex) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+pathAdminSearchIndex, f.guard(f.handleStatus))
	mux.HandleFunc("POST "+pathAdminSearchIndexBuild, f.guard(f.handleBuild))
	mux.HandleFunc("POST "+pathAdminSearchIndexCancel, f.guard(f.handleCancel))
	mux.HandleFunc("POST /admin/api/document-jobs", f.guard(f.handleDocumentUpload))
	mux.HandleFunc("GET "+pathAdminDocumentJobs+"{id}", f.guard(f.handleDocumentJobStatus))
	mux.HandleFunc("DELETE "+pathAdminDocumentJobs+"{id}", f.guard(f.handleDocumentJobDelete))
	mux.HandleFunc("GET /admin/api/documents/{id}", f.guard(f.handleDocument))
	mux.HandleFunc("GET /search", f.handleSearch)
	return mux
}

func newSearchIndexClient(t *testing.T, f *fakeSearchIndex, withCookie bool) *client {
	t.Helper()
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	if f.docs == nil {
		f.docs = map[string]string{}
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	if withCookie {
		u, _ := url.Parse(srv.URL)
		jar.SetCookies(u, []*http.Cookie{{Name: "s", Value: "1", Path: "/"}})
	}
	return &client{base: srv.URL, host: "127.0.0.1", http: &http.Client{Jar: jar, Timeout: 5 * time.Second}}
}

func TestSearchIndexStatusContract(t *testing.T) {
	f := &fakeSearchIndex{role: "admin", version: 2}
	if err := newSearchIndexClient(t, f, true).checkAdminSearchIndexStatusContract(); err != nil {
		t.Fatal(err)
	}
	if f.cancels != 1 {
		t.Errorf("expected exactly one idle cancel probe, got %d", f.cancels)
	}
}

func TestSearchIndexStatusContractDoesNotTouchARunningRebuild(t *testing.T) {
	f := &fakeSearchIndex{role: "admin", version: 2, inProgress: 5}
	if err := newSearchIndexClient(t, f, true).checkAdminSearchIndexStatusContract(); err != nil {
		t.Fatal(err)
	}
	if f.cancels != 0 {
		t.Errorf("a running rebuild must not be cancelled by the contract check, got %d cancels", f.cancels)
	}
}

func TestSearchIndexStatusContractFailures(t *testing.T) {
	cases := map[string]*fakeSearchIndex{
		"wrong key set":      {role: "admin", version: 2, badKeys: true},
		"old tokenizer":      {role: "admin", version: 1},
		"idle cancel is 202": {role: "admin", version: 2, idleCancel: http.StatusAccepted},
		"not authorized":     {role: "user", version: 2},
	}
	for name, f := range cases {
		t.Run(name, func(t *testing.T) {
			if err := newSearchIndexClient(t, f, true).checkAdminSearchIndexStatusContract(); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestSearchIndexAccessChecks(t *testing.T) {
	f := &fakeSearchIndex{role: "admin", version: 2}
	// The fresh client of checkUnauthenticatedSearchIndexRejected carries no cookie.
	if err := newSearchIndexClient(t, f, true).checkUnauthenticatedSearchIndexRejected(); err != nil {
		t.Fatal(err)
	}
	user := &fakeSearchIndex{role: "user", version: 2}
	if err := newSearchIndexClient(t, user, true).checkUserForbiddenFromSearchIndex(); err != nil {
		t.Fatal(err)
	}
	// An admin session is not forbidden, so the user check must fail.
	if err := newSearchIndexClient(t, f, true).checkUserForbiddenFromSearchIndex(); err == nil {
		t.Fatal("expected the forbidden check to fail for an admin")
	}
}

func TestSearchNoSearchableTerms(t *testing.T) {
	f := &fakeSearchIndex{role: "admin"}
	if err := newSearchIndexClient(t, f, true).checkSearchNoSearchableTerms(); err != nil {
		t.Fatal(err)
	}
}

func TestSearchUnicodeScripts(t *testing.T) {
	f := &fakeSearchIndex{role: "admin", searchHit: true, bm25: 1.5}
	if err := newSearchIndexClient(t, f, true).checkSearchUnicodeScripts(); err != nil {
		t.Fatal(err)
	}
	if f.deleted != len(unicodeSearchCases) {
		t.Errorf("expected every upload deleted again, got %d of %d", f.deleted, len(unicodeSearchCases))
	}
}

func TestSearchUnicodeScriptsFailures(t *testing.T) {
	t.Run("not found", func(t *testing.T) {
		f := &fakeSearchIndex{role: "admin", searchHit: false}
		err := newSearchIndexClient(t, f, true).checkSearchUnicodeScripts()
		if err == nil || !strings.Contains(err.Error(), "did not return the uploaded document") {
			t.Fatalf("got %v", err)
		}
		if f.deleted != len(unicodeSearchCases) {
			t.Errorf("uploads must be deleted even when the search fails, got %d", f.deleted)
		}
	})
	t.Run("zero bm25", func(t *testing.T) {
		f := &fakeSearchIndex{role: "admin", searchHit: true, bm25: 0}
		if err := newSearchIndexClient(t, f, true).checkSearchUnicodeScripts(); err == nil {
			t.Fatal("expected an error for a zero lexical score")
		}
	})
	t.Run("upload rejected", func(t *testing.T) {
		f := &fakeSearchIndex{role: "user"}
		if err := newSearchIndexClient(t, f, true).checkSearchUnicodeScripts(); err == nil {
			t.Fatal("expected an error")
		}
	})
}

func TestSearchIndexRebuildRunsToCompletion(t *testing.T) {
	f := &fakeSearchIndex{role: "admin", version: 2, outdated: 3}
	if err := newSearchIndexClient(t, f, true).checkAdminSearchIndexRebuild(); err != nil {
		t.Fatal(err)
	}
	if f.inProgress != 0 {
		t.Error("the rebuild must not be left running")
	}
}

func TestSearchIndexRebuildReportsFailedDocuments(t *testing.T) {
	f := &fakeSearchIndex{role: "admin", version: 2, failed: 2}
	if err := newSearchIndexClient(t, f, true).checkAdminSearchIndexRebuild(); err == nil {
		t.Fatal("expected an error for failed documents")
	}
}

func TestSearchIndexRebuildSkipsWhenAnotherRunIsActive(t *testing.T) {
	f := &fakeSearchIndex{role: "admin", version: 2, inProgress: 50}
	err := newSearchIndexClient(t, f, true).checkAdminSearchIndexRebuild()
	if err == nil || unwrapSkip(err) == "" {
		t.Fatalf("expected a skip, got %v", err)
	}
}

func TestSearchIndexRebuildStartRejected(t *testing.T) {
	f := &fakeSearchIndex{role: "admin", version: 2, startCode: http.StatusInternalServerError}
	if err := newSearchIndexClient(t, f, true).checkAdminSearchIndexRebuild(); err == nil {
		t.Fatal("expected an error")
	}
}

func TestStopSearchIndexRebuildCancelsARunningRebuild(t *testing.T) {
	f := &fakeSearchIndex{role: "admin", version: 2, inProgress: 10}
	c := newSearchIndexClient(t, f, true)
	if _, err := c.stopSearchIndexRebuildWait(); err != nil {
		t.Fatal(err)
	}
	if f.cancels != 1 || f.inProgress != 0 {
		t.Errorf("expected one cancel and an idle job, got cancels=%d inProgress=%d", f.cancels, f.inProgress)
	}
}

package restapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"searchengine/internal/adapters/restapi"
	"searchengine/internal/application"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// fakeSearchIndexRepo is an in-memory ports.SearchIndexRepository: documents
// carry a tokenizer version that ReindexDocument bumps.
type fakeSearchIndexRepo struct {
	mu       sync.Mutex
	versions map[string]int
	countErr error
	listErr  error
	updated  map[string]bool
}

func newFakeSearchIndexRepo(ids ...string) *fakeSearchIndexRepo {
	r := &fakeSearchIndexRepo{versions: map[string]int{}, updated: map[string]bool{}}
	for _, id := range ids {
		r.versions[id] = 1
	}
	return r
}

func (r *fakeSearchIndexRepo) DocumentIDsNeedingReindex(_ context.Context, after string, version, limit int) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.listErr != nil {
		return nil, r.listErr
	}
	var out []string
	for id, v := range r.versions {
		if id > after && v < version {
			out = append(out, id)
		}
	}
	return out, nil
}

func (r *fakeSearchIndexRepo) CountDocumentsBelowTokenizerVersion(_ context.Context, version int) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.countErr != nil {
		return 0, r.countErr
	}
	n := 0
	for _, v := range r.versions {
		if v < version {
			n++
		}
	}
	return n, nil
}

func (r *fakeSearchIndexRepo) ReindexDocument(_ context.Context, id string, _, version int) (domain.Document, bool, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.versions[id] = version
	return domain.Document{ID: id, Title: "t", Text: "x"}, false, true, nil
}

func (r *fakeSearchIndexRepo) UpdateEmbedding(_ context.Context, id string, _ map[string][]float32) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.updated[id] = true
	return nil
}

func searchIndexHandler(t *testing.T, repo ports.SearchIndexRepository, store ports.SettingsStore, withHash bool) (*restapi.Handler, *http.Cookie) {
	t.Helper()
	cfg := restapi.Config{Admin: &fakeAdminRepo{totalDocs: 7}, SettingsStore: store, DBDriver: "pgx"}
	if repo != nil {
		cfg.SearchIndexRepo = repo
	}
	if withHash {
		cfg.Embedders = map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: fakeEmbeddingProvider{}}
	}
	return adminAuthedHandlerFromConfig(t, cfg)
}

func doAdmin(h *restapi.Handler, cookie *http.Cookie, method, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	return rec
}

type searchIndexResp struct {
	TokenizerVersion  int        `json:"tokenizer_version"`
	TotalDocs         int        `json:"total_docs"`
	OutdatedDocuments int        `json:"outdated_documents"`
	Outdated          bool       `json:"outdated"`
	InProgress        bool       `json:"in_progress"`
	Stale             bool       `json:"stale"`
	CancelRequested   bool       `json:"cancel_requested"`
	Canceled          bool       `json:"canceled"`
	Total             int        `json:"total"`
	Documents         int        `json:"documents"`
	Failed            int        `json:"failed"`
	Skipped           int        `json:"skipped"`
	HashEmbeddings    int        `json:"hash_embeddings"`
	HashEnabled       bool       `json:"hash_enabled"`
	StartedAt         *time.Time `json:"started_at"`
	LastRunAt         *time.Time `json:"last_run_at"`
	CompletedVersion  int        `json:"completed_version"`
	DurationMs        int64      `json:"duration_ms"`
	LastError         string     `json:"last_error"`
}

func getSearchIndex(t *testing.T, h *restapi.Handler, cookie *http.Cookie) searchIndexResp {
	t.Helper()
	rec := doAdmin(h, cookie, http.MethodGet, "/admin/api/search-index")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status %d: %s", rec.Code, rec.Body.String())
	}
	var resp searchIndexResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func waitForSearchIndexIdle(t *testing.T, h *restapi.Handler, cookie *http.Cookie) searchIndexResp {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if resp := getSearchIndex(t, h, cookie); !resp.InProgress {
			return resp
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("rebuild did not finish")
	return searchIndexResp{}
}

func TestSearchIndexEndpoints_NotConfiguredIs503(t *testing.T) {
	h, cookie := searchIndexHandler(t, nil, nil, false)
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/admin/api/search-index"},
		{http.MethodPost, "/admin/api/search-index/rebuild"},
		{http.MethodPost, "/admin/api/search-index/cancel"},
	} {
		if rec := doAdmin(h, cookie, c.method, c.path); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s: status %d, want 503", c.method, c.path, rec.Code)
		}
	}
}

func TestSearchIndexEndpoints_WrongMethodIs405(t *testing.T) {
	h, cookie := searchIndexHandler(t, newFakeSearchIndexRepo(), newSettingsStoreTestRepo(t), false)
	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "/admin/api/search-index"},
		{http.MethodGet, "/admin/api/search-index/rebuild"},
		{http.MethodGet, "/admin/api/search-index/cancel"},
		{http.MethodDelete, "/admin/api/search-index/rebuild"},
	} {
		if rec := doAdmin(h, cookie, c.method, c.path); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s: status %d, want 405", c.method, c.path, rec.Code)
		}
	}
}

func TestSearchIndexEndpoints_RequireAdminLogin(t *testing.T) {
	h, _ := searchIndexHandler(t, newFakeSearchIndexRepo(), nil, false)
	req := httptest.NewRequest(http.MethodGet, "/admin/api/search-index", nil)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status %d, want 401", rec.Code)
	}
}

func TestSearchIndexStatus_OutdatedAndIdle(t *testing.T) {
	h, cookie := searchIndexHandler(t, newFakeSearchIndexRepo("a", "b"), newSettingsStoreTestRepo(t), true)
	resp := getSearchIndex(t, h, cookie)
	if resp.TokenizerVersion != domain.TokenizerVersion || resp.TotalDocs != 7 || resp.OutdatedDocuments != 2 || !resp.Outdated || !resp.HashEnabled {
		t.Errorf("resp = %+v", resp)
	}
	if resp.InProgress || resp.Stale || resp.CancelRequested || resp.StartedAt != nil || resp.LastRunAt != nil {
		t.Errorf("a never-run index must be idle with null timestamps: %+v", resp)
	}
}

func TestSearchIndexStatus_EmptyCorpusIsNotOutdated(t *testing.T) {
	h, cookie := searchIndexHandler(t, newFakeSearchIndexRepo(), newSettingsStoreTestRepo(t), false)
	resp := getSearchIndex(t, h, cookie)
	if resp.Outdated || resp.OutdatedDocuments != 0 || resp.HashEnabled {
		t.Errorf("resp = %+v", resp)
	}
}

func TestSearchIndexStatus_CountErrorIs500(t *testing.T) {
	repo := newFakeSearchIndexRepo("a")
	repo.countErr = errors.New("db down")
	h, cookie := searchIndexHandler(t, repo, nil, false)
	if rec := doAdmin(h, cookie, http.MethodGet, "/admin/api/search-index"); rec.Code != http.StatusInternalServerError {
		t.Errorf("status %d, want 500", rec.Code)
	}
}

func TestSearchIndexStatus_WithoutAdminRepoLeavesTotalDocsZero(t *testing.T) {
	h, cookie := adminAuthedHandlerFromConfig(t, restapi.Config{SearchIndexRepo: newFakeSearchIndexRepo("a"), DBDriver: "pgx"})
	if resp := getSearchIndex(t, h, cookie); resp.TotalDocs != 0 || resp.OutdatedDocuments != 1 {
		t.Errorf("resp = %+v", resp)
	}
}

func seedSearchIndexStatus(t *testing.T, store ports.SettingsStore, st domain.SearchReindexStatus) {
	t.Helper()
	data, _ := json.Marshal(st)
	if err := store.SaveSetting(context.Background(), ports.SettingsKeySearchReindexStatus, string(data)); err != nil {
		t.Fatal(err)
	}
}

func TestSearchIndexStatus_ReportsRunFields(t *testing.T) {
	store := newSettingsStoreTestRepo(t)
	now := time.Now().UTC()
	seedSearchIndexStatus(t, store, domain.SearchReindexStatus{
		InProgress: true, HeartbeatAt: now, StartedAt: now, LastRunAt: now.Add(-time.Hour),
		Total: 100, Documents: 40, Failed: 2, Skipped: 3, HashEmbeddings: 38, CompletedVersion: 1, DurationMs: 1234, Error: "boom",
	})
	_ = store.SaveSetting(context.Background(), ports.SettingsKeySearchReindexCancel, "true")
	h, cookie := searchIndexHandler(t, newFakeSearchIndexRepo("a"), store, true)
	resp := getSearchIndex(t, h, cookie)
	if !resp.InProgress || resp.Stale || !resp.CancelRequested || resp.Total != 100 || resp.Documents != 40 || resp.Failed != 2 ||
		resp.Skipped != 3 || resp.HashEmbeddings != 38 || resp.CompletedVersion != 1 || resp.DurationMs != 1234 || resp.LastError != "boom" ||
		resp.StartedAt == nil || resp.LastRunAt == nil {
		t.Errorf("resp = %+v", resp)
	}

	seedSearchIndexStatus(t, store, domain.SearchReindexStatus{InProgress: true, HeartbeatAt: now.Add(-time.Hour), Canceled: true})
	if resp := getSearchIndex(t, h, cookie); !resp.Stale || !resp.Canceled {
		t.Errorf("a dead run must be reported stale: %+v", resp)
	}
}

func TestSearchIndexRebuild_RunsInBackgroundAndReportsResult(t *testing.T) {
	store := newSettingsStoreTestRepo(t)
	repo := newFakeSearchIndexRepo("a", "b", "c")
	h, cookie := searchIndexHandler(t, repo, store, true)

	rec := doAdmin(h, cookie, http.MethodPost, "/admin/api/search-index/rebuild")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var started map[string]bool
	if err := json.Unmarshal(rec.Body.Bytes(), &started); err != nil || !started["started"] {
		t.Errorf("body = %s", rec.Body.String())
	}
	resp := waitForSearchIndexIdle(t, h, cookie)
	if resp.Documents != 3 || resp.HashEmbeddings != 3 || resp.OutdatedDocuments != 0 || resp.Outdated ||
		resp.CompletedVersion != domain.TokenizerVersion || resp.LastRunAt == nil || resp.StartedAt == nil {
		t.Errorf("resp = %+v", resp)
	}
	if !repo.updated["a"] {
		t.Error("hash embedding must be refreshed for rebuilt documents")
	}

	// Idempotent: nothing outdated is a quick no-op run, not an error.
	if rec := doAdmin(h, cookie, http.MethodPost, "/admin/api/search-index/rebuild"); rec.Code != http.StatusAccepted {
		t.Errorf("rebuild with nothing outdated: status %d", rec.Code)
	}
	if resp := waitForSearchIndexIdle(t, h, cookie); resp.Documents != 0 {
		t.Errorf("second run rebuilt %d documents", resp.Documents)
	}
}

func TestSearchIndexRebuild_AlreadyRunningIs409(t *testing.T) {
	store := newSettingsStoreTestRepo(t)
	seedSearchIndexStatus(t, store, domain.SearchReindexStatus{InProgress: true, HeartbeatAt: time.Now()})
	h, cookie := searchIndexHandler(t, newFakeSearchIndexRepo("a"), store, false)
	rec := doAdmin(h, cookie, http.MethodPost, "/admin/api/search-index/rebuild")
	if rec.Code != http.StatusConflict {
		t.Fatalf("status %d, want 409", rec.Code)
	}
	if rec.Body.String() != "a search index rebuild is already in progress\n" {
		t.Errorf("body = %q", rec.Body.String())
	}
}

func TestSearchIndexRebuild_StaleRunIsTakenOver(t *testing.T) {
	store := newSettingsStoreTestRepo(t)
	seedSearchIndexStatus(t, store, domain.SearchReindexStatus{InProgress: true, HeartbeatAt: time.Now().Add(-application.SearchReindexStaleAfter - time.Minute)})
	h, cookie := searchIndexHandler(t, newFakeSearchIndexRepo("a"), store, false)
	if rec := doAdmin(h, cookie, http.MethodPost, "/admin/api/search-index/rebuild"); rec.Code != http.StatusAccepted {
		t.Fatalf("status %d", rec.Code)
	}
	if resp := waitForSearchIndexIdle(t, h, cookie); resp.Documents != 1 {
		t.Errorf("resp = %+v", resp)
	}
}

func TestSearchIndexCancel(t *testing.T) {
	store := newSettingsStoreTestRepo(t)
	h, cookie := searchIndexHandler(t, newFakeSearchIndexRepo("a"), store, false)

	rec := doAdmin(h, cookie, http.MethodPost, "/admin/api/search-index/cancel")
	if rec.Code != http.StatusConflict || rec.Body.String() != "no search index rebuild is in progress\n" {
		t.Errorf("idle cancel: %d %q", rec.Code, rec.Body.String())
	}

	seedSearchIndexStatus(t, store, domain.SearchReindexStatus{InProgress: true, HeartbeatAt: time.Now()})
	rec = doAdmin(h, cookie, http.MethodPost, "/admin/api/search-index/cancel")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("running cancel: %d %s", rec.Code, rec.Body.String())
	}
	var body map[string]bool
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || !body["cancel_requested"] {
		t.Errorf("body = %s", rec.Body.String())
	}
	if resp := getSearchIndex(t, h, cookie); !resp.CancelRequested || !resp.InProgress {
		t.Errorf("resp = %+v", resp)
	}

	// A dead run is finished immediately.
	seedSearchIndexStatus(t, store, domain.SearchReindexStatus{InProgress: true, HeartbeatAt: time.Now().Add(-time.Hour)})
	if rec := doAdmin(h, cookie, http.MethodPost, "/admin/api/search-index/cancel"); rec.Code != http.StatusAccepted {
		t.Fatalf("stale cancel: %d", rec.Code)
	}
	if resp := getSearchIndex(t, h, cookie); resp.InProgress || !resp.Canceled {
		t.Errorf("resp = %+v", resp)
	}
}

func TestHandleAdminSearchIndexPage_GetServesPage(t *testing.T) {
	h, cookie := adminAuthedHandler(t, &fakeAdminRepo{}, &fakeDebugSearch{})
	req := httptest.NewRequest(http.MethodGet, "/admin/search-index", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("expected html content type, got %q", ct)
	}
}

func TestHandleAdminSearchIndexPage_Unauthenticated_Redirects(t *testing.T) {
	h := restapi.New(restapi.Config{Users: testAdminUsersStore()})
	req := httptest.NewRequest(http.MethodGet, "/admin/search-index", nil)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Errorf("expected 303 redirect, got %d", rec.Code)
	}
}

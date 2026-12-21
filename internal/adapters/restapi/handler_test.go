package restapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"searchengine/internal/adapters/restapi"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

type fakeSearch struct {
	results []domain.SearchResult
	err     error
	gotQ    string
	gotOpts ports.SearchQuery
}

func (f *fakeSearch) Search(_ context.Context, q string, opts ports.SearchQuery) ([]domain.SearchResult, error) {
	f.gotQ, f.gotOpts = q, opts
	return f.results, f.err
}

// fakeCrawler is used by crawl-server-side tests (RoutesCrawlInternal, in
// crawl_internal_test.go) -- the real, synchronous crawl executor.
type fakeCrawler struct {
	count int
	err   error

	// mu guards gotOptions, since a shared fakeCrawler can get Crawl called
	// from more than one runCrawlJob goroutine at once (see
	// TestHandleCrawlInternal_ConcurrentJobsAllComplete). Reads always come
	// after waitForJob confirms that job finished; this mutex only keeps
	// the write itself race-free under the race detector.
	mu         sync.Mutex
	gotOptions ports.CrawlOptions
}

func (f *fakeCrawler) Crawl(_ context.Context, opts ports.CrawlOptions, onPage func(domain.CrawlPageEvent)) (int, error) {
	f.mu.Lock()
	f.gotOptions = opts
	f.mu.Unlock()
	return f.count, f.err
}

// fakeJobService is used by admin-server-side tests -- the HTTP client
// admin-server would otherwise use to reach crawl-server.
type fakeJobService struct {
	jobs    []domain.CrawlJobSummary
	listErr error
	job     domain.CrawlJob
	getErr  error

	cancelledID string
	cancelErr   error

	deleteEndedRemoved int
	deleteEndedErr     error
}

func (f *fakeJobService) ListCrawlJobs(_ context.Context) ([]domain.CrawlJobSummary, error) {
	return f.jobs, f.listErr
}

func (f *fakeJobService) GetCrawlJob(_ context.Context, _ string) (domain.CrawlJob, error) {
	return f.job, f.getErr
}

func (f *fakeJobService) CancelCrawlJob(_ context.Context, jobID string) error {
	f.cancelledID = jobID
	return f.cancelErr
}

func (f *fakeJobService) DeleteEndedCrawlJobs(_ context.Context) (int, error) {
	return f.deleteEndedRemoved, f.deleteEndedErr
}

// fakeHealthChecker is used by TestHandleHealthz_* -- a stand-in for the
// repository's real DB ping.
type fakeHealthChecker struct {
	err error
}

func (f *fakeHealthChecker) Ping(context.Context) error {
	return f.err
}

const (
	testAdminUser = "admin"
	testAdminPass = "test-password"
)

// authedHandler returns a Handler with an admin account configured, plus a
// valid session cookie from a real POST /login -- exercising the actual
// login flow rather than bypassing it.
func authedHandler(t *testing.T, search *fakeSearch, jobs ports.CrawlJobService) (*restapi.Handler, *http.Cookie) {
	t.Helper()
	h := restapi.New(restapi.Config{
		Search: search, Jobs: jobs,
		Users: testAdminUsersStore(),
	})

	body, _ := json.Marshal(map[string]string{"username": testAdminUser, "password": testAdminPass})
	req := httptest.NewRequest(http.MethodPost, "/login", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("expected a session cookie after login")
	}
	return h, cookies[0]
}

func TestHandleIndex_Success(t *testing.T) {
	h, cookie := authedHandler(t, &fakeSearch{}, nil)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("expected html content type, got %q", ct)
	}
	if !strings.Contains(rec.Body.String(), "<html") {
		t.Errorf("expected an HTML document, got: %s", rec.Body.String())
	}
}

func TestHandleIndex_Unauthenticated_Redirects(t *testing.T) {
	h := restapi.New(restapi.Config{Search: &fakeSearch{}, Users: testAdminUsersStore()})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 redirect, got %d", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/login?next=%2F" {
		t.Errorf("expected redirect to login with next=/, got %q", loc)
	}
}

func TestHandleIndex_HeadRequestAllowed(t *testing.T) {
	h, cookie := authedHandler(t, &fakeSearch{}, nil)
	req := httptest.NewRequest(http.MethodHead, "/", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("expected empty body for HEAD request, got %d bytes", rec.Body.Len())
	}
}

func TestHandleIndex_MethodNotAllowed(t *testing.T) {
	h, cookie := authedHandler(t, &fakeSearch{}, nil)
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected 405, got %d", rec.Code)
	}
}

func TestHandleIndex_UnknownPathStill404s(t *testing.T) {
	h, cookie := authedHandler(t, &fakeSearch{}, nil)
	req := httptest.NewRequest(http.MethodGet, "/nonexistent", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404 for unknown path, got %d", rec.Code)
	}
}

func TestHandleStyle_Success(t *testing.T) {
	h := restapi.New(restapi.Config{Search: &fakeSearch{}})
	req := httptest.NewRequest(http.MethodGet, "/style.css", nil)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/css; charset=utf-8" {
		t.Errorf("expected css content type, got %q", ct)
	}
	if rec.Body.Len() == 0 {
		t.Error("expected non-empty stylesheet body")
	}
}

func TestHandleStyle_MethodNotAllowed(t *testing.T) {
	h := restapi.New(restapi.Config{Search: &fakeSearch{}})
	req := httptest.NewRequest(http.MethodPost, "/style.css", nil)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected 405, got %d", rec.Code)
	}
}

func TestHandleStyle_HeadRequestAllowed(t *testing.T) {
	h := restapi.New(restapi.Config{Search: &fakeSearch{}})
	req := httptest.NewRequest(http.MethodHead, "/style.css", nil)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("expected empty body for HEAD request, got %d bytes", rec.Body.Len())
	}
}

func TestHandleAdminJS_Success(t *testing.T) {
	h := restapi.New(restapi.Config{Search: &fakeSearch{}})
	req := httptest.NewRequest(http.MethodGet, "/admin.js", nil)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/javascript; charset=utf-8" {
		t.Errorf("expected js content type, got %q", ct)
	}
	if rec.Body.Len() == 0 {
		t.Error("expected non-empty script body")
	}
}

func TestHandleAdminJS_HeadRequestAllowed(t *testing.T) {
	h := restapi.New(restapi.Config{Search: &fakeSearch{}})
	req := httptest.NewRequest(http.MethodHead, "/admin.js", nil)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("expected empty body for HEAD request, got %d bytes", rec.Body.Len())
	}
}

func TestHandleAdminJS_MethodNotAllowed(t *testing.T) {
	h := restapi.New(restapi.Config{Search: &fakeSearch{}})
	req := httptest.NewRequest(http.MethodPost, "/admin.js", nil)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected 405, got %d", rec.Code)
	}
}

func TestHandleSearch_Success(t *testing.T) {
	fs := &fakeSearch{results: []domain.SearchResult{{URL: "http://a", Score: 1}}}
	h, cookie := authedHandler(t, fs, nil)

	req := httptest.NewRequest(http.MethodGet, "/search?q=katzen&top_k=5", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if fs.gotQ != "katzen" || fs.gotOpts.TopK != 5 {
		t.Errorf("unexpected arguments to Search: %q %d", fs.gotQ, fs.gotOpts.TopK)
	}
}

func TestHandleSearch_Unauthenticated_Returns401(t *testing.T) {
	h := restapi.New(restapi.Config{Search: &fakeSearch{}, Users: testAdminUsersStore()})
	req := httptest.NewRequest(http.MethodGet, "/search?q=katzen", nil)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", rec.Code)
	}
}

// TestHandleSearch_NoInternalKeyConfigured_StillRequiresSession proves the
// default-off behavior of requireAuthAPIOrInternalKey is identical to
// plain requireAuthAPI: with InternalSearchAPIKey unset, no cookie/header
// still gets a plain 401, as before this bypass existed.
func TestHandleSearch_NoInternalKeyConfigured_StillRequiresSession(t *testing.T) {
	h := restapi.New(restapi.Config{Search: &fakeSearch{}, Users: testAdminUsersStore()})
	req := httptest.NewRequest(http.MethodGet, "/search?q=katzen", nil)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 when InternalSearchAPIKey is unset, got %d", rec.Code)
	}
	if rec.Body.String() != "authentication required\n" {
		t.Errorf("expected the exact unauthenticated error body, got %q", rec.Body.String())
	}
}

// TestHandleSearch_CorrectInternalKey_BypassesSession proves a trusted
// caller presenting the exact configured X-Internal-API-Key reaches
// handleSearch with no session cookie.
func TestHandleSearch_CorrectInternalKey_BypassesSession(t *testing.T) {
	fs := &fakeSearch{results: []domain.SearchResult{{URL: "http://a", Score: 1}}}
	h := restapi.New(restapi.Config{Search: fs, InternalSearchAPIKey: "s3cret-key"})

	req := httptest.NewRequest(http.MethodGet, "/search?q=katzen", nil)
	req.Header.Set("X-Internal-API-Key", "s3cret-key")
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with a correct internal key and no session, got %d: %s", rec.Code, rec.Body.String())
	}
	if fs.gotQ != "katzen" {
		t.Errorf("expected the bypassed request to reach handleSearch, got query %q", fs.gotQ)
	}
}

// TestHandleSearch_WrongInternalKey_StillRequiresSession proves a wrong
// X-Internal-API-Key doesn't fall through to the bypass -- still 401, not
// treated as an authenticated session.
func TestHandleSearch_WrongInternalKey_StillRequiresSession(t *testing.T) {
	h := restapi.New(restapi.Config{Search: &fakeSearch{}, InternalSearchAPIKey: "s3cret-key"})

	req := httptest.NewRequest(http.MethodGet, "/search?q=katzen", nil)
	req.Header.Set("X-Internal-API-Key", "wrong-key")
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 with a wrong internal key, got %d", rec.Code)
	}
}

// TestHandleSearch_ValidSessionWithInternalKeyConfigured_StillWorks proves
// configuring InternalSearchAPIKey doesn't disturb the normal
// session-cookie path.
func TestHandleSearch_ValidSessionWithInternalKeyConfigured_StillWorks(t *testing.T) {
	fs := &fakeSearch{results: []domain.SearchResult{{URL: "http://a", Score: 1}}}
	h := restapi.New(restapi.Config{
		Search: fs, Jobs: nil,
		Users:                testAdminUsersStore(),
		InternalSearchAPIKey: "s3cret-key",
	})

	body, _ := json.Marshal(map[string]string{"username": testAdminUser, "password": testAdminPass})
	loginReq := httptest.NewRequest(http.MethodPost, "/login", bytes.NewReader(body))
	loginRec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", loginRec.Code, loginRec.Body.String())
	}
	cookies := loginRec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("expected a session cookie after login")
	}

	req := httptest.NewRequest(http.MethodGet, "/search?q=katzen", nil)
	req.AddCookie(cookies[0])
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 via the normal session path, got %d: %s", rec.Code, rec.Body.String())
	}
	if fs.gotQ != "katzen" {
		t.Errorf("expected the session-authenticated request to reach handleSearch, got query %q", fs.gotQ)
	}
}

// TestHandleSearch_SurfacesCorrectedTerms verifies a fuzzy correction
// reaches the public /search JSON response, not a silently rewritten query.
func TestHandleSearch_SurfacesCorrectedTerms(t *testing.T) {
	fs := &fakeSearch{results: []domain.SearchResult{{
		URL: "http://a", Score: 1,
		CorrectedTerms: []domain.CorrectedTerm{{Original: "katzn", Corrected: "katzen"}},
	}}}
	h, cookie := authedHandler(t, fs, nil)

	req := httptest.NewRequest(http.MethodGet, "/search?q=katzn", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Results []struct {
			CorrectedTerms []struct {
				Original  string `json:"original"`
				Corrected string `json:"corrected"`
			} `json:"corrected_terms"`
		} `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if len(resp.Results) != 1 || len(resp.Results[0].CorrectedTerms) != 1 ||
		resp.Results[0].CorrectedTerms[0].Original != "katzn" || resp.Results[0].CorrectedTerms[0].Corrected != "katzen" {
		t.Errorf("expected corrected_terms katzn->katzen surfaced in the JSON response, got %+v", resp)
	}
}

func TestHandleSearch_DefaultTopK(t *testing.T) {
	fs := &fakeSearch{}
	h, cookie := authedHandler(t, fs, nil)
	req := httptest.NewRequest(http.MethodGet, "/search?q=katzen", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if fs.gotOpts.TopK != 5000 {
		t.Errorf("expected default top_k=5000, got %d", fs.gotOpts.TopK)
	}
}

func TestHandleSearch_DefaultSortIsRelevance(t *testing.T) {
	fs := &fakeSearch{}
	h, cookie := authedHandler(t, fs, nil)
	req := httptest.NewRequest(http.MethodGet, "/search?q=katzen", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if fs.gotOpts.Sort != ports.SortRelevance {
		t.Errorf("expected default sort=relevance, got %q", fs.gotOpts.Sort)
	}
}

func TestHandleSearch_SortRecencyPassesThrough(t *testing.T) {
	fs := &fakeSearch{}
	h, cookie := authedHandler(t, fs, nil)
	req := httptest.NewRequest(http.MethodGet, "/search?q=katzen&sort=recency", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if fs.gotOpts.Sort != ports.SortRecency {
		t.Errorf("expected sort=recency to pass through, got %q", fs.gotOpts.Sort)
	}
}

func TestHandleSearch_UnrecognizedSortFallsBackToRelevance(t *testing.T) {
	fs := &fakeSearch{}
	h, cookie := authedHandler(t, fs, nil)
	req := httptest.NewRequest(http.MethodGet, "/search?q=katzen&sort=bogus", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if fs.gotOpts.Sort != ports.SortRelevance {
		t.Errorf("expected an unrecognized sort value to fall back to relevance, got %q", fs.gotOpts.Sort)
	}
}

func TestHandleSearch_AbsentSemanticParamLeavesProviderWeightsNil(t *testing.T) {
	fs := &fakeSearch{}
	h, cookie := authedHandler(t, fs, nil)
	req := httptest.NewRequest(http.MethodGet, "/search?q=katzen", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if fs.gotOpts.ProviderWeights != nil {
		t.Errorf("expected no ?semantic= param to leave ProviderWeights nil (admin default used), got %+v", fs.gotOpts.ProviderWeights)
	}
}

func TestHandleSearch_SemanticParamParsesWeightedPairs(t *testing.T) {
	fs := &fakeSearch{}
	h, cookie := authedHandler(t, fs, nil)
	req := httptest.NewRequest(http.MethodGet, "/search?q=katzen&semantic=hash:0.3,ionos:0.7", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	want := map[string]float64{"hash": 0.3, "ionos": 0.7}
	if !reflect.DeepEqual(fs.gotOpts.ProviderWeights, want) {
		t.Errorf("expected ProviderWeights %+v, got %+v", want, fs.gotOpts.ProviderWeights)
	}
}

func TestHandleSearch_SemanticParamBareProviderDefaultsToWeightOne(t *testing.T) {
	fs := &fakeSearch{}
	h, cookie := authedHandler(t, fs, nil)
	req := httptest.NewRequest(http.MethodGet, "/search?q=katzen&semantic=ionos", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	want := map[string]float64{"ionos": 1}
	if !reflect.DeepEqual(fs.gotOpts.ProviderWeights, want) {
		t.Errorf("expected a bare provider to default to weight 1, got %+v", fs.gotOpts.ProviderWeights)
	}
}

func TestHandleSearch_SemanticParamSkipsMalformedEntriesIndividually(t *testing.T) {
	fs := &fakeSearch{}
	h, cookie := authedHandler(t, fs, nil)
	req := httptest.NewRequest(http.MethodGet, "/search?q=katzen&semantic=hash:not-a-number,:0.5,,ionos:0.7", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected malformed entries to be skipped rather than 400, got %d: %s", rec.Code, rec.Body.String())
	}
	want := map[string]float64{"ionos": 0.7}
	if !reflect.DeepEqual(fs.gotOpts.ProviderWeights, want) {
		t.Errorf("expected only the well-formed pair to survive, got %+v", fs.gotOpts.ProviderWeights)
	}
}

func TestHandleSearch_MethodNotAllowed(t *testing.T) {
	h, cookie := authedHandler(t, &fakeSearch{}, nil)
	req := httptest.NewRequest(http.MethodPost, "/search", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected 405, got %d", rec.Code)
	}
}

func TestHandleSearch_ServiceError(t *testing.T) {
	fs := &fakeSearch{err: errors.New("invalid request")}
	h, cookie := authedHandler(t, fs, nil)
	req := httptest.NewRequest(http.MethodGet, "/search?q=", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rec.Code)
	}
}

func TestHandleHealthz_SearchServer_HealthyByDefault(t *testing.T) {
	h := restapi.New(restapi.Config{Search: &fakeSearch{}})
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if resp.Status != "ok" {
		t.Errorf(`expected status "ok", got %q`, resp.Status)
	}
}

func TestHandleHealthz_SearchServer_UnhealthyWhenDBPingFails(t *testing.T) {
	h := restapi.New(restapi.Config{Search: &fakeSearch{}, Health: &fakeHealthChecker{err: errors.New("db unreachable")}})
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleHealthz_SearchServer_HealthyWhenDBPingSucceeds(t *testing.T) {
	h := restapi.New(restapi.Config{Search: &fakeSearch{}, Health: &fakeHealthChecker{}})
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleHealthz_AdminServer_Unauthenticated(t *testing.T) {
	h := restapi.New(restapi.Config{Search: &fakeSearch{}, Users: testAdminUsersStore()})
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected /healthz to bypass admin auth entirely, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleHealthz_AdminServer_UnhealthyWhenDBPingFails(t *testing.T) {
	h := restapi.New(restapi.Config{
		Search: &fakeSearch{}, Users: testAdminUsersStore(),
		Health: &fakeHealthChecker{err: errors.New("db unreachable")},
	})
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleHealthz_MethodNotAllowed(t *testing.T) {
	h := restapi.New(restapi.Config{Search: &fakeSearch{}})
	req := httptest.NewRequest(http.MethodPost, "/healthz", nil)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected 405, got %d", rec.Code)
	}
}

func TestHandleAdminCrawlPage_Unauthenticated_Redirects(t *testing.T) {
	h := restapi.New(restapi.Config{Search: &fakeSearch{}, Users: testAdminUsersStore()})
	req := httptest.NewRequest(http.MethodGet, "/admin/crawl", nil)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 redirect, got %d", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/login?next=%2Fadmin%2Fcrawl" {
		t.Errorf("expected redirect to login with next=/admin/crawl, got %q", loc)
	}
}

func TestHandleAdminCrawlPage_NoAdminConfigured_AlwaysUnauthenticated(t *testing.T) {
	h := restapi.New(restapi.Config{Search: &fakeSearch{}})
	req := httptest.NewRequest(http.MethodGet, "/admin/crawl", nil)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Errorf("expected redirect to login when no admin account is configured, got %d", rec.Code)
	}
}

func TestHandleAdminCrawlPage_GetServesPage(t *testing.T) {
	h, cookie := authedHandler(t, &fakeSearch{}, &fakeJobService{})
	req := httptest.NewRequest(http.MethodGet, "/admin/crawl", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("expected html content type, got %q", ct)
	}
	if !strings.Contains(rec.Body.String(), "crawl-form") {
		t.Errorf("expected the crawl form in the page, got: %s", rec.Body.String())
	}
}

func TestHandleAdminCrawlPage_HeadServesNoBody(t *testing.T) {
	h, cookie := authedHandler(t, &fakeSearch{}, &fakeJobService{})
	req := httptest.NewRequest(http.MethodHead, "/admin/crawl", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("expected empty body for HEAD request, got %d bytes", rec.Body.Len())
	}
}

func TestHandleAdminCrawlPage_MethodNotAllowed(t *testing.T) {
	h, cookie := authedHandler(t, &fakeSearch{}, &fakeJobService{})
	req := httptest.NewRequest(http.MethodPut, "/admin/crawl", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected 405, got %d", rec.Code)
	}
}

func TestHandleAdminCrawlJobs_Success(t *testing.T) {
	fj := &fakeJobService{jobs: []domain.CrawlJobSummary{
		{ID: "job-1", Status: domain.CrawlJobDone, PagesCrawled: 2},
		{ID: "job-2", Status: domain.CrawlJobRunning},
	}}
	h, cookie := authedHandler(t, &fakeSearch{}, fj)
	req := httptest.NewRequest(http.MethodGet, "/admin/api/crawl/jobs", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var jobs []domain.CrawlJobSummary
	if err := json.Unmarshal(rec.Body.Bytes(), &jobs); err != nil {
		t.Fatalf("decoding jobs list: %v", err)
	}
	if len(jobs) != 2 {
		t.Errorf("expected 2 jobs, got %d", len(jobs))
	}
}

func TestHandleAdminCrawlJobs_ServiceError(t *testing.T) {
	fj := &fakeJobService{listErr: errors.New("boom")}
	h, cookie := authedHandler(t, &fakeSearch{}, fj)
	req := httptest.NewRequest(http.MethodGet, "/admin/api/crawl/jobs", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("expected 500, got %d", rec.Code)
	}
}

func TestHandleAdminCrawlJobs_MethodNotAllowed(t *testing.T) {
	h, cookie := authedHandler(t, &fakeSearch{}, &fakeJobService{})
	req := httptest.NewRequest(http.MethodPost, "/admin/api/crawl/jobs", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected 405, got %d", rec.Code)
	}
}

func TestHandleAdminCrawlJob_Success(t *testing.T) {
	fj := &fakeJobService{job: domain.CrawlJob{
		ID: "job-1", Status: domain.CrawlJobDone,
		Pages: []domain.CrawlPageEvent{{URL: "http://a", Status: domain.CrawlPageIndexed}},
	}}
	h, cookie := authedHandler(t, &fakeSearch{}, fj)
	req := httptest.NewRequest(http.MethodGet, "/admin/api/crawl/jobs/job-1", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var job domain.CrawlJob
	if err := json.Unmarshal(rec.Body.Bytes(), &job); err != nil {
		t.Fatalf("decoding job: %v", err)
	}
	if job.ID != "job-1" || len(job.Pages) != 1 {
		t.Errorf("unexpected job detail: %+v", job)
	}
}

func TestHandleAdminCrawlJob_NotFound(t *testing.T) {
	fj := &fakeJobService{getErr: ports.ErrCrawlJobNotFound}
	h, cookie := authedHandler(t, &fakeSearch{}, fj)
	req := httptest.NewRequest(http.MethodGet, "/admin/api/crawl/jobs/missing", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rec.Code)
	}
}

func TestHandleAdminCrawlJob_NotConfigured(t *testing.T) {
	h, cookie := authedHandler(t, &fakeSearch{}, nil)
	req := httptest.NewRequest(http.MethodGet, "/admin/api/crawl/jobs/job-1", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("expected 503, got %d", rec.Code)
	}
}

func TestHandleAdminCrawlJob_ServiceError(t *testing.T) {
	fj := &fakeJobService{getErr: errors.New("boom")}
	h, cookie := authedHandler(t, &fakeSearch{}, fj)
	req := httptest.NewRequest(http.MethodGet, "/admin/api/crawl/jobs/job-1", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("expected 500, got %d", rec.Code)
	}
}

func TestHandleAdminCancelCrawlJob_Success(t *testing.T) {
	fj := &fakeJobService{}
	h, cookie := authedHandler(t, &fakeSearch{}, fj)
	req := httptest.NewRequest(http.MethodPost, "/admin/api/crawl/jobs/job-1/cancel", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if fj.cancelledID != "job-1" {
		t.Errorf("expected CancelCrawlJob called with job-1, got %q", fj.cancelledID)
	}
}

func TestHandleAdminCancelCrawlJob_NotFound(t *testing.T) {
	fj := &fakeJobService{cancelErr: ports.ErrCrawlJobNotFound}
	h, cookie := authedHandler(t, &fakeSearch{}, fj)
	req := httptest.NewRequest(http.MethodPost, "/admin/api/crawl/jobs/missing/cancel", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rec.Code)
	}
}

func TestHandleAdminCancelCrawlJob_NotRunning(t *testing.T) {
	fj := &fakeJobService{cancelErr: ports.ErrCrawlJobNotRunning}
	h, cookie := authedHandler(t, &fakeSearch{}, fj)
	req := httptest.NewRequest(http.MethodPost, "/admin/api/crawl/jobs/job-1/cancel", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Errorf("expected 409, got %d", rec.Code)
	}
}

func TestHandleAdminCancelCrawlJob_ServiceError(t *testing.T) {
	fj := &fakeJobService{cancelErr: errors.New("boom")}
	h, cookie := authedHandler(t, &fakeSearch{}, fj)
	req := httptest.NewRequest(http.MethodPost, "/admin/api/crawl/jobs/job-1/cancel", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("expected 500, got %d", rec.Code)
	}
}

func TestHandleAdminCancelCrawlJob_NotConfigured(t *testing.T) {
	h, cookie := authedHandler(t, &fakeSearch{}, nil)
	req := httptest.NewRequest(http.MethodPost, "/admin/api/crawl/jobs/job-1/cancel", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("expected 503, got %d", rec.Code)
	}
}

func TestHandleAdminClearEndedCrawlJobs_Success(t *testing.T) {
	fj := &fakeJobService{deleteEndedRemoved: 4}
	h, cookie := authedHandler(t, &fakeSearch{}, fj)
	req := httptest.NewRequest(http.MethodDelete, "/admin/api/crawl/jobs", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Removed int `json:"removed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if resp.Removed != 4 {
		t.Errorf("expected removed=4, got %d", resp.Removed)
	}
}

func TestHandleAdminClearEndedCrawlJobs_ServiceError(t *testing.T) {
	fj := &fakeJobService{deleteEndedErr: errors.New("boom")}
	h, cookie := authedHandler(t, &fakeSearch{}, fj)
	req := httptest.NewRequest(http.MethodDelete, "/admin/api/crawl/jobs", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("expected 500, got %d", rec.Code)
	}
}

func TestHandleAdminClearEndedCrawlJobs_NotConfigured(t *testing.T) {
	h, cookie := authedHandler(t, &fakeSearch{}, nil)
	req := httptest.NewRequest(http.MethodDelete, "/admin/api/crawl/jobs", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("expected 503, got %d", rec.Code)
	}
}

func TestHandleAdminClearEndedCrawlJobs_MethodNotAllowed(t *testing.T) {
	h, cookie := authedHandler(t, &fakeSearch{}, &fakeJobService{})
	req := httptest.NewRequest(http.MethodPut, "/admin/api/crawl/jobs", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected 405, got %d", rec.Code)
	}
}

func TestRoutesSearch_SetsSecurityHeaders(t *testing.T) {
	h := restapi.New(restapi.Config{Search: &fakeSearch{}})
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)

	for header, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "same-origin",
	} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s: expected %q, got %q", header, want, got)
		}
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
		t.Errorf("expected a default-src 'self' CSP, got %q", csp)
	}
}

func TestRoutesAdmin_SetsSecurityHeaders(t *testing.T) {
	h, _ := authedHandler(t, &fakeSearch{}, nil)
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)

	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
		t.Errorf("expected a default-src 'self' CSP, got %q", csp)
	}
	if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("X-Frame-Options: expected DENY, got %q", got)
	}
}

// TestHandleStaticAdminJS_ServesEveryRegisteredJSFile is one shared test
// for every admin_*.js/index.js/login.js route -- each handler is a
// one-line serveStatic(w, r, jsContentType, <embedded>) wrapper (see
// handler.go's own long run of them), so asserting the same "200,
// text/javascript" shape per path here is more honest than 20+ near-
// identical copy-pasted TestHandleXJS_Success functions would be (and
// avoids the exact go:S1192/duplicated-test-function smell SonarCloud
// already flagged elsewhere in this repo). Unauthenticated on purpose:
// none of these routes are wrapped in requireAdminAuthPage/AuthAPI --
// they're public static assets, gated only by nginx's own path-prefix
// routing in a real deployment (see packaging/nginx/README.md).
func TestHandleStaticAdminJS_ServesEveryRegisteredJSFile(t *testing.T) {
	h := restapi.New(restapi.Config{})

	assertServesJS := func(t *testing.T, mux http.Handler, path string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("expected 200, got %d", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "text/javascript; charset=utf-8" {
			t.Errorf("expected text/javascript, got %q", ct)
		}
		if rec.Body.Len() == 0 {
			t.Errorf("expected a non-empty body")
		}
	}

	// /index.js is search-server's own route; every other admin_*.js/
	// login.js lives on RoutesAdmin (see handler.go) -- both are public,
	// unauthenticated static assets either way (see this test's own doc
	// comment above).
	t.Run("/index.js", func(t *testing.T) { assertServesJS(t, h.RoutesSearch(), "/index.js") })

	adminJSPaths := []string{
		"/login.js",
		"/admin_page.js", "/admin_documents.js", "/admin_domain.js",
		"/admin_vocabulary_term.js", "/admin_crawl.js", "/admin_schedule.js",
		"/admin_jobs.js", "/admin_settings.js", "/admin_chat_settings.js",
		"/admin_mcp_servers.js", "/admin_mcp_server.js", "/admin_agents.js",
		"/admin_agent.js", "/admin_search.js", "/admin_search_result.js",
		"/admin_pagerank.js", "/admin_embeddings.js", "/admin_embedding_endpoints.js",
		"/admin_embedding_endpoint.js", "/admin_database.js", "/admin_content_dedup.js",
		"/admin_search_index.js",
	}
	for _, path := range adminJSPaths {
		t.Run(path, func(t *testing.T) { assertServesJS(t, h.RoutesAdmin(), path) })
	}
}

// TestHandleStaticAdminPage_ServesEveryRegisteredHTMLShell mirrors
// TestHandleStaticAdminJS_ServesEveryRegisteredJSFile for the admin-only
// static HTML shells (each just serveStatic(w, r, contentTypeHTML,
// <embedded>), the client-side JS above then fetching real data) -- these
// ARE behind requireAdminAuthPage, hence the admin session.
func TestHandleStaticAdminPage_ServesEveryRegisteredHTMLShell(t *testing.T) {
	h, cookie := adminAuthedHandlerFromConfig(t, restapi.Config{})
	paths := []string{
		"/admin/chat/settings", "/admin/mcp-servers", "/admin/mcp-servers/some-id",
		"/admin/agents", "/admin/agents/some-id", "/admin/content_dedup", "/admin/search-index",
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.AddCookie(cookie)
			rec := httptest.NewRecorder()
			h.RoutesAdmin().ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Errorf("expected 200, got %d", rec.Code)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
				t.Errorf("expected text/html, got %q", ct)
			}
			if rec.Body.Len() == 0 {
				t.Errorf("expected a non-empty body")
			}
		})
	}
}

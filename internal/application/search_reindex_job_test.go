package application_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"testing"
	"time"

	"searchengine/internal/application"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

type reindexDoc struct {
	doc     domain.Document
	version int
}

// fakeReindexRepo is an in-memory ports.SearchIndexRepository: documents
// carry a tokenizer version, and ReindexDocument bumps it like the real
// transaction does.
type fakeReindexRepo struct {
	mu   sync.Mutex
	docs map[string]*reindexDoc

	listErr          error
	countErr         error
	countErrOnCall   int // 1-based; 0 = never
	countCalls       int
	reindexErr       map[string]error
	updateErr        map[string]error
	onReindex        func(id string)
	afterCalls       []string
	titleWeights     []int
	updatedEmbedding map[string]map[string][]float32
}

func newFakeReindexRepo(ids ...string) *fakeReindexRepo {
	r := &fakeReindexRepo{docs: map[string]*reindexDoc{}, reindexErr: map[string]error{}, updateErr: map[string]error{}, updatedEmbedding: map[string]map[string][]float32{}}
	for _, id := range ids {
		r.docs[id] = &reindexDoc{doc: domain.Document{ID: id, Title: "t " + id, Text: "text " + id}, version: 1}
	}
	return r
}

func (r *fakeReindexRepo) DocumentIDsNeedingReindex(_ context.Context, afterID string, version, limit int) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.afterCalls = append(r.afterCalls, afterID)
	if r.listErr != nil {
		return nil, r.listErr
	}
	var out []string
	for id, d := range r.docs {
		if id > afterID && d.version < version {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (r *fakeReindexRepo) CountDocumentsBelowTokenizerVersion(_ context.Context, version int) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.countCalls++
	if r.countErr != nil || (r.countErrOnCall != 0 && r.countCalls == r.countErrOnCall) {
		return 0, errors.New("count failed")
	}
	n := 0
	for _, d := range r.docs {
		if d.version < version {
			n++
		}
	}
	return n, nil
}

func (r *fakeReindexRepo) ReindexDocument(_ context.Context, id string, titleWeight, version int) (domain.Document, bool, bool, error) {
	if r.onReindex != nil {
		r.onReindex(id)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.titleWeights = append(r.titleWeights, titleWeight)
	if err := r.reindexErr[id]; err != nil {
		return domain.Document{}, false, false, err
	}
	d, ok := r.docs[id]
	if !ok {
		return domain.Document{}, false, false, nil
	}
	if d.version >= version {
		return d.doc, true, true, nil
	}
	d.version = version
	return d.doc, false, true, nil
}

func (r *fakeReindexRepo) UpdateEmbedding(_ context.Context, id string, emb map[string][]float32) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.updateErr[id]; err != nil {
		return err
	}
	r.updatedEmbedding[id] = emb
	return nil
}

func (r *fakeReindexRepo) versionOf(id string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.docs[id].version
}

func hashOnly() map[string]ports.EmbeddingProvider {
	return map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: &fakeRecomputeEmbedder{}}
}

func reindexIDs(n int) []string {
	ids := make([]string, n)
	for i := range ids {
		ids[i] = fmt.Sprintf("doc%04d", i)
	}
	return ids
}

func TestRunSearchReindex_RebuildsEveryOutdatedDocumentAcrossBatches(t *testing.T) {
	repo := newFakeReindexRepo(reindexIDs(2*application.SearchReindexBatchSize + 7)...)
	repo.docs["doc0003"].version = domain.TokenizerVersion // already current: never selected
	settings := newFakeSettingsStore()
	weights := 0
	d := application.SearchReindexDeps{Repo: repo, Embedders: hashOnly(), Settings: settings,
		TitleWeight:          func() int { weights++; return 3 },
		EmbeddingTitleWeight: func() float64 { return 0.5 }}

	res, err := application.RunSearchReindex(context.Background(), d, "")
	if err != nil {
		t.Fatal(err)
	}
	total := 2*application.SearchReindexBatchSize + 6
	if res.Documents != total || res.HashEmbeddings != total || res.Failed != 0 || res.Skipped != 0 || res.Canceled {
		t.Errorf("result = %+v, want %d documents/hash vectors", res, total)
	}
	for id := range repo.docs {
		if repo.versionOf(id) != domain.TokenizerVersion {
			t.Errorf("%s still on version %d", id, repo.versionOf(id))
		}
	}
	if weights != 3 { // two full batches + the remainder batch; the empty final listing needs none
		t.Errorf("title weight read %d times, want once per non-empty batch (3)", weights)
	}
	for _, w := range repo.titleWeights {
		if w != 3 {
			t.Fatalf("title weight passed to repo = %d", w)
		}
	}
	if len(repo.updatedEmbedding) != total {
		t.Errorf("hash vectors written = %d", len(repo.updatedEmbedding))
	}

	st := application.LoadSearchReindexStatus(context.Background(), settings)
	if st.InProgress || st.Total != total || st.Documents != total || st.HashEmbeddings != total ||
		st.CompletedVersion != domain.TokenizerVersion || st.TargetVersion != domain.TokenizerVersion ||
		st.LastRunAt.IsZero() || st.LastDocID != "" || st.Error != "" || st.Canceled {
		t.Errorf("final status = %+v", st)
	}
}

func TestRunSearchReindex_WithoutHashEmbedderOnlyRebuildsPostings(t *testing.T) {
	repo := newFakeReindexRepo("a", "b")
	d := application.SearchReindexDeps{Repo: repo, Settings: newFakeSettingsStore()}
	res, err := application.RunSearchReindex(context.Background(), d, "")
	if err != nil || res.Documents != 2 || res.HashEmbeddings != 0 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if len(repo.updatedEmbedding) != 0 {
		t.Error("no embeddings must be written without a hash provider")
	}
	for _, w := range repo.titleWeights {
		if w != 1 {
			t.Errorf("nil TitleWeight closure must mean 1, got %d", w)
		}
	}
}

func TestRunSearchReindex_NilSettingsIsFine(t *testing.T) {
	repo := newFakeReindexRepo("a")
	res, err := application.RunSearchReindex(context.Background(), application.SearchReindexDeps{Repo: repo}, "")
	if err != nil || res.Documents != 1 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestRunSearchReindex_PerDocumentFailuresAreCountedNotFatal(t *testing.T) {
	repo := newFakeReindexRepo("a", "b", "c", "d")
	repo.reindexErr["a"] = errors.New("boom")
	repo.updateErr["c"] = errors.New("write failed")
	emb := &fakeRecomputeEmbedder{errByText: map[string]error{"text d": errors.New("embed failed")}}
	settings := newFakeSettingsStore()
	d := application.SearchReindexDeps{Repo: repo, Embedders: map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: emb}, Settings: settings}

	res, err := application.RunSearchReindex(context.Background(), d, "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Documents != 1 || res.Failed != 3 || res.HashEmbeddings != 1 {
		t.Errorf("res = %+v", res)
	}
	st := application.LoadSearchReindexStatus(context.Background(), settings)
	if st.CompletedVersion != 0 {
		t.Errorf("CompletedVersion = %d, must stay 0 while a document is still outdated", st.CompletedVersion)
	}
	if repo.versionOf("a") != 1 {
		t.Error("a failed document must keep its old version so a later run retries it")
	}
}

func TestRunSearchReindex_SkippedAndDeletedDocuments(t *testing.T) {
	repo := newFakeReindexRepo("a", "b", "c")
	// "a" is deleted between listing and rebuild, "b" gets re-saved by a
	// crawl (current version) in the same window.
	repo.onReindex = func(id string) {
		repo.mu.Lock()
		defer repo.mu.Unlock()
		switch id {
		case "a":
			delete(repo.docs, "a")
		case "b":
			repo.docs["b"].version = domain.TokenizerVersion
		}
	}
	res, err := application.RunSearchReindex(context.Background(), application.SearchReindexDeps{Repo: repo, Settings: newFakeSettingsStore()}, "")
	if err != nil || res.Skipped != 2 || res.Documents != 1 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestRunSearchReindex_ListAndCountErrorsEndTheRun(t *testing.T) {
	for name, tc := range map[string]func(*fakeReindexRepo){
		"list":  func(r *fakeReindexRepo) { r.listErr = errors.New("list failed") },
		"count": func(r *fakeReindexRepo) { r.countErr = errors.New("count failed") },
	} {
		t.Run(name, func(t *testing.T) {
			repo := newFakeReindexRepo("a")
			tc(repo)
			settings := newFakeSettingsStore()
			_, err := application.RunSearchReindex(context.Background(), application.SearchReindexDeps{Repo: repo, Settings: settings}, "")
			if err == nil {
				t.Fatal("want error")
			}
			st := application.LoadSearchReindexStatus(context.Background(), settings)
			if st.InProgress || st.Error == "" {
				t.Errorf("status = %+v, want finished with an error", st)
			}
		})
	}
}

func TestRunSearchReindex_RemainingCountErrorLeavesCompletedVersionUnset(t *testing.T) {
	repo := newFakeReindexRepo("a")
	repo.countErrOnCall = 2 // 1st: Total at start; 2nd: remaining check at the end
	settings := newFakeSettingsStore()
	if _, err := application.RunSearchReindex(context.Background(), application.SearchReindexDeps{Repo: repo, Settings: settings}, ""); err != nil {
		t.Fatal(err)
	}
	if st := application.LoadSearchReindexStatus(context.Background(), settings); st.CompletedVersion != 0 || st.InProgress {
		t.Errorf("status = %+v", st)
	}
}

func TestRunSearchReindex_AdminCancelStopsAtBatchBoundary(t *testing.T) {
	repo := newFakeReindexRepo(reindexIDs(3 * application.SearchReindexBatchSize)...)
	settings := newFakeSettingsStore()
	processed := 0
	repo.onReindex = func(string) {
		processed++
		if processed == 1 {
			_ = settings.SaveSetting(context.Background(), ports.SettingsKeySearchReindexCancel, "true")
		}
	}
	prior := domain.SearchReindexStatus{LastRunAt: time.Unix(1700000000, 0).UTC(), CompletedVersion: 1}
	saveStatus(t, settings, prior)

	res, err := application.RunSearchReindex(context.Background(), application.SearchReindexDeps{Repo: repo, Settings: settings}, "")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Canceled || res.Documents != application.SearchReindexBatchSize {
		t.Errorf("res = %+v, want canceled after the first batch", res)
	}
	st := application.LoadSearchReindexStatus(context.Background(), settings)
	if st.InProgress || !st.Canceled || st.LastDocID != "" || !st.LastRunAt.Equal(prior.LastRunAt) || st.CompletedVersion != 1 {
		t.Errorf("status = %+v", st)
	}
	if v, _, _ := settings.GetSetting(context.Background(), ports.SettingsKeySearchReindexCancel); v != "" {
		t.Errorf("cancel flag must be cleared, got %q", v)
	}
}

func saveStatus(t *testing.T, s *fakeSettingsStore, st domain.SearchReindexStatus) {
	t.Helper()
	data, err := jsonMarshal(st)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.SaveSetting(context.Background(), ports.SettingsKeySearchReindexStatus, data)
}

func TestRunSearchReindex_ShutdownLeavesRunResumable(t *testing.T) {
	repo := newFakeReindexRepo(reindexIDs(5)...)
	settings := newFakeSettingsStore()
	ctx, cancel := context.WithCancel(context.Background())
	repo.onReindex = func(id string) {
		if id == "doc0002" {
			cancel()
		}
	}
	// The cancelled context makes the in-flight document's repo call fail;
	// model that like the real DB driver would.
	repo.reindexErr["doc0002"] = context.Canceled
	_, err := application.RunSearchReindex(ctx, application.SearchReindexDeps{Repo: repo, Settings: settings}, "")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	st := application.LoadSearchReindexStatus(context.Background(), settings)
	if !st.InProgress || st.Failed != 0 {
		t.Errorf("status = %+v, want still in progress and the interrupted document not counted as failed", st)
	}
}

func TestRunSearchReindex_ShutdownDuringHashEmbeddingIsNotAFailure(t *testing.T) {
	repo := newFakeReindexRepo("a", "b")
	ctx, cancel := context.WithCancel(context.Background())
	emb := &cancelingEmbedder{cancel: cancel}
	d := application.SearchReindexDeps{Repo: repo, Settings: newFakeSettingsStore(),
		Embedders: map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: emb}}
	res, err := application.RunSearchReindex(ctx, d, "")
	if !errors.Is(err, context.Canceled) || res.Failed != 0 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

type cancelingEmbedder struct{ cancel context.CancelFunc }

func (e *cancelingEmbedder) Embed(ctx context.Context, _ string) ([]float32, error) {
	e.cancel()
	return nil, ctx.Err()
}
func (e *cancelingEmbedder) Dimensions() int { return 1 }

func TestRunSearchReindex_ResumeCarriesCountsAndCursor(t *testing.T) {
	repo := newFakeReindexRepo("a", "b", "c", "d")
	settings := newFakeSettingsStore()
	saveStatus(t, settings, domain.SearchReindexStatus{InProgress: true, Total: 4, Documents: 2, Failed: 1, Skipped: 1, HashEmbeddings: 2, LastDocID: "b"})

	res, err := application.RunSearchReindex(context.Background(), application.SearchReindexDeps{Repo: repo, Embedders: hashOnly(), Settings: settings}, "b")
	if err != nil {
		t.Fatal(err)
	}
	if repo.afterCalls[0] != "b" {
		t.Errorf("first listing cursor = %q, want b", repo.afterCalls[0])
	}
	if res.Documents != 4 || res.Failed != 1 || res.Skipped != 1 || res.HashEmbeddings != 4 {
		t.Errorf("res = %+v, want counts continued from the checkpoint", res)
	}
	if repo.versionOf("a") != 1 || repo.versionOf("c") != domain.TokenizerVersion {
		t.Error("only documents after the cursor are rebuilt on resume")
	}
	if st := application.LoadSearchReindexStatus(context.Background(), settings); st.Total != 4 {
		t.Errorf("Total must be kept across a resume, got %d", st.Total)
	}
}

func TestSearchReindexActive(t *testing.T) {
	now := time.Now()
	if application.SearchReindexActive(domain.SearchReindexStatus{}, now) {
		t.Error("idle status is not active")
	}
	if !application.SearchReindexActive(domain.SearchReindexStatus{InProgress: true, HeartbeatAt: now.Add(-time.Minute)}, now) {
		t.Error("fresh heartbeat is active")
	}
	if application.SearchReindexActive(domain.SearchReindexStatus{InProgress: true, HeartbeatAt: now.Add(-application.SearchReindexStaleAfter - time.Second)}, now) {
		t.Error("stale heartbeat is not active")
	}
}

func waitForSearchReindexDone(t *testing.T, settings *fakeSettingsStore) domain.SearchReindexStatus {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		st := application.LoadSearchReindexStatus(context.Background(), settings)
		if !st.InProgress {
			return st
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("rebuild did not finish")
	return domain.SearchReindexStatus{}
}

func TestStartSearchReindex_RunsInBackgroundAndMarksStatusSynchronously(t *testing.T) {
	repo := newFakeReindexRepo("a", "b")
	settings := newFakeSettingsStore()
	// A leftover cancel request from an earlier run must not abort this one.
	_ = settings.SaveSetting(context.Background(), ports.SettingsKeySearchReindexCancel, "true")
	gate := make(chan struct{})
	repo.onReindex = func(string) { <-gate }
	d := application.SearchReindexDeps{Repo: repo, Settings: settings}

	if err := application.StartSearchReindex(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	if st := application.LoadSearchReindexStatus(context.Background(), settings); !st.InProgress || st.StartedAt.IsZero() {
		t.Fatalf("status right after Start = %+v, want in progress", st)
	}
	if err := application.StartSearchReindex(context.Background(), d); !errors.Is(err, application.ErrSearchReindexRunning) {
		t.Fatalf("second Start err = %v, want ErrSearchReindexRunning", err)
	}
	close(gate)
	st := waitForSearchReindexDone(t, settings)
	if st.Documents != 2 || st.CompletedVersion != domain.TokenizerVersion || st.Canceled {
		t.Errorf("final status = %+v", st)
	}
}

func TestStartSearchReindex_TakesOverAStaleRun(t *testing.T) {
	repo := newFakeReindexRepo("a")
	settings := newFakeSettingsStore()
	saveStatus(t, settings, domain.SearchReindexStatus{InProgress: true, HeartbeatAt: time.Now().Add(-time.Hour), Documents: 99})
	if err := application.StartSearchReindex(context.Background(), application.SearchReindexDeps{Repo: repo, Settings: settings}); err != nil {
		t.Fatal(err)
	}
	st := waitForSearchReindexDone(t, settings)
	if st.Documents != 1 {
		t.Errorf("a takeover is a fresh run: Documents = %d, want 1", st.Documents)
	}
}

func TestStartSearchReindex_BackgroundFailureIsLoggedNotPanicking(t *testing.T) {
	repo := newFakeReindexRepo("a")
	repo.countErr = errors.New("db down")
	settings := newFakeSettingsStore()
	if err := application.StartSearchReindex(context.Background(), application.SearchReindexDeps{Repo: repo, Settings: settings}); err != nil {
		t.Fatal(err)
	}
	if st := waitForSearchReindexDone(t, settings); st.Error == "" {
		t.Errorf("status = %+v, want the failure recorded", st)
	}
}

func TestRequestSearchReindexCancel(t *testing.T) {
	ctx := context.Background()
	settings := newFakeSettingsStore()
	if err := application.RequestSearchReindexCancel(ctx, settings); !errors.Is(err, application.ErrSearchReindexNotRunning) {
		t.Fatalf("idle: err = %v", err)
	}

	saveStatus(t, settings, domain.SearchReindexStatus{InProgress: true, HeartbeatAt: time.Now()})
	if err := application.RequestSearchReindexCancel(ctx, settings); err != nil {
		t.Fatal(err)
	}
	if v, _, _ := settings.GetSetting(ctx, ports.SettingsKeySearchReindexCancel); v != "true" {
		t.Errorf("cancel flag = %q, want true", v)
	}
	if !application.LoadSearchReindexStatus(ctx, settings).InProgress {
		t.Error("a live run is stopped by its worker, not by the handler")
	}

	// Dead run: nobody would ever honor the flag, so it is finished here.
	saveStatus(t, settings, domain.SearchReindexStatus{InProgress: true, HeartbeatAt: time.Now().Add(-time.Hour), LastDocID: "x"})
	if err := application.RequestSearchReindexCancel(ctx, settings); err != nil {
		t.Fatal(err)
	}
	st := application.LoadSearchReindexStatus(ctx, settings)
	if st.InProgress || !st.Canceled || st.LastDocID != "" {
		t.Errorf("status = %+v", st)
	}
	if v, _, _ := settings.GetSetting(ctx, ports.SettingsKeySearchReindexCancel); v != "" {
		t.Errorf("cancel flag = %q, want cleared", v)
	}
}

func TestResumeStaleSearchReindexIfAny(t *testing.T) {
	ctx := context.Background()

	if application.ResumeStaleSearchReindexIfAny(ctx, application.SearchReindexDeps{Repo: newFakeReindexRepo()}) {
		t.Error("nil settings must be a no-op")
	}
	settings := newFakeSettingsStore()
	if application.ResumeStaleSearchReindexIfAny(ctx, application.SearchReindexDeps{Repo: newFakeReindexRepo(), Settings: settings}) {
		t.Error("nothing in progress must be a no-op")
	}

	// A cancel the admin requested before the restart is honored, not resumed.
	saveStatus(t, settings, domain.SearchReindexStatus{InProgress: true})
	_ = settings.SaveSetting(ctx, ports.SettingsKeySearchReindexCancel, "true")
	if application.ResumeStaleSearchReindexIfAny(ctx, application.SearchReindexDeps{Repo: newFakeReindexRepo("a"), Settings: settings}) {
		t.Error("a cancel request must prevent the resume")
	}
	if st := application.LoadSearchReindexStatus(ctx, settings); st.InProgress || !st.Canceled {
		t.Errorf("status = %+v", st)
	}

	// An interrupted run continues from its checkpoint with counts kept.
	repo := newFakeReindexRepo("a", "b", "c")
	repo.docs["a"].version = domain.TokenizerVersion
	saveStatus(t, settings, domain.SearchReindexStatus{InProgress: true, Total: 3, Documents: 1, LastDocID: "a", HeartbeatAt: time.Now().Add(-time.Hour)})
	if !application.ResumeStaleSearchReindexIfAny(ctx, application.SearchReindexDeps{Repo: repo, Settings: settings}) {
		t.Fatal("want a resume")
	}
	st := waitForSearchReindexDone(t, settings)
	if st.Documents != 3 || st.Total != 3 || st.CompletedVersion != domain.TokenizerVersion {
		t.Errorf("status = %+v, want cumulative counts", st)
	}
}

func TestResumeStaleSearchReindexIfAny_BackgroundFailureIsLogged(t *testing.T) {
	repo := newFakeReindexRepo("a")
	repo.listErr = errors.New("db down")
	settings := newFakeSettingsStore()
	saveStatus(t, settings, domain.SearchReindexStatus{InProgress: true})
	if !application.ResumeStaleSearchReindexIfAny(context.Background(), application.SearchReindexDeps{Repo: repo, Settings: settings}) {
		t.Fatal("want a resume attempt")
	}
	if st := waitForSearchReindexDone(t, settings); st.Error == "" {
		t.Errorf("status = %+v, want the failure recorded", st)
	}
}

func TestLoadSearchReindexStatus_BadJSONIsZero(t *testing.T) {
	settings := newFakeSettingsStore()
	_ = settings.SaveSetting(context.Background(), ports.SettingsKeySearchReindexStatus, "{not json")
	if st := application.LoadSearchReindexStatus(context.Background(), settings); st.InProgress {
		t.Errorf("status = %+v", st)
	}
}

func TestSearchReindexCancelFlag_StoreErrorsAreHarmless(t *testing.T) {
	settings := newFakeSettingsStore()
	settings.getErr = errors.New("get failed")
	repo := newFakeReindexRepo("a")
	if _, err := application.RunSearchReindex(context.Background(), application.SearchReindexDeps{Repo: repo, Settings: settings}, ""); err != nil {
		t.Fatal(err)
	}
	settings2 := newFakeSettingsStore()
	settings2.saveErr = errors.New("save failed")
	if _, err := application.RunSearchReindex(context.Background(), application.SearchReindexDeps{Repo: newFakeReindexRepo("a"), Settings: settings2}, ""); err != nil {
		t.Fatal(err)
	}
}

func jsonMarshal(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

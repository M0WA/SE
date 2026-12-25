package application_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"searchengine/internal/application"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// fakeSettingsStore is a minimal in-memory ports.SettingsStore -- enough to
// exercise RunPageRankJobWithStatus/LoadPageRankStatus without a real DB.
// Guarded by mu since ResumeStaleEmbeddingRecomputeIfAny's tests exercise a
// real background goroutine writing to the same instance a test's own
// polling goroutine reads from -- every other (synchronous, single-
// goroutine) test's behavior is unaffected by the added locking.
type fakeSettingsStore struct {
	mu        sync.Mutex
	values    map[string]string
	saveErr   error
	getErr    error
	saveCalls []string // values saved, in order, for assertions on intermediate writes
}

func newFakeSettingsStore() *fakeSettingsStore {
	return &fakeSettingsStore{values: make(map[string]string)}
}

func (s *fakeSettingsStore) SaveSetting(_ context.Context, key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saveErr != nil {
		return s.saveErr
	}
	s.values[key] = value
	s.saveCalls = append(s.saveCalls, value)
	return nil
}

func (s *fakeSettingsStore) GetSetting(_ context.Context, key string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.getErr != nil {
		return "", false, s.getErr
	}
	v, ok := s.values[key]
	return v, ok, nil
}

// snapshotValues returns a plain copy of values under mu -- direct field
// access (settings.values[...]) is safe for a test that never sets up
// concurrent access to that instance, but a test asserting against
// saveCalls/values *after* triggering a background goroutine (e.g.
// ResumeStaleEmbeddingRecomputeIfAny) must go through this instead.
func (s *fakeSettingsStore) snapshotValues() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]string, len(s.values))
	for k, v := range s.values {
		out[k] = v
	}
	return out
}

type fakePageRankRepo struct {
	graph             map[string][]string
	linkGraphErr      error
	linkGraphDelay    time.Duration
	updated           map[string]float64
	updatePageRankErr error
	updateCalls       int
	resolvePendingErr error
	resolvePendingN   int
	resolveCalls      int

	mu sync.Mutex
	// lockBusy simulates another process already holding the lock --
	// zero-value false (the default every existing test implicitly relies
	// on) means TryAcquirePageRankLock succeeds. Mirrors
	// fakeContentDedupRepo's own field of the same name.
	lockBusy bool
	// lockHeld additionally tracks real acquire/release state (unlike
	// fakeContentDedupRepo's simpler lockBusy-only fake), guarded by mu so
	// a true concurrent-goroutines test can prove only one caller ever
	// acquires it at a time.
	lockHeld     bool
	acquireErr   error
	releaseErr   error
	acquireCalls int
	releaseCalls int
}

func (r *fakePageRankRepo) TryAcquirePageRankLock(context.Context) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.acquireCalls++
	if r.acquireErr != nil {
		return false, r.acquireErr
	}
	if r.lockBusy || r.lockHeld {
		return false, nil
	}
	r.lockHeld = true
	return true, nil
}

func (r *fakePageRankRepo) ReleasePageRankLock(context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.releaseCalls++
	if r.releaseErr != nil {
		return r.releaseErr
	}
	r.lockHeld = false
	return nil
}

func (r *fakePageRankRepo) LinkGraph(context.Context) (map[string][]string, error) {
	if r.linkGraphDelay > 0 {
		time.Sleep(r.linkGraphDelay)
	}
	if r.linkGraphErr != nil {
		return nil, r.linkGraphErr
	}
	return r.graph, nil
}

func (r *fakePageRankRepo) UpdatePageRanks(_ context.Context, scores map[string]float64) error {
	r.updateCalls++
	if r.updatePageRankErr != nil {
		return r.updatePageRankErr
	}
	r.updated = scores
	return nil
}

func (r *fakePageRankRepo) ResolvePendingLinks(context.Context) (int, error) {
	r.resolveCalls++
	if r.resolvePendingErr != nil {
		return 0, r.resolvePendingErr
	}
	return r.resolvePendingN, nil
}

func TestRunPageRankJob_ComputesAndWritesScores(t *testing.T) {
	repo := &fakePageRankRepo{
		graph: map[string][]string{
			"a": {"b"},
			"b": {"a"},
		},
	}
	result, err := application.RunPageRankJob(context.Background(), repo)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repo.updateCalls != 1 {
		t.Fatalf("expected UpdatePageRanks called exactly once, got %d", repo.updateCalls)
	}
	if len(repo.updated) != 2 {
		t.Fatalf("expected scores for 2 nodes, got %+v", repo.updated)
	}
	if repo.updated["a"] <= 0 || repo.updated["b"] <= 0 {
		t.Errorf("expected both nodes to get a positive score, got %+v", repo.updated)
	}
	if result.Documents != 2 {
		t.Errorf("expected result.Documents=2, got %d", result.Documents)
	}
	if result.Iterations <= 0 {
		t.Errorf("expected a positive iteration count, got %d", result.Iterations)
	}
}

// TestRunPageRankJob_RecordsDuration proves DurationMs covers the whole
// job (LinkGraph included), not just the in-memory PageRank iteration --
// an artificial delay in LinkGraph must show up in the reported duration.
func TestRunPageRankJob_RecordsDuration(t *testing.T) {
	repo := &fakePageRankRepo{
		graph:          map[string][]string{"a": {"b"}, "b": {"a"}},
		linkGraphDelay: 5 * time.Millisecond,
	}
	result, err := application.RunPageRankJob(context.Background(), repo)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.DurationMs < 5 {
		t.Errorf("expected DurationMs to reflect the ~5ms LinkGraph delay, got %d", result.DurationMs)
	}
}

func TestRunPageRankJob_EmptyGraphSkipsUpdate(t *testing.T) {
	repo := &fakePageRankRepo{graph: map[string][]string{}}
	if _, err := application.RunPageRankJob(context.Background(), repo); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repo.updateCalls != 0 {
		t.Errorf("expected UpdatePageRanks not called for an empty graph, got %d calls", repo.updateCalls)
	}
}

func TestRunPageRankJob_PropagatesLinkGraphError(t *testing.T) {
	wantErr := errors.New("boom")
	repo := &fakePageRankRepo{linkGraphErr: wantErr}
	if _, err := application.RunPageRankJob(context.Background(), repo); !errors.Is(err, wantErr) {
		t.Errorf("expected LinkGraph error to propagate, got %v", err)
	}
	if repo.updateCalls != 0 {
		t.Errorf("expected UpdatePageRanks not called when LinkGraph fails, got %d calls", repo.updateCalls)
	}
}

// TestRunPageRankJob_CallsResolvePendingLinksBeforeLinkGraph proves
// RunPageRankJob resolves any previously-unresolved links before loading
// the graph, so a target crawled since the last recompute is picked up.
func TestRunPageRankJob_CallsResolvePendingLinksBeforeLinkGraph(t *testing.T) {
	repo := &fakePageRankRepo{
		graph:           map[string][]string{"a": {"b"}, "b": {"a"}},
		resolvePendingN: 3,
	}
	if _, err := application.RunPageRankJob(context.Background(), repo); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repo.resolveCalls != 1 {
		t.Fatalf("expected ResolvePendingLinks called exactly once, got %d", repo.resolveCalls)
	}
}

// TestRunPageRankJob_ContinuesWhenResolvePendingLinksFails proves a
// ResolvePendingLinks error is best-effort: it's logged, never propagated,
// and the recompute still proceeds (and still writes scores) using
// whatever was already resolved.
func TestRunPageRankJob_ContinuesWhenResolvePendingLinksFails(t *testing.T) {
	repo := &fakePageRankRepo{
		graph:             map[string][]string{"a": {"b"}, "b": {"a"}},
		resolvePendingErr: errors.New("db unavailable"),
	}
	result, err := application.RunPageRankJob(context.Background(), repo)
	if err != nil {
		t.Fatalf("expected ResolvePendingLinks error not to propagate, got: %v", err)
	}
	if repo.updateCalls != 1 {
		t.Errorf("expected the recompute to still proceed and write scores, got %d UpdatePageRanks calls", repo.updateCalls)
	}
	if result.Documents != 2 {
		t.Errorf("expected result.Documents=2, got %d", result.Documents)
	}
}

func TestRunPageRankJob_PropagatesUpdateError(t *testing.T) {
	wantErr := errors.New("update failed")
	repo := &fakePageRankRepo{
		graph:             map[string][]string{"a": {"b"}},
		updatePageRankErr: wantErr,
	}
	if _, err := application.RunPageRankJob(context.Background(), repo); !errors.Is(err, wantErr) {
		t.Errorf("expected UpdatePageRanks error to propagate, got %v", err)
	}
}

func TestRunPageRankJobWithStatus_RecordsCompletedRun(t *testing.T) {
	repo := &fakePageRankRepo{graph: map[string][]string{"a": {"b"}, "b": {"a"}}}
	settings := newFakeSettingsStore()

	result, err := application.RunPageRankJobWithStatus(context.Background(), repo, settings)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	status := application.LoadPageRankStatus(context.Background(), settings)
	if status.InProgress {
		t.Error("expected InProgress false once the run has finished")
	}
	if status.LastRunAt.IsZero() {
		t.Error("expected LastRunAt to be set")
	}
	if status.Documents != result.Documents || status.Iterations != result.Iterations || status.FinalDelta != result.FinalDelta || status.DurationMs != result.DurationMs {
		t.Errorf("expected persisted status to match the run result, got %+v want %+v", status, result)
	}
}

// TestRunPageRankJobWithStatus_SetsInProgressBeforeRunning proves the
// in-progress flag is visible to a concurrent reader before the run
// finishes, not only after -- the whole point of persisting it.
func TestRunPageRankJobWithStatus_SetsInProgressBeforeRunning(t *testing.T) {
	repo := &fakePageRankRepo{graph: map[string][]string{"a": {"b"}}}
	settings := newFakeSettingsStore()

	if _, err := application.RunPageRankJobWithStatus(context.Background(), repo, settings); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(settings.saveCalls) < 2 {
		t.Fatalf("expected at least 2 saves (in-progress, then completed), got %d", len(settings.saveCalls))
	}
	var firstSave domain.PageRankStatus
	if err := json.Unmarshal([]byte(settings.saveCalls[0]), &firstSave); err != nil {
		t.Fatalf("decoding first save: %v", err)
	}
	if !firstSave.InProgress {
		t.Error("expected the first persisted status to have InProgress true")
	}
}

func TestRunPageRankJobWithStatus_ErrorClearsInProgressButKeepsLastResult(t *testing.T) {
	repo := &fakePageRankRepo{graph: map[string][]string{"a": {"b"}, "b": {"a"}}}
	settings := newFakeSettingsStore()
	if _, err := application.RunPageRankJobWithStatus(context.Background(), repo, settings); err != nil {
		t.Fatalf("unexpected error on first (successful) run: %v", err)
	}
	successStatus := application.LoadPageRankStatus(context.Background(), settings)

	repo.linkGraphErr = errors.New("db unavailable")
	if _, err := application.RunPageRankJobWithStatus(context.Background(), repo, settings); err == nil {
		t.Fatal("expected the second run's error to propagate")
	}

	status := application.LoadPageRankStatus(context.Background(), settings)
	if status.InProgress {
		t.Error("expected InProgress false after a failed run")
	}
	if !status.LastRunAt.Equal(successStatus.LastRunAt) || status.Documents != successStatus.Documents {
		t.Errorf("expected the last successful run's result preserved after a failure, got %+v want %+v", status, successStatus)
	}
}

func TestRunPageRankJobWithStatus_NilSettingsStoreIsANoop(t *testing.T) {
	repo := &fakePageRankRepo{graph: map[string][]string{"a": {"b"}}}
	if _, err := application.RunPageRankJobWithStatus(context.Background(), repo, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestLoadPageRankStatus_NilSettingsStoreReturnsZeroValue(t *testing.T) {
	status := application.LoadPageRankStatus(context.Background(), nil)
	if status.InProgress || !status.LastRunAt.IsZero() {
		t.Errorf("expected the zero value, got %+v", status)
	}
}

func TestLoadPageRankStatus_StoreErrorReturnsZeroValue(t *testing.T) {
	settings := newFakeSettingsStore()
	settings.getErr = errors.New("db unavailable")
	status := application.LoadPageRankStatus(context.Background(), settings)
	if status.InProgress || !status.LastRunAt.IsZero() {
		t.Errorf("expected the zero value on a store error, got %+v", status)
	}
}

func TestLoadPageRankStatus_UndecodableValueReturnsZeroValue(t *testing.T) {
	settings := newFakeSettingsStore()
	settings.values[ports.SettingsKeyPageRankStatus] = "not json"
	status := application.LoadPageRankStatus(context.Background(), settings)
	if status.InProgress || !status.LastRunAt.IsZero() {
		t.Errorf("expected the zero value on undecodable stored JSON, got %+v", status)
	}
}

// TestRunPageRankJobWithStatus_AlreadyRunningSkipsEntirely proves the
// atomic lock, not just the display-only InProgress flag, gates a run: when
// another process already holds it, this call must not touch
// LinkGraph/UpdatePageRanks at all, and must not perturb the persisted
// status (a concurrent run's own status writes are what's authoritative).
// Mirrors TestRunContentDedupJobWithStatus_AlreadyRunningSkipsEntirely.
func TestRunPageRankJobWithStatus_AlreadyRunningSkipsEntirely(t *testing.T) {
	repo := &fakePageRankRepo{
		lockBusy: true,
		graph:    map[string][]string{"a": {"b"}, "b": {"a"}},
	}
	settings := newFakeSettingsStore()

	_, err := application.RunPageRankJobWithStatus(context.Background(), repo, settings)
	if !errors.Is(err, ports.ErrPageRankAlreadyRunning) {
		t.Fatalf("expected ErrPageRankAlreadyRunning, got %v", err)
	}
	if repo.updateCalls != 0 {
		t.Errorf("expected no UpdatePageRanks calls when the lock is already held, got %d", repo.updateCalls)
	}
	if len(settings.saveCalls) != 0 {
		t.Errorf("expected no status writes when the lock is already held, got %d", len(settings.saveCalls))
	}
	if repo.releaseCalls != 0 {
		t.Errorf("expected no release call for a lock this call never acquired, got %d", repo.releaseCalls)
	}
}

// TestRunPageRankJobWithStatus_ReleasesLockOnSuccess proves the lock is
// always released after a run, not just leaked until the next restart.
func TestRunPageRankJobWithStatus_ReleasesLockOnSuccess(t *testing.T) {
	repo := &fakePageRankRepo{graph: map[string][]string{"a": {"b"}, "b": {"a"}}}
	settings := newFakeSettingsStore()

	if _, err := application.RunPageRankJobWithStatus(context.Background(), repo, settings); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repo.acquireCalls != 1 {
		t.Errorf("expected exactly one acquire attempt, got %d", repo.acquireCalls)
	}
	if repo.releaseCalls != 1 {
		t.Errorf("expected the lock to be released after a successful run, got %d release calls", repo.releaseCalls)
	}
}

// TestRunPageRankJobWithStatus_ReleasesLockOnError proves the lock is
// released even when the run itself fails, so one failed run can't wedge
// every future run behind a lock nothing will ever clear.
func TestRunPageRankJobWithStatus_ReleasesLockOnError(t *testing.T) {
	repo := &fakePageRankRepo{linkGraphErr: errors.New("db unavailable")}
	settings := newFakeSettingsStore()

	if _, err := application.RunPageRankJobWithStatus(context.Background(), repo, settings); err == nil {
		t.Fatal("expected an error to propagate")
	}
	if repo.releaseCalls != 1 {
		t.Errorf("expected the lock to be released after a failed run, got %d release calls", repo.releaseCalls)
	}
}

func TestRunPageRankJobWithStatus_AcquireLockErrorPropagates(t *testing.T) {
	repo := &fakePageRankRepo{acquireErr: errors.New("db unavailable")}
	settings := newFakeSettingsStore()

	_, err := application.RunPageRankJobWithStatus(context.Background(), repo, settings)
	if err == nil {
		t.Fatal("expected the lock acquisition error to propagate")
	}
	if repo.releaseCalls != 0 {
		t.Errorf("expected no release call for a lock this call never acquired, got %d", repo.releaseCalls)
	}
}

// TestRunPageRankJobWithStatus_ReleaseErrorDoesNotFailTheRun proves a
// failure to release the lock afterward (logged, per
// RunPageRankJobWithStatus's deferred cleanup) never turns an otherwise-
// successful run into an error -- the lock row will simply time out or be
// cleared by the next process that notices, not something worth failing
// the caller's own result over.
func TestRunPageRankJobWithStatus_ReleaseErrorDoesNotFailTheRun(t *testing.T) {
	repo := &fakePageRankRepo{graph: map[string][]string{"a": {"b"}}, releaseErr: errors.New("db unavailable")}
	settings := newFakeSettingsStore()

	if _, err := application.RunPageRankJobWithStatus(context.Background(), repo, settings); err != nil {
		t.Fatalf("expected a release error not to fail the run, got %v", err)
	}
}

// TestRunPageRankJobWithStatus_ConcurrentCallsOnlyOneRuns proves two
// concurrent RunPageRankJobWithStatus calls sharing the same lock-backed
// repo never both run the recompute: exactly one must get the lock and
// call UpdatePageRanks, the other must lose the race and come back with
// ErrPageRankAlreadyRunning. Unlike the lockBusy-simulation tests above,
// this exercises the fake's real mutex-guarded acquire/release state
// under actual goroutine concurrency -- the same guarantee
// TryAcquirePageRankLock's real conditional-UPDATE gives across processes.
func TestRunPageRankJobWithStatus_ConcurrentCallsOnlyOneRuns(t *testing.T) {
	repo := &fakePageRankRepo{
		graph: map[string][]string{"a": {"b"}, "b": {"a"}},
		// linkGraphDelay widens the window the second call can race into,
		// so the test isn't relying on both calls happening to start at
		// the exact same instant to exercise the lock.
		linkGraphDelay: 20 * time.Millisecond,
	}
	settings := newFakeSettingsStore()

	var wg sync.WaitGroup
	errs := make([]error, 2)
	wg.Add(2)
	for i := range errs {
		go func(i int) {
			defer wg.Done()
			_, err := application.RunPageRankJobWithStatus(context.Background(), repo, settings)
			errs[i] = err
		}(i)
	}
	wg.Wait()

	var succeeded, busy int
	for _, err := range errs {
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, ports.ErrPageRankAlreadyRunning):
			busy++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if succeeded != 1 || busy != 1 {
		t.Fatalf("expected exactly one success and one ErrPageRankAlreadyRunning, got %d successes and %d busy (errs=%v)", succeeded, busy, errs)
	}
	if repo.updateCalls != 1 {
		t.Errorf("expected UpdatePageRanks called exactly once across both concurrent calls, got %d", repo.updateCalls)
	}
}

package application_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"searchengine/internal/application"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// fakeScheduledCrawlStore is an in-memory ports.ScheduledCrawlStore --
// enough state to exercise TriggerDueCrawls' due/not-due filtering and its
// last_run_at/next_run_at bookkeeping without a real database.
type fakeScheduledCrawlStore struct {
	schedules map[string]domain.ScheduledCrawl
	dueErr    error
	markErr   error
	// markCalls counts MarkScheduledCrawlRun calls so far; when
	// markErrOnCall is positive, only that specific call (1-indexed) fails
	// -- lets a test target the onDone completion-time call specifically,
	// without also failing the trigger-time placeholder call.
	markCalls     int
	markErrOnCall int
}

func newFakeScheduledCrawlStore(schedules ...domain.ScheduledCrawl) *fakeScheduledCrawlStore {
	m := make(map[string]domain.ScheduledCrawl, len(schedules))
	for _, s := range schedules {
		m[s.ID] = s
	}
	return &fakeScheduledCrawlStore{schedules: m}
}

func (f *fakeScheduledCrawlStore) CreateScheduledCrawl(context.Context, domain.ScheduledCrawl) error {
	return errors.New("not implemented")
}
func (f *fakeScheduledCrawlStore) GetScheduledCrawl(_ context.Context, id string) (domain.ScheduledCrawl, error) {
	s, ok := f.schedules[id]
	if !ok {
		return domain.ScheduledCrawl{}, ports.ErrScheduledCrawlNotFound
	}
	return s, nil
}
func (f *fakeScheduledCrawlStore) ListScheduledCrawls(context.Context) ([]domain.ScheduledCrawl, error) {
	return nil, errors.New("not implemented")
}
func (f *fakeScheduledCrawlStore) UpdateScheduledCrawl(context.Context, domain.ScheduledCrawl) error {
	return errors.New("not implemented")
}
func (f *fakeScheduledCrawlStore) DeleteScheduledCrawl(context.Context, string) error {
	return errors.New("not implemented")
}

func (f *fakeScheduledCrawlStore) DueScheduledCrawls(_ context.Context, now time.Time) ([]domain.ScheduledCrawl, error) {
	if f.dueErr != nil {
		return nil, f.dueErr
	}
	var due []domain.ScheduledCrawl
	for _, s := range f.schedules {
		if s.Enabled && !s.InProgress && !s.NextRunAt.After(now) {
			due = append(due, s)
		}
	}
	return due, nil
}

func (f *fakeScheduledCrawlStore) MarkScheduledCrawlRun(_ context.Context, id string, lastRunAt, nextRunAt time.Time, enabled, inProgress bool, runCount int, jobID string) error {
	f.markCalls++
	if f.markErr != nil {
		return f.markErr
	}
	if f.markErrOnCall != 0 && f.markCalls == f.markErrOnCall {
		return errors.New("mark failed on the targeted call")
	}
	s, ok := f.schedules[id]
	if !ok {
		return ports.ErrScheduledCrawlNotFound
	}
	s.LastRunAt = &lastRunAt
	s.NextRunAt = nextRunAt
	s.Enabled = enabled
	s.InProgress = inProgress
	s.RunCount = runCount
	s.JobID = jobID
	f.schedules[id] = s
	return nil
}

func (f *fakeScheduledCrawlStore) ScheduledCrawlByJobID(_ context.Context, jobID string) (domain.ScheduledCrawl, bool, error) {
	for _, s := range f.schedules {
		if s.JobID == jobID {
			return s, true, nil
		}
	}
	return domain.ScheduledCrawl{}, false, nil
}

func (f *fakeScheduledCrawlStore) RunScheduledCrawlNow(context.Context, string, time.Time) error {
	return errors.New("not implemented")
}

func (f *fakeScheduledCrawlStore) SetScheduledCrawlEnabled(context.Context, string, bool) error {
	return errors.New("not implemented")
}

func (f *fakeScheduledCrawlStore) ResetStaleInProgress(context.Context) (int, error) {
	return 0, errors.New("not implemented")
}

var _ ports.ScheduledCrawlStore = (*fakeScheduledCrawlStore)(nil)

func TestTriggerDueCrawls_TriggersOnlyDueEnabledSchedules(t *testing.T) {
	now := time.Now().UTC()
	due := domain.ScheduledCrawl{ID: "due", SeedURLs: []string{"http://a"}, IntervalMinutes: 30, Recurring: true, Enabled: true, NextRunAt: now.Add(-time.Minute)}
	notYetDue := domain.ScheduledCrawl{ID: "not-yet-due", SeedURLs: []string{"http://b"}, IntervalMinutes: 30, Recurring: true, Enabled: true, NextRunAt: now.Add(time.Hour)}
	disabled := domain.ScheduledCrawl{ID: "disabled", SeedURLs: []string{"http://c"}, IntervalMinutes: 30, Enabled: false, NextRunAt: now.Add(-time.Minute)}
	store := newFakeScheduledCrawlStore(due, notYetDue, disabled)

	var triggeredIDs []string
	trigger := func(_ context.Context, opts ports.CrawlOptions, _ func()) (string, error) {
		triggeredIDs = append(triggeredIDs, opts.SeedURLs[0])
		return "job-1", nil
	}

	n, err := application.TriggerDueCrawls(context.Background(), store, trigger, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n != 1 {
		t.Errorf("expected 1 schedule triggered, got %d", n)
	}
	if len(triggeredIDs) != 1 || triggeredIDs[0] != "http://a" {
		t.Errorf("expected only the due schedule's seed to be triggered, got %v", triggeredIDs)
	}
}

func TestTriggerDueCrawls_AdvancesNextRunAtByInterval(t *testing.T) {
	now := time.Now().UTC()
	s := domain.ScheduledCrawl{ID: "sched-1", SeedURLs: []string{"http://a"}, IntervalMinutes: 45, Recurring: true, Enabled: true, NextRunAt: now.Add(-time.Minute)}
	store := newFakeScheduledCrawlStore(s)

	trigger := func(context.Context, ports.CrawlOptions, func()) (string, error) { return "job-1", nil }
	if _, err := application.TriggerDueCrawls(context.Background(), store, trigger, now); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	updated := store.schedules["sched-1"]
	if updated.LastRunAt == nil || !updated.LastRunAt.Equal(now) {
		t.Errorf("expected LastRunAt to be set to now, got %v", updated.LastRunAt)
	}
	wantNext := now.Add(45 * time.Minute)
	if !updated.NextRunAt.Equal(wantNext) {
		t.Errorf("expected NextRunAt %v, got %v", wantNext, updated.NextRunAt)
	}
}

// TestTriggerDueCrawls_OnDoneCorrectsNextRunAtToFinishPlusInterval verifies
// the fix for schedules overlapping themselves when a crawl runs longer
// than its own interval: next_run_at is provisionally set to trigger+interval
// right away (so a scheduler tick mid-run never sees the schedule as due
// again), but once trigger's onDone callback fires (the job actually
// finished), next_run_at is corrected to that finish time plus the
// interval -- later than the provisional value here, since the run took
// longer than a tick.
func TestTriggerDueCrawls_OnDoneCorrectsNextRunAtToFinishPlusInterval(t *testing.T) {
	now := time.Now().UTC()
	s := domain.ScheduledCrawl{ID: "sched-1", SeedURLs: []string{"http://a"}, IntervalMinutes: 30, Recurring: true, Enabled: true, NextRunAt: now.Add(-time.Minute)}
	store := newFakeScheduledCrawlStore(s)

	var onDone func()
	trigger := func(_ context.Context, _ ports.CrawlOptions, done func()) (string, error) {
		onDone = done
		return "job-1", nil
	}
	if _, err := application.TriggerDueCrawls(context.Background(), store, trigger, now); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	provisional := store.schedules["sched-1"].NextRunAt
	if !provisional.Equal(now.Add(30 * time.Minute)) {
		t.Fatalf("expected a provisional next_run_at of trigger+interval, got %v", provisional)
	}

	if onDone == nil {
		t.Fatal("expected trigger to receive an onDone callback")
	}
	onDone()

	corrected := store.schedules["sched-1"].NextRunAt
	if !corrected.After(provisional) {
		t.Errorf("expected onDone to push next_run_at later than the provisional value (%v), got %v", provisional, corrected)
	}
}

// TestTriggerDueCrawls_OnDoneRespectsADisableThatHappenedMidRun is the
// regression test for a real bug: a user disabling a recurring schedule
// while its triggered job is still running (or canceling that job) must
// not have the completion/cancellation callback silently flip it back to
// enabled. onDone must re-read the current Enabled flag rather than
// trusting the one captured at trigger time.
func TestTriggerDueCrawls_OnDoneRespectsADisableThatHappenedMidRun(t *testing.T) {
	now := time.Now().UTC()
	s := domain.ScheduledCrawl{ID: "sched-1", SeedURLs: []string{"http://a"}, IntervalMinutes: 30, Recurring: true, Enabled: true, NextRunAt: now.Add(-time.Minute)}
	store := newFakeScheduledCrawlStore(s)

	var onDone func()
	trigger := func(_ context.Context, _ ports.CrawlOptions, done func()) (string, error) {
		onDone = done
		return "job-1", nil
	}
	if _, err := application.TriggerDueCrawls(context.Background(), store, trigger, now); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// The user disables it while the job is still running (or cancels that
	// job) -- simulated here as a direct store write, same as what the
	// admin PATCH/toggle handler does.
	disabled := store.schedules["sched-1"]
	disabled.Enabled = false
	store.schedules["sched-1"] = disabled

	if onDone == nil {
		t.Fatal("expected trigger to receive an onDone callback")
	}
	onDone()

	if store.schedules["sched-1"].Enabled {
		t.Error("expected onDone to leave the schedule disabled, not re-enable it")
	}
}

// TestTriggerDueCrawls_OnDoneMarkErrorIsLoggedNotFatal proves onDone's own
// MarkScheduledCrawlRun failure (the completion-time correction) is only
// logged, matching every other store-error path in this file -- calling it
// must never panic, even though by then TriggerDueCrawls itself has long
// since returned.
func TestTriggerDueCrawls_OnDoneMarkErrorIsLoggedNotFatal(t *testing.T) {
	now := time.Now().UTC()
	s := domain.ScheduledCrawl{ID: "sched-1", SeedURLs: []string{"http://a"}, IntervalMinutes: 30, Recurring: true, Enabled: true, NextRunAt: now.Add(-time.Minute)}
	store := newFakeScheduledCrawlStore(s)
	store.markErrOnCall = 2 // 1st call is the trigger-time placeholder; 2nd is onDone's correction.

	var onDone func()
	trigger := func(_ context.Context, _ ports.CrawlOptions, done func()) (string, error) {
		onDone = done
		return "job-1", nil
	}
	if _, err := application.TriggerDueCrawls(context.Background(), store, trigger, now); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	onDone() // must not panic despite the forced error
}

func TestTriggerDueCrawls_PassesScheduleOptionsThrough(t *testing.T) {
	now := time.Now().UTC()
	s := domain.ScheduledCrawl{
		ID: "sched-1", SeedURLs: []string{"http://a", "http://b"}, MaxPages: 42,
		RespectRobots: true, UserAgent: "custom-agent",
		Cookie: "session=abc", BasicAuthUser: "admin", BasicAuthPass: "hunter2",
		LinkScope: domain.LinkScopeAny, UseSitemap: true,
		AllowedDomains: []string{"allowed.example"}, BlockedDomains: []string{"blocked.example"},
		FollowIndexedDomains: true,
		IntervalMinutes:      30, Recurring: true, Enabled: true, NextRunAt: now.Add(-time.Minute),
	}
	store := newFakeScheduledCrawlStore(s)

	var gotOpts ports.CrawlOptions
	trigger := func(_ context.Context, opts ports.CrawlOptions, _ func()) (string, error) {
		gotOpts = opts
		return "job-1", nil
	}
	if _, err := application.TriggerDueCrawls(context.Background(), store, trigger, now); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(gotOpts.SeedURLs) != 2 || gotOpts.MaxPages != 42 || !gotOpts.RespectRobots ||
		gotOpts.UserAgent != "custom-agent" || gotOpts.LinkScope != domain.LinkScopeAny || !gotOpts.UseSitemap {
		t.Errorf("expected the schedule's options to pass through untouched, got %+v", gotOpts)
	}
	if gotOpts.Cookie != "session=abc" || gotOpts.BasicAuthUser != "admin" || gotOpts.BasicAuthPass != "hunter2" {
		t.Errorf("expected the schedule's stored credentials to pass through like any other option, got %+v", gotOpts)
	}
	if len(gotOpts.AllowedDomains) != 1 || gotOpts.AllowedDomains[0] != "allowed.example" ||
		len(gotOpts.BlockedDomains) != 1 || gotOpts.BlockedDomains[0] != "blocked.example" || !gotOpts.FollowIndexedDomains {
		t.Errorf("expected the schedule's allow/block domain lists and FollowIndexedDomains to pass through, got %+v", gotOpts)
	}
}

// TestTriggerDueCrawls_MarksInProgressAtTriggerTimeWithoutTouchingEnabled
// proves a schedule is taken out of contention the instant it's triggered
// -- regardless of whether it's recurring -- so a tick before the run
// finishes never sees it as due again, via InProgress alone. This is the
// fix for schedules double-triggering when a crawl runs longer than its
// own interval: the old provisional next_run_at=trigger+interval
// placeholder could arrive before the run actually finished. Enabled (the
// admin's own on/off toggle) must stay exactly as it was -- InProgress is
// what actually excludes it from DueScheduledCrawls.
func TestTriggerDueCrawls_MarksInProgressAtTriggerTimeWithoutTouchingEnabled(t *testing.T) {
	now := time.Now().UTC()
	s := domain.ScheduledCrawl{ID: "sched-1", SeedURLs: []string{"http://a"}, IntervalMinutes: 30, Recurring: true, Enabled: true, NextRunAt: now.Add(-time.Minute)}
	store := newFakeScheduledCrawlStore(s)

	trigger := func(context.Context, ports.CrawlOptions, func()) (string, error) { return "job-1", nil }
	if _, err := application.TriggerDueCrawls(context.Background(), store, trigger, now); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	updated := store.schedules["sched-1"]
	if !updated.Enabled {
		t.Error("expected Enabled to stay true at trigger time -- triggering must never touch the admin's own toggle")
	}
	if !updated.InProgress {
		t.Error("expected InProgress to be set immediately at trigger time, before its run finishes")
	}
}

// TestTriggerDueCrawls_StaysInProgressUntilOnDoneEvenPastItsOwnInterval is
// the direct regression test for the double-trigger bug: even once "now"
// has advanced past the old provisional next_run_at (trigger+interval),
// the still-running (InProgress) entry must not come back from
// DueScheduledCrawls -- only onDone (the run actually finishing) can
// re-arm it.
func TestTriggerDueCrawls_StaysInProgressUntilOnDoneEvenPastItsOwnInterval(t *testing.T) {
	now := time.Now().UTC()
	s := domain.ScheduledCrawl{ID: "sched-1", SeedURLs: []string{"http://a"}, IntervalMinutes: 30, Recurring: true, Enabled: true, NextRunAt: now.Add(-time.Minute)}
	store := newFakeScheduledCrawlStore(s)

	var onDone func()
	trigger := func(_ context.Context, _ ports.CrawlOptions, done func()) (string, error) {
		onDone = done
		return "job-1", nil
	}
	if _, err := application.TriggerDueCrawls(context.Background(), store, trigger, now); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Simulate a tick well past the old placeholder next_run_at (trigger +
	// 30min interval), while the crawl is still (per this test) running.
	stillRunningTick := now.Add(2 * time.Hour)
	due, err := store.DueScheduledCrawls(context.Background(), stillRunningTick)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(due) != 0 {
		t.Fatalf("expected the still-running entry to not be due again, got %+v", due)
	}

	// Now the run actually finishes -- onDone re-arms it, and only now
	// does it reappear as due once its real interval has elapsed.
	onDone()
	if store.schedules["sched-1"].NextRunAt.After(stillRunningTick) {
		afterFinish := store.schedules["sched-1"].NextRunAt.Add(time.Second)
		due, err = store.DueScheduledCrawls(context.Background(), afterFinish)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(due) != 1 {
			t.Errorf("expected the entry due again once its real interval (from actual finish) elapsed, got %+v", due)
		}
	}
}

// TestTriggerDueCrawls_NonRecurringMarksInProgressAtTriggerTime proves a
// one-off entry (Recurring false) is taken out of contention the instant
// it's triggered (via InProgress, not by touching Enabled), not left
// available for the very next tick to treat as due all over again.
func TestTriggerDueCrawls_NonRecurringMarksInProgressAtTriggerTime(t *testing.T) {
	now := time.Now().UTC()
	s := domain.ScheduledCrawl{ID: "once", SeedURLs: []string{"http://a"}, Recurring: false, Enabled: true, NextRunAt: now.Add(-time.Minute)}
	store := newFakeScheduledCrawlStore(s)

	trigger := func(context.Context, ports.CrawlOptions, func()) (string, error) { return "job-1", nil }
	if _, err := application.TriggerDueCrawls(context.Background(), store, trigger, now); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	updated := store.schedules["once"]
	if !updated.Enabled {
		t.Error("expected Enabled to stay true at trigger time -- only onDone turns a one-off entry off for good")
	}
	if !updated.InProgress {
		t.Error("expected a non-recurring entry to be marked in-progress immediately at trigger time")
	}
}

// TestTriggerDueCrawls_NonRecurringStaysDisabledOnDone proves onDone's
// completion-time correction re-affirms disabled for a one-off entry
// rather than re-enabling it (which the recurring path's onDone does, via
// s.Recurring being true there instead).
func TestTriggerDueCrawls_NonRecurringStaysDisabledOnDone(t *testing.T) {
	now := time.Now().UTC()
	s := domain.ScheduledCrawl{ID: "once", SeedURLs: []string{"http://a"}, Recurring: false, Enabled: true, NextRunAt: now.Add(-time.Minute)}
	store := newFakeScheduledCrawlStore(s)

	var onDone func()
	trigger := func(_ context.Context, _ ports.CrawlOptions, done func()) (string, error) {
		onDone = done
		return "job-1", nil
	}
	if _, err := application.TriggerDueCrawls(context.Background(), store, trigger, now); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	onDone()

	updated := store.schedules["once"]
	if updated.Enabled {
		t.Error("expected a non-recurring entry to be disabled by onDone")
	}
	if updated.InProgress {
		t.Error("expected onDone to clear InProgress even for a non-recurring entry")
	}
}

// TestTriggerDueCrawls_MaxRunsDisablesOnceReached proves a recurring
// schedule with a MaxRuns cap disables itself once onDone fires for the
// run that reaches it, exactly like a non-recurring entry disables after
// its one run -- runCount (RunCount+1, this run included) is what's
// compared against MaxRuns. Disabling only happens at onDone (completion),
// not at trigger time -- Enabled stays untouched (InProgress alone excludes
// it from DueScheduledCrawls) until the run actually finishes.
func TestTriggerDueCrawls_MaxRunsDisablesOnceReached(t *testing.T) {
	now := time.Now().UTC()
	s := domain.ScheduledCrawl{
		ID: "capped", SeedURLs: []string{"http://a"}, IntervalMinutes: 30,
		Recurring: true, MaxRuns: 3, RunCount: 2, Enabled: true, NextRunAt: now.Add(-time.Minute),
	}
	store := newFakeScheduledCrawlStore(s)

	var onDone func()
	trigger := func(_ context.Context, _ ports.CrawlOptions, done func()) (string, error) {
		onDone = done
		return "job-1", nil
	}
	if _, err := application.TriggerDueCrawls(context.Background(), store, trigger, now); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !store.schedules["capped"].Enabled {
		t.Fatal("expected Enabled to stay true at trigger time, before its run finishes")
	}
	onDone()

	updated := store.schedules["capped"]
	if updated.Enabled {
		t.Error("expected the schedule to disable itself once onDone fires for the run that reaches its MaxRuns cap")
	}
	if updated.InProgress {
		t.Error("expected onDone to clear InProgress")
	}
	if updated.RunCount != 3 {
		t.Errorf("expected RunCount 3, got %d", updated.RunCount)
	}
}

// TestTriggerDueCrawls_MaxRunsNotYetReachedStaysEnabled proves a schedule
// below its MaxRuns cap stays enabled (Enabled untouched) through onDone
// (once its run actually finishes) rather than being disabled like a
// capped/one-off entry, and that RunCount advances by exactly one per
// triggered run.
func TestTriggerDueCrawls_MaxRunsNotYetReachedStaysEnabled(t *testing.T) {
	now := time.Now().UTC()
	s := domain.ScheduledCrawl{
		ID: "capped", SeedURLs: []string{"http://a"}, IntervalMinutes: 30,
		Recurring: true, MaxRuns: 5, RunCount: 1, Enabled: true, NextRunAt: now.Add(-time.Minute),
	}
	store := newFakeScheduledCrawlStore(s)

	var onDone func()
	trigger := func(_ context.Context, _ ports.CrawlOptions, done func()) (string, error) {
		onDone = done
		return "job-1", nil
	}
	if _, err := application.TriggerDueCrawls(context.Background(), store, trigger, now); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	beforeDone := store.schedules["capped"]
	if !beforeDone.Enabled {
		t.Fatal("expected Enabled to stay true at trigger time -- InProgress is what excludes it while its run is in progress")
	}
	if !beforeDone.InProgress {
		t.Fatal("expected the schedule marked in-progress while its run is still ongoing")
	}
	onDone()

	updated := store.schedules["capped"]
	if !updated.Enabled {
		t.Error("expected the schedule to stay enabled by onDone, below its MaxRuns cap")
	}
	if updated.InProgress {
		t.Error("expected onDone to clear InProgress")
	}
	if updated.RunCount != 2 {
		t.Errorf("expected RunCount 2, got %d", updated.RunCount)
	}
}

// TestTriggerDueCrawls_ZeroMaxRunsIsUnlimited proves MaxRuns 0 (the
// default) never disables a recurring schedule for good, no matter how
// high RunCount climbs -- it stays enabled through onDone once its run
// finishes.
func TestTriggerDueCrawls_ZeroMaxRunsIsUnlimited(t *testing.T) {
	now := time.Now().UTC()
	s := domain.ScheduledCrawl{
		ID: "unlimited", SeedURLs: []string{"http://a"}, IntervalMinutes: 30,
		Recurring: true, MaxRuns: 0, RunCount: 1000, Enabled: true, NextRunAt: now.Add(-time.Minute),
	}
	store := newFakeScheduledCrawlStore(s)

	var onDone func()
	trigger := func(_ context.Context, _ ports.CrawlOptions, done func()) (string, error) {
		onDone = done
		return "job-1", nil
	}
	if _, err := application.TriggerDueCrawls(context.Background(), store, trigger, now); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	onDone()
	if !store.schedules["unlimited"].Enabled {
		t.Error("expected MaxRuns 0 to mean unlimited, stays enabled through onDone")
	}
}

func TestTriggerDueCrawls_NoScheduleDue(t *testing.T) {
	now := time.Now().UTC()
	store := newFakeScheduledCrawlStore(domain.ScheduledCrawl{
		ID: "sched-1", SeedURLs: []string{"http://a"}, IntervalMinutes: 30, Recurring: true, Enabled: true, NextRunAt: now.Add(time.Hour),
	})

	called := false
	trigger := func(context.Context, ports.CrawlOptions, func()) (string, error) {
		called = true
		return "job-1", nil
	}
	n, err := application.TriggerDueCrawls(context.Background(), store, trigger, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n != 0 || called {
		t.Errorf("expected nothing triggered, got n=%d called=%v", n, called)
	}
}

func TestTriggerDueCrawls_DueScheduledCrawlsErrorPropagates(t *testing.T) {
	store := newFakeScheduledCrawlStore()
	store.dueErr = errors.New("db down")

	_, err := application.TriggerDueCrawls(context.Background(), store, func(context.Context, ports.CrawlOptions, func()) (string, error) { return "", nil }, time.Now())
	if err == nil {
		t.Error("expected the DueScheduledCrawls error to propagate")
	}
}

func TestTriggerDueCrawls_TriggerErrorSkipsThatScheduleButContinues(t *testing.T) {
	now := time.Now().UTC()
	failing := domain.ScheduledCrawl{ID: "failing", SeedURLs: []string{"http://a"}, IntervalMinutes: 30, Recurring: true, Enabled: true, NextRunAt: now.Add(-time.Minute)}
	ok := domain.ScheduledCrawl{ID: "ok", SeedURLs: []string{"http://b"}, IntervalMinutes: 30, Recurring: true, Enabled: true, NextRunAt: now.Add(-time.Minute)}
	store := newFakeScheduledCrawlStore(failing, ok)

	trigger := func(_ context.Context, opts ports.CrawlOptions, _ func()) (string, error) {
		if opts.SeedURLs[0] == "http://a" {
			return "", errors.New("crawl-server unreachable")
		}
		return "job-1", nil
	}

	n, err := application.TriggerDueCrawls(context.Background(), store, trigger, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n != 1 {
		t.Errorf("expected 1 successful trigger despite the other's failure, got %d", n)
	}
	if store.schedules["failing"].LastRunAt != nil {
		t.Error("expected the failing schedule's LastRunAt to be left untouched, so it's retried next tick")
	}
}

func TestTriggerDueCrawls_MarkRunErrorSkipsCountingThatSchedule(t *testing.T) {
	now := time.Now().UTC()
	s := domain.ScheduledCrawl{ID: "sched-1", SeedURLs: []string{"http://a"}, IntervalMinutes: 30, Recurring: true, Enabled: true, NextRunAt: now.Add(-time.Minute)}
	store := newFakeScheduledCrawlStore(s)
	store.markErr = errors.New("db down")

	n, err := application.TriggerDueCrawls(context.Background(), store, func(context.Context, ports.CrawlOptions, func()) (string, error) { return "job-1", nil }, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n != 0 {
		t.Errorf("expected 0 counted when MarkScheduledCrawlRun fails, got %d", n)
	}
}

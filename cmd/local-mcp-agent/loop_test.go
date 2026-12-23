package main

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBackoff_DoublesAndCaps(t *testing.T) {
	b := &Backoff{min: time.Second, max: 4 * time.Second}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 4 * time.Second}
	for i, w := range want {
		if got := b.Next(); got != w {
			t.Errorf("call %d: Next() = %v, want %v", i, got, w)
		}
	}
	b.Reset()
	if got := b.Next(); got != time.Second {
		t.Errorf("after Reset, Next() = %v, want %v", got, time.Second)
	}
}

func TestNewBackoff_Defaults(t *testing.T) {
	b := NewBackoff()
	if got := b.Next(); got != time.Second {
		t.Errorf("first Next() = %v, want 1s", got)
	}
}

// fakeRelay is a scriptable RelayAPI for exercising runLoop without a real
// HTTP server.
type fakeRelay struct {
	mu          sync.Mutex
	nextJobs    []nextJobCall
	nextIdx     int
	postedCalls []JobResult
	postErrs    []error
	postIdx     int
}

type nextJobCall struct {
	job *Job
	err error
}

func (f *fakeRelay) NextJob(ctx context.Context) (*Job, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.nextIdx >= len(f.nextJobs) {
		// Ran out of scripted responses -- block until ctx is canceled so
		// the loop goroutine parks instead of spinning once the test is
		// done driving it.
		f.mu.Unlock()
		<-ctx.Done()
		f.mu.Lock()
		return nil, ctx.Err()
	}
	c := f.nextJobs[f.nextIdx]
	f.nextIdx++
	return c.job, c.err
}

func (f *fakeRelay) PostResult(ctx context.Context, result JobResult) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.postedCalls = append(f.postedCalls, result)
	var err error
	if f.postIdx < len(f.postErrs) {
		err = f.postErrs[f.postIdx]
	}
	f.postIdx++
	return err
}

type fakeExecutor struct {
	calls int32
}

func (f *fakeExecutor) Execute(ctx context.Context, job Job) JobResult {
	atomic.AddInt32(&f.calls, 1)
	return JobResult{ID: job.ID, Output: job.Args}
}

func instantSleep(ctx context.Context, d time.Duration) {}

func TestRunLoop_EmptyPollRetriesImmediately(t *testing.T) {
	relay := &fakeRelay{nextJobs: []nextJobCall{{}, {}, {job: &Job{ID: "j1", Tool: "x"}}}}
	exec := &fakeExecutor{}
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		runLoop(ctx, relay, exec, NewBackoff(), t.Logf, instantSleep)
		close(done)
	}()

	// Wait for the one real job to be executed and posted, then stop the
	// loop.
	deadline := time.After(2 * time.Second)
	for {
		relay.mu.Lock()
		n := len(relay.postedCalls)
		relay.mu.Unlock()
		if n >= 1 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("timed out waiting for job to be posted")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	<-done

	if got := atomic.LoadInt32(&exec.calls); got != 1 {
		t.Errorf("Execute called %d times, want 1", got)
	}
	relay.mu.Lock()
	defer relay.mu.Unlock()
	if len(relay.postedCalls) != 1 || relay.postedCalls[0].ID != "j1" {
		t.Errorf("postedCalls = %+v", relay.postedCalls)
	}
}

func TestRunLoop_PollErrorBacksOffThenRecovers(t *testing.T) {
	relay := &fakeRelay{nextJobs: []nextJobCall{
		{err: errors.New("boom")},
		{job: &Job{ID: "j2", Tool: "x"}},
	}}
	exec := &fakeExecutor{}
	ctx, cancel := context.WithCancel(context.Background())

	var sleptCount int32
	sleep := func(ctx context.Context, d time.Duration) { atomic.AddInt32(&sleptCount, 1) }

	done := make(chan struct{})
	go func() {
		runLoop(ctx, relay, exec, NewBackoff(), t.Logf, sleep)
		close(done)
	}()

	deadline := time.After(2 * time.Second)
	for {
		relay.mu.Lock()
		n := len(relay.postedCalls)
		relay.mu.Unlock()
		if n >= 1 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("timed out waiting for job to be posted")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	<-done

	if atomic.LoadInt32(&sleptCount) < 1 {
		t.Error("expected at least one backoff sleep after the poll error")
	}
}

func TestRunLoop_PostResultErrorBacksOffThenRecovers(t *testing.T) {
	relay := &fakeRelay{
		nextJobs: []nextJobCall{
			{job: &Job{ID: "j3", Tool: "x"}},
			{job: &Job{ID: "j4", Tool: "x"}},
		},
		postErrs: []error{errors.New("post failed")},
	}
	exec := &fakeExecutor{}
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		runLoop(ctx, relay, exec, NewBackoff(), t.Logf, instantSleep)
		close(done)
	}()

	deadline := time.After(2 * time.Second)
	for {
		relay.mu.Lock()
		n := len(relay.postedCalls)
		relay.mu.Unlock()
		if n >= 2 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("timed out waiting for both jobs to be posted")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	<-done

	relay.mu.Lock()
	defer relay.mu.Unlock()
	if len(relay.postedCalls) != 2 {
		t.Fatalf("postedCalls = %+v", relay.postedCalls)
	}
	if relay.postedCalls[0].ID != "j3" || relay.postedCalls[1].ID != "j4" {
		t.Errorf("postedCalls = %+v", relay.postedCalls)
	}
}

// cancelingPostResultRelay returns one job, then on PostResult cancels the
// context itself (simulating the context being canceled concurrently,
// e.g. by a shutdown signal, right as the result is posted) and returns an
// error -- exercising runLoop's "ctx already done" early-return branch
// after a failed PostResult, distinct from the ordinary backoff-and-retry
// path TestRunLoop_PostResultErrorBacksOffThenRecovers covers.
type cancelingPostResultRelay struct {
	cancel   context.CancelFunc
	returned bool
}

func (r *cancelingPostResultRelay) NextJob(ctx context.Context) (*Job, error) {
	if r.returned {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	r.returned = true
	return &Job{ID: "j5", Tool: "x"}, nil
}

func (r *cancelingPostResultRelay) PostResult(ctx context.Context, result JobResult) error {
	r.cancel()
	return errors.New("post failed after cancel")
}

func TestRunLoop_PostResultErrorAfterContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	relay := &cancelingPostResultRelay{cancel: cancel}
	exec := &fakeExecutor{}

	done := make(chan struct{})
	go func() {
		runLoop(ctx, relay, exec, NewBackoff(), t.Logf, instantSleep)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runLoop did not return after PostResult canceled the context")
	}
}

func TestRunLoop_StopsImmediatelyWhenContextAlreadyCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	relay := &fakeRelay{}
	exec := &fakeExecutor{}

	done := make(chan struct{})
	go func() {
		runLoop(ctx, relay, exec, NewBackoff(), t.Logf, instantSleep)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("runLoop did not return promptly for an already-canceled context")
	}
}

func TestCtxSleep_ReturnsOnTimer(t *testing.T) {
	start := time.Now()
	ctxSleep(context.Background(), 10*time.Millisecond)
	if time.Since(start) < 10*time.Millisecond {
		t.Error("ctxSleep returned before the timer fired")
	}
}

func TestCtxSleep_ReturnsOnContextDone(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	ctxSleep(ctx, time.Hour)
	if time.Since(start) > time.Second {
		t.Error("ctxSleep did not return promptly for a canceled context")
	}
}

func TestRunLoop_PublicWrapper(t *testing.T) {
	// Exercises the public RunLoop entry point (which wires the real
	// ctxSleep) separately from runLoop's own more targeted tests above.
	ctx, cancel := context.WithCancel(context.Background())
	relay := &fakeRelay{}
	exec := &fakeExecutor{}
	done := make(chan struct{})
	go func() {
		RunLoop(ctx, relay, exec, NewBackoff(), t.Logf)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RunLoop did not return after context cancellation")
	}
}

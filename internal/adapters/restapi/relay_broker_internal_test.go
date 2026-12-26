package restapi

import (
	"context"
	"testing"
	"time"
)

func TestRelayBroker_EnqueueJob_NoAgentConnectedFailsFast(t *testing.T) {
	orig := relayEnqueueGraceTimeout
	relayEnqueueGraceTimeout = 5 * time.Millisecond
	defer func() { relayEnqueueGraceTimeout = orig }()

	b := newRelayBroker()
	start := time.Now()
	if _, err := b.EnqueueJob("srv1", "run_shell", `{}`); err != errRelayNoAgentConnected {
		t.Errorf("expected errRelayNoAgentConnected, got %v", err)
	}
	if elapsed := time.Since(start); elapsed < relayEnqueueGraceTimeout {
		t.Errorf("expected EnqueueJob to wait out the grace period, only took %s", elapsed)
	}
}

func TestRelayBroker_NextJob_TimesOutWhenNothingQueued(t *testing.T) {
	b := newRelayBroker()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, ok := b.NextJob(ctx, "srv1"); ok {
		t.Error("expected ok=false on timeout")
	}
}

// TestRelayBroker_EnqueueJob_DeliversToAWaitingPoller proves the
// "connected" signal and the actual handoff are the same atomic
// operation: EnqueueJob only succeeds once NextJob is actually blocked
// waiting, and the exact job queued is what NextJob receives.
func TestRelayBroker_EnqueueJob_DeliversToAWaitingPoller(t *testing.T) {
	b := newRelayBroker()
	got := make(chan *relayJob, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		job, ok := b.NextJob(ctx, "srv1")
		if !ok {
			t.Error("expected a job to arrive")
		}
		got <- job
	}()

	// Give the poller a moment to actually start blocking in NextJob --
	// EnqueueJob's own non-blocking select would otherwise race it and
	// (correctly) report no agent connected.
	time.Sleep(20 * time.Millisecond)
	job, err := b.EnqueueJob("srv1", "run_shell", `{"command":"ls"}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	select {
	case delivered := <-got:
		if delivered != job || delivered.toolName != "run_shell" || delivered.argumentsJSON != `{"command":"ls"}` {
			t.Errorf("unexpected delivered job: %+v", delivered)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected the queued job delivered to the waiting poller")
	}
}

func TestRelayBroker_SubmitResult_UnknownJobIDReportsFalse(t *testing.T) {
	b := newRelayBroker()
	if b.SubmitResult("srv1", "unknown", "x", false) {
		t.Error("expected false for an unknown job id")
	}
	// Also exercise the unknown-serverID-entirely branch (no state created yet).
	if b.SubmitResult("never-seen-server", "unknown", "x", false) {
		t.Error("expected false for an unknown serverID")
	}
}

// TestRelayBroker_EnqueueThenSubmitResult_WaitResultReceivesIt proves the
// full happy path: a job enqueued to a waiting poller, then resolved via
// SubmitResult, is what WaitResult returns.
func TestRelayBroker_EnqueueThenSubmitResult_WaitResultReceivesIt(t *testing.T) {
	b := newRelayBroker()
	pollerDone := make(chan struct{})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		b.NextJob(ctx, "srv1")
		close(pollerDone)
	}()
	time.Sleep(20 * time.Millisecond)
	job, err := b.EnqueueJob("srv1", "run_shell", `{}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	<-pollerDone

	if !b.SubmitResult("srv1", job.id, "file1\nfile2", false) {
		t.Fatal("expected SubmitResult to find the in-flight job")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	output, isError, timedOut := b.WaitResult(ctx, job)
	if timedOut || isError || output != "file1\nfile2" {
		t.Errorf("unexpected WaitResult: output=%q isError=%v timedOut=%v", output, isError, timedOut)
	}
}

// TestRelayBroker_WaitResult_TimesOutAndClearsInFlight proves a timed-out
// wait removes the job from inFlight -- a late SubmitResult racing it must
// then report false (dropped, not delivered to anyone).
func TestRelayBroker_WaitResult_TimesOutAndClearsInFlight(t *testing.T) {
	b := newRelayBroker()
	pollerDone := make(chan struct{})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		b.NextJob(ctx, "srv1")
		close(pollerDone)
	}()
	time.Sleep(20 * time.Millisecond)
	job, err := b.EnqueueJob("srv1", "run_shell", `{}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	<-pollerDone

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, _, timedOut := b.WaitResult(ctx, job)
	if !timedOut {
		t.Fatal("expected WaitResult to time out")
	}
	if b.SubmitResult("srv1", job.id, "too-late", false) {
		t.Error("expected a result racing the timeout to report not-found (already cleared)")
	}
}

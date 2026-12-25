package main

import (
	"errors"
	"testing"
	"time"
)

func TestRunWithCeiling_ReturnsTheCheckOwnErrorWhenItFinishesInTime(t *testing.T) {
	want := errors.New("boom")
	err := runWithCeiling(func() error { return want })
	if !errors.Is(err, want) {
		t.Errorf("expected the check's own error to pass through, got %v", err)
	}
}

func TestRunWithCeiling_NilWhenTheCheckSucceedsInTime(t *testing.T) {
	if err := runWithCeiling(func() error { return nil }); err != nil {
		t.Errorf("expected nil, got %v", err)
	}
}

// TestRunWithCeiling_TimesOutRatherThanBlockingForever is the regression
// test for the real incident this backstop exists for: a check that never
// returns (whatever the reason -- a future bug, an unresponsive
// dependency) must not block the whole run forever. Shrinks
// maxCheckRuntime instead of actually waiting 15 real minutes.
func TestRunWithCeiling_TimesOutRatherThanBlockingForever(t *testing.T) {
	orig := maxCheckRuntime
	maxCheckRuntime = 20 * time.Millisecond
	defer func() { maxCheckRuntime = orig }()

	neverReturns := make(chan struct{}) // never closed
	err := runWithCeiling(func() error {
		<-neverReturns
		return nil
	})
	if err == nil {
		t.Fatal("expected a ceiling-exceeded error, got nil")
	}
}

func TestRunChecks_CountsPassFailSkip(t *testing.T) {
	checks := []check{
		{"ok", func() error { return nil }},
		{"bad", func() error { return errors.New("x") }},
		{"skipped", func() error { return skip("not configured") }},
	}
	passed, failed, skipped := runChecks(checks)
	if passed != 1 || failed != 1 || skipped != 1 {
		t.Errorf("expected 1/1/1, got passed=%d failed=%d skipped=%d", passed, failed, skipped)
	}
}

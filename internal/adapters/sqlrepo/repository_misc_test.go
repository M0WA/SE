package sqlrepo_test

import (
	"context"
	"testing"
	"time"

	"searchengine/internal/domain"
)

// TestDocumentIDsAfter_ResumesFromCheckpoint is DocumentIDsAfter's first
// real test -- it previously had no coverage at all. Confirms it lists only
// IDs sorting after afterID (RunEmbeddingRecomputeJob's resume checkpoint),
// in id order, and that an empty afterID lists every document.
func TestDocumentIDsAfter_ResumesFromCheckpoint(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	for _, id := range []string{"a", "b", "c"} {
		doc := domain.Document{ID: id, URL: "https://example.com/" + id, Title: id, Text: id}
		if err := repo.SaveDocument(ctx, doc, nil, 1, 1); err != nil {
			t.Fatalf("saving %s: %v", id, err)
		}
	}

	all, err := repo.DocumentIDsAfter(ctx, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := all; len(got) != 3 || got[0] != "a" || got[1] != "b" || got[2] != "c" {
		t.Errorf("expected [a b c] for an empty checkpoint, got %v", got)
	}

	after, err := repo.DocumentIDsAfter(ctx, "a")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(after) != 2 || after[0] != "b" || after[1] != "c" {
		t.Errorf("expected [b c] after checkpoint \"a\", got %v", after)
	}

	none, err := repo.DocumentIDsAfter(ctx, "z")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(none) != 0 {
		t.Errorf("expected no ids after the last one, got %v", none)
	}
}

// TestScheduledCrawlByJobID_RoundTrips is ScheduledCrawlByJobID's first real
// test -- it previously had no coverage at all. Confirms it finds the
// schedule whose job_id was just set by MarkScheduledCrawlRun, and reports
// found=false for a job_id that belongs to no schedule (including the
// default "" every freshly created schedule starts with).
func TestScheduledCrawlByJobID_RoundTrips(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	now := time.Now().UTC()
	s := newScheduledCrawl("sched-1", 30, now.Add(30*time.Minute))
	if err := repo.CreateScheduledCrawl(ctx, s); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if _, found, err := repo.ScheduledCrawlByJobID(ctx, "job-never-set"); err != nil || found {
		t.Errorf("expected found=false for an unknown job id, got found=%v err=%v", found, err)
	}

	if err := repo.MarkScheduledCrawlRun(ctx, "sched-1", now, now.Add(30*time.Minute), true, true, 1, "job-1"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got, found, err := repo.ScheduledCrawlByJobID(ctx, "job-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !found {
		t.Fatal("expected found=true for the just-set job id")
	}
	if got.ID != "sched-1" || got.JobID != "job-1" {
		t.Errorf("expected to find sched-1 with job_id job-1, got %+v", got)
	}

	// Clearing job_id (a run finishing) makes the old job id unfindable again.
	if err := repo.MarkScheduledCrawlRun(ctx, "sched-1", now, now.Add(30*time.Minute), true, false, 2, ""); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, found, err := repo.ScheduledCrawlByJobID(ctx, "job-1"); err != nil || found {
		t.Errorf("expected found=false once job_id is cleared, got found=%v err=%v", found, err)
	}
}

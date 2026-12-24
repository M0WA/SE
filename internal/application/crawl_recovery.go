package application

import (
	"context"
	"errors"
	"log"
	"time"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// ErrCrawlInterruptedByRestart is the failure reason recorded for a job
// that was still queued or running when crawl-server stopped and can't be
// safely resumed (it needed credentials that were never persisted).
var ErrCrawlInterruptedByRestart = errors.New("crawl-server restarted before this job finished")

// RecoverInterruptedCrawls runs once at crawl-server startup: a job left
// queued/running when the process stopped has no goroutine working it,
// so without this it'd show "running" forever.
//
// A job needing a cookie/Basic auth can't resume (credentials aren't
// persisted) -- marked failed with ErrCrawlInterruptedByRestart. Every
// other job resumes in place under its existing ID, restarting from the
// same seeds (safe: document IDs are idempotent), with PrioritizeUnindexed
// forced on so the remaining budget reaches missing pages first.
//
// MaxPages is shrunk by PagesCrawled already spent, so repeated restarts
// don't reset the budget; one already past budget is marked done instead.
//
// schedules is nil-safe (a caller with no ScheduledCrawlStore just skips the
// in-progress cleanup below), but cmd/crawl always has one. When a recovered
// job belongs to a schedule (ScheduledCrawlByJobID finds one whose JobID
// equals this job's ID), that schedule's in_progress flag only gets cleared
// here, via onDone or the immediate-done branch below -- never by
// ResetStaleInProgress, which deliberately leaves a job this function just
// resumed alone (see its own doc comment). Without this, a crawl-server
// restart mid-run left in_progress stuck true forever even once the resumed
// job went on to finish normally, permanently blocking that schedule's next
// run/"Run now" with ports.ErrScheduledCrawlInProgress -- confirmed in
// production against example.com's schedule.
func RecoverInterruptedCrawls(
	ctx context.Context,
	jobs ports.CrawlJobStore,
	schedules ports.ScheduledCrawlStore,
	resume func(jobID string, opts ports.CrawlOptions, onDone func()),
) (recovered, abandoned int, err error) {
	all, err := jobs.List(ctx)
	if err != nil {
		return 0, 0, err
	}
	for _, j := range all {
		if j.Status != domain.CrawlJobQueued && j.Status != domain.CrawlJobRunning {
			continue
		}
		if j.Request.HasCookie || j.Request.HasBasicAuth {
			if failErr := jobs.MarkFailed(ctx, j.ID, ErrCrawlInterruptedByRestart); failErr != nil {
				return recovered, abandoned, failErr
			}
			abandoned++
			continue
		}
		remainingMaxPages := j.Request.MaxPages
		if remainingMaxPages > 0 {
			remainingMaxPages -= j.PagesCrawled
			if remainingMaxPages <= 0 {
				if doneErr := jobs.MarkDone(ctx, j.ID); doneErr != nil {
					return recovered, abandoned, doneErr
				}
				clearScheduleInProgressForJob(schedules, j.ID)
				recovered++
				continue
			}
		}
		opts := ports.CrawlOptions{
			SeedURLs:            j.Request.SeedURLs,
			MaxPages:            remainingMaxPages,
			RespectRobots:       j.Request.RespectRobots,
			UserAgent:           j.Request.UserAgent,
			LinkScope:           j.Request.LinkScope,
			UseSitemap:          j.Request.UseSitemap,
			FetchTimeoutSeconds: j.Request.FetchTimeoutSeconds,
			MinTextLength:       j.Request.MinTextLength,
			CrawlDelayMs:        j.Request.CrawlDelayMs,
			MaxResponseKB:       j.Request.MaxResponseKB,
			PrioritizeUnindexed: true,
		}
		resume(j.ID, opts, func() { clearScheduleInProgressForJob(schedules, j.ID) })
		recovered++
	}
	return recovered, abandoned, nil
}

// clearScheduleInProgressForJob finds the schedule (if any) whose JobID is
// jobID and advances it exactly as TriggerDueCrawls' own onDone would have,
// had the process not restarted mid-run: lastRunAt/nextRunAt move to now,
// enabled follows Recurring/MaxRuns same as scheduler.go's stillEnabled, and
// RunCount is read back as-is (already incremented by the original
// trigger-time MarkScheduledCrawlRun call, so it must not be incremented
// again here). A no-op when schedules is nil, no schedule references jobID,
// or the lookup/update itself fails (logged, never fatal to recovery).
func clearScheduleInProgressForJob(schedules ports.ScheduledCrawlStore, jobID string) {
	if schedules == nil {
		return
	}
	ctx := context.Background()
	s, found, err := schedules.ScheduledCrawlByJobID(ctx, jobID)
	if err != nil {
		log.Printf("looking up scheduled crawl for recovered job %s: %v", jobID, err)
		return
	}
	if !found {
		return
	}
	finishedAt := time.Now()
	interval := time.Duration(s.IntervalMinutes) * time.Minute
	// Re-check Enabled against this fresh read (s was looked up moments ago by
	// ScheduledCrawlByJobID) rather than assuming it's still true -- same
	// reasoning as scheduler.go's onDone: don't silently re-enable a schedule
	// the user disabled while its job was mid-recovery.
	stillEnabled := s.Enabled && s.Recurring && (s.MaxRuns <= 0 || s.RunCount < s.MaxRuns)
	if err := schedules.MarkScheduledCrawlRun(ctx, s.ID, finishedAt, finishedAt.Add(interval), stillEnabled, false, s.RunCount, ""); err != nil {
		log.Printf("clearing in-progress for scheduled crawl %s (recovered job %s): %v", s.ID, jobID, err)
	}
}

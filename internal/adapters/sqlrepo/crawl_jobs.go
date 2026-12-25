package sqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"searchengine/internal/domain"
)

// crawlJobColumns lists crawl_jobs' columns in the fixed order every
// query/scan here uses (same convention as scheduledCrawlColumns).
const crawlJobColumns = "id, request, status, pages_crawled, error, created_at, started_at, finished_at"

// Create persists a new crawl job in domain.CrawlJobQueued status; unlike
// the in-memory domain.CrawlJobStore, this survives a crawl-server restart
// (see ports.CrawlJobStore's doc comment).
func (r *Repository) Create(ctx context.Context, req domain.CrawlJobRequest) (domain.CrawlJob, error) {
	reqJSON, err := json.Marshal(req)
	if err != nil {
		return domain.CrawlJob{}, fmt.Errorf("encoding crawl job request: %w", err)
	}
	job := domain.CrawlJob{
		ID: domain.NewCrawlJobID(), Request: req, Status: domain.CrawlJobQueued,
		CreatedAt: time.Now().UTC(),
	}
	insertSQL := `INSERT INTO crawl_jobs (` + crawlJobColumns + `) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`
	_, err = r.db.ExecContext(ctx, insertSQL,
		job.ID, string(reqJSON), string(job.Status), job.PagesCrawled, job.Error,
		job.CreatedAt.Format(crawledAtLayout), nil, nil,
	)
	if err != nil {
		return domain.CrawlJob{}, fmt.Errorf("creating crawl job: %w", err)
	}
	return job, nil
}

func (r *Repository) MarkRunning(ctx context.Context, id string) error {
	updateSQL := `UPDATE crawl_jobs SET status = ?, started_at = ? WHERE id = ?`
	_, err := r.db.ExecContext(ctx, updateSQL, string(domain.CrawlJobRunning), time.Now().UTC().Format(crawledAtLayout), id)
	if err != nil {
		return fmt.Errorf("marking crawl job %s running: %w", id, err)
	}
	return nil
}

// AppendPage records a page's outcome and, if indexed, advances
// pages_crawled -- both in one transaction so a concurrent Get never sees
// one without the other. A since-evicted job ID is a silent no-op,
// matching the in-memory store.
func (r *Repository) AppendPage(ctx context.Context, id string, ev domain.CrawlPageEvent) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("starting transaction: %w", err)
	}
	defer tx.Rollback()

	insertSQL := `INSERT INTO crawl_job_pages
	                    (job_id, url, status, title, error, doc_length, links_found, duration_ms, fetched_at)
	                    SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?
	                    WHERE EXISTS (SELECT 1 FROM crawl_jobs WHERE id = ?)`
	res, err := tx.ExecContext(ctx, insertSQL,
		id, ev.URL, string(ev.Status), ev.Title, ev.Error, ev.DocLength, ev.LinksFound, ev.DurationMs,
		ev.FetchedAt.UTC().Format(crawledAtLayout), id,
	)
	if err != nil {
		return fmt.Errorf("appending crawl job page: %w", err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return tx.Commit() // job doesn't exist (evicted/never created) -- no-op, not an error
	}
	if ev.Status == domain.CrawlPageIndexed {
		incSQL := `UPDATE crawl_jobs SET pages_crawled = pages_crawled + 1 WHERE id = ?`
		if _, err := tx.ExecContext(ctx, incSQL, id); err != nil {
			return fmt.Errorf("incrementing pages_crawled: %w", err)
		}
	}
	return tx.Commit()
}

func (r *Repository) MarkDone(ctx context.Context, id string) error {
	updateSQL := `UPDATE crawl_jobs SET status = ?, finished_at = ? WHERE id = ?`
	_, err := r.db.ExecContext(ctx, updateSQL, string(domain.CrawlJobDone), time.Now().UTC().Format(crawledAtLayout), id)
	if err != nil {
		return fmt.Errorf("marking crawl job %s done: %w", id, err)
	}
	return nil
}

func (r *Repository) MarkFailed(ctx context.Context, id string, failErr error) error {
	updateSQL := `UPDATE crawl_jobs SET status = ?, error = ?, finished_at = ? WHERE id = ?`
	_, err := r.db.ExecContext(ctx, updateSQL, string(domain.CrawlJobFailed), failErr.Error(), time.Now().UTC().Format(crawledAtLayout), id)
	if err != nil {
		return fmt.Errorf("marking crawl job %s failed: %w", id, err)
	}
	return nil
}

func (r *Repository) MarkCancelled(ctx context.Context, id string) error {
	updateSQL := `UPDATE crawl_jobs SET status = ?, finished_at = ? WHERE id = ?`
	_, err := r.db.ExecContext(ctx, updateSQL, string(domain.CrawlJobCancelled), time.Now().UTC().Format(crawledAtLayout), id)
	if err != nil {
		return fmt.Errorf("marking crawl job %s cancelled: %w", id, err)
	}
	return nil
}

// Get returns the job and its page events, oldest first (crawl_job_pages'
// auto-increment order). Returns domain.ErrCrawlJobNotFound if no job with
// this ID exists.
func (r *Repository) Get(ctx context.Context, id string) (domain.CrawlJob, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+crawlJobColumns+` FROM crawl_jobs WHERE id = ?`, id)
	job, err := scanCrawlJob(row)
	if err == sql.ErrNoRows {
		return domain.CrawlJob{}, domain.ErrCrawlJobNotFound
	}
	if err != nil {
		return domain.CrawlJob{}, fmt.Errorf("querying crawl job: %w", err)
	}

	rows, err := r.db.QueryContext(ctx, `SELECT url, status, title, error, doc_length, links_found, duration_ms, fetched_at
		 FROM crawl_job_pages WHERE job_id = ? ORDER BY id ASC`, id)
	if err != nil {
		return domain.CrawlJob{}, fmt.Errorf("querying crawl job pages: %w", err)
	}
	pages, err := collectRows(rows, func(s scanner) (domain.CrawlPageEvent, error) {
		ev, err := scanCrawlPageEvent(s)
		if err != nil {
			return domain.CrawlPageEvent{}, fmt.Errorf("scanning crawl job page: %w", err)
		}
		return ev, nil
	})
	if err != nil {
		return domain.CrawlJob{}, err
	}
	job.Pages = pages
	return job, nil
}

// List returns every retained job's summary (no per-page detail -- see
// Get for that), most recently created first.
func (r *Repository) List(ctx context.Context) ([]domain.CrawlJobSummary, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+crawlJobColumns+` FROM crawl_jobs ORDER BY created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("querying crawl jobs: %w", err)
	}
	out, err := collectRows(rows, scanCrawlJobSummary)
	// Preserve the pre-refactor zero-rows result: an empty, non-nil slice,
	// since the original loop here started from "out := []domain.CrawlJobSummary{}"
	// rather than collectRows' own "var out []T" (nil on zero rows).
	if err == nil && out == nil {
		out = []domain.CrawlJobSummary{}
	}
	return out, err
}

// ListActive returns every Queued/Running job -- cheap and targeted,
// unlike List's full-table scan -- used to check for an already-active
// crawl of the same seed before starting a new one (see
// restapi.Handler.TriggerScheduledCrawl).
func (r *Repository) ListActive(ctx context.Context) ([]domain.CrawlJobSummary, error) {
	query := `SELECT ` + crawlJobColumns + ` FROM crawl_jobs WHERE status = ? OR status = ? ORDER BY created_at DESC`
	rows, err := r.db.QueryContext(ctx, query, string(domain.CrawlJobQueued), string(domain.CrawlJobRunning))
	if err != nil {
		return nil, fmt.Errorf("querying active crawl jobs: %w", err)
	}
	out, err := collectRows(rows, scanCrawlJobSummary)
	if err == nil && out == nil {
		out = []domain.CrawlJobSummary{}
	}
	return out, err
}

// PruneCrawlJobs deletes every crawl job beyond the maxRetained most
// recent, cascading to crawl_job_pages -- called periodically by
// cmd/crawl's maintenance ticker, not part of ports.CrawlJobStore since no
// handler triggers it directly.
func (r *Repository) PruneCrawlJobs(ctx context.Context, maxRetained int) error {
	if maxRetained <= 0 {
		return nil
	}
	deleteSQL := `DELETE FROM crawl_jobs WHERE id NOT IN (
	                      SELECT id FROM (
	                        SELECT id FROM crawl_jobs ORDER BY created_at DESC LIMIT ?
	                      ) AS keep
	                    )`
	if _, err := r.db.ExecContext(ctx, deleteSQL, maxRetained); err != nil {
		return fmt.Errorf("pruning crawl jobs: %w", err)
	}
	return nil
}

// DeleteEndedCrawlJobs deletes every done/failed/cancelled job (cascading
// to crawl_job_pages) and reports how many were removed -- backs the admin
// Jobs page's "Clear ended jobs" button. Unlike PruneCrawlJobs, it always
// leaves queued/running jobs alone regardless of count.
func (r *Repository) DeleteEndedCrawlJobs(ctx context.Context) (int, error) {
	deleteSQL := `DELETE FROM crawl_jobs WHERE status IN (?, ?, ?)`
	res, err := r.db.ExecContext(ctx, deleteSQL,
		string(domain.CrawlJobDone), string(domain.CrawlJobFailed), string(domain.CrawlJobCancelled))
	if err != nil {
		return 0, fmt.Errorf("deleting ended crawl jobs: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("counting deleted crawl jobs: %w", err)
	}
	return int(n), nil
}

func scanCrawlJob(row scanner) (domain.CrawlJob, error) {
	var job domain.CrawlJob
	var reqJSON, status, createdAt string
	var startedAt, finishedAt sql.NullString
	if err := row.Scan(&job.ID, &reqJSON, &status, &job.PagesCrawled, &job.Error,
		&createdAt, &startedAt, &finishedAt); err != nil {
		return domain.CrawlJob{}, err
	}
	if err := json.Unmarshal([]byte(reqJSON), &job.Request); err != nil {
		return domain.CrawlJob{}, fmt.Errorf("decoding crawl job request: %w", err)
	}
	job.Status = domain.CrawlJobStatus(status)
	job.CreatedAt = parseCrawledAt(createdAt)
	job.StartedAt = parseNullableCrawledAt(startedAt)
	job.FinishedAt = parseNullableCrawledAt(finishedAt)
	return job, nil
}

// scanCrawlJobSummary scans a crawl_jobs row via scanCrawlJob and narrows it
// to domain.CrawlJobSummary -- the subset List and ListActive expose (no
// per-page detail -- see Get for that). Kept as its own named function,
// rather than an inline closure, since both callers share it verbatim.
func scanCrawlJobSummary(row scanner) (domain.CrawlJobSummary, error) {
	job, err := scanCrawlJob(row)
	if err != nil {
		return domain.CrawlJobSummary{}, fmt.Errorf("scanning crawl job: %w", err)
	}
	return domain.CrawlJobSummary{
		ID: job.ID, Request: job.Request, Status: job.Status,
		PagesCrawled: job.PagesCrawled, Error: job.Error,
		CreatedAt: job.CreatedAt, StartedAt: job.StartedAt, FinishedAt: job.FinishedAt,
	}, nil
}

func scanCrawlPageEvent(row scanner) (domain.CrawlPageEvent, error) {
	var ev domain.CrawlPageEvent
	var status, fetchedAt string
	if err := row.Scan(&ev.URL, &status, &ev.Title, &ev.Error,
		&ev.DocLength, &ev.LinksFound, &ev.DurationMs, &fetchedAt); err != nil {
		return domain.CrawlPageEvent{}, err
	}
	ev.Status = domain.CrawlPageStatus(status)
	ev.FetchedAt = parseCrawledAt(fetchedAt)
	return ev, nil
}

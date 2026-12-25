package sqlrepo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// documentJobColumns lists document_jobs' columns in the fixed order every
// query/scan here uses, EXCLUDING data -- a legacy column no code reads or
// writes meaningfully anymore (see this table's own CREATE TABLE comment
// in dialect.go for why it's kept, unused, rather than dropped).
const documentJobColumns = "id, filename, content_type, size, source, index_vocabulary, status, error, doc_id, created_at, started_at, finished_at"

// Create persists a new Document job in domain.DocumentJobQueued status.
// data is always written as an empty, non-nil slice -- the column is
// NOT NULL with no default in every dialect's already-deployed schema, so
// this is the zero-risk way to stop actually retaining upload content
// without a live ALTER TABLE (see dialect.go's own comment).
func (r *Repository) CreateDocumentJob(ctx context.Context, filename, contentType string, size int64, source domain.DocumentJobSource, indexVocabulary bool) (domain.DocumentJob, error) {
	job := domain.DocumentJob{
		ID: domain.NewDocumentJobID(), Filename: filename, ContentType: contentType, Size: size,
		Source: source, IndexVocabulary: indexVocabulary, Status: domain.DocumentJobQueued,
		CreatedAt: time.Now().UTC(),
	}
	insertSQL := `INSERT INTO document_jobs (` + documentJobColumns + `, data) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	_, err := r.db.ExecContext(ctx, insertSQL,
		job.ID, job.Filename, job.ContentType, job.Size, string(job.Source), job.IndexVocabulary,
		string(job.Status), job.Error, job.DocID, job.CreatedAt.Format(crawledAtLayout), nil, nil, []byte{},
	)
	if err != nil {
		return domain.DocumentJob{}, fmt.Errorf("creating document job: %w", err)
	}
	return job, nil
}

func (r *Repository) MarkDocumentJobRunning(ctx context.Context, id string) error {
	updateSQL := `UPDATE document_jobs SET status = ?, started_at = ? WHERE id = ?`
	_, err := r.db.ExecContext(ctx, updateSQL, string(domain.DocumentJobRunning), time.Now().UTC().Format(crawledAtLayout), id)
	if err != nil {
		return fmt.Errorf("marking document job %s running: %w", id, err)
	}
	return nil
}

func (r *Repository) MarkDocumentJobDone(ctx context.Context, id, docID string, size int64) error {
	updateSQL := `UPDATE document_jobs SET status = ?, doc_id = ?, size = ?, finished_at = ? WHERE id = ?`
	_, err := r.db.ExecContext(ctx, updateSQL, string(domain.DocumentJobDone), docID, size, time.Now().UTC().Format(crawledAtLayout), id)
	if err != nil {
		return fmt.Errorf("marking document job %s done: %w", id, err)
	}
	return nil
}

func (r *Repository) MarkDocumentJobFailed(ctx context.Context, id string, failErr error) error {
	updateSQL := `UPDATE document_jobs SET status = ?, error = ?, finished_at = ? WHERE id = ?`
	_, err := r.db.ExecContext(ctx, updateSQL, string(domain.DocumentJobFailed), failErr.Error(), time.Now().UTC().Format(crawledAtLayout), id)
	if err != nil {
		return fmt.Errorf("marking document job %s failed: %w", id, err)
	}
	return nil
}

// GetDocumentJob returns domain.ErrDocumentJobNotFound if no job with this
// ID exists.
func (r *Repository) GetDocumentJob(ctx context.Context, id string) (domain.DocumentJob, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+documentJobColumns+` FROM document_jobs WHERE id = ?`, id)
	job, err := scanDocumentJob(row)
	if err == sql.ErrNoRows {
		return domain.DocumentJob{}, domain.ErrDocumentJobNotFound
	}
	if err != nil {
		return domain.DocumentJob{}, fmt.Errorf("querying document job: %w", err)
	}
	return job, nil
}

// ListDocumentJobs returns every retained job, most recently created first.
func (r *Repository) ListDocumentJobs(ctx context.Context) ([]domain.DocumentJob, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+documentJobColumns+` FROM document_jobs ORDER BY created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("querying document jobs: %w", err)
	}
	out, err := collectRows(rows, func(s scanner) (domain.DocumentJob, error) {
		job, err := scanDocumentJob(s)
		if err != nil {
			return domain.DocumentJob{}, fmt.Errorf("scanning document job: %w", err)
		}
		return job, nil
	})
	// Preserve the pre-refactor zero-rows result: an empty, non-nil slice,
	// since the original loop here started from "out := []domain.DocumentJob{}"
	// rather than collectRows' own "var out []T" (nil on zero rows).
	if err == nil && out == nil {
		out = []domain.DocumentJob{}
	}
	return out, err
}

// DeleteDocumentJob removes the job row, plus -- if it finished indexing
// one -- the resulting Document itself (postings,
// embeddings, links, versions all cascade with it, via DeleteDocument).
// ports.ErrDocumentNotFound from that step is tolerated, not propagated --
// the indexed document may have already been removed independently (e.g.
// a content-dedup merge, or a direct delete from the Documents page), and
// that's not a reason to block deleting the job itself.
func (r *Repository) DeleteDocumentJob(ctx context.Context, id string) error {
	job, err := r.GetDocumentJob(ctx, id)
	if err != nil {
		return err
	}
	if job.DocID != "" {
		if err := r.DeleteDocument(ctx, job.DocID); err != nil && !errors.Is(err, ports.ErrDocumentNotFound) {
			return fmt.Errorf("deleting document job %s's indexed document: %w", id, err)
		}
	}
	if _, err := r.db.ExecContext(ctx, `DELETE FROM document_jobs WHERE id = ?`, id); err != nil {
		return fmt.Errorf("deleting document job %s: %w", id, err)
	}
	return nil
}

func scanDocumentJob(row scanner) (domain.DocumentJob, error) {
	var job domain.DocumentJob
	var source, status, createdAt string
	var startedAt, finishedAt sql.NullString
	if err := row.Scan(&job.ID, &job.Filename, &job.ContentType, &job.Size, &source, &job.IndexVocabulary,
		&status, &job.Error, &job.DocID, &createdAt, &startedAt, &finishedAt); err != nil {
		return domain.DocumentJob{}, err
	}
	job.Source = domain.DocumentJobSource(source)
	job.Status = domain.DocumentJobStatus(status)
	job.CreatedAt = parseCrawledAt(createdAt)
	job.StartedAt = parseNullableCrawledAt(startedAt)
	job.FinishedAt = parseNullableCrawledAt(finishedAt)
	return job, nil
}

package application

import (
	"context"
	"errors"
	"log"
	"time"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// SearchReindexBatchSize is how many documents a rebuild fetches IDs for at
// once and how often it checkpoints progress (status, heartbeat, cancel
// check). Documents inside a batch are rebuilt one at a time, each in its
// own short transaction, so a crawl writer is never blocked for more than
// one document.
const SearchReindexBatchSize = 50

// SearchReindexStaleAfter is how old a rebuild's heartbeat may get before
// the run is considered dead (its process was killed): a new Start may then
// take it over and Cancel may finish it, so the admin UI can never get stuck
// on a run nobody is executing.
const SearchReindexStaleAfter = 5 * time.Minute

var (
	// ErrSearchReindexRunning is returned by StartSearchReindex while a
	// rebuild with a live heartbeat exists.
	ErrSearchReindexRunning = errors.New("a search index rebuild is already in progress")
	// ErrSearchReindexNotRunning is returned by RequestSearchReindexCancel
	// when no rebuild is in progress.
	ErrSearchReindexNotRunning = errors.New("no search index rebuild is in progress")
)

// SearchReindexDeps bundles what a rebuild needs. TitleWeight and
// EmbeddingTitleWeight are closures over live settings, re-read per batch
// (and per document) so a settings change takes effect mid-run; nil means
// 1 and 0 respectively.
type SearchReindexDeps struct {
	Repo      ports.SearchIndexRepository
	Embedders map[string]ports.EmbeddingProvider
	Settings  ports.SettingsStore
	// TitleWeight is the crawl-time "title repeated N times" setting
	// (OperationalSettings.TitleWeight), so a rebuild indexes titles exactly
	// like a crawl does.
	TitleWeight func() int
	// EmbeddingTitleWeight blends title and body for the hash vector, like
	// sqlCrawlerService.Crawl does.
	EmbeddingTitleWeight func() float64
}

func (d SearchReindexDeps) titleWeight() int {
	if d.TitleWeight == nil {
		return 1
	}
	return d.TitleWeight()
}

func (d SearchReindexDeps) embeddingTitleWeight() float64 {
	if d.EmbeddingTitleWeight == nil {
		return 0
	}
	return d.EmbeddingTitleWeight()
}

// SearchReindexResult reports what a rebuild did in the run that returned it
// (cumulative across a resume).
type SearchReindexResult struct {
	Documents      int
	Failed         int
	Skipped        int
	HashEmbeddings int
	Canceled       bool
}

// LoadSearchReindexStatus reads the persisted status back -- a nil settings,
// store error, missing key or bad value all just return the zero value.
func LoadSearchReindexStatus(ctx context.Context, settings ports.SettingsStore) domain.SearchReindexStatus {
	return loadJSONStatus[domain.SearchReindexStatus](ctx, settings, ports.SettingsKeySearchReindexStatus, "search reindex status")
}

func saveSearchReindexStatus(ctx context.Context, settings ports.SettingsStore, status domain.SearchReindexStatus) {
	saveJSONStatus(ctx, settings, ports.SettingsKeySearchReindexStatus, "search reindex status", status)
}

// SearchReindexActive reports whether status describes a rebuild that is
// really running: in progress with a heartbeat younger than
// SearchReindexStaleAfter.
func SearchReindexActive(status domain.SearchReindexStatus, now time.Time) bool {
	return status.InProgress && now.Sub(status.HeartbeatAt) < SearchReindexStaleAfter
}

// SearchReindexCancelRequested reports whether an admin asked the running
// rebuild to stop (and the worker has not honored it yet).
func SearchReindexCancelRequested(ctx context.Context, settings ports.SettingsStore) bool {
	if settings == nil {
		return false
	}
	value, found, err := settings.GetSetting(ctx, ports.SettingsKeySearchReindexCancel)
	return err == nil && found && value == "true"
}

func setSearchReindexCancel(ctx context.Context, settings ports.SettingsStore, requested bool) {
	value := ""
	if requested {
		value = "true"
	}
	if settings == nil {
		return
	}
	if err := settings.SaveSetting(ctx, ports.SettingsKeySearchReindexCancel, value); err != nil {
		log.Printf("saving search reindex cancel flag: %v", err)
	}
}

// StartSearchReindex begins a fresh rebuild of every document indexed by an
// older tokenizer, in a background goroutine on its own context (never the
// caller's request context -- a client disconnect must not abort a run that
// can take hours). The in-progress status is persisted before it returns, so
// the very next status poll already sees the run. It returns
// ErrSearchReindexRunning while another run has a live heartbeat; a dead
// run's stale status is taken over.
func StartSearchReindex(ctx context.Context, d SearchReindexDeps) error {
	status := LoadSearchReindexStatus(ctx, d.Settings)
	if SearchReindexActive(status, time.Now()) {
		return ErrSearchReindexRunning
	}
	fresh := beginFreshSearchReindex(ctx, d.Settings, status)
	go func() {
		if _, err := runSearchReindex(context.Background(), d, fresh, "", true); err != nil {
			log.Printf("rebuilding search index: %v", err)
		}
	}()
	return nil
}

// beginFreshSearchReindex persists the in-progress status of a brand new
// run and clears any cancel request left over from an earlier one. Counters
// restart, but the last finished run's summary fields (LastRunAt,
// CompletedVersion) stay visible until this run produces its own.
func beginFreshSearchReindex(ctx context.Context, settings ports.SettingsStore, previous domain.SearchReindexStatus) domain.SearchReindexStatus {
	now := time.Now().UTC()
	fresh := domain.SearchReindexStatus{
		InProgress:       true,
		StartedAt:        now,
		HeartbeatAt:      now,
		LastRunAt:        previous.LastRunAt,
		TargetVersion:    domain.TokenizerVersion,
		CompletedVersion: previous.CompletedVersion,
	}
	setSearchReindexCancel(ctx, settings, false)
	saveSearchReindexStatus(ctx, settings, fresh)
	return fresh
}

// RunSearchReindex runs a rebuild synchronously on the caller's context --
// the blocking core StartSearchReindex and ResumeStaleSearchReindexIfAny
// wrap in a goroutine. resumeFromID "" is a fresh pass over everything
// outdated (counters restart); a previous run's LastDocID continues that
// run with its counts carried forward.
func RunSearchReindex(ctx context.Context, d SearchReindexDeps, resumeFromID string) (SearchReindexResult, error) {
	status := LoadSearchReindexStatus(ctx, d.Settings)
	fresh := resumeFromID == ""
	if fresh {
		status = beginFreshSearchReindex(ctx, d.Settings, status)
	}
	return runSearchReindex(ctx, d, status, resumeFromID, fresh)
}

// ResumeStaleSearchReindexIfAny continues a rebuild a previous instance was
// killed in the middle of (InProgress left true by a restart), from its
// LastDocID checkpoint with its counts carried forward, instead of leaving
// it stuck or discarding the progress. A run an admin had asked to cancel is
// finished as cancelled rather than resumed. Returns whether a resume was
// started; nil settings or no in-progress run is a no-op.
func ResumeStaleSearchReindexIfAny(ctx context.Context, d SearchReindexDeps) bool {
	if d.Settings == nil {
		return false
	}
	status := LoadSearchReindexStatus(ctx, d.Settings)
	if !status.InProgress {
		return false
	}
	if SearchReindexCancelRequested(ctx, d.Settings) {
		finishCanceled(ctx, d.Settings, &status)
		return false
	}
	status.HeartbeatAt = time.Now().UTC()
	saveSearchReindexStatus(ctx, d.Settings, status)
	go func() {
		if _, err := runSearchReindex(context.Background(), d, status, status.LastDocID, false); err != nil {
			log.Printf("resuming interrupted search index rebuild: %v", err)
		}
	}()
	return true
}

// RequestSearchReindexCancel asks the running rebuild to stop at its next
// batch boundary (at most SearchReindexBatchSize documents away). A rebuild
// whose heartbeat is stale has no process to honor the request, so it is
// finished on the spot instead. Returns ErrSearchReindexNotRunning when
// there is nothing to cancel.
func RequestSearchReindexCancel(ctx context.Context, settings ports.SettingsStore) error {
	status := LoadSearchReindexStatus(ctx, settings)
	if !status.InProgress {
		return ErrSearchReindexNotRunning
	}
	if !SearchReindexActive(status, time.Now()) {
		finishCanceled(ctx, settings, &status)
		return nil
	}
	setSearchReindexCancel(ctx, settings, true)
	return nil
}

// finishCanceled records status as an administratively stopped run.
func finishCanceled(ctx context.Context, settings ports.SettingsStore, status *domain.SearchReindexStatus) {
	status.InProgress = false
	status.Canceled = true
	status.LastDocID = ""
	saveSearchReindexStatus(ctx, settings, *status)
	setSearchReindexCancel(ctx, settings, false)
}

// runSearchReindex walks every document still on an older tokenizer in id
// order (keyset paging from resumeAfter) and rebuilds it. status carries the
// counts a resumed run continues from; fresh additionally counts the
// outdated documents up front as Total.
//
// A per-document failure is logged and counted, never fatal. A cancelled
// ctx (process shutdown) returns ctx.Err() with InProgress still true, so
// the next start resumes; an admin cancel ends the run cleanly. Documents
// already rebuilt stay rebuilt either way, and the per-document version
// check makes a repeated or concurrent run harmless.
func runSearchReindex(ctx context.Context, d SearchReindexDeps, status domain.SearchReindexStatus, resumeAfter string, fresh bool) (SearchReindexResult, error) {
	runStart := time.Now()
	status.InProgress = true
	status.Canceled = false
	status.Error = ""
	status.TargetVersion = domain.TokenizerVersion
	if fresh {
		total, err := d.Repo.CountDocumentsBelowTokenizerVersion(ctx, domain.TokenizerVersion)
		if err != nil {
			return failSearchReindex(ctx, d.Settings, status, err)
		}
		status.Total = total
	}

	hash := d.Embedders[domain.EmbeddingProviderHash]
	after := resumeAfter
	for {
		ids, err := d.Repo.DocumentIDsNeedingReindex(ctx, after, domain.TokenizerVersion, SearchReindexBatchSize)
		if err != nil {
			return failSearchReindex(ctx, d.Settings, status, err)
		}
		if len(ids) == 0 {
			break
		}
		titleWeight := d.titleWeight()
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return resultOf(status), err
			}
			reindexOne(ctx, d, hash, id, titleWeight, &status)
		}
		after = ids[len(ids)-1]
		status.LastDocID = after
		status.HeartbeatAt = time.Now().UTC()
		saveSearchReindexStatus(ctx, d.Settings, status)

		if SearchReindexCancelRequested(ctx, d.Settings) {
			status.DurationMs = time.Since(runStart).Milliseconds()
			finishCanceled(ctx, d.Settings, &status)
			res := resultOf(status)
			res.Canceled = true
			return res, nil
		}
	}

	status.InProgress = false
	status.LastRunAt = time.Now().UTC()
	status.DurationMs = time.Since(runStart).Milliseconds()
	status.LastDocID = ""
	// CompletedVersion is only claimed when nothing outdated remains --
	// failed documents keep their old version, and so does anything an
	// old-binary crawl saved behind the cursor during the run.
	if remaining, err := d.Repo.CountDocumentsBelowTokenizerVersion(ctx, domain.TokenizerVersion); err == nil && remaining == 0 {
		status.CompletedVersion = domain.TokenizerVersion
	}
	saveSearchReindexStatus(ctx, d.Settings, status)
	return resultOf(status), nil
}

func resultOf(status domain.SearchReindexStatus) SearchReindexResult {
	return SearchReindexResult{
		Documents:      status.Documents,
		Failed:         status.Failed,
		Skipped:        status.Skipped,
		HashEmbeddings: status.HashEmbeddings,
	}
}

// failSearchReindex ends a run that could not even list or count documents.
func failSearchReindex(ctx context.Context, settings ports.SettingsStore, status domain.SearchReindexStatus, err error) (SearchReindexResult, error) {
	status.InProgress = false
	status.Error = err.Error()
	saveSearchReindexStatus(ctx, settings, status)
	return resultOf(status), err
}

// reindexOne rebuilds one document and, when the local hash embedder is
// enabled, refreshes its hash vector (hashembed tokenizes with
// domain.Tokenize, so the old vector was built from the old token stream).
// HTTP embedding providers embed raw text and are unaffected. Outcomes are
// accumulated into status; a document counts as rebuilt only when both
// steps succeeded.
func reindexOne(ctx context.Context, d SearchReindexDeps, hash ports.EmbeddingProvider, id string, titleWeight int, status *domain.SearchReindexStatus) {
	doc, skipped, found, err := d.Repo.ReindexDocument(ctx, id, titleWeight, domain.TokenizerVersion)
	switch {
	case err != nil:
		// A cancelled context (shutdown) is not the document's fault.
		if ctx.Err() == nil {
			log.Printf("rebuilding search index for %s: %v", id, err)
			status.Failed++
		}
		return
	case !found || skipped:
		status.Skipped++
		return
	}
	if hash != nil {
		vec, err := EmbedTitleWeighted(ctx, hash.Embed, doc.Title, doc.Text, d.embeddingTitleWeight())
		if err == nil {
			err = d.Repo.UpdateEmbedding(ctx, id, map[string][]float32{domain.EmbeddingProviderHash: vec})
		}
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("refreshing hash embedding for %s: %v", id, err)
				status.Failed++
			}
			return
		}
		status.HashEmbeddings++
	}
	status.Documents++
}

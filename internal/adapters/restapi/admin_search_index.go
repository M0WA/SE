package restapi

import (
	"net/http"
	"time"

	"searchengine/internal/application"
	"searchengine/internal/domain"
)

const configNameSearchIndex = "search index"

// adminSearchIndexStatusResponse is GET /admin/api/search-index: whether the
// index was built by an older tokenizer, and the live/last rebuild run.
type adminSearchIndexStatusResponse struct {
	// TokenizerVersion is the version this binary builds new documents with.
	TokenizerVersion int `json:"tokenizer_version"`
	TotalDocs        int `json:"total_docs"`
	// OutdatedDocuments counts documents still indexed by an older
	// tokenizer; Outdated is OutdatedDocuments > 0 (an empty corpus is not
	// outdated).
	OutdatedDocuments int  `json:"outdated_documents"`
	Outdated          bool `json:"outdated"`
	// InProgress is the persisted flag; Stale additionally says its
	// heartbeat is older than application.SearchReindexStaleAfter, i.e. the
	// process running it died -- a Rebuild takes such a run over.
	InProgress      bool `json:"in_progress"`
	Stale           bool `json:"stale"`
	CancelRequested bool `json:"cancel_requested"`
	Canceled        bool `json:"canceled"`
	// Total/Documents/Failed/Skipped/HashEmbeddings are live during a run
	// (checkpointed per batch) and final after it. No omitempty: 0 is a
	// legitimate value.
	Total          int  `json:"total"`
	Documents      int  `json:"documents"`
	Failed         int  `json:"failed"`
	Skipped        int  `json:"skipped"`
	HashEmbeddings int  `json:"hash_embeddings"`
	HashEnabled    bool `json:"hash_enabled"`
	// StartedAt/LastRunAt are null until a run has started/finished.
	StartedAt        *time.Time `json:"started_at"`
	LastRunAt        *time.Time `json:"last_run_at"`
	CompletedVersion int        `json:"completed_version"`
	DurationMs       int64      `json:"duration_ms"`
	LastError        string     `json:"last_error"`
}

func (h *Handler) handleAdminSearchIndexStatus(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) || !requireConfigured(w, h.searchIndexRepo != nil, configNameSearchIndex) {
		return
	}
	outdated, err := h.searchIndexRepo.CountDocumentsBelowTokenizerVersion(r.Context(), domain.TokenizerVersion)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	status := application.LoadSearchReindexStatus(r.Context(), h.settingsStore)
	resp := adminSearchIndexStatusResponse{
		TokenizerVersion:  domain.TokenizerVersion,
		OutdatedDocuments: outdated,
		Outdated:          outdated > 0,
		InProgress:        status.InProgress,
		Stale:             status.InProgress && !application.SearchReindexActive(status, time.Now()),
		CancelRequested:   status.InProgress && application.SearchReindexCancelRequested(r.Context(), h.settingsStore),
		Canceled:          status.Canceled,
		Total:             status.Total,
		Documents:         status.Documents,
		Failed:            status.Failed,
		Skipped:           status.Skipped,
		HashEmbeddings:    status.HashEmbeddings,
		HashEnabled:       h.embedders[domain.EmbeddingProviderHash] != nil,
		CompletedVersion:  status.CompletedVersion,
		DurationMs:        status.DurationMs,
		LastError:         status.Error,
	}
	if h.admin != nil {
		if totalDocs, _, err := h.admin.CorpusStats(r.Context()); err == nil {
			resp.TotalDocs = totalDocs
		}
	}
	if !status.StartedAt.IsZero() {
		startedAt := status.StartedAt
		resp.StartedAt = &startedAt
	}
	if !status.LastRunAt.IsZero() {
		lastRunAt := status.LastRunAt
		resp.LastRunAt = &lastRunAt
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleAdminSearchIndexRebuild starts a rebuild of every document indexed
// by an older tokenizer in the background (application.StartSearchReindex
// owns the detached context -- never r.Context(), which a client disconnect
// would cancel). 409 while another run has a live heartbeat; a dead run's
// stale status is taken over. Always a fresh pass, never an old cursor, and
// harmless when nothing is outdated (the run finishes immediately).
func (h *Handler) handleAdminSearchIndexRebuild(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) || !requireConfigured(w, h.searchIndexRepo != nil, configNameSearchIndex) {
		return
	}
	deps := application.SearchReindexDeps{
		Repo:                 h.searchIndexRepo,
		Embedders:            h.embedders,
		Settings:             h.settingsStore,
		TitleWeight:          func() int { return h.opSettings.Get().TitleWeight },
		EmbeddingTitleWeight: func() float64 { return h.opSettings.Get().EmbeddingTitleWeight },
	}
	if err := application.StartSearchReindex(r.Context(), deps); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]bool{"started": true})
}

// handleAdminSearchIndexCancel asks the running rebuild to stop at its next
// batch boundary (at most application.SearchReindexBatchSize documents away);
// a run whose process is dead is finished immediately. 409 when idle.
func (h *Handler) handleAdminSearchIndexCancel(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) || !requireConfigured(w, h.searchIndexRepo != nil, configNameSearchIndex) {
		return
	}
	// Its only possible error is application.ErrSearchReindexNotRunning.
	if err := application.RequestSearchReindexCancel(r.Context(), h.settingsStore); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]bool{"cancel_requested": true})
}

package domain

import "time"

// SearchReindexStatus is the persisted record of an admin "Rebuild search
// index" run -- live while it is in progress and the last-completed summary
// afterwards (same runtime-status pattern as EmbeddingRecomputeStatus). The
// per-document source of truth for "needs a rebuild" is
// documents.tokenizer_version, not this record.
type SearchReindexStatus struct {
	InProgress bool `json:"in_progress"`
	// Canceled is true when the run most recently ended because an admin
	// asked it to stop; documents already rebuilt stay rebuilt and a later
	// run continues with the rest.
	Canceled bool `json:"canceled,omitempty"`
	// StartedAt is when the current (or last) run began, HeartbeatAt the
	// last time it checkpointed. A run whose heartbeat is older than
	// application.SearchReindexStaleAfter is treated as dead (its process
	// was killed) and can be taken over or cancelled.
	StartedAt   time.Time `json:"started_at,omitempty"`
	HeartbeatAt time.Time `json:"heartbeat_at,omitempty"`
	LastRunAt   time.Time `json:"last_run_at,omitempty"`
	// TargetVersion is the TokenizerVersion the run rebuilds towards.
	TargetVersion int `json:"target_version,omitempty"`
	// CompletedVersion is set only when a run ended with nothing outdated
	// left (no failures, not cancelled), and is the tokenizer version the
	// whole index was last verified to be at.
	CompletedVersion int `json:"completed_version,omitempty"`
	// Total is how many documents were outdated when the run started
	// (kept across a resume); Documents/Failed/Skipped/HashEmbeddings
	// update live, checkpointed after every batch.
	Total     int `json:"total,omitempty"`
	Documents int `json:"documents,omitempty"`
	// Failed counts documents whose rebuild or hash re-embedding errored
	// (logged and skipped, never fatal to the run).
	Failed int `json:"failed,omitempty"`
	// Skipped counts documents found already current or deleted meanwhile.
	Skipped int `json:"skipped,omitempty"`
	// HashEmbeddings counts local "hash" vectors refreshed, since the hash
	// embedder is built on Tokenize and its old vectors are stale too.
	HashEmbeddings int    `json:"hash_embeddings,omitempty"`
	DurationMs     int64  `json:"duration_ms,omitempty"`
	Error          string `json:"error,omitempty"`
	// LastDocID is the highest document ID a still-in-progress run has
	// finished -- the keyset cursor a resume continues from.
	LastDocID string `json:"last_doc_id,omitempty"`
}

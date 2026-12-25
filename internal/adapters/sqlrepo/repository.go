package sqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

const crawledAtLayout = time.RFC3339Nano

// newDocumentPlaceholderPageRank is the pagerank a brand-new document gets
// before RunPageRankJob scores it (see SaveDocument's sql.ErrNoRows
// branch) -- order-of-magnitude only (~1/N), strictly positive, cheap.
// Corrected on RunPageRankJob's next run.
const newDocumentPlaceholderPageRank = 1e-4

func hostOf(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

type Repository struct {
	db      *boundDB
	dialect Dialect
	// ann tracks whether Postgres pgvector ANN semantic search is
	// available for this process -- see EnableANN/ANNAvailable/
	// TopSemanticMatches in ann.go.
	ann annState

	// upsertEmbeddingStmt is saveDocumentEmbeddings' own prepared
	// statement -- its fixed 4-placeholder shape (see
	// Dialect.UpsertDocumentEmbeddingSQL) never changes for this
	// Repository's lifetime, and it's this codebase's single hottest
	// per-document write (once per crawled page, and again for every
	// document a corpus-wide embedding recompute touches -- potentially
	// the entire index, at whatever concurrency the admin has configured).
	// Prepared lazily on first use, not eagerly in New/NewWithDB, since
	// NewWithDB deliberately doesn't migrate the schema up front (see its
	// own doc comment) -- preparing against a not-yet-created table would
	// fail on SQLite. upsertEmbeddingStmtOnce makes that lazy init safe
	// under the concurrent recompute goroutines that are this statement's
	// main reason for existing.
	upsertEmbeddingStmtOnce sync.Once
	upsertEmbeddingStmt     *sql.Stmt
	upsertEmbeddingStmtErr  error
}

// prepareUpsertEmbeddingStmt lazily prepares (once) and returns
// saveDocumentEmbeddings' shared statement -- see upsertEmbeddingStmt's
// own doc comment for why this is lazy rather than eager.
func (r *Repository) prepareUpsertEmbeddingStmt(ctx context.Context) (*sql.Stmt, error) {
	r.upsertEmbeddingStmtOnce.Do(func() {
		r.upsertEmbeddingStmt, r.upsertEmbeddingStmtErr = r.db.PrepareContext(ctx, r.dialect.UpsertDocumentEmbeddingSQL())
	})
	return r.upsertEmbeddingStmt, r.upsertEmbeddingStmtErr
}

func New(ctx context.Context, driverName, dsn string) (*Repository, error) {
	db, err := sql.Open(driverName, dsn)
	if err != nil {
		return nil, fmt.Errorf("opening DB (%s): %w", driverName, err)
	}
	// A brand-new sqlite file's first Ping can race another process's
	// concurrent open/create (SQLITE_BUSY), before busy_timeout is set
	// below -- observed across search/admin/crawl starting simultaneously.
	// A no-op for other dialects, and once the sqlite file already exists.
	if err := retrySQLiteBusy(ctx, func() error { return db.PingContext(ctx) }); err != nil {
		return nil, fmt.Errorf("DB ping (%s): %w", driverName, err)
	}

	dialect := NewDialect(driverName)
	repo := &Repository{db: newBoundDB(db, dialect), dialect: dialect}
	repo.applyDefaultPoolSettings()
	// search/admin/crawl each open and migrate the same SQLite file
	// independently at startup; file-level locking serializes their
	// concurrent CREATE TABLE/INDEX statements. Without a busy timeout,
	// SQLite fails on SQLITE_BUSY instead of waiting out another
	// process's migration.
	if repo.dialect.Name() == "sqlite" {
		if _, err := db.ExecContext(ctx, "PRAGMA busy_timeout = 5000"); err != nil {
			return nil, fmt.Errorf("setting busy_timeout (sqlite): %w", err)
		}
		// Three processes share one file; rollback-journal mode's writer
		// lock would block every reader until COMMIT, so WAL lets readers
		// use the last-committed snapshot. synchronous=NORMAL is WAL's
		// safe pairing. First-ever WAL setup on a new file can SQLITE_BUSY
		// immediately, hence retrySQLiteBusy.
		if err := retrySQLiteBusy(ctx, func() error {
			_, err := db.ExecContext(ctx, "PRAGMA journal_mode = WAL")
			return err
		}); err != nil {
			return nil, fmt.Errorf("setting journal_mode=WAL (sqlite): %w", err)
		}
		if err := retrySQLiteBusy(ctx, func() error {
			_, err := db.ExecContext(ctx, "PRAGMA synchronous = NORMAL")
			return err
		}); err != nil {
			return nil, fmt.Errorf("setting synchronous=NORMAL (sqlite): %w", err)
		}
	}
	if err := repo.migrate(ctx); err != nil {
		return nil, err
	}
	return repo, nil
}

func NewWithDB(db *sql.DB, driverName string) *Repository {
	dialect := NewDialect(driverName)
	repo := &Repository{db: newBoundDB(db, dialect), dialect: dialect}
	repo.applyDefaultPoolSettings()
	return repo
}

// applyDefaultPoolSettings applies built-in pool defaults at construction,
// before any admin-configured value loads, so a fresh process never
// briefly runs with Go's unbounded-open/2-idle defaults.
func (r *Repository) applyDefaultPoolSettings() {
	d := domain.DefaultOperationalSettings().Get()
	r.ConfigurePool(d.DBMaxOpenConns, d.DBMaxIdleConns, d.DBConnMaxLifetime)
}

// ConfigurePool applies connection-pool limits: called once at
// construction with defaults, then by bootstrap.SyncSettings when admin
// settings change. For SQLite, maxOpenConns/maxIdleConns are always
// clamped to 1, since more than one connection only risks "database is
// locked" errors.
func (r *Repository) ConfigurePool(maxOpenConns, maxIdleConns int, connMaxLifetime time.Duration) {
	if r.dialect.Name() == "sqlite" {
		maxOpenConns = 1
		if maxIdleConns > 1 {
			maxIdleConns = 1
		}
	}
	r.db.SetMaxOpenConns(maxOpenConns)
	r.db.SetMaxIdleConns(maxIdleConns)
	r.db.SetConnMaxLifetime(connMaxLifetime)
}

// PoolStats reports the live connection pool's limits and usage, for
// diagnostics and tests -- a thin passthrough to *sql.DB.
func (r *Repository) PoolStats() sql.DBStats {
	return r.db.Stats()
}

func (r *Repository) migrate(ctx context.Context) error {
	// search/admin/crawl each run this loop independently at startup,
	// uncoordinated. Postgres's CREATE TABLE IF NOT EXISTS isn't atomic
	// under concurrency: two processes can both see a table missing and
	// race to create it, with the loser getting a duplicate-key catalog
	// error (e.g. "duplicate key value violates unique constraint
	// pg_type_typname_nsp_index") instead of a no-op -- confirmed when
	// document_embeddings was first added and all three binaries
	// restarted at once during an upgrade. Same benign race
	// isAlreadyExistsError already tolerates for ALTER TABLE/CREATE INDEX
	// below, just not wired up here before. Only bites a table's first
	// creation; after that it's a fast no-op.
	for _, stmt := range r.dialect.CreateSchemaSQL() {
		if _, err := r.db.ExecContext(ctx, stmt); err != nil && !isAlreadyExistsError(err) {
			return fmt.Errorf("migration failed: %w", err)
		}
	}
	if _, err := r.db.ExecContext(ctx, r.dialect.SeedContentDedupLockSQL()); err != nil {
		return fmt.Errorf("seeding content dedup lock: %w", err)
	}
	if _, err := r.db.ExecContext(ctx, r.dialect.SeedPageRankLockSQL()); err != nil {
		return fmt.Errorf("seeding pagerank lock: %w", err)
	}
	if err := r.migrateDocumentColumns(ctx); err != nil {
		return err
	}
	if err := r.migrateDocumentAliasColumns(ctx); err != nil {
		return err
	}
	if err := r.migrateLinkColumns(ctx); err != nil {
		return err
	}
	if err := r.migrateScheduledCrawlColumns(ctx); err != nil {
		return err
	}
	if err := r.migrateEmbeddingEndpointColumns(ctx); err != nil {
		return err
	}
	if err := r.migrateMCPServerColumns(ctx); err != nil {
		return err
	}
	if err := r.migrateUserMCPServerColumns(ctx); err != nil {
		return err
	}
	if err := r.migrateChatModelColumns(ctx); err != nil {
		return err
	}
	if err := r.mergeChatEndpointIntoChatModels(ctx); err != nil {
		return err
	}
	if err := r.migrateChatColumns(ctx); err != nil {
		return err
	}
	if err := r.migrateSessionColumns(ctx); err != nil {
		return err
	}
	if err := r.migrateUserColumns(ctx); err != nil {
		return err
	}
	if err := r.migrateLegacyHTTPEmbeddingConfig(ctx); err != nil {
		return err
	}
	if err := r.migrateUploadedFileColumns(ctx); err != nil {
		return err
	}
	if err := r.ensureUploadedFilesChatIDIndex(ctx); err != nil {
		return err
	}
	if err := r.ensureHostIndex(ctx); err != nil {
		return err
	}
	if err := r.ensureCrawledAtIndex(ctx); err != nil {
		return err
	}
	if err := r.ensureDocumentAliasHostIndex(ctx); err != nil {
		return err
	}
	if err := r.ensureLinksToIDIndex(ctx); err != nil {
		return err
	}
	return r.ensureDocumentsURLIndex(ctx)
}

// addColumnIfMissing adds ddl (a full "<name> <type> ..." definition) to
// table via ALTER TABLE, unless existing (r.existingColumns) already lists
// name -- shared by every migrate*Columns function below, which otherwise
// each hand-rolled this same check-existing/ALTER/tolerate-race closure.
func (r *Repository) addColumnIfMissing(ctx context.Context, table string, existing map[string]bool, name, ddl string) error {
	if existing[name] {
		return nil
	}
	if _, err := r.db.ExecContext(ctx, "ALTER TABLE "+table+" ADD COLUMN "+ddl); err != nil && !isAlreadyExistsError(err) {
		return fmt.Errorf("adding %s column: %w", name, err)
	}
	return nil
}

// dropColumnIfPresent removes name from table via ALTER TABLE ... DROP
// COLUMN, unless existing (r.existingColumns) already lacks it --
// addColumnIfMissing's mirror for a field that's retired rather than
// added/renamed (see migrateMCPServerColumns' web_gated/network_gated
// removal, the first column-removal migration in this package). Tolerates
// the same two-processes-migrate-at-once race addColumnIfMissing does,
// just the opposite direction: both see the column present, both DROP it,
// the loser gets a column-doesn't-exist error though the column is gone
// either way -- isColumnMissingError covers that phrasing across all
// three dialects.
func (r *Repository) dropColumnIfPresent(ctx context.Context, table string, existing map[string]bool, name string) error {
	if !existing[name] {
		return nil
	}
	if _, err := r.db.ExecContext(ctx, "ALTER TABLE "+table+" DROP COLUMN "+name); err != nil && !isColumnMissingError(err) {
		return fmt.Errorf("dropping %s column: %w", name, err)
	}
	return nil
}

// migrateScheduledCrawlColumns adds per-crawl override columns to a
// scheduled_crawls table predating them (CREATE TABLE IF NOT EXISTS only
// shapes a fresh table). A pre-existing row defaults to 0/false/"" for
// each, like a one-off crawl leaving them blank.
func (r *Repository) migrateScheduledCrawlColumns(ctx context.Context) error {
	existing, err := r.existingColumns(ctx, "scheduled_crawls")
	if err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "scheduled_crawls", existing, "fetch_timeout_seconds", "fetch_timeout_seconds INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "scheduled_crawls", existing, "min_text_length", "min_text_length INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "scheduled_crawls", existing, "crawl_delay_ms", "crawl_delay_ms INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "scheduled_crawls", existing, "max_response_kb", "max_response_kb INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "scheduled_crawls", existing, "prioritize_unindexed", "prioritize_unindexed BOOLEAN NOT NULL DEFAULT false"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "scheduled_crawls", existing, "cookie", "cookie TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "scheduled_crawls", existing, "basic_auth_user", "basic_auth_user TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "scheduled_crawls", existing, "basic_auth_pass", "basic_auth_pass TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// Recurring defaults to true for a pre-existing row -- every schedule
	// predating this column really was recurring; run-once-then-disable is new.
	if err := r.addColumnIfMissing(ctx, "scheduled_crawls", existing, "recurring", "recurring BOOLEAN NOT NULL DEFAULT true"); err != nil {
		return err
	}
	// max_runs 0 (the default) means unlimited for both a pre-existing row
	// and a fresh one that never set it -- run_count 0 means "hasn't run
	// yet," true for every pre-existing row since this column didn't
	// exist to increment before.
	if err := r.addColumnIfMissing(ctx, "scheduled_crawls", existing, "max_runs", "max_runs INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "scheduled_crawls", existing, "run_count", "run_count INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	// renderer defaults to "" (domain.RendererDefault) for a pre-existing
	// row -- inherit the Tuning page's global default, same as a fresh
	// schedule that never set it.
	if err := r.addColumnIfMissing(ctx, "scheduled_crawls", existing, "renderer", "renderer TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// link_scope replaces the old allow_off_domain_links boolean (left in
	// place, unused). A pre-existing row defaults to "" (inherit the
	// Tuning page's global default) rather than translating the old
	// boolean -- deliberate, since downwards compatibility isn't a concern.
	if err := r.addColumnIfMissing(ctx, "scheduled_crawls", existing, "link_scope", "link_scope TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// allowed_domains/blocked_domains default to '[]' (no list -- LinkScope
	// alone decides scope, same as a fresh schedule that never set
	// either); follow_indexed_domains defaults to false, like every
	// boolean override before it.
	if err := r.addColumnIfMissing(ctx, "scheduled_crawls", existing, "allowed_domains", "allowed_domains TEXT NOT NULL DEFAULT '[]'"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "scheduled_crawls", existing, "blocked_domains", "blocked_domains TEXT NOT NULL DEFAULT '[]'"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "scheduled_crawls", existing, "follow_indexed_domains", "follow_indexed_domains BOOLEAN NOT NULL DEFAULT false"); err != nil {
		return err
	}
	// in_progress tracks "a triggered run hasn't finished yet" separately
	// from enabled (the admin's on/off toggle) -- see domain.ScheduledCrawl.
	// InProgress/application.TriggerDueCrawls for why they must never be
	// conflated. Defaults to false for a pre-existing row: nothing was
	// mid-run before this column existed.
	if err := r.addColumnIfMissing(ctx, "scheduled_crawls", existing, "in_progress", "in_progress BOOLEAN NOT NULL DEFAULT false"); err != nil {
		return err
	}
	// job_id backs ResetStaleInProgress's crash-recovery check
	// (domain.ScheduledCrawl.JobID) -- "" is right for a pre-existing row,
	// since in_progress also defaults to false there. run_requested backs a
	// one-off "run now" on a disabled schedule (see
	// domain.ScheduledCrawl.RunRequested) -- also false for a pre-existing
	// row, since none has a pending request from before this column
	// existed. Looped (unlike every column above) rather than two more
	// near-identical if-err blocks, which would just repeat the same
	// three-line shape already duplicated many times above.
	for _, col := range []struct{ name, ddl string }{
		{"job_id", "job_id TEXT NOT NULL DEFAULT ''"},
		{"run_requested", "run_requested BOOLEAN NOT NULL DEFAULT false"},
	} {
		if err := r.addColumnIfMissing(ctx, "scheduled_crawls", existing, col.name, col.ddl); err != nil {
			return err
		}
	}
	return nil
}

// migrateEmbeddingEndpointColumns adds the chunking columns
// (domain.EmbeddingHTTPEndpoint.ChunkSizeTokens/TokenizeURL) to a table
// predating them, defaulting to "disabled" (0 / "") to match a
// pre-existing endpoint's previous unchunked behavior.
// migrateMCPServerColumns adds require_approval and kind (see
// domain.MCPServer's own doc comments) to an mcp_servers table predating
// them -- false/'direct' preserves a pre-existing server's old behavior
// exactly (no approval gate, EffectiveKind's own blank-means-direct
// default). Also DROPs web_gated/network_gated from a table that still
// has either -- the first column-removal migration in this package
// (every other migrate*Columns function here only ever adds): the
// per-server Web-toggle gating they implemented is fully replaced by
// per-chat, per-tool settings (domain.ChatToolSetting,
// PersistedChat.ToolSettings, see migrateChatColumns' tool_settings
// column) rather than kept as an outer ceiling. No data is carried over
// into ToolSettings -- downward compatibility doesn't matter here, and a
// chat with no recorded setting for a tool defaults to fully enabled
// anyway, the same effective behavior web_gated/network_gated's own false
// default gave every pre-existing server.
func (r *Repository) migrateMCPServerColumns(ctx context.Context) error {
	existing, err := r.existingColumns(ctx, "mcp_servers")
	if err != nil {
		return err
	}
	if err := r.dropColumnIfPresent(ctx, "mcp_servers", existing, "web_gated"); err != nil {
		return err
	}
	if err := r.dropColumnIfPresent(ctx, "mcp_servers", existing, "network_gated"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "mcp_servers", existing, "require_approval", "require_approval BOOLEAN NOT NULL DEFAULT false"); err != nil {
		return err
	}
	// kind lets an admin-configured row be a "relay" too, same as
	// user_mcp_servers' own kind column (see domain.MCPServer.Kind) --
	// 'direct' for a pre-existing row matches EffectiveKind's own
	// blank-means-direct default.
	return r.addColumnIfMissing(ctx, "mcp_servers", existing, "kind", "kind TEXT NOT NULL DEFAULT 'direct'")
}

// migrateUserMCPServerColumns adds require_approval and kind to a
// user_mcp_servers table predating them. kind defaults to
// domain.MCPServerKindDirect: every row created before Kind existed was,
// by definition, what that value now means (an owner-typed BaseURL,
// reached directly) -- see domain.MCPServer.EffectiveKind. Also DROPs
// web_gated from a table that still has it -- see migrateMCPServerColumns'
// own doc comment for why (user_mcp_servers never had network_gated, a
// stdio-only concept this self-service table never carried).
func (r *Repository) migrateUserMCPServerColumns(ctx context.Context) error {
	existing, err := r.existingColumns(ctx, "user_mcp_servers")
	if err != nil {
		return err
	}
	if err := r.dropColumnIfPresent(ctx, "user_mcp_servers", existing, "web_gated"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "user_mcp_servers", existing, "require_approval", "require_approval BOOLEAN NOT NULL DEFAULT false"); err != nil {
		return err
	}
	return r.addColumnIfMissing(ctx, "user_mcp_servers", existing, "kind", "kind TEXT NOT NULL DEFAULT 'direct'")
}

func (r *Repository) migrateEmbeddingEndpointColumns(ctx context.Context) error {
	existing, err := r.existingColumns(ctx, "embedding_http_endpoints")
	if err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "embedding_http_endpoints", existing, "chunk_size_tokens", "chunk_size_tokens INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	return r.addColumnIfMissing(ctx, "embedding_http_endpoints", existing, "tokenize_url", "tokenize_url TEXT NOT NULL DEFAULT ''")
}

// migrateChatEndpointColumns adds max_context_tokens, the three
// web_search_* columns, system_prompt, and default_agent_id to a legacy
// chat_endpoint table predating them. Each default preserves a pre-existing
// endpoint's old behavior: max_context_tokens/web_search_result_count to 0
// ("disabled"/"no cap"), web_search_enabled to false, web_search_base_url/
// system_prompt/default_agent_id to "" (no web search, no persistent
// prompt, no default agent).
//
// Not called from migrate()'s own top-level dispatch (chat_endpoint is no
// longer part of the base schema at all -- see CreateSchemaSQL) -- only
// from mergeChatEndpointIntoChatModels, as the first step of promoting a
// pre-existing row: an instance old enough to still have this table may
// predate columns this release's own history added to it over time, so
// every one of them must exist before that promotion reads the row.
func (r *Repository) migrateChatEndpointColumns(ctx context.Context) error {
	existing, err := r.existingColumns(ctx, "chat_endpoint")
	if err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "chat_endpoint", existing, "max_context_tokens", "max_context_tokens INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "chat_endpoint", existing, "web_search_enabled", "web_search_enabled BOOLEAN NOT NULL DEFAULT false"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "chat_endpoint", existing, "web_search_base_url", "web_search_base_url TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "chat_endpoint", existing, "web_search_result_count", "web_search_result_count INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "chat_endpoint", existing, "system_prompt", "system_prompt TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "chat_endpoint", existing, "default_agent_id", "default_agent_id TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// completion_timeout_seconds: domain.ChatEndpoint.CompletionTimeoutSeconds
	// existed long before it had a column (it was silently never persisted),
	// so 0 ("httpchat's built-in default") is the only value an old row can
	// have had. The four sampling columns are NULL = unset = omitted from
	// the request. DOUBLE PRECISION is a valid spelling on all three
	// dialects (SQLite maps it to REAL affinity; a bare REAL would be a
	// 4-byte float on Postgres).
	if err := r.addColumnIfMissing(ctx, "chat_endpoint", existing, "completion_timeout_seconds", "completion_timeout_seconds INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "chat_endpoint", existing, "temperature", "temperature DOUBLE PRECISION NULL"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "chat_endpoint", existing, "top_p", "top_p DOUBLE PRECISION NULL"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "chat_endpoint", existing, "top_k", "top_k INTEGER NULL"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "chat_endpoint", existing, "max_output_tokens", "max_output_tokens INTEGER NULL"); err != nil {
		return err
	}
	// thinking_*: the Default entry's per-chat thinking switch (see
	// domain.ChatThinking); false/false = unsupported, the old behavior.
	if err := r.addColumnIfMissing(ctx, "chat_endpoint", existing, "thinking_supported", "thinking_supported BOOLEAN NOT NULL DEFAULT false"); err != nil {
		return err
	}
	return r.addColumnIfMissing(ctx, "chat_endpoint", existing, "thinking_default", "thinking_default BOOLEAN NOT NULL DEFAULT false")
}

// migrateChatColumns adds the per-chat thinking toggle (NULL = follow the
// model default), sampling overrides (JSON text of domain.ChatSampling,
// NULL = none), and the last completed turn's token-usage breakdown (JSON
// text of domain.ChatTokenUsage, NULL = none yet) to a chats table
// predating them.
func (r *Repository) migrateChatColumns(ctx context.Context) error {
	existing, err := r.existingColumns(ctx, "chats")
	if err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "chats", existing, "thinking", "thinking BOOLEAN NULL"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "chats", existing, "sampling", "sampling TEXT NULL"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "chats", existing, "last_token_usage", "last_token_usage TEXT NULL"); err != nil {
		return err
	}
	// web_search was the per-chat Web toggle (unlike thinking/sampling
	// above, never nullable -- there was no "follow the model" concept for
	// it). The chat page's Web checkbox is gone (web_search/web_fetch are
	// now offered like any other tool, see PersistedChat.ToolSettings), so
	// this column is no longer read or written by any Go code -- kept
	// here, inert, only so a deployment that already has it doesn't need a
	// separate drop migration; a later change removes it structurally.
	if err := r.addColumnIfMissing(ctx, "chats", existing, "web_search", "web_search BOOLEAN NOT NULL DEFAULT true"); err != nil {
		return err
	}
	// tool_settings is domain.PersistedChat.ToolSettings, JSON-encoded the
	// same nullable-text-column way sampling is -- NULL for a pre-existing
	// row, same as every tool's implicit fully-enabled default for a
	// brand-new chat (see ChatToolSetting's own doc comment).
	return r.addColumnIfMissing(ctx, "chats", existing, "tool_settings", "tool_settings TEXT NULL")
}

// migrateChatModelColumns adds the model-dependent columns (see
// domain.ChatModelSettings) to a chat_models table predating them. Defaults:
// 0, empty string and NULL, i.e. "no trimming", "httpchat default timeout", "no
// addition", "sampling unset".
//
// One-time backfill, only in the run that actually adds max_context_tokens:
// the context budget used to be one global value on chat_endpoint that every
// model (including an already-active non-default row) was trimmed against,
// so each existing row inherits that value instead of silently losing
// trimming on upgrade. Not re-run later: a row an admin deliberately set to
// 0 stays 0.
func (r *Repository) migrateChatModelColumns(ctx context.Context) error {
	existing, err := r.existingColumns(ctx, "chat_models")
	if err != nil {
		return err
	}
	addedContext := !existing["max_context_tokens"]
	addedThinking := !existing["thinking_supported"]
	for _, col := range []struct{ name, ddl string }{
		{"max_context_tokens", "max_context_tokens INTEGER NOT NULL DEFAULT 0"},
		{"completion_timeout_seconds", "completion_timeout_seconds INTEGER NOT NULL DEFAULT 0"},
		{"system_prompt_addition", "system_prompt_addition TEXT NOT NULL DEFAULT ''"},
		{"temperature", "temperature DOUBLE PRECISION NULL"},
		{"top_p", "top_p DOUBLE PRECISION NULL"},
		{"top_k", "top_k INTEGER NULL"},
		{"max_output_tokens", "max_output_tokens INTEGER NULL"},
		{"thinking_supported", "thinking_supported BOOLEAN NOT NULL DEFAULT false"},
		{"thinking_default", "thinking_default BOOLEAN NOT NULL DEFAULT false"},
	} {
		if err := r.addColumnIfMissing(ctx, "chat_models", existing, col.name, col.ddl); err != nil {
			return err
		}
	}
	if addedThinking {
		// One-time: seeding only runs on an EMPTY table, so an already-seeded
		// deployment would otherwise never get the thinking switch on the
		// shipped Huihui model. Keyed on the seed id; only in the run that adds the column.
		if _, err := r.db.ExecContext(ctx, `UPDATE chat_models SET thinking_supported = ?, thinking_default = ? WHERE id = ?`,
			true, true, seedThinkingDefaultOnID); err != nil {
			return fmt.Errorf("backfilling chat model thinking flags: %w", err)
		}
	}
	if !addedContext {
		return nil
	}
	// chat_endpoint is no longer part of the base schema (see
	// CreateSchemaSQL) -- an instance old enough to still need this
	// backfill but young enough to never have had a chat_endpoint table at
	// all (a test fixture, mainly) has nothing to backfill from.
	exists, err := r.tableExists(ctx, "chat_endpoint")
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	backfill := `UPDATE chat_models SET max_context_tokens = (SELECT max_context_tokens FROM chat_endpoint WHERE id = ?) WHERE max_context_tokens = 0 AND EXISTS (SELECT 1 FROM chat_endpoint WHERE id = ? AND max_context_tokens > 0)`
	if _, err := r.db.ExecContext(ctx, backfill, chatEndpointRowID, chatEndpointRowID); err != nil {
		return fmt.Errorf("backfilling chat model context budgets: %w", err)
	}
	return nil
}

// tableExists reports whether table exists as a table or view, across all
// three dialects -- used to gate a migration step that must do nothing (not
// error) once its source table is gone, whether because it never existed
// (a fresh install) or because a previous startup already dropped it (see
// mergeChatEndpointIntoChatModels). Treating a view as "existing" too
// matches existingColumns' own behavior (PRAGMA table_info/information_schema
// both describe a view's columns as readily as a table's).
func (r *Repository) tableExists(ctx context.Context, table string) (bool, error) {
	var query string
	if r.dialect.Name() == "sqlite" {
		query = `SELECT 1 FROM sqlite_master WHERE type IN ('table', 'view') AND name = ?`
	} else {
		query = `SELECT 1 FROM information_schema.tables WHERE table_name = ?`
	}
	var one int
	err := r.db.QueryRowContext(ctx, query, table).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("checking whether %s exists: %w", table, err)
	}
	return true, nil
}

// mergeChatEndpointIntoChatModels is this release's merge of the former
// singleton domain.ChatEndpoint into domain.ChatModel: every chat_models row
// now owns its own base_url/api_key/system_prompt/default_agent_id instead
// of sharing one instance-wide chat_endpoint row, and exactly one row is
// flagged is_default (the old ""-means-ChatEndpoint sentinel's replacement
// -- see domain.ResolveActiveChatModel). The legacy row's own web_search_*
// values are read (migrateChatEndpointColumns still ensures those columns
// exist on the OLD table) but deliberately NOT carried onto the promoted
// row -- they never belonged to "which model is active" at all; see
// domain.MCPServer.BaseURL's own doc comment for where that config lives
// now (the mcp-web server's own row, a design fix landing in the same
// release as this migration). This first
// ADDs chat_models' new columns (idempotent, like every other
// migrate*Columns function -- a no-op on a fresh install, whose
// CreateSchemaSQL already has them), then promotes any pre-existing
// chat_endpoint row (see promoteChatEndpointRow) and finally drops the now
// wholly obsolete table. Safe to call every startup (a no-op once the table
// is gone), and safe under search/admin/crawl all migrating the same
// database at once -- see promoteChatEndpointRow's own claim-via-DELETE doc
// comment, and DROP TABLE IF EXISTS's own idempotence.
func (r *Repository) mergeChatEndpointIntoChatModels(ctx context.Context) error {
	existing, err := r.existingColumns(ctx, "chat_models")
	if err != nil {
		return err
	}
	for _, col := range []struct{ name, ddl string }{
		{"is_default", "is_default BOOLEAN NOT NULL DEFAULT false"},
		{"base_url", "base_url TEXT NOT NULL DEFAULT ''"},
		{"api_key", "api_key TEXT NOT NULL DEFAULT ''"},
		{"system_prompt", "system_prompt TEXT NOT NULL DEFAULT ''"},
		{"default_agent_id", "default_agent_id TEXT NOT NULL DEFAULT ''"},
	} {
		if err := r.addColumnIfMissing(ctx, "chat_models", existing, col.name, col.ddl); err != nil {
			return err
		}
	}

	exists, err := r.tableExists(ctx, "chat_endpoint")
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	if err := r.migrateChatEndpointColumns(ctx); err != nil {
		return err
	}
	if err := r.promoteChatEndpointRow(ctx); err != nil {
		return err
	}
	if _, err := r.db.ExecContext(ctx, "DROP TABLE IF EXISTS chat_endpoint"); err != nil {
		return fmt.Errorf("dropping legacy chat_endpoint table: %w", err)
	}
	return nil
}

// defaultChatModelPromotedName derives the promoted row's own Name from the
// legacy ChatEndpoint's Model string, which had no Name field of its own --
// "Default (<model>)" so the name can never independently go stale again
// (the live incident this migration responds to: a hardcoded "Default" row
// showed a different model than it actually served, since its name and its
// model were tracked completely separately). An admin may rename the row
// after promotion like any other -- IsDefault is a plain flag, not tied to
// this literal name.
func defaultChatModelPromotedName(model string) string {
	return "Default (" + model + ")"
}

// existingChatModelIDs lists every current chat_models row's own ID, for
// domain.NewChatModelID's collision check during promotion.
func (r *Repository) existingChatModelIDs(ctx context.Context) (map[string]bool, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id FROM chat_models`)
	if err != nil {
		return nil, fmt.Errorf("listing existing chat model ids: %w", err)
	}
	defer rows.Close()
	ids := make(map[string]bool)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scanning chat model id: %w", err)
		}
		ids[id] = true
	}
	return ids, rows.Err()
}

// minChatModelPosition returns the lowest sort_order among existing
// chat_models rows, or 0 if the table is empty -- promoteChatEndpointRow
// subtracts from it so the promoted row always sorts first, regardless of
// what position every other row already uses.
func (r *Repository) minChatModelPosition(ctx context.Context) (int, error) {
	var minPos sql.NullInt64
	if err := r.db.QueryRowContext(ctx, `SELECT MIN(sort_order) FROM chat_models`).Scan(&minPos); err != nil {
		return 0, fmt.Errorf("finding minimum chat model position: %w", err)
	}
	if !minPos.Valid {
		return 0, nil
	}
	return int(minPos.Int64), nil
}

// promotedChatModelPositionGap is subtracted from the lowest existing
// chat_models position so the promoted row always sorts first, with room
// to spare either side.
const promotedChatModelPositionGap = 10

// promoteChatEndpointRow claims (via a one-shot DELETE, see below) and reads
// the legacy chat_endpoint table's single row, if still present, and
// inserts its promoted equivalent as a new, IsDefault=true chat_models row
// -- the one-time migration step mergeChatEndpointIntoChatModels' own doc
// comment describes. A clean no-op when the row is already gone, whether
// because this instance never configured chat (nothing to promote) or
// another of search/admin/crawl already won the race to promote it this
// same startup.
//
// Any ActiveChatModel.ModelID already stored as "" meant "the ChatEndpoint's
// own default" under the old scheme -- this repoints it at the newly-minted
// row so an instance's "currently serving the default" state survives this
// migration exactly. ResolveActiveChatModel/ResolveEffectiveChatModel also
// keep treating "" as a permanent synonym for the IsDefault row (not just a
// migration-compatibility shim), so this rewrite is belt-and-suspenders,
// not the only thing making an old "" value keep working -- but it is still
// done, so a migrated database is fully self-describing without relying on
// every future reader remembering that "" has a special meaning.
func (r *Repository) promoteChatEndpointRow(ctx context.Context) error {
	query := `SELECT ` + chatEndpointColumns + ` FROM chat_endpoint WHERE id = ?`
	var baseURL, apiKey, model, webSearchBaseURLUnused, systemPrompt, defaultAgentID, updatedAtUnused string
	var enabled, ragEnabledUnused, webSearchEnabledUnused, thinkingSupported, thinkingDefault bool
	var ragResultCountUnused, maxContextTokens, webSearchResultCountUnused, completionTimeoutSeconds int
	var temperature, topP sql.NullFloat64
	var topK, maxOutput sql.NullInt64
	err := r.db.QueryRowContext(ctx, query, chatEndpointRowID).Scan(
		&baseURL, &apiKey, &model, &enabled, &ragEnabledUnused, &ragResultCountUnused,
		&maxContextTokens, &webSearchEnabledUnused, &webSearchBaseURLUnused, &webSearchResultCountUnused,
		&systemPrompt, &defaultAgentID, &completionTimeoutSeconds,
		&temperature, &topP, &topK, &maxOutput, &thinkingSupported, &thinkingDefault, &updatedAtUnused)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading legacy chat endpoint for promotion: %w", err)
	}

	// Claim the row via DELETE before acting on it: two of search/admin/
	// crawl can both reach this point migrating the same database at
	// startup, but only one of them should actually insert the promoted
	// row and rewrite chat_active_model -- the loser sees 0 rows affected
	// and returns cleanly, the same race this package's own locks
	// (content_dedup_lock/pagerank_lock) serialize with a claim, just a
	// one-shot claim here instead of a release-able one.
	res, err := r.db.ExecContext(ctx, `DELETE FROM chat_endpoint WHERE id = ?`, chatEndpointRowID)
	if err != nil {
		return fmt.Errorf("claiming legacy chat endpoint row: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}

	existingIDs, err := r.existingChatModelIDs(ctx)
	if err != nil {
		return err
	}
	position, err := r.minChatModelPosition(ctx)
	if err != nil {
		return err
	}
	name := defaultChatModelPromotedName(model)
	promoted := domain.ChatModel{
		ID:       domain.NewChatModelID(name, existingIDs),
		Name:     name,
		Model:    model,
		Enabled:  enabled,
		Position: position - promotedChatModelPositionGap,

		IsDefault:      true,
		BaseURL:        baseURL,
		APIKey:         apiKey,
		SystemPrompt:   systemPrompt,
		DefaultAgentID: defaultAgentID,

		MaxContextTokens:         maxContextTokens,
		CompletionTimeoutSeconds: completionTimeoutSeconds,
		Sampling:                 scanSampling(temperature, topP, topK, maxOutput),
		ThinkingSupported:        thinkingSupported,
		ThinkingDefault:          thinkingDefault,
	}
	if err := r.CreateChatModel(ctx, promoted); err != nil {
		return fmt.Errorf("inserting promoted default chat model: %w", err)
	}
	if _, err := r.db.ExecContext(ctx, `UPDATE chat_active_model SET model_id = ? WHERE model_id = ''`, promoted.ID); err != nil {
		return fmt.Errorf("repointing the active chat model's \"\" sentinel at the promoted row: %w", err)
	}
	return nil
}

// migrateSessionColumns adds role/user_id to a sessions table that predates
// the regular-user-accounts feature. Defaulting every pre-existing (or
// concurrently in-flight) session row to role='admin' is correct, not just
// convenient: before this migration ships, every session that could
// possibly exist WAS an admin session, since domain.User rows didn't exist
// yet to create any other kind.
func (r *Repository) migrateSessionColumns(ctx context.Context) error {
	existing, err := r.existingColumns(ctx, "sessions")
	if err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "sessions", existing, "role", "role TEXT NOT NULL DEFAULT 'admin'"); err != nil {
		return err
	}
	return r.addColumnIfMissing(ctx, "sessions", existing, "user_id", "user_id TEXT NOT NULL DEFAULT ''")
}

// migrateUserColumns adds custom_prompt and is_admin to a users table
// predating them -- already live in production without either, so this
// needs a non-destructive ALTER TABLE, not a fresh CREATE TABLE. A
// pre-existing row defaults to custom_prompt="" (correct, since no user
// could have set one before) and is_admin=false (correct: before this
// column existed, no User row could have been the hardcoded admin --
// packaging/create-admin.sh seeds the first real is_admin=true row).
func (r *Repository) migrateUserColumns(ctx context.Context) error {
	existing, err := r.existingColumns(ctx, "users")
	if err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "users", existing, "custom_prompt", "custom_prompt TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	return r.addColumnIfMissing(ctx, "users", existing, "is_admin", "is_admin BOOLEAN NOT NULL DEFAULT false")
}

// migrateUploadedFileColumns adds chat_id (domain.UploadedFile.ChatID) to
// an uploaded_files table predating persisted chats -- already live in
// production, so a non-destructive ALTER TABLE, not a fresh CREATE TABLE.
// NULLable, no DEFAULT: a pre-existing file has no chat to point at (see
// dialect.go's uploaded_files comment for why NULL, not ""). Runs after
// CreateSchemaSQL, so chats already exists by then.
func (r *Repository) migrateUploadedFileColumns(ctx context.Context) error {
	existing, err := r.existingColumns(ctx, "uploaded_files")
	if err != nil {
		return err
	}
	return r.addColumnIfMissing(ctx, "uploaded_files", existing, "chat_id", "chat_id TEXT REFERENCES chats(id) ON DELETE CASCADE")
}

// legacyHTTPEmbeddingSettings decodes the fields this migration cares
// about from a stored operational-settings JSON blob -- its own struct
// since these fields no longer exist on OperationalSettingsValues; the old
// blob has no json tags, so these field names decode by exact match.
type legacyHTTPEmbeddingSettings struct {
	EmbeddingHTTPEnabled        bool
	EmbeddingHTTPBaseURL        string
	EmbeddingHTTPAPIKey         string
	EmbeddingHTTPModel          string
	EmbeddingHTTPDimensions     int
	EmbeddingRateLimitPerSecond float64
}

// migrateLegacyHTTPEmbeddingConfig is a one-time migration for an install
// using the old single-HTTP-endpoint feature: creates one endpoint row
// (ID "http", for continuity) from the old flat config. Guarded by a
// settings key, not row count, so a later admin deletion isn't
// resurrected on restart.
func (r *Repository) migrateLegacyHTTPEmbeddingConfig(ctx context.Context) error {
	_, migrated, err := r.GetSetting(ctx, ports.SettingsKeyEmbeddingEndpointsMigrated)
	if err != nil {
		return fmt.Errorf("checking embedding endpoints migration marker: %w", err)
	}
	if migrated {
		return nil
	}
	raw, found, err := r.GetSetting(ctx, ports.SettingsKeyOperational)
	if err != nil {
		return fmt.Errorf("reading legacy operational settings: %w", err)
	}
	if !found {
		return r.SaveSetting(ctx, ports.SettingsKeyEmbeddingEndpointsMigrated, "true")
	}
	var legacy legacyHTTPEmbeddingSettings
	if err := json.Unmarshal([]byte(raw), &legacy); err != nil {
		// An unparseable blob is a pre-existing problem SyncSettings
		// tolerates -- mark migrated rather than retrying forever.
		return r.SaveSetting(ctx, ports.SettingsKeyEmbeddingEndpointsMigrated, "true")
	}
	if legacy.EmbeddingHTTPBaseURL != "" {
		name := legacy.EmbeddingHTTPModel
		if name == "" {
			name = "HTTP"
		}
		if err := r.CreateEmbeddingEndpoint(ctx, domain.EmbeddingHTTPEndpoint{
			ID:                 "http",
			Name:               name,
			BaseURL:            legacy.EmbeddingHTTPBaseURL,
			APIKey:             legacy.EmbeddingHTTPAPIKey,
			Model:              legacy.EmbeddingHTTPModel,
			Dimensions:         legacy.EmbeddingHTTPDimensions,
			RateLimitPerSecond: legacy.EmbeddingRateLimitPerSecond,
			Enabled:            legacy.EmbeddingHTTPEnabled,
			CreatedAt:          time.Now(),
		}); err != nil {
			return err
		}
	}
	return r.SaveSetting(ctx, ports.SettingsKeyEmbeddingEndpointsMigrated, "true")
}

// ensureHostIndex and ensureCrawledAtIndex both run after
// migrateDocumentColumns, since a database predating host needs it added
// before an index can be built. Both delegate to ensureIndex, which
// handles MySQL's lack of CREATE INDEX IF NOT EXISTS and the
// concurrent-migration race on Postgres/SQLite.
func (r *Repository) ensureHostIndex(ctx context.Context) error {
	return r.ensureIndex(ctx, "documents", "idx_documents_host", "host")
}

func (r *Repository) ensureCrawledAtIndex(ctx context.Context) error {
	return r.ensureIndex(ctx, "documents", "idx_documents_crawled_at", "crawled_at")
}

// ensureDocumentAliasHostIndex creates document_aliases(host)'s index only
// after migrateDocumentAliasColumns guarantees the column exists --
// building it via the static CreateSchemaSQL() list would fail against a
// pre-existing table.
func (r *Repository) ensureDocumentAliasHostIndex(ctx context.Context) error {
	return r.ensureIndex(ctx, "document_aliases", "idx_document_aliases_host", "host")
}

// ensureLinksToIDIndex creates links(to_id)'s index only after
// migrateLinkColumns guarantees the column exists -- building it in the
// static CreateSchemaSQL() list would fail against a pre-existing table,
// same reasoning as ensureDocumentAliasHostIndex's own comment. This is
// what LinkGraph's rewritten query now scans instead of the old
// documents/document_aliases join.
func (r *Repository) ensureLinksToIDIndex(ctx context.Context) error {
	return r.ensureIndex(ctx, "links", "idx_links_to_id", "to_id")
}

// ensureDocumentsURLIndex backstops idx_documents_url onto a database that
// predates it. documents.url has existed since this table's first
// release (unlike links.to_id), so a fresh install already gets the index
// straight from CreateSchemaSQL -- but an existing production database
// (se.mo-sys.de's included) needs this same backstop CreateSchemaSQL()
// alone can't provide, exactly the gap ensureUploadedFilesChatIDIndex's
// own comment explains (a real, previously-hit incident, not a
// hypothetical one). MySQL needs an explicit prefix length to index a
// TEXT column -- see CreateSchemaSQL's mysql idx_documents_url comment.
func (r *Repository) ensureDocumentsURLIndex(ctx context.Context) error {
	column := "url"
	if r.dialect.Name() == "mysql" {
		column = "url(255)"
	}
	return r.ensureIndex(ctx, "documents", "idx_documents_url", column)
}

// ensureUploadedFilesChatIDIndex creates uploaded_files(chat_id)'s index
// only after migrateUploadedFileColumns guarantees the column exists --
// same gap as ensureDocumentAliasHostIndex describes, but a real one here:
// building it in CreateSchemaSQL once crashed every binary at startup
// against se.mo-sys.de's production Postgres, with "column \"chat_id\"
// does not exist" (SQLite/CI's fresh-DB-every-time never hit this).
func (r *Repository) ensureUploadedFilesChatIDIndex(ctx context.Context) error {
	return r.ensureIndex(ctx, "uploaded_files", "idx_uploaded_files_chat_id", "chat_id")
}

// ensureIndex creates a single-column index on table(column) if missing,
// tolerating both MySQL's lack of IF NOT EXISTS and the benign
// concurrent-creation race when search/admin/crawl all migrate at once
// (see isAlreadyExistsError).
func (r *Repository) ensureIndex(ctx context.Context, table, indexName, column string) error {
	if r.dialect.Name() == "mysql" {
		_, _ = r.db.ExecContext(ctx, "CREATE INDEX "+indexName+" ON "+table+"("+column+")")
		return nil
	}
	if _, err := r.db.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS "+indexName+" ON "+table+"("+column+")"); err != nil && !isAlreadyExistsError(err) {
		return fmt.Errorf("creating %s: %w", indexName, err)
	}
	return nil
}

// isAlreadyExistsError reports whether err is the benign race where two of
// search/admin/crawl migrate the same table at once: both see a
// column/index missing, both add it, and the loser gets an
// already-exists/duplicate error though it's created either way. Covers
// Postgres's/MySQL's/SQLite's phrasings.
func isAlreadyExistsError(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "already exists") ||
		strings.Contains(msg, "duplicate key value violates unique constraint") ||
		strings.Contains(msg, "Duplicate column name") ||
		strings.Contains(msg, "duplicate column name") // SQLite
}

// isColumnMissingError reports whether err is the benign race
// dropColumnIfPresent tolerates: two of search/admin/crawl both see a
// column present and both DROP it, and the loser gets a
// column-doesn't-exist error though it's gone either way. Covers
// Postgres's/MySQL's/SQLite's phrasings for ALTER TABLE ... DROP COLUMN
// against a column that's already gone.
func isColumnMissingError(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "no such column") || // SQLite
		strings.Contains(msg, "does not exist") || // Postgres
		strings.Contains(msg, "check that it exists") // MySQL ("Can't DROP COLUMN ...")
}

// isForeignKeyViolationError reports whether err is a foreign key
// violation, across all three dialects -- used by UpdateEmbedding to
// silently ignore an upsert for a since-deleted doc_id, the same no-op a
// plain UPDATE...WHERE id=? would produce.
func isForeignKeyViolationError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "FOREIGN KEY constraint failed") ||
		strings.Contains(msg, "violates foreign key constraint") ||
		strings.Contains(msg, "foreign key constraint fails")
}

// isSQLiteBusyError reports whether err is modernc.org/sqlite's
// SQLITE_BUSY (plain or an extended result code variant) -- shows up when
// two processes race to convert a brand new file to WAL mode, see
// retrySQLiteBusy.
func isSQLiteBusyError(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "SQLITE_BUSY") || strings.Contains(msg, "database is locked")
}

// retrySQLiteBusy runs fn, retrying with a short backoff on SQLITE_BUSY.
// PRAGMA busy_timeout doesn't cover the one-time WAL-mode conversion
// (re-opening the -shm file can SQLITE_BUSY before busy_timeout engages)
// -- short retries cover that startup race instead. See New()'s call sites.
func retrySQLiteBusy(ctx context.Context, fn func() error) error {
	const maxAttempts = 10
	var err error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err = fn(); err == nil || !isSQLiteBusyError(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return err
}

// migrateDocumentColumns adds host/version/crawled_at/norm_embedding to a
// documents table predating them, and backfills host/pagerank for any
// pre-existing row, so an upgrade needs no manual step. norm_embedding is
// retired (SaveDocument) -- kept for compatibility, never backfilled.
func (r *Repository) migrateDocumentColumns(ctx context.Context) error {
	existing, err := r.existingColumns(ctx, "documents")
	if err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "documents", existing, "host", "host TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "documents", existing, "version", "version INTEGER NOT NULL DEFAULT 1"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "documents", existing, "crawled_at", "crawled_at TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "documents", existing, "norm_embedding", "norm_embedding REAL NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "documents", existing, "pagerank", "pagerank REAL NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "documents", existing, "content_hash", "content_hash TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "documents", existing, "simhash", "simhash TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// path_key backs PrioritizeUnindexed's path-based priority tier (see
	// ExistingDocumentPaths) -- starts '' on a pre-existing row, same as
	// content_hash/simhash above; never backfilled, since a stale/missing
	// path_key only ever degrades to "not path-known," the safe default.
	if err := r.addColumnIfMissing(ctx, "documents", existing, "path_key", "path_key TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := r.ensureIndex(ctx, "documents", "idx_documents_path_key", "path_key"); err != nil {
		return err
	}
	// tokenizer_version/index_vocabulary back the admin "Rebuild search
	// index" job. DEFAULT 1 marks every pre-existing row as built by the
	// legacy tokenizer (outdated); index_vocabulary defaults true and is
	// corrected once, right after the column is first added, from the
	// uploads that explicitly opted out of keyword indexing.
	addedIndexVocabulary := !existing["index_vocabulary"]
	if err := r.addColumnIfMissing(ctx, "documents", existing, "tokenizer_version", "tokenizer_version INTEGER NOT NULL DEFAULT 1"); err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "documents", existing, "index_vocabulary", "index_vocabulary BOOLEAN NOT NULL DEFAULT true"); err != nil {
		return err
	}
	if addedIndexVocabulary {
		if err := r.backfillIndexVocabulary(ctx); err != nil {
			return err
		}
	}
	if err := r.ensureIndex(ctx, "documents", "idx_documents_tokenizer_version", "tokenizer_version"); err != nil {
		return err
	}
	if err := r.backfillHost(ctx); err != nil {
		return err
	}
	if err := r.backfillContentFingerprints(ctx); err != nil {
		return err
	}
	return r.backfillPageRank(ctx)
}

// backfillIndexVocabulary marks documents created by an upload that opted
// out of keyword indexing (document_jobs.index_vocabulary = false) as such
// on documents.index_vocabulary, so a later search-index rebuild does not
// create postings the admin deliberately kept out of keyword search. Runs
// once, when the column is first added.
func (r *Repository) backfillIndexVocabulary(ctx context.Context) error {
	_, err := r.db.ExecContext(ctx, `UPDATE documents SET index_vocabulary = false
		WHERE id IN (SELECT doc_id FROM document_jobs WHERE index_vocabulary = false AND doc_id <> '')`)
	if err != nil {
		return fmt.Errorf("backfilling index_vocabulary: %w", err)
	}
	return nil
}

// migrateDocumentAliasColumns adds host to a document_aliases table
// predating it (only matters for a database from this feature's first
// release). Backfilled from each row's alias_url, same as documents.host
// from url -- see backfillDocumentAliasHosts.
func (r *Repository) migrateDocumentAliasColumns(ctx context.Context) error {
	existing, err := r.existingColumns(ctx, "document_aliases")
	if err != nil {
		return err
	}
	if err := r.addColumnIfMissing(ctx, "document_aliases", existing, "host", "host TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	return r.backfillDocumentAliasHosts(ctx)
}

// migrateLinkColumns adds to_id to a links table predating it --
// insertLinksBatch resolves and populates it once, at insert time (or
// later, in a bounded catch-up batch via ResolvePendingLinks), so
// LinkGraph can scan links(to_id) directly instead of re-resolving every
// row against documents/document_aliases on every PageRank recompute (the
// join this column replaces; see LinkGraph's own comment). ” is this
// column's "not yet resolved" sentinel, the same NOT NULL DEFAULT ”
// convention this schema already uses elsewhere (e.g. host). MySQL needs
// an explicit VARCHAR(64) rather than TEXT -- matching documents.id's own
// MySQL type (dialect.go) -- since idx_links_to_id (ensureLinksToIDIndex)
// needs an indexable, non-BLOB/TEXT column there.
func (r *Repository) migrateLinkColumns(ctx context.Context) error {
	existing, err := r.existingColumns(ctx, "links")
	if err != nil {
		return err
	}
	toIDType := "TEXT NOT NULL DEFAULT ''"
	if r.dialect.Name() == "mysql" {
		toIDType = "VARCHAR(64) NOT NULL DEFAULT ''"
	}
	return r.addColumnIfMissing(ctx, "links", existing, "to_id", "to_id "+toIDType)
}

// backfillDocumentAliasHosts fills host for any document_aliases row
// saved before that column existed (defaults to empty) -- see
// migrateDocumentAliasColumns. A no-op once every row has it.
func (r *Repository) backfillDocumentAliasHosts(ctx context.Context) error {
	rows, err := r.db.QueryContext(ctx, `SELECT alias_url FROM document_aliases WHERE host = ?`, "")
	if err != nil {
		return fmt.Errorf("finding document_aliases rows needing a host backfill: %w", err)
	}
	var pending []string
	for rows.Next() {
		var aliasURL string
		if err := rows.Scan(&aliasURL); err != nil {
			rows.Close()
			return fmt.Errorf("scanning row: %w", err)
		}
		pending = append(pending, aliasURL)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	updateSQL := `UPDATE document_aliases SET host = ? WHERE alias_url = ?`
	for _, aliasURL := range pending {
		if _, err := r.db.ExecContext(ctx, updateSQL, hostOf(aliasURL), aliasURL); err != nil {
			return fmt.Errorf("backfilling host for alias %s: %w", aliasURL, err)
		}
	}
	return nil
}

// existingColumns introspects which columns a table has, so
// migrate*Columns only ALTERs in what's missing (dialects vary in
// whether ADD COLUMN IF NOT EXISTS exists at all).
func (r *Repository) existingColumns(ctx context.Context, table string) (map[string]bool, error) {
	cols := make(map[string]bool)
	var rows *sql.Rows
	var err error
	if r.dialect.Name() == "sqlite" {
		rows, err = r.db.QueryContext(ctx, "PRAGMA table_info("+table+")")
	} else {
		rows, err = r.db.QueryContext(ctx,
			`SELECT column_name FROM information_schema.columns WHERE table_name = ?`, table)
	}
	if err != nil {
		return nil, fmt.Errorf("introspecting %s columns: %w", table, err)
	}
	defer rows.Close()

	if r.dialect.Name() == "sqlite" {
		for rows.Next() {
			var cid int
			var name, ctype string
			var notnull, pk int
			var dflt sql.NullString
			if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
				return nil, fmt.Errorf("scanning column info: %w", err)
			}
			cols[name] = true
		}
	} else {
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return nil, fmt.Errorf("scanning column info: %w", err)
			}
			cols[name] = true
		}
	}
	return cols, rows.Err()
}

// backfillHost fills host for any row saved before that column existed
// (defaults to empty), so search/filtering and the overview charts see
// every previously-indexed page too. A no-op once every row has it.
func (r *Repository) backfillHost(ctx context.Context) error {
	rows, err := r.db.QueryContext(ctx, `SELECT id, url FROM documents WHERE host = ?`, "")
	if err != nil {
		return fmt.Errorf("finding rows needing a host backfill: %w", err)
	}
	type idURL struct{ id, url string }
	var pending []idURL
	for rows.Next() {
		var iu idURL
		if err := rows.Scan(&iu.id, &iu.url); err != nil {
			rows.Close()
			return fmt.Errorf("scanning row: %w", err)
		}
		pending = append(pending, iu)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	updateSQL := `UPDATE documents SET host = ? WHERE id = ?`
	for _, iu := range pending {
		if _, err := r.db.ExecContext(ctx, updateSQL, hostOf(iu.url), iu.id); err != nil {
			return fmt.Errorf("backfilling host for %s: %w", iu.id, err)
		}
	}
	return nil
}

// backfillContentFingerprints fills content_hash/simhash for rows saved
// before those columns existed, computed from stored text (no re-crawl
// needed) -- lets RunContentDedupJob find duplicates predating the
// feature once enabled. A no-op once every row has one.
func (r *Repository) backfillContentFingerprints(ctx context.Context) error {
	rows, err := r.db.QueryContext(ctx, `SELECT id, text FROM documents WHERE content_hash = ?`, "")
	if err != nil {
		return fmt.Errorf("finding rows needing a content fingerprint backfill: %w", err)
	}
	type idText struct{ id, text string }
	var pending []idText
	for rows.Next() {
		var it idText
		if err := rows.Scan(&it.id, &it.text); err != nil {
			rows.Close()
			return fmt.Errorf("scanning row: %w", err)
		}
		pending = append(pending, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	updateSQL := `UPDATE documents SET content_hash = ?, simhash = ? WHERE id = ?`
	for _, it := range pending {
		contentHash := domain.ContentHash(it.text)
		simhash := domain.EncodeSimHash64(domain.SimHash64(it.text))
		if _, err := r.db.ExecContext(ctx, updateSQL, contentHash, simhash, it.id); err != nil {
			return fmt.Errorf("backfilling content fingerprint for %s: %w", it.id, err)
		}
	}
	return nil
}

// backfillPageRank fills pagerank for any row saved before that column
// existed with a neutral 1/N score, not a bare 0 -- 0 would unfairly rank
// it last once PageRankWeight is turned on. A real score is always
// positive, so 0 unambiguously means "never assigned".
func (r *Repository) backfillPageRank(ctx context.Context) error {
	var totalDocs int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM documents`).Scan(&totalDocs); err != nil {
		return fmt.Errorf("counting documents for pagerank backfill: %w", err)
	}
	if totalDocs == 0 {
		return nil
	}
	neutral := 1.0 / float64(totalDocs)
	if _, err := r.db.ExecContext(ctx, `UPDATE documents SET pagerank = ? WHERE pagerank = ?`, neutral, 0); err != nil {
		return fmt.Errorf("backfilling pagerank: %w", err)
	}
	return nil
}

// Close releases upsertEmbeddingStmt (never prepared -- and so nil -- if
// this Repository's own saveDocumentEmbeddings was never actually called)
// before closing the underlying connection pool.
func (r *Repository) Close() error {
	if r.upsertEmbeddingStmt != nil {
		if err := r.upsertEmbeddingStmt.Close(); err != nil {
			return fmt.Errorf("closing prepared embedding upsert statement: %w", err)
		}
	}
	return r.db.Close()
}

// Ping confirms the database connection is alive, for GET /healthz -- a
// plain connection check, not a query against any application table.
func (r *Repository) Ping(ctx context.Context) error {
	return r.db.PingContext(ctx)
}

// SaveDocument upserts doc keyed by its ID (deterministic from URL, so a
// re-crawl lands on the same row). When content changes, the previous
// version is archived to document_versions and pruned to maxVersions-1
// (oldest first); unchanged content just refreshes crawled_at. Always
// indexes vocabulary (BM25 postings) -- the crawl path's only entry point,
// where every document is meant to surface in ordinary keyword search. See
// SaveDocumentOptionalVocabulary for the Document-upload path, which can
// skip that.
func (r *Repository) SaveDocument(ctx context.Context, doc domain.Document, embeddings map[string][]float32, maxVersions, titleWeight int) error {
	return r.saveDocument(ctx, doc, embeddings, maxVersions, titleWeight, true)
}

// SaveDocumentOptionalVocabulary is SaveDocument's Document-upload sibling:
// identical indexing (embeddings, dedup fingerprints, version history), but
// indexVocabulary=false skips BM25 postings entirely -- for uploaded
// content an admin wants findable only via similarity search, not ordinary
// keyword search.
func (r *Repository) SaveDocumentOptionalVocabulary(ctx context.Context, doc domain.Document, embeddings map[string][]float32, maxVersions, titleWeight int, indexVocabulary bool) error {
	return r.saveDocument(ctx, doc, embeddings, maxVersions, titleWeight, indexVocabulary)
}

// resolveDocumentVersion decides doc's version and pagerank for this save,
// archiving the previous row into document_versions (and pruning old
// archives past maxVersions) when its text actually changed -- extracted
// out of saveDocument to keep that function's own cognitive complexity
// down.
func (r *Repository) resolveDocumentVersion(ctx context.Context, tx *boundTx, doc domain.Document, maxVersions int) (version int, pagerank float64, err error) {
	version = 1
	var existingVersion int
	var existingText string
	var existingPageRank float64
	selectSQL := `SELECT version, text, pagerank FROM documents WHERE id = ?`
	switch selectErr := tx.QueryRowContext(ctx, selectSQL, doc.ID).Scan(&existingVersion, &existingText, &existingPageRank); {
	case selectErr == sql.ErrNoRows:
		// New document: version stays 1, nothing to archive. Gives it a
		// neutral placeholder pagerank, not the column's bare-0 default,
		// so it isn't ranked dead last before the next RunPageRankJob
		// scores it (see backfillPageRank).
		//
		// This used to be computed exactly as 1/(N+1) via a live SELECT
		// COUNT(*) in this same transaction -- but that's an unindexed
		// full-table scan per insert, so N new pages did O(N^2) row-scans
		// overall (plus a full-table read lock against concurrent crawl
		// workers). Exactness bought nothing, since RunPageRankJob
		// immediately supersedes it anyway. newDocumentPlaceholderPageRank
		// is a fixed, always-positive placeholder instead -- cheap (no
		// query) and just as neutral.
		return version, newDocumentPlaceholderPageRank, nil
	case selectErr != nil:
		return 0, 0, fmt.Errorf("checking existing document: %w", selectErr)
	case existingText == doc.Text:
		return existingVersion, existingPageRank, nil // unchanged content: not a new version
	}

	archiveSQL := `INSERT INTO document_versions (doc_id, version, title, text, doc_length, crawled_at)
	                     SELECT id, version, title, text, doc_length, crawled_at FROM documents WHERE id = ?`
	if _, err := tx.ExecContext(ctx, archiveSQL, doc.ID); err != nil {
		return 0, 0, fmt.Errorf("archiving previous version: %w", err)
	}
	version = existingVersion + 1
	pagerank = existingPageRank

	// keep is how many archived rows may remain for doc_id -- maxVersions
	// counts the current row too, so maxVersions=1 keeps no archived
	// history (keep=0, and LIMIT 0 below deletes every archived row).
	keep := maxVersions - 1
	if keep < 0 {
		keep = 0
	}
	// The kept-versions LIMIT is nested inside a derived table (FROM
	// subquery), not the direct operand of NOT IN, since MySQL rejects
	// "LIMIT & IN/ALL/ANY/SOME subquery" used directly -- a derived
	// table sidesteps that on every dialect.
	pruneSQL := `DELETE FROM document_versions WHERE doc_id = ? AND version NOT IN (
	                     SELECT version FROM (
	                       SELECT version FROM document_versions WHERE doc_id = ? ORDER BY version DESC LIMIT ?
	                     ) kept_versions
	                   )`
	if _, err := tx.ExecContext(ctx, pruneSQL, doc.ID, doc.ID, keep); err != nil {
		return 0, 0, fmt.Errorf("pruning old document versions: %w", err)
	}
	return version, pagerank, nil
}

// saveDocumentLinks dedups doc.Links (dropping a self-link) and replaces
// doc.ID's links rows in saveDocumentInsertBatchSize batches -- extracted
// out of saveDocument to keep that function's own cognitive complexity
// down.
func (r *Repository) saveDocumentLinks(ctx context.Context, tx *boundTx, doc domain.Document) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM links WHERE from_id = ?`, doc.ID); err != nil {
		return fmt.Errorf("deleting old links: %w", err)
	}
	seenLinks := make(map[string]bool)
	links := make([]string, 0, len(doc.Links))
	for _, link := range doc.Links {
		// A link back to the page itself (e.g. a logo/home link) isn't
		// meaningful -- skip it so it can't inflate either count.
		if link == doc.URL || seenLinks[link] {
			continue
		}
		seenLinks[link] = true
		links = append(links, link)
	}
	for start := 0; start < len(links); start += saveDocumentInsertBatchSize {
		end := start + saveDocumentInsertBatchSize
		if end > len(links) {
			end = len(links)
		}
		if err := r.insertLinksBatch(ctx, tx, doc.ID, links[start:end]); err != nil {
			return err
		}
	}
	return nil
}

func (r *Repository) saveDocument(ctx context.Context, doc domain.Document, embeddings map[string][]float32, maxVersions, titleWeight int, indexVocabulary bool) error {
	// Warms upsertEmbeddingStmt's lazy sync.Once BEFORE opening the
	// transaction below, not after: preparing it needs its own pool
	// connection, and SQLite's pool is capped at exactly one (see
	// ConfigurePool) -- doing this instead from inside
	// saveDocumentEmbeddings, while this function's own BeginTx already
	// holds that one connection, deadlocks the first-ever call (confirmed
	// live: go test -race hung a full 600s, goroutine dump showing
	// Tx.awaitDone). Already-warm on every call after the first, so this
	// is a no-op past construction's own very first SaveDocument.
	if _, err := r.prepareUpsertEmbeddingStmt(ctx); err != nil {
		return fmt.Errorf("preparing embedding upsert statement: %w", err)
	}
	tokens := indexTokens(doc.Title, doc.Text, titleWeight)
	// documents.embedding/norm_embedding are retired (vectors now live in
	// document_embeddings) -- migrations only add columns, never drop
	// them, so these stay NOT NULL but always written empty now.
	embBlob := EncodeEmbedding(nil)
	normEmbedding := domain.VectorNorm(nil)
	host := hostOf(doc.URL)
	now := time.Now().UTC().Format(crawledAtLayout)

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("starting transaction: %w", err)
	}
	defer tx.Rollback()

	version, pagerank, err := r.resolveDocumentVersion(ctx, tx, doc, maxVersions)
	if err != nil {
		return err
	}

	// content_hash/simhash are always computed, regardless of whether
	// content-dedup is enabled -- mirrors host/pagerank's always-populated
	// treatment. application.RunContentDedupJob is what acts on a match;
	// this just keeps every document's fingerprint current so that job
	// never needs a separate backfill pass.
	contentHash := domain.ContentHash(doc.Text)
	simhash := domain.EncodeSimHash64(domain.SimHash64(doc.Text))

	if _, err := tx.ExecContext(ctx, r.dialect.UpsertDocumentSQL(),
		doc.ID, doc.URL, doc.Title, doc.Text, len(tokens), embBlob, normEmbedding, pagerank, host, version, now, contentHash, simhash,
		domain.TokenizerVersion, indexVocabulary, doc.PathKey,
	); err != nil {
		return fmt.Errorf("saving document: %w", err)
	}

	// Writes every enabled provider's vector into document_embeddings (the
	// real source of truth), plus its pgvector ANN column on Postgres
	// wherever EnableANN succeeded for it.
	if err := r.saveDocumentEmbeddings(ctx, tx, doc.ID, embeddings); err != nil {
		return err
	}

	// Always clears any postings from a prior save of this same doc.ID --
	// needed even when indexVocabulary is now false, in case an earlier
	// save (or a re-import with the toggle flipped) left rows behind.
	if _, err := tx.ExecContext(ctx, `DELETE FROM postings WHERE doc_id = ?`, doc.ID); err != nil {
		return fmt.Errorf("deleting old postings: %w", err)
	}

	if indexVocabulary {
		if err := r.writePostings(ctx, tx, doc.ID, tokens); err != nil {
			return err
		}
	}

	if err := r.saveDocumentLinks(ctx, tx, doc); err != nil {
		return err
	}

	return tx.Commit()
}

// indexTokens is the one place that decides which terms a document is
// indexed under: the title repeated titleWeight times before the body -- no
// BM25F-style fielded formula, so this is how a title match counts more than
// a body match. A non-positive titleWeight (e.g. an older test's zero) is
// treated as 1, not "no title." Shared by SaveDocument (crawl) and
// ReindexDocument (admin rebuild) so the two can never diverge.
func indexTokens(title, text string, titleWeight int) []string {
	if titleWeight <= 0 {
		titleWeight = 1
	}
	return domain.Tokenize(strings.Repeat(title+" ", titleWeight) + text)
}

// writePostings inserts one postings row per distinct token (with its
// frequency) in saveDocumentInsertBatchSize batches. The caller has already
// deleted the document's old postings in the same transaction.
func (r *Repository) writePostings(ctx context.Context, tx *boundTx, docID string, tokens []string) error {
	counts := make(map[string]int)
	for _, t := range tokens {
		counts[t]++
	}
	terms := make([]string, 0, len(counts))
	for term := range counts {
		terms = append(terms, term)
	}
	for start := 0; start < len(terms); start += saveDocumentInsertBatchSize {
		end := start + saveDocumentInsertBatchSize
		if end > len(terms) {
			end = len(terms)
		}
		if err := r.insertPostingsBatch(ctx, tx, docID, terms[start:end], counts); err != nil {
			return err
		}
	}
	return nil
}

// DocumentIDsNeedingReindex lists up to limit document IDs that sort after
// afterID and were indexed by a tokenizer older than version, in id order --
// keyset paging, so a rebuild over millions of documents never loads the
// whole ID set. Documents already on the current version (including ones a
// crawl saved after the tokenizer changed) are never returned.
func (r *Repository) DocumentIDsNeedingReindex(ctx context.Context, afterID string, version, limit int) ([]string, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT id FROM documents WHERE id > ? AND tokenizer_version < ? ORDER BY id LIMIT ?`,
		afterID, version, limit)
	if err != nil {
		return nil, fmt.Errorf("listing documents needing reindex: %w", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scanning document id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing documents needing reindex: %w", err)
	}
	return ids, nil
}

// CountDocumentsBelowTokenizerVersion counts documents indexed by a
// tokenizer older than version -- the "search index is outdated" signal.
func (r *Repository) CountDocumentsBelowTokenizerVersion(ctx context.Context, version int) (int, error) {
	var n int
	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM documents WHERE tokenizer_version < ?`, version).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("counting outdated documents: %w", err)
	}
	return n, nil
}

// ReindexDocument rebuilds one document's postings and doc_length from its
// stored title/text with the current tokenizer, in a single transaction, and
// stamps it with version. found is false when the document no longer exists
// (deleted mid-run); skipped is true when it is already at version or newer
// (a crawl re-saved it, or another run got there first) -- both make a
// concurrent or repeated run safe and idempotent.
//
// The row is read inside the transaction with a row lock (Postgres/MySQL),
// so a concurrent crawl re-save of the same document waits and the text
// indexed here is always the freshest. Lock order -- documents row first,
// then postings -- is the same as SaveDocument's, so no new deadlock cycle.
// Postings are rebuilt only when the document's index_vocabulary flag is
// set, so uploads kept out of keyword search stay out. Pagerank, links,
// versions, fingerprints and embeddings are untouched. The returned
// Document carries just ID/URL/Title/Text, for the caller's re-embedding.
func (r *Repository) ReindexDocument(ctx context.Context, id string, titleWeight, version int) (doc domain.Document, skipped, found bool, err error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.Document{}, false, false, fmt.Errorf("starting transaction: %w", err)
	}
	defer tx.Rollback()

	var url, title, text sql.NullString
	var indexVocabulary bool
	var current int
	selectSQL := `SELECT url, title, text, index_vocabulary, tokenizer_version FROM documents WHERE id = ?`
	switch selectErr := tx.QueryRowForUpdateContext(ctx, selectSQL, id).Scan(&url, &title, &text, &indexVocabulary, &current); {
	case selectErr == sql.ErrNoRows:
		return domain.Document{}, false, false, nil
	case selectErr != nil:
		return domain.Document{}, false, false, fmt.Errorf("reading document %s: %w", id, selectErr)
	}
	doc = domain.Document{ID: id, URL: url.String, Title: title.String, Text: text.String}
	if current >= version {
		return doc, true, true, nil
	}

	tokens := indexTokens(doc.Title, doc.Text, titleWeight)
	if _, err := tx.ExecContext(ctx, `UPDATE documents SET doc_length = ?, tokenizer_version = ? WHERE id = ?`, len(tokens), version, id); err != nil {
		return domain.Document{}, false, false, fmt.Errorf("updating document %s: %w", id, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM postings WHERE doc_id = ?`, id); err != nil {
		return domain.Document{}, false, false, fmt.Errorf("deleting old postings of %s: %w", id, err)
	}
	if indexVocabulary {
		if err := r.writePostings(ctx, tx, id, tokens); err != nil {
			return domain.Document{}, false, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return domain.Document{}, false, false, fmt.Errorf("committing reindex of %s: %w", id, err)
	}
	return doc, false, true, nil
}

// saveDocumentEmbeddings upserts one document_embeddings row per
// provider, plus its pgvector ANN column when EnableANN succeeded for it
// -- shared by SaveDocument/UpdateEmbedding via a caller-supplied dbExecer
// (*sql.DB or *sql.Tx), so each call site's own atomicity is respected.
type dbExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (r *Repository) saveDocumentEmbeddings(ctx context.Context, exec dbExecer, docID string, embeddings map[string][]float32) error {
	upsertStmt, err := r.prepareUpsertEmbeddingStmt(ctx)
	if err != nil {
		return fmt.Errorf("preparing embedding upsert statement: %w", err)
	}
	// A transaction pins one specific connection, so a statement prepared
	// against r.db (possibly a different pooled connection) can't be
	// executed on it directly -- tx.StmtContext gives back an
	// equivalent statement bound to this transaction instead, reusing
	// upsertStmt's already-resolved query text rather than passing a bare
	// SQL string through exec.ExecContext the way this loop used to.
	if tx, ok := exec.(*boundTx); ok {
		upsertStmt = tx.StmtContext(ctx, upsertStmt)
	}
	for provider, vec := range embeddings {
		embBlob := EncodeEmbedding(vec)
		norm := domain.VectorNorm(vec)
		if _, err := upsertStmt.ExecContext(ctx, docID, provider, embBlob, norm); err != nil {
			return fmt.Errorf("saving %s embedding: %w", provider, err)
		}
		if r.ann.isAvailable(provider) {
			shards := r.ann.shardsFor(provider)
			bounds := vectorShardBounds(len(vec), shards)
			setClauses := make([]string, shards)
			args := make([]interface{}, 0, shards+1)
			for shard := 0; shard < shards; shard++ {
				setClauses[shard] = vectorColumnNameFor(provider, shard, shards) + " = ?::halfvec"
				args = append(args, formatPgVectorLiteral(vec[bounds[shard]:bounds[shard+1]]))
			}
			args = append(args, docID)
			vecSQL := `UPDATE documents SET ` + strings.Join(setClauses, ", ") + ` WHERE id = ?`
			if _, err := exec.ExecContext(ctx, vecSQL, args...); err != nil {
				return fmt.Errorf("saving %s embedding vector: %w", provider, err)
			}
		}
	}
	return nil
}

// saveDocumentInsertBatchSize bounds how many postings/links rows one
// multi-row INSERT covers, replacing one-INSERT-per-row. Each row is 3
// placeholders; SQLite's SQLITE_MAX_VARIABLE_NUMBER is 999, so 300
// rows/chunk (900 params) stays safely under it (Postgres/MySQL limits
// are never the constraint).
const saveDocumentInsertBatchSize = 300

// insertPostingsBatch runs one multi-row INSERT INTO postings covering
// terms (a saveDocumentInsertBatchSize-sized or smaller chunk from
// SaveDocument), looking each term's frequency up in counts.
func (r *Repository) insertPostingsBatch(ctx context.Context, tx *boundTx, docID string, terms []string, counts map[string]int) error {
	if len(terms) == 0 {
		return nil
	}
	var stmt strings.Builder
	stmt.WriteString("INSERT INTO postings (term, doc_id, term_freq) VALUES ")
	args := make([]interface{}, 0, len(terms)*3)
	for i, term := range terms {
		if i > 0 {
			stmt.WriteString(", ")
		}
		stmt.WriteString("(?, ?, ?)")
		args = append(args, term, docID, counts[term])
	}
	if _, err := tx.ExecContext(ctx, stmt.String(), args...); err != nil {
		return fmt.Errorf("saving postings batch: %w", err)
	}
	return nil
}

// setPostgresResolutionWorkMem bumps work_mem for the remainder of the
// CURRENT transaction, Postgres only, right before insertLinksBatch's or
// ResolvePendingLinks's documents/document_aliases join. Both are far
// smaller than the old full-table LinkGraph join this migration replaces
// (bounded to one insert batch, or to pendingLinkResolveBatchSize rows),
// but each is still a real join -- and under concurrent write pressure
// from other crawls hitting the same database, Postgres can still choose
// to spill a hash/sort to disk rather than do it in memory without enough
// work_mem, exactly the condition behind the original query's measured
// 90.9s worst case. SET LOCAL only lasts until this transaction's
// COMMIT/ROLLBACK, so it must run inside the same transaction the
// resolution query itself runs in (both insertLinksBatch and
// ResolvePendingLinks already take/open one). SQLite/MySQL have no
// equivalent knob worth adding, so this is a no-op for both -- LinkGraph
// itself no longer needs this at all, since it's a plain indexed scan now.
func (r *Repository) setPostgresResolutionWorkMem(ctx context.Context, tx *boundTx) error {
	if r.dialect.Name() != "postgres" {
		return nil
	}
	if _, err := tx.ExecContext(ctx, "SET LOCAL work_mem = '64MB'"); err != nil {
		return fmt.Errorf("setting work_mem for link resolution: %w", err)
	}
	return nil
}

// insertLinksBatch runs one multi-row INSERT INTO links covering links (a
// saveDocumentInsertBatchSize-sized or smaller chunk from SaveDocument,
// already deduplicated and self-loop-filtered), resolving each link's
// to_id as part of the SAME statement -- an INSERT ... SELECT joining a
// derived table of this batch's (to_url, to_host) pairs against
// documents/document_aliases, the same COALESCE(d.id, da.canonical_id)
// resolution LinkGraph's old per-recompute query used, but bounded to just
// this batch rather than a full-table join. A target not yet
// crawled/indexed (neither join matches) resolves to ” via the trailing
// COALESCE fallback -- this table's usual NOT NULL DEFAULT ” sentinel for
// "no value" -- and ResolvePendingLinks retries it later.
func (r *Repository) insertLinksBatch(ctx context.Context, tx *boundTx, docID string, links []string) error {
	if len(links) == 0 {
		return nil
	}
	if err := r.setPostgresResolutionWorkMem(ctx, tx); err != nil {
		return err
	}

	args := make([]interface{}, 0, 1+len(links)*2)
	args = append(args, docID)

	var values strings.Builder
	for i, link := range links {
		if i > 0 {
			values.WriteString(" UNION ALL ")
		}
		if i == 0 {
			// Column aliases only need stating once -- every dialect names
			// a UNION's derived-table columns after its first branch.
			values.WriteString("SELECT ? AS to_url, ? AS to_host")
		} else {
			values.WriteString("SELECT ?, ?")
		}
		args = append(args, link, hostOf(link))
	}

	query := `INSERT INTO links (from_id, to_url, to_host, to_id)
	          SELECT ?, v.to_url, v.to_host, COALESCE(d.id, da.canonical_id, '')
	          FROM (` + values.String() + `) v
	          LEFT JOIN documents d ON d.url = v.to_url
	          LEFT JOIN document_aliases da ON da.alias_url = v.to_url`
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("saving links batch: %w", err)
	}
	return nil
}

// pendingLinkResolveBatchSize bounds how many to_id = ” links
// ResolvePendingLinks resolves per call. A link's target may not have been
// crawled yet when insertLinksBatch first tried it, so this backlog can
// grow with the corpus -- capping it keeps each call's cost predictable
// (one bounded select, one bounded join, one batch of updates) rather than
// letting it become an unbounded catch-up scan the longer a target stays
// uncrawled.
const pendingLinkResolveBatchSize = 5000

// linkTargetResolveChunkSize bounds how many URLs one resolveLinkTargets
// lookup covers per underlying query. insertLinksBatch's own INSERT ...
// SELECT (bounded by saveDocumentInsertBatchSize=300) safely fits under
// SQLite's default compound-SELECT term limit (SQLITE_MAX_COMPOUND_SELECT
// = 500) as one UNION ALL, but ResolvePendingLinks' batch
// (pendingLinkResolveBatchSize=5000) does not -- so resolveLinkTargets
// instead chunks into plain "IN (...)" lookups here, well under both that
// compound-SELECT limit and SQLite's SQLITE_MAX_VARIABLE_NUMBER=999,
// mirroring saveDocumentInsertBatchSize's own reasoning.
const linkTargetResolveChunkSize = 300

// resolveLinkTargets resolves urls (a distinct batch of links.to_url
// values, of any size) to their document ID, via the same
// documents/document_aliases lookup LinkGraph's old per-recompute join
// used to run against every link row -- here chunked to just
// linkTargetResolveChunkSize URLs per underlying query rather than a
// full-table join. Shared by ResolvePendingLinks; a URL absent from the
// returned map has no resolvable target yet (still uncrawled, and not a
// known alias).
func (r *Repository) resolveLinkTargets(ctx context.Context, tx *boundTx, urls []string) (map[string]string, error) {
	resolved := make(map[string]string, len(urls))
	for start := 0; start < len(urls); start += linkTargetResolveChunkSize {
		end := start + linkTargetResolveChunkSize
		if end > len(urls) {
			end = len(urls)
		}
		if err := r.resolveLinkTargetsChunk(ctx, tx, urls[start:end], resolved); err != nil {
			return nil, err
		}
	}
	return resolved, nil
}

// resolveLinkTargetsChunk resolves one linkTargetResolveChunkSize-or-smaller
// chunk of urls, writing results into resolved. documents.url is checked
// first (via idx_documents_url); only a URL that misses there falls
// through to a second document_aliases.alias_url lookup (already its
// primary key) -- the same documents-then-aliases priority LinkGraph's old
// COALESCE(d.id, da.canonical_id) join gave.
func (r *Repository) resolveLinkTargetsChunk(ctx context.Context, tx *boundTx, urls []string, resolved map[string]string) error {
	if len(urls) == 0 {
		return nil
	}
	args := make([]interface{}, len(urls))
	unresolved := make(map[string]bool, len(urls))
	for i, u := range urls {
		args[i] = u
		unresolved[u] = true
	}

	docQuery := `SELECT url, id FROM documents WHERE url IN (` + bindMarks(len(urls)) + `)`
	docRows, err := tx.QueryContext(ctx, docQuery, args...)
	if err != nil {
		return fmt.Errorf("resolving link targets via documents: %w", err)
	}
	for docRows.Next() {
		var url, id string
		if err := docRows.Scan(&url, &id); err != nil {
			docRows.Close()
			return fmt.Errorf("scanning resolved document target: %w", err)
		}
		resolved[url] = id
		delete(unresolved, url)
	}
	docRows.Close()
	if err := docRows.Err(); err != nil {
		return err
	}
	if len(unresolved) == 0 {
		return nil
	}

	remaining := make([]string, 0, len(unresolved))
	remainingArgs := make([]interface{}, 0, len(unresolved))
	for u := range unresolved {
		remaining = append(remaining, u)
		remainingArgs = append(remainingArgs, u)
	}
	aliasQuery := `SELECT alias_url, canonical_id FROM document_aliases WHERE alias_url IN (` + bindMarks(len(remaining)) + `)`
	aliasRows, err := tx.QueryContext(ctx, aliasQuery, remainingArgs...)
	if err != nil {
		return fmt.Errorf("resolving link targets via document_aliases: %w", err)
	}
	defer aliasRows.Close()
	for aliasRows.Next() {
		var aliasURL, canonicalID string
		if err := aliasRows.Scan(&aliasURL, &canonicalID); err != nil {
			return fmt.Errorf("scanning resolved alias target: %w", err)
		}
		resolved[aliasURL] = canonicalID
	}
	return aliasRows.Err()
}

// ResolvePendingLinks re-resolves a bounded batch (pendingLinkResolveBatchSize)
// of links whose to_id is still ” -- their target wasn't
// crawled/indexed yet when insertLinksBatch first tried them, but may be
// resolvable now that more of the corpus has been crawled since. Called by
// RunPageRankJob right before every LinkGraph recompute (best-effort --
// see its own call site). Returns how many rows were newly resolved.
// pendingLink is one links row still awaiting resolution (to_id == ”).
type pendingLink struct{ fromID, toURL string }

// fetchPendingLinks reads up to pendingLinkResolveBatchSize unresolved
// links rows, extracted out of ResolvePendingLinks to keep its own
// cognitive complexity down.
func (r *Repository) fetchPendingLinks(ctx context.Context, tx *boundTx) ([]pendingLink, error) {
	selectSQL := `SELECT from_id, to_url FROM links WHERE to_id = ? LIMIT ?`
	rows, err := tx.QueryContext(ctx, selectSQL, "", pendingLinkResolveBatchSize)
	if err != nil {
		return nil, fmt.Errorf("selecting pending links: %w", err)
	}
	defer rows.Close()
	var pending []pendingLink
	for rows.Next() {
		var p pendingLink
		if err := rows.Scan(&p.fromID, &p.toURL); err != nil {
			return nil, fmt.Errorf("scanning pending link row: %w", err)
		}
		pending = append(pending, p)
	}
	return pending, rows.Err()
}

// applyResolvedLinks writes resolved's to_id onto every pending row it
// covers, skipping a toURL still unresolvable (left as ” for a later
// call) -- extracted out of ResolvePendingLinks alongside fetchPendingLinks.
func (r *Repository) applyResolvedLinks(ctx context.Context, tx *boundTx, pending []pendingLink, resolved map[string]string) (int, error) {
	updateSQL := `UPDATE links SET to_id = ? WHERE from_id = ? AND to_url = ?`
	updated := 0
	for _, p := range pending {
		toID, ok := resolved[p.toURL]
		if !ok {
			continue
		}
		if _, err := tx.ExecContext(ctx, updateSQL, toID, p.fromID, p.toURL); err != nil {
			return updated, fmt.Errorf("updating resolved link (%s -> %s): %w", p.fromID, p.toURL, err)
		}
		updated++
	}
	return updated, nil
}

func (r *Repository) ResolvePendingLinks(ctx context.Context) (int, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("starting transaction: %w", err)
	}
	defer tx.Rollback()

	if err := r.setPostgresResolutionWorkMem(ctx, tx); err != nil {
		return 0, err
	}

	pending, err := r.fetchPendingLinks(ctx, tx)
	if err != nil {
		return 0, err
	}
	if len(pending) == 0 {
		return 0, tx.Commit()
	}

	distinctURLs := make([]string, 0, len(pending))
	seen := make(map[string]bool, len(pending))
	for _, p := range pending {
		if !seen[p.toURL] {
			seen[p.toURL] = true
			distinctURLs = append(distinctURLs, p.toURL)
		}
	}
	resolved, err := r.resolveLinkTargets(ctx, tx, distinctURLs)
	if err != nil {
		return 0, err
	}

	updated, err := r.applyResolvedLinks(ctx, tx, pending, resolved)
	if err != nil {
		return updated, err
	}
	return updated, tx.Commit()
}

func (r *Repository) PostingsForTerm(ctx context.Context, term string, limit int) ([]domain.PostingStats, error) {
	totalDocs, avgDocLen, err := r.CorpusStats(ctx)
	if err != nil {
		return nil, err
	}

	var docFreq int
	dfQuery := `SELECT COUNT(*) FROM postings WHERE term = ?`
	if err := r.db.QueryRowContext(ctx, dfQuery, term).Scan(&docFreq); err != nil {
		return nil, fmt.Errorf("querying doc freq: %w", err)
	}
	if docFreq == 0 {
		return nil, nil
	}

	query := `SELECT p.doc_id, p.term_freq, d.doc_length
	               FROM postings p JOIN documents d ON d.id = p.doc_id
	               WHERE p.term = ? ORDER BY p.term_freq DESC LIMIT ?`
	rows, err := r.db.QueryContext(ctx, query, term, limit)
	if err != nil {
		return nil, fmt.Errorf("querying postings: %w", err)
	}
	defer rows.Close()

	var out []domain.PostingStats
	for rows.Next() {
		var s domain.PostingStats
		if err := rows.Scan(&s.DocID, &s.TermFreq, &s.DocLength); err != nil {
			return nil, fmt.Errorf("scanning row: %w", err)
		}
		s.DocFreq = docFreq
		s.TotalDocs = totalDocs
		s.AvgDocLen = avgDocLen
		out = append(out, s)
	}
	return out, rows.Err()
}

// PostingsForTerms batch-fetches postings for all of terms in one "WHERE
// term IN (...)" join, instead of one join + COUNT(*) per term. Each
// term's DocFreq is just the row count returned for it (one row per
// (term, doc_id) pair). TotalDocs/AvgDocLen are left zero -- the caller
// fetches those once per request, not once per term.
func (r *Repository) PostingsForTerms(ctx context.Context, terms []string) (map[string][]domain.PostingStats, error) {
	if len(terms) == 0 {
		return map[string][]domain.PostingStats{}, nil
	}
	args := make([]interface{}, len(terms))
	for i, t := range terms {
		args[i] = t
	}
	query := `SELECT p.term, p.doc_id, p.term_freq, d.doc_length
	          FROM postings p JOIN documents d ON d.id = p.doc_id
	          WHERE p.term IN (` + bindMarks(len(terms)) + `)`
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("querying postings: %w", err)
	}
	defer rows.Close()

	out := make(map[string][]domain.PostingStats, len(terms))
	for rows.Next() {
		var term string
		var s domain.PostingStats
		if err := rows.Scan(&term, &s.DocID, &s.TermFreq, &s.DocLength); err != nil {
			return nil, fmt.Errorf("scanning row: %w", err)
		}
		out[term] = append(out[term], s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for term, postings := range out {
		docFreq := len(postings)
		for i := range postings {
			postings[i].DocFreq = docFreq
		}
		out[term] = postings
	}
	return out, nil
}

func (r *Repository) CorpusStats(ctx context.Context) (int, float64, error) {
	var totalDocs int
	var avgLen sql.NullFloat64
	err := r.db.QueryRowContext(ctx, `SELECT COUNT(*), AVG(doc_length) FROM documents`).Scan(&totalDocs, &avgLen)
	if err != nil {
		return 0, 0, fmt.Errorf("querying corpus stats: %w", err)
	}
	if totalDocs == 0 || !avgLen.Valid {
		return totalDocs, 1, nil
	}
	return totalDocs, avgLen.Float64, nil
}

// PageRankDistribution reports the min, max and average documents.pagerank
// value across the whole corpus, for the admin PageRank debug page. All
// three are 0 for an empty corpus (MIN/MAX/AVG over zero rows are all
// NULL, which the COALESCE turns into 0).
func (r *Repository) PageRankDistribution(ctx context.Context) (minRank, maxRank, avg float64, err error) {
	query := `SELECT COALESCE(MIN(pagerank), 0), COALESCE(MAX(pagerank), 0), COALESCE(AVG(pagerank), 0) FROM documents`
	if err := r.db.QueryRowContext(ctx, query).Scan(&minRank, &maxRank, &avg); err != nil {
		return 0, 0, 0, fmt.Errorf("querying pagerank distribution: %w", err)
	}
	return minRank, maxRank, avg, nil
}

// diagnosticsTables lists every table the schema creates (see each
// dialect's CreateSchemaSQL), in the order the admin database diagnostics
// page shows them.
var diagnosticsTables = []string{
	"documents", "postings", "document_versions", "document_embeddings", "links",
	"app_settings", "scheduled_crawls", "embedding_http_endpoints", "chat_models", "chat_vision_settings", "chat_audio_settings", "gpu_mode_settings", "crawl_jobs", "crawl_job_pages", "sessions",
}

// TableRowCounts reports how many rows each of diagnosticsTables currently
// holds, for the admin database diagnostics page. Table names are a fixed
// internal list, never user input, so building each query by concatenation
// (rather than a bound parameter, which SQL doesn't allow for identifiers)
// carries no injection risk.
func (r *Repository) TableRowCounts(ctx context.Context) (map[string]int64, error) {
	counts := make(map[string]int64, len(diagnosticsTables))
	for _, table := range diagnosticsTables {
		var n int64
		if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&n); err != nil {
			return nil, fmt.Errorf("counting %s: %w", table, err)
		}
		counts[table] = n
	}
	return counts, nil
}

// vocabularySortColumn whitelists sortBy against the only sortable
// columns -- sortBy reaches here from an HTTP query parameter, so it's
// never interpolated into the ORDER BY clause directly.
func vocabularySortColumn(sortBy string) string {
	switch sortBy {
	case "term":
		return "term"
	case "total_freq":
		return "total_freq"
	default:
		return "doc_freq"
	}
}

// VocabularyStats reports the total distinct term count (vocabSize) plus
// a limit/offset page of terms ordered by sortBy/sortDir (ties broken by
// term ascending). When search is non-empty, both the page and
// matchedCount (pre-limit/offset total) are restricted to matching terms;
// matchedCount equals vocabSize otherwise.
func (r *Repository) VocabularyStats(ctx context.Context, limit, offset int, search, sortBy, sortDir string) (int, int, []domain.TermStat, error) {
	var vocabSize int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT term) FROM postings`).Scan(&vocabSize); err != nil {
		return 0, 0, nil, fmt.Errorf("querying vocabulary size: %w", err)
	}

	orderCol := vocabularySortColumn(sortBy)
	dir := "DESC"
	if sortDir == "asc" {
		dir = "ASC"
	}

	matched := vocabSize
	var query string
	var args []interface{}
	if search == "" {
		query = fmt.Sprintf(`SELECT term, COUNT(*) AS doc_freq, SUM(term_freq) AS total_freq
		               FROM postings GROUP BY term ORDER BY %s %s, term ASC LIMIT ? OFFSET ?`, orderCol, dir)
		args = []interface{}{limit, offset}
	} else {
		like := "%" + search + "%"
		if err := r.db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT term) FROM postings WHERE term LIKE ?`, like).Scan(&matched); err != nil {
			return 0, 0, nil, fmt.Errorf("counting matching terms: %w", err)
		}
		query = fmt.Sprintf(`SELECT term, COUNT(*) AS doc_freq, SUM(term_freq) AS total_freq
		               FROM postings WHERE term LIKE ? GROUP BY term ORDER BY %s %s, term ASC LIMIT ? OFFSET ?`, orderCol, dir)
		args = []interface{}{like, limit, offset}
	}
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, 0, nil, fmt.Errorf("querying terms: %w", err)
	}
	defer rows.Close()

	var out []domain.TermStat
	for rows.Next() {
		var s domain.TermStat
		if err := rows.Scan(&s.Term, &s.DocFreq, &s.TotalFreq); err != nil {
			return 0, 0, nil, fmt.Errorf("scanning row: %w", err)
		}
		out = append(out, s)
	}
	return vocabSize, matched, out, rows.Err()
}

// AllTerms returns every distinct term in the postings table with its
// doc/total frequency -- the same shape as VocabularyStats' topN listing,
// but unbounded, since domain.VocabularyCache/domain.NearestTerm need the
// whole vocabulary to check a mistyped query term against, not just the
// most frequent terms.
func (r *Repository) AllTerms(ctx context.Context) ([]domain.TermStat, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT term, COUNT(*) AS doc_freq, SUM(term_freq) AS total_freq
	               FROM postings GROUP BY term`)
	if err != nil {
		return nil, fmt.Errorf("querying all terms: %w", err)
	}
	defer rows.Close()

	var out []domain.TermStat
	for rows.Next() {
		var s domain.TermStat
		if err := rows.Scan(&s.Term, &s.DocFreq, &s.TotalFreq); err != nil {
			return nil, fmt.Errorf("scanning row: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// scanEmbeddingRows reads (id, embedding-blob, norm_embedding, pagerank)
// rows into a map, shared by EmbeddingsForDocs and SampleEmbeddings. norm
// and pagerank are read straight off their own precomputed columns rather
// than recomputed here from the deserialized vector.
func scanEmbeddingRows(rows *sql.Rows) (map[string]domain.EmbeddedVector, error) {
	out := make(map[string]domain.EmbeddedVector)
	for rows.Next() {
		var id string
		var embBlob []byte
		var norm, pagerank float64
		if err := rows.Scan(&id, &embBlob, &norm, &pagerank); err != nil {
			return nil, fmt.Errorf("scanning row: %w", err)
		}
		vec, err := DecodeEmbedding(embBlob)
		if err != nil {
			return nil, fmt.Errorf("deserializing embedding (%s): %w", id, err)
		}
		out[id] = domain.EmbeddedVector{Vector: vec, Norm: norm, PageRank: pagerank}
	}
	return out, rows.Err()
}

// EmbeddingsForDocs batch-fetches provider's embeddings for exactly the
// given doc IDs (a single "WHERE provider = ? AND doc_id IN (...)" query
// against document_embeddings, joined to documents for pagerank), so a
// search only ever deserializes embeddings for documents it actually
// needs -- never the whole corpus.
func (r *Repository) EmbeddingsForDocs(ctx context.Context, ids []string, provider string) (map[string]domain.EmbeddedVector, error) {
	if len(ids) == 0 {
		return map[string]domain.EmbeddedVector{}, nil
	}
	args := make([]interface{}, 0, len(ids)+1)
	args = append(args, provider)
	for _, id := range ids {
		args = append(args, id)
	}
	query := `SELECT de.doc_id, de.embedding, de.norm_embedding, d.pagerank
	          FROM document_embeddings de JOIN documents d ON d.id = de.doc_id
	          WHERE de.provider = ?` + ` AND de.doc_id IN (` + bindMarks(len(ids)) + `)`
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("querying embeddings for docs: %w", err)
	}
	defer rows.Close()
	return scanEmbeddingRows(rows)
}

// SampleEmbeddings returns up to limit of provider's embeddings from
// across the corpus (SQL-bounded via LIMIT, so the query cost never scales
// with corpus size), used to fill out a search's semantic candidate pool
// beyond its BM25 hits. A non-positive limit returns an empty map without
// touching the database.
func (r *Repository) SampleEmbeddings(ctx context.Context, limit int, provider string) (map[string]domain.EmbeddedVector, error) {
	if limit <= 0 {
		return map[string]domain.EmbeddedVector{}, nil
	}
	query := `SELECT de.doc_id, de.embedding, de.norm_embedding, d.pagerank
	               FROM document_embeddings de JOIN documents d ON d.id = de.doc_id
	               WHERE de.provider = ? ORDER BY de.doc_id LIMIT ?`
	rows, err := r.db.QueryContext(ctx, query, provider, limit)
	if err != nil {
		return nil, fmt.Errorf("sampling embeddings: %w", err)
	}
	defer rows.Close()
	return scanEmbeddingRows(rows)
}

// DocumentsByIDs batch-fetches documents for the given IDs in one query
// instead of one round trip per candidate. An ID with no matching row is
// simply absent from the result, not an error -- a concurrently-deleted
// candidate is silently dropped rather than failing the whole search.
func (r *Repository) DocumentsByIDs(ctx context.Context, ids []string) (map[string]domain.Document, error) {
	if len(ids) == 0 {
		return map[string]domain.Document{}, nil
	}
	args := make([]interface{}, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	query := `SELECT id, url, title, text, crawled_at FROM documents WHERE id IN (` + bindMarks(len(ids)) + `)`
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("querying documents: %w", err)
	}
	defer rows.Close()

	out := make(map[string]domain.Document, len(ids))
	for rows.Next() {
		var doc domain.Document
		var crawledAt string
		if err := rows.Scan(&doc.ID, &doc.URL, &doc.Title, &doc.Text, &crawledAt); err != nil {
			return nil, fmt.Errorf("scanning row: %w", err)
		}
		doc.CrawledAt = parseCrawledAt(crawledAt)
		out[doc.ID] = doc
	}
	return out, rows.Err()
}

// DocumentsByIDsSortedByCrawledAt is DocumentsByIDs but returns a slice in
// descending crawled_at order (ties by id), pushed into SQL and served by
// idx_documents_crawled_at so hybrid search's recency-sort path never
// needs an in-app sort.Slice.
func (r *Repository) DocumentsByIDsSortedByCrawledAt(ctx context.Context, ids []string) ([]domain.Document, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	args := make([]interface{}, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	query := `SELECT id, url, title, text, crawled_at FROM documents WHERE id IN (` + bindMarks(len(ids)) +
		`) ORDER BY crawled_at DESC, id ASC`
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("querying documents sorted by crawled_at: %w", err)
	}
	defer rows.Close()

	out := make([]domain.Document, 0, len(ids))
	for rows.Next() {
		var doc domain.Document
		var crawledAt string
		if err := rows.Scan(&doc.ID, &doc.URL, &doc.Title, &doc.Text, &crawledAt); err != nil {
			return nil, fmt.Errorf("scanning row: %w", err)
		}
		doc.CrawledAt = parseCrawledAt(crawledAt)
		out = append(out, doc)
	}
	return out, rows.Err()
}

// maxDocumentIDsByHost caps how many IDs a single site: filter can force
// into the search candidate set -- a safety valve against an unbounded
// fetch for a pathologically large single-domain crawl, well above the
// default semantic candidate pool size since a site: query is scoped by
// the user's own intent, not a general relevance sample.
const maxDocumentIDsByHost = 5000

// hostMatchConditions builds "column = ? OR column LIKE ?" clauses (one
// per host, ORed) for exact-or-subdomain matching, mirroring domain.
// ParsedQuery.SiteAllowed's rule. column is always a fixed identifier
// chosen by the caller, never user input.
func hostMatchConditions(column string, hosts []string) (conditions []string, args []interface{}) {
	conditions = make([]string, 0, len(hosts))
	args = make([]interface{}, 0, len(hosts)*2)
	for _, h := range hosts {
		conditions = append(conditions, "("+column+" = ? OR "+column+" LIKE ?)")
		args = append(args, h, "%."+h)
	}
	return conditions, args
}

// DocumentIDsByHost returns IDs of documents whose host exactly matches
// or is a subdomain of one of hosts (via idx_documents_host), plus,
// unioned in, the canonical_id of any document_alias whose host matches
// -- so a merged-away or www-folded document is still findable by site:.
func (r *Repository) DocumentIDsByHost(ctx context.Context, hosts []string) ([]string, error) {
	if len(hosts) == 0 {
		return nil, nil
	}
	conditions, args := hostMatchConditions("host", hosts)
	query := `SELECT id FROM documents WHERE ` + strings.Join(conditions, " OR ") +
		` LIMIT ?`
	args = append(args, maxDocumentIDsByHost)

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("querying document ids by host: %w", err)
	}
	seen := make(map[string]bool)
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scanning row: %w", err)
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	aliasConditions, aliasArgs := hostMatchConditions("host", hosts)
	aliasQuery := `SELECT DISTINCT canonical_id FROM document_aliases WHERE ` + strings.Join(aliasConditions, " OR ") +
		` LIMIT ?`
	aliasArgs = append(aliasArgs, maxDocumentIDsByHost)
	aliasRows, err := r.db.QueryContext(ctx, aliasQuery, aliasArgs...)
	if err != nil {
		return nil, fmt.Errorf("querying document ids by alias host: %w", err)
	}
	defer aliasRows.Close()
	for aliasRows.Next() {
		var id string
		if err := aliasRows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scanning alias row: %w", err)
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids, aliasRows.Err()
}

// ResolveAliasHosts returns the actual documents.host of every canonical
// document reachable through a document_aliases row whose own host matches
// one of hosts (exact or subdomain, same rule as hostMatchConditions) -- see
// ports.SQLRepository.ResolveAliasHosts.
func (r *Repository) ResolveAliasHosts(ctx context.Context, hosts []string) ([]string, error) {
	if len(hosts) == 0 {
		return nil, nil
	}
	conditions, args := hostMatchConditions("da.host", hosts)
	query := `SELECT DISTINCT d.host FROM document_aliases da ` +
		`JOIN documents d ON d.id = da.canonical_id WHERE ` + strings.Join(conditions, " OR ") +
		` LIMIT ?`
	args = append(args, maxDocumentIDsByHost)

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("resolving alias hosts: %w", err)
	}
	defer rows.Close()
	var hostsOut []string
	for rows.Next() {
		var host string
		if err := rows.Scan(&host); err != nil {
			return nil, fmt.Errorf("scanning row: %w", err)
		}
		hostsOut = append(hostsOut, host)
	}
	return hostsOut, rows.Err()
}

// AllDocumentIDs lists every document ID, ordered by id for stable
// pagination -- used by RunEmbeddingRecomputeJob to walk the corpus in
// bounded batches via DocumentsByIDs rather than loading all text at once.
func (r *Repository) AllDocumentIDs(ctx context.Context) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id FROM documents ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("querying all document ids: %w", err)
	}
	defer rows.Close()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scanning row: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// DocumentIDsAfter lists every document ID sorting after afterID in the
// same ORDER BY id AllDocumentIDs uses -- lets RunEmbeddingRecomputeJob
// resume an interrupted run from its last checkpoint rather than walking
// the whole corpus again.
func (r *Repository) DocumentIDsAfter(ctx context.Context, afterID string) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id FROM documents WHERE id > ? ORDER BY id`, afterID)
	if err != nil {
		return nil, fmt.Errorf("querying document ids after %q: %w", afterID, err)
	}
	defer rows.Close()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scanning row: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// UpdateEmbedding overwrites one document's embedding+norm_embedding per
// provider, without touching text/postings/links/versions/pagerank/host --
// used after a model change recomputes vectors from stored text (see
// RunEmbeddingRecomputeJob). Also refreshes each provider's pgvector column.
func (r *Repository) UpdateEmbedding(ctx context.Context, id string, embeddings map[string][]float32) error {
	// NOT wrapped in a shared transaction (unlike SaveDocument's call to
	// this helper): each provider's document_embeddings write must commit
	// independently of a subsequent, possibly-failing ANN-column write --
	// see TestEnableANN_RecreatesColumnWhenDimensionsChange. A document
	// deleted between listing and reaching this call is a harmless no-op:
	// document_embeddings' FK rejects the upsert, swallowed here below.
	if err := r.saveDocumentEmbeddings(ctx, r.db, id, embeddings); err != nil {
		if isForeignKeyViolationError(err) {
			return nil
		}
		return err
	}
	return nil
}

// DeleteDocument removes a document and every referencing row (postings,
// archived versions, outbound links) explicitly -- the schema's ON DELETE
// CASCADE is only a backstop, since SQLite's FK enforcement is off by
// default per-connection and a pooled connection may never have enabled it.
func (r *Repository) DeleteDocument(ctx context.Context, docID string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("starting transaction: %w", err)
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `DELETE FROM documents WHERE id = ?`, docID)
	if err != nil {
		return fmt.Errorf("deleting document (%s): %w", docID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("checking delete result (%s): %w", docID, err)
	}
	if n == 0 {
		return ports.ErrDocumentNotFound
	}

	for _, table := range []string{"postings", "document_versions", "document_embeddings"} {
		stmt := `DELETE FROM ` + table + ` WHERE doc_id = ?`
		if _, err := tx.ExecContext(ctx, stmt, docID); err != nil {
			return fmt.Errorf("deleting %s for %s: %w", table, docID, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM links WHERE from_id = ?`, docID); err != nil {
		return fmt.Errorf("deleting links for %s: %w", docID, err)
	}

	return tx.Commit()
}

// RecordDocumentAlias upserts one document_aliases row -- see
// ports.SQLRepository's own doc comment for why canonicalID is never
// required to already name an existing documents row.
func (r *Repository) RecordDocumentAlias(ctx context.Context, aliasURL, canonicalID, reason string) error {
	now := time.Now().UTC().Format(crawledAtLayout)
	if _, err := r.db.ExecContext(ctx, r.dialect.UpsertDocumentAliasSQL(), aliasURL, canonicalID, reason, now, hostOf(aliasURL)); err != nil {
		return fmt.Errorf("recording document alias: %w", err)
	}
	return nil
}

// AllDocumentFingerprints lists every document's identity/fingerprint
// fields in one query -- see ports.ContentDedupRepository's own doc
// comment for why this doesn't fetch full domain.Document rows.
func (r *Repository) AllDocumentFingerprints(ctx context.Context) ([]domain.DocumentFingerprint, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, url, host, content_hash, simhash, crawled_at FROM documents`)
	if err != nil {
		return nil, fmt.Errorf("querying document fingerprints: %w", err)
	}
	defer rows.Close()

	var out []domain.DocumentFingerprint
	for rows.Next() {
		var f domain.DocumentFingerprint
		var crawledAt string
		if err := rows.Scan(&f.ID, &f.URL, &f.Host, &f.ContentHash, &f.SimHash, &crawledAt); err != nil {
			return nil, fmt.Errorf("scanning row: %w", err)
		}
		f.CrawledAt = parseCrawledAt(crawledAt)
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// MergeDocuments folds each loserIDs document into canonicalID in one
// transaction: repoints its existing aliases to canonicalID (path
// compression), records a fresh alias for its URL, then deletes it and
// every referencing child row (like DeleteDocument -- CASCADE isn't
// reliable here). loserIDs naming canonicalID, or already gone, are skipped.
// mergeOneLoserDocument folds one loser document into canonicalID: records
// its alias, repoints any aliases that already pointed at it, and deletes
// its own rows everywhere -- extracted out of MergeDocuments to keep that
// loop's own cognitive complexity down. A no-op (no error) when loserID
// was already merged/removed by a concurrent run.
func (r *Repository) mergeOneLoserDocument(ctx context.Context, tx *boundTx, canonicalID, loserID, reason, now string) error {
	var loserURL string
	switch err := tx.QueryRowContext(ctx, `SELECT url FROM documents WHERE id = ?`, loserID).Scan(&loserURL); {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return fmt.Errorf("looking up loser document %s: %w", loserID, err)
	}

	repointSQL := `UPDATE document_aliases SET canonical_id = ? WHERE canonical_id = ?`
	if _, err := tx.ExecContext(ctx, repointSQL, canonicalID, loserID); err != nil {
		return fmt.Errorf("repointing existing aliases of %s: %w", loserID, err)
	}
	if _, err := tx.ExecContext(ctx, r.dialect.UpsertDocumentAliasSQL(), loserURL, canonicalID, reason, now, hostOf(loserURL)); err != nil {
		return fmt.Errorf("recording alias for %s: %w", loserID, err)
	}
	for _, table := range []string{"postings", "document_versions", "document_embeddings"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE doc_id = ?`, loserID); err != nil {
			return fmt.Errorf("deleting %s for %s: %w", table, loserID, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM links WHERE from_id = ?`, loserID); err != nil {
		return fmt.Errorf("deleting links for %s: %w", loserID, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM documents WHERE id = ?`, loserID); err != nil {
		return fmt.Errorf("deleting document %s: %w", loserID, err)
	}
	return nil
}

func (r *Repository) MergeDocuments(ctx context.Context, canonicalID string, loserIDs []string, reason string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("starting transaction: %w", err)
	}
	defer tx.Rollback()

	now := time.Now().UTC().Format(crawledAtLayout)
	for _, loserID := range loserIDs {
		if loserID == canonicalID {
			continue
		}
		if err := r.mergeOneLoserDocument(ctx, tx, canonicalID, loserID, reason, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// TryAcquireContentDedupLock claims content_dedup_lock's single sentinel
// row via a conditional UPDATE (the same WHERE-current-value pattern
// RunScheduledCrawlNow uses for scheduled_crawls.in_progress) -- atomic
// across processes, unlike a check-then-act read-then-write, which is
// exactly what let two independent RunContentDedupJob calls interleave in
// production (see ports.ContentDedupRepository's doc comment).
func (r *Repository) TryAcquireContentDedupLock(ctx context.Context) (bool, error) {
	updateSQL := `UPDATE content_dedup_lock SET in_progress = ? WHERE id = 1 AND in_progress = ?`
	res, err := r.db.ExecContext(ctx, updateSQL, true, false)
	if err != nil {
		return false, fmt.Errorf("acquiring content dedup lock: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("checking content dedup lock acquisition: %w", err)
	}
	return n > 0, nil
}

// ReleaseContentDedupLock clears content_dedup_lock's sentinel row
// unconditionally -- always safe to call (including from a defer after a
// failed acquire), since setting an already-false flag to false again is a
// no-op.
func (r *Repository) ReleaseContentDedupLock(ctx context.Context) error {
	updateSQL := `UPDATE content_dedup_lock SET in_progress = ? WHERE id = 1`
	if _, err := r.db.ExecContext(ctx, updateSQL, false); err != nil {
		return fmt.Errorf("releasing content dedup lock: %w", err)
	}
	return nil
}

// TryAcquirePageRankLock claims pagerank_lock's single sentinel row via the
// same conditional-UPDATE pattern as TryAcquireContentDedupLock -- atomic
// across processes, guarding the identical hazard shape (a read-then-
// batch-write over the same corpus) for PageRank's cmd/crawl scheduler and
// admin-server's "recompute now" button. See ports.PageRankRepository's
// doc comment.
func (r *Repository) TryAcquirePageRankLock(ctx context.Context) (bool, error) {
	updateSQL := `UPDATE pagerank_lock SET in_progress = ? WHERE id = 1 AND in_progress = ?`
	res, err := r.db.ExecContext(ctx, updateSQL, true, false)
	if err != nil {
		return false, fmt.Errorf("acquiring pagerank lock: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("checking pagerank lock acquisition: %w", err)
	}
	return n > 0, nil
}

// ReleasePageRankLock clears pagerank_lock's sentinel row unconditionally
// -- always safe to call (including from a defer after a failed acquire),
// since setting an already-false flag to false again is a no-op.
func (r *Repository) ReleasePageRankLock(ctx context.Context) error {
	updateSQL := `UPDATE pagerank_lock SET in_progress = ? WHERE id = 1`
	if _, err := r.db.ExecContext(ctx, updateSQL, false); err != nil {
		return fmt.Errorf("releasing pagerank lock: %w", err)
	}
	return nil
}

// ListDocumentAliasGroups pages through every canonical document with at
// least one alias. Grouping happens in Go (fetch ordered pairs, group
// consecutive rows) rather than a dialect-specific GROUP_CONCAT/STRING_AGG,
// not worth the portability cost for an admin diagnostics page. A
// canonical_id with no matching documents row reports an empty
// CanonicalURL rather than being excluded -- deliberately: a forward-
// declared rel=canonical alias (see RecordDocumentAlias) legitimately
// names a canonical that hasn't been crawled yet, and is indistinguishable
// from that state alone from a canonical a content-dedup race left
// dangling (see TryAcquireContentDedupLock's doc comment) -- the latter is
// prevented going forward by that lock, not by hiding rows here.
// pagedAliasGroupCanonicalIDs lists one page of distinct canonical_ids from
// document_aliases, extracted out of ListDocumentAliasGroups.
func (r *Repository) pagedAliasGroupCanonicalIDs(ctx context.Context, limit, offset int) ([]string, error) {
	idsSQL := `SELECT DISTINCT canonical_id FROM document_aliases ORDER BY canonical_id LIMIT ? OFFSET ?`
	rows, err := r.db.QueryContext(ctx, idsSQL, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("listing alias group canonical ids: %w", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scanning canonical id: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// aliasesByCanonical groups every alias row for canonicalIDs by its
// canonical_id, extracted out of ListDocumentAliasGroups.
func (r *Repository) aliasesByCanonical(ctx context.Context, canonicalIDs []string, args []interface{}) (map[string][]domain.DocumentAlias, error) {
	aliasSQL := `SELECT canonical_id, alias_url, reason FROM document_aliases WHERE canonical_id IN (` +
		bindMarks(len(canonicalIDs)) + `) ORDER BY canonical_id, alias_url`
	rows, err := r.db.QueryContext(ctx, aliasSQL, args...)
	if err != nil {
		return nil, fmt.Errorf("listing aliases for groups: %w", err)
	}
	defer rows.Close()
	byCanonical := make(map[string][]domain.DocumentAlias, len(canonicalIDs))
	for rows.Next() {
		var canonicalID, aliasURL, reason string
		if err := rows.Scan(&canonicalID, &aliasURL, &reason); err != nil {
			return nil, fmt.Errorf("scanning alias row: %w", err)
		}
		byCanonical[canonicalID] = append(byCanonical[canonicalID], domain.DocumentAlias{URL: aliasURL, Reason: reason})
	}
	return byCanonical, rows.Err()
}

// canonicalDocumentURLs looks up documents.url for each of canonicalIDs,
// extracted out of ListDocumentAliasGroups.
func (r *Repository) canonicalDocumentURLs(ctx context.Context, canonicalIDs []string, args []interface{}) (map[string]string, error) {
	urlSQL := `SELECT id, url FROM documents WHERE id IN (` + bindMarks(len(canonicalIDs)) + `)`
	rows, err := r.db.QueryContext(ctx, urlSQL, args...)
	if err != nil {
		return nil, fmt.Errorf("looking up canonical document URLs: %w", err)
	}
	defer rows.Close()
	urls := make(map[string]string, len(canonicalIDs))
	for rows.Next() {
		var id, url string
		if err := rows.Scan(&id, &url); err != nil {
			return nil, fmt.Errorf("scanning canonical document row: %w", err)
		}
		urls[id] = url
	}
	return urls, rows.Err()
}

func (r *Repository) ListDocumentAliasGroups(ctx context.Context, limit, offset int) ([]domain.DocumentAliasGroup, int, error) {
	var total int
	countSQL := `SELECT COUNT(DISTINCT canonical_id) FROM document_aliases`
	if err := r.db.QueryRowContext(ctx, countSQL).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("counting alias groups: %w", err)
	}
	if total == 0 {
		return nil, 0, nil
	}

	canonicalIDs, err := r.pagedAliasGroupCanonicalIDs(ctx, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	if len(canonicalIDs) == 0 {
		return nil, total, nil
	}

	args := make([]interface{}, len(canonicalIDs))
	for i, id := range canonicalIDs {
		args[i] = id
	}
	byCanonical, err := r.aliasesByCanonical(ctx, canonicalIDs, args)
	if err != nil {
		return nil, 0, err
	}
	canonicalURLs, err := r.canonicalDocumentURLs(ctx, canonicalIDs, args)
	if err != nil {
		return nil, 0, err
	}

	groups := make([]domain.DocumentAliasGroup, len(canonicalIDs))
	for i, id := range canonicalIDs {
		groups[i] = domain.DocumentAliasGroup{
			CanonicalID:  id,
			CanonicalURL: canonicalURLs[id],
			Aliases:      byCanonical[id],
		}
	}
	return groups, total, nil
}

// contentTables/settingsTables list every table ClearContent/ClearSettings
// deletes from, child tables before the parent they reference -- deletes
// are issued per-table (not a CASCADE) for the same cross-dialect-fragility
// reason DeleteDocument/MergeDocuments already avoid it (SQLite's foreign
// key enforcement isn't reliably on, and MySQL's TRUNCATE doesn't cascade
// at all). Table names are a fixed internal list, never user input, so
// building each statement by concatenation carries no injection risk, the
// same reasoning TableRowCounts already relies on.
var (
	// crawl_jobs rows are deliberately NOT here: a crawl job is history (and,
	// while queued/running, live state the crawl server owns), not indexed
	// content. Its crawl_job_pages log is cleared, because it is the
	// per-page record of what was fetched into content that is now gone.
	contentTables = []string{
		"postings", "document_versions", "document_embeddings", "links",
		"documents", "document_aliases", "crawl_job_pages",
	}
	// contentDerivedSettingKeys are runtime-status rows in app_settings that
	// describe the content ClearContent just deleted: last-run stats and
	// resume checkpoints (embedding_recompute_status carries a LastDocID
	// that would make a later resume skip documents re-added after a clear).
	// Configuration keys (tuning, operational, overrides, ...) stay.
	contentDerivedSettingKeys = []string{
		ports.SettingsKeyPageRankStatus, ports.SettingsKeyEmbeddingRecomputeStatus,
		ports.SettingsKeyContentDedupStatus, ports.SettingsKeySearchReindexStatus,
		ports.SettingsKeySearchReindexCancel,
	}
	settingsTables = []string{"app_settings", "chat_vision_settings", "chat_audio_settings", "gpu_mode_settings", "embedding_http_endpoints", "scheduled_crawls"}
)

func deleteAllRows(ctx context.Context, tx *boundTx, tables []string) error {
	for _, table := range tables {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table); err != nil {
			return fmt.Errorf("clearing %s: %w", table, err)
		}
	}
	return nil
}

// ClearContent permanently deletes every crawled document and everything
// derived from it (postings, links, versions, embeddings, aliases, the
// per-page crawl logs, finished document-upload jobs) and the runtime-status
// rows that describe that content. Crawl jobs, queued/running upload jobs,
// schedules and every configuration row are left untouched -- see
// ports.AdminRepository's own doc comment.
func (r *Repository) ClearContent(ctx context.Context) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("starting transaction: %w", err)
	}
	defer tx.Rollback()
	if err := deleteAllRows(ctx, tx, contentTables); err != nil {
		return err
	}
	// Uploaded-document jobs keep the uploaded bytes and a doc_id pointing at
	// the now-deleted document: drop the finished ones, keep queued/running.
	if _, err := tx.ExecContext(ctx, `DELETE FROM document_jobs WHERE status IN (?, ?)`,
		string(domain.DocumentJobDone), string(domain.DocumentJobFailed)); err != nil {
		return fmt.Errorf("clearing finished document jobs: %w", err)
	}
	args := make([]any, len(contentDerivedSettingKeys))
	for i, k := range contentDerivedSettingKeys {
		args[i] = k
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM app_settings WHERE setting_key IN (?, ?, ?, ?, ?)`, args...); err != nil {
		return fmt.Errorf("clearing content status settings: %w", err)
	}
	return tx.Commit()
}

// ClearSettings permanently deletes every row of every settings table --
// see ports.AdminRepository's own doc comment for why this deliberately
// doesn't try to reset any process's own live in-memory settings.
func (r *Repository) ClearSettings(ctx context.Context) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("starting transaction: %w", err)
	}
	defer tx.Rollback()
	if err := deleteAllRows(ctx, tx, settingsTables); err != nil {
		return err
	}
	return tx.Commit()
}

// ListDocuments lists indexed pages, most recent ID first, optionally
// narrowed to a single host (backs the per-domain admin subpage).
// maxHostsIndexedBatch bounds how many hosts a single FollowIndexedDomains
// lookup batches per query -- a crawl could otherwise discover unbounded
// distinct off-scope hosts across its own pages' links.
const maxHostsIndexedBatch = 500

// HostsIndexed reports, for each of hosts, whether any document is already
// indexed for it (exact host match or a subdomain of it -- host = ? OR
// host LIKE '%.'+?, the same rule as DocumentIDsByHost), served by
// idx_documents_host. A host absent from the result was not found indexed.
func (r *Repository) HostsIndexed(ctx context.Context, hosts []string) (map[string]bool, error) {
	result := make(map[string]bool, len(hosts))
	if len(hosts) == 0 {
		return result, nil
	}
	if len(hosts) > maxHostsIndexedBatch {
		hosts = hosts[:maxHostsIndexedBatch]
	}
	conditions, args := hostMatchConditions("host", hosts)
	query := `SELECT DISTINCT host FROM documents WHERE ` + strings.Join(conditions, " OR ")
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("querying hosts indexed: %w", err)
	}
	defer rows.Close()

	var matched []string
	for rows.Next() {
		var host string
		if err := rows.Scan(&host); err != nil {
			return nil, fmt.Errorf("scanning host: %w", err)
		}
		matched = append(matched, host)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, h := range hosts {
		for _, m := range matched {
			if m == h || strings.HasSuffix(m, "."+h) {
				result[h] = true
				break
			}
		}
	}
	return result, nil
}

// maxExistingDocumentIDsBatch bounds how many IDs one ExistingDocumentIDs
// query binds, below every supported dialect's bind-parameter limit.
const maxExistingDocumentIDsBatch = 500

// ExistingDocumentIDs reports which of ids are indexed documents, by an
// exact match on the primary key, in batches of maxExistingDocumentIDsBatch.
// An ID absent from the result is not indexed. Unlike DocumentIDsByHost
// there is no row cap: the answer is exact however large a site is.
func (r *Repository) ExistingDocumentIDs(ctx context.Context, ids []string) (map[string]bool, error) {
	result := make(map[string]bool, len(ids))
	for start := 0; start < len(ids); start += maxExistingDocumentIDsBatch {
		end := start + maxExistingDocumentIDsBatch
		if end > len(ids) {
			end = len(ids)
		}
		batch := ids[start:end]
		args := make([]interface{}, len(batch))
		for i, id := range batch {
			args[i] = id
		}
		rows, err := r.db.QueryContext(ctx, `SELECT id FROM documents WHERE id IN (`+bindMarks(len(batch))+`)`, args...)
		if err != nil {
			return nil, fmt.Errorf("querying existing document ids: %w", err)
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, fmt.Errorf("scanning existing document id: %w", err)
			}
			result[id] = true
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

// ExistingDocumentPaths reports which of pathKeys already have an indexed
// document sharing that path_key (same host+path, any query string) --
// same batching/shape as ExistingDocumentIDs just above, over path_key
// instead of id. A pathKey absent from the result has no indexed document
// under that path at all, the strongest "truly new" signal PrioritizeUnindexed
// has; one present but whose exact URL isn't in ExistingDocumentIDs' result
// means only the query string is new.
func (r *Repository) ExistingDocumentPaths(ctx context.Context, pathKeys []string) (map[string]bool, error) {
	result := make(map[string]bool, len(pathKeys))
	for start := 0; start < len(pathKeys); start += maxExistingDocumentIDsBatch {
		end := start + maxExistingDocumentIDsBatch
		if end > len(pathKeys) {
			end = len(pathKeys)
		}
		batch := pathKeys[start:end]
		args := make([]interface{}, len(batch))
		for i, key := range batch {
			args[i] = key
		}
		rows, err := r.db.QueryContext(ctx, `SELECT DISTINCT path_key FROM documents WHERE path_key IN (`+bindMarks(len(batch))+`)`, args...)
		if err != nil {
			return nil, fmt.Errorf("querying existing document paths: %w", err)
		}
		for rows.Next() {
			var key string
			if err := rows.Scan(&key); err != nil {
				rows.Close()
				return nil, fmt.Errorf("scanning existing document path: %w", err)
			}
			result[key] = true
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

func (r *Repository) ListDocuments(ctx context.Context, limit int, host string) ([]domain.IndexedDocument, error) {
	var query string
	var args []interface{}
	if host != "" {
		query = `SELECT id, url, host, title, doc_length, version, crawled_at, pagerank
		               FROM documents WHERE host = ? ORDER BY id LIMIT ?`
		args = []interface{}{host, limit}
	} else {
		query = `SELECT id, url, host, title, doc_length, version, crawled_at, pagerank
		               FROM documents ORDER BY id LIMIT ?`
		args = []interface{}{limit}
	}
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("querying documents: %w", err)
	}
	defer rows.Close()

	var out []domain.IndexedDocument
	for rows.Next() {
		var d domain.IndexedDocument
		var crawledAt string
		if err := rows.Scan(&d.ID, &d.URL, &d.Host, &d.Title, &d.DocLength, &d.Version, &crawledAt, &d.PageRank); err != nil {
			return nil, fmt.Errorf("scanning row: %w", err)
		}
		d.CrawledAt = parseCrawledAt(crawledAt)
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := r.attachLinkStats(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// attachLinkStats fills in InternalLinks, ExternalLinks and Backlinks for
// each document (mutated in place) using two batched queries -- one for
// this page's own outbound links classified against its own host, one for
// how many other indexed pages link to each of these URLs -- rather than
// one query per document.
func (r *Repository) attachLinkStats(ctx context.Context, docs []domain.IndexedDocument) error {
	if len(docs) == 0 {
		return nil
	}
	ids := make([]interface{}, len(docs))
	urls := make([]interface{}, len(docs))
	byID := make(map[string]*domain.IndexedDocument, len(docs))
	byURL := make(map[string]*domain.IndexedDocument, len(docs))
	for i := range docs {
		ids[i] = docs[i].ID
		urls[i] = docs[i].URL
		byID[docs[i].ID] = &docs[i]
		byURL[docs[i].URL] = &docs[i]
	}

	outQuery := `SELECT l.from_id,
	                          SUM(CASE WHEN l.to_host = d.host THEN 1 ELSE 0 END),
	                          SUM(CASE WHEN l.to_host != d.host THEN 1 ELSE 0 END)
	                          FROM links l JOIN documents d ON d.id = l.from_id
	                          WHERE l.from_id IN (` + bindMarks(len(ids)) + `)
	                          GROUP BY l.from_id`
	outRows, err := r.db.QueryContext(ctx, outQuery, ids...)
	if err != nil {
		return fmt.Errorf("querying outbound link counts: %w", err)
	}
	for outRows.Next() {
		var fromID string
		var internal, external int
		if err := outRows.Scan(&fromID, &internal, &external); err != nil {
			outRows.Close()
			return fmt.Errorf("scanning outbound link counts: %w", err)
		}
		if d, ok := byID[fromID]; ok {
			d.InternalLinks, d.ExternalLinks = internal, external
		}
	}
	outRows.Close()
	if err := outRows.Err(); err != nil {
		return err
	}

	backlinkQuery := `SELECT to_url, COUNT(DISTINCT from_id)
	                               FROM links WHERE to_url IN (` + bindMarks(len(urls)) + `) GROUP BY to_url`
	backlinkRows, err := r.db.QueryContext(ctx, backlinkQuery, urls...)
	if err != nil {
		return fmt.Errorf("querying backlink counts: %w", err)
	}
	defer backlinkRows.Close()
	for backlinkRows.Next() {
		var toURL string
		var count int
		if err := backlinkRows.Scan(&toURL, &count); err != nil {
			return fmt.Errorf("scanning backlink counts: %w", err)
		}
		if d, ok := byURL[toURL]; ok {
			d.Backlinks = count
		}
	}
	return backlinkRows.Err()
}

// LinkGraph loads the crawled link graph as a document-ID adjacency map in
// one query. to_id is resolved once -- at insert time by insertLinksBatch,
// or later by a ResolvePendingLinks catch-up pass for a link whose target
// wasn't crawled yet -- so this is now a plain indexed scan of
// links(to_id), not the documents/document_aliases join this used to run
// fresh on every call: that join re-resolved every one of 20.4M link rows
// against documents (itself an unindexed Seq Scan, until idx_documents_url)
// on every PageRank recompute, measured at a mean 26.4s and a 90.9s worst
// case against se.mo-sys.de's production Postgres. A link whose target
// still hasn't resolved (to_id == ”) is simply omitted, same as before.
// Self-loops are defensively filtered even though SaveDocument already
// skips them, since two distinct source URLs could resolve to one ID.
func (r *Repository) LinkGraph(ctx context.Context) (map[string][]string, error) {
	query := `SELECT from_id, to_id FROM links WHERE to_id != ?`
	rows, err := r.db.QueryContext(ctx, query, "")
	if err != nil {
		return nil, fmt.Errorf("querying link graph: %w", err)
	}
	defer rows.Close()

	graph := make(map[string][]string)
	for rows.Next() {
		var from, to string
		if err := rows.Scan(&from, &to); err != nil {
			return nil, fmt.Errorf("scanning link graph row: %w", err)
		}
		if from == to {
			continue
		}
		graph[from] = append(graph[from], to)
	}
	return graph, rows.Err()
}

// pageRankUpdateBatchSize bounds documents per UPDATE in UpdatePageRanks:
// each contributes 3 placeholders, so 200 stays well under any driver's
// per-statement parameter limit.
const pageRankUpdateBatchSize = 200

// UpdatePageRanks batch-writes every scores entry to documents.pagerank
// in one CASE-WHEN UPDATE per pageRankUpdateBatchSize documents, within a
// single transaction, rather than one UPDATE per document -- this can
// touch the entire corpus on every RunPageRankJob run. An ID not present
// in scores is left untouched.
func (r *Repository) UpdatePageRanks(ctx context.Context, scores map[string]float64) error {
	if len(scores) == 0 {
		return nil
	}
	ids := make([]string, 0, len(scores))
	for id := range scores {
		ids = append(ids, id)
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("starting transaction: %w", err)
	}
	defer tx.Rollback()

	for start := 0; start < len(ids); start += pageRankUpdateBatchSize {
		end := start + pageRankUpdateBatchSize
		if end > len(ids) {
			end = len(ids)
		}
		if err := r.updatePageRankBatch(ctx, tx, ids[start:end], scores); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// updatePageRankBatch runs one UPDATE documents SET pagerank = CASE id
// WHEN ... THEN ... END WHERE id IN (...) statement for the given ids.
func (r *Repository) updatePageRankBatch(ctx context.Context, tx *boundTx, ids []string, scores map[string]float64) error {
	// thenCast: Postgres infers a CASE expression's result type from its
	// THEN branches, and with every WHEN/THEN pair sent as an untyped
	// extended-protocol parameter, it resolves the whole CASE to text
	// rather than double precision, then refuses to assign that text
	// result to the double-precision pagerank column ("column "pagerank"
	// is of type double precision but expression is of type text"). An
	// explicit cast on each THEN parameter settles the type unambiguously.
	// SQLite (dynamically typed) and MySQL (which infers numeric literals
	// fine here) need no such cast.
	thenExpr := "?"
	if r.dialect.Name() == "postgres" {
		thenExpr = "CAST(? AS DOUBLE PRECISION)"
	}

	var stmt strings.Builder
	stmt.WriteString("UPDATE documents SET pagerank = CASE id ")
	args := make([]interface{}, 0, len(ids)*3)
	for _, id := range ids {
		stmt.WriteString("WHEN ? THEN " + thenExpr + " ")
		args = append(args, id, scores[id])
	}
	stmt.WriteString("END WHERE id IN (" + bindMarks(len(ids)) + ")")
	for _, id := range ids {
		args = append(args, id)
	}
	if _, err := tx.ExecContext(ctx, stmt.String(), args...); err != nil {
		return fmt.Errorf("batch-updating pagerank: %w", err)
	}
	return nil
}

// SearchDomains finds distinct crawled domains whose hostname contains q,
// most-documents-first, capped at limit (or every domain if q is empty).
// The admin Documents page then matches q as a regex client-side against
// this batch, since a substring LIKE can't express what a regex can.
func (r *Repository) SearchDomains(ctx context.Context, q string, limit int) ([]domain.DomainSummary, error) {
	query := `SELECT host, COUNT(*) AS cnt FROM documents
	               WHERE host LIKE ? GROUP BY host ORDER BY cnt DESC, host ASC LIMIT ?`
	rows, err := r.db.QueryContext(ctx, query, "%"+q+"%", limit)
	if err != nil {
		return nil, fmt.Errorf("searching domains: %w", err)
	}
	defer rows.Close()

	var out []domain.DomainSummary
	for rows.Next() {
		var s domain.DomainSummary
		if err := rows.Scan(&s.Host, &s.DocCount); err != nil {
			return nil, fmt.Errorf("scanning row: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// DocumentVersions lists a document's superseded prior versions, most
// recent first (the current content lives in ListDocuments/DocumentsByIDs,
// not here).
func (r *Repository) DocumentVersions(ctx context.Context, docID string) ([]domain.DocumentVersion, error) {
	query := `SELECT version, title, doc_length, crawled_at FROM document_versions
	               WHERE doc_id = ? ORDER BY version DESC`
	rows, err := r.db.QueryContext(ctx, query, docID)
	if err != nil {
		return nil, fmt.Errorf("querying document versions: %w", err)
	}
	defer rows.Close()

	var out []domain.DocumentVersion
	for rows.Next() {
		var v domain.DocumentVersion
		var crawledAt string
		if err := rows.Scan(&v.Version, &v.Title, &v.DocLength, &crawledAt); err != nil {
			return nil, fmt.Errorf("scanning row: %w", err)
		}
		v.CrawledAt = parseCrawledAt(crawledAt)
		out = append(out, v)
	}
	return out, rows.Err()
}

// DocumentsOverview aggregates the corpus for the admin Documents page's
// summary charts: which domains hold the most pages, and how recently
// each page's content was last (re-)confirmed by a crawl.
// topDomainSummaries runs DocumentsOverview's top-domains query, extracted
// to keep that function's own cognitive complexity down.
func (r *Repository) topDomainSummaries(ctx context.Context, topDomains int) ([]domain.DomainSummary, error) {
	topQuery := `SELECT host, COUNT(*) AS cnt FROM documents
	                   GROUP BY host ORDER BY cnt DESC, host ASC LIMIT ?`
	rows, err := r.db.QueryContext(ctx, topQuery, topDomains)
	if err != nil {
		return nil, fmt.Errorf("querying top domains: %w", err)
	}
	defer rows.Close()
	var out []domain.DomainSummary
	for rows.Next() {
		var s domain.DomainSummary
		if err := rows.Scan(&s.Host, &s.DocCount); err != nil {
			return nil, fmt.Errorf("scanning row: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// documentAgeBuckets counts documents crawled in each of the fixed
// last-24h/7d/30d/older windows, extracted out of DocumentsOverview.
func (r *Repository) documentAgeBuckets(ctx context.Context) ([]domain.AgeBucket, error) {
	now := time.Now().UTC()
	last24h := now.Add(-24 * time.Hour).Format(crawledAtLayout)
	last7d := now.Add(-7 * 24 * time.Hour).Format(crawledAtLayout)
	last30d := now.Add(-30 * 24 * time.Hour).Format(crawledAtLayout)

	buckets := []struct {
		label        string
		since, until string
	}{
		{"last 24h", last24h, ""},
		{"last 7d", last7d, last24h},
		{"last 30d", last30d, last7d},
		{"older", "", last30d},
	}
	var out []domain.AgeBucket
	for _, b := range buckets {
		count, err := r.countDocumentsCrawled(ctx, b.since, b.until)
		if err != nil {
			return nil, err
		}
		out = append(out, domain.AgeBucket{Label: b.label, Count: count})
	}
	return out, nil
}

// documentVersionCounts runs DocumentsOverview's per-version-number count
// query, extracted to keep that function's own cognitive complexity down.
func (r *Repository) documentVersionCounts(ctx context.Context) ([]domain.VersionCount, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT version, COUNT(*) AS cnt FROM documents GROUP BY version ORDER BY version ASC`)
	if err != nil {
		return nil, fmt.Errorf("querying version counts: %w", err)
	}
	defer rows.Close()
	var out []domain.VersionCount
	for rows.Next() {
		var v domain.VersionCount
		if err := rows.Scan(&v.Version, &v.Count); err != nil {
			return nil, fmt.Errorf("scanning version count row: %w", err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// documentStoredVersionCounts counts, per document, 1 (the current row)
// plus however many archived rows it still has in document_versions, then
// groups documents by that total -- how many versions are actually
// retained right now, capped by MaxDocumentVersions, as opposed to
// documentVersionCounts above (a document's version NUMBER, uncapped,
// counting every change it's ever had regardless of what's since been
// pruned). Extracted out of DocumentsOverview.
func (r *Repository) documentStoredVersionCounts(ctx context.Context) ([]domain.StoredVersionsCount, error) {
	storedQuery := `SELECT stored_versions, COUNT(*) AS doc_count FROM (
	                   SELECT d.id, 1 + COALESCE(dv.cnt, 0) AS stored_versions
	                   FROM documents d
	                   LEFT JOIN (SELECT doc_id, COUNT(*) AS cnt FROM document_versions GROUP BY doc_id) dv
	                     ON dv.doc_id = d.id
	                 ) counted
	                 GROUP BY stored_versions ORDER BY stored_versions ASC`
	rows, err := r.db.QueryContext(ctx, storedQuery)
	if err != nil {
		return nil, fmt.Errorf("querying stored version counts: %w", err)
	}
	defer rows.Close()
	var out []domain.StoredVersionsCount
	for rows.Next() {
		var s domain.StoredVersionsCount
		if err := rows.Scan(&s.StoredVersions, &s.DocCount); err != nil {
			return nil, fmt.Errorf("scanning stored version count row: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (r *Repository) DocumentsOverview(ctx context.Context, topDomains int) (domain.DocumentsOverview, error) {
	var overview domain.DocumentsOverview

	var err error
	if overview.TopDomains, err = r.topDomainSummaries(ctx, topDomains); err != nil {
		return overview, err
	}
	if overview.AgeBuckets, err = r.documentAgeBuckets(ctx); err != nil {
		return overview, err
	}
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT host) FROM documents`).Scan(&overview.TotalDomains); err != nil {
		return overview, fmt.Errorf("counting distinct domains: %w", err)
	}
	if overview.VersionCounts, err = r.documentVersionCounts(ctx); err != nil {
		return overview, err
	}
	if overview.StoredVersionCounts, err = r.documentStoredVersionCounts(ctx); err != nil {
		return overview, err
	}

	return overview, nil
}

// countDocumentsCrawled counts documents whose crawled_at falls in
// [since, until) -- empty means unbounded on that side. crawled_at is
// RFC3339Nano UTC text, which sorts lexicographically = chronologically,
// so plain string comparison works across all three dialects.
func (r *Repository) countDocumentsCrawled(ctx context.Context, since, until string) (int, error) {
	var query string
	var args []interface{}
	switch {
	case since != "" && until != "":
		query = `SELECT COUNT(*) FROM documents WHERE crawled_at >= ? AND crawled_at < ?`
		args = []interface{}{since, until}
	case since != "":
		query = `SELECT COUNT(*) FROM documents WHERE crawled_at >= ?`
		args = []interface{}{since}
	default:
		query = `SELECT COUNT(*) FROM documents WHERE crawled_at < ?`
		args = []interface{}{until}
	}
	var n int
	if err := r.db.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("counting documents by age: %w", err)
	}
	return n, nil
}

// SaveSetting upserts key's value (an admin-configured settings JSON blob),
// stamping updated_at so callers could reason about staleness if they ever
// need to -- nothing currently reads that column back.
func (r *Repository) SaveSetting(ctx context.Context, key, value string) error {
	now := time.Now().UTC().Format(crawledAtLayout)
	if _, err := r.db.ExecContext(ctx, r.dialect.UpsertSettingSQL(), key, value, now); err != nil {
		return fmt.Errorf("saving setting (%s): %w", key, err)
	}
	return nil
}

// GetSetting loads key's stored value. found is false (with a nil error)
// when no row exists yet -- a fresh database, or a key nothing has ever
// saved to -- so callers fall back to their hardcoded default rather than
// treating that as a failure.
func (r *Repository) GetSetting(ctx context.Context, key string) (value string, found bool, err error) {
	query := `SELECT value FROM app_settings WHERE setting_key = ?`
	err = r.db.QueryRowContext(ctx, query, key).Scan(&value)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("loading setting (%s): %w", key, err)
	}
	return value, true, nil
}

// scheduledCrawlColumns is the column list (and order) every
// scheduled_crawls SELECT below scans, shared with the INSERT/UPDATE
// statements so all four stay in sync.
const scheduledCrawlColumns = `id, seed_urls, max_pages, respect_robots, user_agent,
	cookie, basic_auth_user, basic_auth_pass,
	link_scope, allowed_domains, blocked_domains, follow_indexed_domains,
	use_sitemap, fetch_timeout_seconds, min_text_length,
	crawl_delay_ms, max_response_kb, prioritize_unindexed, recurring,
	interval_minutes, max_runs, run_count, renderer, enabled, in_progress, run_requested, job_id, last_run_at, next_run_at, created_at`

// marshalScheduledCrawlJSON encodes the three list fields CreateScheduledCrawl
// and UpdateScheduledCrawl both need as JSON columns.
func marshalScheduledCrawlJSON(s domain.ScheduledCrawl) (seedJSON, allowedJSON, blockedJSON []byte, err error) {
	if seedJSON, err = json.Marshal(s.SeedURLs); err != nil {
		return nil, nil, nil, fmt.Errorf("encoding seed urls: %w", err)
	}
	if allowedJSON, err = json.Marshal(s.AllowedDomains); err != nil {
		return nil, nil, nil, fmt.Errorf("encoding allowed domains: %w", err)
	}
	if blockedJSON, err = json.Marshal(s.BlockedDomains); err != nil {
		return nil, nil, nil, fmt.Errorf("encoding blocked domains: %w", err)
	}
	return seedJSON, allowedJSON, blockedJSON, nil
}

// CreateScheduledCrawl inserts a new crawl definition -- the one
// representation of a crawl the admin sets up, whether it recurs or (see
// s.Recurring) just runs once.
func (r *Repository) CreateScheduledCrawl(ctx context.Context, s domain.ScheduledCrawl) error {
	seedJSON, allowedJSON, blockedJSON, err := marshalScheduledCrawlJSON(s)
	if err != nil {
		return err
	}
	insertSQL := `INSERT INTO scheduled_crawls (` + scheduledCrawlColumns + `)
	                    VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	_, err = r.db.ExecContext(ctx, insertSQL,
		s.ID, string(seedJSON), s.MaxPages, s.RespectRobots, s.UserAgent,
		s.Cookie, s.BasicAuthUser, s.BasicAuthPass,
		s.LinkScope, string(allowedJSON), string(blockedJSON), s.FollowIndexedDomains,
		s.UseSitemap, s.FetchTimeoutSeconds, s.MinTextLength,
		s.CrawlDelayMs, s.MaxResponseKB, s.PrioritizeUnindexed, s.Recurring,
		s.IntervalMinutes, s.MaxRuns, s.RunCount, s.Renderer, s.Enabled, s.InProgress, s.RunRequested, s.JobID,
		nullableTimeString(s.LastRunAt), s.NextRunAt.UTC().Format(crawledAtLayout), s.CreatedAt.UTC().Format(crawledAtLayout),
	)
	if err != nil {
		return fmt.Errorf("creating scheduled crawl: %w", err)
	}
	return nil
}

// GetScheduledCrawl returns the single schedule with the given id, or
// ports.ErrScheduledCrawlNotFound if none exists -- backs the admin
// schedule-detail/edit subpage's initial load.
func (r *Repository) GetScheduledCrawl(ctx context.Context, id string) (domain.ScheduledCrawl, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+scheduledCrawlColumns+` FROM scheduled_crawls WHERE id = ?`, id)
	s, err := scanScheduledCrawl(row)
	if err == sql.ErrNoRows {
		return domain.ScheduledCrawl{}, ports.ErrScheduledCrawlNotFound
	}
	if err != nil {
		return domain.ScheduledCrawl{}, fmt.Errorf("querying scheduled crawl (%s): %w", id, err)
	}
	return s, nil
}

// ScheduledCrawlByJobID returns the schedule whose job_id equals jobID, or
// found=false if none does (the job was never a scheduled run, or the
// schedule was already cleared/deleted).
func (r *Repository) ScheduledCrawlByJobID(ctx context.Context, jobID string) (domain.ScheduledCrawl, bool, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+scheduledCrawlColumns+` FROM scheduled_crawls WHERE job_id = ?`, jobID)
	s, err := scanScheduledCrawl(row)
	if err == sql.ErrNoRows {
		return domain.ScheduledCrawl{}, false, nil
	}
	if err != nil {
		return domain.ScheduledCrawl{}, false, fmt.Errorf("querying scheduled crawl by job id (%s): %w", jobID, err)
	}
	return s, true, nil
}

// ListScheduledCrawls lists every schedule, soonest next run first.
func (r *Repository) ListScheduledCrawls(ctx context.Context) ([]domain.ScheduledCrawl, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+scheduledCrawlColumns+` FROM scheduled_crawls ORDER BY next_run_at ASC`)
	if err != nil {
		return nil, fmt.Errorf("querying scheduled crawls: %w", err)
	}
	return collectRows(rows, func(s scanner) (domain.ScheduledCrawl, error) {
		sc, err := scanScheduledCrawl(s)
		if err != nil {
			return domain.ScheduledCrawl{}, fmt.Errorf("scanning scheduled crawl: %w", err)
		}
		return sc, nil
	})
}

// UpdateScheduledCrawl replaces s's editable fields (everything but
// CreatedAt, LastRunAt and RunCount, which only CreateScheduledCrawl and
// MarkScheduledCrawlRun touch) -- MaxRuns itself is editable (an admin can
// raise, lower, or clear the cap), just not how many runs have already
// counted against it.
func (r *Repository) UpdateScheduledCrawl(ctx context.Context, s domain.ScheduledCrawl) error {
	seedJSON, allowedJSON, blockedJSON, err := marshalScheduledCrawlJSON(s)
	if err != nil {
		return err
	}
	updateSQL := `UPDATE scheduled_crawls SET
	                      seed_urls = ?, max_pages = ?, respect_robots = ?, user_agent = ?,
	                      cookie = ?, basic_auth_user = ?, basic_auth_pass = ?,
	                      link_scope = ?, allowed_domains = ?, blocked_domains = ?, follow_indexed_domains = ?,
	                      use_sitemap = ?, fetch_timeout_seconds = ?,
	                      min_text_length = ?, crawl_delay_ms = ?, max_response_kb = ?,
	                      prioritize_unindexed = ?, recurring = ?, interval_minutes = ?, max_runs = ?,
	                      renderer = ?, enabled = ?, next_run_at = ?
	                    WHERE id = ?`
	res, err := r.db.ExecContext(ctx, updateSQL,
		string(seedJSON), s.MaxPages, s.RespectRobots, s.UserAgent,
		s.Cookie, s.BasicAuthUser, s.BasicAuthPass,
		s.LinkScope, string(allowedJSON), string(blockedJSON), s.FollowIndexedDomains,
		s.UseSitemap, s.FetchTimeoutSeconds,
		s.MinTextLength, s.CrawlDelayMs, s.MaxResponseKB,
		s.PrioritizeUnindexed, s.Recurring, s.IntervalMinutes, s.MaxRuns, s.Renderer, s.Enabled,
		s.NextRunAt.UTC().Format(crawledAtLayout), s.ID,
	)
	if err != nil {
		return fmt.Errorf("updating scheduled crawl (%s): %w", s.ID, err)
	}
	return requireRowsAffected(res, s.ID, ports.ErrScheduledCrawlNotFound)
}

func (r *Repository) DeleteScheduledCrawl(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM scheduled_crawls WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("deleting scheduled crawl (%s): %w", id, err)
	}
	return requireRowsAffected(res, id, ports.ErrScheduledCrawlNotFound)
}

// requireRowsAffected turns a zero-rows-affected result into notFound, so
// a caller can tell "nothing to do" apart from "that ID doesn't exist" --
// shared by every resource's Update/Delete (each with its own not-found
// sentinel: ports.ErrScheduledCrawlNotFound, ErrEmbeddingEndpointNotFound,
// ErrMCPServerNotFound, ...).
func requireRowsAffected(res sql.Result, id string, notFound error) error {
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("checking result for %s: %w", id, err)
	}
	if n == 0 {
		return notFound
	}
	return nil
}

// DueScheduledCrawls lists every not-already-in-progress schedule whose
// next_run_at is at or before now, soonest-due first -- in_progress = false
// excludes an entry whose previously-triggered run hasn't finished. Picks up
// a schedule if it's Enabled OR has a pending RunRequested one-off "run now"
// (see RunScheduledCrawlNow), so a disabled schedule can still be run once
// without TriggerDueCrawls needing to re-enable it.
func (r *Repository) DueScheduledCrawls(ctx context.Context, now time.Time) ([]domain.ScheduledCrawl, error) {
	query := `SELECT ` + scheduledCrawlColumns + ` FROM scheduled_crawls
	               WHERE (enabled = ? OR run_requested = ?) AND in_progress = ? AND next_run_at <= ? ORDER BY next_run_at ASC`
	rows, err := r.db.QueryContext(ctx, query, true, true, false, now.UTC().Format(crawledAtLayout))
	if err != nil {
		return nil, fmt.Errorf("querying due scheduled crawls: %w", err)
	}
	return collectRows(rows, func(s scanner) (domain.ScheduledCrawl, error) {
		sc, err := scanScheduledCrawl(s)
		if err != nil {
			return domain.ScheduledCrawl{}, fmt.Errorf("scanning scheduled crawl: %w", err)
		}
		return sc, nil
	})
}

// MarkScheduledCrawlRun records a schedule's trigger or finish --
// TriggerDueCrawls calls this twice per run: once provisionally with
// inProgress=true and jobID set to the run's domain.CrawlJob, again on
// completion with inProgress=false and jobID="". enabled (the admin's
// toggle) and inProgress (what blocks double-triggering) are deliberately
// separate. Always clears RunRequested -- a one-off "run now" request is
// consumed the moment TriggerDueCrawls actually triggers it, whether or not
// the schedule stays (or was already) disabled.
func (r *Repository) MarkScheduledCrawlRun(ctx context.Context, id string, lastRunAt, nextRunAt time.Time, enabled, inProgress bool, runCount int, jobID string) error {
	updateSQL := `UPDATE scheduled_crawls SET last_run_at = ?, next_run_at = ?, enabled = ?, in_progress = ?, run_requested = ?, run_count = ?, job_id = ? WHERE id = ?`
	res, err := r.db.ExecContext(ctx, updateSQL,
		lastRunAt.UTC().Format(crawledAtLayout), nextRunAt.UTC().Format(crawledAtLayout), enabled, inProgress, false, runCount, jobID, id)
	if err != nil {
		return fmt.Errorf("marking scheduled crawl run (%s): %w", id, err)
	}
	return requireRowsAffected(res, id, ports.ErrScheduledCrawlNotFound)
}

// RunScheduledCrawlNow marks a schedule due immediately, discovered on the
// ticker's next tick -- conditional on the schedule not already being
// in_progress (see ports.ScheduledCrawlStore's doc comment for why forcing
// this while a crawl is genuinely still running is unsafe). If the WHERE
// clause matches nothing, a follow-up read distinguishes "doesn't exist"
// from "exists but already running" so the caller gets the right error.
// Deliberately does NOT touch Enabled -- a disabled schedule stays disabled
// after a one-off "run now" (a real reported bug: pressing the button
// silently resumed a schedule the admin had intentionally paused). Sets
// RunRequested instead, so DueScheduledCrawls still picks it up this once.
func (r *Repository) RunScheduledCrawlNow(ctx context.Context, id string, now time.Time) error {
	updateSQL := `UPDATE scheduled_crawls SET next_run_at = ?, run_requested = ? WHERE id = ? AND in_progress = ?`
	res, err := r.db.ExecContext(ctx, updateSQL, now.UTC().Format(crawledAtLayout), true, id, false)
	if err != nil {
		return fmt.Errorf("running scheduled crawl now (%s): %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("checking result for %s: %w", id, err)
	}
	if n > 0 {
		return nil
	}
	existing, getErr := r.GetScheduledCrawl(ctx, id)
	if getErr != nil {
		return getErr
	}
	if existing.InProgress {
		return ports.ErrScheduledCrawlInProgress
	}
	// Matched no rows despite existing and not being in_progress: a benign
	// race against another concurrent write to this same row between the
	// UPDATE and this re-check -- report not-found rather than silently
	// succeeding on a stale read.
	return ports.ErrScheduledCrawlNotFound
}

func (r *Repository) SetScheduledCrawlEnabled(ctx context.Context, id string, enabled bool) error {
	updateSQL := `UPDATE scheduled_crawls SET enabled = ? WHERE id = ?`
	res, err := r.db.ExecContext(ctx, updateSQL, enabled, id)
	if err != nil {
		return fmt.Errorf("setting scheduled crawl %s enabled=%v: %w", id, enabled, err)
	}
	return requireRowsAffected(res, id, ports.ErrScheduledCrawlNotFound)
}

// ResetStaleInProgress clears in_progress for every schedule stuck true
// whose job_id does NOT correspond to a still-queued/running crawl_jobs
// row, run once at crawl-server startup before the ticker's first tick and
// always after RecoverInterruptedCrawls (whose resumed jobs must already
// be reflected in crawl_jobs' status by the time this query runs).
//
// This is deliberately NOT "clear every stuck-true row" -- an earlier
// version of this method did exactly that, on the reasoning that "nothing
// can genuinely be in-progress the instant this process starts, since the
// in-memory closure that would clear it died with whatever process set
// it." That reasoning has a real gap: RecoverInterruptedCrawls, which runs
// moments before this in the same startup sequence, can RESUME a job that
// was queued/running when the process died -- that job (and the schedule
// that triggered it) really is in progress again, right now, in this very
// process. Blindly clearing in_progress for it let the very next scheduler
// tick trigger a SECOND, duplicate crawl of the same site while the
// resumed one was still running (confirmed in production against
// example.com). job_id NOT IN (a still-active crawl_jobs row) correctly
// distinguishes "this schedule's job is genuinely gone" (job_id is ” from
// before this column existed, the job was deleted, or it reached a
// terminal status) from "this schedule's job was just resumed and is
// still actually running." Returns how many rows were reset (0 is the
// healthy case).
func (r *Repository) ResetStaleInProgress(ctx context.Context) (int, error) {
	updateSQL := `UPDATE scheduled_crawls SET in_progress = ?, job_id = ?
	                    WHERE in_progress = ?
	                      AND job_id NOT IN (SELECT id FROM crawl_jobs WHERE status = ? OR status = ?)`
	res, err := r.db.ExecContext(ctx, updateSQL, false, "", true, string(domain.CrawlJobQueued), string(domain.CrawlJobRunning))
	if err != nil {
		return 0, fmt.Errorf("resetting stale in_progress flags: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("counting reset in_progress flags: %w", err)
	}
	return int(n), nil
}

const embeddingEndpointColumns = `id, name, base_url, api_key, model, dimensions, rate_limit_per_second, enabled, chunk_size_tokens, tokenize_url, created_at`

// CreateEmbeddingEndpoint inserts a new admin-configured HTTP embedding
// endpoint (see domain.EmbeddingHTTPEndpoint).
func (r *Repository) CreateEmbeddingEndpoint(ctx context.Context, e domain.EmbeddingHTTPEndpoint) error {
	insertSQL := `INSERT INTO embedding_http_endpoints (` + embeddingEndpointColumns + `)
	                    VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	_, err := r.db.ExecContext(ctx, insertSQL,
		e.ID, e.Name, e.BaseURL, e.APIKey, e.Model, e.Dimensions, e.RateLimitPerSecond, e.Enabled,
		e.ChunkSizeTokens, e.TokenizeURL,
		e.CreatedAt.UTC().Format(crawledAtLayout),
	)
	if err != nil {
		return fmt.Errorf("creating embedding endpoint: %w", err)
	}
	return nil
}

// GetEmbeddingEndpoint returns the single endpoint with the given id, or
// ports.ErrEmbeddingEndpointNotFound if none exists.
func (r *Repository) GetEmbeddingEndpoint(ctx context.Context, id string) (domain.EmbeddingHTTPEndpoint, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+embeddingEndpointColumns+` FROM embedding_http_endpoints WHERE id = ?`, id)
	e, err := scanEmbeddingEndpoint(row)
	if err == sql.ErrNoRows {
		return domain.EmbeddingHTTPEndpoint{}, ports.ErrEmbeddingEndpointNotFound
	}
	if err != nil {
		return domain.EmbeddingHTTPEndpoint{}, fmt.Errorf("querying embedding endpoint (%s): %w", id, err)
	}
	return e, nil
}

// ListEmbeddingEndpoints lists every configured endpoint, oldest first.
func (r *Repository) ListEmbeddingEndpoints(ctx context.Context) ([]domain.EmbeddingHTTPEndpoint, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+embeddingEndpointColumns+` FROM embedding_http_endpoints ORDER BY created_at ASC`)
	if err != nil {
		return nil, fmt.Errorf("querying embedding endpoints: %w", err)
	}
	return collectRows(rows, func(s scanner) (domain.EmbeddingHTTPEndpoint, error) {
		e, err := scanEmbeddingEndpoint(s)
		if err != nil {
			return domain.EmbeddingHTTPEndpoint{}, fmt.Errorf("scanning embedding endpoint: %w", err)
		}
		return e, nil
	})
}

// UpdateEmbeddingEndpoint replaces e's editable fields (everything but
// ID/CreatedAt, which never change after creation).
func (r *Repository) UpdateEmbeddingEndpoint(ctx context.Context, e domain.EmbeddingHTTPEndpoint) error {
	updateSQL := `UPDATE embedding_http_endpoints SET
	                      name = ?, base_url = ?, api_key = ?, model = ?,
	                      dimensions = ?, rate_limit_per_second = ?, enabled = ?,
	                      chunk_size_tokens = ?, tokenize_url = ?
	                    WHERE id = ?`
	res, err := r.db.ExecContext(ctx, updateSQL,
		e.Name, e.BaseURL, e.APIKey, e.Model, e.Dimensions, e.RateLimitPerSecond, e.Enabled,
		e.ChunkSizeTokens, e.TokenizeURL, e.ID,
	)
	if err != nil {
		return fmt.Errorf("updating embedding endpoint (%s): %w", e.ID, err)
	}
	return requireRowsAffected(res, e.ID, ports.ErrEmbeddingEndpointNotFound)
}

// DeleteEmbeddingEndpoint removes an endpoint's config only -- its stored
// document_embeddings rows and ANN column are left in place, unused, the
// same non-destructive convention as disabling a provider.
func (r *Repository) DeleteEmbeddingEndpoint(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM embedding_http_endpoints WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("deleting embedding endpoint (%s): %w", id, err)
	}
	return requireRowsAffected(res, id, ports.ErrEmbeddingEndpointNotFound)
}

func scanEmbeddingEndpoint(row scanner) (domain.EmbeddingHTTPEndpoint, error) {
	var e domain.EmbeddingHTTPEndpoint
	var createdAt string
	if err := row.Scan(&e.ID, &e.Name, &e.BaseURL, &e.APIKey, &e.Model,
		&e.Dimensions, &e.RateLimitPerSecond, &e.Enabled,
		&e.ChunkSizeTokens, &e.TokenizeURL, &createdAt); err != nil {
		return domain.EmbeddingHTTPEndpoint{}, err
	}
	e.CreatedAt = parseCrawledAt(createdAt)
	return e, nil
}

// chatEndpointRowID is the fixed sentinel row id the legacy chat_endpoint
// table's single row always used. Only read by promoteChatEndpointRow now
// (see mergeChatEndpointIntoChatModels) -- GetChatEndpoint/SetChatEndpoint
// and the table itself are gone, merged into chat_models.
const chatEndpointRowID = "default"

// chatEndpointColumns lists the legacy chat_endpoint table's columns in the
// order promoteChatEndpointRow's Scan reads them -- same column set
// GetChatEndpoint/SetChatEndpoint used to read/write, kept only for that
// one-time promotion.
const chatEndpointColumns = "base_url, api_key, model, enabled, rag_enabled, rag_result_count, max_context_tokens, web_search_enabled, web_search_base_url, web_search_result_count, system_prompt, default_agent_id, completion_timeout_seconds, temperature, top_p, top_k, max_output_tokens, thinking_supported, thinking_default, updated_at"

// chatVisionRowID is the fixed sentinel row id chat_vision_settings' single
// row always uses -- same reasoning as chatEndpointRowID: one active
// configuration, so Get/SetChatVisionSettings address one known row.
const chatVisionRowID = "default"

const chatVisionColumns = "similarity_enabled, similarity_provider_id, caption_enabled, caption_base_url, caption_api_key, caption_model, updated_at"

// GetChatVisionSettings returns the single admin-configured chat vision
// settings, or ports.ErrChatVisionSettingsNotConfigured if never saved.
func (r *Repository) GetChatVisionSettings(ctx context.Context) (domain.ChatVisionSettings, error) {
	query := `SELECT ` + chatVisionColumns + ` FROM chat_vision_settings WHERE id = ?`
	row := r.db.QueryRowContext(ctx, query, chatVisionRowID)
	v, err := scanChatVisionSettings(row)
	if err == sql.ErrNoRows {
		return domain.ChatVisionSettings{}, ports.ErrChatVisionSettingsNotConfigured
	}
	if err != nil {
		return domain.ChatVisionSettings{}, fmt.Errorf("querying chat vision settings: %w", err)
	}
	return v, nil
}

// SetChatVisionSettings upserts the single chat_vision_settings sentinel
// row (id = chatVisionRowID) with v's fields, replacing whatever was saved
// before -- there is only ever one row, same convention as every other
// single-row settings store in this file (SetChatAudioSettings,
// SetGPUModeSettings, ...).
func (r *Repository) SetChatVisionSettings(ctx context.Context, v domain.ChatVisionSettings) error {
	_, err := r.db.ExecContext(ctx, r.dialect.UpsertChatVisionSettingsSQL(),
		chatVisionRowID, v.SimilarityEnabled, v.SimilarityProviderID,
		v.CaptionEnabled, v.CaptionBaseURL, v.CaptionAPIKey, v.CaptionModel,
		v.UpdatedAt.UTC().Format(crawledAtLayout),
	)
	if err != nil {
		return fmt.Errorf("setting chat vision settings: %w", err)
	}
	return nil
}

func scanChatVisionSettings(row scanner) (domain.ChatVisionSettings, error) {
	var v domain.ChatVisionSettings
	var updatedAt string
	if err := row.Scan(&v.SimilarityEnabled, &v.SimilarityProviderID, &v.CaptionEnabled,
		&v.CaptionBaseURL, &v.CaptionAPIKey, &v.CaptionModel, &updatedAt); err != nil {
		return domain.ChatVisionSettings{}, err
	}
	v.UpdatedAt = parseCrawledAt(updatedAt)
	return v, nil
}

// chatAudioRowID is the fixed sentinel row id chat_audio_settings' single
// row always uses -- same reasoning as chatVisionRowID.
const chatAudioRowID = "default"

const chatAudioColumns = "transcribe_enabled, transcribe_base_url, transcribe_api_key, transcribe_model, updated_at"

// GetChatAudioSettings returns the single admin-configured chat audio
// settings, or ports.ErrChatAudioSettingsNotConfigured if never saved.
func (r *Repository) GetChatAudioSettings(ctx context.Context) (domain.ChatAudioSettings, error) {
	query := `SELECT ` + chatAudioColumns + ` FROM chat_audio_settings WHERE id = ?`
	row := r.db.QueryRowContext(ctx, query, chatAudioRowID)
	v, err := scanChatAudioSettings(row)
	if err == sql.ErrNoRows {
		return domain.ChatAudioSettings{}, ports.ErrChatAudioSettingsNotConfigured
	}
	if err != nil {
		return domain.ChatAudioSettings{}, fmt.Errorf("querying chat audio settings: %w", err)
	}
	return v, nil
}

// SetChatAudioSettings upserts the single chat_audio_settings sentinel row
// (id = chatAudioRowID) with v's fields, replacing whatever was saved
// before -- there is only ever one row.
func (r *Repository) SetChatAudioSettings(ctx context.Context, v domain.ChatAudioSettings) error {
	_, err := r.db.ExecContext(ctx, r.dialect.UpsertChatAudioSettingsSQL(),
		chatAudioRowID, v.TranscribeEnabled, v.TranscribeBaseURL, v.TranscribeAPIKey, v.TranscribeModel,
		v.UpdatedAt.UTC().Format(crawledAtLayout),
	)
	if err != nil {
		return fmt.Errorf("setting chat audio settings: %w", err)
	}
	return nil
}

func scanChatAudioSettings(row scanner) (domain.ChatAudioSettings, error) {
	var v domain.ChatAudioSettings
	var updatedAt string
	if err := row.Scan(&v.TranscribeEnabled, &v.TranscribeBaseURL, &v.TranscribeAPIKey, &v.TranscribeModel, &updatedAt); err != nil {
		return domain.ChatAudioSettings{}, err
	}
	v.UpdatedAt = parseCrawledAt(updatedAt)
	return v, nil
}

// gpuModeRowID is the fixed sentinel row id gpu_mode_settings' single row
// always uses -- same reasoning as chatVisionRowID: one active
// configuration, so Get/SetGPUModeSettings address one known row.
const gpuModeRowID = "default"

const gpuModeColumns = "enabled, control_base_url, control_api_key, switch_timeout_seconds, updated_at"

// GetGPUModeSettings returns the single admin-configured GPU mode
// settings, or ports.ErrGPUModeSettingsNotConfigured if never saved.
func (r *Repository) GetGPUModeSettings(ctx context.Context) (domain.GPUModeSettings, error) {
	query := `SELECT ` + gpuModeColumns + ` FROM gpu_mode_settings WHERE id = ?`
	row := r.db.QueryRowContext(ctx, query, gpuModeRowID)
	v, err := scanGPUModeSettings(row)
	if err == sql.ErrNoRows {
		return domain.GPUModeSettings{}, ports.ErrGPUModeSettingsNotConfigured
	}
	if err != nil {
		return domain.GPUModeSettings{}, fmt.Errorf("querying gpu mode settings: %w", err)
	}
	return v, nil
}

// SetGPUModeSettings upserts the single gpu_mode_settings sentinel row
// (id = gpuModeRowID) with v's fields, replacing whatever was saved before
// -- there is only ever one row, same convention as SetChatVisionSettings.
func (r *Repository) SetGPUModeSettings(ctx context.Context, v domain.GPUModeSettings) error {
	_, err := r.db.ExecContext(ctx, r.dialect.UpsertGPUModeSettingsSQL(),
		gpuModeRowID, v.Enabled, v.ControlBaseURL, v.ControlAPIKey,
		v.SwitchTimeoutSeconds,
		v.UpdatedAt.UTC().Format(crawledAtLayout),
	)
	if err != nil {
		return fmt.Errorf("setting gpu mode settings: %w", err)
	}
	return nil
}

func scanGPUModeSettings(row scanner) (domain.GPUModeSettings, error) {
	var v domain.GPUModeSettings
	var updatedAt string
	if err := row.Scan(&v.Enabled, &v.ControlBaseURL, &v.ControlAPIKey,
		&v.SwitchTimeoutSeconds, &updatedAt); err != nil {
		return domain.GPUModeSettings{}, err
	}
	v.UpdatedAt = parseCrawledAt(updatedAt)
	return v, nil
}

const mcpServerColumns = "id, name, transport, command, args, base_url, api_key, enabled, prompt, require_approval, kind"

// ListMCPServers lists every configured server, ordered by name for a
// stable, human-friendly admin table order (mirrors the old chat_hooks
// table's own convention -- no created_at column to order by insertion).
func (r *Repository) ListMCPServers(ctx context.Context) ([]domain.MCPServer, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+mcpServerColumns+` FROM mcp_servers ORDER BY name ASC`)
	if err != nil {
		return nil, fmt.Errorf("querying mcp servers: %w", err)
	}
	return collectRows(rows, func(s scanner) (domain.MCPServer, error) {
		m, err := scanMCPServer(s)
		if err != nil {
			return domain.MCPServer{}, fmt.Errorf("scanning mcp server: %w", err)
		}
		return m, nil
	})
}

// CreateMCPServer inserts a new admin-configured MCP server (see
// domain.MCPServer).
func (r *Repository) CreateMCPServer(ctx context.Context, s domain.MCPServer) error {
	args, err := json.Marshal(s.Args)
	if err != nil {
		return fmt.Errorf("encoding args: %w", err)
	}
	insertSQL := `INSERT INTO mcp_servers (` + mcpServerColumns + `) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	if _, err := r.db.ExecContext(ctx, insertSQL, s.ID, s.Name, s.Transport, s.Command, string(args), s.BaseURL, s.APIKey, s.Enabled, s.Prompt, s.RequireApproval, s.EffectiveKind()); err != nil {
		return fmt.Errorf("creating mcp server: %w", err)
	}
	return nil
}

// UpdateMCPServer replaces s's editable fields (everything but ID, which
// never changes after creation), returning ports.ErrMCPServerNotFound if no
// server with s.ID exists.
func (r *Repository) UpdateMCPServer(ctx context.Context, s domain.MCPServer) error {
	args, err := json.Marshal(s.Args)
	if err != nil {
		return fmt.Errorf("encoding args: %w", err)
	}
	updateSQL := `UPDATE mcp_servers SET name = ?, transport = ?, command = ?, args = ?, base_url = ?, api_key = ?, enabled = ?, prompt = ?, require_approval = ?, kind = ? WHERE id = ?`
	res, err := r.db.ExecContext(ctx, updateSQL, s.Name, s.Transport, s.Command, string(args), s.BaseURL, s.APIKey, s.Enabled, s.Prompt, s.RequireApproval, s.EffectiveKind(), s.ID)
	if err != nil {
		return fmt.Errorf("updating mcp server (%s): %w", s.ID, err)
	}
	return requireRowsAffected(res, s.ID, ports.ErrMCPServerNotFound)
}

// DeleteMCPServer removes a server's config, returning
// ports.ErrMCPServerNotFound if no server with id exists.
func (r *Repository) DeleteMCPServer(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM mcp_servers WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("deleting mcp server (%s): %w", id, err)
	}
	return requireRowsAffected(res, id, ports.ErrMCPServerNotFound)
}

func scanMCPServer(row scanner) (domain.MCPServer, error) {
	var s domain.MCPServer
	var args string
	if err := row.Scan(&s.ID, &s.Name, &s.Transport, &s.Command, &args, &s.BaseURL, &s.APIKey, &s.Enabled, &s.Prompt, &s.RequireApproval, &s.Kind); err != nil {
		return domain.MCPServer{}, err
	}
	if err := json.Unmarshal([]byte(args), &s.Args); err != nil {
		return domain.MCPServer{}, fmt.Errorf("decoding args: %w", err)
	}
	return s, nil
}

// GetMCPServerByID looks up one admin-configured server by ID alone -- see
// ports.MCPServerStore.GetMCPServerByID's own doc comment for why (the
// mcp-relay HTTP endpoints have no admin session to scope by).
func (r *Repository) GetMCPServerByID(ctx context.Context, id string) (domain.MCPServer, error) {
	query := `SELECT ` + mcpServerColumns + ` FROM mcp_servers WHERE id = ?`
	s, err := scanMCPServer(r.db.QueryRowContext(ctx, query, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.MCPServer{}, ports.ErrMCPServerNotFound
		}
		return domain.MCPServer{}, fmt.Errorf("querying mcp server (%s): %w", id, err)
	}
	return s, nil
}

const userMCPServerColumns = "id, name, transport, command, args, base_url, api_key, enabled, prompt, require_approval, kind"

// scanUserMCPServer is scanMCPServer's self-service sibling -- the scanned
// column set is now identical between mcp_servers and user_mcp_servers
// (userMCPServerColumns is kept as its own constant since the two tables'
// full column lists still differ, e.g. user_id), so scanning itself is
// just an alias rather than a duplicate function body.
var scanUserMCPServer = scanMCPServer

// ListUserMCPServers lists userID's own configured servers, ordered by name
// -- same convention as ListMCPServers.
func (r *Repository) ListUserMCPServers(ctx context.Context, userID string) ([]domain.MCPServer, error) {
	query := `SELECT ` + userMCPServerColumns + ` FROM user_mcp_servers WHERE user_id = ? ORDER BY name ASC`
	rows, err := r.db.QueryContext(ctx, query, userID)
	if err != nil {
		return nil, fmt.Errorf("querying user mcp servers: %w", err)
	}
	return collectRows(rows, func(s scanner) (domain.MCPServer, error) {
		m, err := scanUserMCPServer(s)
		if err != nil {
			return domain.MCPServer{}, fmt.Errorf("scanning user mcp server: %w", err)
		}
		return m, nil
	})
}

// CreateUserMCPServer inserts a new self-service server owned by userID.
func (r *Repository) CreateUserMCPServer(ctx context.Context, userID string, s domain.MCPServer) error {
	args, err := json.Marshal(s.Args)
	if err != nil {
		return fmt.Errorf("encoding args: %w", err)
	}
	insertSQL := `INSERT INTO user_mcp_servers (user_id, ` + userMCPServerColumns + `) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	if _, err := r.db.ExecContext(ctx, insertSQL, userID, s.ID, s.Name, s.Transport, s.Command, string(args), s.BaseURL, s.APIKey, s.Enabled, s.Prompt, s.RequireApproval, s.EffectiveKind()); err != nil {
		return fmt.Errorf("creating user mcp server: %w", err)
	}
	return nil
}

// UpdateUserMCPServer replaces s's editable fields for the server (userID,
// s.ID), returning ports.ErrUserMCPServerNotFound if no such row exists --
// scoping every write by user_id, not just id, is what keeps one user from
// ever editing another's row even if they somehow guessed its ID. kind is
// intentionally included here even though restapi never lets a client
// change it post-creation (see handleAccountUpdateMCPServer) -- s.Kind is
// always the existing row's own value by the time it reaches here.
func (r *Repository) UpdateUserMCPServer(ctx context.Context, userID string, s domain.MCPServer) error {
	args, err := json.Marshal(s.Args)
	if err != nil {
		return fmt.Errorf("encoding args: %w", err)
	}
	updateSQL := `UPDATE user_mcp_servers SET name = ?, transport = ?, command = ?, args = ?, base_url = ?, api_key = ?, enabled = ?, prompt = ?, require_approval = ?, kind = ? WHERE user_id = ? AND id = ?`
	res, err := r.db.ExecContext(ctx, updateSQL, s.Name, s.Transport, s.Command, string(args), s.BaseURL, s.APIKey, s.Enabled, s.Prompt, s.RequireApproval, s.EffectiveKind(), userID, s.ID)
	if err != nil {
		return fmt.Errorf("updating user mcp server (%s): %w", s.ID, err)
	}
	return requireRowsAffected(res, s.ID, ports.ErrUserMCPServerNotFound)
}

// DeleteUserMCPServer removes the server (userID, id), returning
// ports.ErrUserMCPServerNotFound if no such row exists.
func (r *Repository) DeleteUserMCPServer(ctx context.Context, userID, id string) error {
	deleteSQL := `DELETE FROM user_mcp_servers WHERE user_id = ? AND id = ?`
	res, err := r.db.ExecContext(ctx, deleteSQL, userID, id)
	if err != nil {
		return fmt.Errorf("deleting user mcp server (%s): %w", id, err)
	}
	return requireRowsAffected(res, id, ports.ErrUserMCPServerNotFound)
}

// GetUserMCPServerByID looks up a self-service server by ID alone, across
// every owner -- see ports.UserMCPServerStore.GetUserMCPServerByID's own
// doc comment for why (the mcp-relay HTTP endpoints have no userID to
// scope by).
func (r *Repository) GetUserMCPServerByID(ctx context.Context, id string) (domain.MCPServer, error) {
	query := `SELECT ` + userMCPServerColumns + ` FROM user_mcp_servers WHERE id = ?`
	s, err := scanUserMCPServer(r.db.QueryRowContext(ctx, query, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.MCPServer{}, ports.ErrUserMCPServerNotFound
		}
		return domain.MCPServer{}, fmt.Errorf("querying user mcp server (%s): %w", id, err)
	}
	return s, nil
}

const agentColumns = "id, name, description, system_prompt, mcp_server_ids, enabled"

// ListAgents lists every configured agent, ordered by name for a stable,
// human-friendly admin table order -- mirrors ListMCPServers' own
// convention.
func (r *Repository) ListAgents(ctx context.Context) ([]domain.Agent, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+agentColumns+` FROM agents ORDER BY name ASC`)
	if err != nil {
		return nil, fmt.Errorf("querying agents: %w", err)
	}
	return collectRows(rows, func(s scanner) (domain.Agent, error) {
		a, err := scanAgent(s)
		if err != nil {
			return domain.Agent{}, fmt.Errorf("scanning agent: %w", err)
		}
		return a, nil
	})
}

// CreateAgent inserts a new admin-configured agent (see domain.Agent).
func (r *Repository) CreateAgent(ctx context.Context, a domain.Agent) error {
	ids, err := json.Marshal(a.MCPServerIDs)
	if err != nil {
		return fmt.Errorf("encoding mcp_server_ids: %w", err)
	}
	insertSQL := `INSERT INTO agents (` + agentColumns + `) VALUES (?, ?, ?, ?, ?, ?)`
	if _, err := r.db.ExecContext(ctx, insertSQL, a.ID, a.Name, a.Description, a.SystemPrompt, string(ids), a.Enabled); err != nil {
		return fmt.Errorf("creating agent: %w", err)
	}
	return nil
}

// UpdateAgent replaces a's editable fields (everything but ID, which never
// changes after creation), returning ports.ErrAgentNotFound if no agent
// with a.ID exists.
func (r *Repository) UpdateAgent(ctx context.Context, a domain.Agent) error {
	ids, err := json.Marshal(a.MCPServerIDs)
	if err != nil {
		return fmt.Errorf("encoding mcp_server_ids: %w", err)
	}
	updateSQL := `UPDATE agents SET name = ?, description = ?, system_prompt = ?, mcp_server_ids = ?, enabled = ? WHERE id = ?`
	res, err := r.db.ExecContext(ctx, updateSQL, a.Name, a.Description, a.SystemPrompt, string(ids), a.Enabled, a.ID)
	if err != nil {
		return fmt.Errorf("updating agent (%s): %w", a.ID, err)
	}
	return requireRowsAffected(res, a.ID, ports.ErrAgentNotFound)
}

// DeleteAgent removes an agent's config, returning ports.ErrAgentNotFound
// if no agent with id exists.
func (r *Repository) DeleteAgent(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM agents WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("deleting agent (%s): %w", id, err)
	}
	return requireRowsAffected(res, id, ports.ErrAgentNotFound)
}

func scanAgent(row scanner) (domain.Agent, error) {
	var a domain.Agent
	var ids string
	if err := row.Scan(&a.ID, &a.Name, &a.Description, &a.SystemPrompt, &ids, &a.Enabled); err != nil {
		return domain.Agent{}, err
	}
	if err := json.Unmarshal([]byte(ids), &a.MCPServerIDs); err != nil {
		return domain.Agent{}, fmt.Errorf("decoding mcp_server_ids: %w", err)
	}
	return a, nil
}

func nullableTimeString(t *time.Time) sql.NullString {
	if t == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: t.UTC().Format(crawledAtLayout), Valid: true}
}

// parseCrawledAt parses s (expected in crawledAtLayout) into a time.Time,
// silently leaving the zero value on a parse error -- the same
// "malformed/missing timestamp isn't worth failing the whole row over"
// convention every timestamp column in this package already follows.
func parseCrawledAt(s string) time.Time {
	t, _ := time.Parse(crawledAtLayout, s)
	return t
}

// parseNullableCrawledAt is parseCrawledAt's counterpart for an optional
// timestamp column (started_at, finished_at, last_run_at): a NULL/invalid
// value yields a nil *time.Time rather than a zero-value one, matching
// domain's own convention for "this hasn't happened yet."
func parseNullableCrawledAt(ns sql.NullString) *time.Time {
	if !ns.Valid {
		return nil
	}
	if t, err := time.Parse(crawledAtLayout, ns.String); err == nil {
		return &t
	}
	return nil
}

// scanner is satisfied by both *sql.Row and *sql.Rows, so
// scanScheduledCrawl works for either a single-row Get or a multi-row List.
type scanner interface {
	Scan(dest ...interface{}) error
}

// collectRows is the query+scan+append loop shared by every List* method in
// this package: it closes rows, scans each one with scan, and returns the
// collected slice plus rows.Err(). scan is responsible for any error
// wrapping it wants -- collectRows returns a scan error exactly as scan
// returned it (so every caller's existing wrapped message/errors.Is
// compatibility is preserved) and discards whatever was collected so far,
// same as every pre-existing call site did on a scan error. On an iteration
// error surfaced only via rows.Err() (rows.Next() returned false because of
// it, not because rows were exhausted), it returns the slice collected up
// to that point alongside rows.Err(), again matching every pre-existing
// "return out, rows.Err()" call site.
func collectRows[T any](rows *sql.Rows, scan func(scanner) (T, error)) ([]T, error) {
	defer rows.Close()
	var out []T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func scanScheduledCrawl(row scanner) (domain.ScheduledCrawl, error) {
	var s domain.ScheduledCrawl
	var seedJSON string
	var allowedJSON, blockedJSON sql.NullString
	var lastRunAt sql.NullString
	var nextRunAt, createdAt string
	if err := row.Scan(&s.ID, &seedJSON, &s.MaxPages, &s.RespectRobots, &s.UserAgent,
		&s.Cookie, &s.BasicAuthUser, &s.BasicAuthPass,
		&s.LinkScope, &allowedJSON, &blockedJSON, &s.FollowIndexedDomains,
		&s.UseSitemap, &s.FetchTimeoutSeconds, &s.MinTextLength,
		&s.CrawlDelayMs, &s.MaxResponseKB, &s.PrioritizeUnindexed, &s.Recurring,
		&s.IntervalMinutes, &s.MaxRuns, &s.RunCount, &s.Renderer, &s.Enabled, &s.InProgress, &s.RunRequested, &s.JobID,
		&lastRunAt, &nextRunAt, &createdAt); err != nil {
		return domain.ScheduledCrawl{}, err
	}
	if err := json.Unmarshal([]byte(seedJSON), &s.SeedURLs); err != nil {
		return domain.ScheduledCrawl{}, fmt.Errorf("decoding seed urls: %w", err)
	}
	// allowed_domains/blocked_domains predate this feature on a database
	// that hasn't been migrated past it yet -- a NULL, empty, or malformed
	// value there just means "no list set" rather than a reason to fail the
	// whole row, same tolerant convention parseCrawledAt already uses for a
	// malformed timestamp.
	if allowedJSON.Valid && allowedJSON.String != "" {
		_ = json.Unmarshal([]byte(allowedJSON.String), &s.AllowedDomains)
	}
	if blockedJSON.Valid && blockedJSON.String != "" {
		_ = json.Unmarshal([]byte(blockedJSON.String), &s.BlockedDomains)
	}
	s.LastRunAt = parseNullableCrawledAt(lastRunAt)
	s.NextRunAt = parseCrawledAt(nextRunAt)
	s.CreatedAt = parseCrawledAt(createdAt)
	return s, nil
}

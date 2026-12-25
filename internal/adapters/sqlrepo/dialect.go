package sqlrepo

import "strconv"

type Dialect interface {
	Name() string
	// Placeholder is the dialect's syntax for the argPosition'th (1-based)
	// bind parameter. Only bind.go's rewriter calls it: every query is
	// written with bare "?" placeholders and rewritten there.
	Placeholder(argPosition int) string
	UpsertDocumentSQL() string
	UpsertDocumentEmbeddingSQL() string
	UpsertSettingSQL() string
	UpsertDocumentAliasSQL() string
	UpsertChatEndpointSQL() string
	UpsertChatVisionSettingsSQL() string
	UpsertChatAudioSettingsSQL() string
	UpsertGPUModeSettingsSQL() string
	UpsertActiveChatModelSQL() string
	// SeedContentDedupLockSQL atomically inserts content_dedup_lock's
	// sentinel row (id=1, in_progress=false) if missing -- a
	// SELECT-then-INSERT would race the same way CreateSchemaSQL's doc
	// comment describes, so this is one insert-or-noop statement per dialect.
	SeedContentDedupLockSQL() string
	// SeedPageRankLockSQL is SeedContentDedupLockSQL's twin for
	// pagerank_lock's own sentinel row -- same insert-or-noop shape, a
	// separate table so the two locks are claimed/released independently.
	SeedPageRankLockSQL() string
	CreateSchemaSQL() []string
	// RowLockSuffix is appended to a single-row SELECT inside a
	// transaction to lock that row until commit (" FOR UPDATE" on
	// Postgres/MySQL). SQLite has no row locks -- its single-connection
	// pool and database-wide write lock already serialize writers -- so it
	// returns "".
	RowLockSuffix() string
}

type sqliteDialect struct{}

func (sqliteDialect) Name() string             { return "sqlite" }
func (sqliteDialect) Placeholder(_ int) string { return "?" }
func (sqliteDialect) UpsertDocumentSQL() string {
	return `INSERT INTO documents (id, url, title, text, doc_length, embedding, norm_embedding, pagerank, host, version, crawled_at, content_hash, simhash, tokenizer_version, index_vocabulary, path_key)
	        VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	        ON CONFLICT(id) DO UPDATE SET
	          url=excluded.url, title=excluded.title, text=excluded.text,
	          doc_length=excluded.doc_length, embedding=excluded.embedding,
	          norm_embedding=excluded.norm_embedding, pagerank=excluded.pagerank,
	          host=excluded.host, version=excluded.version, crawled_at=excluded.crawled_at,
	          content_hash=excluded.content_hash, simhash=excluded.simhash,
	          tokenizer_version=excluded.tokenizer_version, index_vocabulary=excluded.index_vocabulary,
	          path_key=excluded.path_key`
}

// RowLockSuffix: see Dialect.RowLockSuffix.
func (sqliteDialect) RowLockSuffix() string { return "" }
func (sqliteDialect) UpsertDocumentEmbeddingSQL() string {
	return `INSERT INTO document_embeddings (doc_id, provider, embedding, norm_embedding) VALUES (?, ?, ?, ?)
	        ON CONFLICT(doc_id, provider) DO UPDATE SET
	          embedding=excluded.embedding, norm_embedding=excluded.norm_embedding`
}
func (sqliteDialect) UpsertSettingSQL() string {
	return `INSERT INTO app_settings (setting_key, value, updated_at) VALUES (?, ?, ?)
	        ON CONFLICT(setting_key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`
}
func (sqliteDialect) UpsertDocumentAliasSQL() string {
	return `INSERT INTO document_aliases (alias_url, canonical_id, reason, created_at, host) VALUES (?, ?, ?, ?, ?)
	        ON CONFLICT(alias_url) DO UPDATE SET
	          canonical_id=excluded.canonical_id, reason=excluded.reason, created_at=excluded.created_at, host=excluded.host`
}
func (sqliteDialect) UpsertChatEndpointSQL() string {
	return `INSERT INTO chat_endpoint (id, base_url, api_key, model, enabled, rag_enabled, rag_result_count, max_context_tokens, web_search_enabled, web_search_base_url, web_search_result_count, system_prompt, default_agent_id, completion_timeout_seconds, temperature, top_p, top_k, max_output_tokens, thinking_supported, thinking_default, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	        ON CONFLICT(id) DO UPDATE SET
	          base_url=excluded.base_url, api_key=excluded.api_key, model=excluded.model,
	          enabled=excluded.enabled, rag_enabled=excluded.rag_enabled,
	          rag_result_count=excluded.rag_result_count, max_context_tokens=excluded.max_context_tokens,
	          web_search_enabled=excluded.web_search_enabled, web_search_base_url=excluded.web_search_base_url,
	          web_search_result_count=excluded.web_search_result_count,
	          system_prompt=excluded.system_prompt,
	          default_agent_id=excluded.default_agent_id,
	          completion_timeout_seconds=excluded.completion_timeout_seconds, temperature=excluded.temperature, top_p=excluded.top_p,
	          top_k=excluded.top_k, max_output_tokens=excluded.max_output_tokens,
	          thinking_supported=excluded.thinking_supported, thinking_default=excluded.thinking_default,
	          updated_at=excluded.updated_at`
}
func (sqliteDialect) UpsertChatVisionSettingsSQL() string {
	return `INSERT INTO chat_vision_settings (id, similarity_enabled, similarity_provider_id, caption_enabled, caption_base_url, caption_api_key, caption_model, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	        ON CONFLICT(id) DO UPDATE SET
	          similarity_enabled=excluded.similarity_enabled, similarity_provider_id=excluded.similarity_provider_id,
	          caption_enabled=excluded.caption_enabled, caption_base_url=excluded.caption_base_url,
	          caption_api_key=excluded.caption_api_key, caption_model=excluded.caption_model,
	          updated_at=excluded.updated_at`
}
func (sqliteDialect) UpsertChatAudioSettingsSQL() string {
	return `INSERT INTO chat_audio_settings (id, transcribe_enabled, transcribe_base_url, transcribe_api_key, transcribe_model, updated_at) VALUES (?, ?, ?, ?, ?, ?)
	        ON CONFLICT(id) DO UPDATE SET
	          transcribe_enabled=excluded.transcribe_enabled,
	          transcribe_base_url=excluded.transcribe_base_url,
	          transcribe_api_key=excluded.transcribe_api_key,
	          transcribe_model=excluded.transcribe_model,
	          updated_at=excluded.updated_at`
}
func (sqliteDialect) UpsertGPUModeSettingsSQL() string {
	return `INSERT INTO gpu_mode_settings (id, enabled, control_base_url, control_api_key, switch_timeout_seconds, updated_at) VALUES (?, ?, ?, ?, ?, ?)
	        ON CONFLICT(id) DO UPDATE SET
	          enabled=excluded.enabled, control_base_url=excluded.control_base_url,
	          control_api_key=excluded.control_api_key, switch_timeout_seconds=excluded.switch_timeout_seconds,
	          updated_at=excluded.updated_at`
}
func (sqliteDialect) UpsertActiveChatModelSQL() string {
	return `INSERT INTO chat_active_model (id, model_id, target_id, switching_since, last_error, last_error_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)
	        ON CONFLICT(id) DO UPDATE SET
	          model_id=excluded.model_id, target_id=excluded.target_id,
	          switching_since=excluded.switching_since, last_error=excluded.last_error,
	          last_error_at=excluded.last_error_at, updated_at=excluded.updated_at`
}
func (sqliteDialect) SeedContentDedupLockSQL() string {
	return `INSERT OR IGNORE INTO content_dedup_lock (id, in_progress) VALUES (1, false)`
}
func (sqliteDialect) SeedPageRankLockSQL() string {
	return `INSERT OR IGNORE INTO pagerank_lock (id, in_progress) VALUES (1, false)`
}
func (sqliteDialect) CreateSchemaSQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS documents (
			id TEXT PRIMARY KEY, url TEXT NOT NULL, title TEXT, text TEXT,
			doc_length INTEGER NOT NULL, embedding BLOB NOT NULL,
			norm_embedding REAL NOT NULL DEFAULT 0,
			pagerank REAL NOT NULL DEFAULT 0,
			host TEXT NOT NULL DEFAULT '', version INTEGER NOT NULL DEFAULT 1,
			crawled_at TEXT NOT NULL DEFAULT '',
			content_hash TEXT NOT NULL DEFAULT '', simhash TEXT NOT NULL DEFAULT '',
			tokenizer_version INTEGER NOT NULL DEFAULT 1, index_vocabulary BOOLEAN NOT NULL DEFAULT true,
			path_key TEXT NOT NULL DEFAULT ''
		)`,
		// documents.url has existed since this table's first release, so
		// (unlike links.to_id below) this index needs no ALTER-based
		// migration to add the column itself -- just the ensureIndex
		// backstop in migrate() for a database that predates the index.
		// Used both for direct url lookups and, since this change, as the
		// join key insertLinksBatch/ResolvePendingLinks use to resolve a
		// link's target in a batch-scoped join rather than a full scan.
		`CREATE INDEX IF NOT EXISTS idx_documents_url ON documents(url)`,
		// idx_documents_path_key is NOT created here, unlike idx_documents_url above --
		// path_key is a column a pre-existing documents table may not have yet (unlike
		// url, which has existed since the table's first release), so creating its index
		// this early would fail on that table before migrateDocumentColumns' own
		// addColumnIfMissing has a chance to add the column. See that function's
		// ensureIndex call instead, same pattern as idx_documents_tokenizer_version.
		`CREATE TABLE IF NOT EXISTS postings (
			term TEXT NOT NULL, doc_id TEXT NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
			term_freq INTEGER NOT NULL, PRIMARY KEY (term, doc_id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_postings_term ON postings(term)`,
		// doc_id is only the trailing column of postings' (term, doc_id)
		// key, so a per-doc_id DELETE (every re-crawl, in SaveDocument)
		// can't seek it directly -- confirmed via EXPLAIN ANALYZE taking
		// 600ms+ on a 9.7M-row production table. This index makes it direct.
		`CREATE INDEX IF NOT EXISTS idx_postings_doc_id ON postings(doc_id)`,
		`CREATE TABLE IF NOT EXISTS document_aliases (
			alias_url TEXT PRIMARY KEY, canonical_id TEXT NOT NULL,
			reason TEXT NOT NULL, created_at TEXT NOT NULL, host TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS idx_document_aliases_canonical_id ON document_aliases(canonical_id)`,
		`CREATE TABLE IF NOT EXISTS document_versions (
			doc_id TEXT NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
			version INTEGER NOT NULL, title TEXT, text TEXT,
			doc_length INTEGER NOT NULL, crawled_at TEXT NOT NULL,
			PRIMARY KEY (doc_id, version)
		)`,
		`CREATE TABLE IF NOT EXISTS document_embeddings (
			doc_id TEXT NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
			provider TEXT NOT NULL, embedding BLOB NOT NULL,
			norm_embedding REAL NOT NULL DEFAULT 0,
			PRIMARY KEY (doc_id, provider)
		)`,
		`CREATE TABLE IF NOT EXISTS links (
			from_id TEXT NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
			to_url TEXT NOT NULL, to_host TEXT NOT NULL,
			PRIMARY KEY (from_id, to_url)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_links_to_url ON links(to_url)`,
		`CREATE TABLE IF NOT EXISTS app_settings (
			setting_key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS scheduled_crawls (
			id TEXT PRIMARY KEY, seed_urls TEXT NOT NULL, max_pages INTEGER NOT NULL,
			respect_robots BOOLEAN, user_agent TEXT,
			cookie TEXT NOT NULL DEFAULT '', basic_auth_user TEXT NOT NULL DEFAULT '', basic_auth_pass TEXT NOT NULL DEFAULT '',
			link_scope TEXT NOT NULL DEFAULT '',
			allowed_domains TEXT NOT NULL DEFAULT '[]', blocked_domains TEXT NOT NULL DEFAULT '[]', follow_indexed_domains BOOLEAN NOT NULL DEFAULT false,
			use_sitemap BOOLEAN, interval_minutes INTEGER NOT NULL,
			fetch_timeout_seconds INTEGER NOT NULL DEFAULT 0, min_text_length INTEGER NOT NULL DEFAULT 0,
			crawl_delay_ms INTEGER NOT NULL DEFAULT 0, max_response_kb INTEGER NOT NULL DEFAULT 0,
			prioritize_unindexed BOOLEAN NOT NULL DEFAULT false, recurring BOOLEAN NOT NULL DEFAULT true, max_runs INTEGER NOT NULL DEFAULT 0, run_count INTEGER NOT NULL DEFAULT 0, renderer TEXT NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL DEFAULT true, in_progress BOOLEAN NOT NULL DEFAULT false, job_id TEXT NOT NULL DEFAULT '', last_run_at TEXT,
			next_run_at TEXT NOT NULL, created_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS embedding_http_endpoints (
			id TEXT PRIMARY KEY, name TEXT NOT NULL, base_url TEXT NOT NULL,
			api_key TEXT NOT NULL DEFAULT '', model TEXT NOT NULL,
			dimensions INTEGER NOT NULL, rate_limit_per_second REAL NOT NULL DEFAULT 0,
			enabled BOOLEAN NOT NULL DEFAULT true,
			chunk_size_tokens INTEGER NOT NULL DEFAULT 0, tokenize_url TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		)`,
		// chat_endpoint holds the single admin-configured chat-completions
		// backend (domain.ChatEndpoint) -- unlike embedding_http_endpoints'
		// list of many providers, this is one sentinel row
		// (id = chatEndpointRowID) upserted in place, not a growing table.
		`CREATE TABLE IF NOT EXISTS chat_endpoint (
			id TEXT PRIMARY KEY, base_url TEXT NOT NULL,
			api_key TEXT NOT NULL DEFAULT '', model TEXT NOT NULL,
			enabled BOOLEAN NOT NULL DEFAULT false, rag_enabled BOOLEAN NOT NULL DEFAULT false,
			rag_result_count INTEGER NOT NULL DEFAULT 0,
			max_context_tokens INTEGER NOT NULL DEFAULT 0,
			web_search_enabled BOOLEAN NOT NULL DEFAULT false,
			web_search_base_url TEXT NOT NULL DEFAULT '',
			web_search_result_count INTEGER NOT NULL DEFAULT 20,
			system_prompt TEXT NOT NULL DEFAULT '',
			default_agent_id TEXT NOT NULL DEFAULT '',
			completion_timeout_seconds INTEGER NOT NULL DEFAULT 0,
			temperature REAL, top_p REAL, top_k INTEGER, max_output_tokens INTEGER,
			thinking_supported BOOLEAN NOT NULL DEFAULT false, thinking_default BOOLEAN NOT NULL DEFAULT false,
			updated_at TEXT NOT NULL
		)`,
		// chat_vision_settings holds the single admin-configured
		// domain.ChatVisionSettings row (id = chatVisionRowID) -- same
		// sentinel-row shape as chat_endpoint, for the same reason (one
		// active configuration). Deliberately its own table, not new
		// columns on chat_endpoint or embedding_http_endpoints: both
		// Similarity and Caption are independent of search's embedding
		// endpoints and of the chat completion endpoint, even when
		// Similarity ends up referencing the same underlying model as
		// search (see domain.ChatVisionSettings.SimilarityProviderID).
		`CREATE TABLE IF NOT EXISTS chat_vision_settings (
			id TEXT PRIMARY KEY,
			similarity_enabled BOOLEAN NOT NULL DEFAULT false,
			similarity_provider_id TEXT NOT NULL DEFAULT '',
			caption_enabled BOOLEAN NOT NULL DEFAULT false,
			caption_base_url TEXT NOT NULL DEFAULT '',
			caption_api_key TEXT NOT NULL DEFAULT '',
			caption_model TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL
		)`,
		// chat_audio_settings holds the single admin-configured
		// domain.ChatAudioSettings row (id = chatAudioRowID) -- same
		// sentinel-row shape as chat_vision_settings, for the same reason
		// (one active configuration). Its own table: audio transcription
		// is a separate capability from image understanding, with its own
		// hosted endpoint.
		`CREATE TABLE IF NOT EXISTS chat_audio_settings (
			id TEXT PRIMARY KEY,
			transcribe_enabled BOOLEAN NOT NULL DEFAULT false,
			transcribe_base_url TEXT NOT NULL DEFAULT '',
			transcribe_api_key TEXT NOT NULL DEFAULT '',
			transcribe_model TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL
		)`,
		// gpu_mode_settings holds the single admin-configured
		// domain.GPUModeSettings row (id = gpuModeRowID) -- same
		// sentinel-row shape as chat_vision_settings, for the same reason
		// (one active configuration). Deliberately its own table: this is
		// an unrelated capability (switching the shared GPU's own running
		// model between vLLM and ComfyUI+LTX) from ChatVisionSettings
		// (image understanding against an attached image, never touching
		// the GPU's own role).
		`CREATE TABLE IF NOT EXISTS gpu_mode_settings (
			id TEXT PRIMARY KEY,
			enabled BOOLEAN NOT NULL DEFAULT false,
			control_base_url TEXT NOT NULL DEFAULT '',
			control_api_key TEXT NOT NULL DEFAULT '',
			switch_timeout_seconds INTEGER NOT NULL DEFAULT 0,
			idle_revert_minutes INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL
		)`,
		// chat_active_model holds the single instance-wide
		// domain.ActiveChatModel row (id = chatActiveModelRowID): the chat
		// model an administrator activated, plus the "switching" marker
		// cmd/search consults per turn. Its own table (not a chat_endpoint
		// column) so SetChatEndpoint's upsert can never clobber it and no
		// ALTER migration is needed.
		`CREATE TABLE IF NOT EXISTS chat_active_model (
			id TEXT PRIMARY KEY,
			model_id TEXT NOT NULL DEFAULT '',
			target_id TEXT NOT NULL DEFAULT '',
			switching_since TEXT NOT NULL DEFAULT '',
			last_error TEXT NOT NULL DEFAULT '',
			last_error_at TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL
		)`,
		// mcp_servers lists admin-configured MCP server connections
		// (domain.MCPServer) -- grows like embedding_http_endpoints, unlike
		// chat_endpoint's sentinel row. Replaces the old chat_hooks table
		// (removed in favor of real MCP tool-calling); an already-deployed
		// chat_hooks table is left in place, untouched (see repository.go's
		// migrate() for why no DROP TABLE). No web_gated/network_gated
		// columns -- that per-server Web-toggle gating is fully replaced by
		// per-chat, per-tool settings (see chats.tool_settings below and
		// domain.ChatToolSetting); migrateMCPServerColumns drops either
		// column from a table that still has it.
		`CREATE TABLE IF NOT EXISTS mcp_servers (
			id TEXT PRIMARY KEY, name TEXT NOT NULL, transport TEXT NOT NULL,
			command TEXT NOT NULL DEFAULT '', args TEXT NOT NULL DEFAULT '[]',
			base_url TEXT NOT NULL DEFAULT '', api_key TEXT NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL DEFAULT true, prompt TEXT NOT NULL DEFAULT '',
			require_approval BOOLEAN NOT NULL DEFAULT false
		)`,
		// agents holds admin-defined domain.Agent rows: Description for a
		// planner/picker, SystemPrompt injected into the agent's own
		// conversation, plus an optional MCPServerIDs allow-list
		// (JSON []string, same convention as mcp_servers.args) scoping
		// which mcp_servers rows it may use.
		`CREATE TABLE IF NOT EXISTS agents (
			id TEXT PRIMARY KEY, name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '',
			system_prompt TEXT NOT NULL DEFAULT '', mcp_server_ids TEXT NOT NULL DEFAULT '[]',
			enabled BOOLEAN NOT NULL DEFAULT true
		)`,
		// chat_models is the admin-curated allow-list of upstream model ids an
		// administrator may activate (see domain.ChatModel).
		`CREATE TABLE IF NOT EXISTS chat_models (
			id TEXT PRIMARY KEY, name TEXT NOT NULL, model TEXT NOT NULL,
			enabled BOOLEAN NOT NULL DEFAULT true, sort_order INTEGER NOT NULL DEFAULT 0,
			max_context_tokens INTEGER NOT NULL DEFAULT 0,
			completion_timeout_seconds INTEGER NOT NULL DEFAULT 0,
			system_prompt_addition TEXT NOT NULL DEFAULT '',
			temperature REAL, top_p REAL, top_k INTEGER, max_output_tokens INTEGER,
			thinking_supported BOOLEAN NOT NULL DEFAULT false, thinking_default BOOLEAN NOT NULL DEFAULT false
		)`,
		// content_dedup_lock is a single sentinel row (id=1) whose
		// in_progress flag TryAcquireContentDedupLock/ReleaseContentDedupLock
		// claim/clear via a conditional UPDATE -- a real DB row so every
		// process sees it (see ports.ContentDedupRepository). Seeded once at
		// migration time (migrateDocumentColumns), since CREATE TABLE alone
		// leaves no row for the UPDATE to match.
		`CREATE TABLE IF NOT EXISTS content_dedup_lock (
			id INTEGER PRIMARY KEY, in_progress BOOLEAN NOT NULL DEFAULT false
		)`,
		// pagerank_lock mirrors content_dedup_lock above, one row (id=1)
		// claimed/cleared by TryAcquirePageRankLock/ReleasePageRankLock --
		// see ports.PageRankRepository's doc comment for the race this
		// guards (cmd/crawl's own scheduler vs. admin's "recompute now").
		`CREATE TABLE IF NOT EXISTS pagerank_lock (
			id INTEGER PRIMARY KEY, in_progress BOOLEAN NOT NULL DEFAULT false
		)`,
		`CREATE TABLE IF NOT EXISTS crawl_jobs (
			id TEXT PRIMARY KEY, request TEXT NOT NULL, status TEXT NOT NULL,
			pages_crawled INTEGER NOT NULL DEFAULT 0, error TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL, started_at TEXT, finished_at TEXT
		)`,
		`CREATE INDEX IF NOT EXISTS idx_crawl_jobs_created_at ON crawl_jobs(created_at)`,
		`CREATE TABLE IF NOT EXISTS crawl_job_pages (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			job_id TEXT NOT NULL REFERENCES crawl_jobs(id) ON DELETE CASCADE,
			url TEXT NOT NULL, status TEXT NOT NULL, title TEXT NOT NULL DEFAULT '',
			error TEXT NOT NULL DEFAULT '', doc_length INTEGER NOT NULL DEFAULT 0,
			links_found INTEGER NOT NULL DEFAULT 0, duration_ms INTEGER NOT NULL DEFAULT 0,
			fetched_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_crawl_job_pages_job_id ON crawl_job_pages(job_id)`,
		// document_jobs is crawl_jobs' single-file sibling for the admin
		// "Document" upload feature (see domain.DocumentJob) -- always
		// exactly one file, so unlike crawl_jobs there's no per-page child
		// table. doc_id is the resulting documents.id once indexed, empty
		// until then. data is a deliberately unused legacy column: this
		// feature used to hold the raw uploaded/imported bytes inline (so
		// an image could be previewed and text re-extracted without
		// re-uploading), but that traded away "never persist the upload
		// content anywhere" -- Repository.CreateDocumentJob now always
		// writes an empty, non-nil value here rather than a live ALTER
		// TABLE to drop a NOT NULL column with no default on an
		// already-deployed table (same reasoning as gpu_mode_settings'
		// own idle_revert_minutes column below).
		`CREATE TABLE IF NOT EXISTS document_jobs (
			id TEXT PRIMARY KEY, filename TEXT NOT NULL, content_type TEXT NOT NULL DEFAULT '',
			size INTEGER NOT NULL DEFAULT 0, data BLOB NOT NULL,
			source TEXT NOT NULL DEFAULT 'upload', index_vocabulary BOOLEAN NOT NULL DEFAULT true,
			status TEXT NOT NULL, error TEXT NOT NULL DEFAULT '', doc_id TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL, started_at TEXT, finished_at TEXT
		)`,
		`CREATE INDEX IF NOT EXISTS idx_document_jobs_created_at ON document_jobs(created_at)`,
		`CREATE TABLE IF NOT EXISTS sessions (
			token TEXT PRIMARY KEY, expires_at TEXT NOT NULL,
			role TEXT NOT NULL DEFAULT 'admin', user_id TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_expires_at ON sessions(expires_at)`,
		// users lists every account (domain.User) -- there is no separate
		// hardcoded admin account; is_admin marks which rows also get
		// /admin/* access. username is unique at the DB layer, not just
		// checked-then-inserted at the application layer, to close that race.
		`CREATE TABLE IF NOT EXISTS users (
			id TEXT PRIMARY KEY, username TEXT NOT NULL UNIQUE,
			password_hash TEXT NOT NULL, is_admin BOOLEAN NOT NULL DEFAULT false,
			custom_prompt TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL, updated_at TEXT NOT NULL
		)`,
		// user_mcp_servers is mcp_servers' per-user sibling -- same
		// domain.MCPServer fields, but owned by user_id (cascade-deleted
		// with it) with (user_id, id) as the primary key, since two users
		// may each mint a server called "web-tools" (ports.UserMCPServerStore
		// only checks uniqueness per owner). transport is restricted to
		// "http" -- "stdio" (real command execution) is never handed to a
		// non-admin user (see ports.UserMCPServerStore). Created after
		// users since its FK needs that table to exist -- SQLite doesn't
		// check this at CREATE TABLE time, but Postgres/MySQL do.
		`CREATE TABLE IF NOT EXISTS user_mcp_servers (
			user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			id TEXT NOT NULL, name TEXT NOT NULL, transport TEXT NOT NULL DEFAULT 'http',
			command TEXT NOT NULL DEFAULT '', args TEXT NOT NULL DEFAULT '[]',
			base_url TEXT NOT NULL DEFAULT '', api_key TEXT NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL DEFAULT true, prompt TEXT NOT NULL DEFAULT '',
			require_approval BOOLEAN NOT NULL DEFAULT false,
			kind TEXT NOT NULL DEFAULT 'direct',
			PRIMARY KEY (user_id, id)
		)`,
		// chats holds domain.PersistedChat rows -- a chat a user pinned to
		// persist across reloads, owned by (cascade-deleted with) user_id,
		// id a random opaque token (randomChatID) like uploaded_files.id.
		// history is the full transcript, JSON-encoded, not a normalized
		// per-message table -- always read/written whole. Created before
		// uploaded_files since its chat_id FK needs this table to exist first.
		// tool_settings is domain.PersistedChat.ToolSettings
		// (map[string]domain.ChatToolSetting, keyed "<serverID>/<toolName>"),
		// JSON-encoded the same way sampling is -- NULL means no chat-specific
		// override for any tool (every tool defaults to fully enabled).
		`CREATE TABLE IF NOT EXISTS chats (
			id TEXT PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			title TEXT NOT NULL, agent_id TEXT NOT NULL DEFAULT '',
			history TEXT NOT NULL DEFAULT '[]',
			thinking BOOLEAN NULL, sampling TEXT NULL, last_token_usage TEXT NULL,
			web_search BOOLEAN NOT NULL DEFAULT true, tool_settings TEXT NULL,
			created_at TEXT NOT NULL, updated_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_chats_user_id ON chats(user_id)`,
		// uploaded_files is user_mcp_servers' sibling for domain.UploadedFile
		// -- owned by (cascade-deleted with) user_id, id a random opaque
		// token (randomFileID), not a name-derived slug, since it appears
		// directly in a download URL where unguessability matters like a
		// session token. data holds the file's raw bytes inline in this
		// shared database -- no separate blob store. chat_id ties a file to
		// the chat it was produced during -- NULLable so a file created
		// before chats existed doesn't fail the FK ('' can't match a real
		// chats.id, NULL is exempt). Its ON DELETE CASCADE only actually
		// fires under Postgres; SQLite doesn't enforce FKs here, so
		// Repository.DeleteChat deletes a chat's files explicitly instead
		// of relying on it.
		`CREATE TABLE IF NOT EXISTS uploaded_files (
			id TEXT PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			chat_id TEXT REFERENCES chats(id) ON DELETE CASCADE,
			filename TEXT NOT NULL, content_type TEXT NOT NULL DEFAULT '',
			size INTEGER NOT NULL DEFAULT 0, data BLOB NOT NULL,
			created_at TEXT NOT NULL
		)`,
		// idx_uploaded_files_chat_id is deliberately NOT listed here -- a
		// column added via a later ALTER TABLE can't get its index created
		// unconditionally in this static list (see
		// ensureUploadedFilesChatIDIndex's doc comment).
		`CREATE INDEX IF NOT EXISTS idx_uploaded_files_user_id ON uploaded_files(user_id)`,
	}
}

type mysqlDialect struct{}

func (mysqlDialect) Name() string             { return "mysql" }
func (mysqlDialect) Placeholder(_ int) string { return "?" }
func (mysqlDialect) UpsertDocumentSQL() string {
	return `INSERT INTO documents (id, url, title, text, doc_length, embedding, norm_embedding, pagerank, host, version, crawled_at, content_hash, simhash, tokenizer_version, index_vocabulary, path_key)
	        VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	        ON DUPLICATE KEY UPDATE
	          url=VALUES(url), title=VALUES(title), text=VALUES(text),
	          doc_length=VALUES(doc_length), embedding=VALUES(embedding),
	          norm_embedding=VALUES(norm_embedding), pagerank=VALUES(pagerank),
	          host=VALUES(host), version=VALUES(version), crawled_at=VALUES(crawled_at),
	          content_hash=VALUES(content_hash), simhash=VALUES(simhash),
	          tokenizer_version=VALUES(tokenizer_version), index_vocabulary=VALUES(index_vocabulary),
	          path_key=VALUES(path_key)`
}

// RowLockSuffix: see Dialect.RowLockSuffix.
func (mysqlDialect) RowLockSuffix() string { return " FOR UPDATE" }
func (mysqlDialect) UpsertDocumentEmbeddingSQL() string {
	return `INSERT INTO document_embeddings (doc_id, provider, embedding, norm_embedding) VALUES (?, ?, ?, ?)
	        ON DUPLICATE KEY UPDATE embedding=VALUES(embedding), norm_embedding=VALUES(norm_embedding)`
}
func (mysqlDialect) UpsertSettingSQL() string {
	return `INSERT INTO app_settings (setting_key, value, updated_at) VALUES (?, ?, ?)
	        ON DUPLICATE KEY UPDATE value=VALUES(value), updated_at=VALUES(updated_at)`
}
func (mysqlDialect) UpsertDocumentAliasSQL() string {
	return `INSERT INTO document_aliases (alias_url, canonical_id, reason, created_at, host) VALUES (?, ?, ?, ?, ?)
	        ON DUPLICATE KEY UPDATE canonical_id=VALUES(canonical_id), reason=VALUES(reason), created_at=VALUES(created_at), host=VALUES(host)`
}
func (mysqlDialect) UpsertChatEndpointSQL() string {
	return `INSERT INTO chat_endpoint (id, base_url, api_key, model, enabled, rag_enabled, rag_result_count, max_context_tokens, web_search_enabled, web_search_base_url, web_search_result_count, system_prompt, default_agent_id, completion_timeout_seconds, temperature, top_p, top_k, max_output_tokens, thinking_supported, thinking_default, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	        ON DUPLICATE KEY UPDATE
	          base_url=VALUES(base_url), api_key=VALUES(api_key), model=VALUES(model),
	          enabled=VALUES(enabled), rag_enabled=VALUES(rag_enabled),
	          rag_result_count=VALUES(rag_result_count), max_context_tokens=VALUES(max_context_tokens),
	          web_search_enabled=VALUES(web_search_enabled), web_search_base_url=VALUES(web_search_base_url),
	          web_search_result_count=VALUES(web_search_result_count),
	          system_prompt=VALUES(system_prompt),
	          default_agent_id=VALUES(default_agent_id),
	          completion_timeout_seconds=VALUES(completion_timeout_seconds), temperature=VALUES(temperature), top_p=VALUES(top_p),
	          top_k=VALUES(top_k), max_output_tokens=VALUES(max_output_tokens),
	          thinking_supported=VALUES(thinking_supported), thinking_default=VALUES(thinking_default),
	          updated_at=VALUES(updated_at)`
}
func (mysqlDialect) UpsertChatVisionSettingsSQL() string {
	return `INSERT INTO chat_vision_settings (id, similarity_enabled, similarity_provider_id, caption_enabled, caption_base_url, caption_api_key, caption_model, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	        ON DUPLICATE KEY UPDATE
	          similarity_enabled=VALUES(similarity_enabled), similarity_provider_id=VALUES(similarity_provider_id),
	          caption_enabled=VALUES(caption_enabled), caption_base_url=VALUES(caption_base_url),
	          caption_api_key=VALUES(caption_api_key), caption_model=VALUES(caption_model),
	          updated_at=VALUES(updated_at)`
}
func (mysqlDialect) UpsertChatAudioSettingsSQL() string {
	return `INSERT INTO chat_audio_settings (id, transcribe_enabled, transcribe_base_url, transcribe_api_key, transcribe_model, updated_at) VALUES (?, ?, ?, ?, ?, ?)
	        ON DUPLICATE KEY UPDATE
	          transcribe_enabled=VALUES(transcribe_enabled),
	          transcribe_base_url=VALUES(transcribe_base_url),
	          transcribe_api_key=VALUES(transcribe_api_key),
	          transcribe_model=VALUES(transcribe_model),
	          updated_at=VALUES(updated_at)`
}
func (mysqlDialect) UpsertGPUModeSettingsSQL() string {
	return `INSERT INTO gpu_mode_settings (id, enabled, control_base_url, control_api_key, switch_timeout_seconds, updated_at) VALUES (?, ?, ?, ?, ?, ?)
	        ON DUPLICATE KEY UPDATE
	          enabled=VALUES(enabled), control_base_url=VALUES(control_base_url),
	          control_api_key=VALUES(control_api_key), switch_timeout_seconds=VALUES(switch_timeout_seconds),
	          updated_at=VALUES(updated_at)`
}
func (mysqlDialect) UpsertActiveChatModelSQL() string {
	return `INSERT INTO chat_active_model (id, model_id, target_id, switching_since, last_error, last_error_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)
	        ON DUPLICATE KEY UPDATE
	          model_id=VALUES(model_id), target_id=VALUES(target_id),
	          switching_since=VALUES(switching_since), last_error=VALUES(last_error),
	          last_error_at=VALUES(last_error_at), updated_at=VALUES(updated_at)`
}
func (mysqlDialect) SeedContentDedupLockSQL() string {
	return `INSERT IGNORE INTO content_dedup_lock (id, in_progress) VALUES (1, false)`
}
func (mysqlDialect) SeedPageRankLockSQL() string {
	return `INSERT IGNORE INTO pagerank_lock (id, in_progress) VALUES (1, false)`
}
func (mysqlDialect) CreateSchemaSQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS documents (
			id VARCHAR(64) PRIMARY KEY, url TEXT NOT NULL, title TEXT, text LONGTEXT,
			doc_length INT NOT NULL, embedding LONGBLOB NOT NULL,
			norm_embedding DOUBLE NOT NULL DEFAULT 0,
			pagerank DOUBLE NOT NULL DEFAULT 0,
			host VARCHAR(255) NOT NULL DEFAULT '', version INT NOT NULL DEFAULT 1,
			crawled_at VARCHAR(64) NOT NULL DEFAULT '',
			content_hash VARCHAR(64) NOT NULL DEFAULT '', simhash VARCHAR(16) NOT NULL DEFAULT '',
			tokenizer_version INT NOT NULL DEFAULT 1, index_vocabulary BOOLEAN NOT NULL DEFAULT true,
			path_key VARCHAR(32) NOT NULL DEFAULT ''
		) ENGINE=InnoDB`,
		// See the sqlite dialect's idx_documents_url comment. url is TEXT
		// (unbounded) in MySQL, unlike VARCHAR(n) columns elsewhere in this
		// schema -- MySQL requires an explicit prefix length to index a
		// TEXT/BLOB column at all ("BLOB/TEXT column ... used in key
		// specification without a key length" otherwise); 255 mirrors the
		// prefix length MySQL itself defaults an implicit index to for a
		// VARCHAR(255) column, ample for a host+path prefix to disambiguate
		// on already-indexed hosts.
		`CREATE INDEX idx_documents_url ON documents(url(255))`,
		// idx_documents_path_key is NOT created here -- see the sqlite dialect's
		// own comment just above its (likewise absent) index statement.
		`CREATE TABLE IF NOT EXISTS postings (
			term VARCHAR(128) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL, doc_id VARCHAR(64) NOT NULL,
			term_freq INT NOT NULL, PRIMARY KEY (term, doc_id),
			FOREIGN KEY (doc_id) REFERENCES documents(id) ON DELETE CASCADE
		) ENGINE=InnoDB`,
		`CREATE INDEX idx_postings_term ON postings(term)`,
		// See the sqlite dialect's idx_postings_doc_id comment: doc_id is
		// only the trailing column of postings' primary key, so a
		// per-document DELETE can't seek it directly without this index.
		`CREATE INDEX idx_postings_doc_id ON postings(doc_id)`,
		`CREATE TABLE IF NOT EXISTS document_aliases (
			alias_url VARCHAR(767) PRIMARY KEY, canonical_id VARCHAR(64) NOT NULL,
			reason VARCHAR(32) NOT NULL, created_at VARCHAR(64) NOT NULL, host VARCHAR(255) NOT NULL DEFAULT ''
		) ENGINE=InnoDB`,
		`CREATE INDEX idx_document_aliases_canonical_id ON document_aliases(canonical_id)`,
		`CREATE TABLE IF NOT EXISTS document_versions (
			doc_id VARCHAR(64) NOT NULL, version INT NOT NULL,
			title TEXT, text LONGTEXT, doc_length INT NOT NULL, crawled_at VARCHAR(64) NOT NULL,
			PRIMARY KEY (doc_id, version),
			FOREIGN KEY (doc_id) REFERENCES documents(id) ON DELETE CASCADE
		) ENGINE=InnoDB`,
		`CREATE TABLE IF NOT EXISTS document_embeddings (
			doc_id VARCHAR(64) NOT NULL, provider VARCHAR(32) NOT NULL,
			embedding LONGBLOB NOT NULL, norm_embedding DOUBLE NOT NULL DEFAULT 0,
			PRIMARY KEY (doc_id, provider),
			FOREIGN KEY (doc_id) REFERENCES documents(id) ON DELETE CASCADE
		) ENGINE=InnoDB`,
		`CREATE TABLE IF NOT EXISTS links (
			from_id VARCHAR(64) NOT NULL, to_url VARCHAR(767) NOT NULL, to_host VARCHAR(255) NOT NULL,
			PRIMARY KEY (from_id, to_url),
			FOREIGN KEY (from_id) REFERENCES documents(id) ON DELETE CASCADE
		) ENGINE=InnoDB`,
		`CREATE INDEX idx_links_to_url ON links(to_url)`,
		`CREATE TABLE IF NOT EXISTS app_settings (
			setting_key VARCHAR(64) PRIMARY KEY, value LONGTEXT NOT NULL, updated_at VARCHAR(64) NOT NULL
		) ENGINE=InnoDB`,
		`CREATE TABLE IF NOT EXISTS scheduled_crawls (
			id VARCHAR(64) PRIMARY KEY, seed_urls TEXT NOT NULL, max_pages INT NOT NULL,
			respect_robots BOOLEAN, user_agent VARCHAR(255),
			cookie TEXT, basic_auth_user VARCHAR(255) NOT NULL DEFAULT '', basic_auth_pass VARCHAR(255) NOT NULL DEFAULT '',
			link_scope VARCHAR(16) NOT NULL DEFAULT '',
			allowed_domains TEXT NOT NULL DEFAULT '[]', blocked_domains TEXT NOT NULL DEFAULT '[]', follow_indexed_domains BOOLEAN NOT NULL DEFAULT false,
			use_sitemap BOOLEAN, interval_minutes INT NOT NULL,
			fetch_timeout_seconds INT NOT NULL DEFAULT 0, min_text_length INT NOT NULL DEFAULT 0,
			crawl_delay_ms INT NOT NULL DEFAULT 0, max_response_kb INT NOT NULL DEFAULT 0,
			prioritize_unindexed BOOLEAN NOT NULL DEFAULT false, recurring BOOLEAN NOT NULL DEFAULT true, max_runs INT NOT NULL DEFAULT 0, run_count INT NOT NULL DEFAULT 0, renderer VARCHAR(32) NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL DEFAULT true, in_progress BOOLEAN NOT NULL DEFAULT false, job_id VARCHAR(64) NOT NULL DEFAULT '', last_run_at VARCHAR(64),
			next_run_at VARCHAR(64) NOT NULL, created_at VARCHAR(64) NOT NULL
		) ENGINE=InnoDB`,
		`CREATE TABLE IF NOT EXISTS embedding_http_endpoints (
			id VARCHAR(20) PRIMARY KEY, name VARCHAR(255) NOT NULL, base_url TEXT NOT NULL,
			api_key TEXT NOT NULL, model VARCHAR(255) NOT NULL,
			dimensions INT NOT NULL, rate_limit_per_second DOUBLE NOT NULL DEFAULT 0,
			enabled BOOLEAN NOT NULL DEFAULT true,
			chunk_size_tokens INT NOT NULL DEFAULT 0, tokenize_url TEXT NOT NULL DEFAULT '',
			created_at VARCHAR(64) NOT NULL
		) ENGINE=InnoDB`,
		// See the sqlite dialect's chat_endpoint comment: a single sentinel
		// row (id = chatEndpointRowID), upserted in place, not a growing
		// table.
		`CREATE TABLE IF NOT EXISTS chat_endpoint (
			id VARCHAR(20) PRIMARY KEY, base_url TEXT NOT NULL,
			api_key TEXT NOT NULL, model VARCHAR(255) NOT NULL,
			enabled BOOLEAN NOT NULL DEFAULT false, rag_enabled BOOLEAN NOT NULL DEFAULT false,
			rag_result_count INT NOT NULL DEFAULT 0,
			max_context_tokens INT NOT NULL DEFAULT 0,
			web_search_enabled BOOLEAN NOT NULL DEFAULT false,
			web_search_base_url TEXT NOT NULL,
			web_search_result_count INT NOT NULL DEFAULT 20,
			system_prompt TEXT NOT NULL,
			default_agent_id TEXT NOT NULL,
			completion_timeout_seconds INT NOT NULL DEFAULT 0,
			temperature DOUBLE NULL, top_p DOUBLE NULL, top_k INT NULL, max_output_tokens INT NULL,
			thinking_supported BOOLEAN NOT NULL DEFAULT false, thinking_default BOOLEAN NOT NULL DEFAULT false,
			updated_at VARCHAR(64) NOT NULL
		) ENGINE=InnoDB`,
		// See the sqlite dialect's chat_vision_settings comment.
		`CREATE TABLE IF NOT EXISTS chat_vision_settings (
			id VARCHAR(20) PRIMARY KEY,
			similarity_enabled BOOLEAN NOT NULL DEFAULT false,
			similarity_provider_id VARCHAR(20) NOT NULL DEFAULT '',
			caption_enabled BOOLEAN NOT NULL DEFAULT false,
			caption_base_url TEXT NOT NULL,
			caption_api_key TEXT NOT NULL,
			caption_model VARCHAR(255) NOT NULL,
			updated_at VARCHAR(64) NOT NULL
		) ENGINE=InnoDB`,
		// See the sqlite dialect's chat_audio_settings comment.
		`CREATE TABLE IF NOT EXISTS chat_audio_settings (
			id VARCHAR(20) PRIMARY KEY,
			transcribe_enabled BOOLEAN NOT NULL DEFAULT false,
			transcribe_base_url TEXT NOT NULL,
			transcribe_api_key TEXT NOT NULL,
			transcribe_model VARCHAR(255) NOT NULL,
			updated_at VARCHAR(64) NOT NULL
		) ENGINE=InnoDB`,
		// See the sqlite dialect's gpu_mode_settings comment.
		`CREATE TABLE IF NOT EXISTS gpu_mode_settings (
			id VARCHAR(20) PRIMARY KEY,
			enabled BOOLEAN NOT NULL DEFAULT false,
			control_base_url TEXT NOT NULL,
			control_api_key TEXT NOT NULL,
			switch_timeout_seconds INT NOT NULL DEFAULT 0,
			idle_revert_minutes INT NOT NULL DEFAULT 0,
			updated_at VARCHAR(64) NOT NULL
		) ENGINE=InnoDB`,
		// See the sqlite dialect's chat_active_model comment.
		`CREATE TABLE IF NOT EXISTS chat_active_model (
			id VARCHAR(20) PRIMARY KEY,
			model_id VARCHAR(20) NOT NULL DEFAULT '',
			target_id VARCHAR(20) NOT NULL DEFAULT '',
			switching_since VARCHAR(64) NOT NULL DEFAULT '',
			last_error TEXT NOT NULL,
			last_error_at VARCHAR(64) NOT NULL DEFAULT '',
			updated_at VARCHAR(64) NOT NULL
		) ENGINE=InnoDB`,
		// See the sqlite dialect's mcp_servers comment.
		`CREATE TABLE IF NOT EXISTS mcp_servers (
			id VARCHAR(20) PRIMARY KEY, name VARCHAR(255) NOT NULL, transport VARCHAR(20) NOT NULL,
			command TEXT NOT NULL, args TEXT NOT NULL, base_url TEXT NOT NULL, api_key TEXT NOT NULL,
			enabled BOOLEAN NOT NULL DEFAULT true, prompt TEXT NOT NULL,
			require_approval BOOLEAN NOT NULL DEFAULT false
		) ENGINE=InnoDB`,
		// See the sqlite dialect's own agents table comment.
		`CREATE TABLE IF NOT EXISTS agents (
			id VARCHAR(20) PRIMARY KEY, name VARCHAR(255) NOT NULL, description TEXT NOT NULL,
			system_prompt TEXT NOT NULL, mcp_server_ids TEXT NOT NULL,
			enabled BOOLEAN NOT NULL DEFAULT true
		) ENGINE=InnoDB`,
		// See the sqlite dialect's chat_models comment.
		`CREATE TABLE IF NOT EXISTS chat_models (
			id VARCHAR(20) PRIMARY KEY, name VARCHAR(255) NOT NULL, model VARCHAR(255) NOT NULL,
			enabled BOOLEAN NOT NULL DEFAULT true, sort_order INT NOT NULL DEFAULT 0,
			max_context_tokens INT NOT NULL DEFAULT 0,
			completion_timeout_seconds INT NOT NULL DEFAULT 0,
			system_prompt_addition TEXT NOT NULL,
			temperature DOUBLE NULL, top_p DOUBLE NULL, top_k INT NULL, max_output_tokens INT NULL,
			thinking_supported BOOLEAN NOT NULL DEFAULT false, thinking_default BOOLEAN NOT NULL DEFAULT false
		) ENGINE=InnoDB`,
		// See the sqlite dialect's content_dedup_lock comment.
		`CREATE TABLE IF NOT EXISTS content_dedup_lock (
			id INT PRIMARY KEY, in_progress BOOLEAN NOT NULL DEFAULT false
		) ENGINE=InnoDB`,
		// See the sqlite dialect's pagerank_lock comment.
		`CREATE TABLE IF NOT EXISTS pagerank_lock (
			id INT PRIMARY KEY, in_progress BOOLEAN NOT NULL DEFAULT false
		) ENGINE=InnoDB`,
		`CREATE TABLE IF NOT EXISTS crawl_jobs (
			id VARCHAR(64) PRIMARY KEY, request LONGTEXT NOT NULL, status VARCHAR(32) NOT NULL,
			pages_crawled INT NOT NULL DEFAULT 0, error TEXT NOT NULL,
			created_at VARCHAR(64) NOT NULL, started_at VARCHAR(64), finished_at VARCHAR(64)
		) ENGINE=InnoDB`,
		`CREATE INDEX idx_crawl_jobs_created_at ON crawl_jobs(created_at)`,
		`CREATE TABLE IF NOT EXISTS crawl_job_pages (
			id BIGINT AUTO_INCREMENT PRIMARY KEY,
			job_id VARCHAR(64) NOT NULL, url TEXT NOT NULL, status VARCHAR(32) NOT NULL,
			title TEXT NOT NULL, error TEXT NOT NULL, doc_length INT NOT NULL DEFAULT 0,
			links_found INT NOT NULL DEFAULT 0, duration_ms BIGINT NOT NULL DEFAULT 0,
			fetched_at VARCHAR(64) NOT NULL,
			FOREIGN KEY (job_id) REFERENCES crawl_jobs(id) ON DELETE CASCADE
		) ENGINE=InnoDB`,
		`CREATE INDEX idx_crawl_job_pages_job_id ON crawl_job_pages(job_id)`,
		// See the sqlite dialect's document_jobs comment.
		`CREATE TABLE IF NOT EXISTS document_jobs (
			id VARCHAR(64) PRIMARY KEY, filename VARCHAR(255) NOT NULL, content_type VARCHAR(255) NOT NULL DEFAULT '',
			size INT NOT NULL DEFAULT 0, data LONGBLOB NOT NULL,
			source VARCHAR(16) NOT NULL DEFAULT 'upload', index_vocabulary BOOLEAN NOT NULL DEFAULT true,
			status VARCHAR(32) NOT NULL, error TEXT NOT NULL, doc_id VARCHAR(64) NOT NULL DEFAULT '',
			created_at VARCHAR(64) NOT NULL, started_at VARCHAR(64), finished_at VARCHAR(64)
		) ENGINE=InnoDB`,
		`CREATE INDEX idx_document_jobs_created_at ON document_jobs(created_at)`,
		`CREATE TABLE IF NOT EXISTS sessions (
			token VARCHAR(64) PRIMARY KEY, expires_at VARCHAR(64) NOT NULL,
			role VARCHAR(16) NOT NULL DEFAULT 'admin', user_id VARCHAR(20) NOT NULL DEFAULT ''
		) ENGINE=InnoDB`,
		`CREATE INDEX idx_sessions_expires_at ON sessions(expires_at)`,
		// See the sqlite dialect's users comment.
		`CREATE TABLE IF NOT EXISTS users (
			id VARCHAR(20) PRIMARY KEY, username VARCHAR(255) NOT NULL UNIQUE,
			password_hash VARCHAR(255) NOT NULL, is_admin BOOLEAN NOT NULL DEFAULT false,
			custom_prompt TEXT NOT NULL DEFAULT '',
			created_at VARCHAR(64) NOT NULL, updated_at VARCHAR(64) NOT NULL
		) ENGINE=InnoDB`,
		// See the sqlite dialect's user_mcp_servers comment.
		`CREATE TABLE IF NOT EXISTS user_mcp_servers (
			user_id VARCHAR(20) NOT NULL, id VARCHAR(20) NOT NULL, name VARCHAR(255) NOT NULL,
			transport VARCHAR(20) NOT NULL DEFAULT 'http',
			command TEXT NOT NULL, args TEXT NOT NULL, base_url TEXT NOT NULL, api_key TEXT NOT NULL,
			enabled BOOLEAN NOT NULL DEFAULT true, prompt TEXT NOT NULL,
			require_approval BOOLEAN NOT NULL DEFAULT false,
			kind VARCHAR(20) NOT NULL DEFAULT 'direct',
			PRIMARY KEY (user_id, id),
			FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
		) ENGINE=InnoDB`,
		// See the sqlite dialect's chats comment. id is VARCHAR(32) (a
		// 16-byte random token, hex-encoded), like uploaded_files.id.
		`CREATE TABLE IF NOT EXISTS chats (
			id VARCHAR(32) NOT NULL, user_id VARCHAR(20) NOT NULL,
			title VARCHAR(255) NOT NULL, agent_id VARCHAR(20) NOT NULL DEFAULT '',
			history LONGTEXT NOT NULL,
			thinking BOOLEAN NULL, sampling TEXT NULL, last_token_usage TEXT NULL,
			web_search BOOLEAN NOT NULL DEFAULT true, tool_settings TEXT NULL,
			created_at VARCHAR(64) NOT NULL, updated_at VARCHAR(64) NOT NULL,
			PRIMARY KEY (id),
			FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
		) ENGINE=InnoDB`,
		`CREATE INDEX idx_chats_user_id ON chats(user_id)`,
		// See the sqlite dialect's uploaded_files comment. id is
		// VARCHAR(32) (16-byte random token, hex-encoded), unlike other
		// VARCHAR(20) slug-derived ids. chat_id is NULLable (see that
		// comment for why).
		`CREATE TABLE IF NOT EXISTS uploaded_files (
			id VARCHAR(32) NOT NULL, user_id VARCHAR(20) NOT NULL, chat_id VARCHAR(32),
			filename VARCHAR(255) NOT NULL, content_type VARCHAR(255) NOT NULL DEFAULT '',
			size INT NOT NULL DEFAULT 0, data LONGBLOB NOT NULL,
			created_at VARCHAR(64) NOT NULL,
			PRIMARY KEY (id),
			FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
			FOREIGN KEY (chat_id) REFERENCES chats(id) ON DELETE CASCADE
		) ENGINE=InnoDB`,
		// idx_uploaded_files_chat_id is deliberately NOT listed here --
		// see ensureUploadedFilesChatIDIndex's own doc comment.
		`CREATE INDEX idx_uploaded_files_user_id ON uploaded_files(user_id)`,
	}
}

type postgresDialect struct{}

func (postgresDialect) Name() string { return "postgres" }
func (postgresDialect) Placeholder(pos int) string {
	return "$" + strconv.Itoa(pos)
}
func (postgresDialect) UpsertDocumentSQL() string {
	return `INSERT INTO documents (id, url, title, text, doc_length, embedding, norm_embedding, pagerank, host, version, crawled_at, content_hash, simhash, tokenizer_version, index_vocabulary, path_key)
	        VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
	        ON CONFLICT (id) DO UPDATE SET
	          url=EXCLUDED.url, title=EXCLUDED.title, text=EXCLUDED.text,
	          doc_length=EXCLUDED.doc_length, embedding=EXCLUDED.embedding,
	          norm_embedding=EXCLUDED.norm_embedding, pagerank=EXCLUDED.pagerank,
	          host=EXCLUDED.host, version=EXCLUDED.version, crawled_at=EXCLUDED.crawled_at,
	          content_hash=EXCLUDED.content_hash, simhash=EXCLUDED.simhash,
	          tokenizer_version=EXCLUDED.tokenizer_version, index_vocabulary=EXCLUDED.index_vocabulary,
	          path_key=EXCLUDED.path_key`
}

// RowLockSuffix: see Dialect.RowLockSuffix.
func (postgresDialect) RowLockSuffix() string { return " FOR UPDATE" }
func (postgresDialect) UpsertDocumentEmbeddingSQL() string {
	return `INSERT INTO document_embeddings (doc_id, provider, embedding, norm_embedding) VALUES ($1, $2, $3, $4)
	        ON CONFLICT (doc_id, provider) DO UPDATE SET
	          embedding=EXCLUDED.embedding, norm_embedding=EXCLUDED.norm_embedding`
}
func (postgresDialect) UpsertSettingSQL() string {
	return `INSERT INTO app_settings (setting_key, value, updated_at) VALUES ($1, $2, $3)
	        ON CONFLICT (setting_key) DO UPDATE SET value=EXCLUDED.value, updated_at=EXCLUDED.updated_at`
}
func (postgresDialect) UpsertDocumentAliasSQL() string {
	return `INSERT INTO document_aliases (alias_url, canonical_id, reason, created_at, host) VALUES ($1, $2, $3, $4, $5)
	        ON CONFLICT (alias_url) DO UPDATE SET
	          canonical_id=EXCLUDED.canonical_id, reason=EXCLUDED.reason, created_at=EXCLUDED.created_at, host=EXCLUDED.host`
}
func (postgresDialect) UpsertChatEndpointSQL() string {
	return `INSERT INTO chat_endpoint (id, base_url, api_key, model, enabled, rag_enabled, rag_result_count, max_context_tokens, web_search_enabled, web_search_base_url, web_search_result_count, system_prompt, default_agent_id, completion_timeout_seconds, temperature, top_p, top_k, max_output_tokens, thinking_supported, thinking_default, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21)
	        ON CONFLICT (id) DO UPDATE SET
	          base_url=EXCLUDED.base_url, api_key=EXCLUDED.api_key, model=EXCLUDED.model,
	          enabled=EXCLUDED.enabled, rag_enabled=EXCLUDED.rag_enabled,
	          rag_result_count=EXCLUDED.rag_result_count, max_context_tokens=EXCLUDED.max_context_tokens,
	          web_search_enabled=EXCLUDED.web_search_enabled, web_search_base_url=EXCLUDED.web_search_base_url,
	          web_search_result_count=EXCLUDED.web_search_result_count,
	          system_prompt=EXCLUDED.system_prompt,
	          default_agent_id=EXCLUDED.default_agent_id,
	          completion_timeout_seconds=EXCLUDED.completion_timeout_seconds, temperature=EXCLUDED.temperature, top_p=EXCLUDED.top_p,
	          top_k=EXCLUDED.top_k, max_output_tokens=EXCLUDED.max_output_tokens,
	          thinking_supported=EXCLUDED.thinking_supported, thinking_default=EXCLUDED.thinking_default,
	          updated_at=EXCLUDED.updated_at`
}
func (postgresDialect) UpsertChatVisionSettingsSQL() string {
	return `INSERT INTO chat_vision_settings (id, similarity_enabled, similarity_provider_id, caption_enabled, caption_base_url, caption_api_key, caption_model, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
	        ON CONFLICT (id) DO UPDATE SET
	          similarity_enabled=EXCLUDED.similarity_enabled, similarity_provider_id=EXCLUDED.similarity_provider_id,
	          caption_enabled=EXCLUDED.caption_enabled, caption_base_url=EXCLUDED.caption_base_url,
	          caption_api_key=EXCLUDED.caption_api_key, caption_model=EXCLUDED.caption_model,
	          updated_at=EXCLUDED.updated_at`
}
func (postgresDialect) UpsertChatAudioSettingsSQL() string {
	return `INSERT INTO chat_audio_settings (id, transcribe_enabled, transcribe_base_url, transcribe_api_key, transcribe_model, updated_at) VALUES ($1, $2, $3, $4, $5, $6)
	        ON CONFLICT (id) DO UPDATE SET
	          transcribe_enabled=EXCLUDED.transcribe_enabled,
	          transcribe_base_url=EXCLUDED.transcribe_base_url,
	          transcribe_api_key=EXCLUDED.transcribe_api_key,
	          transcribe_model=EXCLUDED.transcribe_model,
	          updated_at=EXCLUDED.updated_at`
}
func (postgresDialect) UpsertGPUModeSettingsSQL() string {
	return `INSERT INTO gpu_mode_settings (id, enabled, control_base_url, control_api_key, switch_timeout_seconds, updated_at) VALUES ($1, $2, $3, $4, $5, $6)
	        ON CONFLICT (id) DO UPDATE SET
	          enabled=EXCLUDED.enabled, control_base_url=EXCLUDED.control_base_url,
	          control_api_key=EXCLUDED.control_api_key, switch_timeout_seconds=EXCLUDED.switch_timeout_seconds,
	          updated_at=EXCLUDED.updated_at`
}
func (postgresDialect) UpsertActiveChatModelSQL() string {
	return `INSERT INTO chat_active_model (id, model_id, target_id, switching_since, last_error, last_error_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $7)
	        ON CONFLICT (id) DO UPDATE SET
	          model_id=EXCLUDED.model_id, target_id=EXCLUDED.target_id,
	          switching_since=EXCLUDED.switching_since, last_error=EXCLUDED.last_error,
	          last_error_at=EXCLUDED.last_error_at, updated_at=EXCLUDED.updated_at`
}
func (postgresDialect) SeedContentDedupLockSQL() string {
	return `INSERT INTO content_dedup_lock (id, in_progress) VALUES (1, false) ON CONFLICT (id) DO NOTHING`
}
func (postgresDialect) SeedPageRankLockSQL() string {
	return `INSERT INTO pagerank_lock (id, in_progress) VALUES (1, false) ON CONFLICT (id) DO NOTHING`
}
func (postgresDialect) CreateSchemaSQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS documents (
			id TEXT PRIMARY KEY, url TEXT NOT NULL, title TEXT, text TEXT,
			doc_length INT NOT NULL, embedding BYTEA NOT NULL,
			norm_embedding DOUBLE PRECISION NOT NULL DEFAULT 0,
			pagerank DOUBLE PRECISION NOT NULL DEFAULT 0,
			host TEXT NOT NULL DEFAULT '', version INT NOT NULL DEFAULT 1,
			crawled_at TEXT NOT NULL DEFAULT '',
			content_hash TEXT NOT NULL DEFAULT '', simhash TEXT NOT NULL DEFAULT '',
			tokenizer_version INT NOT NULL DEFAULT 1, index_vocabulary BOOLEAN NOT NULL DEFAULT true,
			path_key TEXT NOT NULL DEFAULT ''
		)`,
		// See the sqlite dialect's idx_documents_url comment.
		`CREATE INDEX IF NOT EXISTS idx_documents_url ON documents(url)`,
		// idx_documents_path_key is NOT created here -- see the sqlite dialect's
		// own comment on its (likewise absent) index statement.
		`CREATE TABLE IF NOT EXISTS postings (
			term TEXT NOT NULL, doc_id TEXT NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
			term_freq INT NOT NULL, PRIMARY KEY (term, doc_id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_postings_term ON postings(term)`,
		// See the sqlite dialect's idx_postings_doc_id comment: doc_id is
		// only the trailing column of postings' primary key, so a
		// per-document DELETE can't seek it directly without this index.
		`CREATE INDEX IF NOT EXISTS idx_postings_doc_id ON postings(doc_id)`,
		`CREATE TABLE IF NOT EXISTS document_aliases (
			alias_url TEXT PRIMARY KEY, canonical_id TEXT NOT NULL,
			reason TEXT NOT NULL, created_at TEXT NOT NULL, host TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS idx_document_aliases_canonical_id ON document_aliases(canonical_id)`,
		`CREATE TABLE IF NOT EXISTS document_versions (
			doc_id TEXT NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
			version INT NOT NULL, title TEXT, text TEXT,
			doc_length INT NOT NULL, crawled_at TEXT NOT NULL,
			PRIMARY KEY (doc_id, version)
		)`,
		`CREATE TABLE IF NOT EXISTS document_embeddings (
			doc_id TEXT NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
			provider TEXT NOT NULL, embedding BYTEA NOT NULL,
			norm_embedding DOUBLE PRECISION NOT NULL DEFAULT 0,
			PRIMARY KEY (doc_id, provider)
		)`,
		`CREATE TABLE IF NOT EXISTS links (
			from_id TEXT NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
			to_url TEXT NOT NULL, to_host TEXT NOT NULL,
			PRIMARY KEY (from_id, to_url)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_links_to_url ON links(to_url)`,
		`CREATE TABLE IF NOT EXISTS app_settings (
			setting_key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS scheduled_crawls (
			id TEXT PRIMARY KEY, seed_urls TEXT NOT NULL, max_pages INT NOT NULL,
			respect_robots BOOLEAN, user_agent TEXT,
			cookie TEXT NOT NULL DEFAULT '', basic_auth_user TEXT NOT NULL DEFAULT '', basic_auth_pass TEXT NOT NULL DEFAULT '',
			link_scope TEXT NOT NULL DEFAULT '',
			allowed_domains TEXT NOT NULL DEFAULT '[]', blocked_domains TEXT NOT NULL DEFAULT '[]', follow_indexed_domains BOOLEAN NOT NULL DEFAULT false,
			use_sitemap BOOLEAN, interval_minutes INT NOT NULL,
			fetch_timeout_seconds INT NOT NULL DEFAULT 0, min_text_length INT NOT NULL DEFAULT 0,
			crawl_delay_ms INT NOT NULL DEFAULT 0, max_response_kb INT NOT NULL DEFAULT 0,
			prioritize_unindexed BOOLEAN NOT NULL DEFAULT false, recurring BOOLEAN NOT NULL DEFAULT true, max_runs INTEGER NOT NULL DEFAULT 0, run_count INTEGER NOT NULL DEFAULT 0, renderer TEXT NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL DEFAULT true, in_progress BOOLEAN NOT NULL DEFAULT false, job_id TEXT NOT NULL DEFAULT '', last_run_at TEXT,
			next_run_at TEXT NOT NULL, created_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS embedding_http_endpoints (
			id TEXT PRIMARY KEY, name TEXT NOT NULL, base_url TEXT NOT NULL,
			api_key TEXT NOT NULL DEFAULT '', model TEXT NOT NULL,
			dimensions INT NOT NULL, rate_limit_per_second DOUBLE PRECISION NOT NULL DEFAULT 0,
			enabled BOOLEAN NOT NULL DEFAULT true,
			chunk_size_tokens INT NOT NULL DEFAULT 0, tokenize_url TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		)`,
		// See the sqlite dialect's chat_endpoint comment: a single sentinel
		// row (id = chatEndpointRowID), upserted in place, not a growing
		// table.
		`CREATE TABLE IF NOT EXISTS chat_endpoint (
			id TEXT PRIMARY KEY, base_url TEXT NOT NULL,
			api_key TEXT NOT NULL DEFAULT '', model TEXT NOT NULL,
			enabled BOOLEAN NOT NULL DEFAULT false, rag_enabled BOOLEAN NOT NULL DEFAULT false,
			rag_result_count INT NOT NULL DEFAULT 0,
			max_context_tokens INT NOT NULL DEFAULT 0,
			web_search_enabled BOOLEAN NOT NULL DEFAULT false,
			web_search_base_url TEXT NOT NULL DEFAULT '',
			web_search_result_count INT NOT NULL DEFAULT 20,
			system_prompt TEXT NOT NULL DEFAULT '',
			default_agent_id TEXT NOT NULL DEFAULT '',
			completion_timeout_seconds INT NOT NULL DEFAULT 0,
			temperature DOUBLE PRECISION, top_p DOUBLE PRECISION, top_k INT, max_output_tokens INT,
			thinking_supported BOOLEAN NOT NULL DEFAULT false, thinking_default BOOLEAN NOT NULL DEFAULT false,
			updated_at TEXT NOT NULL
		)`,
		// See the sqlite dialect's chat_vision_settings comment.
		`CREATE TABLE IF NOT EXISTS chat_vision_settings (
			id TEXT PRIMARY KEY,
			similarity_enabled BOOLEAN NOT NULL DEFAULT false,
			similarity_provider_id TEXT NOT NULL DEFAULT '',
			caption_enabled BOOLEAN NOT NULL DEFAULT false,
			caption_base_url TEXT NOT NULL DEFAULT '',
			caption_api_key TEXT NOT NULL DEFAULT '',
			caption_model TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL
		)`,
		// See the sqlite dialect's chat_audio_settings comment.
		`CREATE TABLE IF NOT EXISTS chat_audio_settings (
			id TEXT PRIMARY KEY,
			transcribe_enabled BOOLEAN NOT NULL DEFAULT false,
			transcribe_base_url TEXT NOT NULL DEFAULT '',
			transcribe_api_key TEXT NOT NULL DEFAULT '',
			transcribe_model TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL
		)`,
		// See the sqlite dialect's gpu_mode_settings comment.
		`CREATE TABLE IF NOT EXISTS gpu_mode_settings (
			id TEXT PRIMARY KEY,
			enabled BOOLEAN NOT NULL DEFAULT false,
			control_base_url TEXT NOT NULL DEFAULT '',
			control_api_key TEXT NOT NULL DEFAULT '',
			switch_timeout_seconds INT NOT NULL DEFAULT 0,
			idle_revert_minutes INT NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL
		)`,
		// See the sqlite dialect's chat_active_model comment.
		`CREATE TABLE IF NOT EXISTS chat_active_model (
			id TEXT PRIMARY KEY,
			model_id TEXT NOT NULL DEFAULT '',
			target_id TEXT NOT NULL DEFAULT '',
			switching_since TEXT NOT NULL DEFAULT '',
			last_error TEXT NOT NULL DEFAULT '',
			last_error_at TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL
		)`,
		// See the sqlite dialect's mcp_servers comment.
		`CREATE TABLE IF NOT EXISTS mcp_servers (
			id TEXT PRIMARY KEY, name TEXT NOT NULL, transport TEXT NOT NULL,
			command TEXT NOT NULL DEFAULT '', args TEXT NOT NULL DEFAULT '[]',
			base_url TEXT NOT NULL DEFAULT '', api_key TEXT NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL DEFAULT true, prompt TEXT NOT NULL DEFAULT '',
			require_approval BOOLEAN NOT NULL DEFAULT false
		)`,
		// See the sqlite dialect's own agents table comment.
		`CREATE TABLE IF NOT EXISTS agents (
			id TEXT PRIMARY KEY, name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '',
			system_prompt TEXT NOT NULL DEFAULT '', mcp_server_ids TEXT NOT NULL DEFAULT '[]',
			enabled BOOLEAN NOT NULL DEFAULT true
		)`,
		// See the sqlite dialect's chat_models comment.
		`CREATE TABLE IF NOT EXISTS chat_models (
			id TEXT PRIMARY KEY, name TEXT NOT NULL, model TEXT NOT NULL,
			enabled BOOLEAN NOT NULL DEFAULT true, sort_order INT NOT NULL DEFAULT 0,
			max_context_tokens INT NOT NULL DEFAULT 0,
			completion_timeout_seconds INT NOT NULL DEFAULT 0,
			system_prompt_addition TEXT NOT NULL DEFAULT '',
			temperature DOUBLE PRECISION, top_p DOUBLE PRECISION, top_k INT, max_output_tokens INT,
			thinking_supported BOOLEAN NOT NULL DEFAULT false, thinking_default BOOLEAN NOT NULL DEFAULT false
		)`,
		// See the sqlite dialect's content_dedup_lock comment.
		`CREATE TABLE IF NOT EXISTS content_dedup_lock (
			id INT PRIMARY KEY, in_progress BOOLEAN NOT NULL DEFAULT false
		)`,
		// See the sqlite dialect's pagerank_lock comment.
		`CREATE TABLE IF NOT EXISTS pagerank_lock (
			id INT PRIMARY KEY, in_progress BOOLEAN NOT NULL DEFAULT false
		)`,
		`CREATE TABLE IF NOT EXISTS crawl_jobs (
			id TEXT PRIMARY KEY, request TEXT NOT NULL, status TEXT NOT NULL,
			pages_crawled INT NOT NULL DEFAULT 0, error TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL, started_at TEXT, finished_at TEXT
		)`,
		`CREATE INDEX IF NOT EXISTS idx_crawl_jobs_created_at ON crawl_jobs(created_at)`,
		`CREATE TABLE IF NOT EXISTS crawl_job_pages (
			id BIGSERIAL PRIMARY KEY,
			job_id TEXT NOT NULL REFERENCES crawl_jobs(id) ON DELETE CASCADE,
			url TEXT NOT NULL, status TEXT NOT NULL, title TEXT NOT NULL DEFAULT '',
			error TEXT NOT NULL DEFAULT '', doc_length INT NOT NULL DEFAULT 0,
			links_found INT NOT NULL DEFAULT 0, duration_ms BIGINT NOT NULL DEFAULT 0,
			fetched_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_crawl_job_pages_job_id ON crawl_job_pages(job_id)`,
		// See the sqlite dialect's document_jobs comment.
		`CREATE TABLE IF NOT EXISTS document_jobs (
			id TEXT PRIMARY KEY, filename TEXT NOT NULL, content_type TEXT NOT NULL DEFAULT '',
			size INT NOT NULL DEFAULT 0, data BYTEA NOT NULL,
			source TEXT NOT NULL DEFAULT 'upload', index_vocabulary BOOLEAN NOT NULL DEFAULT true,
			status TEXT NOT NULL, error TEXT NOT NULL DEFAULT '', doc_id TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL, started_at TEXT, finished_at TEXT
		)`,
		`CREATE INDEX IF NOT EXISTS idx_document_jobs_created_at ON document_jobs(created_at)`,
		`CREATE TABLE IF NOT EXISTS sessions (
			token TEXT PRIMARY KEY, expires_at TEXT NOT NULL,
			role TEXT NOT NULL DEFAULT 'admin', user_id TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_expires_at ON sessions(expires_at)`,
		// See the sqlite dialect's users comment.
		`CREATE TABLE IF NOT EXISTS users (
			id TEXT PRIMARY KEY, username TEXT NOT NULL UNIQUE,
			password_hash TEXT NOT NULL, is_admin BOOLEAN NOT NULL DEFAULT false,
			custom_prompt TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL, updated_at TEXT NOT NULL
		)`,
		// See the sqlite dialect's user_mcp_servers comment.
		`CREATE TABLE IF NOT EXISTS user_mcp_servers (
			user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			id TEXT NOT NULL, name TEXT NOT NULL, transport TEXT NOT NULL DEFAULT 'http',
			command TEXT NOT NULL DEFAULT '', args TEXT NOT NULL DEFAULT '[]',
			base_url TEXT NOT NULL DEFAULT '', api_key TEXT NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL DEFAULT true, prompt TEXT NOT NULL DEFAULT '',
			require_approval BOOLEAN NOT NULL DEFAULT false,
			kind TEXT NOT NULL DEFAULT 'direct',
			PRIMARY KEY (user_id, id)
		)`,
		// See the sqlite dialect's chats comment.
		`CREATE TABLE IF NOT EXISTS chats (
			id TEXT PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			title TEXT NOT NULL, agent_id TEXT NOT NULL DEFAULT '',
			history TEXT NOT NULL DEFAULT '[]',
			thinking BOOLEAN NULL, sampling TEXT NULL, last_token_usage TEXT NULL,
			web_search BOOLEAN NOT NULL DEFAULT true, tool_settings TEXT NULL,
			created_at TEXT NOT NULL, updated_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_chats_user_id ON chats(user_id)`,
		// See the sqlite dialect's uploaded_files comment. chat_id is
		// NULLable (see that same comment for why).
		`CREATE TABLE IF NOT EXISTS uploaded_files (
			id TEXT PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			chat_id TEXT REFERENCES chats(id) ON DELETE CASCADE,
			filename TEXT NOT NULL, content_type TEXT NOT NULL DEFAULT '',
			size INT NOT NULL DEFAULT 0, data BYTEA NOT NULL,
			created_at TEXT NOT NULL
		)`,
		// idx_uploaded_files_chat_id is deliberately NOT listed here --
		// see ensureUploadedFilesChatIDIndex's own doc comment.
		`CREATE INDEX IF NOT EXISTS idx_uploaded_files_user_id ON uploaded_files(user_id)`,
	}
}

func NewDialect(driverName string) Dialect {
	switch driverName {
	case "mysql":
		return mysqlDialect{}
	case "postgres", "pgx":
		return postgresDialect{}
	default:
		return sqliteDialect{}
	}
}

package sqlrepo

import (
	"context"
	"testing"
)

// TestScanCrawlJob_CorruptRequestJSONSurfaces proves List/ListActive/Get all
// surface a corrupt stored crawl_jobs.request blob as a decode error from
// scanCrawlJob, rather than panicking or silently returning a zero-value
// request.
func TestScanCrawlJob_CorruptRequestJSONSurfaces(t *testing.T) {
	repo := newSessionInternalTestRepo(t)
	ctx := context.Background()
	insert := `INSERT INTO crawl_jobs (id, request, status, pages_crawled, error, created_at) VALUES ('j1', '{not json', 'queued', 0, '', '2026-01-01T00:00:00Z')`
	if _, err := repo.db.ExecContext(ctx, insert); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Get(ctx, "j1"); err == nil {
		t.Error("Get: expected the corrupt request JSON to surface as an error")
	}
	if _, err := repo.List(ctx); err == nil {
		t.Error("List: expected the corrupt request JSON to surface as an error")
	}
	if _, err := repo.ListActive(ctx); err == nil {
		t.Error("ListActive: expected the corrupt request JSON to surface as an error")
	}
}

// TestGet_CrawlJobPagesQueryFailureSurfaces covers Get's second query (crawl
// job pages) failing after the first (crawl job itself) succeeds -- dropping
// crawl_job_pages entirely forces exactly that, without touching crawl_jobs.
func TestGet_CrawlJobPagesQueryFailureSurfaces(t *testing.T) {
	repo := newSessionInternalTestRepo(t)
	ctx := context.Background()
	insert := `INSERT INTO crawl_jobs (id, request, status, pages_crawled, error, created_at) VALUES ('j1', '{}', 'queued', 0, '', '2026-01-01T00:00:00Z')`
	if _, err := repo.db.ExecContext(ctx, insert); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.db.ExecContext(ctx, `DROP TABLE crawl_job_pages`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Get(ctx, "j1"); err == nil {
		t.Error("expected the missing crawl_job_pages table to surface as an error")
	}
}

// TestGet_CrawlJobPageScanErrorSurfaces covers Get's crawl-job-pages scan
// error branch: a row present but whose numeric columns aren't numeric.
func TestGet_CrawlJobPageScanErrorSurfaces(t *testing.T) {
	repo := newSessionInternalTestRepo(t)
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO crawl_jobs (id, request, status, pages_crawled, error, created_at) VALUES ('j1', '{}', 'queued', 0, '', '2026-01-01T00:00:00Z')`,
		`DROP TABLE crawl_job_pages`,
		`CREATE TABLE crawl_job_pages (id INTEGER PRIMARY KEY, job_id TEXT, url TEXT, status TEXT, title TEXT, error TEXT, doc_length TEXT, links_found TEXT, duration_ms TEXT, fetched_at TEXT)`,
		`INSERT INTO crawl_job_pages (job_id, url, status, title, error, doc_length, links_found, duration_ms, fetched_at) VALUES ('j1', 'http://a', 'indexed', '', '', 'not-a-number', '0', '0', '2026-01-01T00:00:00Z')`,
	} {
		if _, err := repo.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := repo.Get(ctx, "j1"); err == nil {
		t.Error("expected the non-numeric doc_length to surface as a scan error")
	}
}

// TestScanMCPServer_CorruptArgsJSONSurfaces proves ListMCPServers/
// ListUserMCPServers surface a corrupt stored args blob as a decode error.
func TestScanMCPServer_CorruptArgsJSONSurfaces(t *testing.T) {
	repo := newSessionInternalTestRepo(t)
	ctx := context.Background()
	if _, err := repo.db.ExecContext(ctx, `INSERT INTO mcp_servers (id, name, transport, args) VALUES ('m1', 'M', 'stdio', '{not json')`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ListMCPServers(ctx); err == nil {
		t.Error("ListMCPServers: expected the corrupt args JSON to surface as an error")
	}

	if _, err := repo.db.ExecContext(ctx, `INSERT INTO user_mcp_servers (user_id, id, name, transport, args) VALUES ('u1', 'm2', 'M', 'stdio', '{not json')`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ListUserMCPServers(ctx, "u1"); err == nil {
		t.Error("ListUserMCPServers: expected the corrupt args JSON to surface as an error")
	}
}

// TestScanAgent_CorruptMCPServerIDsJSONSurfaces proves ListAgents surfaces a
// corrupt stored mcp_server_ids blob as a decode error.
func TestScanAgent_CorruptMCPServerIDsJSONSurfaces(t *testing.T) {
	repo := newSessionInternalTestRepo(t)
	ctx := context.Background()
	if _, err := repo.db.ExecContext(ctx, `INSERT INTO agents (id, name, mcp_server_ids) VALUES ('a1', 'A', '{not json')`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ListAgents(ctx); err == nil {
		t.Error("expected the corrupt mcp_server_ids JSON to surface as an error")
	}
}

// TestScanScheduledCrawl_CorruptSeedURLsJSONSurfaces proves
// ListScheduledCrawls surfaces a corrupt stored seed_urls blob as a decode
// error from scanScheduledCrawl.
func TestScanScheduledCrawl_CorruptSeedURLsJSONSurfaces(t *testing.T) {
	repo := newSessionInternalTestRepo(t)
	ctx := context.Background()
	insert := `INSERT INTO scheduled_crawls (id, seed_urls, max_pages, interval_minutes, next_run_at, created_at) VALUES ('s1', '{not json', 10, 30, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`
	if _, err := repo.db.ExecContext(ctx, insert); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ListScheduledCrawls(ctx); err == nil {
		t.Error("expected the corrupt seed_urls JSON to surface as an error")
	}
}

// TestListChatModels_ScanErrorOnNullEnabled is a corrected counterpart to
// TestListChatModels_ScanErrorOnNullColumn (session_internal_test.go): that
// test's replacement table is missing thinking_supported/thinking_default
// entirely, so ListChatModels' own SELECT fails before ever reaching
// rows.Scan -- this one keeps every column chatModelColumns expects but
// leaves enabled NULL, so it actually exercises the Scan-error branch
// itself (a NULL can't convert into the non-nullable bool field).
func TestListChatModels_ScanErrorOnNullEnabled(t *testing.T) {
	repo := newSessionInternalTestRepo(t)
	ctx := context.Background()
	for _, q := range []string{
		`DROP TABLE chat_models`,
		`CREATE TABLE chat_models (id TEXT, name TEXT, model TEXT, enabled BOOLEAN, sort_order INTEGER, max_context_tokens INTEGER, completion_timeout_seconds INTEGER, system_prompt_addition TEXT, temperature REAL, top_p REAL, top_k INTEGER, max_output_tokens INTEGER, thinking_supported BOOLEAN, thinking_default BOOLEAN)`,
		`INSERT INTO chat_models (id, name, model, sort_order, max_context_tokens, completion_timeout_seconds, system_prompt_addition, thinking_supported, thinking_default) VALUES ('m1', 'M', 'model-1', 0, 0, 0, '', false, false)`,
	} {
		if _, err := repo.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := repo.ListChatModels(ctx); err == nil {
		t.Error("expected a scan error for a NULL enabled column")
	}
}

// TestListUsers_ScanErrorOnNullIsAdmin covers ListUsers' scan-error branch:
// a NULL is_admin can't convert into the non-nullable bool field.
func TestListUsers_ScanErrorOnNullIsAdmin(t *testing.T) {
	repo := newSessionInternalTestRepo(t)
	ctx := context.Background()
	for _, q := range []string{
		`DROP TABLE users`,
		`CREATE TABLE users (id TEXT, username TEXT, password_hash TEXT, is_admin BOOLEAN, custom_prompt TEXT, created_at TEXT, updated_at TEXT)`,
		`INSERT INTO users (id, username, password_hash, custom_prompt, created_at, updated_at) VALUES ('u1', 'alice', 'hash', '', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
	} {
		if _, err := repo.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := repo.ListUsers(ctx); err == nil {
		t.Error("expected a scan error for a NULL is_admin column")
	}
}

// TestListFiles_ScanErrorOnNonNumericSize covers ListFiles'/
// ListFilesForChat's scan-error branch: a non-numeric size can't convert
// into the int64 field.
func TestListFiles_ScanErrorOnNonNumericSize(t *testing.T) {
	repo := newSessionInternalTestRepo(t)
	ctx := context.Background()
	for _, q := range []string{
		`DROP TABLE uploaded_files`,
		`CREATE TABLE uploaded_files (id TEXT PRIMARY KEY, user_id TEXT, chat_id TEXT, filename TEXT, content_type TEXT, size TEXT, data BLOB, created_at TEXT)`,
		`INSERT INTO uploaded_files (id, user_id, chat_id, filename, content_type, size, data, created_at) VALUES ('f1', 'u1', '', 'a.txt', 'text/plain', 'not-a-number', x'00', '2026-01-01T00:00:00Z')`,
	} {
		if _, err := repo.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := repo.ListFiles(ctx, "u1"); err == nil {
		t.Error("ListFiles: expected a scan error for a non-numeric size column")
	}
	if _, err := repo.ListFilesForChat(ctx, "u1", ""); err == nil {
		t.Error("ListFilesForChat: expected a scan error for a non-numeric size column")
	}
}

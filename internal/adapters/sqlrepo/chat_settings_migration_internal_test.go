package sqlrepo

import (
	"context"
	"errors"
	"testing"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

func TestChatSettingsMigrations_ErrorBranches(t *testing.T) {
	t.Run("closed database", testChatSettingsMigrationsClosedDatabase)

	// migrateChatEndpointColumns' own ALTER failure: chat_endpoint is no
	// longer part of the base schema (see CreateSchemaSQL), so a fresh test
	// repo never has one to DROP -- CREATE the view directly instead.
	// migrateChatModelColumns' failure still swaps the real table for a
	// bare view the same way every other migrate*Columns ALTER-failure
	// test in this package does.
	t.Run("alter failures", func(t *testing.T) {
		t.Run("chat_endpoint", testChatEndpointColumnsAlterFailure)
		t.Run("chat_models", testChatModelColumnsAlterFailure)
	})

	// chat_models_test.go's TestMigrateChatModelColumns_NoEndpointOrZeroBudgetLeavesRowsAtZero
	// ("no endpoint row/table" case) covers the "no chat_endpoint table at
	// all" backfill path -- a no-op, not an error, now that the table is no
	// longer part of the base schema (see tableExists's guard in
	// migrateChatModelColumns).
}

// testChatSettingsMigrationsClosedDatabase is
// TestChatSettingsMigrations_ErrorBranches' "closed database" case,
// extracted to keep that function's own cognitive complexity (go:S3776)
// down.
func testChatSettingsMigrationsClosedDatabase(t *testing.T) {
	ctx := context.Background()
	repo := newSessionInternalTestRepo(t)
	_ = repo.Close()
	if err := repo.migrateChatEndpointColumns(ctx); err == nil {
		t.Error("endpoint migration: expected an error from a closed database")
	}
	if err := repo.migrateChatModelColumns(ctx); err == nil {
		t.Error("model migration: expected an error from a closed database")
	}
	if err := repo.mergeChatEndpointIntoChatModels(ctx); err == nil {
		t.Error("merge: expected an error from a closed database")
	}
}

// testChatEndpointColumnsAlterFailure is the "alter failures"/"chat_endpoint"
// case, extracted the same way as its sibling above.
func testChatEndpointColumnsAlterFailure(t *testing.T) {
	ctx := context.Background()
	repo := newSessionInternalTestRepo(t)
	if _, err := repo.db.ExecContext(ctx, `CREATE VIEW chat_endpoint AS SELECT 'x' AS id`); err != nil {
		t.Fatal(err)
	}
	if err := repo.migrateChatEndpointColumns(ctx); err == nil {
		t.Error("expected the ALTER failure to surface")
	}
}

// testChatModelColumnsAlterFailure is the "alter failures"/"chat_models"
// case, extracted the same way as its siblings above.
func testChatModelColumnsAlterFailure(t *testing.T) {
	ctx := context.Background()
	repo := newSessionInternalTestRepo(t)
	for _, q := range []string{`DROP TABLE chat_models`, `CREATE VIEW chat_models AS SELECT 'x' AS id`} {
		if _, err := repo.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.migrateChatModelColumns(ctx); err == nil {
		t.Error("expected the ALTER failure to surface")
	}
}

// chatModelsModernViewSQL is a view carrying every column
// migrateChatModelColumns itself expects (so that migration sees them all
// present and no-ops cleanly), used to isolate
// mergeChatEndpointIntoChatModels' OWN new-column ALTER loop's failure from
// migrateChatModelColumns' -- a real table would let a plain ALTER TABLE ADD
// COLUMN succeed, so a view is needed to force the failure here too.
const chatModelsModernViewSQL = `CREATE VIEW chat_models AS SELECT
	'x' AS id, 'x' AS name, 'x' AS model, true AS enabled, 0 AS sort_order,
	0 AS max_context_tokens, 0 AS completion_timeout_seconds, '' AS system_prompt_addition,
	NULL AS temperature, NULL AS top_p, NULL AS top_k, NULL AS max_output_tokens,
	false AS thinking_supported, false AS thinking_default`

// TestMergeChatEndpointIntoChatModels_OwnColumnAlterFailureSurfaces proves
// mergeChatEndpointIntoChatModels' own new-column loop (is_default,
// base_url, ...) surfaces an ALTER failure distinctly from
// migrateChatModelColumns' own, earlier loop.
func TestMergeChatEndpointIntoChatModels_OwnColumnAlterFailureSurfaces(t *testing.T) {
	ctx := context.Background()
	repo := newSessionInternalTestRepo(t)
	for _, q := range []string{`DROP TABLE chat_models`, chatModelsModernViewSQL} {
		if _, err := repo.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.mergeChatEndpointIntoChatModels(ctx); err == nil {
		t.Error("expected the is_default/base_url/... ALTER failure to surface")
	}
}

// TestMergeChatEndpointIntoChatModels_NestedMigrateChatEndpointColumnsFailureSurfaces
// proves mergeChatEndpointIntoChatModels' own call into
// migrateChatEndpointColumns (reading a pre-existing legacy row) surfaces a
// failure from there too, not just from a direct call to that function.
func TestMergeChatEndpointIntoChatModels_NestedMigrateChatEndpointColumnsFailureSurfaces(t *testing.T) {
	ctx := context.Background()
	repo := newSessionInternalTestRepo(t)
	if _, err := repo.db.ExecContext(ctx, `CREATE VIEW chat_endpoint AS SELECT 'x' AS id`); err != nil {
		t.Fatal(err)
	}
	if err := repo.mergeChatEndpointIntoChatModels(ctx); err == nil {
		t.Error("expected the nested migrateChatEndpointColumns failure to surface")
	}
}

// TestPromoteChatEndpointRow_ClaimDeleteFailureSurfaces covers
// promoteChatEndpointRow's own claim-via-DELETE erroring outright (not just
// losing the race, see the next test) -- a BEFORE DELETE trigger that
// aborts simulates a real constraint/lock failure.
func TestPromoteChatEndpointRow_ClaimDeleteFailureSurfaces(t *testing.T) {
	ctx := context.Background()
	repo := newSessionInternalTestRepo(t)
	seedLegacyChatEndpointRowInternal(t, repo)
	if err := repo.migrateChatEndpointColumns(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.db.ExecContext(ctx, `CREATE TRIGGER abort_delete BEFORE DELETE ON chat_endpoint BEGIN SELECT RAISE(ABORT, 'nope'); END`); err != nil {
		t.Fatal(err)
	}
	if err := repo.promoteChatEndpointRow(ctx); err == nil {
		t.Error("expected the claim DELETE failure to surface")
	}
	// mergeChatEndpointIntoChatModels' own call site must see it too.
	if err := repo.mergeChatEndpointIntoChatModels(ctx); err == nil {
		t.Error("expected mergeChatEndpointIntoChatModels to surface promoteChatEndpointRow's error")
	}
}

// TestPromoteChatEndpointRow_LosesClaimRaceLeavesNothingPromoted covers the
// "another of search/admin/crawl already won the race" branch: a BEFORE
// DELETE trigger that silently skips the row (RAISE(IGNORE), the same
// device chats_test.go's own compare-and-set race test uses) makes the
// claim DELETE affect 0 rows while still succeeding, exactly what losing a
// real concurrent race to another process looks like from here.
func TestPromoteChatEndpointRow_LosesClaimRaceLeavesNothingPromoted(t *testing.T) {
	ctx := context.Background()
	repo := newSessionInternalTestRepo(t)
	seedLegacyChatEndpointRowInternal(t, repo)
	// promoteChatEndpointRow is normally only ever called after
	// migrateChatEndpointColumns already ensured every column it reads
	// exists (see mergeChatEndpointIntoChatModels) -- do that here too,
	// since this test calls it directly.
	if err := repo.migrateChatEndpointColumns(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.db.ExecContext(ctx, `CREATE TRIGGER skip_delete BEFORE DELETE ON chat_endpoint BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	if err := repo.promoteChatEndpointRow(ctx); err != nil {
		t.Fatalf("expected a clean no-op, got %v", err)
	}
	got, err := repo.ListChatModels(ctx)
	if err != nil || len(got) != 0 {
		t.Errorf("expected nothing promoted (another process already won), got %+v, %v", got, err)
	}
}

// TestPromoteChatEndpointRow_ReadFailureSurfaces covers the SELECT's own
// genuine error branch (distinct from sql.ErrNoRows): a stored
// max_context_tokens value that isn't numeric fails the int Scan outright
// (SQLite's dynamic typing happily stores it; database/sql's own
// string-to-int conversion is what then rejects it).
func TestPromoteChatEndpointRow_ReadFailureSurfaces(t *testing.T) {
	ctx := context.Background()
	repo := newSessionInternalTestRepo(t)
	if _, err := repo.db.ExecContext(ctx, legacyChatEndpointDDLInternal); err != nil {
		t.Fatal(err)
	}
	if err := repo.migrateChatEndpointColumns(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.db.ExecContext(ctx, `INSERT INTO chat_endpoint (id, base_url, api_key, model, enabled, rag_enabled, rag_result_count, max_context_tokens, updated_at)
		VALUES ('default', 'https://example.com/v1', 'sk-test', 'llama-3', true, true, 5, 'not-a-number', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if err := repo.promoteChatEndpointRow(ctx); err == nil {
		t.Error("expected the unreadable max_context_tokens value to surface as a Scan error")
	}
}

// TestPromoteChatEndpointRow_ActiveModelRewriteFailureSurfaces covers the
// final UPDATE chat_active_model's own error branch: the real table is
// replaced with a (non-updatable) view, so the UPDATE itself fails outright
// after the promoted row has already been successfully inserted.
func TestPromoteChatEndpointRow_ActiveModelRewriteFailureSurfaces(t *testing.T) {
	ctx := context.Background()
	repo := newSessionInternalTestRepo(t)
	seedLegacyChatEndpointRowInternal(t, repo)
	if err := repo.migrateChatEndpointColumns(ctx); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`DROP TABLE chat_active_model`,
		`CREATE VIEW chat_active_model AS SELECT 'default' AS id, '' AS model_id`,
	} {
		if _, err := repo.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.promoteChatEndpointRow(ctx); err == nil {
		t.Error("expected the active-model rewrite UPDATE against a view to fail")
	}
}

// TestPromoteChatEndpointRow_ExistingChatModelIDsFailureSurfaces covers the
// call site forwarding existingChatModelIDs' own error (already covered
// directly by TestChatModelDefaultMigrationHelpers_ClosedDatabaseErrorBranches,
// but that exercises existingChatModelIDs alone, not this specific call
// site inside promoteChatEndpointRow): the claim DELETE against
// chat_endpoint must still succeed, so only chat_models itself is broken
// (replaced with a view selecting no rows at all, which SQLite still lets
// `SELECT id FROM ...` run against -- so instead drop it outright, which a
// SELECT against a nonexistent table always fails).
func TestPromoteChatEndpointRow_ExistingChatModelIDsFailureSurfaces(t *testing.T) {
	ctx := context.Background()
	repo := newSessionInternalTestRepo(t)
	seedLegacyChatEndpointRowInternal(t, repo)
	if err := repo.migrateChatEndpointColumns(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.db.ExecContext(ctx, `DROP TABLE chat_models`); err != nil {
		t.Fatal(err)
	}
	if err := repo.promoteChatEndpointRow(ctx); err == nil {
		t.Error("expected existingChatModelIDs' own failure (chat_models dropped) to surface")
	}
}

// TestPromoteChatEndpointRow_MinChatModelPositionFailureSurfaces covers the
// call site forwarding minChatModelPosition's own error, distinct from the
// previous test: chat_models is replaced with a view exposing `id` (so
// existingChatModelIDs' own SELECT still succeeds) but not `sort_order`, so
// only minChatModelPosition's MIN(sort_order) query fails.
func TestPromoteChatEndpointRow_MinChatModelPositionFailureSurfaces(t *testing.T) {
	ctx := context.Background()
	repo := newSessionInternalTestRepo(t)
	seedLegacyChatEndpointRowInternal(t, repo)
	if err := repo.migrateChatEndpointColumns(ctx); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`DROP TABLE chat_models`,
		`CREATE VIEW chat_models AS SELECT 'x' AS id`,
	} {
		if _, err := repo.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.promoteChatEndpointRow(ctx); err == nil {
		t.Error("expected minChatModelPosition's own failure (no sort_order column) to surface")
	}
}

// TestMergeChatEndpointIntoChatModels_DropTableFailureSurfaces covers the
// final DROP TABLE IF EXISTS's own error branch: chat_endpoint is actually a
// VIEW (DROP TABLE cannot remove a view in SQLite), carrying every column
// migrateChatEndpointColumns/promoteChatEndpointRow expect so both of those
// succeed cleanly first (the view's WHERE 1=0 means promoteChatEndpointRow's
// SELECT finds no row to promote, same as "never configured").
func TestMergeChatEndpointIntoChatModels_DropTableFailureSurfaces(t *testing.T) {
	ctx := context.Background()
	repo := newSessionInternalTestRepo(t)
	viewSQL := `CREATE VIEW chat_endpoint AS SELECT
		'x' AS id, '' AS base_url, '' AS api_key, 'm' AS model, false AS enabled,
		false AS rag_enabled, 0 AS rag_result_count, 0 AS max_context_tokens,
		false AS web_search_enabled, '' AS web_search_base_url, 0 AS web_search_result_count,
		'' AS system_prompt, '' AS default_agent_id, 0 AS completion_timeout_seconds,
		NULL AS temperature, NULL AS top_p, NULL AS top_k, NULL AS max_output_tokens,
		false AS thinking_supported, false AS thinking_default, '2026-01-01T00:00:00Z' AS updated_at
		WHERE 1 = 0`
	if _, err := repo.db.ExecContext(ctx, viewSQL); err != nil {
		t.Fatal(err)
	}
	if err := repo.mergeChatEndpointIntoChatModels(ctx); err == nil {
		t.Error("expected DROP TABLE to fail against a view named chat_endpoint")
	}
}

// seedLegacyChatEndpointRowInternal is this file's own copy of
// chat_model_default_migration_test.go's seedLegacyChatEndpointRow, for a
// white-box test needing direct access to *Repository rather than a DSN to
// reopen -- the package boundary (sqlrepo vs sqlrepo_test) keeps the two
// from sharing one helper.
func seedLegacyChatEndpointRowInternal(t *testing.T, repo *Repository) {
	t.Helper()
	ctx := context.Background()
	if _, err := repo.db.ExecContext(ctx, legacyChatEndpointDDLInternal); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.db.ExecContext(ctx, `INSERT INTO chat_endpoint (id, base_url, api_key, model, enabled, rag_enabled, rag_result_count, updated_at)
		VALUES ('default', 'https://example.com/v1', 'sk-test', 'llama-3', true, true, 5, '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
}

// legacyChatEndpointDDLInternal mirrors chat_model_default_migration_test.go's
// legacyChatEndpointDDL (same oldest pre-migration shape).
const legacyChatEndpointDDLInternal = `CREATE TABLE chat_endpoint (
	id TEXT PRIMARY KEY, base_url TEXT NOT NULL,
	api_key TEXT NOT NULL DEFAULT '', model TEXT NOT NULL,
	enabled BOOLEAN NOT NULL DEFAULT false, rag_enabled BOOLEAN NOT NULL DEFAULT false,
	rag_result_count INTEGER NOT NULL DEFAULT 0,
	updated_at TEXT NOT NULL
)`

func TestMigrateChatColumns_ErrorBranches(t *testing.T) {
	t.Run("closed database", testMigrateChatColumnsClosedDatabase)
	t.Run("alter failures", testMigrateChatColumnsFirstAlterFailure)
	t.Run("second column alter fails", testMigrateChatColumnsSecondAlterFailure)
	t.Run("third column alter fails", testMigrateChatColumnsThirdAlterFailure)
}

// testMigrateChatColumnsClosedDatabase is
// TestMigrateChatColumns_ErrorBranches' "closed database" case, extracted
// to keep that function's own cognitive complexity (go:S3776) down.
func testMigrateChatColumnsClosedDatabase(t *testing.T) {
	repo := newSessionInternalTestRepo(t)
	_ = repo.Close()
	if err := repo.migrateChatColumns(context.Background()); err == nil {
		t.Error("expected an error from a closed database")
	}
}

// testMigrateChatColumnsFirstAlterFailure is the "alter failures" case,
// extracted the same way as its sibling above.
func testMigrateChatColumnsFirstAlterFailure(t *testing.T) {
	ctx := context.Background()
	repo := newSessionInternalTestRepo(t)
	for _, q := range []string{`DROP TABLE chats`, `CREATE VIEW chats AS SELECT 'x' AS id`} {
		if _, err := repo.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.migrateChatColumns(ctx); err == nil {
		t.Error("expected the ALTER failure to surface")
	}
}

// testMigrateChatColumnsSecondAlterFailure is the "second column alter
// fails" case: a table that already has "thinking" but not "sampling",
// via a view that lists thinking only -- extracted the same way as its
// siblings above.
func testMigrateChatColumnsSecondAlterFailure(t *testing.T) {
	ctx := context.Background()
	repo := newSessionInternalTestRepo(t)
	for _, q := range []string{`DROP TABLE chats`, `CREATE VIEW chats AS SELECT 'x' AS id, 1 AS thinking`} {
		if _, err := repo.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.migrateChatColumns(ctx); err == nil {
		t.Error("expected the sampling ALTER failure to surface")
	}
}

// testMigrateChatColumnsThirdAlterFailure is the "third column alter
// fails" case: a table that already has "thinking" and "sampling" but not
// "last_token_usage" -- same view trick, one column further, extracted the
// same way as its siblings above.
func testMigrateChatColumnsThirdAlterFailure(t *testing.T) {
	ctx := context.Background()
	repo := newSessionInternalTestRepo(t)
	for _, q := range []string{`DROP TABLE chats`, `CREATE VIEW chats AS SELECT 'x' AS id, 1 AS thinking, '' AS sampling`} {
		if _, err := repo.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.migrateChatColumns(ctx); err == nil {
		t.Error("expected the last_token_usage ALTER failure to surface")
	}
}

// TestMigrateChatColumns_AddsLastTokenUsageToPredatingTable covers a chats
// table that already has thinking/sampling (an older schema version) gaining
// last_token_usage via migrateChatColumns, same pattern as the existing
// thinking/sampling migration already covered by newSessionInternalTestRepo's
// own fresh-schema path.
func TestMigrateChatColumns_AddsLastTokenUsageToPredatingTable(t *testing.T) {
	ctx := context.Background()
	repo := newSessionInternalTestRepo(t)
	for _, q := range []string{
		`DROP TABLE chats`,
		`CREATE TABLE chats (id TEXT PRIMARY KEY, user_id TEXT NOT NULL, title TEXT NOT NULL DEFAULT '',
			agent_id TEXT NOT NULL DEFAULT '', history TEXT NOT NULL DEFAULT '[]',
			thinking BOOLEAN NULL, sampling TEXT NULL,
			created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
	} {
		if _, err := repo.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.migrateChatColumns(ctx); err != nil {
		t.Fatalf("migrateChatColumns: %v", err)
	}
	cols, err := repo.existingColumns(ctx, "chats")
	if err != nil {
		t.Fatal(err)
	}
	if !cols["last_token_usage"] {
		t.Errorf("expected last_token_usage to be added, got columns %v", cols)
	}
}

func TestMigrateChatModelColumns_ThinkingBackfillFailureSurfaces(t *testing.T) {
	ctx := context.Background()
	repo := newSessionInternalTestRepo(t)
	// Recreate chat_models without the thinking columns but with a trigger
	// that rejects the backfill UPDATE.
	for _, q := range []string{
		`DROP TABLE chat_models`,
		`CREATE TABLE chat_models (id TEXT PRIMARY KEY, name TEXT, model TEXT, enabled BOOLEAN, sort_order INTEGER,
			max_context_tokens INTEGER NOT NULL DEFAULT 0, completion_timeout_seconds INTEGER NOT NULL DEFAULT 0,
			system_prompt_addition TEXT NOT NULL DEFAULT '', temperature REAL, top_p REAL, top_k INTEGER, max_output_tokens INTEGER)`,
		`INSERT INTO chat_models (id, name, model, enabled, sort_order) VALUES ('huihui_qwen3_6_27b_u', 'U', 'm', true, 1)`,
		`CREATE TRIGGER no_update BEFORE UPDATE ON chat_models BEGIN SELECT RAISE(ABORT, 'nope'); END`,
	} {
		if _, err := repo.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.migrateChatModelColumns(ctx); err == nil {
		t.Error("expected the thinking backfill failure to surface")
	}
}

// chatStoreInsertRow inserts a single chats row directly, bypassing the
// repository's own write path, so a subtest can set up a specific stored
// history/sampling shape (including corrupt ones) to probe.
func chatStoreInsertRow(t *testing.T, ctx context.Context, repo *Repository, history, sampling string) {
	t.Helper()
	if _, err := repo.db.ExecContext(ctx, `INSERT INTO chats (id, user_id, title, history, sampling, created_at, updated_at) VALUES ('c', 'u', 't', ?, ?, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, history, sampling); err != nil {
		t.Fatal(err)
	}
}

// chatStoreMethodsOnClosedDatabase covers GetChat/SetChatHistory/Append all
// surfacing a real error (not a not-found) once the underlying DB is closed.
func chatStoreMethodsOnClosedDatabase(t *testing.T, ctx context.Context, hist []domain.ChatMessage, msg domain.ChatMessage) {
	repo := newSessionInternalTestRepo(t)
	_ = repo.Close()
	if _, err := repo.GetChat(ctx, "u", "c"); err == nil || errors.Is(err, ports.ErrChatNotFound) {
		t.Errorf("GetChat: %v", err)
	}
	if err := repo.SetChatHistory(ctx, "u", "c", hist); err == nil || errors.Is(err, ports.ErrChatNotFound) {
		t.Errorf("SetChatHistory: %v", err)
	}
	if _, err := repo.AppendChatMessageIfHistoryUnchanged(ctx, "u", "c", hist, msg, domain.ChatTokenUsage{}); err == nil || errors.Is(err, ports.ErrChatNotFound) {
		t.Errorf("Append: %v", err)
	}
}

// chatStoreUnparsableSamplingTreatedAsUnset covers a stored sampling value
// that fails to decode: GetChat/ListChats must tolerate it rather than fail.
func chatStoreUnparsableSamplingTreatedAsUnset(t *testing.T, ctx context.Context) {
	repo := newSessionInternalTestRepo(t)
	chatStoreInsertRow(t, ctx, repo, `[]`, `{not json`)
	c, err := repo.GetChat(ctx, "u", "c")
	if err != nil || !c.Sampling.IsZero() {
		t.Errorf("got %+v %v", c, err)
	}
	chats, err := repo.ListChats(ctx, "u")
	if err != nil || len(chats) != 1 {
		t.Errorf("listing must not fail on bad sampling: %v %v", chats, err)
	}
}

// chatStoreCorruptHistorySurfacesFromAppend covers a stored history value
// that fails to decode: both Append and GetChat must surface the error.
func chatStoreCorruptHistorySurfacesFromAppend(t *testing.T, ctx context.Context, hist []domain.ChatMessage, msg domain.ChatMessage) {
	repo := newSessionInternalTestRepo(t)
	chatStoreInsertRow(t, ctx, repo, `{broken`, ``)
	if _, err := repo.AppendChatMessageIfHistoryUnchanged(ctx, "u", "c", hist, msg, domain.ChatTokenUsage{}); err == nil {
		t.Error("expected a decode error")
	}
	if _, err := repo.GetChat(ctx, "u", "c"); err == nil {
		t.Error("GetChat must surface a decode error too")
	}
}

// chatStoreEmptyHistoryNeverMatchesNonEmptyExpectation covers the
// compare-and-set never applying when the stored history is empty but the
// caller's expected history is not.
func chatStoreEmptyHistoryNeverMatchesNonEmptyExpectation(t *testing.T, ctx context.Context, hist []domain.ChatMessage, msg domain.ChatMessage) {
	repo := newSessionInternalTestRepo(t)
	chatStoreInsertRow(t, ctx, repo, ``, ``)
	applied, err := repo.AppendChatMessageIfHistoryUnchanged(ctx, "u", "c", hist, msg, domain.ChatTokenUsage{})
	if err != nil || applied {
		t.Errorf("applied=%v err=%v", applied, err)
	}
}

// chatStoreCompareAndSetLosesWhenRowChangesUnderIt covers a concurrent
// writer changing the row (simulated via RAISE(IGNORE), which silently skips
// the UPDATE) so the compare-and-set reports a clean, errorless skip.
func chatStoreCompareAndSetLosesWhenRowChangesUnderIt(t *testing.T, ctx context.Context, hist []domain.ChatMessage, msg domain.ChatMessage) {
	repo := newSessionInternalTestRepo(t)
	chatStoreInsertRow(t, ctx, repo, `[{"role":"user","content":"q"}]`, ``)
	// RAISE(IGNORE) silently skips the row, i.e. the UPDATE affects 0 rows,
	// exactly what a concurrent writer changing history leaves behind.
	if _, err := repo.db.ExecContext(ctx, `CREATE TRIGGER skip_update BEFORE UPDATE ON chats BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	applied, err := repo.AppendChatMessageIfHistoryUnchanged(ctx, "u", "c", hist, msg, domain.ChatTokenUsage{})
	if err != nil || applied {
		t.Errorf("applied=%v err=%v, want a clean skip", applied, err)
	}
}

// chatStoreUpdateErrorSurfaces covers a real UPDATE failure (simulated via
// RAISE(ABORT)) surfacing from both Append and SetChatHistory.
func chatStoreUpdateErrorSurfaces(t *testing.T, ctx context.Context, hist []domain.ChatMessage, msg domain.ChatMessage) {
	repo := newSessionInternalTestRepo(t)
	chatStoreInsertRow(t, ctx, repo, `[{"role":"user","content":"q"}]`, ``)
	if _, err := repo.db.ExecContext(ctx, `CREATE TRIGGER fail_update BEFORE UPDATE ON chats BEGIN SELECT RAISE(ABORT, 'nope'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.AppendChatMessageIfHistoryUnchanged(ctx, "u", "c", hist, msg, domain.ChatTokenUsage{}); err == nil {
		t.Error("expected the update error")
	}
	if err := repo.SetChatHistory(ctx, "u", "c", hist); err == nil {
		t.Error("SetChatHistory must surface the update error")
	}
}

func TestChatStoreMethods_DatabaseErrorBranches(t *testing.T) {
	ctx := context.Background()
	hist := []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "q"}}
	msg := domain.ChatMessage{Role: domain.ChatRoleAssistant, Content: "a"}

	t.Run("closed database", func(t *testing.T) {
		chatStoreMethodsOnClosedDatabase(t, ctx, hist, msg)
	})

	t.Run("unparsable stored sampling is treated as unset", func(t *testing.T) {
		chatStoreUnparsableSamplingTreatedAsUnset(t, ctx)
	})

	t.Run("corrupt stored history surfaces from append", func(t *testing.T) {
		chatStoreCorruptHistorySurfacesFromAppend(t, ctx, hist, msg)
	})

	t.Run("empty stored history never matches a non-empty expectation", func(t *testing.T) {
		chatStoreEmptyHistoryNeverMatchesNonEmptyExpectation(t, ctx, hist, msg)
	})

	t.Run("compare-and-set loses when the row changes under it", func(t *testing.T) {
		chatStoreCompareAndSetLosesWhenRowChangesUnderIt(t, ctx, hist, msg)
	})

	t.Run("update error surfaces", func(t *testing.T) {
		chatStoreUpdateErrorSurfaces(t, ctx, hist, msg)
	})
}

// TestChatModelDefaultMigrationHelpers_ClosedDatabaseErrorBranches covers
// tableExists/existingChatModelIDs/minChatModelPosition's own "the query
// itself fails" branches (distinct from tableExists' already-covered
// sql.ErrNoRows branch) -- a closed repo makes every query fail with
// sql.ErrConnDone, which is a real query error, not an empty result.
func TestChatModelDefaultMigrationHelpers_ClosedDatabaseErrorBranches(t *testing.T) {
	ctx := context.Background()
	repo := newSessionInternalTestRepo(t)
	_ = repo.Close()

	if _, err := repo.tableExists(ctx, "chat_models"); err == nil {
		t.Error("tableExists: expected an error from a closed database")
	}
	if _, err := repo.existingChatModelIDs(ctx); err == nil {
		t.Error("existingChatModelIDs: expected an error from a closed database")
	}
	if _, err := repo.minChatModelPosition(ctx); err == nil {
		t.Error("minChatModelPosition: expected an error from a closed database")
	}
}

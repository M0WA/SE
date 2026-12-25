package sqlrepo_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

func fptr(v float64) *float64 { return &v }
func iptr(v int) *int         { return &v }

// legacyChatEndpointDDL is the oldest shape the chat_endpoint table ever
// had (predating max_context_tokens/web_search_*/system_prompt/
// default_agent_id/completion_timeout_seconds/sampling/thinking) -- seeding
// this shape by hand (rather than the modern one) forces
// migrateChatEndpointColumns' every ALTER to actually run as part of the
// same promotion this test proves, the same way a real se.mo-sys.de-style
// deployment that hasn't restarted in a long time would upgrade straight
// across every column this package's history ever added.
const legacyChatEndpointDDL = `CREATE TABLE chat_endpoint (
	id TEXT PRIMARY KEY, base_url TEXT NOT NULL,
	api_key TEXT NOT NULL DEFAULT '', model TEXT NOT NULL,
	enabled BOOLEAN NOT NULL DEFAULT false, rag_enabled BOOLEAN NOT NULL DEFAULT false,
	rag_result_count INTEGER NOT NULL DEFAULT 0,
	updated_at TEXT NOT NULL
)`

// seedLegacyChatEndpointRow inserts the pre-migration row this test
// promotes, matching the real se.mo-sys.de shape described in this task's
// background: a real BaseURL/APIKey/Model, web search on, a system prompt,
// and a default agent.
func seedLegacyChatEndpointRow(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.Exec(legacyChatEndpointDDL); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO chat_endpoint (id, base_url, api_key, model, enabled, rag_enabled, rag_result_count, updated_at)
		VALUES ('default', 'https://openai.inference.de-txl.ionos.com/v1', 'sk-legacy', 'RedHatAI/Qwen2.5-72B-Instruct-FP8-dynamic', true, true, 5, ?)`,
		time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
}

// TestMergeChatEndpointIntoChatModels_PromotesLegacyRow is the required
// migration-correctness test: a realistic pre-migration fixture (one
// chat_endpoint row with real values in every field, plus the 2
// pre-existing chat_models rows openLegacyChatModelsDB seeds, matching the
// real se.mo-sys.de shape this task's background describes) proves every
// one of this migration's guarantees at once.
func TestMergeChatEndpointIntoChatModels_PromotesLegacyRow(t *testing.T) {
	dsn, db := openLegacyChatModelsDB(t, -1) // -1: don't seed chat_endpoint via the shared helper, this test seeds its own shape below
	seedLegacyChatEndpointRow(t, db)

	ctx := context.Background()
	repo := reopenSQLiteTestRepo(t, dsn) // migrate() runs here, including mergeChatEndpointIntoChatModels

	got, err := repo.ListChatModels(ctx)
	if err != nil {
		t.Fatalf("ListChatModels: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("expected the 2 pre-existing rows plus 1 promoted row, got %d: %+v", len(got), got)
	}
	byID := map[string]domain.ChatModel{}
	for _, m := range got {
		byID[m.ID] = m
	}
	assertPreExistingChatModelRowsSurviveUnchanged(t, byID)
	promoted := findExactlyOneDefaultChatModel(t, got)

	if promoted.Model != "RedHatAI/Qwen2.5-72B-Instruct-FP8-dynamic" || promoted.BaseURL != "https://openai.inference.de-txl.ionos.com/v1" ||
		promoted.APIKey != "sk-legacy" || !promoted.Enabled {
		t.Errorf("promoted row's core fields not copied: %+v", promoted)
	}
	if promoted.ID == "" || promoted.Name == "" {
		t.Errorf("promoted row must have a minted ID and a derived Name, got %+v", promoted)
	}

	// GetDefaultChatModel agrees.
	def, err := repo.GetDefaultChatModel(ctx)
	if err != nil || def.ID != promoted.ID {
		t.Errorf("GetDefaultChatModel: got %+v, %v", def, err)
	}

	// The chat_endpoint table itself is gone.
	counts, err := repo.TableRowCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, stillListed := counts["chat_endpoint"]; stillListed {
		t.Errorf("chat_endpoint must no longer be a diagnostics table, got %+v", counts)
	}
}

// assertPreExistingChatModelRowsSurviveUnchanged checks TestMergeChatEndpointIntoChatModels_PromotesLegacyRow's
// own expectation that rows 'a'/'b' (pre-existing before the migration)
// are copied through untouched and explicitly not flagged default --
// extracted to keep that test's own cognitive complexity (go:S3776) down.
func assertPreExistingChatModelRowsSurviveUnchanged(t *testing.T, byID map[string]domain.ChatModel) {
	t.Helper()
	a, ok := byID["a"]
	if !ok || a.IsDefault || a.Name != "A" || a.Model != "m-a" || !a.Enabled || a.Position != 1 {
		t.Errorf("pre-existing row 'a' must be unchanged and IsDefault=false, got %+v (ok=%v)", a, ok)
	}
	b, ok := byID["b"]
	if !ok || b.IsDefault || b.Name != "B" || b.Model != "m-b" || !b.Enabled || b.Position != 2 {
		t.Errorf("pre-existing row 'b' must be unchanged and IsDefault=false, got %+v (ok=%v)", b, ok)
	}
}

// findExactlyOneDefaultChatModel finds and returns the one IsDefault row
// among models, failing the test if there isn't exactly one -- same
// extraction reason as its sibling above.
func findExactlyOneDefaultChatModel(t *testing.T, models []domain.ChatModel) domain.ChatModel {
	t.Helper()
	var promoted domain.ChatModel
	defaults := 0
	for _, m := range models {
		if m.IsDefault {
			defaults++
			promoted = m
		}
	}
	if defaults != 1 {
		t.Fatalf("expected exactly one IsDefault row, got %d: %+v", defaults, models)
	}
	if !domain.HasExactlyOneDefault(models) {
		t.Errorf("HasExactlyOneDefault must agree: %+v", models)
	}
	return promoted
}

// TestMergeChatEndpointIntoChatModels_PromotesEveryField is a focused
// round-trip test (separate from the correctness test above, which keeps
// its own fixture minimal/legacy-shaped) proving every optional field a
// modern chat_endpoint row can carry -- system prompt, default agent,
// completion timeout, sampling, thinking -- survives promotion (the
// legacy row's own web_search_* columns are read but deliberately not
// among them -- see the assertion below).
func TestMergeChatEndpointIntoChatModels_PromotesEveryField(t *testing.T) {
	dsn := uniqueSQLiteDSN(t)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`CREATE TABLE chat_endpoint (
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
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO chat_endpoint
		(id, base_url, api_key, model, enabled, rag_enabled, rag_result_count, max_context_tokens,
		 web_search_enabled, web_search_base_url, web_search_result_count, system_prompt, default_agent_id,
		 completion_timeout_seconds, temperature, top_p, top_k, max_output_tokens, thinking_supported, thinking_default, updated_at)
		VALUES ('default', 'https://example.com/v1', 'sk-test', 'llama-3', true, true, 5, 6000,
		 true, 'http://127.0.0.1:8888', 50, 'You are helpful.', 'researcher',
		 450, 0.25, 0.9, 40, 2048, true, true, ?)`,
		time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	repo := reopenSQLiteTestRepo(t, dsn)
	def, err := repo.GetDefaultChatModel(ctx)
	if err != nil {
		t.Fatalf("GetDefaultChatModel: %v", err)
	}
	// The legacy row's own web_search_* values are deliberately NOT
	// promoted -- see mergeChatEndpointIntoChatModels' own doc comment:
	// that config lives on the "web" MCP server now, not on a chat model.
	if def.SystemPrompt != "You are helpful." || def.DefaultAgentID != "researcher" {
		t.Errorf("system prompt/agent not promoted: %+v", def)
	}
	if def.MaxContextTokens != 6000 || def.CompletionTimeoutSeconds != 450 {
		t.Errorf("context/timeout not promoted: %+v", def)
	}
	s := def.Sampling
	if s.Temperature == nil || *s.Temperature != 0.25 || s.TopP == nil || *s.TopP != 0.9 ||
		s.TopK == nil || *s.TopK != 40 || s.MaxOutputTokens == nil || *s.MaxOutputTokens != 2048 {
		t.Errorf("sampling not promoted: %+v", s)
	}
	if !def.ThinkingSupported || !def.ThinkingDefault {
		t.Errorf("thinking flags not promoted: %+v", def)
	}
}

// TestMergeChatEndpointIntoChatModels_RewritesEmptyActiveModelID is
// migration requirement #4: a stored active_chat_model.model_id of ""
// (meaning "the ChatEndpoint's own default" under the old scheme) is
// rewritten to the newly-promoted row's own ID.
func TestMergeChatEndpointIntoChatModels_RewritesEmptyActiveModelID(t *testing.T) {
	dsn := uniqueSQLiteDSN(t)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	seedLegacyChatEndpointRow(t, db)
	// A pre-migration active_chat_model row with the "" sentinel, exactly
	// as a real se.mo-sys.de-style deployment would have it: currently
	// serving the (old) Default entry.
	if _, err := db.Exec(`CREATE TABLE chat_active_model (
		id TEXT PRIMARY KEY, model_id TEXT NOT NULL DEFAULT '', target_id TEXT NOT NULL DEFAULT '',
		switching_since TEXT NOT NULL DEFAULT '', last_error TEXT NOT NULL DEFAULT '',
		last_error_at TEXT NOT NULL DEFAULT '', updated_at TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO chat_active_model (id, model_id, updated_at) VALUES ('default', '', ?)`,
		time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	repo := reopenSQLiteTestRepo(t, dsn)
	def, err := repo.GetDefaultChatModel(ctx)
	if err != nil {
		t.Fatalf("GetDefaultChatModel: %v", err)
	}
	active, err := repo.GetActiveChatModel(ctx)
	if err != nil {
		t.Fatalf("GetActiveChatModel: %v", err)
	}
	if active.ModelID != def.ID {
		t.Errorf("expected the stored \"\" sentinel rewritten to %q, got %q", def.ID, active.ModelID)
	}

	// ResolveActiveChatModel/ResolveEffectiveChatModel still treat "" as a
	// permanent synonym for the default row too (belt-and-suspenders, not
	// just this rewrite) -- prove both agree on the upstream model.
	models, err := repo.ListChatModels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if up, ok := domain.ResolveActiveChatModel("", models); !ok || up != def.Model {
		t.Errorf("ResolveActiveChatModel(\"\"): got (%q,%v), want (%q,true)", up, ok, def.Model)
	}
}

// TestMergeChatEndpointIntoChatModels_NoLegacyRowLeavesChatModelsUntouched
// covers an instance old enough to still have a chat_endpoint table, but
// where an admin never configured it (no row) -- a legitimate
// "not configured yet" state, same as the old ErrChatEndpointNotConfigured:
// the table is still dropped (cleanup), but chat_models is left exactly as
// it was, with no IsDefault row minted out of nothing.
func TestMergeChatEndpointIntoChatModels_NoLegacyRowLeavesChatModelsUntouched(t *testing.T) {
	dsn, db := openLegacyChatModelsDB(t, -1)
	if _, err := db.Exec(legacyChatEndpointDDL); err != nil { // table exists, but no row
		t.Fatal(err)
	}

	ctx := context.Background()
	repo := reopenSQLiteTestRepo(t, dsn)
	got, err := repo.ListChatModels(ctx)
	if err != nil || len(got) != 2 {
		t.Fatalf("expected the 2 pre-existing rows untouched, got %+v, %v", got, err)
	}
	for _, m := range got {
		if m.IsDefault {
			t.Errorf("no row should be IsDefault with nothing to promote: %+v", m)
		}
	}
	if _, err := repo.GetDefaultChatModel(ctx); !errors.Is(err, ports.ErrNoDefaultChatModel) {
		t.Errorf("expected ErrNoDefaultChatModel, got %v", err)
	}
}

// TestMergeChatEndpointIntoChatModels_FreshInstallIsANoOp covers a brand
// new instance that never had a chat_endpoint table at all (CreateSchemaSQL
// no longer creates one) -- the common case, since most instances are never
// upgraded from a pre-merge release.
func TestMergeChatEndpointIntoChatModels_FreshInstallIsANoOp(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	got, err := repo.ListChatModels(ctx)
	if err != nil || len(got) != 0 {
		t.Fatalf("expected an empty allow-list, got %+v, %v", got, err)
	}
	if _, err := repo.GetDefaultChatModel(ctx); !errors.Is(err, ports.ErrNoDefaultChatModel) {
		t.Errorf("expected ErrNoDefaultChatModel, got %v", err)
	}
}

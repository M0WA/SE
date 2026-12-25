package sqlrepo_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

func TestChatModels_CreateListRoundTripAndOrdering(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()

	got, err := repo.ListChatModels(ctx)
	if err != nil || len(got) != 0 {
		t.Fatalf("expected empty list, got %+v, %v", got, err)
	}

	for _, m := range []domain.ChatModel{
		{ID: "b", Name: "Beta", Model: "m-b", Enabled: true, Position: 2},
		{ID: "z", Name: "Zeta", Model: "m-z", Enabled: false, Position: 1},
		{ID: "a", Name: "Alpha", Model: "m-a", Enabled: true, Position: 2},
	} {
		if err := repo.CreateChatModel(ctx, m); err != nil {
			t.Fatalf("create %s: %v", m.ID, err)
		}
	}
	got, err = repo.ListChatModels(ctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	order := ""
	for _, m := range got {
		order += m.ID
	}
	if order != "zab" {
		t.Errorf("expected position-then-name order zab, got %s", order)
	}
	if got[0].Enabled || got[0].Model != "m-z" || got[0].Name != "Zeta" || got[0].Position != 1 {
		t.Errorf("unexpected round trip: %+v", got[0])
	}
}

func TestChatModels_DuplicateIDErrors(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	m := domain.ChatModel{ID: "a", Name: "A", Model: "m", Enabled: true}
	if err := repo.CreateChatModel(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateChatModel(ctx, m); err == nil {
		t.Error("expected duplicate id error")
	}
}

func TestChatModels_UpdateAndNotFound(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	if err := repo.CreateChatModel(ctx, domain.ChatModel{ID: "a", Name: "A", Model: "m", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateChatModel(ctx, domain.ChatModel{ID: "a", Name: "A2", Model: "m2", Enabled: false, Position: 7}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got, _ := repo.ListChatModels(ctx)
	if len(got) != 1 || got[0].Name != "A2" || got[0].Model != "m2" || got[0].Enabled || got[0].Position != 7 {
		t.Errorf("unexpected update result: %+v", got)
	}
	if err := repo.UpdateChatModel(ctx, domain.ChatModel{ID: "nope"}); !errors.Is(err, ports.ErrChatModelNotFound) {
		t.Errorf("expected ErrChatModelNotFound, got %v", err)
	}
}

func TestChatModels_DeleteAndNotFound(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	if err := repo.CreateChatModel(ctx, domain.ChatModel{ID: "a", Name: "A", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteChatModel(ctx, "a"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := repo.DeleteChatModel(ctx, "a"); !errors.Is(err, ports.ErrChatModelNotFound) {
		t.Errorf("expected ErrChatModelNotFound, got %v", err)
	}
}

func TestChatModels_ClosedDBErrors(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	_ = repo.Close()
	if _, err := repo.ListChatModels(ctx); err == nil {
		t.Error("list: expected error")
	}
	if err := repo.CreateChatModel(ctx, domain.ChatModel{ID: "a"}); err == nil {
		t.Error("create: expected error")
	}
	if err := repo.UpdateChatModel(ctx, domain.ChatModel{ID: "a"}); err == nil {
		t.Error("update: expected error")
	}
	if err := repo.DeleteChatModel(ctx, "a"); err == nil {
		t.Error("delete: expected error")
	}
}

func TestChatModels_SettingsRoundTripCreateListUpdate(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	full := domain.ChatModel{
		ID: "full", Name: "Full", Model: "m-full", Enabled: true,
		MaxContextTokens: 24576, CompletionTimeoutSeconds: 600, SystemPromptAddition: "Answer in German.",
		Sampling: domain.ChatSampling{Temperature: fptr(0), TopP: fptr(0.95), TopK: iptr(0), MaxOutputTokens: iptr(1024)},
	}
	bare := domain.ChatModel{ID: "bare", Name: "Bare", Model: "m-bare", Enabled: true, Position: 1}
	for _, m := range []domain.ChatModel{full, bare} {
		if err := repo.CreateChatModel(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	got, err := repo.ListChatModels(ctx)
	if err != nil || len(got) != 2 {
		t.Fatalf("list: %+v, %v", got, err)
	}
	f := got[0]
	if f.ID != "full" || f.MaxContextTokens != 24576 || f.CompletionTimeoutSeconds != 600 || f.SystemPromptAddition != "Answer in German." {
		t.Errorf("scalar settings not persisted: %+v", f)
	}
	s := f.Sampling
	if s.Temperature == nil || *s.Temperature != 0 || s.TopP == nil || *s.TopP != 0.95 || s.TopK == nil || *s.TopK != 0 || s.MaxOutputTokens == nil || *s.MaxOutputTokens != 1024 {
		t.Errorf("sampling (incl. explicit zeros) not persisted: %+v", s)
	}
	if got[1].Sampling != (domain.ChatSampling{}) || got[1].MaxContextTokens != 0 || got[1].SystemPromptAddition != "" {
		t.Errorf("a bare row must read back with nil sampling (NULL), got %+v", got[1])
	}

	// Update replaces every settings column, nil resetting to NULL.
	upd := bare
	upd.MaxContextTokens, upd.CompletionTimeoutSeconds, upd.SystemPromptAddition = 5, 6, "x"
	upd.Sampling = domain.ChatSampling{TopK: iptr(7)}
	full.Sampling = domain.ChatSampling{}
	for _, m := range []domain.ChatModel{upd, full} {
		if err := repo.UpdateChatModel(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	got, _ = repo.ListChatModels(ctx)
	byID := map[string]domain.ChatModel{got[0].ID: got[0], got[1].ID: got[1]}
	if b := byID["bare"]; b.MaxContextTokens != 5 || b.CompletionTimeoutSeconds != 6 || b.SystemPromptAddition != "x" || b.Sampling.TopK == nil || *b.Sampling.TopK != 7 || b.Sampling.Temperature != nil {
		t.Errorf("update not persisted: %+v", b)
	}
	if fu := byID["full"]; fu.Sampling != (domain.ChatSampling{}) {
		t.Errorf("update with nil sampling must reset to NULL, got %+v", fu.Sampling)
	}
}

const legacyChatModelsDDL = `CREATE TABLE chat_models (
	id TEXT PRIMARY KEY, name TEXT NOT NULL, model TEXT NOT NULL,
	enabled BOOLEAN NOT NULL DEFAULT true, sort_order INTEGER NOT NULL DEFAULT 0
)`

func openLegacyChatModelsDB(t *testing.T, endpointContext int) (string, *sql.DB) {
	t.Helper()
	dsn := uniqueSQLiteDSN(t)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, q := range []string{
		legacyChatModelsDDL,
		`INSERT INTO chat_models (id, name, model, enabled, sort_order) VALUES ('a', 'A', 'm-a', true, 1), ('b', 'B', 'm-b', true, 2)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if endpointContext >= 0 {
		if _, err := db.Exec(`CREATE TABLE chat_endpoint (
			id TEXT PRIMARY KEY, base_url TEXT NOT NULL, api_key TEXT NOT NULL DEFAULT '', model TEXT NOT NULL,
			enabled BOOLEAN NOT NULL DEFAULT false, rag_enabled BOOLEAN NOT NULL DEFAULT false,
			rag_result_count INTEGER NOT NULL DEFAULT 0, max_context_tokens INTEGER NOT NULL DEFAULT 0,
			web_search_enabled BOOLEAN NOT NULL DEFAULT false, web_search_base_url TEXT NOT NULL DEFAULT '',
			web_search_result_count INTEGER NOT NULL DEFAULT 20, system_prompt TEXT NOT NULL DEFAULT '',
			default_agent_id TEXT NOT NULL DEFAULT '', updated_at TEXT NOT NULL)`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO chat_endpoint (id, base_url, model, max_context_tokens, updated_at) VALUES ('default', 'http://x', 'm', ?, '2026-01-01T00:00:00Z')`, endpointContext); err != nil {
			t.Fatal(err)
		}
	}
	return dsn, db
}

// chatModelsByID indexes got by ID, for an assertion that must look up a
// specific pre-existing row ('a'/'b') without assuming a fixed slice
// position -- mergeChatEndpointIntoChatModels' own promoted row now sorts
// in among them, so a plain got[0]/got[1] index is no longer stable.
func chatModelsByID(got []domain.ChatModel) map[string]domain.ChatModel {
	byID := make(map[string]domain.ChatModel, len(got))
	for _, m := range got {
		byID[m.ID] = m
	}
	return byID
}

func TestMigrateChatModelColumns_UpgradesAndBackfillsContextFromEndpoint(t *testing.T) {
	dsn, db := openLegacyChatModelsDB(t, 18000)
	repo := reopenSQLiteTestRepo(t, dsn)
	ctx := context.Background()
	got, err := repo.ListChatModels(ctx)
	// 'a'/'b' pre-existing, plus the chat_endpoint row mergeChatEndpointIntoChatModels
	// promotes into a 3rd, IsDefault=true row (openLegacyChatModelsDB's
	// endpointContext >= 0 always seeds one).
	if err != nil || len(got) != 3 {
		t.Fatalf("list: %+v, %v", got, err)
	}
	byID := chatModelsByID(got)
	for _, id := range []string{"a", "b"} {
		m := byID[id]
		if m.MaxContextTokens != 18000 {
			t.Errorf("%s: expected the endpoint's old budget backfilled, got %d", id, m.MaxContextTokens)
		}
		if m.CompletionTimeoutSeconds != 0 || m.SystemPromptAddition != "" || m.Sampling != (domain.ChatSampling{}) {
			t.Errorf("%s: other new columns must default to 0/''/NULL, got %+v", id, m)
		}
		if m.Model == "" || m.Name == "" || m.IsDefault {
			t.Errorf("existing fields must be untouched and not promoted to default: %+v", m)
		}
	}

	// Backfill must not re-run: a row an admin later sets to 0 stays 0, and a
	// row that already has a value is never overwritten.
	if _, err := db.Exec(`UPDATE chat_models SET max_context_tokens = 0 WHERE id = 'a'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE chat_models SET max_context_tokens = 99 WHERE id = 'b'`); err != nil {
		t.Fatal(err)
	}
	repo2 := reopenSQLiteTestRepo(t, dsn)
	got, _ = repo2.ListChatModels(ctx)
	byID = chatModelsByID(got)
	if byID["a"].MaxContextTokens != 0 || byID["b"].MaxContextTokens != 99 {
		t.Errorf("second migrate must not re-run the backfill, got %+v", got)
	}
}

func TestMigrateChatModelColumns_NoChatEndpointTableLeavesRowsAtZero(t *testing.T) {
	// No chat_endpoint table at all (CreateSchemaSQL no longer creates one,
	// and this fixture doesn't either): nothing to promote, nothing to
	// backfill from, so the two pre-existing rows are the only ones left.
	dsn, _ := openLegacyChatModelsDB(t, -1)
	repo := reopenSQLiteTestRepo(t, dsn)
	got, err := repo.ListChatModels(context.Background())
	if err != nil || len(got) != 2 {
		t.Fatalf("list: %+v, %v", got, err)
	}
	for _, m := range got {
		if m.MaxContextTokens != 0 || m.IsDefault {
			t.Errorf("%s: expected 0 and not default, got %+v", m.ID, m)
		}
	}
	if _, err := repo.GetDefaultChatModel(context.Background()); !errors.Is(err, ports.ErrNoDefaultChatModel) {
		t.Errorf("expected ErrNoDefaultChatModel, got %v", err)
	}
}

func TestMigrateChatModelColumns_ZeroEndpointBudgetLeavesExistingRowsAtZeroButStillPromotes(t *testing.T) {
	// The chat_endpoint row itself exists (max_context_tokens=0): the two
	// pre-existing rows get nothing backfilled (0 is not > 0), but the row
	// is still promoted into its own, independent 3rd chat_models row.
	dsn, _ := openLegacyChatModelsDB(t, 0)
	repo := reopenSQLiteTestRepo(t, dsn)
	got, err := repo.ListChatModels(context.Background())
	if err != nil || len(got) != 3 {
		t.Fatalf("list: %+v, %v", got, err)
	}
	byID := chatModelsByID(got)
	if byID["a"].MaxContextTokens != 0 || byID["b"].MaxContextTokens != 0 {
		t.Errorf("pre-existing rows: %+v", got)
	}
	if _, err := repo.GetDefaultChatModel(context.Background()); err != nil {
		t.Errorf("expected the zero-budget endpoint still promoted as default: %v", err)
	}
}

func TestMigrateChatModelColumns_BackfillsThinkingFlagsOnSeededRowsOnce(t *testing.T) {
	dsn := uniqueSQLiteDSN(t)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, q := range []string{
		legacyChatModelsDDL,
		`INSERT INTO chat_models (id, name, model, enabled, sort_order) VALUES
			('heretic_qwen3_6_27b', 'H', 'm-h', true, 1), ('huihui_qwen3_6_27b_u', 'U', 'm-u', true, 2), ('custom', 'C', 'm-c', true, 3)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	repo := reopenSQLiteTestRepo(t, dsn)
	got, err := repo.ListChatModels(context.Background())
	if err != nil || len(got) != 3 {
		t.Fatalf("list: %+v %v", got, err)
	}
	flags := map[string][2]bool{}
	for _, m := range got {
		flags[m.ID] = [2]bool{m.ThinkingSupported, m.ThinkingDefault}
	}
	if flags["heretic_qwen3_6_27b"] != [2]bool{false, false} || flags["huihui_qwen3_6_27b_u"] != [2]bool{true, true} || flags["custom"] != [2]bool{false, false} {
		t.Errorf("backfill: %v", flags)
	}

	// One-time: an admin's later edit must survive the next start.
	if _, err := db.Exec(`UPDATE chat_models SET thinking_supported = false, thinking_default = false WHERE id = 'huihui_qwen3_6_27b_u'`); err != nil {
		t.Fatal(err)
	}
	repo2 := reopenSQLiteTestRepo(t, dsn)
	got, _ = repo2.ListChatModels(context.Background())
	for _, m := range got {
		if m.ID == "huihui_qwen3_6_27b_u" && (m.ThinkingSupported || m.ThinkingDefault) {
			t.Errorf("backfill must not re-run: %+v", m)
		}
	}
}

func TestMigrate_AddsThinkingAndSamplingColumnsToLegacyChatTables(t *testing.T) {
	dsn := uniqueSQLiteDSN(t)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, q := range []string{
		`CREATE TABLE users (id TEXT PRIMARY KEY, username TEXT NOT NULL DEFAULT '', password_hash TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE chats (id TEXT PRIMARY KEY, user_id TEXT NOT NULL, title TEXT NOT NULL, agent_id TEXT NOT NULL DEFAULT '',
			history TEXT NOT NULL DEFAULT '[]', created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`INSERT INTO chats (id, user_id, title, history, created_at, updated_at) VALUES ('c1', 'u1', 'old', '[{"role":"user","content":"hi"}]', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
		`CREATE TABLE chat_endpoint (
			id TEXT PRIMARY KEY, base_url TEXT NOT NULL, api_key TEXT NOT NULL DEFAULT '', model TEXT NOT NULL,
			enabled BOOLEAN NOT NULL DEFAULT false, rag_enabled BOOLEAN NOT NULL DEFAULT false,
			rag_result_count INTEGER NOT NULL DEFAULT 0, updated_at TEXT NOT NULL)`,
		`INSERT INTO chat_endpoint (id, base_url, model, updated_at) VALUES ('default', 'http://x', 'm', '2026-01-01T00:00:00Z')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	repo := reopenSQLiteTestRepo(t, dsn)
	ctx := context.Background()
	c, err := repo.GetChat(ctx, "u1", "c1")
	if err != nil || c.Thinking != nil || !c.Sampling.IsZero() || len(c.History) != 1 {
		t.Fatalf("legacy chat must read as no thinking/sampling: %+v %v", c, err)
	}
	topK := 3
	if err := repo.UpdateChat(ctx, domain.PersistedChat{ID: "c1", OwnerUserID: "u1", Title: "old", Thinking: bptr(true), Sampling: domain.ChatSampling{TopK: &topK}}); err != nil {
		t.Fatal(err)
	}
	if c, _ = repo.GetChat(ctx, "u1", "c1"); c.Thinking == nil || !*c.Thinking || *c.Sampling.TopK != 3 {
		t.Errorf("new columns writable: %+v", c)
	}
	def, err := repo.GetDefaultChatModel(ctx)
	if err != nil || def.ThinkingSupported || def.ThinkingDefault {
		t.Errorf("legacy endpoint promoted as default must default to no thinking switch: %+v %v", def, err)
	}
}

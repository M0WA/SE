package sqlrepo_test

import (
	"strings"
	"testing"

	"searchengine/internal/adapters/sqlrepo"
)

func TestNewDialect_SelectsCorrectDialect(t *testing.T) {
	cases := map[string]string{
		"sqlite": "sqlite", "mysql": "mysql", "postgres": "postgres",
		"pgx": "postgres", "unknown": "sqlite",
	}
	for driver, wantName := range cases {
		if got := sqlrepo.NewDialect(driver).Name(); got != wantName {
			t.Errorf("driver %q: expected dialect %q, got %q", driver, wantName, got)
		}
	}
}

func TestPostgresDialect_UsesPositionalPlaceholders(t *testing.T) {
	d := sqlrepo.NewDialect("postgres")
	if !strings.Contains(d.UpsertDocumentSQL(), "$1") {
		t.Error("expected $1 placeholder in Postgres upsert")
	}
}

func TestSQLiteDialect_UsesQuestionMarkPlaceholders(t *testing.T) {
	d := sqlrepo.NewDialect("sqlite")
	if !strings.Contains(d.UpsertDocumentSQL(), "?") {
		t.Error("expected ?-placeholder in SQLite upsert")
	}
}

func TestMySQLDialect_UsesQuestionMarkPlaceholders(t *testing.T) {
	d := sqlrepo.NewDialect("mysql")
	if d.Placeholder(1) != "?" {
		t.Errorf("expected ? placeholder for MySQL, got %q", d.Placeholder(1))
	}
	if !strings.Contains(d.UpsertDocumentSQL(), "ON DUPLICATE KEY UPDATE") {
		t.Error("expected MySQL's ON DUPLICATE KEY UPDATE upsert syntax")
	}
}

func TestPostgresDialect_PlaceholderNumbersPositionally(t *testing.T) {
	d := sqlrepo.NewDialect("postgres")
	cases := map[int]string{0: "$0", 1: "$1", 9: "$9", 12: "$12", 103: "$103"}
	for pos, want := range cases {
		if got := d.Placeholder(pos); got != want {
			t.Errorf("Placeholder(%d): expected %q, got %q", pos, want, got)
		}
	}
}

func TestAllDialects_CreateSchemaSQLNonEmpty(t *testing.T) {
	for _, driver := range []string{"sqlite", "mysql", "postgres"} {
		stmts := sqlrepo.NewDialect(driver).CreateSchemaSQL()
		if len(stmts) == 0 {
			t.Errorf("expected schema statements for %s", driver)
		}
	}
}

func TestAllDialects_CreateSchemaSQLIncludesAppSettings(t *testing.T) {
	for _, driver := range []string{"sqlite", "mysql", "postgres"} {
		stmts := sqlrepo.NewDialect(driver).CreateSchemaSQL()
		found := false
		for _, stmt := range stmts {
			if strings.Contains(stmt, "app_settings") {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected an app_settings table statement for %s", driver)
		}
	}
}

func TestAllDialects_CreateSchemaSQLIncludesDocumentEmbeddings(t *testing.T) {
	for _, driver := range []string{"sqlite", "mysql", "postgres"} {
		stmts := sqlrepo.NewDialect(driver).CreateSchemaSQL()
		found := false
		for _, stmt := range stmts {
			if strings.Contains(stmt, "document_embeddings") {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected a document_embeddings table statement for %s", driver)
		}
	}
}

func TestAllDialects_CreateSchemaSQLIncludesScheduledCrawls(t *testing.T) {
	for _, driver := range []string{"sqlite", "mysql", "postgres"} {
		stmts := sqlrepo.NewDialect(driver).CreateSchemaSQL()
		found := false
		for _, stmt := range stmts {
			if strings.Contains(stmt, "scheduled_crawls") {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected a scheduled_crawls table statement for %s", driver)
		}
	}
}

func TestAllDialects_UpsertSettingSQLNonEmpty(t *testing.T) {
	for _, driver := range []string{"sqlite", "mysql", "postgres"} {
		if sqlrepo.NewDialect(driver).UpsertSettingSQL() == "" {
			t.Errorf("expected an upsert-setting statement for %s", driver)
		}
	}
}

// assertChatModelSettingsColumnsForDriver covers one driver's chat_models
// CREATE TABLE statement carrying every chat-model settings column,
// including the ones promoted from the former chat_endpoint table
// (base_url/api_key/system_prompt/default_agent_id/is_default -- the
// web_search_* columns that table also carried are NOT among them: that
// config lives on the "web" MCP server's own row now, see
// domain.MCPServer.BaseURL's doc comment) -- extracted so the table-driven
// loop around it stays within the cognitive-complexity limit.
func assertChatModelSettingsColumnsForDriver(t *testing.T, driver string) {
	t.Helper()
	var models string
	for _, stmt := range sqlrepo.NewDialect(driver).CreateSchemaSQL() {
		if strings.Contains(stmt, "CREATE TABLE IF NOT EXISTS chat_models") {
			models = stmt
		}
	}
	if strings.Contains(models, "chat_endpoint") {
		t.Errorf("%s: chat_models' own CREATE TABLE statement must not reference chat_endpoint", driver)
	}
	for _, c := range []string{
		"is_default", "base_url", "api_key", "system_prompt", "default_agent_id",
		"max_context_tokens", "completion_timeout_seconds", "system_prompt_addition",
		"temperature", "top_p", "top_k", "max_output_tokens", "thinking_supported", "thinking_default",
	} {
		if !strings.Contains(models, c) {
			t.Errorf("%s: chat_models lacks %s", driver, c)
		}
	}
}

// TestAllDialects_CreateSchemaSQLNeverCreatesChatEndpoint proves the legacy
// chat_endpoint table is no longer part of any dialect's fresh-install
// schema -- only mergeChatEndpointIntoChatModels's one-time promotion
// migration (repository.go) still knows its name, for an instance upgrading
// from before this release's merge.
func TestAllDialects_CreateSchemaSQLNeverCreatesChatEndpoint(t *testing.T) {
	for _, driver := range []string{"sqlite", "mysql", "postgres"} {
		for _, stmt := range sqlrepo.NewDialect(driver).CreateSchemaSQL() {
			if strings.Contains(stmt, "chat_endpoint") {
				t.Errorf("%s: CreateSchemaSQL must not create chat_endpoint, found: %s", driver, stmt)
			}
		}
	}
}

func TestAllDialects_CreateSchemaSQLIncludesChatModelSettingsColumns(t *testing.T) {
	for _, driver := range []string{"sqlite", "mysql", "postgres"} {
		assertChatModelSettingsColumnsForDriver(t, driver)
	}
}

func TestAllDialects_SeedContentDedupLockSQLNonEmpty(t *testing.T) {
	for _, driver := range []string{"sqlite", "mysql", "postgres"} {
		if sqlrepo.NewDialect(driver).SeedContentDedupLockSQL() == "" {
			t.Errorf("expected a seed-content-dedup-lock statement for %s", driver)
		}
	}
}

func TestAllDialects_SeedPageRankLockSQLNonEmpty(t *testing.T) {
	for _, driver := range []string{"sqlite", "mysql", "postgres"} {
		if sqlrepo.NewDialect(driver).SeedPageRankLockSQL() == "" {
			t.Errorf("expected a seed-pagerank-lock statement for %s", driver)
		}
	}
}

func TestAllDialects_CreateSchemaSQLIncludesPageRankLock(t *testing.T) {
	for _, driver := range []string{"sqlite", "mysql", "postgres"} {
		stmts := sqlrepo.NewDialect(driver).CreateSchemaSQL()
		found := false
		for _, stmt := range stmts {
			if strings.Contains(stmt, "pagerank_lock") {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected a pagerank_lock table statement for %s", driver)
		}
	}
}

func TestAllDialects_CreateSchemaSQLIncludesDocumentAliases(t *testing.T) {
	for _, driver := range []string{"sqlite", "mysql", "postgres"} {
		stmts := sqlrepo.NewDialect(driver).CreateSchemaSQL()
		found := false
		for _, stmt := range stmts {
			if strings.Contains(stmt, "document_aliases") {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected a document_aliases table statement for %s", driver)
		}
	}
}

func TestAllDialects_UpsertDocumentAliasSQLNonEmpty(t *testing.T) {
	for _, driver := range []string{"sqlite", "mysql", "postgres"} {
		if sqlrepo.NewDialect(driver).UpsertDocumentAliasSQL() == "" {
			t.Errorf("expected an upsert-document-alias statement for %s", driver)
		}
	}
}

func TestAllDialects_UpsertDocumentEmbeddingSQLNonEmpty(t *testing.T) {
	for _, driver := range []string{"sqlite", "mysql", "postgres"} {
		if sqlrepo.NewDialect(driver).UpsertDocumentEmbeddingSQL() == "" {
			t.Errorf("expected an upsert-document-embedding statement for %s", driver)
		}
	}
}

func TestAllDialects_UpsertChatVisionSettingsSQLNonEmpty(t *testing.T) {
	for _, driver := range []string{"sqlite", "mysql", "postgres"} {
		if sqlrepo.NewDialect(driver).UpsertChatVisionSettingsSQL() == "" {
			t.Errorf("expected an upsert-chat-vision-settings statement for %s", driver)
		}
	}
}

func TestAllDialects_UpsertChatAudioSettingsSQLNonEmpty(t *testing.T) {
	for _, driver := range []string{"sqlite", "mysql", "postgres"} {
		if sqlrepo.NewDialect(driver).UpsertChatAudioSettingsSQL() == "" {
			t.Errorf("expected an upsert-chat-audio-settings statement for %s", driver)
		}
	}
}

func TestAllDialects_UpsertGPUModeSettingsSQLNonEmpty(t *testing.T) {
	for _, driver := range []string{"sqlite", "mysql", "postgres"} {
		if sqlrepo.NewDialect(driver).UpsertGPUModeSettingsSQL() == "" {
			t.Errorf("expected an upsert-gpu-mode-settings statement for %s", driver)
		}
	}
}

func TestAllDialects_UpsertActiveChatModelSQLNonEmpty(t *testing.T) {
	for _, driver := range []string{"sqlite", "mysql", "postgres"} {
		if sqlrepo.NewDialect(driver).UpsertActiveChatModelSQL() == "" {
			t.Errorf("expected an upsert-active-chat-model statement for %s", driver)
		}
	}
}

func TestDialects_RowLockSuffix(t *testing.T) {
	want := map[string]string{"sqlite": "", "mysql": " FOR UPDATE", "postgres": " FOR UPDATE"}
	for driver, suffix := range want {
		if got := sqlrepo.NewDialect(driver).RowLockSuffix(); got != suffix {
			t.Errorf("%s RowLockSuffix = %q, want %q", driver, got, suffix)
		}
	}
}

// assertDocumentsCarryTokenizerColumnsForDriver covers one driver's upsert
// and CREATE TABLE statements for documents both carrying the tokenizer
// columns (extracted for the same reason as
// assertChatModelSettingsColumnsForDriver above).
func assertDocumentsCarryTokenizerColumnsForDriver(t *testing.T, driver string) {
	t.Helper()
	d := sqlrepo.NewDialect(driver)
	upsert := d.UpsertDocumentSQL()
	for _, col := range []string{"tokenizer_version", "index_vocabulary"} {
		if !strings.Contains(upsert, col) {
			t.Errorf("%s upsert lacks %s", driver, col)
		}
	}
	var create string
	for _, stmt := range d.CreateSchemaSQL() {
		if strings.Contains(stmt, "CREATE TABLE IF NOT EXISTS documents (") {
			create = stmt
		}
	}
	if !strings.Contains(create, "tokenizer_version") || !strings.Contains(create, "index_vocabulary") {
		t.Errorf("%s documents table lacks the tokenizer columns: %s", driver, create)
	}
}

func TestDialects_DocumentsCarryTokenizerColumns(t *testing.T) {
	for _, driver := range []string{"sqlite", "mysql", "postgres"} {
		assertDocumentsCarryTokenizerColumnsForDriver(t, driver)
	}
	for _, stmt := range sqlrepo.NewDialect("mysql").CreateSchemaSQL() {
		if strings.Contains(stmt, "CREATE TABLE IF NOT EXISTS postings") && !strings.Contains(stmt, "utf8mb4_bin") {
			t.Error("MySQL postings.term must be a binary utf8mb4 column so accents stay distinct")
		}
	}
}

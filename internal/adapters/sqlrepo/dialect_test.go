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

func TestAllDialects_UpsertChatEndpointSQLNonEmpty(t *testing.T) {
	for _, driver := range []string{"sqlite", "mysql", "postgres"} {
		if sqlrepo.NewDialect(driver).UpsertChatEndpointSQL() == "" {
			t.Errorf("expected an upsert-chat-endpoint statement for %s", driver)
		}
	}
}

func TestAllDialects_SeedContentDedupLockSQLNonEmpty(t *testing.T) {
	for _, driver := range []string{"sqlite", "mysql", "postgres"} {
		if sqlrepo.NewDialect(driver).SeedContentDedupLockSQL() == "" {
			t.Errorf("expected a seed-content-dedup-lock statement for %s", driver)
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

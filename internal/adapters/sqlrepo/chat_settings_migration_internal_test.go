package sqlrepo

import (
	"context"
	"testing"

	"searchengine/internal/domain"
)

func TestChatSettingsMigrations_ErrorBranches(t *testing.T) {
	ctx := context.Background()

	t.Run("closed database", func(t *testing.T) {
		repo := newSessionInternalTestRepo(t)
		_ = repo.Close()
		if err := repo.migrateChatEndpointColumns(ctx); err == nil {
			t.Error("endpoint migration: expected an error from a closed database")
		}
		if err := repo.migrateChatModelColumns(ctx); err == nil {
			t.Error("model migration: expected an error from a closed database")
		}
		if err := repo.SetChatEndpoint(ctx, domain.ChatEndpoint{}); err == nil {
			t.Error("SetChatEndpoint: expected an error from a closed database")
		}
	})

	// Every ADD COLUMN fails when the target is not a table: swap each for a
	// view of the same name carrying only the ids, so existingColumns lists
	// none of the new columns and the ALTER is attempted (and rejected).
	t.Run("alter failures", func(t *testing.T) {
		for _, table := range []string{"chat_endpoint", "chat_models"} {
			repo := newSessionInternalTestRepo(t)
			for _, q := range []string{`DROP TABLE ` + table, `CREATE VIEW ` + table + ` AS SELECT 'x' AS id`} {
				if _, err := repo.db.ExecContext(ctx, q); err != nil {
					t.Fatal(err)
				}
			}
			var err error
			if table == "chat_endpoint" {
				err = repo.migrateChatEndpointColumns(ctx)
			} else {
				err = repo.migrateChatModelColumns(ctx)
			}
			if err == nil {
				t.Errorf("%s: expected the ALTER failure to surface", table)
			}
		}
	})

	t.Run("backfill failure", func(t *testing.T) {
		repo := newSessionInternalTestRepo(t)
		for _, q := range []string{
			`DROP TABLE chat_models`,
			`CREATE TABLE chat_models (id TEXT PRIMARY KEY, name TEXT, model TEXT, enabled BOOLEAN, sort_order INTEGER)`,
			`DROP TABLE chat_endpoint`,
		} {
			if _, err := repo.db.ExecContext(ctx, q); err != nil {
				t.Fatal(err)
			}
		}
		if err := repo.migrateChatModelColumns(ctx); err == nil {
			t.Error("expected the backfill (no chat_endpoint table) to surface an error")
		}
	})
}

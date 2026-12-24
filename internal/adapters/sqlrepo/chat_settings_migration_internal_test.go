package sqlrepo

import (
	"context"
	"errors"
	"testing"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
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

func TestMigrateChatColumns_ErrorBranches(t *testing.T) {
	ctx := context.Background()
	t.Run("closed database", func(t *testing.T) {
		repo := newSessionInternalTestRepo(t)
		_ = repo.Close()
		if err := repo.migrateChatColumns(ctx); err == nil {
			t.Error("expected an error from a closed database")
		}
	})
	t.Run("alter failures", func(t *testing.T) {
		repo := newSessionInternalTestRepo(t)
		for _, q := range []string{`DROP TABLE chats`, `CREATE VIEW chats AS SELECT 'x' AS id`} {
			if _, err := repo.db.ExecContext(ctx, q); err != nil {
				t.Fatal(err)
			}
		}
		if err := repo.migrateChatColumns(ctx); err == nil {
			t.Error("expected the ALTER failure to surface")
		}
	})
	t.Run("second column alter fails", func(t *testing.T) {
		repo := newSessionInternalTestRepo(t)
		// A table that already has "thinking" but not "sampling", read-only
		// through a view-less trick: drop sampling's chance by making the
		// table a view that lists thinking only.
		for _, q := range []string{`DROP TABLE chats`, `CREATE VIEW chats AS SELECT 'x' AS id, 1 AS thinking`} {
			if _, err := repo.db.ExecContext(ctx, q); err != nil {
				t.Fatal(err)
			}
		}
		if err := repo.migrateChatColumns(ctx); err == nil {
			t.Error("expected the sampling ALTER failure to surface")
		}
	})
	t.Run("third column alter fails", func(t *testing.T) {
		repo := newSessionInternalTestRepo(t)
		// A table that already has "thinking" and "sampling" but not
		// "last_token_usage" -- same view trick, one column further.
		for _, q := range []string{`DROP TABLE chats`, `CREATE VIEW chats AS SELECT 'x' AS id, 1 AS thinking, '' AS sampling`} {
			if _, err := repo.db.ExecContext(ctx, q); err != nil {
				t.Fatal(err)
			}
		}
		if err := repo.migrateChatColumns(ctx); err == nil {
			t.Error("expected the last_token_usage ALTER failure to surface")
		}
	})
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

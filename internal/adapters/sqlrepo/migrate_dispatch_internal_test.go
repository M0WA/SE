package sqlrepo

import (
	"context"
	"testing"
)

// TestMigrate_DispatchesEachStageFailureFromTheTopLevelCaller is the direct
// regression test for migrate()'s own dispatch chain (the sequence of "if
// err := r.migrateXColumns(ctx); err != nil { return err }" lines after
// CreateSchemaSQL) -- every sub-function's own error branch already has its
// own dedicated test elsewhere (see chat_settings_migration_internal_test.go
// for chat_models/chats), but calling those sub-functions directly never
// exercises migrate()'s own wrapping "return err" line for that particular
// stage. Each case here instead calls migrate() itself, on a repository
// that already migrated cleanly once (so every earlier stage is a no-op the
// second time around), after swapping exactly one stage's own table for a
// bare view carrying none of the columns that stage expects -- forcing
// that stage's first ALTER to fail and surface through migrate()'s own
// dispatch line for it, without touching any other stage.
//
// "chat_endpoint" is deliberately NOT one of these cases: it is no longer
// part of the base schema (see CreateSchemaSQL), so a repository that
// already migrated once never has that table to begin with -- this exact
// DROP-then-swap-for-a-view trick would fail in the test's own setup, not
// in migrate(). mergeChatEndpointIntoChatModels' own dispatch-line failure
// is covered directly by chat_settings_migration_internal_test.go's
// "closed database" case instead.
func TestMigrate_DispatchesEachStageFailureFromTheTopLevelCaller(t *testing.T) {
	ctx := context.Background()
	for _, table := range []string{
		"documents", "document_aliases", "links", "scheduled_crawls",
		"embedding_http_endpoints", "chat_models", "chats",
		"sessions", "users", "uploaded_files",
	} {
		t.Run(table, func(t *testing.T) {
			repo := newSessionInternalTestRepo(t)
			for _, q := range []string{
				`DROP TABLE ` + table,
				`CREATE VIEW ` + table + ` AS SELECT 1 AS placeholder_column`,
			} {
				if _, err := repo.db.ExecContext(ctx, q); err != nil {
					t.Fatal(err)
				}
			}
			if err := repo.migrate(ctx); err == nil {
				t.Errorf("expected migrate() to surface the %s migration stage's failure", table)
			}
		})
	}
}

// TestMigrate_SeedContentDedupLockFailureSurfaces covers migrate()'s own
// dispatch line for SeedContentDedupLockSQL -- the one failure-able step
// before any migrate*Columns call, so a repository that already migrated
// once (content_dedup_lock already seeded) needs the table itself removed
// to force INSERT ... to fail on the second run.
func TestMigrate_SeedContentDedupLockFailureSurfaces(t *testing.T) {
	ctx := context.Background()
	repo := newSessionInternalTestRepo(t)
	// CreateSchemaSQL's own "CREATE TABLE IF NOT EXISTS content_dedup_lock"
	// runs again on every migrate() call, before SeedContentDedupLockSQL --
	// a bare DROP TABLE here would just let it silently recreate the real
	// table. A view of the same name survives that IF NOT EXISTS check (the
	// name already exists) but still can't accept SeedContentDedupLockSQL's
	// INSERT.
	for _, q := range []string{
		`DROP TABLE content_dedup_lock`,
		`CREATE VIEW content_dedup_lock AS SELECT 1 AS id, false AS in_progress`,
	} {
		if _, err := repo.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.migrate(ctx); err == nil {
		t.Error("expected migrate() to surface the content_dedup_lock seeding failure")
	}
}

// TestMigrate_SeedPageRankLockFailureSurfaces mirrors
// TestMigrate_SeedContentDedupLockFailureSurfaces for migrate()'s own
// dispatch line for SeedPageRankLockSQL.
func TestMigrate_SeedPageRankLockFailureSurfaces(t *testing.T) {
	ctx := context.Background()
	repo := newSessionInternalTestRepo(t)
	for _, q := range []string{
		`DROP TABLE pagerank_lock`,
		`CREATE VIEW pagerank_lock AS SELECT 1 AS id, false AS in_progress`,
	} {
		if _, err := repo.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.migrate(ctx); err == nil {
		t.Error("expected migrate() to surface the pagerank_lock seeding failure")
	}
}

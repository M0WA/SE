package sqlrepo

import (
	"context"
	"testing"
)

// TestMigrate_SeedContentDedupLockFailureSurfaces covers migrate()'s own
// dispatch line for SeedContentDedupLockSQL -- the step right after the
// CreateSchemaSQL loop, so a repository that already migrated once
// (content_dedup_lock already seeded) needs the table itself removed to
// force INSERT ... to fail on the second run.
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

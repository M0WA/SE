package sqlrepo

import (
	"context"
	"testing"
)

// TestMigrateMCPServerColumns_ClosedDatabase and
// TestMigrateUserMCPServerColumns_ClosedDatabase cover the one branch
// mcp_server_test.go/user_mcp_server_test.go's black-box round-trip tests
// can't reach: existingColumns/addColumnIfMissing's own error path --
// mirrors chat_settings_migration_internal_test.go's "closed database" case.
func TestMigrateMCPServerColumns_ClosedDatabase(t *testing.T) {
	repo := newSessionInternalTestRepo(t)
	_ = repo.Close()
	if err := repo.migrateMCPServerColumns(context.Background()); err == nil {
		t.Error("expected an error from a closed database")
	}
}

func TestMigrateUserMCPServerColumns_ClosedDatabase(t *testing.T) {
	repo := newSessionInternalTestRepo(t)
	_ = repo.Close()
	if err := repo.migrateUserMCPServerColumns(context.Background()); err == nil {
		t.Error("expected an error from a closed database")
	}
}

// TestMigrateMCPServerColumns_AlterFailure and
// TestMigrateUserMCPServerColumns_AlterFailure cover addColumnIfMissing's
// ALTER-fails-for-a-reason-other-than-already-exists branch, same "swap the
// table for a same-named view" trick as the chat_settings migration test.
func TestMigrateMCPServerColumns_AlterFailure(t *testing.T) {
	repo := newSessionInternalTestRepo(t)
	ctx := context.Background()
	for _, q := range []string{`DROP TABLE mcp_servers`, `CREATE VIEW mcp_servers AS SELECT 'x' AS id`} {
		if _, err := repo.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.migrateMCPServerColumns(ctx); err == nil {
		t.Error("expected the ALTER failure to surface")
	}
}

func TestMigrateUserMCPServerColumns_AlterFailure(t *testing.T) {
	repo := newSessionInternalTestRepo(t)
	ctx := context.Background()
	for _, q := range []string{`DROP TABLE user_mcp_servers`, `CREATE VIEW user_mcp_servers AS SELECT 'x' AS id`} {
		if _, err := repo.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.migrateUserMCPServerColumns(ctx); err == nil {
		t.Error("expected the ALTER failure to surface")
	}
}

// TestDropColumnIfPresent_DropsAnExistingColumn covers
// dropColumnIfPresent's actual success path (a column genuinely present,
// genuinely dropped) -- migrateMCPServerColumns/migrateUserMCPServerColumns'
// own black-box round-trip tests never exercise it, since a fresh test
// repository's schema (dialect.go's CreateSchemaSQL) never creates
// web_gated/network_gated in the first place post-removal.
func TestDropColumnIfPresent_DropsAnExistingColumn(t *testing.T) {
	repo := newSessionInternalTestRepo(t)
	ctx := context.Background()
	if _, err := repo.db.ExecContext(ctx, `ALTER TABLE mcp_servers ADD COLUMN web_gated BOOLEAN NOT NULL DEFAULT false`); err != nil {
		t.Fatal(err)
	}
	existing, err := repo.existingColumns(ctx, "mcp_servers")
	if err != nil {
		t.Fatal(err)
	}
	if !existing["web_gated"] {
		t.Fatal("expected web_gated to be present before dropping")
	}
	if err := repo.dropColumnIfPresent(ctx, "mcp_servers", existing, "web_gated"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	after, err := repo.existingColumns(ctx, "mcp_servers")
	if err != nil {
		t.Fatal(err)
	}
	if after["web_gated"] {
		t.Error("expected web_gated to be dropped")
	}
}

// TestDropColumnIfPresent_ToleratesConcurrentDrop covers the benign race
// isColumnMissingError exists for: existing claims the column is there (a
// stale snapshot from before a concurrent migrator already dropped it),
// but the column is actually already gone by the time this ALTER runs.
func TestDropColumnIfPresent_ToleratesConcurrentDrop(t *testing.T) {
	repo := newSessionInternalTestRepo(t)
	ctx := context.Background()
	staleExisting := map[string]bool{"web_gated": true}
	if err := repo.dropColumnIfPresent(ctx, "mcp_servers", staleExisting, "web_gated"); err != nil {
		t.Fatalf("expected the already-gone column to be tolerated, got %v", err)
	}
}

// TestDropColumnIfPresent_SurfacesARealFailure covers dropColumnIfPresent's
// own "ALTER fails for a reason other than the column already being gone"
// branch, same "swap the table for a same-named view" trick as
// TestMigrateMCPServerColumns_AlterFailure -- a view can't DROP COLUMN at
// all, regardless of whether it has one.
func TestDropColumnIfPresent_SurfacesARealFailure(t *testing.T) {
	repo := newSessionInternalTestRepo(t)
	ctx := context.Background()
	for _, q := range []string{`DROP TABLE mcp_servers`, `CREATE VIEW mcp_servers AS SELECT 'x' AS id, 1 AS web_gated`} {
		if _, err := repo.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	existing := map[string]bool{"web_gated": true}
	if err := repo.dropColumnIfPresent(ctx, "mcp_servers", existing, "web_gated"); err == nil {
		t.Error("expected the ALTER failure to surface")
	}
}

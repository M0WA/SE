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

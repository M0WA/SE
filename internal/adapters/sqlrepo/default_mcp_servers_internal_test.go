package sqlrepo

import (
	"context"
	"testing"
)

func TestSeedDefaultMCPServers_ReportsAnInsertFailure(t *testing.T) {
	repo := newSessionInternalTestRepo(t)
	if _, err := repo.db.ExecContext(context.Background(), `CREATE TRIGGER no_mcp_insert BEFORE INSERT ON mcp_servers BEGIN SELECT RAISE(ABORT, 'blocked'); END`); err != nil {
		t.Fatal(err)
	}
	err := repo.SeedDefaultMCPServers(context.Background(), func(string) bool { return true })
	if err == nil {
		t.Fatal("expected the insert failure to be reported")
	}
}

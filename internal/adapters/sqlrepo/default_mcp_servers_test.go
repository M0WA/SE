package sqlrepo_test

import (
	"context"
	"testing"

	"searchengine/internal/adapters/sqlrepo"
	"searchengine/internal/domain"
)

func always(string) bool { return true }

func TestSeedDefaultMCPServers_CreatesTheAgentRow(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	var asked string
	if err := repo.SeedDefaultMCPServers(ctx, func(c string) bool { asked = c; return true }); err != nil {
		t.Fatal(err)
	}
	if asked != sqlrepo.DefaultAgentMCPCommand {
		t.Errorf("probed %q, want %q", asked, sqlrepo.DefaultAgentMCPCommand)
	}
	got, err := repo.ListMCPServers(ctx)
	if err != nil || len(got) != 1 {
		t.Fatalf("got %+v, err %v", got, err)
	}
	s := got[0]
	if s.Name != "Agent" || s.Transport != "stdio" || s.Command != sqlrepo.DefaultAgentMCPCommand || !s.Enabled || s.GatedByWebSearch || len(s.Args) != 0 {
		t.Errorf("unexpected row %+v", s)
	}
}

func TestSeedDefaultMCPServers_IsIdempotent(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if err := repo.SeedDefaultMCPServers(ctx, always); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := repo.ListMCPServers(ctx); len(got) != 1 {
		t.Fatalf("want 1 row, got %+v", got)
	}
}

func TestSeedDefaultMCPServers_SkipsWhenBinaryMissing(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	for _, probe := range []func(string) bool{nil, func(string) bool { return false }} {
		if err := repo.SeedDefaultMCPServers(ctx, probe); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := repo.ListMCPServers(ctx); len(got) != 0 {
		t.Fatalf("want no rows, got %+v", got)
	}
}

// Any row already running mcp-agent counts -- whatever its name, command
// path, or enabled state (a disabled row means "admin turned it off").
func TestSeedDefaultMCPServers_RespectsAnExistingAgentRow(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	custom := domain.MCPServer{ID: "mine", Name: "My delegate", Transport: "stdio", Command: "/opt/bin/searchengine-mcp-agent", Args: []string{"-base-url", "http://x"}, Enabled: false}
	if err := repo.CreateMCPServer(ctx, custom); err != nil {
		t.Fatal(err)
	}
	if err := repo.SeedDefaultMCPServers(ctx, always); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.ListMCPServers(ctx); len(got) != 1 || got[0].ID != "mine" || got[0].Enabled {
		t.Fatalf("existing row must be left alone, got %+v", got)
	}
}

func TestSeedDefaultMCPServers_AvoidsAnIDCollision(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	other := domain.MCPServer{ID: "agent", Name: "Other", Transport: "stdio", Command: "/usr/bin/searchengine-mcp-web", Args: []string{}, Enabled: true}
	if err := repo.CreateMCPServer(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := repo.SeedDefaultMCPServers(ctx, always); err != nil {
		t.Fatal(err)
	}
	got, _ := repo.ListMCPServers(ctx)
	if len(got) != 2 || got[0].ID == got[1].ID {
		t.Fatalf("want 2 distinct rows, got %+v", got)
	}
}

func TestSeedDefaultMCPServers_ReportsStoreErrors(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	if err := repo.Close(); err != nil {
		t.Fatal(err)
	}
	if err := repo.SeedDefaultMCPServers(ctx, always); err == nil {
		t.Fatal("want an error from a closed database")
	}
}

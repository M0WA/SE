package sqlrepo_test

import (
	"context"
	"reflect"
	"testing"

	"searchengine/internal/adapters/sqlrepo"
	"searchengine/internal/domain"
)

func always(string) bool { return true }

func TestSeedDefaultMCPServers_CreatesTheAgentRow(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	var asked []string
	if err := repo.SeedDefaultMCPServers(ctx, func(c string) bool { asked = append(asked, c); return true }); err != nil {
		t.Fatal(err)
	}
	wantProbed := []string{sqlrepo.DefaultAgentMCPCommand, sqlrepo.DefaultIndexMCPCommand, sqlrepo.DefaultVisionMCPCommand, sqlrepo.DefaultAudioMCPCommand}
	if !reflect.DeepEqual(asked, wantProbed) {
		t.Errorf("probed %v, want %v", asked, wantProbed)
	}
	got, err := repo.ListMCPServers(ctx)
	if err != nil || len(got) != 4 {
		t.Fatalf("got %+v, err %v", got, err)
	}
	want := map[string]string{
		"agent": sqlrepo.DefaultAgentMCPCommand, "index": sqlrepo.DefaultIndexMCPCommand,
		"vision": sqlrepo.DefaultVisionMCPCommand, "audio": sqlrepo.DefaultAudioMCPCommand,
	}
	for _, s := range got {
		// Only audio is Web-gated: vision is Web-aware itself.
		if want[s.Name] != s.Command || s.Transport != "stdio" || !s.Enabled || s.GatedByWebSearch != (s.Name == "audio") || len(s.Args) != 0 {
			t.Errorf("unexpected row %+v", s)
		}
		delete(want, s.Name)
	}
	if len(want) != 0 {
		t.Errorf("missing rows: %v", want)
	}
}

// Each binary is judged on its own: a host with only mcp-index installed
// gets only the index row.
func TestSeedDefaultMCPServers_OnlyInstalledBinaries(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	if err := repo.SeedDefaultMCPServers(ctx, func(c string) bool { return c == sqlrepo.DefaultIndexMCPCommand }); err != nil {
		t.Fatal(err)
	}
	got, _ := repo.ListMCPServers(ctx)
	if len(got) != 1 || got[0].Name != "index" {
		t.Fatalf("want only Index, got %+v", got)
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
	if got, _ := repo.ListMCPServers(ctx); len(got) != 4 {
		t.Fatalf("want 4 rows, got %+v", got)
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
	got, _ := repo.ListMCPServers(ctx)
	if len(got) != 4 {
		t.Fatalf("want the custom row plus the index, vision and audio rows, got %+v", got)
	}
	for _, s := range got {
		if s.ID == "mine" && s.Enabled {
			t.Errorf("existing row must be left alone, got %+v", s)
		}
		if s.Name == "agent" {
			t.Errorf("an agent row must not be seeded next to the admin's own mcp-agent row: %+v", s)
		}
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
	ids := map[string]bool{}
	for _, s := range got {
		ids[s.ID] = true
	}
	if len(got) != 5 || len(ids) != 5 {
		t.Fatalf("want 5 distinct rows, got %+v", got)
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

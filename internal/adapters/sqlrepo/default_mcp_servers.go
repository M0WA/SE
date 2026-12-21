package sqlrepo

import (
	"context"
	"fmt"
	"strings"

	"searchengine/internal/domain"
)

// DefaultAgentMCPCommand / DefaultIndexMCPCommand are where the .deb
// installs the first-party mcp-agent and mcp-index binaries.
const (
	DefaultAgentMCPCommand = "/usr/bin/searchengine-mcp-agent"
	DefaultIndexMCPCommand = "/usr/bin/searchengine-mcp-index"
)

// defaultMCPServers are the stdio rows SeedDefaultMCPServers keeps present.
// binary is the substring that identifies "a row already runs this server".
var defaultMCPServers = []struct {
	name    string
	command string
	binary  string
}{
	{name: "Agent", command: DefaultAgentMCPCommand, binary: "mcp-agent"},
	{name: "Index", command: DefaultIndexMCPCommand, binary: "mcp-index"},
}

// SeedDefaultMCPServers makes sure a permanent, enabled stdio row exists for
// each of defaultMCPServers -- "Agent" (ask_agent/ask_agents) and "Index"
// (search over this instance's own crawled index) -- so those tools are
// available without an admin adding the rows by hand.
//
// For each server it does nothing when
//   - installed(command) is false (the binary is not on this host, e.g. a
//     container image without it): a stdio row for a missing binary would
//     only make every chat turn fail to spawn it, or
//   - any row already runs that binary, whatever its name, enabled flag or
//     path (an admin's own row, or a leftover scratch row), so an existing
//     configuration is never duplicated.
//
// Unlike SeedDefaultAgents/SeedDefaultChatModels this is a per-row check, not
// a count-on-empty one: the mcp_servers table is rarely empty on a deployment
// that predates these rows. The consequence is that deleting a row brings it
// back on the next cmd/admin start -- an admin who does not want one should
// disable it instead (the row is kept, so it is not re-created).
//
// Called once from cmd/admin; search/crawl never seed.
func (r *Repository) SeedDefaultMCPServers(ctx context.Context, installed func(command string) bool) error {
	if installed == nil {
		return nil
	}
	servers, err := r.ListMCPServers(ctx)
	if err != nil {
		return fmt.Errorf("listing mcp servers: %w", err)
	}
	existing := make(map[string]bool, len(servers))
	for _, s := range servers {
		existing[s.ID] = true
	}
	for _, d := range defaultMCPServers {
		if !installed(d.command) || runsBinary(servers, d.binary) {
			continue
		}
		row := domain.MCPServer{
			ID:        domain.NewMCPServerID(d.name, existing),
			Name:      d.name,
			Transport: "stdio",
			Command:   d.command,
			Args:      []string{},
			Enabled:   true,
		}
		if err := r.CreateMCPServer(ctx, row); err != nil {
			return fmt.Errorf("seeding default mcp server %q: %w", row.ID, err)
		}
		existing[row.ID] = true
	}
	return nil
}

// runsBinary reports whether any row's command mentions binary.
func runsBinary(servers []domain.MCPServer, binary string) bool {
	for _, s := range servers {
		if strings.Contains(s.Command, binary) {
			return true
		}
	}
	return false
}

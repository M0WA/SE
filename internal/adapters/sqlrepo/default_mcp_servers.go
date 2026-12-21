package sqlrepo

import (
	"context"
	"fmt"
	"strings"

	"searchengine/internal/domain"
)

// DefaultAgentMCPCommand is where the .deb installs the mcp-agent binary.
const DefaultAgentMCPCommand = "/usr/bin/searchengine-mcp-agent"

// SeedDefaultMCPServers makes sure a permanent "Agent" MCP server row exists
// (stdio, DefaultAgentMCPCommand, enabled) so the ask_agent/ask_agents tools
// are available without an admin adding the row by hand.
//
// It does nothing when
//   - installed(DefaultAgentMCPCommand) is false (the binary is not on this
//     host, e.g. a container image without it): a stdio row for a missing
//     binary would only make every chat turn fail to spawn it, or
//   - any row already runs an mcp-agent command, whatever its name, transport
//     state or enabled flag (an admin's own row, or a leftover e2e-check
//     scratch row), so an existing configuration is never duplicated.
//
// Unlike SeedDefaultAgents/SeedDefaultChatModels this is a per-row check, not
// a count-on-empty one: the mcp_servers table is rarely empty on a deployment
// that predates this row. The consequence is that deleting the row brings it
// back on the next cmd/admin start -- an admin who does not want it should
// disable it instead (the row is kept, so it is not re-created).
//
// Called once from cmd/admin; search/crawl never seed.
func (r *Repository) SeedDefaultMCPServers(ctx context.Context, installed func(command string) bool) error {
	if installed == nil || !installed(DefaultAgentMCPCommand) {
		return nil
	}
	servers, err := r.ListMCPServers(ctx)
	if err != nil {
		return fmt.Errorf("listing mcp servers: %w", err)
	}
	existing := make(map[string]bool, len(servers))
	for _, s := range servers {
		if strings.Contains(s.Command, "mcp-agent") {
			return nil
		}
		existing[s.ID] = true
	}
	row := domain.MCPServer{
		ID:        domain.NewMCPServerID("agent", existing),
		Name:      "Agent",
		Transport: "stdio",
		Command:   DefaultAgentMCPCommand,
		Args:      []string{},
		Enabled:   true,
	}
	if err := r.CreateMCPServer(ctx, row); err != nil {
		return fmt.Errorf("seeding default mcp server %q: %w", row.ID, err)
	}
	return nil
}

package sqlrepo

import (
	"context"
	"fmt"
	"strings"

	"searchengine/internal/domain"
)

// DefaultAgentMCPCommand and its siblings are where the .deb installs the
// first-party mcp-agent, mcp-index, mcp-vision and mcp-audio binaries.
const (
	DefaultAgentMCPCommand  = "/usr/bin/searchengine-mcp-agent"
	DefaultIndexMCPCommand  = "/usr/bin/searchengine-mcp-index"
	DefaultVisionMCPCommand = "/usr/bin/searchengine-mcp-vision"
	DefaultAudioMCPCommand  = "/usr/bin/searchengine-mcp-audio"
)

// defaultMCPServers are the stdio rows SeedDefaultMCPServers keeps present.
// binary is the substring that identifies "a row already runs this server".
// Seeded with no per-server Web gating -- "audio" (hosted transcription
// service) and "vision" (Web-aware itself, refuses only the tools that
// need the internet when their own Network access checkbox is off) used to
// differ here via MCPServer.WebGated; that field is gone, replaced by
// per-chat, per-tool settings (domain.ChatToolSetting.NetworkEnabled) a
// user sets explicitly, per tool, rather than a seed-time default. Both
// rows are "stdio" transport, so handleChatMCPTools (restapi/chat.go)
// already flags their tools NetworkRelevant the same generic way as
// cmd/mcp-sandbox's -- no per-tool-name special-casing needed.
var defaultMCPServers = []struct {
	name    string
	command string
	binary  string
}{
	{name: "agent", command: DefaultAgentMCPCommand, binary: "mcp-agent"},
	{name: "index", command: DefaultIndexMCPCommand, binary: "mcp-index"},
	{name: "vision", command: DefaultVisionMCPCommand, binary: "mcp-vision"},
	{name: "audio", command: DefaultAudioMCPCommand, binary: "mcp-audio"},
}

// SeedDefaultMCPServers makes sure a permanent, enabled stdio row exists for
// each of defaultMCPServers -- "agent" (ask_agent/ask_agents), "index"
// (search over this instance's own crawled index), "vision" (image
// understanding) and "audio" (audio transcription, Web-gated) -- so those
// tools are available without an admin adding the rows by hand.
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

package application

import (
	"path/filepath"
	"strings"

	"searchengine/internal/domain"
)

// subAgentSystemPrompt is the extra leading system message a
// ChatOptions.SubAgent run gets, so the model works the delegated task
// alone and replies in a form the parent can consume.
const subAgentSystemPrompt = "You are a sub-agent working for a parent assistant. Complete the task you are given on your own: do not ask clarifying questions and do not address the end user. Reply with a concise final answer containing only what the parent needs."

// agentServerBinary is the base name (suffix) cmd/mcp-agent's stdio
// server is registered under -- see isAgentServer.
const agentServerBinary = "mcp-agent"

// agentToolNames are the tool names cmd/mcp-agent exposes. A sub-agent is
// never offered them (depth limit 1).
var agentToolNames = map[string]bool{"ask_agent": true, "ask_agents": true}

// isAgentServer reports whether srv is the first-party cmd/mcp-agent
// stdio server: a stdio server whose command's base name, or any
// argument (e.g. `go run ./cmd/mcp-agent`), ends in "mcp-agent". Only a
// defense-in-depth filter -- the authoritative depth limit is that a
// sub-run never receives SE_AGENT_API_TOKEN.
func isAgentServer(srv domain.MCPServer) bool {
	if srv.Transport != "stdio" {
		return false
	}
	if strings.HasSuffix(filepath.Base(srv.Command), agentServerBinary) {
		return true
	}
	for _, a := range srv.Args {
		if strings.HasSuffix(a, agentServerBinary) {
			return true
		}
	}
	return false
}

// withoutAgentServers returns servers minus any isAgentServer entry.
func withoutAgentServers(servers []domain.MCPServer) []domain.MCPServer {
	kept := make([]domain.MCPServer, 0, len(servers))
	for _, s := range servers {
		if !isAgentServer(s) {
			kept = append(kept, s)
		}
	}
	return kept
}

// withoutAgentTools returns tools minus ask_agent/ask_agents.
func withoutAgentTools(tools []domain.MCPTool) []domain.MCPTool {
	kept := make([]domain.MCPTool, 0, len(tools))
	for _, t := range tools {
		if !agentToolNames[t.Name] {
			kept = append(kept, t)
		}
	}
	return kept
}

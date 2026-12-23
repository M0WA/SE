package main

import "github.com/modelcontextprotocol/go-sdk/mcp"

// serverVersion is this binary's own MCP Implementation.Version -- bumped
// by hand on a notable behavior change, same convention as every other
// first-party MCP server in this repo (cmd/mcp-sandbox's "1", etc.).
const serverVersion = "1"

// BuildMCPServer constructs the mcp.Server exposing run_shell/read_file/
// write_file, wired to cfg/audit. Factored out of main so tests can drive
// it via an in-memory transport instead of a real HTTP listener.
func BuildMCPServer(cfg Config, audit *AuditLogger) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "local-mcp-agent", Version: serverVersion}, nil)
	addTools(server, toolDeps{
		allowlistRoot: cfg.AllowlistRoot,
		elicitTimeout: cfg.ElicitTimeout,
		audit:         audit,
	})
	return server
}

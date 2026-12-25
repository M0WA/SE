// Package mcpshared holds small utilities shared by this repo's
// first-party stdio MCP server binaries (cmd/mcp-sandbox, cmd/mcp-vision,
// cmd/mcp-audio, cmd/mcp-agent, cmd/mcp-files) -- each a separate
// `package main` with no dependency on internal/application/internal/domain
// of its own, so every file in this package stays equally dependency-free
// (stdlib plus the MCP SDK only) rather than pulling in anything heavier
// just to share a handful of lines that would otherwise be hand-copied
// into every one of those binaries verbatim.
package mcpshared

// This file: ToolSetting/ParseEnv, for SE_CHAT_TOOL_SETTINGS_JSON, the
// per-turn env var internal/application/chat_service.go's
// addChatToolSettingsEnv sets on every spawned stdio MCP server, keyed by
// that server's own bare tool names (not the "<serverID>/<toolName>"
// composite key chat_service.go itself uses, since a single spawned
// process only ever sees its own tools).

import "encoding/json"

// ToolSetting is one tool's entry in SE_CHAT_TOOL_SETTINGS_JSON -- mirrors
// chatToolSettingEnvValue in internal/application/chat_service.go field
// for field.
type ToolSetting struct {
	Enabled        bool `json:"enabled"`
	NetworkEnabled bool `json:"network_enabled"`
}

// ParseEnv parses SE_CHAT_TOOL_SETTINGS_JSON. A missing, empty, or
// unparseable value means "no override at all" -- nil map, so every
// caller falls back to its own default (fully enabled/network-enabled):
// a malformed env var is a safe fallback, never a crash, and a caller
// that doesn't know about this feature at all -- e.g. cmd/e2e-check's
// own direct invocation -- is completely unaffected.
func ParseEnv(raw string) map[string]ToolSetting {
	if raw == "" {
		return nil
	}
	var m map[string]ToolSetting
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil
	}
	return m
}

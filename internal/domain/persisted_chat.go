package domain

import "time"

// PersistedChat is one chat conversation a user has pinned to persist --
// unlike an ordinary session-only chat tab, its full history is saved
// server-side and reloaded automatically. Scoped to OwnerUserID. Only a
// pinned chat may have files attached (UploadedFile.ChatID); deleting it
// cascades to delete those files.
type PersistedChat struct {
	ID          string
	OwnerUserID string
	Title       string
	AgentID     string
	History     []ChatMessage
	// Thinking is the chat's own thinking-toggle value; nil follows the
	// active model's default. Sampling holds the chat's own sampling
	// overrides (unset fields follow the model).
	Thinking *bool
	Sampling ChatSampling
	// LastTokenUsage is the most recent completed turn's context-window
	// token-usage breakdown, kept alongside the chat so a reload can
	// repopulate the small usage ring without replaying the turn. Nil
	// means no turn has completed yet for this chat (or it was saved
	// before this field existed) -- the reload ring stays empty/zero in
	// that case, same as the existing, intentional client behavior.
	// Non-nil is the breakdown for the most recent completed turn.
	LastTokenUsage *ChatTokenUsage
	// ToolSettings holds this chat's own enable/network-access choice for
	// each individual MCP tool it has seen offered -- keyed
	// "<serverID>/<toolName>" (see ChatToolSetting's own doc comment for
	// why a tool name alone isn't a unique key). A nil/absent entry for a
	// tool (including every tool for a brand-new chat, or any chat that
	// existed before this field did) means that tool defaults to fully
	// enabled (Enabled=true, NetworkEnabled=true) -- there is no separate
	// "unset" state to persist, so a tool is only ever present here once a
	// user has actually changed it away from that default. Round-trips
	// the same way Sampling does: JSON-encoded into its own nullable
	// column, present only while the chat is pinned.
	ToolSettings map[string]ChatToolSetting
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// ChatToolSetting is one chat's own enable/network-access choice for one
// MCP tool. Keyed in PersistedChat.ToolSettings by "<serverID>/<toolName>"
// -- a tool name alone isn't unique across servers (e.g. two different
// relay rows can each expose a tool literally named "run_shell").
type ChatToolSetting struct {
	// Enabled is false to hide this tool from the model entirely for this
	// chat, true (the implicit default for any key absent from
	// ToolSettings) to offer it normally.
	Enabled bool
	// NetworkEnabled is only meaningful for a tool whose server is a
	// "stdio" MCPServer (see domain.MCPServer's Transport/Command doc
	// comments) -- each such server's own process reads it from
	// SE_CHAT_TOOL_SETTINGS_JSON and decides for itself what to do with
	// it (cmd/mcp-sandbox narrows run_python/run_go to install-only mode;
	// cmd/mcp-vision/cmd/mcp-audio refuse a tool outright instead, since
	// each calls a hosted model over the network to do its actual work);
	// harmless and ignored by any "http"-transport tool or any stdio
	// server that doesn't read it at all.
	NetworkEnabled bool
}

// ChatTokenUsage mirrors application.TokenUsage field-for-field (same
// names, same order, same types) so a plain type conversion between the
// two works in either direction.
type ChatTokenUsage struct {
	GlobalPromptTokens   int
	UserPromptTokens     int
	AgentPromptTokens    int
	ToolPromptTokens     int
	ToolDefinitionTokens int
	HistoryTokens        int
	MaxContextTokens     int
}

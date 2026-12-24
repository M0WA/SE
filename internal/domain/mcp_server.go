package domain

import "encoding/json"

// MCPServer is one admin-configured MCP (Model Context Protocol) server
// connection -- unlike the old ChatHook (one row = one script-backed tool),
// an MCPServer row is a CONNECTION exposing a dynamically-discovered set of
// tools. Multi-row, like EmbeddingHTTPEndpoint. See ChatService.Chat and
// ports.MCPToolProvider for how a turn discovers/calls tools per server.
type MCPServer struct {
	ID   string
	Name string // human label shown in the admin UI only, never sent to the model
	// Transport is "stdio" (a local process, spawned per chat turn -- see
	// ports.MCPToolProvider) or "http" (remote Streamable-HTTP, via BaseURL/APIKey).
	Transport string
	// Command/Args configure a "stdio" server -- Command runs directly
	// (never through a shell). Unlike ChatHook.Script's fixed script
	// directory, Command may be any path: same trust tier as configuring a
	// crawl schedule or an embedding endpoint's base URL.
	Command string
	Args    []string
	// BaseURL/APIKey configure an "http" server -- APIKey is optional, sent
	// as a Bearer token, opaque here (encryption happens in restapi).
	BaseURL string
	APIKey  string
	Enabled bool
	// Prompt is optional steering text for this server's tools collectively
	// -- injected as its own system message (after SystemPrompt) when this
	// server is active. MCP has no per-server prompt concept of its own, so
	// this is where a cross-tool workflow instruction lives (e.g. "after
	// searching, fetch results from different domains -- not just the
	// top-ranked ones -- until you can validate the answer across
	// independent sources; if a fetch is blocked, try a different domain").
	// Empty adds no message.
	Prompt string
	// WebGated ties this server's activation to the same effective
	// "Web" toggle that gates web-search context injection
	// (WebSearchEnabled/ChatOptions.WebSearch). false (default) means
	// active whenever Enabled is true, unaffected by the toggle.
	WebGated bool
	// NetworkGated ties a "stdio" server's *network access* to that same
	// Web toggle, independent of WebGated: the server itself
	// stays offered every turn (its non-network tools keep working with
	// Web off), but on a turn where Web is on, ChatService.Chat appends
	// "-network" and "-host-dns" to the spawned process's Args -- only
	// meaningful for a Command that understands those flags (today, only
	// cmd/mcp-sandbox). This is narrower than WebGated: that
	// gates the whole server; this gates only its network privilege, so
	// e.g. run_shell/run_python/run_go stay available with Web off, just
	// without egress. false (default) leaves Args exactly as configured,
	// every turn, unaffected by the toggle -- every pre-existing server's
	// behavior. No-op on an "http" server (nothing to append Args to).
	NetworkGated bool
	// SelfService is true for a row from a user's own personal server
	// store, false for the shared admin catalog -- set by the caller
	// merging both into one slice, never persisted. mcpclient refuses
	// "stdio" transport when true, defense-in-depth against a personal row
	// reaching local command execution.
	SelfService bool
	// RequireApproval gates every tool call owned by this server behind an
	// explicit human decision before it runs -- see
	// application.ChatOptions.OnApprovalNeeded and
	// restapi's POST /chat/jobs/{id}/approve. false (default) preserves
	// every pre-existing server's behavior exactly: a tool call runs at
	// once, no gate at all. Admin-settable on MCPServerStore rows,
	// user-settable on UserMCPServerStore rows -- same opt-in convention
	// as WebGated.
	RequireApproval bool
	// Kind distinguishes a row's connection style -- meaningful on both an
	// admin-configured (MCPServerStore) row and a self-service
	// (UserMCPServerStore) one; a relay row works the same way regardless
	// of which catalog it lives in. "" and MCPServerKindDirect both mean
	// the same thing (every row before this field existed): BaseURL is
	// whatever the owner typed in, reached directly, exactly as always --
	// see EffectiveKind. MCPServerKindRelay means this row is actually
	// served by this very instance, at /mcp-relay/{ID} (BaseURL is
	// computed and stored once at creation, never client-editable again --
	// see restapi/account_mcp_servers.go's and admin.go's
	// handle*MCPServers POST handlers), bridging real tool EXECUTION to a
	// separate host-agent binary that long-polls this instance over plain
	// outbound HTTPS (see internal/adapters/restapi/mcp_relay.go). An
	// admin-configured relay row is reachable by every user's chat, the
	// same as any other admin server; a self-service one only by its
	// owner's.
	Kind string
}

// MCPServerKindDirect/MCPServerKindRelay are the two values
// MCPServer.Kind may hold on a self-service row -- see that field's own
// doc comment. A fresh row always stores one of these two literally
// (never ""); EffectiveKind treats a legacy/blank value the same as
// MCPServerKindDirect so a row predating this field keeps working
// unchanged.
const (
	MCPServerKindDirect = "direct"
	MCPServerKindRelay  = "relay"
)

// EffectiveKind returns s.Kind, defaulting a blank value (every row
// created before Kind existed) to MCPServerKindDirect.
func (s MCPServer) EffectiveKind() string {
	if s.Kind == "" {
		return MCPServerKindDirect
	}
	return s.Kind
}

// MCPTool is one tool discovered from an active MCPServer's tools/list
// response this turn, tagged with its origin server (ServerID) for routing
// a tool call back. Not admin-configured; rediscovered every turn.
type MCPTool struct {
	ServerID    string
	ServerName  string
	Name        string
	Description string
	InputSchema json.RawMessage // raw JSON schema object, as the server declared it
}

// NewMCPServerID derives an ID from a display name the same way NewUserID
// does, appending the shortest numeric suffix that avoids colliding with
// existing.
func NewMCPServerID(name string, existing map[string]bool) string {
	return mintSlugID(name, existing, "mcp")
}

package main

// Checks for the per-chat, per-tool enable/network-access feature
// (domain.PersistedChat.ToolSettings, domain.ChatToolSetting) that
// replaced the old per-server WebGated/NetworkGated fields: a chat now
// decides, tool by tool, whether a tool is offered at all, independent
// of any other chat and independent of the server-wide Enabled flag on
// MCP Servers.

import "fmt"

// chatMCPToolCatalogEntry is one entry of GET /chat/mcp-tools' array
// response -- mirrors chatMCPToolResponse in
// internal/adapters/restapi/chat.go field for field.
type chatMCPToolCatalogEntry struct {
	ServerID        string `json:"server_id"`
	ServerName      string `json:"server_name"`
	ToolName        string `json:"tool_name"`
	NetworkRelevant bool   `json:"network_relevant"`
}

const pathChatMCPTools = "/chat/mcp-tools"

// findDatetimeToolCatalogEntry fetches GET /chat/mcp-tools (the signed-in
// session's own live tool catalog, same auth as POST /chat) and returns
// the entry for mcp-datetime's get_datetime tool -- the cheapest,
// network-free, always-on tool this codebase has, and one
// checkDatetimeTool elsewhere already proves is reliably called given the
// right prompt when nothing has disabled it. Skips (not fails) when this
// deployment has no mcp-datetime server configured, matching every other
// deployment-specific MCP check's own convention.
func (c *client) findDatetimeToolCatalogEntry() (chatMCPToolCatalogEntry, error) {
	var tools []chatMCPToolCatalogEntry
	if _, err := c.getJSON(pathChatMCPTools, &tools); err != nil {
		return chatMCPToolCatalogEntry{}, err
	}
	for _, t := range tools {
		if t.ToolName == "get_datetime" {
			return t, nil
		}
	}
	return chatMCPToolCatalogEntry{}, skip("no mcp-datetime server configured on this deployment (GET /chat/mcp-tools listed no get_datetime tool)")
}

// chatToolSettingsPatchBody builds a full-replace PATCH /account/api/chats/{id}
// body carrying chat's own title/history (agent_id always "" here, matching
// every other check that reuses c.testChatID -- it's never been given one)
// and the given tool_settings (nil clears every override back to the
// implicit default-on state, same convention as Sampling/Thinking).
func chatToolSettingsPatchBody(chat *pinnedChatResponse, toolSettings map[string]any) map[string]any {
	return map[string]any{
		"title": chat.Title, "agent_id": "", "history": chat.History,
		"tool_settings": toolSettings,
	}
}

// checkChatToolSettingDisablesTool proves domain.PersistedChat.ToolSettings
// actually takes effect on a real chat turn: disabling one tool via PATCH
// /account/api/chats/{id}'s tool_settings field makes a subsequent turn
// for that same pinned chat unable to call it at all, even when explicitly
// asked to -- proof the tool was never offered to the model at all, not
// just that the model chose not to call it. Resets tool_settings back to
// null afterward so it doesn't affect any other check reusing the same
// pinned chat.
func (c *client) checkChatToolSettingDisablesTool() error {
	if c.testChatID == "" {
		return skip(skipNoPinnedChat)
	}
	tool, err := c.findDatetimeToolCatalogEntry()
	if err != nil {
		return err
	}
	key := tool.ServerID + "/" + tool.ToolName

	chat, err := c.findPinnedChat(c.testChatID)
	if err != nil {
		return err
	}
	if _, err := c.patchJSON(pathAccountChats+"/"+c.testChatID, chatToolSettingsPatchBody(chat, map[string]any{
		key: map[string]any{"enabled": false, "network_enabled": true},
	}), nil); err != nil {
		return err
	}
	defer func() {
		_, _ = c.patchJSON(pathAccountChats+"/"+c.testChatID, chatToolSettingsPatchBody(chat, nil), nil)
	}()

	out, err := c.chatOnce("Use your datetime tool to tell me the current UTC year. Reply with just the 4-digit year.", chatOptions{chatID: c.testChatID})
	if err != nil {
		return err
	}
	for _, tr := range out.ToolResults {
		if tr.ToolName == tool.ToolName {
			return fmt.Errorf("expected %q to be disabled for this chat (tool_settings[%q].enabled=false), but it was still called", tool.ToolName, key)
		}
	}
	return nil
}

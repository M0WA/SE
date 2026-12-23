package application

import (
	"context"
	"encoding/json"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// toolDefsFrom builds the tools list offered to the model from this turn's
// discovered MCP tools. An empty InputSchema is defaulted to a bare
// no-properties object schema so the request never sends invalid JSON.
func toolDefsFrom(tools []domain.MCPTool) []domain.ToolDef {
	if len(tools) == 0 {
		return nil
	}
	out := make([]domain.ToolDef, len(tools))
	for i, t := range tools {
		params := t.InputSchema
		if len(params) == 0 {
			params = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		out[i] = domain.ToolDef{Name: t.Name, Description: t.Description, Parameters: params}
	}
	return out
}

// toolApproval is one tool's approval requirement for this turn, keyed by
// tool name in the map runToolCalls reads (see buildToolApprovals) --
// tool names are unique among the tools offered this turn, the same
// uniqueness mcpclient's own byTool map relies on (a later-registered
// collision is dropped entirely by mcpclient.Provider.Open, never
// reaching discoveredTools at all).
type toolApproval struct {
	serverName      string
	requireApproval bool
}

// buildToolApprovals builds runToolCalls' per-tool approval lookup from
// this turn's discovered tools (ServerID/ServerName per domain.MCPTool)
// and active servers (RequireApproval per domain.MCPServer) -- built once
// per turn, before the tool-calling loop starts, since both inputs are
// already fixed by then (see ChatService.Chat).
func buildToolApprovals(tools []domain.MCPTool, servers []domain.MCPServer) map[string]toolApproval {
	byServerID := make(map[string]domain.MCPServer, len(servers))
	for _, s := range servers {
		byServerID[s.ID] = s
	}
	out := make(map[string]toolApproval, len(tools))
	for _, t := range tools {
		out[t.Name] = toolApproval{serverName: t.ServerName, requireApproval: byServerID[t.ServerID].RequireApproval}
	}
	return out
}

// runToolCalls runs every call against session, producing exactly one
// ToolCallResult per input call, even a failed one, so
// toolResultMessages' one-message-per-tool_call invariant holds. A nil
// session fails every call the same way an erroring one would.
//
// Before a call actually reaches session.CallTool, approvals is consulted:
// a tool whose owning server has RequireApproval set is gated behind
// onApprovalNeeded (ChatOptions.OnApprovalNeeded), called with this turn's
// context, the owning server's name, the tool name, and the model-supplied
// raw arguments JSON. The call proceeds only when onApprovalNeeded returns
// approved=true; everything else -- a denial, an error from the callback,
// or RequireApproval set with no callback wired at all -- fails CLOSED
// (the call never runs), reported as a plain ToolCallResult.Err so it
// reads as a clear denial/misconfiguration, never as a bug that looks
// like the tool itself errored.
func runToolCalls(ctx context.Context, session ports.MCPSession, calls []domain.ToolCall, approvals map[string]toolApproval, onApprovalNeeded func(ctx context.Context, serverName, toolName, argumentsJSON string) (bool, error)) []domain.ToolCallResult {
	results := make([]domain.ToolCallResult, len(calls))
	for i, c := range calls {
		results[i] = domain.ToolCallResult{ToolName: c.Name, ToolCallID: c.ID, Arguments: c.Arguments}
		if a := approvals[c.Name]; a.requireApproval {
			if onApprovalNeeded == nil {
				results[i].Err = "denied: this tool requires approval, but no approval handler is configured for this turn"
				continue
			}
			approved, err := onApprovalNeeded(ctx, a.serverName, c.Name, c.Arguments)
			if err != nil {
				results[i].Err = "denied: approval check failed: " + err.Error()
				continue
			}
			if !approved {
				results[i].Err = "denied: the user did not approve this tool call"
				continue
			}
		}
		if session == nil {
			results[i].Err = "no MCP tool session is active for this turn"
			continue
		}
		output, err := session.CallTool(ctx, c.Name, c.Arguments)
		if err != nil {
			results[i].Err = err.Error()
			continue
		}
		results[i].Output = output
	}
	return results
}

// toolResultMessages builds one ChatMessage{Role: ChatRoleTool} per
// result, correlated via ToolCallID -- native tool-calling expects exactly
// one such message per preceding tool_call (see runToolCalls). A
// failed/skipped call carries its Err text instead of Output.
func toolResultMessages(results []domain.ToolCallResult) []domain.ChatMessage {
	out := make([]domain.ChatMessage, len(results))
	for i, r := range results {
		content := r.Output
		if r.Err != "" {
			content = "error: " + r.Err
		}
		out[i] = domain.ChatMessage{
			Role:       domain.ChatRoleTool,
			Content:    domain.TruncateWithNote(content, maxHookOutputCharsForModel),
			ToolCallID: r.ToolCallID,
		}
	}
	return out
}

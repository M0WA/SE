package mcpshared

import "github.com/modelcontextprotocol/go-sdk/mcp"

// ToolResult builds a tool call's result from (text, err): a plain text
// result when err is nil, an IsError result carrying err's own message
// when it isn't -- the one shape every first-party stdio MCP server
// returns its own tool handlers' results in. Called "toolResult" (not
// "ToolResult") by each binary before this package existed; kept as a
// thin, zero-behavior-change extraction of that exact same function.
func ToolResult(text string, err error) (*mcp.CallToolResult, any, error) {
	if err != nil {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil, nil
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
}

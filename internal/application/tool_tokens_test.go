package application

import (
	"context"
	"strings"
	"testing"

	"searchengine/internal/domain"
)

func TestEstimateToolTokens(t *testing.T) {
	if got := estimateToolTokens(nil); got != 0 {
		t.Errorf("no tools: %d, want 0", got)
	}
	tools := []domain.ToolDef{{Name: "ab", Description: strings.Repeat("x", 100), Parameters: []byte(`{"type":"object"}`)}}
	want := (2 + 100 + len(`{"type":"object"}`) + toolDefinitionOverheadChars) / domain.ApproxCharsPerToken
	if got := estimateToolTokens(tools); got != want {
		t.Errorf("estimateToolTokens = %d, want %d", got, want)
	}
}

// TestChatService_TokenUsage_CountsToolDefinitions proves the tool definitions that travel with
// every request are part of the breakdown, and are zero without active tools.
func TestChatService_TokenUsage_CountsToolDefinitions(t *testing.T) {
	endpoints := &fakeChatEndpointStore{endpoint: domain.ChatEndpoint{Enabled: true, WebSearchEnabled: true}}
	completer, servers, provider := mcpEnvTestFixtures()
	completer.responses = []domain.ChatMessage{plainMessage("done")}
	svc := NewChatService(endpoints, completer, servers, provider, nil, nil, nil, VisionConfig{})
	res, err := svc.Chat(context.Background(), []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "hi"}}, ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if want := estimateToolTokens(toolDefsFrom(provider.tools)); want == 0 || res.TokenUsage.ToolDefinitionTokens != want {
		t.Errorf("ToolDefinitionTokens = %d, want %d", res.TokenUsage.ToolDefinitionTokens, want)
	}

	plain := NewChatService(&fakeChatEndpointStore{endpoint: domain.ChatEndpoint{Enabled: true, WebSearchEnabled: true}}, &fakeChatCompleter{answer: "ok"}, nil, nil, nil, nil, nil, VisionConfig{})
	res, err = plain.Chat(context.Background(), []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "hi"}}, ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.TokenUsage.ToolDefinitionTokens != 0 {
		t.Errorf("no tools: ToolDefinitionTokens = %d, want 0", res.TokenUsage.ToolDefinitionTokens)
	}
}

// TestChatService_ToolDefinitionsAreReservedOutOfTheContextBudget proves history is trimmed to
// the budget left after the tool definitions, not the whole budget.
func TestChatService_ToolDefinitionsAreReservedOutOfTheContextBudget(t *testing.T) {
	history := []domain.ChatMessage{
		{Role: domain.ChatRoleUser, Content: strings.Repeat("a", 300)},
		{Role: domain.ChatRoleAssistant, Content: strings.Repeat("b", 300)},
		{Role: domain.ChatRoleUser, Content: "latest"},
	}
	// Budget that fits all three messages when no tools are sent.
	budget := estimateTokens(history) + 5

	run := func(withTools bool) ChatResult {
		endpoints := &fakeChatEndpointStore{endpoint: domain.ChatEndpoint{Enabled: true, WebSearchEnabled: true, MaxContextTokens: budget}}
		var svc *ChatService
		if withTools {
			completer, servers, provider := mcpEnvTestFixtures()
			completer.responses = []domain.ChatMessage{plainMessage("done")}
			provider.tools = []domain.MCPTool{mcpTool("big_tool", strings.Repeat("d", 600))}
			svc = NewChatService(endpoints, completer, servers, provider, nil, nil, nil, VisionConfig{})
		} else {
			svc = NewChatService(endpoints, &fakeChatCompleter{answer: "ok"}, nil, nil, nil, nil, nil, VisionConfig{})
		}
		res, err := svc.Chat(context.Background(), history, ChatOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := run(false); res.ContextTrimmed {
		t.Fatalf("without tools the history must fit the budget, got trimmed (usage %+v)", res.TokenUsage)
	}
	res := run(true)
	if !res.ContextTrimmed {
		t.Errorf("with large tool definitions the history must be trimmed (usage %+v)", res.TokenUsage)
	}
	if res.TokenUsage.ToolDefinitionTokens <= 0 || res.TokenUsage.HistoryTokens >= estimateTokens(history) {
		t.Errorf("unexpected usage with tools: %+v", res.TokenUsage)
	}
}

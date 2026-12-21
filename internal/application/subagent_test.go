package application

import (
	"context"
	"testing"

	"searchengine/internal/domain"
)

func TestIsAgentServer(t *testing.T) {
	cases := []struct {
		name string
		srv  domain.MCPServer
		want bool
	}{
		{"absolute path", domain.MCPServer{Transport: "stdio", Command: "/usr/bin/searchengine-mcp-agent"}, true},
		{"bare command", domain.MCPServer{Transport: "stdio", Command: "mcp-agent"}, true},
		{"go run arg", domain.MCPServer{Transport: "stdio", Command: "go", Args: []string{"run", "./cmd/mcp-agent"}}, true},
		{"http transport same name", domain.MCPServer{Transport: "http", Command: "/usr/bin/mcp-agent", Args: []string{"mcp-agent"}}, false},
		{"unrelated", domain.MCPServer{Transport: "stdio", Command: "/usr/bin/searchengine-mcp-web", Args: []string{"-x"}}, false},
		{"flag arg is not a suffix match", domain.MCPServer{Transport: "stdio", Command: "mcp-files", Args: []string{"-base-url", "http://x"}}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := isAgentServer(c.srv); got != c.want {
				t.Errorf("isAgentServer = %v, want %v", got, c.want)
			}
		})
	}
}

func TestWithoutAgentServersAndTools(t *testing.T) {
	servers := withoutAgentServers([]domain.MCPServer{
		{ID: "a", Transport: "stdio", Command: "mcp-agent"},
		{ID: "w", Transport: "stdio", Command: "mcp-web"},
	})
	if len(servers) != 1 || servers[0].ID != "w" {
		t.Errorf("unexpected servers: %+v", servers)
	}
	tools := withoutAgentTools([]domain.MCPTool{mcpTool("ask_agent", ""), mcpTool("ask_agents", ""), mcpTool("web_search", "")})
	if len(tools) != 1 || tools[0].Name != "web_search" {
		t.Errorf("unexpected tools: %+v", tools)
	}
}

// subAgentFixture wires a ChatService with an mcp-agent server and an
// mcp-web server whose provider offers ask_agent/ask_agents plus
// web_search, and a counting ensurer.
func subAgentFixture() (*ChatService, *fakeChatCompleter, *fakeMCPToolProvider, *fakeEnsurer) {
	completer := &fakeChatCompleter{answer: "ok"}
	servers := &fakeMCPServerStore{servers: []domain.MCPServer{
		{ID: "agent", Name: "agent", Transport: "stdio", Command: "/usr/bin/searchengine-mcp-agent", Enabled: true, Prompt: "agent prompt"},
		{ID: "web", Name: "web", Transport: "stdio", Command: "mcp-web", Enabled: true},
	}}
	provider := &fakeMCPToolProvider{tools: []domain.MCPTool{
		mcpTool("ask_agent", "delegate"), mcpTool("ask_agents", "delegate many"), mcpTool("web_search", "search"),
	}}
	endpoints := &fakeChatEndpointStore{endpoint: domain.ChatEndpoint{Enabled: true, Model: "default-model"}}
	svc := NewChatService(endpoints, completer, servers, provider, nil, nil, &fakeChatModelStore{models: testModels}, VisionConfig{})
	svc.SetActiveChatModelStore(&fakeActiveChatModelStore{rec: domain.ActiveChatModel{ModelID: "fast"}})
	ens := &fakeEnsurer{}
	svc.SetChatModelEnsurer(ens)
	return svc, completer, provider, ens
}

var subAgentHistory = []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "task"}}

func TestChatService_SkipModelEnsure(t *testing.T) {
	svc, _, _, ens := subAgentFixture()
	if _, err := svc.Chat(context.Background(), subAgentHistory, ChatOptions{SkipModelEnsure: true}); err != nil {
		t.Fatal(err)
	}
	if len(ens.calls) != 0 {
		t.Errorf("ensurer must be skipped, got %v", ens.calls)
	}
	if _, err := svc.Chat(context.Background(), subAgentHistory, ChatOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(ens.calls) != 1 || ens.calls[0] != "fast-upstream" {
		t.Errorf("ensurer must still run without SkipModelEnsure, got %v", ens.calls)
	}
}

func TestChatService_SkipModelEnsure_StillUsesActiveModel(t *testing.T) {
	svc, completer, _, ens := subAgentFixture()
	if _, err := svc.Chat(context.Background(), subAgentHistory, ChatOptions{SkipModelEnsure: true}); err != nil {
		t.Fatal(err)
	}
	if completer.calledEndpt.Model != "fast-upstream" || len(ens.calls) != 0 {
		t.Errorf("model = %q, ensure calls = %v", completer.calledEndpt.Model, ens.calls)
	}
}

func TestChatService_SubAgent_DropsAgentServerAndToolsKeepsOthers(t *testing.T) {
	svc, completer, provider, _ := subAgentFixture()
	if _, err := svc.Chat(context.Background(), subAgentHistory, ChatOptions{SubAgent: true, AgentAccessToken: "tok"}); err != nil {
		t.Fatal(err)
	}
	if len(provider.openedServers) != 1 || provider.openedServers[0].ID != "web" {
		t.Errorf("expected only the web server opened, got %+v", provider.openedServers)
	}
	if len(completer.calledTools) != 1 || completer.calledTools[0].Name != "web_search" {
		t.Errorf("expected only web_search offered, got %+v", completer.calledTools)
	}
	for _, m := range completer.calledWith {
		if m.Content == "agent prompt" {
			t.Error("agent server prompt must not reach a sub-run")
		}
	}
}

func TestChatService_SubAgent_NeverExportsAgentToken(t *testing.T) {
	svc, _, provider, _ := subAgentFixture()
	if _, err := svc.Chat(context.Background(), subAgentHistory, ChatOptions{SubAgent: true, AgentAccessToken: "tok"}); err != nil {
		t.Fatal(err)
	}
	if v, ok := provider.openedEnv["SE_AGENT_API_TOKEN"]; ok {
		t.Errorf("sub-run env must not carry SE_AGENT_API_TOKEN, got %q", v)
	}
}

func TestChatService_ParentTurn_ExportsAgentTokenAndKeepsAgentServer(t *testing.T) {
	svc, completer, provider, _ := subAgentFixture()
	if _, err := svc.Chat(context.Background(), subAgentHistory, ChatOptions{AgentAccessToken: "tok"}); err != nil {
		t.Fatal(err)
	}
	if got := provider.openedEnv["SE_AGENT_API_TOKEN"]; got != "tok" {
		t.Errorf("env token = %q", got)
	}
	if len(provider.openedServers) != 2 || len(completer.calledTools) != 3 {
		t.Errorf("parent must keep every server/tool: servers=%d tools=%d", len(provider.openedServers), len(completer.calledTools))
	}
	if _, err := svc.Chat(context.Background(), subAgentHistory, ChatOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, ok := provider.openedEnv["SE_AGENT_API_TOKEN"]; ok {
		t.Error("empty AgentAccessToken must not set the env var")
	}
}

func TestChatService_SubAgentSystemPrompt_OnlyForSubAgent(t *testing.T) {
	svc, completer, _, _ := subAgentFixture()
	if _, err := svc.Chat(context.Background(), subAgentHistory, ChatOptions{SubAgent: true}); err != nil {
		t.Fatal(err)
	}
	count := func() int {
		n := 0
		for _, m := range completer.calledWith {
			if m.Role == domain.ChatRoleSystem && m.Content == subAgentSystemPrompt {
				n++
			}
		}
		return n
	}
	if count() != 1 || completer.calledWith[0].Content != subAgentSystemPrompt {
		t.Errorf("sub-run must lead with exactly one sub-agent prompt: %+v", completer.calledWith)
	}
	if _, err := svc.Chat(context.Background(), subAgentHistory, ChatOptions{}); err != nil {
		t.Fatal(err)
	}
	if count() != 0 {
		t.Error("parent turn must not get the sub-agent prompt")
	}
}

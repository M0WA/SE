package application

import (
	"context"
	"strings"
	"testing"

	"searchengine/internal/domain"
)

func boolPtr(b bool) *bool { return &b }

func systemContents(msgs []domain.ChatMessage) []string {
	var out []string
	for _, m := range msgs {
		if m.Role == domain.ChatRoleSystem {
			out = append(out, m.Content)
		}
	}
	return out
}

func TestNoWebSystemPromptWording(t *testing.T) {
	for _, want := range []string{"Internet access is switched off", "installing the dependencies", "sandbox", "refuse"} {
		if !strings.Contains(noWebSystemPrompt, want) {
			t.Errorf("noWebSystemPrompt must mention %q", want)
		}
	}
}

func TestChatService_WebOff_AppendsNoWebPromptLast(t *testing.T) {
	endpoints := &fakeChatEndpointStore{endpoint: domain.ChatEndpoint{Enabled: true, SystemPrompt: "global"}}
	completer := &fakeChatCompleter{answer: "ok"}
	servers := &fakeMCPServerStore{servers: []domain.MCPServer{
		{ID: "s", Name: "files", Transport: "stdio", Command: "mcp-files", Enabled: true, Prompt: "server prompt"},
	}}
	svc := NewChatService(endpoints, completer, servers, &fakeMCPToolProvider{}, nil, nil, nil, VisionConfig{})
	history := []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "hi"}}
	res, err := svc.Chat(context.Background(), history, ChatOptions{UserCustomPrompt: "user prompt"})
	if err != nil {
		t.Fatal(err)
	}
	got := systemContents(completer.calledWith)
	want := []string{"global", "user prompt", "server prompt", noWebSystemPrompt}
	if len(got) != len(want) {
		t.Fatalf("system messages = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("system message %d = %q, want %q", i, got[i], want[i])
		}
	}
	// Built in, so it is attributed to the global prompt, never to the user's.
	if res.TokenUsage.GlobalPromptTokens <= estimateTokens([]domain.ChatMessage{{Role: domain.ChatRoleSystem, Content: "global"}}) {
		t.Errorf("GlobalPromptTokens %d does not include the no-web prompt", res.TokenUsage.GlobalPromptTokens)
	}
}

func TestChatService_WebOn_OmitsNoWebPrompt(t *testing.T) {
	cases := []struct {
		name     string
		endpoint bool
		opt      *bool
	}{
		{"admin default on", true, nil},
		{"per-question on over admin off", false, boolPtr(true)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			endpoints := &fakeChatEndpointStore{endpoint: domain.ChatEndpoint{Enabled: true, WebSearchEnabled: c.endpoint}}
			completer := &fakeChatCompleter{answer: "ok"}
			svc := NewChatService(endpoints, completer, nil, nil, nil, nil, nil, VisionConfig{})
			if _, err := svc.Chat(context.Background(), []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "hi"}}, ChatOptions{WebSearch: c.opt}); err != nil {
				t.Fatal(err)
			}
			if got := systemContents(completer.calledWith); len(got) != 0 {
				t.Errorf("web is on but system messages were sent: %q", got)
			}
		})
	}
}

func TestChatService_PerQuestionOffOverridesAdminOn(t *testing.T) {
	endpoints := &fakeChatEndpointStore{endpoint: domain.ChatEndpoint{Enabled: true, WebSearchEnabled: true}}
	completer := &fakeChatCompleter{answer: "ok"}
	svc := NewChatService(endpoints, completer, nil, nil, nil, nil, nil, VisionConfig{})
	if _, err := svc.Chat(context.Background(), []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "hi"}}, ChatOptions{WebSearch: boolPtr(false)}); err != nil {
		t.Fatal(err)
	}
	got := systemContents(completer.calledWith)
	if len(got) != 1 || got[0] != noWebSystemPrompt {
		t.Errorf("system messages = %q, want only the no-web prompt", got)
	}
}

func TestChatService_SubAgentWebOff_AlsoGetsNoWebPrompt(t *testing.T) {
	svc, completer, _, _ := subAgentFixture()
	if _, err := svc.Chat(context.Background(), []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "task"}}, ChatOptions{SubAgent: true, WebSearch: boolPtr(false)}); err != nil {
		t.Fatal(err)
	}
	got := systemContents(completer.calledWith)
	if len(got) == 0 || got[len(got)-1] != noWebSystemPrompt {
		t.Errorf("sub-run system messages = %q, want the no-web prompt last", got)
	}
}

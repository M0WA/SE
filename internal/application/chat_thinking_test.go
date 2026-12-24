package application

import (
	"context"
	"errors"
	"strings"
	"testing"

	"searchengine/internal/domain"
)

func withReasoning(m domain.ChatMessage, reasoning string) domain.ChatMessage {
	m.Reasoning = reasoning
	return m
}

func thinkingTestService(completer *fakeChatCompleter, withTools bool) *ChatService {
	endpoints := &fakeChatEndpointStore{endpoint: domain.ChatEndpoint{Enabled: true, SystemPrompt: "be brief"}}
	if !withTools {
		return NewChatService(endpoints, completer, nil, nil, nil, nil, nil, VisionConfig{})
	}
	servers := &fakeMCPServerStore{servers: []domain.MCPServer{{ID: "1", Name: "web", Transport: "stdio", Command: "mcp-web", Enabled: true}}}
	provider := &fakeMCPToolProvider{
		tools:   []domain.MCPTool{mcpTool("web_search", "Search the web.")},
		session: &fakeMCPSession{outputs: map[string]string{"web_search": "some results"}},
	}
	return NewChatService(endpoints, completer, servers, provider, nil, nil, nil, VisionConfig{})
}

// assertNoReasoningInPrompts fails when any message of any completion call
// carries Reasoning or contains marker in its content.
func assertNoReasoningInPrompts(t *testing.T, completer *fakeChatCompleter, marker string) {
	t.Helper()
	for i, call := range completer.allCalls {
		for j, m := range call {
			if m.Reasoning != "" || strings.Contains(m.Content, marker) {
				t.Errorf("call %d message %d carries thinking: %+v", i, j, m)
			}
		}
	}
}

func TestChatService_Thinking_SingleCompletion(t *testing.T) {
	completer := &fakeChatCompleter{response: withReasoning(plainMessage("42"), "let me think about it")}
	svc := thinkingTestService(completer, false)
	result, err := svc.Chat(context.Background(), []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "q"}}, ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Answer != "42" {
		t.Errorf("Answer = %q", result.Answer)
	}
	want := []domain.ReasoningBlock{{Round: 1, Text: "let me think about it"}}
	if len(result.Thinking) != 1 || result.Thinking[0] != want[0] {
		t.Errorf("Thinking = %+v, want %+v", result.Thinking, want)
	}
}

func TestChatService_Thinking_AbsentOrBlankYieldsNone(t *testing.T) {
	for _, r := range []string{"", "  \n\t"} {
		completer := &fakeChatCompleter{response: withReasoning(plainMessage("42"), r)}
		result, err := thinkingTestService(completer, false).Chat(context.Background(), []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "q"}}, ChatOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Thinking) != 0 {
			t.Errorf("reasoning %q: Thinking = %+v, want none", r, result.Thinking)
		}
	}
}

func TestChatService_Thinking_MultiRoundNeverFedBack(t *testing.T) {
	const m1, m2, m3 = "THINK-ONE-secret", "THINK-TWO-secret", "THINK-THREE-secret"
	completer := &fakeChatCompleter{responses: []domain.ChatMessage{
		withReasoning(toolCallMessage("c1", "web_search", argsJSON("query", "x")), m1),
		plainMessage("round two has no reasoning but a tool call next"),
		withReasoning(plainMessage("final"), m3),
	}}
	completer.responses[1] = withReasoning(toolCallMessage("c2", "web_search", argsJSON("query", "y")), m2)
	svc := thinkingTestService(completer, true)

	history := []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "q"}}
	result, err := svc.Chat(context.Background(), history, ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Answer != "final" {
		t.Fatalf("Answer = %q", result.Answer)
	}
	if len(result.Thinking) != 3 {
		t.Fatalf("Thinking = %+v, want 3 blocks", result.Thinking)
	}
	for i, want := range []domain.ReasoningBlock{{Round: 1, Text: m1}, {Round: 2, Text: m2}, {Round: 3, Text: m3}} {
		if result.Thinking[i] != want {
			t.Errorf("Thinking[%d] = %+v, want %+v", i, result.Thinking[i], want)
		}
	}
	if len(result.ToolResults) != 2 {
		t.Errorf("ToolResults = %+v, want 2", result.ToolResults)
	}
	if len(completer.allCalls) != 3 {
		t.Fatalf("calls = %d, want 3", len(completer.allCalls))
	}
	for _, m := range []string{m1, m2, m3} {
		assertNoReasoningInPrompts(t, completer, m)
	}
	// The assistant tool-call messages DO go back (as today), without thinking.
	if got := completer.allCalls[1]; len(got) < 3 || len(got[len(got)-2].ToolCalls) != 1 {
		t.Errorf("follow-up lost the tool-call turn: %+v", got)
	}
}

func TestChatService_Thinking_NotInTokenUsageOrTrimming(t *testing.T) {
	history := []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "hello there"}}
	run := func(reasoning string) ChatResult {
		completer := &fakeChatCompleter{response: withReasoning(plainMessage("ok"), reasoning)}
		svc := thinkingTestService(completer, false)
		svc.endpoints = &fakeChatEndpointStore{endpoint: domain.ChatEndpoint{Enabled: true, SystemPrompt: "be brief", MaxContextTokens: 1000}}
		res, err := svc.Chat(context.Background(), history, ChatOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	plain, thinking := run(""), run(strings.Repeat("deep thought ", 5000))
	if plain.TokenUsage != thinking.TokenUsage {
		t.Errorf("TokenUsage differs: %+v vs %+v", plain.TokenUsage, thinking.TokenUsage)
	}
	if plain.ContextTrimmed != thinking.ContextTrimmed || thinking.ContextTrimmed {
		t.Errorf("ContextTrimmed plain=%v thinking=%v", plain.ContextTrimmed, thinking.ContextTrimmed)
	}
	if len(thinking.Thinking) != 1 {
		t.Errorf("Thinking = %d blocks, want 1", len(thinking.Thinking))
	}
}

func TestChatService_Thinking_ForceFinalAndLeakRetryRecorded(t *testing.T) {
	// Pending tool call after the round cap forces a tools-free final call;
	// its reasoning is recorded too, and never appears in a prompt.
	responses := make([]domain.ChatMessage, 0, maxHookFollowUpRounds+3)
	for i := 0; i < maxHookFollowUpRounds+1; i++ {
		responses = append(responses, narratedToolCallMessage("again", "c", "web_search", argsJSON("query", "q")))
	}
	responses[0] = withReasoning(responses[0], "FIRST-secret")
	responses = append(responses, withReasoning(plainMessage("done"), "FINAL-secret"))
	completer := &fakeChatCompleter{responses: responses}
	result, err := thinkingTestService(completer, true).Chat(context.Background(), []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "q"}}, ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Answer != "done" || len(result.Thinking) != 2 {
		t.Fatalf("answer %q thinking %+v", result.Answer, result.Thinking)
	}
	if result.Thinking[0].Round != 1 || result.Thinking[1].Round != maxHookFollowUpRounds+2 {
		t.Errorf("rounds = %d, %d", result.Thinking[0].Round, result.Thinking[1].Round)
	}
	assertNoReasoningInPrompts(t, completer, "-secret")

	// Leaked-tool-call retry: both attempts' reasoning is recorded, the nudge
	// round carries no thinking.
	leak := withReasoning(plainMessage(`<tool_call>{"name":"web_search","arguments":{}}</tool_call>`), "LEAK-secret")
	completer = &fakeChatCompleter{responses: []domain.ChatMessage{leak, withReasoning(plainMessage("fixed"), "RETRY-secret")}}
	result, err = thinkingTestService(completer, true).Chat(context.Background(), []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "q"}}, ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Thinking) != 2 || result.Thinking[0].Round != 1 || result.Thinking[1].Round != 2 {
		t.Fatalf("Thinking = %+v", result.Thinking)
	}
	assertNoReasoningInPrompts(t, completer, "-secret")
}

func TestChatService_Thinking_SubAgentDiscarded(t *testing.T) {
	completer := &fakeChatCompleter{response: withReasoning(plainMessage("sub answer"), "sub thoughts")}
	result, err := thinkingTestService(completer, false).Chat(context.Background(),
		[]domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "task"}}, ChatOptions{SubAgent: true})
	if err != nil {
		t.Fatal(err)
	}
	if result.Answer != "sub answer" || len(result.Thinking) != 0 {
		t.Errorf("answer %q thinking %+v: a sub-run must return the answer only", result.Answer, result.Thinking)
	}
}

func TestReasoningRecorder_ErrorPassesThroughUncounted(t *testing.T) {
	boom := errors.New("boom")
	r := &reasoningRecorder{inner: &fakeChatCompleter{err: boom}}
	if _, err := r.Complete(context.Background(), domain.ChatEndpoint{}, nil, nil); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if r.calls != 0 || len(r.blocks) != 0 {
		t.Errorf("a failed call must not be counted: calls=%d blocks=%v", r.calls, r.blocks)
	}
}

// assertNoExtrasReachedPrompt checks that no message in any completion call
// still carries persisted extras (thinking/tool-result records) or their
// marker text in its content.
func assertNoExtrasReachedPrompt(t *testing.T, calls [][]domain.ChatMessage) {
	t.Helper()
	for i, call := range calls {
		for _, m := range call {
			if m.HasExtras() {
				t.Errorf("call %d: message still carries extras: %+v", i, m)
			}
			for _, marker := range []string{"THINK-MARKER", "OUT-MARKER", "ARGS-MARKER", "ERR-MARKER", "EXTRA-MARKER"} {
				if strings.Contains(m.Content, marker) {
					t.Errorf("call %d: %q reached the prompt", i, marker)
				}
			}
		}
	}
}

// A pinned chat stores each assistant message's display-only thinking blocks
// and tool results; they must never reach the model: not in any completion
// call (first call, tool follow-up, forced final), not in the token estimate
// and not in the trim budget.
func TestChatService_PersistedExtrasNeverReachThePromptOrBudget(t *testing.T) {
	completer := &fakeChatCompleter{responses: []domain.ChatMessage{
		toolCallMessage("c1", "web_search", argsJSON("query", "x")), plainMessage("final"),
	}}
	svc := thinkingTestService(completer, true)
	big := strings.Repeat("EXTRA-MARKER ", 5000)
	withExtras := []domain.ChatMessage{
		{Role: domain.ChatRoleUser, Content: "one"},
		{Role: domain.ChatRoleAssistant, Content: "answer one",
			Thinking:    []domain.ReasoningBlock{{Round: 1, Text: "THINK-MARKER " + big}},
			ToolResults: []domain.ToolResultRecord{{ToolName: "web_search", Arguments: "ARGS-MARKER", Output: "OUT-MARKER " + big, Err: "ERR-MARKER"}}},
		{Role: domain.ChatRoleUser, Content: "two"},
	}
	res, err := svc.Chat(context.Background(), withExtras, ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	assertNoExtrasReachedPrompt(t, completer.allCalls)
	if len(completer.allCalls) != 2 {
		t.Fatalf("calls = %d", len(completer.allCalls))
	}
	if !withExtras[1].HasExtras() {
		t.Error("the caller's slice must not be modified")
	}
	// Same token accounting as the plain history.
	completer2 := &fakeChatCompleter{responses: []domain.ChatMessage{
		toolCallMessage("c1", "web_search", argsJSON("query", "x")), plainMessage("final"),
	}}
	plain := []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "one"}, {Role: domain.ChatRoleAssistant, Content: "answer one"}, {Role: domain.ChatRoleUser, Content: "two"}}
	res2, err := thinkingTestService(completer2, true).Chat(context.Background(), plain, ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.TokenUsage != res2.TokenUsage {
		t.Errorf("extras changed token usage: %+v vs %+v", res.TokenUsage, res2.TokenUsage)
	}
}

func TestChatService_PersistedExtrasDoNotTriggerTrimming(t *testing.T) {
	completer := &fakeChatCompleter{answer: "ok"}
	endpoints := &fakeChatEndpointStore{endpoint: domain.ChatEndpoint{WebSearchEnabled: true, Enabled: true, MaxContextTokens: 100}}
	svc := NewChatService(endpoints, completer, nil, nil, nil, nil, nil, VisionConfig{})
	history := []domain.ChatMessage{
		{Role: domain.ChatRoleUser, Content: "one"},
		{Role: domain.ChatRoleAssistant, Content: "a", Thinking: []domain.ReasoningBlock{{Round: 1, Text: strings.Repeat("x", 100000)}}},
		{Role: domain.ChatRoleUser, Content: "two"},
	}
	res, err := svc.Chat(context.Background(), history, ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.ContextTrimmed || len(completer.calledWith) != 3 {
		t.Errorf("trimmed=%v messages=%d", res.ContextTrimmed, len(completer.calledWith))
	}
}

func TestChatService_PersistedExtrasStrippedForSubAgent(t *testing.T) {
	completer := &fakeChatCompleter{answer: "ok"}
	history := []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "task"}, {Role: domain.ChatRoleAssistant, Content: "a", Thinking: []domain.ReasoningBlock{{Round: 1, Text: "SUB-THINK"}}}}
	if _, err := thinkingTestService(completer, false).Chat(context.Background(), history, ChatOptions{SubAgent: true}); err != nil {
		t.Fatal(err)
	}
	for _, m := range completer.calledWith {
		if m.HasExtras() {
			t.Errorf("sub-agent prompt carries extras: %+v", m)
		}
	}
}

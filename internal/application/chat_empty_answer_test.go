package application

import (
	"context"
	"errors"
	"strings"
	"testing"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// emptyAnswerService builds a ChatService over completer, with a "web" MCP
// server offering web_search when withTools is true.
func emptyAnswerService(completer *fakeChatCompleter, withTools bool) *ChatService {
	endpoints := &fakeChatEndpointStore{endpoint: domain.ChatEndpoint{Enabled: true}}
	if !withTools {
		return NewChatService(endpoints, completer, nil, nil, nil, nil, nil, VisionConfig{Settings: nil, InternalAPIKey: ""})
	}
	servers := &fakeMCPServerStore{servers: []domain.MCPServer{
		{ID: "1", Name: "web", Transport: "stdio", Command: "mcp-web", Enabled: true},
	}}
	provider := &fakeMCPToolProvider{
		tools:   []domain.MCPTool{mcpTool("web_search", "Search the web.")},
		session: &fakeMCPSession{outputs: map[string]string{"web_search": "some results"}},
	}
	return NewChatService(endpoints, completer, servers, provider, nil, nil, nil, VisionConfig{Settings: nil, InternalAPIKey: ""})
}

var emptyAnswerHistory = []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "hello?"}}

func TestChatService_EmptyAnswer_NoToolsRetriesOnceAndUsesRetryAnswer(t *testing.T) {
	completer := &fakeChatCompleter{responses: []domain.ChatMessage{plainMessage(""), plainMessage("Hi there.")}}
	result, err := emptyAnswerService(completer, false).Chat(context.Background(), emptyAnswerHistory, ChatOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Answer != "Hi there." || result.EmptyAnswer {
		t.Fatalf("got answer %q EmptyAnswer=%v, want the retry's answer", result.Answer, result.EmptyAnswer)
	}
	if len(completer.allCalls) != 2 {
		t.Fatalf("want 2 Complete calls (initial + retry), got %d", len(completer.allCalls))
	}
	if len(completer.allTools[1]) != 0 {
		t.Fatalf("the retry must offer no tools, got %v", completer.allTools[1])
	}
	if len(completer.allCalls[1]) != len(completer.allCalls[0]) {
		t.Fatalf("the retry must resend the same messages: %d vs %d", len(completer.allCalls[1]), len(completer.allCalls[0]))
	}
}

func TestChatService_EmptyAnswer_NoToolsEmptyTwiceSetsFlag(t *testing.T) {
	completer := &fakeChatCompleter{responses: []domain.ChatMessage{plainMessage(""), plainMessage("  \n ")}}
	result, err := emptyAnswerService(completer, false).Chat(context.Background(), emptyAnswerHistory, ChatOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Answer != "" || !result.EmptyAnswer {
		t.Fatalf("got answer %q EmptyAnswer=%v, want empty + flag", result.Answer, result.EmptyAnswer)
	}
	if len(completer.allCalls) != 2 {
		t.Fatalf("want exactly 2 Complete calls (no third retry), got %d", len(completer.allCalls))
	}
}

func TestChatService_EmptyAnswer_NonEmptyAnswerNeverRetries(t *testing.T) {
	completer := &fakeChatCompleter{responses: []domain.ChatMessage{plainMessage("fine")}}
	result, err := emptyAnswerService(completer, false).Chat(context.Background(), emptyAnswerHistory, ChatOptions{})
	if err != nil || result.Answer != "fine" || result.EmptyAnswer || len(completer.allCalls) != 1 {
		t.Fatalf("answer %q EmptyAnswer=%v calls=%d err=%v", result.Answer, result.EmptyAnswer, len(completer.allCalls), err)
	}
}

// With tools offered: the force-final call runs first (an empty tool-free
// answer), and the extra retry runs only when that is STILL empty -- resending
// the force-final request, tool-free.
func TestChatService_EmptyAnswer_ToolsForceFinalThenRetry(t *testing.T) {
	// initial: empty (no tool call) -> force-final: empty -> retry: answer.
	completer := &fakeChatCompleter{responses: []domain.ChatMessage{plainMessage(""), plainMessage(""), plainMessage("Finally.")}}
	result, err := emptyAnswerService(completer, true).Chat(context.Background(), emptyAnswerHistory, ChatOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Answer != "Finally." || result.EmptyAnswer {
		t.Fatalf("got answer %q EmptyAnswer=%v", result.Answer, result.EmptyAnswer)
	}
	if len(completer.allCalls) != 3 {
		t.Fatalf("want 3 Complete calls (initial + force-final + retry), got %d", len(completer.allCalls))
	}
	if len(completer.allTools[0]) == 0 || len(completer.allTools[1]) != 0 || len(completer.allTools[2]) != 0 {
		t.Fatalf("tools per call = %d/%d/%d, want offered then none then none",
			len(completer.allTools[0]), len(completer.allTools[1]), len(completer.allTools[2]))
	}
	last := completer.allCalls[2]
	if !strings.Contains(last[len(last)-1].Content, "No more tool calls are available") {
		t.Fatalf("the retry must keep the force-final instruction, got %+v", last[len(last)-1])
	}
}

func TestChatService_EmptyAnswer_ToolsForceFinalRescuesWithoutExtraRetry(t *testing.T) {
	completer := &fakeChatCompleter{responses: []domain.ChatMessage{plainMessage(""), plainMessage("Rescued.")}}
	result, err := emptyAnswerService(completer, true).Chat(context.Background(), emptyAnswerHistory, ChatOptions{})
	if err != nil || result.Answer != "Rescued." || result.EmptyAnswer {
		t.Fatalf("answer %q EmptyAnswer=%v err=%v", result.Answer, result.EmptyAnswer, err)
	}
	if len(completer.allCalls) != 2 {
		t.Fatalf("want 2 Complete calls (initial + force-final), got %d", len(completer.allCalls))
	}
}

func TestChatService_EmptyAnswer_ToolsEmptyThriceSetsFlag(t *testing.T) {
	completer := &fakeChatCompleter{responses: []domain.ChatMessage{plainMessage("")}}
	result, err := emptyAnswerService(completer, true).Chat(context.Background(), emptyAnswerHistory, ChatOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Answer != "" || !result.EmptyAnswer {
		t.Fatalf("answer %q EmptyAnswer=%v", result.Answer, result.EmptyAnswer)
	}
	if len(completer.allCalls) != 3 {
		t.Fatalf("want 3 Complete calls, got %d", len(completer.allCalls))
	}
}

// A retry that errors (not a cancellation) leaves the answer empty and flagged.
func TestChatService_EmptyAnswer_RetryErrorKeepsEmptyFlag(t *testing.T) {
	completer := &scriptedCompleter{steps: []scriptStep{{msg: plainMessage("")}, {err: errors.New("upstream blip")}}}
	svc := emptyAnswerServiceWith(completer)
	result, err := svc.Chat(context.Background(), emptyAnswerHistory, ChatOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Answer != "" || !result.EmptyAnswer || completer.calls != 2 {
		t.Fatalf("answer %q EmptyAnswer=%v calls=%d", result.Answer, result.EmptyAnswer, completer.calls)
	}
}

// A context cancelled during the retry surfaces as the context error, never
// as a flagged empty "success".
func TestChatService_EmptyAnswer_CancelDuringRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	completer := &scriptedCompleter{steps: []scriptStep{{msg: plainMessage("")}, {err: context.Canceled, cancel: cancel}}}
	_, err := emptyAnswerServiceWith(completer).Chat(ctx, emptyAnswerHistory, ChatOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if completer.calls != 2 {
		t.Fatalf("calls = %d, want 2", completer.calls)
	}
}

// Sub-agent runs get the same retry; the answer text is returned as-is.
func TestChatService_EmptyAnswer_SubAgent(t *testing.T) {
	completer := &fakeChatCompleter{responses: []domain.ChatMessage{plainMessage(""), plainMessage("")}}
	result, err := emptyAnswerService(completer, false).Chat(context.Background(), emptyAnswerHistory, ChatOptions{SubAgent: true})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Answer != "" || !result.EmptyAnswer || len(completer.allCalls) != 2 {
		t.Fatalf("answer %q EmptyAnswer=%v calls=%d", result.Answer, result.EmptyAnswer, len(completer.allCalls))
	}
}

type scriptStep struct {
	msg    domain.ChatMessage
	err    error
	cancel context.CancelFunc
}

// scriptedCompleter plays steps in order (the last one repeats), optionally
// cancelling a context as a step runs.
type scriptedCompleter struct {
	steps []scriptStep
	calls int
}

func (c *scriptedCompleter) Complete(_ context.Context, _ domain.ChatEndpoint, _ []domain.ChatMessage, _ []domain.ToolDef) (domain.ChatMessage, error) {
	i := c.calls
	if i >= len(c.steps) {
		i = len(c.steps) - 1
	}
	c.calls++
	st := c.steps[i]
	if st.cancel != nil {
		st.cancel()
	}
	return st.msg, st.err
}

func emptyAnswerServiceWith(completer ports.ChatCompleter) *ChatService {
	endpoints := &fakeChatEndpointStore{endpoint: domain.ChatEndpoint{Enabled: true}}
	return NewChatService(endpoints, completer, nil, nil, nil, nil, nil, VisionConfig{Settings: nil, InternalAPIKey: ""})
}

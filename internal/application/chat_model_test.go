package application

import (
	"context"
	"errors"
	"testing"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

type fakeChatModelStore struct {
	models []domain.ChatModel
	err    error
}

func (f *fakeChatModelStore) ListChatModels(ctx context.Context) ([]domain.ChatModel, error) {
	return f.models, f.err
}
func (f *fakeChatModelStore) CreateChatModel(ctx context.Context, m domain.ChatModel) error {
	return nil
}
func (f *fakeChatModelStore) UpdateChatModel(ctx context.Context, m domain.ChatModel) error {
	return nil
}
func (f *fakeChatModelStore) DeleteChatModel(ctx context.Context, id string) error { return nil }

var testModels = []domain.ChatModel{
	{ID: "fast", Name: "Fast", Model: "fast-upstream", Enabled: true},
	{ID: "off", Name: "Off", Model: "off-upstream", Enabled: false},
}

func newModelTestService(completer *fakeChatCompleter, store ports.ChatModelStore, servers ports.MCPServerStore, provider ports.MCPToolProvider) *ChatService {
	endpoints := &fakeChatEndpointStore{endpoint: domain.ChatEndpoint{Enabled: true, Model: "default-model", MaxContextTokens: 1234}}
	return NewChatService(endpoints, completer, servers, provider, nil, nil, store, VisionConfig{})
}

var modelTestHistory = []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "hi"}}

func TestChatService_ModelOverride_ReachesCompleter(t *testing.T) {
	completer := &fakeChatCompleter{answer: "ok"}
	svc := newModelTestService(completer, &fakeChatModelStore{models: testModels}, nil, nil)
	if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{ModelID: "fast"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := completer.calledEndpt.Model; got != "fast-upstream" {
		t.Errorf("expected override model, got %q", got)
	}
	if completer.calledEndpt.MaxContextTokens != 1234 {
		t.Errorf("expected MaxContextTokens kept, got %d", completer.calledEndpt.MaxContextTokens)
	}
}

func TestChatService_ModelOverride_EmptyIDUsesDefault(t *testing.T) {
	completer := &fakeChatCompleter{answer: "ok"}
	svc := newModelTestService(completer, &fakeChatModelStore{err: errors.New("must not be called")}, nil, nil)
	if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := completer.calledEndpt.Model; got != "default-model" {
		t.Errorf("expected default model, got %q", got)
	}
}

func TestChatService_ModelOverride_Unavailable(t *testing.T) {
	cases := map[string]struct {
		store ports.ChatModelStore
		id    string
	}{
		"unknown":   {&fakeChatModelStore{models: testModels}, "nope"},
		"disabled":  {&fakeChatModelStore{models: testModels}, "off"},
		"nil store": {nil, "fast"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			completer := &fakeChatCompleter{answer: "ok"}
			svc := newModelTestService(completer, c.store, nil, nil)
			_, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{ModelID: c.id})
			if !errors.Is(err, ports.ErrChatModelUnavailable) {
				t.Errorf("expected ErrChatModelUnavailable, got %v", err)
			}
			if completer.wasCalled {
				t.Error("completer must not be called")
			}
		})
	}
}

func TestChatService_ModelOverride_ListErrorPropagates(t *testing.T) {
	boom := errors.New("db down")
	svc := newModelTestService(&fakeChatCompleter{}, &fakeChatModelStore{err: boom}, nil, nil)
	_, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{ModelID: "fast"})
	if !errors.Is(err, boom) || errors.Is(err, ports.ErrChatModelUnavailable) {
		t.Errorf("expected wrapped list error, got %v", err)
	}
}

func modelToolFixtures() (*fakeMCPServerStore, *fakeMCPToolProvider) {
	return &fakeMCPServerStore{servers: []domain.MCPServer{
		{ID: "1", Name: "web", Transport: "stdio", Command: "mcp-web", Enabled: true},
	}}, &fakeMCPToolProvider{
		tools:   []domain.MCPTool{mcpTool("web_search", "Search the web.")},
		session: &fakeMCPSession{outputs: map[string]string{"web_search": "results"}},
	}
}

func assertAllModels(t *testing.T, c *fakeChatCompleter, want int) {
	t.Helper()
	if len(c.allEndpts) != want {
		t.Fatalf("expected %d completer calls, got %d", want, len(c.allEndpts))
	}
	for i, e := range c.allEndpts {
		if e.Model != "fast-upstream" {
			t.Errorf("call %d used model %q", i, e.Model)
		}
	}
}

func TestChatService_ModelOverride_ToolRounds(t *testing.T) {
	completer := &fakeChatCompleter{responses: []domain.ChatMessage{
		toolCallMessage("c1", "web_search", argsJSON("query", "x")),
		plainMessage("done"),
	}}
	servers, provider := modelToolFixtures()
	svc := newModelTestService(completer, &fakeChatModelStore{models: testModels}, servers, provider)
	if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{ModelID: "fast"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertAllModels(t, completer, 2)
}

func TestChatService_ModelOverride_ForceFinal(t *testing.T) {
	responses := make([]domain.ChatMessage, 0, maxHookFollowUpRounds+2)
	for i := 0; i < maxHookFollowUpRounds+1; i++ {
		responses = append(responses, toolCallMessage("c", "web_search", argsJSON("query", "x")))
	}
	responses = append(responses, plainMessage("final"))
	completer := &fakeChatCompleter{responses: responses}
	servers, provider := modelToolFixtures()
	svc := newModelTestService(completer, &fakeChatModelStore{models: testModels}, servers, provider)
	res, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{ModelID: "fast"})
	if err != nil || res.Answer != "final" {
		t.Fatalf("unexpected result %q, %v", res.Answer, err)
	}
	assertAllModels(t, completer, maxHookFollowUpRounds+2)
}

func TestChatService_ModelOverride_LeakedToolCallRetry(t *testing.T) {
	leaked := plainMessage("<tool_call>\n{\"name\": \"web_search\", \"arguments\": {\"query\": \"x\"}}\n</tool_call>")
	completer := &fakeChatCompleter{responses: []domain.ChatMessage{
		leaked,
		toolCallMessage("c1", "web_search", argsJSON("query", "x")),
		plainMessage("done"),
	}}
	servers, provider := modelToolFixtures()
	svc := newModelTestService(completer, &fakeChatModelStore{models: testModels}, servers, provider)
	if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{ModelID: "fast"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertAllModels(t, completer, 3)
}

type fakeEnsurer struct {
	err   error
	calls []string
}

func (f *fakeEnsurer) EnsureChatModel(_ context.Context, model string) error {
	f.calls = append(f.calls, model)
	return f.err
}

func TestChatService_Ensurer_CalledWithDefaultAndOverride(t *testing.T) {
	ens := &fakeEnsurer{}
	completer := &fakeChatCompleter{answer: "ok"}
	svc := newModelTestService(completer, &fakeChatModelStore{models: testModels}, nil, nil)
	svc.SetChatModelEnsurer(ens)
	if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{ModelID: "fast"}); err != nil {
		t.Fatal(err)
	}
	if len(ens.calls) != 2 || ens.calls[0] != "default-model" || ens.calls[1] != "fast-upstream" {
		t.Errorf("unexpected ensure calls: %v", ens.calls)
	}
}

func TestChatService_Ensurer_NilIsNoop(t *testing.T) {
	svc := newModelTestService(&fakeChatCompleter{answer: "ok"}, &fakeChatModelStore{models: testModels}, nil, nil)
	svc.SetChatModelEnsurer(nil)
	if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestChatService_Ensurer_NotCalledWhenModelUnavailable(t *testing.T) {
	ens := &fakeEnsurer{}
	svc := newModelTestService(&fakeChatCompleter{answer: "ok"}, &fakeChatModelStore{models: testModels}, nil, nil)
	svc.SetChatModelEnsurer(ens)
	if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{ModelID: "nope"}); !errors.Is(err, ports.ErrChatModelUnavailable) {
		t.Fatalf("expected ErrChatModelUnavailable, got %v", err)
	}
	if len(ens.calls) != 0 {
		t.Errorf("ensurer must not be called, got %v", ens.calls)
	}
}

func TestChatService_Ensurer_ErrorPropagatesUnwrapped(t *testing.T) {
	completer := &fakeChatCompleter{answer: "ok"}
	svc := newModelTestService(completer, &fakeChatModelStore{models: testModels}, nil, nil)
	svc.SetChatModelEnsurer(&fakeEnsurer{err: ports.ErrChatModelSwitching})
	_, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{})
	if err != ports.ErrChatModelSwitching {
		t.Fatalf("expected the sentinel itself, got %v", err)
	}
	if completer.calledEndpt.Model != "" {
		t.Error("completer must not be called after an ensure failure")
	}
}

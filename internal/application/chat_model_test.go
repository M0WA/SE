package application

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// fakeChatModelStore is a general-purpose ports.ChatModelStore fake: a
// fixed list of rows (scanned for IsDefault, same as a real store) plus an
// error to return instead of either method.
type fakeChatModelStore struct {
	models []domain.ChatModel
	err    error
}

func (f *fakeChatModelStore) ListChatModels(ctx context.Context) ([]domain.ChatModel, error) {
	return f.models, f.err
}
func (f *fakeChatModelStore) GetDefaultChatModel(ctx context.Context) (domain.ChatModel, error) {
	if f.err != nil {
		return domain.ChatModel{}, f.err
	}
	if def, ok := domain.DefaultChatModel(f.models); ok {
		return def, nil
	}
	return domain.ChatModel{}, ports.ErrNoDefaultChatModel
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

// newModelTestService wires a ChatService over a merged chat-models store: a
// default row ("default-model") plus store's own extra allow-list rows
// (nil-safe -- see fakeChatEndpointStore.ListChatModels).
func newModelTestService(completer *fakeChatCompleter, store ports.ChatModelStore, servers ports.MCPServerStore, provider ports.MCPToolProvider) *ChatService {
	models := &fakeChatEndpointStore{endpoint: domain.ChatModel{Enabled: true, Model: "default-model", MaxContextTokens: 1234}, extra: store}
	return NewChatService(completer, servers, provider, nil, nil, models, VisionConfig{})
}

var modelTestHistory = []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "hi"}}

func TestChatService_ActiveModel_Resolved(t *testing.T) {
	completer := &fakeChatCompleter{answer: "ok"}
	svc := newModelTestService(completer, &fakeChatModelStore{models: testModels}, nil, nil)
	svc.SetActiveChatModelStore(&fakeActiveChatModelStore{rec: domain.ActiveChatModel{ModelID: "fast"}})
	if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := completer.calledEndpt.Model; got != "fast-upstream" {
		t.Errorf("expected the active model, got %q", got)
	}
	// "fast" is a row with its own (zero) budget: the endpoint's 1234 is the
	// Default entry's value and must not leak into another model.
	if completer.calledEndpt.MaxContextTokens != 0 {
		t.Errorf("expected the row's own MaxContextTokens, got %d", completer.calledEndpt.MaxContextTokens)
	}
}

func TestChatService_ActiveModel_DefaultCases(t *testing.T) {
	cases := map[string]ports.ActiveChatModelStore{
		"store not wired": nil,
		"no row":          &fakeActiveChatModelStore{},
		"empty id":        &fakeActiveChatModelStore{rec: domain.ActiveChatModel{ModelID: ""}},
	}
	for name, store := range cases {
		t.Run(name, func(t *testing.T) {
			completer := &fakeChatCompleter{answer: "ok"}
			// The model store must not even be consulted for the default.
			svc := newModelTestService(completer, &fakeChatModelStore{err: errors.New("must not be called")}, nil, nil)
			if store != nil {
				svc.SetActiveChatModelStore(store)
			}
			if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{}); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := completer.calledEndpt.Model; got != "default-model" {
				t.Errorf("expected default model, got %q", got)
			}
		})
	}
}

func TestChatService_ActiveModel_StaleIDFallsBackToDefault(t *testing.T) {
	for name, c := range map[string]struct {
		store ports.ChatModelStore
		id    string
	}{
		"deleted":   {&fakeChatModelStore{models: testModels}, "gone"},
		"disabled":  {&fakeChatModelStore{models: testModels}, "off"},
		"nil store": {nil, "fast"},
	} {
		t.Run(name, func(t *testing.T) {
			completer := &fakeChatCompleter{answer: "ok"}
			svc := newModelTestService(completer, c.store, nil, nil)
			svc.SetActiveChatModelStore(&fakeActiveChatModelStore{rec: domain.ActiveChatModel{ModelID: c.id}})
			if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{}); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := completer.calledEndpt.Model; got != "default-model" {
				t.Errorf("expected the default fallback, got %q", got)
			}
		})
	}
}

func TestChatService_ActiveModel_StoreErrorsPropagate(t *testing.T) {
	boom := errors.New("db down")
	t.Run("active store", func(t *testing.T) {
		completer := &fakeChatCompleter{answer: "ok"}
		svc := newModelTestService(completer, &fakeChatModelStore{models: testModels}, nil, nil)
		svc.SetActiveChatModelStore(&fakeActiveChatModelStore{getErr: boom})
		ens := &fakeEnsurer{}
		svc.SetChatModelEnsurer(ens)
		_, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{})
		if !errors.Is(err, boom) {
			t.Errorf("expected the store error, got %v", err)
		}
		if completer.wasCalled || len(ens.calls) != 0 {
			t.Error("neither the completer nor the ensurer may run after a store error")
		}
	})
	t.Run("model list", func(t *testing.T) {
		svc := newModelTestService(&fakeChatCompleter{}, &fakeChatModelStore{err: boom}, nil, nil)
		svc.SetActiveChatModelStore(&fakeActiveChatModelStore{rec: domain.ActiveChatModel{ModelID: "fast"}})
		if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{}); !errors.Is(err, boom) {
			t.Errorf("expected the list error, got %v", err)
		}
	})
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

func TestChatService_ActiveModel_ToolRounds(t *testing.T) {
	completer := &fakeChatCompleter{responses: []domain.ChatMessage{
		toolCallMessage("c1", "web_search", argsJSON("query", "x")),
		plainMessage("done"),
	}}
	servers, provider := modelToolFixtures()
	svc := newModelTestService(completer, &fakeChatModelStore{models: testModels}, servers, provider)
	svc.SetActiveChatModelStore(&fakeActiveChatModelStore{rec: domain.ActiveChatModel{ModelID: "fast"}})
	if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertAllModels(t, completer, 2)
}

func TestChatService_ActiveModel_ForceFinal(t *testing.T) {
	responses := make([]domain.ChatMessage, 0, maxHookFollowUpRounds+2)
	for i := 0; i < maxHookFollowUpRounds+1; i++ {
		responses = append(responses, toolCallMessage("c", "web_search", argsJSON("query", "x")))
	}
	responses = append(responses, plainMessage("final"))
	completer := &fakeChatCompleter{responses: responses}
	servers, provider := modelToolFixtures()
	svc := newModelTestService(completer, &fakeChatModelStore{models: testModels}, servers, provider)
	svc.SetActiveChatModelStore(&fakeActiveChatModelStore{rec: domain.ActiveChatModel{ModelID: "fast"}})
	res, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{})
	if err != nil || res.Answer != "final" {
		t.Fatalf("unexpected result %q, %v", res.Answer, err)
	}
	assertAllModels(t, completer, maxHookFollowUpRounds+2)
}

func TestChatService_ActiveModel_LeakedToolCallRetry(t *testing.T) {
	leaked := plainMessage("<tool_call>\n{\"name\": \"web_search\", \"arguments\": {\"query\": \"x\"}}\n</tool_call>")
	completer := &fakeChatCompleter{responses: []domain.ChatMessage{
		leaked,
		toolCallMessage("c1", "web_search", argsJSON("query", "x")),
		plainMessage("done"),
	}}
	servers, provider := modelToolFixtures()
	svc := newModelTestService(completer, &fakeChatModelStore{models: testModels}, servers, provider)
	svc.SetActiveChatModelStore(&fakeActiveChatModelStore{rec: domain.ActiveChatModel{ModelID: "fast"}})
	if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertAllModels(t, completer, 3)
}

// fakeActiveChatModelStore is a mutex-guarded ports.ActiveChatModelStore.
type fakeActiveChatModelStore struct {
	mu     sync.Mutex
	rec    domain.ActiveChatModel
	getErr error
	setErr error
	sets   []domain.ActiveChatModel
	// onSet, when non-nil, runs (unlocked) after each successful Set.
	onSet func(domain.ActiveChatModel)
}

func (f *fakeActiveChatModelStore) GetActiveChatModel(context.Context) (domain.ActiveChatModel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rec, f.getErr
}

func (f *fakeActiveChatModelStore) SetActiveChatModel(_ context.Context, a domain.ActiveChatModel) error {
	f.mu.Lock()
	if f.setErr != nil {
		err := f.setErr
		f.mu.Unlock()
		return err
	}
	f.rec = a
	f.sets = append(f.sets, a)
	hook := f.onSet
	f.mu.Unlock()
	if hook != nil {
		hook(a)
	}
	return nil
}

type fakeEnsurer struct {
	err   error
	calls []string
}

func (f *fakeEnsurer) EnsureChatModel(_ context.Context, model string) error {
	f.calls = append(f.calls, model)
	return f.err
}

func TestChatService_Ensurer_CalledWithDefaultAndActive(t *testing.T) {
	ens := &fakeEnsurer{}
	store := &fakeActiveChatModelStore{}
	svc := newModelTestService(&fakeChatCompleter{answer: "ok"}, &fakeChatModelStore{models: testModels}, nil, nil)
	svc.SetChatModelEnsurer(ens)
	svc.SetActiveChatModelStore(store)
	if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{}); err != nil {
		t.Fatal(err)
	}
	store.rec = domain.ActiveChatModel{ModelID: "fast"}
	if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(ens.calls) != 2 || ens.calls[0] != "default-model" || ens.calls[1] != "fast-upstream" {
		t.Errorf("unexpected ensure calls: %v", ens.calls)
	}
}

func TestChatService_SwitchMarker_ReturnsSwitchingBeforeEnsure(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	ens := &fakeEnsurer{}
	completer := &fakeChatCompleter{answer: "ok"}
	svc := newModelTestService(completer, &fakeChatModelStore{models: testModels}, nil, nil)
	svc.now = func() time.Time { return now }
	svc.SetChatModelEnsurer(ens)
	store := &fakeActiveChatModelStore{rec: domain.ActiveChatModel{
		ModelID: "fast", TargetID: "", SwitchingSince: now.Add(-time.Minute),
	}}
	svc.SetActiveChatModelStore(store)
	_, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{})
	if err != ports.ErrChatModelSwitching {
		t.Fatalf("expected ErrChatModelSwitching, got %v", err)
	}
	if len(ens.calls) != 0 || completer.wasCalled {
		t.Errorf("a fresh marker must answer before ensure/complete (ensure=%v)", ens.calls)
	}
	// A stale marker is ignored.
	store.rec.SwitchingSince = now.Add(-2 * domain.ActiveChatModelSwitchStale)
	if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{}); err != nil {
		t.Fatalf("stale marker must be ignored, got %v", err)
	}
	if len(ens.calls) != 1 {
		t.Errorf("expected one ensure call, got %v", ens.calls)
	}
}

func TestChatService_SwitchMarker_SkippedForSubAgentAndWithoutEnsurer(t *testing.T) {
	now := time.Now()
	marker := domain.ActiveChatModel{ModelID: "fast", SwitchingSince: now}
	ens := &fakeEnsurer{}
	svc := newModelTestService(&fakeChatCompleter{answer: "ok"}, &fakeChatModelStore{models: testModels}, nil, nil)
	svc.SetActiveChatModelStore(&fakeActiveChatModelStore{rec: marker})
	svc.SetChatModelEnsurer(ens)
	if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{SkipModelEnsure: true}); err != nil {
		t.Fatalf("a sub-run must skip the marker check, got %v", err)
	}
	svc.SetChatModelEnsurer(nil)
	if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{}); err != nil {
		t.Fatalf("without an ensurer there is no GPU host to protect, got %v", err)
	}
	if len(ens.calls) != 0 {
		t.Errorf("ensure must not be called: %v", ens.calls)
	}
}

func TestChatService_Clock_DefaultsToTimeNow(t *testing.T) {
	svc := &ChatService{}
	if d := time.Since(svc.clock()); d < 0 || d > time.Minute {
		t.Errorf("unexpected clock value, %v ago", d)
	}
}

func TestChatService_Ensurer_NilIsNoop(t *testing.T) {
	svc := newModelTestService(&fakeChatCompleter{answer: "ok"}, &fakeChatModelStore{models: testModels}, nil, nil)
	svc.SetChatModelEnsurer(nil)
	if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{}); err != nil {
		t.Fatal(err)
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

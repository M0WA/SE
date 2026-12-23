package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

func bptr(v bool) *bool { return &v }

func thinkingModels() []domain.ChatModel {
	return []domain.ChatModel{
		{ID: "plain", Name: "Plain", Model: "plain-up", Enabled: true},
		{ID: "think", Name: "Think", Model: "think-up", Enabled: true, ThinkingSupported: true, ThinkingDefault: true},
		{ID: "thinkoff", Name: "ThinkOff", Model: "thinkoff-up", Enabled: true, ThinkingSupported: true},
		{
			ID: "capped", Name: "Capped", Model: "capped-up", Enabled: true,
			Sampling: domain.ChatSampling{Temperature: fptr(0.7), TopK: iptr(40), MaxOutputTokens: iptr(1000)},
		},
	}
}

func newOptionsService(endpoint domain.ChatEndpoint, active string, completer *fakeChatCompleter) *ChatService {
	endpoint.Enabled = true
	svc := NewChatService(&fakeChatEndpointStore{endpoint: endpoint}, completer, nil, nil, nil, nil,
		&fakeChatModelStore{models: thinkingModels()}, VisionConfig{})
	svc.SetActiveChatModelStore(&fakeActiveChatModelStore{rec: domain.ActiveChatModel{ModelID: active}})
	return svc
}

func TestChatService_Thinking(t *testing.T) {
	cases := []struct {
		name     string
		endpoint domain.ChatEndpoint
		active   string
		req      *bool
		want     *bool
	}{
		{"unsupported default entry ignores request", domain.ChatEndpoint{Model: "d"}, "", bptr(true), nil},
		{"unsupported row ignores request", domain.ChatEndpoint{Model: "d"}, "plain", bptr(true), nil},
		{"supported row follows its default", domain.ChatEndpoint{Model: "d"}, "think", nil, bptr(true)},
		{"supported row defaults on even with a stale ThinkingDefault=false column", domain.ChatEndpoint{Model: "d"}, "thinkoff", nil, bptr(true)},
		{"request overrides default off", domain.ChatEndpoint{Model: "d"}, "think", bptr(false), bptr(false)},
		{"request can still ask for it explicitly", domain.ChatEndpoint{Model: "d"}, "thinkoff", bptr(true), bptr(true)},
		{"Default entry supported", domain.ChatEndpoint{Model: "d", ThinkingSupported: true, ThinkingDefault: true}, "", nil, bptr(true)},
		{"stale id falls back to the Default entry's switch, on by default", domain.ChatEndpoint{Model: "d", ThinkingSupported: true}, "gone", nil, bptr(true)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			completer := &fakeChatCompleter{answer: "ok"}
			svc := newOptionsService(c.endpoint, c.active, completer)
			if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{Thinking: c.req}); err != nil {
				t.Fatal(err)
			}
			got := completer.calledEndpt.EnableThinking
			if (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
				t.Errorf("want %v, got %v", c.want, got)
			}
		})
	}
}

func TestChatService_SamplingOverridesMergeAndClamp(t *testing.T) {
	completer := &fakeChatCompleter{answer: "ok"}
	svc := newOptionsService(domain.ChatEndpoint{Model: "d"}, "capped", completer)
	_, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{
		Sampling: domain.ChatSampling{Temperature: fptr(0), TopP: fptr(0.5), MaxOutputTokens: iptr(5000)},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := completer.calledEndpt.Sampling
	if *got.Temperature != 0 || *got.TopP != 0.5 || *got.TopK != 40 || *got.MaxOutputTokens != 1000 {
		t.Errorf("want temp 0 (request), top_p 0.5 (request), top_k 40 (model), max_tokens clamped to 1000, got %+v", got)
	}
}

func TestChatService_SamplingNoOverridesKeepsModelValues(t *testing.T) {
	completer := &fakeChatCompleter{answer: "ok"}
	svc := newOptionsService(domain.ChatEndpoint{Model: "d", Sampling: domain.ChatSampling{TopP: fptr(0.8)}}, "", completer)
	if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{}); err != nil {
		t.Fatal(err)
	}
	got := completer.calledEndpt.Sampling
	if *got.TopP != 0.8 || got.Temperature != nil || got.TopK != nil || got.MaxOutputTokens != nil {
		t.Errorf("unexpected sampling %+v", got)
	}
}

func TestChatService_ThinkingAndSamplingApplyToEveryCompleteCall(t *testing.T) {
	completer := &fakeChatCompleter{responses: []domain.ChatMessage{
		toolCallMessage("c1", "web_search", argsJSON("query", "x")),
		plainMessage("done"),
	}}
	servers, provider := modelToolFixtures()
	endpoint := domain.ChatEndpoint{Enabled: true, Model: "d"}
	svc := NewChatService(&fakeChatEndpointStore{endpoint: endpoint}, completer, servers, provider, nil, nil,
		&fakeChatModelStore{models: thinkingModels()}, VisionConfig{})
	svc.SetActiveChatModelStore(&fakeActiveChatModelStore{rec: domain.ActiveChatModel{ModelID: "think"}})
	_, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{
		Thinking: bptr(false), Sampling: domain.ChatSampling{TopK: iptr(3)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(completer.allEndpts) < 2 {
		t.Fatalf("want >= 2 completions, got %d", len(completer.allEndpts))
	}
	for i, e := range completer.allEndpts {
		if e.EnableThinking == nil || *e.EnableThinking || e.Sampling.TopK == nil || *e.Sampling.TopK != 3 {
			t.Errorf("call %d did not carry the per-turn overrides: %+v %v", i, e.Sampling, e.EnableThinking)
		}
	}
}

func TestChatService_Preflight(t *testing.T) {
	boom := errors.New("db down")
	t.Run("ok", func(t *testing.T) {
		svc := newOptionsService(domain.ChatEndpoint{Model: "d"}, "", &fakeChatCompleter{})
		if err := svc.Preflight(context.Background()); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("endpoint store error", func(t *testing.T) {
		svc := NewChatService(&fakeChatEndpointStore{getErr: ports.ErrChatEndpointNotConfigured}, &fakeChatCompleter{}, nil, nil, nil, nil, nil, VisionConfig{})
		if err := svc.Preflight(context.Background()); !errors.Is(err, ports.ErrChatEndpointNotConfigured) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("disabled", func(t *testing.T) {
		svc := NewChatService(&fakeChatEndpointStore{endpoint: domain.ChatEndpoint{Enabled: false}}, &fakeChatCompleter{}, nil, nil, nil, nil, nil, VisionConfig{})
		if err := svc.Preflight(context.Background()); !errors.Is(err, ports.ErrChatEndpointNotConfigured) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("active model store error", func(t *testing.T) {
		svc := newOptionsService(domain.ChatEndpoint{Model: "d"}, "", &fakeChatCompleter{})
		svc.SetActiveChatModelStore(&fakeActiveChatModelStore{getErr: boom})
		if err := svc.Preflight(context.Background()); !errors.Is(err, boom) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("switching with ensurer", func(t *testing.T) {
		now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		svc := newOptionsService(domain.ChatEndpoint{Model: "d"}, "think", &fakeChatCompleter{})
		svc.now = func() time.Time { return now }
		svc.SetActiveChatModelStore(&fakeActiveChatModelStore{rec: domain.ActiveChatModel{ModelID: "think", SwitchingSince: now.Add(-time.Second)}})
		ens := &fakeEnsurer{}
		svc.SetChatModelEnsurer(ens)
		if err := svc.Preflight(context.Background()); !errors.Is(err, ports.ErrChatModelSwitching) {
			t.Errorf("got %v", err)
		}
		if len(ens.calls) != 0 {
			t.Error("Preflight must never call EnsureChatModel")
		}
	})
	t.Run("switching marker without ensurer is ignored", func(t *testing.T) {
		now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		svc := newOptionsService(domain.ChatEndpoint{Model: "d"}, "think", &fakeChatCompleter{})
		svc.now = func() time.Time { return now }
		svc.SetActiveChatModelStore(&fakeActiveChatModelStore{rec: domain.ActiveChatModel{ModelID: "think", SwitchingSince: now.Add(-time.Second)}})
		if err := svc.Preflight(context.Background()); err != nil {
			t.Errorf("got %v", err)
		}
	})
	t.Run("ensurer wired, no switch in progress", func(t *testing.T) {
		svc := newOptionsService(domain.ChatEndpoint{Model: "d"}, "think", &fakeChatCompleter{})
		ens := &fakeEnsurer{}
		svc.SetChatModelEnsurer(ens)
		if err := svc.Preflight(context.Background()); err != nil {
			t.Errorf("got %v", err)
		}
	})
}

func TestChatService_ModelSettingsOfActiveModel(t *testing.T) {
	boom := errors.New("db down")
	svc := newOptionsService(domain.ChatEndpoint{Model: "d", ThinkingSupported: true, Sampling: domain.ChatSampling{TopK: iptr(9)}}, "", &fakeChatCompleter{})
	got, err := svc.ModelSettings(context.Background())
	if err != nil || !got.Thinking.Supported || got.Sampling.TopK == nil || *got.Sampling.TopK != 9 {
		t.Errorf("default entry: %+v %v", got, err)
	}
	svc.SetActiveChatModelStore(&fakeActiveChatModelStore{rec: domain.ActiveChatModel{ModelID: "capped"}})
	got, err = svc.ModelSettings(context.Background())
	if err != nil || got.Thinking.Supported || *got.Sampling.MaxOutputTokens != 1000 {
		t.Errorf("active row: %+v %v", got, err)
	}
	svc.SetActiveChatModelStore(&fakeActiveChatModelStore{getErr: boom})
	if _, err := svc.ModelSettings(context.Background()); !errors.Is(err, boom) {
		t.Errorf("want store error, got %v", err)
	}
	notConfigured := NewChatService(&fakeChatEndpointStore{getErr: ports.ErrChatEndpointNotConfigured}, &fakeChatCompleter{}, nil, nil, nil, nil, nil, VisionConfig{})
	if _, err := notConfigured.ModelSettings(context.Background()); !errors.Is(err, ports.ErrChatEndpointNotConfigured) {
		t.Errorf("got %v", err)
	}
	disabled := NewChatService(&fakeChatEndpointStore{}, &fakeChatCompleter{}, nil, nil, nil, nil, nil, VisionConfig{})
	if _, err := disabled.ModelSettings(context.Background()); !errors.Is(err, ports.ErrChatEndpointNotConfigured) {
		t.Errorf("got %v", err)
	}
}

// cancellingCompleter cancels the turn's context while serving call number
// cancelOn (1-based) and fails it, like an upstream call dying on cancel.
type cancellingCompleter struct {
	fakeChatCompleter
	cancel   context.CancelFunc
	cancelOn int
}

func (c *cancellingCompleter) Complete(ctx context.Context, e domain.ChatEndpoint, m []domain.ChatMessage, tools []domain.ToolDef) (domain.ChatMessage, error) {
	msg, err := c.fakeChatCompleter.Complete(ctx, e, m, tools)
	if c.callCount == c.cancelOn {
		c.cancel()
		return domain.ChatMessage{}, ctx.Err()
	}
	return msg, err
}

func TestChatService_CancelDuringFollowUpIsNotAPartialSuccess(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	completer := &cancellingCompleter{cancel: cancel, cancelOn: 2}
	completer.responses = []domain.ChatMessage{toolCallMessage("c1", "web_search", argsJSON("query", "x")), plainMessage("done")}
	servers, provider := modelToolFixtures()
	svc := NewChatService(&fakeChatEndpointStore{endpoint: domain.ChatEndpoint{Enabled: true, Model: "d"}}, completer, servers, provider, nil, nil, nil, VisionConfig{})
	res, err := svc.Chat(ctx, modelTestHistory, ChatOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got res=%+v err=%v", res, err)
	}
}

func TestChatService_CancelDuringForcedFinalReturnsCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	completer := &cancellingCompleter{cancel: cancel, cancelOn: 2}
	// First completion: an empty answer with tools on offer, so the forced
	// final completion (call 2) runs and is the one that gets cancelled.
	completer.responses = []domain.ChatMessage{plainMessage(""), plainMessage("never")}
	servers, provider := modelToolFixtures()
	svc := NewChatService(&fakeChatEndpointStore{endpoint: domain.ChatEndpoint{Enabled: true, Model: "d"}}, completer, servers, provider, nil, nil, nil, VisionConfig{})
	if _, err := svc.Chat(ctx, modelTestHistory, ChatOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}

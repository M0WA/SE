package application

import (
	"context"
	"strings"
	"testing"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

func fptr(v float64) *float64 { return &v }
func iptr(v int) *int         { return &v }

// settingsModels is a row with every model-dependent property set, next to a
// row with none, so each test can tell whose values were applied.
// WebSearchEnabled is set on every row here (now a per-row property, unlike
// the old shared ChatEndpoint's single toggle) purely so these tests --
// about budget/sampling/timeout, not the Web toggle -- see the same
// no-noWebSystemPrompt leading-message shape regardless of which row is
// active; TestChatService_ModelSettings_NonDefaultRowOwnConnectionFields
// below is the one that actually exercises a row's own, independent
// WebSearchEnabled/BaseURL/APIKey/SystemPrompt/DefaultAgentID.
func settingsModels() []domain.ChatModel {
	return []domain.ChatModel{
		{
			ID: "tuned", Name: "Tuned", Model: "tuned-upstream", Enabled: true, WebSearchEnabled: true,
			MaxContextTokens: 40, CompletionTimeoutSeconds: 77, SystemPromptAddition: "Extra rules.",
			Sampling: domain.ChatSampling{Temperature: fptr(0), TopP: fptr(0.9), TopK: iptr(0), MaxOutputTokens: iptr(512)},
		},
		{ID: "bare", Name: "Bare", Model: "bare-upstream", Enabled: true, WebSearchEnabled: true},
		{ID: "off", Name: "Off", Model: "off-upstream", Enabled: false, WebSearchEnabled: true, MaxContextTokens: 5},
	}
}

func newSettingsService(endpoint domain.ChatModel, active string, completer *fakeChatCompleter) *ChatService {
	endpoint.Enabled = true
	models := &fakeChatEndpointStore{endpoint: endpoint, extra: &fakeChatModelStore{models: settingsModels()}}
	svc := NewChatService(completer, nil, nil, nil, nil, models, VisionConfig{})
	svc.SetActiveChatModelStore(&fakeActiveChatModelStore{rec: domain.ActiveChatModel{ModelID: active}})
	return svc
}

func longHistory() []domain.ChatMessage {
	return []domain.ChatMessage{
		{Role: domain.ChatRoleUser, Content: strings.Repeat("a", 90)},
		{Role: domain.ChatRoleAssistant, Content: strings.Repeat("b", 90)},
		{Role: domain.ChatRoleUser, Content: strings.Repeat("c", 30)},
	}
}

func TestChatService_ModelSettings_ActiveRowBudgetTrimsAndIsEchoed(t *testing.T) {
	completer := &fakeChatCompleter{answer: "ok"}
	// The endpoint (Default entry) has a huge budget that must not apply.
	svc := newSettingsService(domain.ChatModel{WebSearchEnabled: true, Model: "default-model", MaxContextTokens: 100000}, "tuned", completer)
	res, err := svc.Chat(context.Background(), longHistory(), ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.ContextTrimmed || len(completer.calledWith) >= 3 {
		t.Errorf("expected the row's budget (40) to trim, got %d messages trimmed=%v", len(completer.calledWith), res.ContextTrimmed)
	}
	if res.TokenUsage.MaxContextTokens != 40 {
		t.Errorf("expected TokenUsage to echo the row's budget, got %d", res.TokenUsage.MaxContextTokens)
	}
}

func TestChatService_ModelSettings_DefaultActiveUsesEndpointValues(t *testing.T) {
	completer := &fakeChatCompleter{answer: "ok"}
	ep := domain.ChatModel{
		Model: "default-model", MaxContextTokens: 15, CompletionTimeoutSeconds: 11,
		Sampling: domain.ChatSampling{Temperature: fptr(0.3)},
	}
	svc := newSettingsService(ep, "", completer)
	res, err := svc.Chat(context.Background(), longHistory(), ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.ContextTrimmed || res.TokenUsage.MaxContextTokens != 15 {
		t.Errorf("expected the endpoint's budget, got %+v trimmed=%v", res.TokenUsage, res.ContextTrimmed)
	}
	got := completer.calledEndpt
	if got.Model != "default-model" || got.CompletionTimeoutSeconds != 11 || got.Sampling.Temperature == nil || *got.Sampling.Temperature != 0.3 {
		t.Errorf("expected the Default entry's own values, got %+v", got)
	}
}

func TestChatService_ModelSettings_RowWithZeroBudgetDoesNotTrimDespiteEndpointBudget(t *testing.T) {
	completer := &fakeChatCompleter{answer: "ok"}
	svc := newSettingsService(domain.ChatModel{WebSearchEnabled: true, Model: "default-model", MaxContextTokens: 1}, "bare", completer)
	res, err := svc.Chat(context.Background(), longHistory(), ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.ContextTrimmed || len(completer.calledWith) != 3 || res.TokenUsage.MaxContextTokens != 0 {
		t.Errorf("expected no trimming for a row with budget 0, got %d messages %+v", len(completer.calledWith), res.TokenUsage)
	}
}

func TestChatService_ModelSettings_StaleIDFallsBackToAllDefaultValues(t *testing.T) {
	for _, id := range []string{"off", "gone"} {
		completer := &fakeChatCompleter{answer: "ok"}
		ep := domain.ChatModel{Model: "default-model", MaxContextTokens: 15, CompletionTimeoutSeconds: 11}
		svc := newSettingsService(ep, id, completer)
		res, err := svc.Chat(context.Background(), longHistory(), ChatOptions{})
		if err != nil {
			t.Fatal(err)
		}
		got := completer.calledEndpt
		if got.Model != "default-model" || got.MaxContextTokens != 15 || got.CompletionTimeoutSeconds != 11 || !res.ContextTrimmed {
			t.Errorf("%s: expected ALL Default values, got %+v", id, got)
		}
		if res.TokenUsage.MaxContextTokens != 15 {
			t.Errorf("%s: expected the Default budget echoed, got %d", id, res.TokenUsage.MaxContextTokens)
		}
	}
}

func TestChatService_ModelSettings_CompleterReceivesRowTimeoutAndSampling(t *testing.T) {
	completer := &fakeChatCompleter{answer: "ok"}
	ep := domain.ChatModel{
		Model: "default-model", CompletionTimeoutSeconds: 11, SystemPrompt: "global", BaseURL: "http://x", APIKey: "k",
		Sampling: domain.ChatSampling{Temperature: fptr(1.5)},
	}
	svc := newSettingsService(ep, "tuned", completer)
	if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{}); err != nil {
		t.Fatal(err)
	}
	got := completer.calledEndpt
	if got.Model != "tuned-upstream" || got.CompletionTimeoutSeconds != 77 {
		t.Errorf("expected the row's model and timeout, got %+v", got)
	}
	s := got.Sampling
	if s.Temperature == nil || *s.Temperature != 0 || s.TopP == nil || *s.TopP != 0.9 || s.TopK == nil || *s.TopK != 0 || s.MaxOutputTokens == nil || *s.MaxOutputTokens != 512 {
		t.Errorf("expected the row's sampling (explicit zeros kept), got %+v", s)
	}
	// New behavior this refactor adds: BaseURL/APIKey/SystemPrompt are now
	// per-row, not a shared singleton -- the "tuned" row (from
	// settingsModels()) doesn't set its own, so they're empty here, NOT
	// inherited from the Default entry's "http://x"/"k"/"global". See
	// TestChatService_NonDefaultModelOwnConnectionFields for a row that
	// DOES set its own and proves they're actually used.
	if got.BaseURL != "" || got.APIKey != "" || got.SystemPrompt != "" {
		t.Errorf("expected the row's own (empty) connection fields, not the Default entry's, got %+v", got)
	}
}

// TestChatService_NonDefaultModelOwnConnectionFields proves Chat uses a
// non-IsDefault model's OWN BaseURL/APIKey/SystemPrompt/DefaultAgentID/
// WebSearchEnabled when that model is active -- real, new behavior this
// refactor adds (every row is now fully self-contained), not just a
// mechanical rename: formerly every row, including a non-default one,
// shared the single ChatEndpoint's connection/system-prompt/agent config.
func TestChatService_NonDefaultModelOwnConnectionFields(t *testing.T) {
	completer := &fakeChatCompleter{answer: "ok"}
	agents := &fakeAgentStore{agents: []domain.Agent{{ID: "row-agent", Enabled: true, SystemPrompt: "row agent prompt"}}}
	models := &fakeChatEndpointStore{
		endpoint: domain.ChatModel{Enabled: true, Model: "default-model", BaseURL: "http://default", APIKey: "default-key", SystemPrompt: "default prompt", WebSearchEnabled: false},
		extra: &fakeChatModelStore{models: []domain.ChatModel{
			{ID: "row", Model: "row-upstream", Enabled: true, BaseURL: "http://row", APIKey: "row-key", SystemPrompt: "row prompt", DefaultAgentID: "row-agent", WebSearchEnabled: true},
		}},
	}
	svc := NewChatService(completer, nil, nil, agents, nil, models, VisionConfig{})
	svc.SetActiveChatModelStore(&fakeActiveChatModelStore{rec: domain.ActiveChatModel{ModelID: "row"}})
	if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{}); err != nil {
		t.Fatal(err)
	}
	got := completer.calledEndpt
	if got.BaseURL != "http://row" || got.APIKey != "row-key" {
		t.Errorf("expected the row's own BaseURL/APIKey, not the Default entry's, got %+v", got)
	}
	if len(completer.calledWith) < 2 || completer.calledWith[0].Content != "row prompt" || completer.calledWith[1].Content != "row agent prompt" {
		t.Errorf("expected the row's own SystemPrompt and its own DefaultAgentID's agent prompt, got %+v", completer.calledWith)
	}
	for _, m := range completer.calledWith {
		if m.Content == noWebSystemPrompt {
			t.Error("expected the row's own WebSearchEnabled=true to apply, not the Default entry's false")
		}
	}
}

func TestChatService_ModelSettings_CompleterSamplingUnsetForBareRow(t *testing.T) {
	completer := &fakeChatCompleter{answer: "ok"}
	ep := domain.ChatModel{Model: "default-model", Sampling: domain.ChatSampling{Temperature: fptr(1.5), TopK: iptr(40)}}
	svc := newSettingsService(ep, "bare", completer)
	if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{}); err != nil {
		t.Fatal(err)
	}
	if s := completer.calledEndpt.Sampling; s != (domain.ChatSampling{}) {
		t.Errorf("a row without sampling must not inherit the Default's, got %+v", s)
	}
}

func TestChatService_ModelSettings_SystemPromptAdditionOrderAndAccounting(t *testing.T) {
	completer := &fakeChatCompleter{answer: "ok"}
	servers, provider := modelToolFixtures()
	servers.servers[0].Prompt = "server prompt"
	svc := newSettingsService(domain.ChatModel{WebSearchEnabled: true, Model: "default-model", SystemPrompt: "global prompt"}, "tuned", completer)
	svc.mcpServers, svc.mcpTools = servers, provider
	// A tiny trim budget on top: the leading run must survive it.
	history := longHistory()
	res, err := svc.Chat(context.Background(), history, ChatOptions{SubAgent: true, UserCustomPrompt: "user prompt"})
	if err != nil {
		t.Fatal(err)
	}
	msgs := completer.allCalls[0]
	// No "global prompt" leading message here: that's the Default entry's
	// own SystemPrompt, which (new, per-row behavior) the active "tuned"
	// row -- having no SystemPrompt of its own -- no longer inherits.
	want := []string{"Extra rules.", subAgentSystemPrompt, "user prompt", "server prompt"}
	for i, w := range want {
		if i >= len(msgs) || msgs[i].Role != domain.ChatRoleSystem || msgs[i].Content != w {
			t.Fatalf("leading message %d: want %q, got %+v", i, w, msgs)
		}
	}
	wantTokens := estimateTokens([]domain.ChatMessage{{Content: "Extra rules."}})
	if res.TokenUsage.GlobalPromptTokens != wantTokens {
		t.Errorf("expected the addition counted in GlobalPromptTokens (%d), got %d", wantTokens, res.TokenUsage.GlobalPromptTokens)
	}
}

func TestChatService_ModelSettings_SystemPromptAdditionAbsentWhenEmptyOrBlank(t *testing.T) {
	for name, addition := range map[string]string{"empty": "", "blank": "  \n\t "} {
		t.Run(name, func(t *testing.T) {
			completer := &fakeChatCompleter{answer: "ok"}
			models := &fakeChatEndpointStore{
				endpoint: domain.ChatModel{WebSearchEnabled: true, Enabled: true, Model: "d", SystemPrompt: "g"},
				extra: &fakeChatModelStore{models: []domain.ChatModel{
					{ID: "m", Model: "u", Enabled: true, WebSearchEnabled: true, SystemPrompt: "g", SystemPromptAddition: addition},
				}},
			}
			svc := NewChatService(completer, nil, nil, nil, nil, models, VisionConfig{})
			svc.SetActiveChatModelStore(&fakeActiveChatModelStore{rec: domain.ActiveChatModel{ModelID: "m"}})
			res, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if len(completer.calledWith) != 2 || completer.calledWith[0].Content != "g" {
				t.Errorf("expected only global prompt + history, got %+v", completer.calledWith)
			}
			if res.TokenUsage.GlobalPromptTokens != estimateTokens([]domain.ChatMessage{{Content: "g"}}) {
				t.Errorf("unexpected GlobalPromptTokens %d", res.TokenUsage.GlobalPromptTokens)
			}
		})
	}
}

func TestChatService_ModelSettings_AdditionSurvivesTrimming(t *testing.T) {
	completer := &fakeChatCompleter{answer: "ok"}
	svc := newSettingsService(domain.ChatModel{Model: "default-model", SystemPrompt: "global prompt"}, "tuned", completer)
	res, err := svc.Chat(context.Background(), longHistory(), ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.ContextTrimmed {
		t.Fatal("expected trimming at the row's budget of 40")
	}
	// No "global prompt" leading message here, same reason as
	// TestChatService_ModelSettings_SystemPromptAdditionOrderAndAccounting.
	msgs := completer.calledWith
	if len(msgs) < 2 || msgs[0].Content != "Extra rules." {
		t.Errorf("addition must stay in the preserved leading run, got %+v", msgs)
	}
	if msgs[len(msgs)-1].Content != longHistory()[2].Content {
		t.Errorf("newest message must be kept, got %+v", msgs)
	}
}

func TestChatService_ModelSettings_EnsureUsesRowUpstreamAndIgnoresOtherProps(t *testing.T) {
	ens := &fakeEnsurer{}
	svc := newSettingsService(domain.ChatModel{Model: "default-model"}, "tuned", &fakeChatCompleter{answer: "ok"})
	svc.SetChatModelEnsurer(ens)
	if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{}); err != nil {
		t.Fatal(err)
	}
	// Same upstream id, different settings: what the ensurer sees must not change.
	svc.chatModels = &fakeChatModelStore{models: []domain.ChatModel{
		{Model: "default-model", Enabled: true, IsDefault: true},
		{ID: "tuned", Model: "tuned-upstream", Enabled: true, MaxContextTokens: 9, SystemPromptAddition: "other"},
	}}
	if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(ens.calls) != 2 || ens.calls[0] != "tuned-upstream" || ens.calls[1] != "tuned-upstream" {
		t.Errorf("unexpected ensure calls: %v", ens.calls)
	}
}

// Compile-time guard that the fakes still satisfy the ports in use here.
var _ ports.ChatModelStore = (*fakeChatModelStore)(nil)

func TestChatService_ModelSettings_EveryCompletionInATurnSeesRowSettings(t *testing.T) {
	completer := &fakeChatCompleter{responses: []domain.ChatMessage{
		toolCallMessage("c1", "web_search", argsJSON("query", "x")),
		plainMessage("done"),
	}}
	servers, provider := modelToolFixtures()
	svc := newSettingsService(domain.ChatModel{Model: "default-model"}, "tuned", completer)
	svc.mcpServers, svc.mcpTools = servers, provider
	if _, err := svc.Chat(context.Background(), modelTestHistory, ChatOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(completer.allEndpts) != 2 {
		t.Fatalf("expected 2 completions, got %d", len(completer.allEndpts))
	}
	for i, e := range completer.allEndpts {
		if e.Model != "tuned-upstream" || e.CompletionTimeoutSeconds != 77 || e.Sampling.MaxOutputTokens == nil || *e.Sampling.MaxOutputTokens != 512 {
			t.Errorf("completion %d did not get the row's settings: %+v", i, e)
		}
	}
}

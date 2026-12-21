package domain

import (
	"math"
	"testing"
)

func fptr(v float64) *float64 { return &v }
func iptr(v int) *int         { return &v }

func TestChatSampling_Validate(t *testing.T) {
	cases := []struct {
		name string
		s    ChatSampling
		want string // "" = valid
	}{
		{"all unset", ChatSampling{}, ""},
		{"temp 0", ChatSampling{Temperature: fptr(0)}, ""},
		{"temp 2", ChatSampling{Temperature: fptr(2)}, ""},
		{"temp -0.1", ChatSampling{Temperature: fptr(-0.1)}, "temperature must be between 0 and 2"},
		{"temp 2.1", ChatSampling{Temperature: fptr(2.1)}, "temperature must be between 0 and 2"},
		{"top_p 0", ChatSampling{TopP: fptr(0)}, "top_p must be greater than 0 and at most 1"},
		{"top_p 1", ChatSampling{TopP: fptr(1)}, ""},
		{"top_p 0.01", ChatSampling{TopP: fptr(0.01)}, ""},
		{"top_p 1.1", ChatSampling{TopP: fptr(1.1)}, "top_p must be greater than 0 and at most 1"},
		{"temp NaN", ChatSampling{Temperature: fptr(math.NaN())}, "temperature must be between 0 and 2"},
		{"temp +Inf", ChatSampling{Temperature: fptr(math.Inf(1))}, "temperature must be between 0 and 2"},
		{"top_p NaN", ChatSampling{TopP: fptr(math.NaN())}, "top_p must be greater than 0 and at most 1"},
		{"top_p -Inf", ChatSampling{TopP: fptr(math.Inf(-1))}, "top_p must be greater than 0 and at most 1"},
		{"top_k 0", ChatSampling{TopK: iptr(0)}, ""},
		{"top_k -1", ChatSampling{TopK: iptr(-1)}, "top_k must not be negative"},
		{"max_output 0", ChatSampling{MaxOutputTokens: iptr(0)}, "max_output_tokens must be greater than 0"},
		{"max_output 1", ChatSampling{MaxOutputTokens: iptr(1)}, ""},
		{"everything valid", ChatSampling{Temperature: fptr(0.7), TopP: fptr(0.95), TopK: iptr(40), MaxOutputTokens: iptr(4096)}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.s.Validate()
			switch {
			case c.want == "" && err != nil:
				t.Errorf("unexpected error: %v", err)
			case c.want != "" && (err == nil || err.Error() != c.want):
				t.Errorf("want %q, got %v", c.want, err)
			}
		})
	}
}

func TestChatEndpoint_DefaultModelSettings(t *testing.T) {
	e := ChatEndpoint{MaxContextTokens: 10, CompletionTimeoutSeconds: 20, SystemPrompt: "global", Sampling: ChatSampling{TopK: iptr(5)}}
	got := e.DefaultModelSettings()
	if got.MaxContextTokens != 10 || got.CompletionTimeoutSeconds != 20 || got.SystemPromptAddition != "" || got.Sampling.TopK == nil || *got.Sampling.TopK != 5 {
		t.Errorf("unexpected default settings: %+v", got)
	}
}

func TestChatModel_Settings(t *testing.T) {
	m := ChatModel{MaxContextTokens: 1, CompletionTimeoutSeconds: 2, SystemPromptAddition: "x", Sampling: ChatSampling{Temperature: fptr(0)}}
	got := m.Settings()
	if got.MaxContextTokens != 1 || got.CompletionTimeoutSeconds != 2 || got.SystemPromptAddition != "x" || got.Sampling.Temperature == nil {
		t.Errorf("unexpected settings: %+v", got)
	}
}

func TestResolveEffectiveChatModel(t *testing.T) {
	endpoint := ChatEndpoint{Model: "default-up", MaxContextTokens: 100, CompletionTimeoutSeconds: 9, Sampling: ChatSampling{TopP: fptr(0.5)}}
	models := []ChatModel{
		{ID: "on", Model: "on-up", Enabled: true, MaxContextTokens: 7, SystemPromptAddition: "add", CompletionTimeoutSeconds: 3},
		{ID: "off", Model: "off-up", Enabled: false, MaxContextTokens: 8},
	}
	defaultSettings := endpoint.DefaultModelSettings()
	cases := []struct {
		name     string
		id       string
		models   []ChatModel
		upstream string
		resolved bool
		ctx      int
		addition string
	}{
		{"default id", "", models, "default-up", true, 100, ""},
		{"default id with nil models", "", nil, "default-up", true, 100, ""},
		{"enabled row", "on", models, "on-up", true, 7, "add"},
		{"disabled row", "off", models, "default-up", false, 100, ""},
		{"missing row", "gone", models, "default-up", false, 100, ""},
		{"nil models", "on", nil, "default-up", false, 100, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ResolveEffectiveChatModel(c.id, c.models, endpoint)
			if got.ModelID != c.id || got.Upstream != c.upstream || got.Resolved != c.resolved ||
				got.Settings.MaxContextTokens != c.ctx || got.Settings.SystemPromptAddition != c.addition {
				t.Errorf("unexpected result: %+v", got)
			}
			if !c.resolved || c.id == "" {
				if got.Settings.Sampling.TopP == nil || *got.Settings.Sampling.TopP != 0.5 || got.Settings.CompletionTimeoutSeconds != defaultSettings.CompletionTimeoutSeconds {
					t.Errorf("Default fallback must carry ALL Default values, got %+v", got.Settings)
				}
			}
		})
	}
}

func TestChatEndpoint_WithEffective(t *testing.T) {
	orig := ChatEndpoint{
		BaseURL: "http://b", APIKey: "k", Model: "m", Enabled: true, SystemPrompt: "sp", DefaultAgentID: "ag",
		WebSearchEnabled: true, WebSearchBaseURL: "w", WebSearchResultCount: 5,
		MaxContextTokens: 1, CompletionTimeoutSeconds: 2, Sampling: ChatSampling{TopK: iptr(1)},
	}
	eff := EffectiveChatModel{Upstream: "up", Settings: ChatModelSettings{
		MaxContextTokens: 10, CompletionTimeoutSeconds: 20, SystemPromptAddition: "ignored",
		Sampling: ChatSampling{Temperature: fptr(0.1)},
	}}
	got := orig.WithEffective(eff)
	if got.Model != "up" || got.MaxContextTokens != 10 || got.CompletionTimeoutSeconds != 20 ||
		got.Sampling.Temperature == nil || got.Sampling.TopK != nil {
		t.Errorf("effective values not applied: %+v", got)
	}
	if got.BaseURL != "http://b" || got.APIKey != "k" || !got.Enabled || got.SystemPrompt != "sp" || got.DefaultAgentID != "ag" ||
		!got.WebSearchEnabled || got.WebSearchBaseURL != "w" || got.WebSearchResultCount != 5 {
		t.Errorf("non-model fields must be kept: %+v", got)
	}
	if orig.Model != "m" || orig.MaxContextTokens != 1 {
		t.Errorf("receiver must not be mutated: %+v", orig)
	}
}

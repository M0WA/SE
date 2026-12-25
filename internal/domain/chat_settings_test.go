package domain

import (
	"encoding/json"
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

func TestChatModel_Settings(t *testing.T) {
	m := ChatModel{MaxContextTokens: 1, CompletionTimeoutSeconds: 2, SystemPromptAddition: "x", Sampling: ChatSampling{Temperature: fptr(0)}}
	got := m.Settings()
	if got.MaxContextTokens != 1 || got.CompletionTimeoutSeconds != 2 || got.SystemPromptAddition != "x" || got.Sampling.Temperature == nil {
		t.Errorf("unexpected settings: %+v", got)
	}
}

// TestResolveEffectiveChatModel covers the common id resolution cases
// (enabled/disabled/missing/empty) against a models slice that includes the
// IsDefault row; TestResolveEffectiveChatModel_PanicsWithoutDefaultRow and
// chat_model_test.go cover the invariant edge separately.
func TestResolveEffectiveChatModel(t *testing.T) {
	def := ChatModel{ID: "default-id", IsDefault: true, Model: "default-up", MaxContextTokens: 100, CompletionTimeoutSeconds: 9, Sampling: ChatSampling{TopP: fptr(0.5)}}
	models := []ChatModel{
		def,
		{ID: "on", Model: "on-up", Enabled: true, MaxContextTokens: 7, SystemPromptAddition: "add", CompletionTimeoutSeconds: 3},
		{ID: "off", Model: "off-up", Enabled: false, MaxContextTokens: 8},
	}
	defaultSettings := def.Settings()
	cases := []struct {
		name     string
		id       string
		upstream string
		resolved bool
		ctx      int
		addition string
	}{
		{"default id", "", "default-up", true, 100, ""},
		{"enabled row", "on", "on-up", true, 7, "add"},
		{"disabled row", "off", "default-up", false, 100, ""},
		{"missing row", "gone", "default-up", false, 100, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ResolveEffectiveChatModel(c.id, models)
			if got.ModelID != c.id || got.Upstream != c.upstream || got.Resolved != c.resolved ||
				got.Settings.MaxContextTokens != c.ctx || got.Settings.SystemPromptAddition != c.addition {
				t.Errorf("unexpected result: %+v", got)
			}
			if !c.resolved || c.id == "" {
				if got.Settings.Sampling.TopP == nil || *got.Settings.Sampling.TopP != 0.5 || got.Settings.CompletionTimeoutSeconds != defaultSettings.CompletionTimeoutSeconds {
					t.Errorf("default fallback must carry ALL default-row values, got %+v", got.Settings)
				}
			}
		})
	}
}

// TestResolveEffectiveChatModel_PanicsWithoutDefaultRow proves the
// "models must contain exactly one IsDefault row" precondition is enforced
// as an invariant-violation panic, not a quiet wrong answer -- see the
// function's own doc comment.
func TestResolveEffectiveChatModel_PanicsWithoutDefaultRow(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("expected a panic with no IsDefault row in models")
		}
	}()
	ResolveEffectiveChatModel("", []ChatModel{{ID: "a"}})
}

func TestChatSampling_IsZero(t *testing.T) {
	if !(ChatSampling{}).IsZero() {
		t.Error("empty must be zero")
	}
	for _, s := range []ChatSampling{
		{Temperature: fptr(0)}, {TopP: fptr(1)}, {TopK: iptr(0)}, {MaxOutputTokens: iptr(1)},
	} {
		if s.IsZero() {
			t.Errorf("%+v must not be zero", s)
		}
	}
}

// assertOverrideRequestWinsPerField checks that a request-side field, even a
// zero value like 0, overrides the model's value, while an unset request
// field falls back to the model's. Extracted from TestChatSampling_Override
// to keep that function's cognitive complexity under the Sonar S3776 limit.
func assertOverrideRequestWinsPerField(t *testing.T, model ChatSampling) {
	t.Helper()
	got := model.Override(ChatSampling{Temperature: fptr(0), TopK: iptr(0), MaxOutputTokens: iptr(500)})
	if *got.Temperature != 0 || *got.TopP != 0.9 || *got.TopK != 0 || *got.MaxOutputTokens != 500 {
		t.Errorf("unexpected merge: %+v", got)
	}
}

// assertOverrideEmptyRequestCopiesModel checks that an empty request keeps
// the model's own values, and that those values are copied rather than
// aliased through the same pointers. Extracted for the same reason as
// assertOverrideRequestWinsPerField above.
func assertOverrideEmptyRequestCopiesModel(t *testing.T, model ChatSampling) {
	t.Helper()
	got := model.Override(ChatSampling{})
	if *got.Temperature != 0.7 || *got.MaxOutputTokens != 1000 {
		t.Errorf("unexpected: %+v", got)
	}
	if got.Temperature == model.Temperature || got.MaxOutputTokens == model.MaxOutputTokens {
		t.Error("pointers must be copied, not shared")
	}
}

// assertOverrideClampsToModelCeiling checks that a request's MaxOutputTokens
// above the model's own ceiling is clamped down to it, without mutating the
// receiver. Extracted for the same reason as
// assertOverrideRequestWinsPerField above.
func assertOverrideClampsToModelCeiling(t *testing.T, model ChatSampling) {
	t.Helper()
	got := model.Override(ChatSampling{MaxOutputTokens: iptr(5000)})
	if *got.MaxOutputTokens != 1000 {
		t.Errorf("want clamp to 1000, got %d", *got.MaxOutputTokens)
	}
	if *model.MaxOutputTokens != 1000 {
		t.Error("receiver mutated")
	}
}

func TestChatSampling_Override(t *testing.T) {
	model := ChatSampling{Temperature: fptr(0.7), TopP: fptr(0.9), TopK: iptr(40), MaxOutputTokens: iptr(1000)}
	t.Run("request wins per field", func(t *testing.T) {
		assertOverrideRequestWinsPerField(t, model)
	})
	t.Run("empty request keeps model values, copied", func(t *testing.T) {
		assertOverrideEmptyRequestCopiesModel(t, model)
	})
	t.Run("max tokens clamped to model ceiling", func(t *testing.T) {
		assertOverrideClampsToModelCeiling(t, model)
	})
	t.Run("no model ceiling means no clamp", func(t *testing.T) {
		got := ChatSampling{}.Override(ChatSampling{MaxOutputTokens: iptr(5000), TopP: fptr(0.5)})
		if *got.MaxOutputTokens != 5000 || *got.TopP != 0.5 || got.Temperature != nil || got.TopK != nil {
			t.Errorf("unexpected: %+v", got)
		}
	})
	t.Run("both unset stays nil", func(t *testing.T) {
		if !(ChatSampling{}).Override(ChatSampling{}).IsZero() {
			t.Error("want zero")
		}
	})
}

func TestChatSampling_JSON(t *testing.T) {
	b, err := json.Marshal(ChatSampling{Temperature: fptr(0), TopK: iptr(0), MaxOutputTokens: iptr(5)})
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"temperature":0,"top_k":0,"max_tokens":5}` {
		t.Errorf("unexpected JSON: %s", b)
	}
	var back ChatSampling
	if err := json.Unmarshal([]byte(`{"top_p":0.5,"max_tokens":9}`), &back); err != nil || *back.TopP != 0.5 || *back.MaxOutputTokens != 9 {
		t.Errorf("unexpected decode: %+v %v", back, err)
	}
}

// TestChatThinking exercises Effective's own logic in isolation: it resolves
// whatever ChatThinking value it's given, agnostic to how Default was
// computed upstream (see TestChatThinkingCarriedThroughSettings for that).
func TestChatThinking(t *testing.T) {
	yes, no := true, false
	cases := []struct {
		name string
		th   ChatThinking
		req  *bool
		want *bool
	}{
		{"unsupported ignores request", ChatThinking{}, &yes, nil},
		{"unsupported nil", ChatThinking{}, nil, nil},
		{"supported default false", ChatThinking{Supported: true}, nil, &no},
		{"supported default true", ChatThinking{Supported: true, Default: true}, nil, &yes},
		{"request overrides default", ChatThinking{Supported: true, Default: true}, &no, &no},
		{"request true over default false", ChatThinking{Supported: true}, &yes, &yes},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := c.th.Effective(c.req)
			if (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
				t.Errorf("want %v, got %v", c.want, got)
			}
		})
	}
}

// TestChatThinkingCarriedThroughSettings proves Default always mirrors
// Supported, even when the stored ThinkingDefault column says otherwise
// (the column is vestigial -- see ChatModel.ThinkingDefault's own doc
// comment): thinking defaults on for every user whenever a model supports
// it, no separate per-model override.
func TestChatThinkingCarriedThroughSettings(t *testing.T) {
	m := ChatModel{ThinkingSupported: true, ThinkingDefault: false}
	if got := m.Settings().Thinking; !got.Supported || !got.Default {
		t.Errorf("model settings: %+v", got)
	}
	m2 := ChatModel{ThinkingSupported: false, ThinkingDefault: true}
	if got := m2.Settings().Thinking; got.Supported || got.Default {
		t.Errorf("model settings (unsupported): %+v", got)
	}
}

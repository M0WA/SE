package domain_test

import (
	"testing"
	"time"

	"searchengine/internal/domain"
)

func TestNewChatModelID(t *testing.T) {
	if got := domain.NewChatModelID("Fast Model", nil); got != "fast_model" {
		t.Errorf("got %q", got)
	}
	if got := domain.NewChatModelID("Fast Model", map[string]bool{"fast_model": true}); got != "fast_model_2" {
		t.Errorf("collision: got %q", got)
	}
	if got := domain.NewChatModelID("!!!", nil); !domain.SlugIDPattern.MatchString(got) {
		t.Errorf("fallback %q does not match SlugIDPattern", got)
	}
}

func TestResolveActiveChatModel(t *testing.T) {
	models := []domain.ChatModel{
		{ID: "default-id", IsDefault: true, Model: "dflt"},
		{ID: "fast", Model: "up/fast", Enabled: true},
		{ID: "off", Model: "up/off", Enabled: false},
	}
	cases := []struct {
		name, id, want string
		ok             bool
	}{
		{"empty is default", "", "dflt", true},
		{"enabled row", "fast", "up/fast", true},
		{"disabled row falls back", "off", "dflt", false},
		{"missing row falls back", "gone", "dflt", false},
	}
	for _, c := range cases {
		got, ok := domain.ResolveActiveChatModel(c.id, models)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: got (%q,%v), want (%q,%v)", c.name, got, ok, c.want, c.ok)
		}
	}
}

// TestResolveActiveChatModel_PanicsWithoutDefaultRow mirrors
// TestResolveEffectiveChatModel_PanicsWithoutDefaultRow for
// ResolveActiveChatModel's own copy of the same invariant.
func TestResolveActiveChatModel_PanicsWithoutDefaultRow(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("expected a panic with no IsDefault row in models")
		}
	}()
	domain.ResolveActiveChatModel("fast", []domain.ChatModel{{ID: "fast", Enabled: true}})
}

func TestHasExactlyOneDefault(t *testing.T) {
	cases := []struct {
		name   string
		models []domain.ChatModel
		want   bool
	}{
		{"nil", nil, false},
		{"none default", []domain.ChatModel{{ID: "a"}, {ID: "b"}}, false},
		{"exactly one", []domain.ChatModel{{ID: "a"}, {ID: "b", IsDefault: true}}, true},
		{"two defaults", []domain.ChatModel{{ID: "a", IsDefault: true}, {ID: "b", IsDefault: true}}, false},
	}
	for _, c := range cases {
		if got := domain.HasExactlyOneDefault(c.models); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestDefaultChatModel(t *testing.T) {
	models := []domain.ChatModel{{ID: "a"}, {ID: "b", IsDefault: true, Model: "b-up"}}
	got, ok := domain.DefaultChatModel(models)
	if !ok || got.ID != "b" || got.Model != "b-up" {
		t.Errorf("got %+v, %v", got, ok)
	}
	if _, ok := domain.DefaultChatModel(nil); ok {
		t.Error("nil models: expected ok=false")
	}
}

func TestActiveChatModel_Switching(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name  string
		since time.Time
		want  bool
	}{
		{"zero", time.Time{}, false},
		{"fresh", now.Add(-time.Minute), true},
		{"just inside", now.Add(-domain.ActiveChatModelSwitchStale + time.Second), true},
		{"boundary is stale", now.Add(-domain.ActiveChatModelSwitchStale), false},
		{"stale", now.Add(-time.Hour), false},
	}
	for _, c := range cases {
		a := domain.ActiveChatModel{SwitchingSince: c.since}
		if got := a.Switching(now); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

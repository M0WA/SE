package domain_test

import (
	"testing"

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

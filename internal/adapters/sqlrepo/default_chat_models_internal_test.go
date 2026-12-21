package sqlrepo

import (
	"context"
	"testing"

	"searchengine/internal/domain"
)

// TestSeedDefaultChatModels_InsertErrorSurfaces swaps in a seed list whose
// second row collides with the first's primary key, so the count check passes
// on the empty table and a later insert fails.
func TestSeedDefaultChatModels_InsertErrorSurfaces(t *testing.T) {
	orig := defaultChatModels
	t.Cleanup(func() { defaultChatModels = orig })
	defaultChatModels = []domain.ChatModel{
		{ID: "dup", Name: "A", Model: "a", Enabled: true},
		{ID: "dup", Name: "B", Model: "b", Enabled: true},
	}

	repo, err := New(context.Background(), "sqlite", "file:seedchatmodels_internal?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })

	if err := repo.SeedDefaultChatModels(context.Background()); err == nil {
		t.Fatal("expected an insert error from the duplicate id")
	}
}

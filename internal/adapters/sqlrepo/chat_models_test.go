package sqlrepo_test

import (
	"context"
	"errors"
	"testing"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// fptr/iptr are tiny pointer-literal helpers for domain.ChatSampling's
// *float64/*int fields in test fixtures below.
func fptr(v float64) *float64 { return &v }
func iptr(v int) *int         { return &v }

func TestChatModels_CreateListRoundTripAndOrdering(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()

	got, err := repo.ListChatModels(ctx)
	if err != nil || len(got) != 0 {
		t.Fatalf("expected empty list, got %+v, %v", got, err)
	}

	for _, m := range []domain.ChatModel{
		{ID: "b", Name: "Beta", Model: "m-b", Enabled: true, Position: 2},
		{ID: "z", Name: "Zeta", Model: "m-z", Enabled: false, Position: 1},
		{ID: "a", Name: "Alpha", Model: "m-a", Enabled: true, Position: 2},
	} {
		if err := repo.CreateChatModel(ctx, m); err != nil {
			t.Fatalf("create %s: %v", m.ID, err)
		}
	}
	got, err = repo.ListChatModels(ctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	order := ""
	for _, m := range got {
		order += m.ID
	}
	if order != "zab" {
		t.Errorf("expected position-then-name order zab, got %s", order)
	}
	if got[0].Enabled || got[0].Model != "m-z" || got[0].Name != "Zeta" || got[0].Position != 1 {
		t.Errorf("unexpected round trip: %+v", got[0])
	}
}

func TestChatModels_DuplicateIDErrors(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	m := domain.ChatModel{ID: "a", Name: "A", Model: "m", Enabled: true}
	if err := repo.CreateChatModel(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateChatModel(ctx, m); err == nil {
		t.Error("expected duplicate id error")
	}
}

func TestChatModels_UpdateAndNotFound(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	if err := repo.CreateChatModel(ctx, domain.ChatModel{ID: "a", Name: "A", Model: "m", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateChatModel(ctx, domain.ChatModel{ID: "a", Name: "A2", Model: "m2", Enabled: false, Position: 7}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got, _ := repo.ListChatModels(ctx)
	if len(got) != 1 || got[0].Name != "A2" || got[0].Model != "m2" || got[0].Enabled || got[0].Position != 7 {
		t.Errorf("unexpected update result: %+v", got)
	}
	if err := repo.UpdateChatModel(ctx, domain.ChatModel{ID: "nope"}); !errors.Is(err, ports.ErrChatModelNotFound) {
		t.Errorf("expected ErrChatModelNotFound, got %v", err)
	}
}

func TestChatModels_DeleteAndNotFound(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	if err := repo.CreateChatModel(ctx, domain.ChatModel{ID: "a", Name: "A", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteChatModel(ctx, "a"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := repo.DeleteChatModel(ctx, "a"); !errors.Is(err, ports.ErrChatModelNotFound) {
		t.Errorf("expected ErrChatModelNotFound, got %v", err)
	}
}

func TestChatModels_ClosedDBErrors(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	_ = repo.Close()
	if _, err := repo.ListChatModels(ctx); err == nil {
		t.Error("list: expected error")
	}
	if err := repo.CreateChatModel(ctx, domain.ChatModel{ID: "a"}); err == nil {
		t.Error("create: expected error")
	}
	if err := repo.UpdateChatModel(ctx, domain.ChatModel{ID: "a"}); err == nil {
		t.Error("update: expected error")
	}
	if err := repo.DeleteChatModel(ctx, "a"); err == nil {
		t.Error("delete: expected error")
	}
}

func TestChatModels_SettingsRoundTripCreateListUpdate(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	full := domain.ChatModel{
		ID: "full", Name: "Full", Model: "m-full", Enabled: true,
		MaxContextTokens: 24576, CompletionTimeoutSeconds: 600, SystemPromptAddition: "Answer in German.",
		Sampling: domain.ChatSampling{Temperature: fptr(0), TopP: fptr(0.95), TopK: iptr(0), MaxOutputTokens: iptr(1024)},
	}
	bare := domain.ChatModel{ID: "bare", Name: "Bare", Model: "m-bare", Enabled: true, Position: 1}
	for _, m := range []domain.ChatModel{full, bare} {
		if err := repo.CreateChatModel(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	got, err := repo.ListChatModels(ctx)
	if err != nil || len(got) != 2 {
		t.Fatalf("list: %+v, %v", got, err)
	}
	f := got[0]
	if f.ID != "full" || f.MaxContextTokens != 24576 || f.CompletionTimeoutSeconds != 600 || f.SystemPromptAddition != "Answer in German." {
		t.Errorf("scalar settings not persisted: %+v", f)
	}
	s := f.Sampling
	if s.Temperature == nil || *s.Temperature != 0 || s.TopP == nil || *s.TopP != 0.95 || s.TopK == nil || *s.TopK != 0 || s.MaxOutputTokens == nil || *s.MaxOutputTokens != 1024 {
		t.Errorf("sampling (incl. explicit zeros) not persisted: %+v", s)
	}
	if got[1].Sampling != (domain.ChatSampling{}) || got[1].MaxContextTokens != 0 || got[1].SystemPromptAddition != "" {
		t.Errorf("a bare row must read back with nil sampling (NULL), got %+v", got[1])
	}

	// Update replaces every settings column, nil resetting to NULL.
	upd := bare
	upd.MaxContextTokens, upd.CompletionTimeoutSeconds, upd.SystemPromptAddition = 5, 6, "x"
	upd.Sampling = domain.ChatSampling{TopK: iptr(7)}
	full.Sampling = domain.ChatSampling{}
	for _, m := range []domain.ChatModel{upd, full} {
		if err := repo.UpdateChatModel(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	got, _ = repo.ListChatModels(ctx)
	byID := map[string]domain.ChatModel{got[0].ID: got[0], got[1].ID: got[1]}
	if b := byID["bare"]; b.MaxContextTokens != 5 || b.CompletionTimeoutSeconds != 6 || b.SystemPromptAddition != "x" || b.Sampling.TopK == nil || *b.Sampling.TopK != 7 || b.Sampling.Temperature != nil {
		t.Errorf("update not persisted: %+v", b)
	}
	if fu := byID["full"]; fu.Sampling != (domain.ChatSampling{}) {
		t.Errorf("update with nil sampling must reset to NULL, got %+v", fu.Sampling)
	}
}

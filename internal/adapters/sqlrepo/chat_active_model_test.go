package sqlrepo_test

import (
	"context"
	"testing"
	"time"

	"searchengine/internal/domain"
)

func TestGetActiveChatModel_NoRowIsZeroValue(t *testing.T) {
	repo := newTestRepo(t)
	got, err := repo.GetActiveChatModel(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != (domain.ActiveChatModel{}) {
		t.Errorf("expected zero value, got %+v", got)
	}
}

func TestSetActiveChatModel_RoundTripsAllFields(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	now := time.Now().UTC()
	want := domain.ActiveChatModel{
		ModelID: "fast", TargetID: "slow", SwitchingSince: now.Add(-time.Minute),
		LastError: "boom", LastErrorAt: now.Add(-time.Hour), UpdatedAt: now,
	}
	if err := repo.SetActiveChatModel(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetActiveChatModel(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.ModelID != "fast" || got.TargetID != "slow" || got.LastError != "boom" {
		t.Errorf("string fields did not round trip: %+v", got)
	}
	if !got.SwitchingSince.Equal(want.SwitchingSince) || !got.LastErrorAt.Equal(want.LastErrorAt) || !got.UpdatedAt.Equal(want.UpdatedAt) {
		t.Errorf("time fields did not round trip: %+v", got)
	}
}

func TestSetActiveChatModel_ZeroTimesAndSecondUpsertOverwrite(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	if err := repo.SetActiveChatModel(ctx, domain.ActiveChatModel{ModelID: "a", SwitchingSince: time.Now(), UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetActiveChatModel(ctx, domain.ActiveChatModel{ModelID: "b", UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetActiveChatModel(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.ModelID != "b" || !got.SwitchingSince.IsZero() || !got.LastErrorAt.IsZero() {
		t.Errorf("expected the second upsert to replace the first, got %+v", got)
	}
}

func TestSetChatEndpoint_DoesNotClobberActiveChatModel(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	if err := repo.SetActiveChatModel(ctx, domain.ActiveChatModel{ModelID: "fast", UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetChatEndpoint(ctx, domain.ChatEndpoint{BaseURL: "http://x", Model: "m", Enabled: true, UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetActiveChatModel(ctx)
	if err != nil || got.ModelID != "fast" {
		t.Fatalf("endpoint save clobbered the active model: %+v, %v", got, err)
	}
}

func TestActiveChatModel_ClosedDBErrors(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	_ = repo.Close()
	if _, err := repo.GetActiveChatModel(ctx); err == nil {
		t.Error("get: expected error")
	}
	if err := repo.SetActiveChatModel(ctx, domain.ActiveChatModel{}); err == nil {
		t.Error("set: expected error")
	}
}

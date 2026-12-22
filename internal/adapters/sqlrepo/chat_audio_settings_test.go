package sqlrepo_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

func newChatAudioSettings() domain.ChatAudioSettings {
	return domain.ChatAudioSettings{
		TranscribeEnabled: true, TranscribeBaseURL: "https://inference.example/v1",
		TranscribeAPIKey: "sk-test", TranscribeModel: "openai/whisper-large-v3",
		UpdatedAt: time.Now().UTC(),
	}
}

func TestGetChatAudioSettings_NotConfigured(t *testing.T) {
	repo := newTestRepo(t)
	_, err := repo.GetChatAudioSettings(context.Background())
	if !errors.Is(err, ports.ErrChatAudioSettingsNotConfigured) {
		t.Errorf("expected ErrChatAudioSettingsNotConfigured, got %v", err)
	}
}

func TestSetChatAudioSettings_ThenGetRoundTrips(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	v := newChatAudioSettings()

	if err := repo.SetChatAudioSettings(ctx, v); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got, err := repo.GetChatAudioSettings(ctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !got.TranscribeEnabled || got.TranscribeBaseURL != v.TranscribeBaseURL || got.TranscribeAPIKey != v.TranscribeAPIKey || got.TranscribeModel != v.TranscribeModel {
		t.Errorf("expected transcribe fields to round trip, got %+v", got)
	}
	if got.UpdatedAt.IsZero() {
		t.Errorf("expected UpdatedAt to round trip, got %+v", got)
	}
}

func TestSetChatAudioSettings_SecondCallOverwritesRatherThanDuplicating(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	v := newChatAudioSettings()
	if err := repo.SetChatAudioSettings(ctx, v); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	v.TranscribeEnabled = false
	v.TranscribeBaseURL = "http://new.example/v1"
	v.TranscribeAPIKey = "sk-rotated"
	v.TranscribeModel = "new-model"
	v.UpdatedAt = v.UpdatedAt.Add(time.Hour)
	if err := repo.SetChatAudioSettings(ctx, v); err != nil {
		t.Fatalf("unexpected error on second SetChatAudioSettings: %v", err)
	}

	got, err := repo.GetChatAudioSettings(ctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.TranscribeEnabled || got.TranscribeBaseURL != "http://new.example/v1" || got.TranscribeAPIKey != "sk-rotated" || got.TranscribeModel != "new-model" {
		t.Errorf("expected updated fields to replace the original, got %+v", got)
	}

	counts, err := repo.TableRowCounts(ctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if counts["chat_audio_settings"] != 1 {
		t.Errorf("expected exactly one chat_audio_settings row after two SetChatAudioSettings calls, got %d", counts["chat_audio_settings"])
	}
}

func TestChatAudioSettings_ClosedDatabaseErrors(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	if err := repo.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetChatAudioSettings(ctx); err == nil || errors.Is(err, ports.ErrChatAudioSettingsNotConfigured) {
		t.Errorf("expected a real query error from Get, got %v", err)
	}
	if err := repo.SetChatAudioSettings(ctx, newChatAudioSettings()); err == nil {
		t.Error("expected an error from Set on a closed database")
	}
}

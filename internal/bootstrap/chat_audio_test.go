package bootstrap_test

import (
	"context"
	"errors"
	"testing"

	"searchengine/internal/adapters/settingscrypto"
	"searchengine/internal/bootstrap"
	"searchengine/internal/domain"
)

// fakeChatAudioStore is a minimal ports.ChatAudioStore fake for testing
// DecryptingChatAudioStore's decoration.
type fakeChatAudioStore struct {
	settings domain.ChatAudioSettings
	getErr   error
	setCalls []domain.ChatAudioSettings
}

func (f *fakeChatAudioStore) GetChatAudioSettings(context.Context) (domain.ChatAudioSettings, error) {
	if f.getErr != nil {
		return domain.ChatAudioSettings{}, f.getErr
	}
	return f.settings, nil
}

func (f *fakeChatAudioStore) SetChatAudioSettings(_ context.Context, v domain.ChatAudioSettings) error {
	f.setCalls = append(f.setCalls, v)
	return nil
}

func TestDecryptingChatAudioStore_NilKeyPassesPlaintextThrough(t *testing.T) {
	store := &fakeChatAudioStore{settings: domain.ChatAudioSettings{TranscribeAPIKey: "sk-plain"}}
	d := bootstrap.NewDecryptingChatAudioStore(store, nil)
	v, err := d.GetChatAudioSettings(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if v.TranscribeAPIKey != "sk-plain" {
		t.Errorf("expected the plaintext key unchanged, got %q", v.TranscribeAPIKey)
	}
}

func TestDecryptingChatAudioStore_DecryptsAnEncryptedValue(t *testing.T) {
	key, err := settingscrypto.ParseKey(hex64())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	enc, err := settingscrypto.Encrypt(key, "sk-real-secret")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	store := &fakeChatAudioStore{settings: domain.ChatAudioSettings{TranscribeAPIKey: enc}}
	d := bootstrap.NewDecryptingChatAudioStore(store, key)
	v, err := d.GetChatAudioSettings(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if v.TranscribeAPIKey != "sk-real-secret" {
		t.Errorf("expected the decrypted key, got %q", v.TranscribeAPIKey)
	}
}

func TestDecryptingChatAudioStore_FailureClearsTheKeyRatherThanLeakingCiphertext(t *testing.T) {
	key, err := settingscrypto.ParseKey(hex64())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	enc, err := settingscrypto.Encrypt(key, "sk-real-secret")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	store := &fakeChatAudioStore{settings: domain.ChatAudioSettings{TranscribeAPIKey: enc}}
	d := bootstrap.NewDecryptingChatAudioStore(store, nil)
	v, err := d.GetChatAudioSettings(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if v.TranscribeAPIKey != "" {
		t.Errorf("expected the key cleared on a decryption failure, got %q", v.TranscribeAPIKey)
	}
}

// TestDecryptingChatAudioStore_UnderlyingStoreErrorPropagates proves a
// GetChatAudioSettings error from the wrapped store passes straight
// through, never masked as a decryption failure.
func TestDecryptingChatAudioStore_UnderlyingStoreErrorPropagates(t *testing.T) {
	wantErr := errors.New("db unavailable")
	store := &fakeChatAudioStore{getErr: wantErr}
	d := bootstrap.NewDecryptingChatAudioStore(store, nil)
	_, err := d.GetChatAudioSettings(context.Background())
	if !errors.Is(err, wantErr) {
		t.Errorf("expected the underlying store's error to propagate, got %v", err)
	}
}

// TestDecryptingChatAudioStore_SetChatAudioSettingsIsPromotedUnchanged
// proves the embedded ports.ChatAudioStore's SetChatAudioSettings is
// used as-is (no encryption happens here -- that's restapi's job before
// ever calling Set), just promoted through the embedding.
func TestDecryptingChatAudioStore_SetChatAudioSettingsIsPromotedUnchanged(t *testing.T) {
	store := &fakeChatAudioStore{}
	d := bootstrap.NewDecryptingChatAudioStore(store, nil)
	want := domain.ChatAudioSettings{TranscribeAPIKey: "enc:v1:whatever"}
	if err := d.SetChatAudioSettings(context.Background(), want); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(store.setCalls) != 1 || store.setCalls[0].TranscribeAPIKey != want.TranscribeAPIKey {
		t.Errorf("expected Set called through unchanged, got %+v", store.setCalls)
	}
}

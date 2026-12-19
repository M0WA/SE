package bootstrap_test

import (
	"context"
	"errors"
	"testing"

	"searchengine/internal/adapters/settingscrypto"
	"searchengine/internal/bootstrap"
	"searchengine/internal/domain"
)

// fakeChatEndpointStore is a minimal ports.ChatEndpointStore fake for
// testing DecryptingChatEndpointStore's decoration.
type fakeChatEndpointStore struct {
	endpoint domain.ChatEndpoint
	getErr   error
	setCalls []domain.ChatEndpoint
}

func (f *fakeChatEndpointStore) GetChatEndpoint(context.Context) (domain.ChatEndpoint, error) {
	if f.getErr != nil {
		return domain.ChatEndpoint{}, f.getErr
	}
	return f.endpoint, nil
}

func (f *fakeChatEndpointStore) SetChatEndpoint(_ context.Context, e domain.ChatEndpoint) error {
	f.setCalls = append(f.setCalls, e)
	return nil
}

func TestDecryptingChatEndpointStore_NilKeyPassesPlaintextThrough(t *testing.T) {
	store := &fakeChatEndpointStore{endpoint: domain.ChatEndpoint{APIKey: "sk-plain", Model: "m"}}
	d := bootstrap.NewDecryptingChatEndpointStore(store, nil)
	e, err := d.GetChatEndpoint(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if e.APIKey != "sk-plain" || e.Model != "m" {
		t.Errorf("expected the endpoint unchanged, got %+v", e)
	}
}

func TestDecryptingChatEndpointStore_DecryptsAnEncryptedValue(t *testing.T) {
	key, err := settingscrypto.ParseKey(hex64())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	enc, err := settingscrypto.Encrypt(key, "sk-real-secret")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	store := &fakeChatEndpointStore{endpoint: domain.ChatEndpoint{APIKey: enc}}
	d := bootstrap.NewDecryptingChatEndpointStore(store, key)
	e, err := d.GetChatEndpoint(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if e.APIKey != "sk-real-secret" {
		t.Errorf("expected the decrypted key, got %q", e.APIKey)
	}
}

func TestDecryptingChatEndpointStore_FailureClearsTheKeyRatherThanLeakingCiphertext(t *testing.T) {
	key, err := settingscrypto.ParseKey(hex64())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	enc, err := settingscrypto.Encrypt(key, "sk-real-secret")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	store := &fakeChatEndpointStore{endpoint: domain.ChatEndpoint{APIKey: enc}}
	d := bootstrap.NewDecryptingChatEndpointStore(store, nil)
	e, err := d.GetChatEndpoint(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if e.APIKey != "" {
		t.Errorf("expected the key cleared on a decryption failure, got %q", e.APIKey)
	}
}

// TestDecryptingChatEndpointStore_UnderlyingStoreErrorPropagates proves a
// GetChatEndpoint error from the wrapped store (including
// ErrChatEndpointNotConfigured) passes straight through, never masked as a
// decryption failure.
func TestDecryptingChatEndpointStore_UnderlyingStoreErrorPropagates(t *testing.T) {
	wantErr := errors.New("db unavailable")
	store := &fakeChatEndpointStore{getErr: wantErr}
	d := bootstrap.NewDecryptingChatEndpointStore(store, nil)
	_, err := d.GetChatEndpoint(context.Background())
	if !errors.Is(err, wantErr) {
		t.Errorf("expected the underlying store's error to propagate, got %v", err)
	}
}

// TestDecryptingChatEndpointStore_SetChatEndpointIsPromotedUnchanged proves
// the embedded store's SetChatEndpoint is used as-is (encryption happens in
// restapi before ever calling Set), just promoted through the embedding.
func TestDecryptingChatEndpointStore_SetChatEndpointIsPromotedUnchanged(t *testing.T) {
	store := &fakeChatEndpointStore{}
	d := bootstrap.NewDecryptingChatEndpointStore(store, nil)
	want := domain.ChatEndpoint{APIKey: "enc:v1:whatever"}
	if err := d.SetChatEndpoint(context.Background(), want); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(store.setCalls) != 1 || store.setCalls[0].APIKey != want.APIKey {
		t.Errorf("expected Set called through unchanged, got %+v", store.setCalls)
	}
}

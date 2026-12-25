package bootstrap_test

import (
	"context"
	"errors"
	"testing"

	"searchengine/internal/adapters/settingscrypto"
	"searchengine/internal/bootstrap"
	"searchengine/internal/domain"
)

// fakeChatModelStore is a minimal ports.ChatModelStore fake for testing
// DecryptingChatModelStore's decoration.
type fakeChatModelStore struct {
	models      []domain.ChatModel
	listErr     error
	defaultRow  domain.ChatModel
	defaultErr  error
	createCalls []domain.ChatModel
}

func (f *fakeChatModelStore) ListChatModels(context.Context) ([]domain.ChatModel, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.models, nil
}

func (f *fakeChatModelStore) GetDefaultChatModel(context.Context) (domain.ChatModel, error) {
	if f.defaultErr != nil {
		return domain.ChatModel{}, f.defaultErr
	}
	return f.defaultRow, nil
}

func (f *fakeChatModelStore) CreateChatModel(_ context.Context, m domain.ChatModel) error {
	f.createCalls = append(f.createCalls, m)
	return nil
}
func (f *fakeChatModelStore) UpdateChatModel(context.Context, domain.ChatModel) error { return nil }
func (f *fakeChatModelStore) DeleteChatModel(context.Context, string) error           { return nil }

func TestDecryptingChatModelStore_NilKeyPassesPlaintextThrough(t *testing.T) {
	store := &fakeChatModelStore{models: []domain.ChatModel{{ID: "m", APIKey: "sk-plain", Model: "m"}}}
	d := bootstrap.NewDecryptingChatModelStore(store, nil)
	models, err := d.ListChatModels(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(models) != 1 || models[0].APIKey != "sk-plain" || models[0].Model != "m" {
		t.Errorf("expected the row unchanged, got %+v", models)
	}
}

func TestDecryptingChatModelStore_DecryptsAnEncryptedValue(t *testing.T) {
	key, err := settingscrypto.ParseKey(hex64())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	enc, err := settingscrypto.Encrypt(key, "sk-real-secret")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	store := &fakeChatModelStore{models: []domain.ChatModel{{ID: "m", APIKey: enc}}}
	d := bootstrap.NewDecryptingChatModelStore(store, key)
	models, err := d.ListChatModels(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(models) != 1 || models[0].APIKey != "sk-real-secret" {
		t.Errorf("expected the decrypted key, got %+v", models)
	}
}

func TestDecryptingChatModelStore_FailureClearsTheKeyRatherThanLeakingCiphertext(t *testing.T) {
	key, err := settingscrypto.ParseKey(hex64())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	enc, err := settingscrypto.Encrypt(key, "sk-real-secret")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	store := &fakeChatModelStore{models: []domain.ChatModel{{ID: "m", APIKey: enc}}}
	d := bootstrap.NewDecryptingChatModelStore(store, nil)
	models, err := d.ListChatModels(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(models) != 1 || models[0].APIKey != "" {
		t.Errorf("expected the key cleared on a decryption failure, got %+v", models)
	}
}

// TestDecryptingChatModelStore_UnderlyingListErrorPropagates proves a
// ListChatModels error from the wrapped store passes straight through,
// never masked as a decryption failure.
func TestDecryptingChatModelStore_UnderlyingListErrorPropagates(t *testing.T) {
	wantErr := errors.New("db unavailable")
	store := &fakeChatModelStore{listErr: wantErr}
	d := bootstrap.NewDecryptingChatModelStore(store, nil)
	_, err := d.ListChatModels(context.Background())
	if !errors.Is(err, wantErr) {
		t.Errorf("expected the underlying store's error to propagate, got %v", err)
	}
}

func TestDecryptingChatModelStore_GetDefaultChatModel_DecryptsAndPropagatesErrors(t *testing.T) {
	key, err := settingscrypto.ParseKey(hex64())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	enc, err := settingscrypto.Encrypt(key, "sk-real-secret")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	store := &fakeChatModelStore{defaultRow: domain.ChatModel{ID: "def", APIKey: enc, IsDefault: true}}
	d := bootstrap.NewDecryptingChatModelStore(store, key)
	m, err := d.GetDefaultChatModel(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if m.APIKey != "sk-real-secret" {
		t.Errorf("expected the decrypted key, got %+v", m)
	}

	wantErr := errors.New("no default row")
	store2 := &fakeChatModelStore{defaultErr: wantErr}
	d2 := bootstrap.NewDecryptingChatModelStore(store2, key)
	if _, err := d2.GetDefaultChatModel(context.Background()); !errors.Is(err, wantErr) {
		t.Errorf("expected the underlying store's error to propagate, got %v", err)
	}
}

// TestDecryptingChatModelStore_WritesArePromotedUnchanged proves
// Create/Update/Delete are used as-is (encryption happens in restapi before
// ever calling Create/Update), just promoted through the embedding.
func TestDecryptingChatModelStore_WritesArePromotedUnchanged(t *testing.T) {
	store := &fakeChatModelStore{}
	d := bootstrap.NewDecryptingChatModelStore(store, nil)
	want := domain.ChatModel{ID: "m", APIKey: "enc:v1:whatever"}
	if err := d.CreateChatModel(context.Background(), want); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(store.createCalls) != 1 || store.createCalls[0].APIKey != want.APIKey {
		t.Errorf("expected Create called through unchanged, got %+v", store.createCalls)
	}
}

package bootstrap

import (
	"context"
	"log"

	"searchengine/internal/adapters/settingscrypto"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// DecryptingChatModelStore wraps a ports.ChatModelStore, decrypting each
// row's APIKey on every ListChatModels/GetDefaultChatModel call. The admin
// API seals a row's API key with SETTINGS_ENCRYPTION_KEY on save (see
// Handler.resolveUpdatedAPIKey), and chat reads its serving model live once
// per turn -- so without this wrapper cmd/search would send the sealed
// ciphertext as the Bearer token and every authenticated chat model would
// answer 401. This is the direct successor of the former
// DecryptingChatEndpointStore, now that ChatEndpoint has been promoted into
// ChatModel (see domain.ChatModel's own doc comment): every row --
// including the one flagged IsDefault -- carries its own APIKey now, not
// just a single shared one, so every row needs the same decryption, not
// just a single Get. Decryption happens here, at the one point cmd/search's
// construction can reach both the raw store and SETTINGS_ENCRYPTION_KEY,
// keeping internal/application free of any adapter dependency (same
// reasoning as DecryptingChatVisionStore/DecryptingMCPServerStore).
type DecryptingChatModelStore struct {
	ports.ChatModelStore
	settingsEncryptionKey []byte
}

// NewDecryptingChatModelStore wraps store, decrypting APIKey with
// settingsEncryptionKey on every read. A nil settingsEncryptionKey is fine
// (settingscrypto.Decrypt treats an unconfigured key as already-plaintext).
func NewDecryptingChatModelStore(store ports.ChatModelStore, settingsEncryptionKey []byte) *DecryptingChatModelStore {
	return &DecryptingChatModelStore{ChatModelStore: store, settingsEncryptionKey: settingsEncryptionKey}
}

// ListChatModels overrides the embedded store's method, decrypting APIKey on
// every returned row. A per-row decryption failure is logged and clears
// just that row's key (same fail-fast-and-visible convention as
// DecryptingMCPServerStore), never a reason to fail the whole list.
func (d *DecryptingChatModelStore) ListChatModels(ctx context.Context) ([]domain.ChatModel, error) {
	models, err := d.ChatModelStore.ListChatModels(ctx)
	if err != nil {
		return models, err
	}
	for i := range models {
		models[i].APIKey = decryptChatModelAPIKey(d.settingsEncryptionKey, models[i].APIKey)
	}
	return models, nil
}

// GetDefaultChatModel overrides the embedded store's method, decrypting
// APIKey the same way ListChatModels does. CreateChatModel/UpdateChatModel/
// DeleteChatModel are unaffected, promoted from ports.ChatModelStore
// unchanged (encryption happens in restapi before ever calling Create/
// Update, same as every other sealed-secret store here).
func (d *DecryptingChatModelStore) GetDefaultChatModel(ctx context.Context) (domain.ChatModel, error) {
	m, err := d.ChatModelStore.GetDefaultChatModel(ctx)
	if err != nil {
		return m, err
	}
	m.APIKey = decryptChatModelAPIKey(d.settingsEncryptionKey, m.APIKey)
	return m, nil
}

// decryptChatModelAPIKey is the shared helper behind both methods above: a
// decryption failure is logged and clears the key, so a broken ciphertext
// just fails that model's own connect attempt with its own auth error,
// never the whole call.
func decryptChatModelAPIKey(settingsEncryptionKey []byte, apiKey string) string {
	dec, err := settingscrypto.Decrypt(settingsEncryptionKey, apiKey)
	if err != nil {
		log.Printf("decrypting chat model API key: %v", err)
		return ""
	}
	return dec
}

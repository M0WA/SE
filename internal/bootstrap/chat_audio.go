package bootstrap

import (
	"context"
	"log"

	"searchengine/internal/adapters/settingscrypto"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// DecryptingChatAudioStore wraps a ports.ChatAudioStore, decrypting
// TranscribeAPIKey on every GetChatAudioSettings call -- unlike embedding
// endpoints (decrypted once at startup, see LoadEmbeddingEndpoints), chat
// audio settings are read live once per chat turn (an admin can change
// them without a restart), so decryption happens here, at the one point
// cmd/search's own construction can reach both the raw store and
// SETTINGS_ENCRYPTION_KEY, keeping internal/application free of any
// adapter dependency (see chat_service.go).
type DecryptingChatAudioStore struct {
	ports.ChatAudioStore
	settingsEncryptionKey []byte
}

// NewDecryptingChatAudioStore wraps store, decrypting TranscribeAPIKey with
// settingsEncryptionKey on every read. A nil settingsEncryptionKey is fine
// (settingscrypto.Decrypt treats an unconfigured key as already-plaintext).
func NewDecryptingChatAudioStore(store ports.ChatAudioStore, settingsEncryptionKey []byte) *DecryptingChatAudioStore {
	return &DecryptingChatAudioStore{ChatAudioStore: store, settingsEncryptionKey: settingsEncryptionKey}
}

// GetChatAudioSettings overrides the embedded store's method, decrypting
// TranscribeAPIKey before returning. A decryption failure is logged and
// clears the key (same fail-fast-and-visible convention as
// DecryptEndpointAPIKey), never a reason to fail the whole call --
// SetChatAudioSettings is unaffected, promoted from ports.ChatAudioStore
// unchanged.
func (d *DecryptingChatAudioStore) GetChatAudioSettings(ctx context.Context) (domain.ChatAudioSettings, error) {
	v, err := d.ChatAudioStore.GetChatAudioSettings(ctx)
	if err != nil {
		return v, err
	}
	dec, decErr := settingscrypto.Decrypt(d.settingsEncryptionKey, v.TranscribeAPIKey)
	if decErr != nil {
		log.Printf("decrypting chat audio caption API key: %v", decErr)
		v.TranscribeAPIKey = ""
		return v, nil
	}
	v.TranscribeAPIKey = dec
	return v, nil
}

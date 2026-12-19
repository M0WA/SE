package bootstrap

import (
	"context"
	"log"

	"searchengine/internal/adapters/settingscrypto"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// DecryptingChatEndpointStore wraps a ports.ChatEndpointStore, decrypting
// APIKey on every GetChatEndpoint call. The admin API seals the chat
// endpoint's API key with SETTINGS_ENCRYPTION_KEY on save (see
// Handler.resolveUpdatedAPIKey), and chat reads the endpoint live once per
// turn -- so without this wrapper cmd/search would send the sealed
// ciphertext as the Bearer token and every authenticated chat endpoint
// would answer 401. Decryption happens here, at the one point cmd/search's
// construction can reach both the raw store and SETTINGS_ENCRYPTION_KEY,
// keeping internal/application free of any adapter dependency (same
// reasoning as DecryptingChatVisionStore).
type DecryptingChatEndpointStore struct {
	ports.ChatEndpointStore
	settingsEncryptionKey []byte
}

// NewDecryptingChatEndpointStore wraps store, decrypting APIKey with
// settingsEncryptionKey on every read. A nil settingsEncryptionKey is fine
// (settingscrypto.Decrypt treats an unconfigured key as already-plaintext).
func NewDecryptingChatEndpointStore(store ports.ChatEndpointStore, settingsEncryptionKey []byte) *DecryptingChatEndpointStore {
	return &DecryptingChatEndpointStore{ChatEndpointStore: store, settingsEncryptionKey: settingsEncryptionKey}
}

// GetChatEndpoint overrides the embedded store's method, decrypting APIKey
// before returning. A decryption failure is logged and clears the key (same
// fail-fast-and-visible convention as DecryptEndpointAPIKey), never a
// reason to fail the whole call -- SetChatEndpoint is unaffected, promoted
// from ports.ChatEndpointStore unchanged.
func (d *DecryptingChatEndpointStore) GetChatEndpoint(ctx context.Context) (domain.ChatEndpoint, error) {
	e, err := d.ChatEndpointStore.GetChatEndpoint(ctx)
	if err != nil {
		return e, err
	}
	dec, decErr := settingscrypto.Decrypt(d.settingsEncryptionKey, e.APIKey)
	if decErr != nil {
		log.Printf("decrypting chat endpoint API key: %v", decErr)
		e.APIKey = ""
		return e, nil
	}
	e.APIKey = dec
	return e, nil
}

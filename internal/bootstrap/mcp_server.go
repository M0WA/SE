package bootstrap

import (
	"context"
	"log"

	"searchengine/internal/adapters/settingscrypto"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// DecryptingMCPServerStore wraps a ports.MCPServerStore, decrypting APIKey
// on every list/get call. The admin API seals an "http"-transport server's
// API key with SETTINGS_ENCRYPTION_KEY on save (same as a chat endpoint --
// see DecryptingChatEndpointStore's own doc comment), and ChatService.Chat
// reads the catalog live once per turn, handing srv.APIKey straight to
// mcpclient as a Bearer token -- without this wrapper cmd/search sends the
// sealed ciphertext instead, and every authenticated "http" MCP server
// (including a relay row pointed back at this same host) answers 401.
type DecryptingMCPServerStore struct {
	ports.MCPServerStore
	settingsEncryptionKey []byte
}

// NewDecryptingMCPServerStore wraps store, decrypting APIKey with
// settingsEncryptionKey on every read. A nil settingsEncryptionKey is fine
// (settingscrypto.Decrypt treats an unconfigured key as already-plaintext).
func NewDecryptingMCPServerStore(store ports.MCPServerStore, settingsEncryptionKey []byte) *DecryptingMCPServerStore {
	return &DecryptingMCPServerStore{MCPServerStore: store, settingsEncryptionKey: settingsEncryptionKey}
}

// ListMCPServers overrides the embedded store's method, decrypting APIKey on
// every returned row. A per-row decryption failure is logged and clears
// just that row's key (same fail-fast-and-visible convention as
// DecryptingChatEndpointStore), never a reason to fail the whole list.
func (d *DecryptingMCPServerStore) ListMCPServers(ctx context.Context) ([]domain.MCPServer, error) {
	servers, err := d.MCPServerStore.ListMCPServers(ctx)
	if err != nil {
		return servers, err
	}
	for i := range servers {
		servers[i].APIKey = decryptMCPServerAPIKey(d.settingsEncryptionKey, servers[i].APIKey)
	}
	return servers, nil
}

// GetMCPServerByID overrides the embedded store's method, decrypting APIKey
// the same way ListMCPServers does.
func (d *DecryptingMCPServerStore) GetMCPServerByID(ctx context.Context, id string) (domain.MCPServer, error) {
	s, err := d.MCPServerStore.GetMCPServerByID(ctx, id)
	if err != nil {
		return s, err
	}
	s.APIKey = decryptMCPServerAPIKey(d.settingsEncryptionKey, s.APIKey)
	return s, nil
}

// DecryptingUserMCPServerStore is DecryptingMCPServerStore's per-user
// sibling, for ports.UserMCPServerStore -- same reasoning, since a
// self-service "http" server's APIKey is sealed the same way.
type DecryptingUserMCPServerStore struct {
	ports.UserMCPServerStore
	settingsEncryptionKey []byte
}

// NewDecryptingUserMCPServerStore wraps store, decrypting APIKey with
// settingsEncryptionKey on every read.
func NewDecryptingUserMCPServerStore(store ports.UserMCPServerStore, settingsEncryptionKey []byte) *DecryptingUserMCPServerStore {
	return &DecryptingUserMCPServerStore{UserMCPServerStore: store, settingsEncryptionKey: settingsEncryptionKey}
}

// ListUserMCPServers overrides the embedded store's method, decrypting
// APIKey on every returned row.
func (d *DecryptingUserMCPServerStore) ListUserMCPServers(ctx context.Context, userID string) ([]domain.MCPServer, error) {
	servers, err := d.UserMCPServerStore.ListUserMCPServers(ctx, userID)
	if err != nil {
		return servers, err
	}
	for i := range servers {
		servers[i].APIKey = decryptMCPServerAPIKey(d.settingsEncryptionKey, servers[i].APIKey)
	}
	return servers, nil
}

// GetUserMCPServerByID overrides the embedded store's method, decrypting
// APIKey the same way ListUserMCPServers does.
func (d *DecryptingUserMCPServerStore) GetUserMCPServerByID(ctx context.Context, id string) (domain.MCPServer, error) {
	s, err := d.UserMCPServerStore.GetUserMCPServerByID(ctx, id)
	if err != nil {
		return s, err
	}
	s.APIKey = decryptMCPServerAPIKey(d.settingsEncryptionKey, s.APIKey)
	return s, nil
}

// decryptMCPServerAPIKey is the shared helper behind every method above: a
// decryption failure is logged and clears the key, so a broken ciphertext
// just fails that server's own connect attempt with its own auth error,
// never the whole catalog read.
func decryptMCPServerAPIKey(settingsEncryptionKey []byte, apiKey string) string {
	dec, err := settingscrypto.Decrypt(settingsEncryptionKey, apiKey)
	if err != nil {
		log.Printf("decrypting MCP server API key: %v", err)
		return ""
	}
	return dec
}

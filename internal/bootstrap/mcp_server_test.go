package bootstrap_test

import (
	"context"
	"errors"
	"testing"

	"searchengine/internal/adapters/settingscrypto"
	"searchengine/internal/bootstrap"
	"searchengine/internal/domain"
)

// fakeMCPServerStore is a minimal ports.MCPServerStore fake for testing
// DecryptingMCPServerStore's decoration.
type fakeMCPServerStore struct {
	servers []domain.MCPServer
	byID    domain.MCPServer
	listErr error
	getErr  error
}

func (f *fakeMCPServerStore) ListMCPServers(context.Context) ([]domain.MCPServer, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.servers, nil
}

func (f *fakeMCPServerStore) CreateMCPServer(context.Context, domain.MCPServer) error { return nil }
func (f *fakeMCPServerStore) UpdateMCPServer(context.Context, domain.MCPServer) error { return nil }
func (f *fakeMCPServerStore) DeleteMCPServer(context.Context, string) error           { return nil }

func (f *fakeMCPServerStore) GetMCPServerByID(context.Context, string) (domain.MCPServer, error) {
	if f.getErr != nil {
		return domain.MCPServer{}, f.getErr
	}
	return f.byID, nil
}

func TestDecryptingMCPServerStore_NilKeyPassesPlaintextThrough(t *testing.T) {
	store := &fakeMCPServerStore{servers: []domain.MCPServer{{ID: "s1", APIKey: "sk-plain"}}}
	d := bootstrap.NewDecryptingMCPServerStore(store, nil)
	servers, err := d.ListMCPServers(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(servers) != 1 || servers[0].APIKey != "sk-plain" {
		t.Errorf("expected the server unchanged, got %+v", servers)
	}
}

func TestDecryptingMCPServerStore_DecryptsAnEncryptedValue(t *testing.T) {
	key, err := settingscrypto.ParseKey(hex64())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	enc, err := settingscrypto.Encrypt(key, "sk-real-secret")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	store := &fakeMCPServerStore{servers: []domain.MCPServer{{ID: "s1", APIKey: enc}}, byID: domain.MCPServer{ID: "s1", APIKey: enc}}
	d := bootstrap.NewDecryptingMCPServerStore(store, key)

	servers, err := d.ListMCPServers(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(servers) != 1 || servers[0].APIKey != "sk-real-secret" {
		t.Errorf("expected the decrypted key from ListMCPServers, got %+v", servers)
	}

	s, err := d.GetMCPServerByID(context.Background(), "s1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if s.APIKey != "sk-real-secret" {
		t.Errorf("expected the decrypted key from GetMCPServerByID, got %q", s.APIKey)
	}
}

func TestDecryptingMCPServerStore_FailureClearsTheKeyRatherThanLeakingCiphertext(t *testing.T) {
	key, err := settingscrypto.ParseKey(hex64())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	enc, err := settingscrypto.Encrypt(key, "sk-real-secret")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	store := &fakeMCPServerStore{servers: []domain.MCPServer{{ID: "s1", APIKey: enc}}}
	d := bootstrap.NewDecryptingMCPServerStore(store, nil)
	servers, err := d.ListMCPServers(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if servers[0].APIKey != "" {
		t.Errorf("expected the key cleared on a decryption failure, got %q", servers[0].APIKey)
	}
}

func TestDecryptingMCPServerStore_UnderlyingStoreErrorsPropagate(t *testing.T) {
	wantErr := errors.New("db unavailable")
	store := &fakeMCPServerStore{listErr: wantErr, getErr: wantErr}
	d := bootstrap.NewDecryptingMCPServerStore(store, nil)
	if _, err := d.ListMCPServers(context.Background()); !errors.Is(err, wantErr) {
		t.Errorf("ListMCPServers: expected the underlying store's error to propagate, got %v", err)
	}
	if _, err := d.GetMCPServerByID(context.Background(), "s1"); !errors.Is(err, wantErr) {
		t.Errorf("GetMCPServerByID: expected the underlying store's error to propagate, got %v", err)
	}
}

// fakeUserMCPServerStore is a minimal ports.UserMCPServerStore fake for
// testing DecryptingUserMCPServerStore's decoration.
type fakeUserMCPServerStore struct {
	servers []domain.MCPServer
	byID    domain.MCPServer
	listErr error
	getErr  error
}

func (f *fakeUserMCPServerStore) ListUserMCPServers(context.Context, string) ([]domain.MCPServer, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.servers, nil
}

func (f *fakeUserMCPServerStore) CreateUserMCPServer(context.Context, string, domain.MCPServer) error {
	return nil
}
func (f *fakeUserMCPServerStore) UpdateUserMCPServer(context.Context, string, domain.MCPServer) error {
	return nil
}
func (f *fakeUserMCPServerStore) DeleteUserMCPServer(context.Context, string, string) error {
	return nil
}

func (f *fakeUserMCPServerStore) GetUserMCPServerByID(context.Context, string) (domain.MCPServer, error) {
	if f.getErr != nil {
		return domain.MCPServer{}, f.getErr
	}
	return f.byID, nil
}

func TestDecryptingUserMCPServerStore_DecryptsAnEncryptedValue(t *testing.T) {
	key, err := settingscrypto.ParseKey(hex64())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	enc, err := settingscrypto.Encrypt(key, "sk-real-secret")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	store := &fakeUserMCPServerStore{servers: []domain.MCPServer{{ID: "s1", APIKey: enc}}, byID: domain.MCPServer{ID: "s1", APIKey: enc}}
	d := bootstrap.NewDecryptingUserMCPServerStore(store, key)

	servers, err := d.ListUserMCPServers(context.Background(), "u1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(servers) != 1 || servers[0].APIKey != "sk-real-secret" {
		t.Errorf("expected the decrypted key from ListUserMCPServers, got %+v", servers)
	}

	s, err := d.GetUserMCPServerByID(context.Background(), "s1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if s.APIKey != "sk-real-secret" {
		t.Errorf("expected the decrypted key from GetUserMCPServerByID, got %q", s.APIKey)
	}
}

func TestDecryptingUserMCPServerStore_UnderlyingStoreErrorsPropagate(t *testing.T) {
	wantErr := errors.New("db unavailable")
	store := &fakeUserMCPServerStore{listErr: wantErr, getErr: wantErr}
	d := bootstrap.NewDecryptingUserMCPServerStore(store, nil)
	if _, err := d.ListUserMCPServers(context.Background(), "u1"); !errors.Is(err, wantErr) {
		t.Errorf("ListUserMCPServers: expected the underlying store's error to propagate, got %v", err)
	}
	if _, err := d.GetUserMCPServerByID(context.Background(), "s1"); !errors.Is(err, wantErr) {
		t.Errorf("GetUserMCPServerByID: expected the underlying store's error to propagate, got %v", err)
	}
}

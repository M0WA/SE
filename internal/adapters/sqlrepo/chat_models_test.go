package sqlrepo_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

func TestChatModels_CreateListRoundTripAndOrdering(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()

	got, err := repo.ListChatModels(ctx)
	if err != nil || len(got) != 0 {
		t.Fatalf("expected empty list, got %+v, %v", got, err)
	}

	for _, m := range []domain.ChatModel{
		{ID: "b", Name: "Beta", Model: "m-b", Enabled: true, Position: 2},
		{ID: "z", Name: "Zeta", Model: "m-z", Enabled: false, Position: 1},
		{ID: "a", Name: "Alpha", Model: "m-a", Enabled: true, Position: 2},
	} {
		if err := repo.CreateChatModel(ctx, m); err != nil {
			t.Fatalf("create %s: %v", m.ID, err)
		}
	}
	got, err = repo.ListChatModels(ctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	order := ""
	for _, m := range got {
		order += m.ID
	}
	if order != "zab" {
		t.Errorf("expected position-then-name order zab, got %s", order)
	}
	if got[0].Enabled || got[0].Model != "m-z" || got[0].Name != "Zeta" || got[0].Position != 1 {
		t.Errorf("unexpected round trip: %+v", got[0])
	}
}

func TestChatModels_DuplicateIDErrors(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	m := domain.ChatModel{ID: "a", Name: "A", Model: "m", Enabled: true}
	if err := repo.CreateChatModel(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateChatModel(ctx, m); err == nil {
		t.Error("expected duplicate id error")
	}
}

func TestChatModels_UpdateAndNotFound(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	if err := repo.CreateChatModel(ctx, domain.ChatModel{ID: "a", Name: "A", Model: "m", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateChatModel(ctx, domain.ChatModel{ID: "a", Name: "A2", Model: "m2", Enabled: false, Position: 7}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got, _ := repo.ListChatModels(ctx)
	if len(got) != 1 || got[0].Name != "A2" || got[0].Model != "m2" || got[0].Enabled || got[0].Position != 7 {
		t.Errorf("unexpected update result: %+v", got)
	}
	if err := repo.UpdateChatModel(ctx, domain.ChatModel{ID: "nope"}); !errors.Is(err, ports.ErrChatModelNotFound) {
		t.Errorf("expected ErrChatModelNotFound, got %v", err)
	}
}

func TestChatModels_DeleteAndNotFound(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	if err := repo.CreateChatModel(ctx, domain.ChatModel{ID: "a", Name: "A", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteChatModel(ctx, "a"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := repo.DeleteChatModel(ctx, "a"); !errors.Is(err, ports.ErrChatModelNotFound) {
		t.Errorf("expected ErrChatModelNotFound, got %v", err)
	}
}

func TestChatModels_ClosedDBErrors(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	_ = repo.Close()
	if _, err := repo.ListChatModels(ctx); err == nil {
		t.Error("list: expected error")
	}
	if err := repo.CreateChatModel(ctx, domain.ChatModel{ID: "a"}); err == nil {
		t.Error("create: expected error")
	}
	if err := repo.UpdateChatModel(ctx, domain.ChatModel{ID: "a"}); err == nil {
		t.Error("update: expected error")
	}
	if err := repo.DeleteChatModel(ctx, "a"); err == nil {
		t.Error("delete: expected error")
	}
}

func TestChat_ModelIDRoundTrips(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	createTestUser(t, repo, "alice")
	c, err := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "alice", Title: "t", ModelID: "fast"})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := repo.ListChats(ctx, "alice")
	if len(got) != 1 || got[0].ModelID != "fast" {
		t.Fatalf("expected ModelID round trip, got %+v", got)
	}
	c.ModelID = "slow"
	if err := repo.UpdateChat(ctx, c); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.ListChats(ctx, "alice")
	if got[0].ModelID != "slow" {
		t.Errorf("expected updated ModelID, got %+v", got[0])
	}
}

func TestMigrateChatColumns_AddsModelID(t *testing.T) {
	dsn := uniqueSQLiteDSN(t)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`CREATE TABLE chats (
		id TEXT PRIMARY KEY, user_id TEXT NOT NULL, title TEXT NOT NULL, agent_id TEXT NOT NULL DEFAULT '',
		history TEXT NOT NULL DEFAULT '[]', created_at TEXT NOT NULL, updated_at TEXT NOT NULL
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO chats (id, user_id, title, created_at, updated_at) VALUES ('c1', 'alice', 'old', '2024-01-01T00:00:00Z', '2024-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	repo := reopenSQLiteTestRepo(t, dsn)
	got, err := repo.ListChats(context.Background(), "alice")
	if err != nil || len(got) != 1 || got[0].ModelID != "" || got[0].Title != "old" {
		t.Fatalf("expected legacy row readable with empty ModelID, got %+v, %v", got, err)
	}
}

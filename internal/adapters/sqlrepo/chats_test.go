package sqlrepo_test

import (
	"context"
	"errors"
	"math"
	"reflect"
	"testing"
	"time"

	"searchengine/internal/adapters/sqlrepo"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

func TestCreateChat_ThenListRoundTrips(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	createTestUser(t, repo, "alice")

	c, err := repo.CreateChat(ctx, domain.PersistedChat{
		OwnerUserID: "alice", Title: "My chat", AgentID: "researcher",
		History: []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if c.ID == "" {
		t.Fatal("expected CreateChat to mint a non-empty ID")
	}
	if c.CreatedAt.IsZero() || c.UpdatedAt.IsZero() {
		t.Error("expected CreatedAt/UpdatedAt to be set")
	}

	got, err := repo.ListChats(ctx, "alice")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 || got[0].ID != c.ID {
		t.Fatalf("expected 1 chat, got %+v", got)
	}
	if got[0].Title != "My chat" || got[0].AgentID != "researcher" {
		t.Errorf("unexpected round trip: %+v", got[0])
	}
	if len(got[0].History) != 1 || got[0].History[0].Content != "hi" {
		t.Errorf("expected history round tripped, got %+v", got[0].History)
	}
}

func TestListChats_ScopedToOwner(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	createTestUser(t, repo, "alice")
	createTestUser(t, repo, "bob")

	if _, err := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "alice", Title: "a"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "bob", Title: "b"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	aliceChats, err := repo.ListChats(ctx, "alice")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(aliceChats) != 1 || aliceChats[0].Title != "a" {
		t.Errorf("expected alice to see only her own chat, got %+v", aliceChats)
	}
}

func TestListChats_MostRecentlyUpdatedFirst(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	createTestUser(t, repo, "alice")
	first, err := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "alice", Title: "first"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "alice", Title: "second"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Touch "first" so it becomes the most recently updated.
	first.Title = "first renamed"
	if err := repo.UpdateChat(ctx, first); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got, err := repo.ListChats(ctx, "alice")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 2 || got[0].Title != "first renamed" {
		t.Errorf("expected the just-updated chat first, got %+v", got)
	}
}

func TestUpdateChat_ReplacesEditableFields(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	createTestUser(t, repo, "alice")
	c, err := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "alice", Title: "original"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	c.Title = "renamed"
	c.AgentID = "deep_research"
	c.History = []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "q"}, {Role: domain.ChatRoleAssistant, Content: "a"}}
	if err := repo.UpdateChat(ctx, c); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got, err := repo.ListChats(ctx, "alice")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 || got[0].Title != "renamed" || got[0].AgentID != "deep_research" || len(got[0].History) != 2 {
		t.Errorf("expected every editable field replaced, got %+v", got)
	}
}

func TestUpdateChat_NotFound(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	createTestUser(t, repo, "alice")
	err := repo.UpdateChat(ctx, domain.PersistedChat{ID: "missing", OwnerUserID: "alice", Title: "x"})
	if !errors.Is(err, ports.ErrChatNotFound) {
		t.Errorf("expected ErrChatNotFound, got %v", err)
	}
}

// TestUpdateChat_WrongOwnerNotFound proves updating another user's chat
// (right ID, wrong owner) is indistinguishable from the ID not existing.
func TestUpdateChat_WrongOwnerNotFound(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	createTestUser(t, repo, "alice")
	createTestUser(t, repo, "bob")
	c, err := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "alice", Title: "secret"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	err = repo.UpdateChat(ctx, domain.PersistedChat{ID: c.ID, OwnerUserID: "bob", Title: "hijacked"})
	if !errors.Is(err, ports.ErrChatNotFound) {
		t.Errorf("expected bob updating alice's chat to report ErrChatNotFound, got %v", err)
	}
}

func TestDeleteChat_Success(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	createTestUser(t, repo, "alice")
	c, err := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "alice", Title: "to delete"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if err := repo.DeleteChat(ctx, "alice", c.ID); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got, err := repo.ListChats(ctx, "alice")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("expected no chats after delete, got %+v", got)
	}
}

func TestDeleteChat_NotFound(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	createTestUser(t, repo, "alice")
	err := repo.DeleteChat(ctx, "alice", "missing")
	if !errors.Is(err, ports.ErrChatNotFound) {
		t.Errorf("expected ErrChatNotFound, got %v", err)
	}
}

// TestDeleteChat_WrongOwnerNotFound is DeleteChat's counterpart to
// TestUpdateChat_WrongOwnerNotFound.
func TestDeleteChat_WrongOwnerNotFound(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	createTestUser(t, repo, "alice")
	createTestUser(t, repo, "bob")
	c, err := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "alice", Title: "safe"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	err = repo.DeleteChat(ctx, "bob", c.ID)
	if !errors.Is(err, ports.ErrChatNotFound) {
		t.Errorf("expected bob deleting alice's chat to report ErrChatNotFound, got %v", err)
	}
	got, err := repo.ListChats(ctx, "alice")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 {
		t.Errorf("expected alice's chat to survive bob's failed delete, got %+v", got)
	}
}

// TestDeleteChat_CascadesFiles is the direct regression test for a real
// bug found while building this: SQLite only enforces a foreign key's "ON
// DELETE CASCADE" when a connection has run "PRAGMA foreign_keys = ON",
// which this package's connections never do -- without DeleteChat's own
// explicit file-deletion step, a chat's files silently survived its
// deletion under sqlite (confirmed) while the identical code would have
// cascaded correctly under Postgres, a real cross-dialect behavior gap.
func TestDeleteChat_CascadesFiles(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	createTestUser(t, repo, "alice")
	c, err := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "alice", Title: "with files"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := repo.SaveFile(ctx, "alice", c.ID, "notes.txt", "text/plain", []byte("hello")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := repo.SaveFile(ctx, "alice", c.ID, "more.txt", "text/plain", []byte("world")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// A file NOT attached to this chat must survive the chat's deletion.
	if _, err := repo.SaveFile(ctx, "alice", "", "unrelated.txt", "text/plain", []byte("x")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if err := repo.DeleteChat(ctx, "alice", c.ID); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	files, err := repo.ListFiles(ctx, "alice")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(files) != 1 || files[0].Filename != "unrelated.txt" {
		t.Errorf("expected only the unattached file to survive, got %+v", files)
	}
}

func bptr(v bool) *bool { return &v }

func TestChats_ThinkingAndSamplingRoundTripAndClear(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	createTestUser(t, repo, "alice")
	temp, topK, maxTok := 0.0, 0, 128
	c, err := repo.CreateChat(ctx, domain.PersistedChat{
		OwnerUserID: "alice", Title: "tuned", Thinking: bptr(false),
		Sampling: domain.ChatSampling{Temperature: &temp, TopK: &topK, MaxOutputTokens: &maxTok},
	})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "alice", Title: "plain"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := repo.ListChats(ctx, "alice")
	if err != nil || len(got) != 2 {
		t.Fatalf("list: %+v %v", got, err)
	}
	byID := map[string]domain.PersistedChat{got[0].ID: got[0], got[1].ID: got[1]}
	tuned := byID[c.ID]
	if tuned.Thinking == nil || *tuned.Thinking || tuned.Sampling.Temperature == nil || *tuned.Sampling.Temperature != 0 ||
		tuned.Sampling.TopK == nil || *tuned.Sampling.TopK != 0 || *tuned.Sampling.MaxOutputTokens != 128 || tuned.Sampling.TopP != nil {
		t.Errorf("explicit false/zero values must survive: %+v", tuned)
	}
	if p := byID[plain.ID]; p.Thinking != nil || !p.Sampling.IsZero() {
		t.Errorf("unset must stay NULL: %+v", p)
	}

	// UpdateChat is a full replace including thinking/sampling.
	topP := 0.5
	if err := repo.UpdateChat(ctx, domain.PersistedChat{ID: c.ID, OwnerUserID: "alice", Title: "tuned", Thinking: bptr(true), Sampling: domain.ChatSampling{TopP: &topP}}); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateChat(ctx, domain.PersistedChat{ID: plain.ID, OwnerUserID: "alice", Title: "plain"}); err != nil {
		t.Fatal(err)
	}
	one, err := repo.GetChat(ctx, "alice", c.ID)
	if err != nil || one.Thinking == nil || !*one.Thinking || one.Sampling.TopP == nil || *one.Sampling.TopP != 0.5 || one.Sampling.Temperature != nil {
		t.Errorf("update: %+v %v", one, err)
	}
	// ... and an update with nothing set clears both.
	if err := repo.UpdateChat(ctx, domain.PersistedChat{ID: c.ID, OwnerUserID: "alice", Title: "tuned"}); err != nil {
		t.Fatal(err)
	}
	if one, _ = repo.GetChat(ctx, "alice", c.ID); one.Thinking != nil || !one.Sampling.IsZero() {
		t.Errorf("cleared: %+v", one)
	}
}

// TestChats_ToolSettingsRoundTripAndClear mirrors
// TestChats_ThinkingAndSamplingRoundTripAndClear for
// domain.PersistedChat.ToolSettings: a nil map must round trip as nil (not
// an empty, non-nil map), a populated one must survive Create/Update/Get
// with both Enabled and NetworkEnabled preserved per key, and an update
// with nothing set must clear it back to nil, same as thinking/sampling.
func TestChats_ToolSettingsRoundTripAndClear(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	createTestUser(t, repo, "alice")

	settings := map[string]domain.ChatToolSetting{
		"srv1/run_shell":  {Enabled: false, NetworkEnabled: false},
		"srv1/run_python": {Enabled: true, NetworkEnabled: false},
	}
	c, err := repo.CreateChat(ctx, domain.PersistedChat{
		OwnerUserID: "alice", Title: "tooled", ToolSettings: settings,
	})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "alice", Title: "plain"})
	if err != nil {
		t.Fatal(err)
	}

	got, err := repo.GetChat(ctx, "alice", c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.ToolSettings, settings) {
		t.Errorf("expected ToolSettings to round trip, got %+v want %+v", got.ToolSettings, settings)
	}
	if p, err := repo.GetChat(ctx, "alice", plain.ID); err != nil || p.ToolSettings != nil {
		t.Errorf("expected unset ToolSettings to stay nil, got %+v err %v", p.ToolSettings, err)
	}

	// UpdateChat is a full replace including tool_settings.
	replacement := map[string]domain.ChatToolSetting{"srv2/fetch": {Enabled: true, NetworkEnabled: true}}
	if err := repo.UpdateChat(ctx, domain.PersistedChat{ID: c.ID, OwnerUserID: "alice", Title: "tooled", ToolSettings: replacement}); err != nil {
		t.Fatal(err)
	}
	if got, err = repo.GetChat(ctx, "alice", c.ID); err != nil || !reflect.DeepEqual(got.ToolSettings, replacement) {
		t.Errorf("update: %+v %v", got, err)
	}
	// ... and an update with nothing set clears it back to nil.
	if err := repo.UpdateChat(ctx, domain.PersistedChat{ID: c.ID, OwnerUserID: "alice", Title: "tooled"}); err != nil {
		t.Fatal(err)
	}
	if got, err = repo.GetChat(ctx, "alice", c.ID); err != nil || got.ToolSettings != nil {
		t.Errorf("cleared: %+v %v", got, err)
	}
}

// TestChats_WebSearchRoundTrip proves web_search persists like any other
// plain boolean field (unlike Thinking, never nullable at this layer --
// "absent means true" is the REST layer's own default, applied before a
// domain.PersistedChat is ever constructed; the repository just stores
// whatever value it's given, true or false, same as index_vocabulary).
func TestChats_WebSearchRoundTrip(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	createTestUser(t, repo, "alice")

	off, err := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "alice", Title: "off", WebSearch: false})
	if err != nil {
		t.Fatal(err)
	}
	on, err := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "alice", Title: "on", WebSearch: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := repo.GetChat(ctx, "alice", off.ID); err != nil || got.WebSearch {
		t.Errorf("expected WebSearch false to survive, got %+v %v", got, err)
	}
	if got, err := repo.GetChat(ctx, "alice", on.ID); err != nil || !got.WebSearch {
		t.Errorf("expected WebSearch true to survive, got %+v %v", got, err)
	}

	if err := repo.UpdateChat(ctx, domain.PersistedChat{ID: off.ID, OwnerUserID: "alice", Title: "off", WebSearch: true}); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.GetChat(ctx, "alice", off.ID); err != nil || !got.WebSearch {
		t.Errorf("expected UpdateChat to flip WebSearch true, got %+v %v", got, err)
	}
}

func TestGetChat(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	createTestUser(t, repo, "alice")
	createTestUser(t, repo, "bob")
	c, _ := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "alice", Title: "mine", AgentID: "ag", History: []domain.ChatMessage{{Role: "user", Content: "hi"}}})
	got, err := repo.GetChat(ctx, "alice", c.ID)
	if err != nil || got.Title != "mine" || got.AgentID != "ag" || len(got.History) != 1 || got.OwnerUserID != "alice" {
		t.Errorf("got %+v %v", got, err)
	}
	if _, err := repo.GetChat(ctx, "bob", c.ID); !errors.Is(err, ports.ErrChatNotFound) {
		t.Errorf("another user's chat: %v", err)
	}
	if _, err := repo.GetChat(ctx, "alice", "missing"); !errors.Is(err, ports.ErrChatNotFound) {
		t.Errorf("missing chat: %v", err)
	}
}

func TestSetChatHistory_ReplacesOnlyHistory(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	createTestUser(t, repo, "alice")
	createTestUser(t, repo, "bob")
	topP := 0.7
	c, _ := repo.CreateChat(ctx, domain.PersistedChat{
		OwnerUserID: "alice", Title: "keep", AgentID: "keep-agent", Thinking: bptr(true),
		Sampling: domain.ChatSampling{TopP: &topP}, History: []domain.ChatMessage{{Role: "user", Content: "old"}},
	})
	before, _ := repo.GetChat(ctx, "alice", c.ID)
	time.Sleep(1100 * time.Millisecond) // updated_at has second resolution
	if err := repo.SetChatHistory(ctx, "alice", c.ID, []domain.ChatMessage{{Role: "user", Content: "a"}, {Role: "assistant", Content: "b"}}); err != nil {
		t.Fatal(err)
	}
	got, _ := repo.GetChat(ctx, "alice", c.ID)
	if len(got.History) != 2 || got.History[1].Content != "b" {
		t.Errorf("history: %+v", got.History)
	}
	if got.Title != "keep" || got.AgentID != "keep-agent" || got.Thinking == nil || !*got.Thinking || got.Sampling.TopP == nil || *got.Sampling.TopP != 0.7 {
		t.Errorf("SetChatHistory must touch nothing but history: %+v", got)
	}
	if !got.UpdatedAt.After(before.UpdatedAt) {
		t.Errorf("updated_at must be bumped: %v -> %v", before.UpdatedAt, got.UpdatedAt)
	}
	if err := repo.SetChatHistory(ctx, "bob", c.ID, nil); !errors.Is(err, ports.ErrChatNotFound) {
		t.Errorf("wrong owner: %v", err)
	}
	if err := repo.SetChatHistory(ctx, "alice", "missing", nil); !errors.Is(err, ports.ErrChatNotFound) {
		t.Errorf("missing: %v", err)
	}
}

// assertStaleAppendExpectationsAreSkipped covers every kind of stale
// expectation (different last message, different length, empty) being
// skipped without error and without touching the stored history.
func assertStaleAppendExpectationsAreSkipped(t *testing.T, ctx context.Context, repo *sqlrepo.Repository, chatID string, hist []domain.ChatMessage, answer domain.ChatMessage, usage domain.ChatTokenUsage) {
	t.Helper()
	for name, expected := range map[string][]domain.ChatMessage{
		"different last content": {{Role: "user", Content: "q1"}, {Role: "assistant", Content: "a1"}, {Role: "user", Content: "other"}},
		"different last role":    {{Role: "user", Content: "q1"}, {Role: "assistant", Content: "a1"}, {Role: "assistant", Content: "q2"}},
		"shorter":                hist[:2],
		"longer":                 append(append([]domain.ChatMessage(nil), hist...), answer),
		"empty":                  nil,
	} {
		applied, err := repo.AppendChatMessageIfHistoryUnchanged(ctx, "alice", chatID, expected, answer, usage)
		if err != nil || applied {
			t.Errorf("%s: applied=%v err=%v, want skipped without error", name, applied, err)
		}
	}
	if got, _ := repo.GetChat(ctx, "alice", chatID); len(got.History) != 3 {
		t.Fatalf("skipped appends must not modify the history: %+v", got.History)
	}
}

// assertAppendUpdatesHistoryUsageAndIsIdempotent covers a matching
// expectation applying once (history/LastTokenUsage updated, ListChats and
// SetChatHistory consistent with it) and a second apply against the same
// now-stale expectation being skipped.
func assertAppendUpdatesHistoryUsageAndIsIdempotent(t *testing.T, ctx context.Context, repo *sqlrepo.Repository, chatID string, hist []domain.ChatMessage, answer domain.ChatMessage, usage domain.ChatTokenUsage) domain.PersistedChat {
	t.Helper()
	applied, err := repo.AppendChatMessageIfHistoryUnchanged(ctx, "alice", chatID, hist, answer, usage)
	if err != nil || !applied {
		t.Fatalf("applied=%v err=%v", applied, err)
	}
	got, _ := repo.GetChat(ctx, "alice", chatID)
	if len(got.History) != 4 || got.History[3].Role != "assistant" || got.History[3].Content != "a2" {
		t.Errorf("history: %+v", got.History)
	}
	if got.LastTokenUsage == nil || *got.LastTokenUsage != usage {
		t.Errorf("LastTokenUsage = %+v, want %+v", got.LastTokenUsage, usage)
	}
	// Listing the chat must surface the same LastTokenUsage as GetChat.
	if list, err := repo.ListChats(ctx, "alice"); err != nil || len(list) != 1 || list[0].LastTokenUsage == nil || *list[0].LastTokenUsage != usage {
		t.Errorf("ListChats LastTokenUsage = %+v, err=%v, want %+v", list, err, usage)
	}
	// SetChatHistory must leave LastTokenUsage untouched -- only
	// AppendChatMessageIfHistoryUnchanged writes it.
	if err := repo.SetChatHistory(ctx, "alice", chatID, got.History); err != nil {
		t.Fatal(err)
	}
	if after, _ := repo.GetChat(ctx, "alice", chatID); after.LastTokenUsage == nil || *after.LastTokenUsage != usage {
		t.Errorf("SetChatHistory must not clear LastTokenUsage, got %+v", after.LastTokenUsage)
	}
	// Applying the same expectation again is now stale (idempotent, no duplicate).
	if applied, _ := repo.AppendChatMessageIfHistoryUnchanged(ctx, "alice", chatID, hist, answer, usage); applied {
		t.Error("a second append against the old expectation must be skipped")
	}
	return got
}

// assertAppendRejectsWrongOwnerAndMissingChat covers both not-found paths:
// a different owner, and a chat id that doesn't exist at all.
func assertAppendRejectsWrongOwnerAndMissingChat(t *testing.T, ctx context.Context, repo *sqlrepo.Repository, chatID string, hist []domain.ChatMessage, answer domain.ChatMessage, usage domain.ChatTokenUsage) {
	t.Helper()
	if _, err := repo.AppendChatMessageIfHistoryUnchanged(ctx, "bob", chatID, hist, answer, usage); !errors.Is(err, ports.ErrChatNotFound) {
		t.Errorf("wrong owner: %v", err)
	}
	if _, err := repo.AppendChatMessageIfHistoryUnchanged(ctx, "alice", "missing", hist, answer, usage); !errors.Is(err, ports.ErrChatNotFound) {
		t.Errorf("missing: %v", err)
	}
}

// assertUpdateChatResetsLastTokenUsage covers UpdateChat always clearing
// LastTokenUsage -- a full replace of the editable fields never carries a
// fresh server-computed usage.
func assertUpdateChatResetsLastTokenUsage(t *testing.T, ctx context.Context, repo *sqlrepo.Repository, chatID string, history []domain.ChatMessage) {
	t.Helper()
	if err := repo.UpdateChat(ctx, domain.PersistedChat{ID: chatID, OwnerUserID: "alice", Title: "t2", History: history}); err != nil {
		t.Fatal(err)
	}
	if after, _ := repo.GetChat(ctx, "alice", chatID); after.LastTokenUsage != nil {
		t.Errorf("UpdateChat must reset LastTokenUsage to nil, got %+v", after.LastTokenUsage)
	}
}

func TestAppendChatMessageIfHistoryUnchanged(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	createTestUser(t, repo, "alice")
	createTestUser(t, repo, "bob")
	hist := []domain.ChatMessage{{Role: "user", Content: "q1"}, {Role: "assistant", Content: "a1"}, {Role: "user", Content: "q2"}}
	c, _ := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "alice", Title: "t", History: hist})
	if c.LastTokenUsage != nil {
		t.Fatalf("a newly created chat must have nil LastTokenUsage, got %+v", c.LastTokenUsage)
	}
	if got, _ := repo.GetChat(ctx, "alice", c.ID); got.LastTokenUsage != nil {
		t.Fatalf("a newly created chat must read back nil LastTokenUsage, got %+v", got.LastTokenUsage)
	}
	answer := domain.ChatMessage{Role: "assistant", Content: "a2"}
	usage := domain.ChatTokenUsage{GlobalPromptTokens: 1, UserPromptTokens: 2, AgentPromptTokens: 3, ToolPromptTokens: 4, ToolDefinitionTokens: 5, HistoryTokens: 6, MaxContextTokens: 7}

	assertStaleAppendExpectationsAreSkipped(t, ctx, repo, c.ID, hist, answer, usage)
	got := assertAppendUpdatesHistoryUsageAndIsIdempotent(t, ctx, repo, c.ID, hist, answer, usage)
	assertAppendRejectsWrongOwnerAndMissingChat(t, ctx, repo, c.ID, hist, answer, usage)
	assertUpdateChatResetsLastTokenUsage(t, ctx, repo, c.ID, got.History)
}

func TestChatModels_ThinkingFlagsPersist(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	if err := repo.CreateChatModel(ctx, domain.ChatModel{ID: "a", Name: "A", Model: "a-up", Enabled: true, ThinkingSupported: true, ThinkingDefault: true}); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateChatModel(ctx, domain.ChatModel{ID: "b", Name: "B", Model: "b-up", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	got, _ := repo.ListChatModels(ctx)
	if len(got) != 2 || !got[0].ThinkingSupported || !got[0].ThinkingDefault || got[1].ThinkingSupported || got[1].ThinkingDefault {
		t.Fatalf("create: %+v", got)
	}
	if err := repo.UpdateChatModel(ctx, domain.ChatModel{ID: "a", Name: "A", Model: "a-up", Enabled: true, ThinkingSupported: true}); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateChatModel(ctx, domain.ChatModel{ID: "b", Name: "B", Model: "b-up", Enabled: true, ThinkingSupported: true, ThinkingDefault: true}); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.ListChatModels(ctx)
	if !got[0].ThinkingSupported || got[0].ThinkingDefault || !got[1].ThinkingSupported || !got[1].ThinkingDefault {
		t.Errorf("update: %+v", got)
	}
}

// TestChatModel_ThinkingFlagsPersist is ChatModel's own version of the
// former TestChatEndpoint_ThinkingFlagsPersist -- EnableThinking is
// runtime-only (no column at all, see domain.ChatModel's own doc comment),
// so there's nothing for this layer to persist/not-persist: the struct
// literal below simply never reaches chatModelColumns.
func TestChatModel_ThinkingFlagsPersist(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	m := domain.ChatModel{ID: "think", Name: "Think", Model: "m", Enabled: true, ThinkingSupported: true, ThinkingDefault: true}
	if err := repo.CreateChatModel(ctx, m); err != nil {
		t.Fatal(err)
	}
	models, err := repo.ListChatModels(ctx)
	if err != nil || len(models) != 1 || !models[0].ThinkingSupported || !models[0].ThinkingDefault {
		t.Errorf("got %+v %v", models, err)
	}
	m.ThinkingDefault = false
	_ = repo.UpdateChatModel(ctx, m)
	if models, _ = repo.ListChatModels(ctx); !models[0].ThinkingSupported || models[0].ThinkingDefault {
		t.Errorf("update: %+v", models)
	}
}

func TestChats_NonFiniteSamplingIsRejectedNotStored(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	createTestUser(t, repo, "alice")
	nan := math.NaN()
	bad := domain.ChatSampling{Temperature: &nan}
	if _, err := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "alice", Title: "x", Sampling: bad}); err == nil {
		t.Error("CreateChat must reject an unencodable sampling value")
	}
	c, _ := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "alice", Title: "x"})
	if err := repo.UpdateChat(ctx, domain.PersistedChat{ID: c.ID, OwnerUserID: "alice", Title: "x", Sampling: bad}); err == nil {
		t.Error("UpdateChat must reject an unencodable sampling value")
	}
}

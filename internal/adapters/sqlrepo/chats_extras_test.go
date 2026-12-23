package sqlrepo_test

import (
	"context"
	"strings"
	"testing"

	"searchengine/internal/domain"
)

func extrasAnswer(content, marker string) domain.ChatMessage {
	return domain.ChatMessage{
		Role: domain.ChatRoleAssistant, Content: content,
		Thinking:    []domain.ReasoningBlock{{Round: 1, Text: "THINK-" + marker}},
		ToolResults: []domain.ToolResultRecord{{ToolName: "web_search", Arguments: `{"query":"x"}`, Output: "OUT-" + marker, Err: "", Round: 1}},
	}
}

// The stored history column carries the thinking blocks and tool results of
// an assistant message and a GetChat/ListChats round trip returns them.
func TestChats_ExtrasRoundTripAndAreInTheStoredJSON(t *testing.T) {
	repo, raw, _ := newRepoWithRawDB(t)
	ctx := context.Background()
	createTestUser(t, repo, "alice")
	want := extrasAnswer("answer", "ONE")

	c, err := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "alice", Title: "t", History: []domain.ChatMessage{
		{Role: domain.ChatRoleUser, Content: "q"}, want,
	}})
	if err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := raw.QueryRow(`SELECT history FROM chats WHERE id = ?`, c.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	for _, needle := range []string{`"thinking":[{"round":1,"text":"THINK-ONE"}]`, `"tool_results":[{"tool_name":"web_search"`, `OUT-ONE`} {
		if !strings.Contains(stored, needle) {
			t.Errorf("stored history lacks %s: %s", needle, stored)
		}
	}
	if strings.Contains(stored, `"role":"user","content":"q","thinking"`) {
		t.Errorf("a user message must not carry extras: %s", stored)
	}
	got, err := repo.GetChat(ctx, "alice", c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.History) != 2 || got.History[1].Thinking[0] != want.Thinking[0] || got.History[1].ToolResults[0] != want.ToolResults[0] {
		t.Errorf("round trip lost the extras: %+v", got.History)
	}
	list, _ := repo.ListChats(ctx, "alice")
	if len(list) != 1 || len(list[0].History[1].ToolResults) != 1 {
		t.Errorf("list lost the extras: %+v", list)
	}
	// An old row (role/content only) still loads.
	if _, err := raw.Exec(`UPDATE chats SET history = ? WHERE id = ?`, `[{"role":"user","content":"q"},{"role":"assistant","content":"a"}]`, c.ID); err != nil {
		t.Fatal(err)
	}
	old, err := repo.GetChat(ctx, "alice", c.ID)
	if err != nil || len(old.History) != 2 || old.History[1].HasExtras() {
		t.Errorf("old row: %+v %v", old.History, err)
	}
}

// Every write path bounds the extras: oversize text is cut with a visible
// marker, counts are capped, and a user message cannot carry any.
func TestChats_EveryWritePathBoundsExtras(t *testing.T) {
	repo, raw, _ := newRepoWithRawDB(t)
	ctx := context.Background()
	createTestUser(t, repo, "alice")
	huge := strings.Repeat("o", 50000)
	hostile := func() []domain.ChatMessage {
		m := extrasAnswer("a", "X")
		m.ToolResults = []domain.ToolResultRecord{{ToolName: "t", Output: huge}}
		for i := 0; i < 70; i++ {
			m.ToolResults = append(m.ToolResults, domain.ToolResultRecord{ToolName: "t", Output: "small"})
		}
		return []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "q", Thinking: []domain.ReasoningBlock{{Round: 1, Text: "USER-EXTRA"}}}, m}
	}
	check := func(label, id string) {
		t.Helper()
		var stored string
		if err := raw.QueryRow(`SELECT history FROM chats WHERE id = ?`, id).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(stored, "USER-EXTRA") || strings.Contains(stored, huge) {
			t.Errorf("%s: unbounded extras stored (%d bytes)", label, len(stored))
		}
		got, err := repo.GetChat(ctx, "alice", id)
		if err != nil {
			t.Fatal(err)
		}
		last := got.History[len(got.History)-1]
		if len(last.ToolResults) != domain.MaxToolResultsPerMessage || got.History[0].HasExtras() {
			t.Errorf("%s: %d tool results, user extras %v", label, len(last.ToolResults), got.History[0].HasExtras())
		}
	}

	c, err := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "alice", Title: "t", History: hostile()})
	if err != nil {
		t.Fatal(err)
	}
	check("create", c.ID)

	if err := repo.UpdateChat(ctx, domain.PersistedChat{ID: c.ID, OwnerUserID: "alice", Title: "t", History: hostile()}); err != nil {
		t.Fatal(err)
	}
	check("update", c.ID)

	if err := repo.SetChatHistory(ctx, "alice", c.ID, hostile()); err != nil {
		t.Fatal(err)
	}
	check("set history", c.ID)

	// Append: the CAS compares role+content only, and the appended message is bounded.
	if err := repo.SetChatHistory(ctx, "alice", c.ID, []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "q"}}); err != nil {
		t.Fatal(err)
	}
	appended := hostile()[1]
	ok, err := repo.AppendChatMessageIfHistoryUnchanged(ctx, "alice", c.ID, []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "q"}}, appended, domain.ChatTokenUsage{})
	if err != nil || !ok {
		t.Fatalf("append: %v %v", ok, err)
	}
	got, _ := repo.GetChat(ctx, "alice", c.ID)
	last := got.History[len(got.History)-1]
	if len(last.ToolResults) != domain.MaxToolResultsPerMessage || len(last.Thinking) != 1 {
		t.Errorf("append: %d tool results, %d thinking", len(last.ToolResults), len(last.Thinking))
	}
	if !strings.Contains(last.ToolResults[0].Output, "[truncated, 50000 bytes total]") && !strings.Contains(last.ToolResults[0].Output, "small") {
		t.Errorf("unexpected first kept result: %.60q", last.ToolResults[0].Output)
	}
}

// A message appended on top of an already-stored message with extras keeps
// that message's extras (the compare-and-set rewrites the whole history).
func TestAppendChatMessage_KeepsEarlierMessagesExtras(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	createTestUser(t, repo, "alice")
	first := extrasAnswer("first", "A")
	c, err := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "alice", Title: "t", History: []domain.ChatMessage{
		{Role: domain.ChatRoleUser, Content: "q1"}, first, {Role: domain.ChatRoleUser, Content: "q2"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	expected := []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "q1"}, {Role: domain.ChatRoleAssistant, Content: "first"}, {Role: domain.ChatRoleUser, Content: "q2"}}
	ok, err := repo.AppendChatMessageIfHistoryUnchanged(ctx, "alice", c.ID, expected, extrasAnswer("second", "B"), domain.ChatTokenUsage{})
	if err != nil || !ok {
		t.Fatalf("append: %v %v", ok, err)
	}
	got, _ := repo.GetChat(ctx, "alice", c.ID)
	if len(got.History) != 4 || got.History[1].Thinking[0].Text != "THINK-A" || got.History[3].Thinking[0].Text != "THINK-B" || got.History[3].ToolResults[0].Output != "OUT-B" {
		t.Errorf("history = %+v", got.History)
	}
}

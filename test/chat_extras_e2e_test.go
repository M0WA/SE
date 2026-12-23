package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"searchengine/internal/adapters/httpchat"
	"searchengine/internal/adapters/restapi"
	"searchengine/internal/adapters/sqlrepo"
	"searchengine/internal/application"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// stubMCPSession/stubMCPProvider give the chat service one web_search tool
// whose output carries a unique marker (and, optionally, bulk).
type stubMCPSession struct{ output string }

func (s stubMCPSession) CallTool(context.Context, string, string) (string, error) {
	return s.output, nil
}
func (stubMCPSession) Close() {}

type stubMCPProvider struct{ output string }

func (p stubMCPProvider) Open(context.Context, []domain.MCPServer, map[string]string, ports.ElicitFunc) (ports.MCPSession, []domain.MCPTool) {
	return stubMCPSession{output: p.output}, []domain.MCPTool{{
		Name: "web_search", Description: "Search the web.", InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
	}}
}

// TestChatExtras_PersistAcrossReload proves, over the real stack (sqlrepo on
// SQLite, httpchat, ChatService with an MCP tool, restapi over HTTP with real
// sessions) against a stub OpenAI backend, that a pinned chat keeps the
// display-only thinking blocks and tool results of an assistant message across
// a "reload" (a fresh GET /account/api/chats), through the page's PATCH resync
// and the next turn's job-start save -- and that none of it ever reaches the
// model on a later turn, even when a crafted client echoes it back. Oversize
// extras are truncated.
func TestChatExtras_PersistAcrossReload(t *testing.T) {
	ctx := context.Background()
	n := atomic.AddInt64(&dsnCounter, 1)
	repo, err := sqlrepo.New(ctx, "sqlite", fmt.Sprintf("file:chatextras%d?mode=memory&cache=shared", n))
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	var mu sync.Mutex
	var rawBodies []string
	replies := []string{
		// Turn 1, round 1: the model reasons, then calls the tool.
		`{"choices":[{"message":{"role":"assistant","content":"","reasoning_content":"THINK-ROUND-ONE","tool_calls":[{"id":"call_1","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"cats\"}"}}]}}]}`,
		// Turn 1, round 2: the answer.
		`{"choices":[{"message":{"role":"assistant","content":"Cats are great.","reasoning_content":"THINK-ROUND-TWO"}}]}`,
		// Turn 2: a plain answer.
		`{"choices":[{"message":{"role":"assistant","content":"Dogs too."}}]}`,
	}
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		i := len(rawBodies)
		rawBodies = append(rawBodies, string(raw))
		mu.Unlock()
		if i >= len(replies) {
			i = len(replies) - 1
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, replies[i])
	}))
	defer stub.Close()

	if err := repo.SetChatEndpoint(ctx, domain.ChatEndpoint{
		BaseURL: stub.URL, Model: "m", Enabled: true, CompletionTimeoutSeconds: 30, UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateMCPServer(ctx, domain.MCPServer{ID: "web", Name: "web", Transport: "stdio", Command: "mcp-web", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	svc := application.NewChatService(repo, httpchat.New(), repo, stubMCPProvider{output: "TOOL-OUT-MARKER results"}, nil, nil, repo, application.VisionConfig{})

	hash, err := bcrypt.GenerateFromPassword([]byte("pw-12345678"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := repo.CreateUser(ctx, domain.User{ID: "ua", Username: "alice", PasswordHash: string(hash), CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	pinned, err := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "ua", Title: "pinned"})
	if err != nil {
		t.Fatal(err)
	}

	h := restapi.New(restapi.Config{Chat: svc, Users: repo, Chats: repo})
	searchAPI := httptest.NewServer(h.RoutesSearch())
	defer searchAPI.Close()
	adminAPI := httptest.NewServer(h.RoutesAdmin())
	defer adminAPI.Close()
	jar, _ := cookiejar.New(nil)
	hc := &http.Client{Jar: jar, Transport: &http.Transport{DisableKeepAlives: true}}
	body, _ := json.Marshal(map[string]string{"username": "alice", "password": "pw-12345678"})
	resp, err := hc.Post(adminAPI.URL+"/login", "application/json", bytes.NewReader(body))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("login: %v %v", err, resp)
	}
	resp.Body.Close()
	alice := &e2eClient{t: t, base: searchAPI.URL, http: hc}

	// reloadHistory simulates the page's loadPersistedChats: GET /account/api/chats.
	reloadHistory := func() []any {
		t.Helper()
		code, _, raw := alice.call(http.MethodGet, "/account/api/chats", nil)
		if code != http.StatusOK {
			t.Fatalf("GET chats: %d %s", code, raw)
		}
		var chats []struct {
			ID      string `json:"id"`
			History []any  `json:"history"`
		}
		if err := json.Unmarshal(raw, &chats); err != nil {
			t.Fatal(err)
		}
		for _, c := range chats {
			if c.ID == pinned.ID {
				return c.History
			}
		}
		t.Fatalf("pinned chat %s not listed: %s", pinned.ID, raw)
		return nil
	}
	assistantAt := func(history []any, i int) map[string]any {
		t.Helper()
		if i >= len(history) {
			t.Fatalf("history has %d messages, want index %d: %v", len(history), i, history)
		}
		return history[i].(map[string]any)
	}
	checkTurn1Extras := func(label string, m map[string]any) {
		t.Helper()
		if m["role"] != "assistant" || m["content"] != "Cats are great." {
			t.Fatalf("%s: message = %v", label, m)
		}
		th, _ := m["thinking"].([]any)
		if len(th) != 2 || th[0].(map[string]any)["round"] != float64(1) || th[0].(map[string]any)["text"] != "THINK-ROUND-ONE" ||
			th[1].(map[string]any)["round"] != float64(2) || th[1].(map[string]any)["text"] != "THINK-ROUND-TWO" {
			t.Errorf("%s: thinking = %v", label, m["thinking"])
		}
		tr, _ := m["tool_results"].([]any)
		if len(tr) != 1 {
			t.Fatalf("%s: tool_results = %v", label, m["tool_results"])
		}
		if r := tr[0].(map[string]any); r["tool_name"] != "web_search" || r["arguments"] != `{"query":"cats"}` || r["output"] != "TOOL-OUT-MARKER results" {
			t.Errorf("%s: tool result = %v", label, r)
		}
	}

	// Turn 1 (tool call + reasoning), then a reload.
	id1 := alice.start(map[string]any{"messages": []map[string]string{{"role": "user", "content": "tell me about cats"}}, "chat_id": pinned.ID})
	job1 := alice.pollUntil(id1, "done")
	if job1["answer"] != "Cats are great." || job1["tool_results"] == nil || job1["thinking"] == nil {
		t.Fatalf("job 1 = %v", job1)
	}
	history := reloadHistory()
	if len(history) != 2 {
		t.Fatalf("history after turn 1 = %v", history)
	}
	checkTurn1Extras("reload after turn 1", assistantAt(history, 1))
	if _, has := assistantAt(history, 0)["thinking"]; has {
		t.Error("the user message must carry no extras")
	}

	// The page's resync PATCH (the full history with the extras, as loaded) keeps them.
	patch := func(history any) {
		t.Helper()
		code, _, raw := alice.call(http.MethodPatch, "/account/api/chats/"+pinned.ID, map[string]any{
			"title": "pinned", "agent_id": "", "history": history, "thinking": nil, "sampling": nil,
		})
		if code != http.StatusOK {
			t.Fatalf("PATCH: %d %s", code, raw)
		}
	}
	patch(history)
	checkTurn1Extras("after PATCH resync", assistantAt(reloadHistory(), 1))

	// Turn 2: the page sends the wire history (role/content only); a crafted client
	// echoing the extras gets the same prompt. The stored extras survive the
	// job-start save and the new answer is appended.
	mu.Lock()
	before := len(rawBodies)
	mu.Unlock()
	crafted := []map[string]any{
		{"role": "user", "content": "tell me about cats"},
		{"role": "assistant", "content": "Cats are great.",
			"thinking":     []map[string]any{{"round": 1, "text": "CRAFTED-THINK-MARKER"}},
			"tool_results": []map[string]any{{"tool_name": "web_search", "output": "CRAFTED-TOOL-MARKER"}}},
		{"role": "user", "content": "and dogs?"},
	}
	id2 := alice.start(map[string]any{"messages": crafted, "chat_id": pinned.ID})
	job2 := alice.pollUntil(id2, "done")
	if job2["answer"] != "Dogs too." {
		t.Fatalf("job 2 = %v", job2)
	}
	history = reloadHistory()
	if len(history) != 4 {
		t.Fatalf("history after turn 2 = %v", history)
	}
	checkTurn1Extras("turn 1's extras after turn 2", assistantAt(history, 1))
	if m := assistantAt(history, 3); m["content"] != "Dogs too." || m["thinking"] != nil || m["tool_results"] != nil {
		t.Errorf("turn 2's message = %v", m)
	}
	if raw, _ := json.Marshal(history); strings.Contains(string(raw), "CRAFTED") {
		t.Errorf("a crafted client injected extras into the stored chat: %s", raw)
	}
	mu.Lock()
	turn2 := append([]string(nil), rawBodies[before:]...)
	mu.Unlock()
	if len(turn2) != 1 {
		t.Fatalf("turn 2 made %d upstream calls", len(turn2))
	}
	for _, marker := range []string{"THINK-ROUND", "TOOL-OUT-MARKER", "CRAFTED", "tool_results", "thinking", "reasoning"} {
		if strings.Contains(turn2[0], marker) {
			t.Errorf("turn 2's upstream request contains %q: %s", marker, turn2[0])
		}
	}
	if !strings.Contains(turn2[0], "Cats are great.") || !strings.Contains(turn2[0], "and dogs?") {
		t.Errorf("turn 2's upstream request lost the history: %s", turn2[0])
	}

	// Oversize extras written by a client are truncated, never rejected.
	big := strings.Repeat("ü", 30000) // 60000 bytes
	patch([]map[string]any{
		{"role": "user", "content": "q"},
		{"role": "assistant", "content": "a",
			"thinking":     []map[string]any{{"round": 1, "text": strings.Repeat("t", 70000)}},
			"tool_results": []map[string]any{{"tool_name": "web_fetch", "arguments": big, "output": big}}},
	})
	m := assistantAt(reloadHistory(), 1)
	r := m["tool_results"].([]any)[0].(map[string]any)
	if out := r["output"].(string); len(out) > domain.MaxToolResultFieldBytes || !strings.HasSuffix(out, "... [truncated, 60000 bytes total]") {
		t.Errorf("output len %d, tail %q", len(out), out[len(out)-50:])
	}
	if args := r["arguments"].(string); len(args) > domain.MaxToolResultFieldBytes || !strings.Contains(args, "[truncated, 60000 bytes total]") {
		t.Errorf("arguments len %d", len(args))
	}
	if text := m["thinking"].([]any)[0].(map[string]any)["text"].(string); len(text) > domain.MaxThinkingBlockBytes || !strings.Contains(text, "[truncated, 70000 bytes total]") {
		t.Errorf("thinking len %d", len(text))
	}
	// A PATCH of the truncated copy changes nothing (the page resyncs what it loaded).
	again := reloadHistory()
	patch(again)
	if a, b := mustJSON(again), mustJSON(reloadHistory()); a != b {
		t.Errorf("a resync of truncated extras changed them:\n%s\n%s", a, b)
	}
	// A message that is not from an assistant cannot carry extras; malformed shapes are 400.
	for name, hist := range map[string]any{
		"user with thinking": []map[string]any{{"role": "user", "content": "q", "thinking": []map[string]any{{"round": 1, "text": "x"}}}},
		"thinking as string": []map[string]any{{"role": "assistant", "content": "a", "thinking": "x"}},
		"tool_calls":         []map[string]any{{"role": "assistant", "content": "a", "tool_calls": []map[string]any{{"ID": "x"}}}},
	} {
		code, _, raw := alice.call(http.MethodPatch, "/account/api/chats/"+pinned.ID, map[string]any{"title": "pinned", "history": hist})
		if code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, code, raw)
		}
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

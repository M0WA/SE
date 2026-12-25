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

func (p stubMCPProvider) Open(context.Context, []domain.MCPServer, map[string]string) (ports.MCPSession, []domain.MCPTool) {
	return stubMCPSession{output: p.output}, []domain.MCPTool{{
		Name: "web_search", Description: "Search the web.", InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
	}}
}

// chatExtrasEnv is the wired-up stack TestChatExtras_PersistAcrossReload drives:
// a real repo+chat service+restapi stack with a stub upstream whose raw request
// bodies are recorded for later inspection, a logged-in client and a pinned chat.
type chatExtrasEnv struct {
	t        *testing.T
	alice    *e2eClient
	pinnedID string
	mu       *sync.Mutex
	raw      *[]string
}

func (e chatExtrasEnv) bodiesSince(n int) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), (*e.raw)[n:]...)
}

func (e chatExtrasEnv) bodyCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(*e.raw)
}

// setupChatExtrasEnv builds the real stack (sqlrepo on SQLite, httpchat,
// ChatService with an MCP tool, restapi over HTTP with real sessions) against
// a stub OpenAI backend that replies from a fixed script, and logs in as the
// owner of a pinned chat. Extracted so the test function itself only reads as
// the scripted turns/checks that follow setup.
func setupChatExtrasEnv(t *testing.T) chatExtrasEnv {
	t.Helper()
	ctx := context.Background()
	n := atomic.AddInt64(&dsnCounter, 1)
	repo, err := sqlrepo.New(ctx, "sqlite", fmt.Sprintf("file:chatextras%d?mode=memory&cache=shared", n))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { repo.Close() })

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
	t.Cleanup(stub.Close)

	if err := repo.CreateChatModel(ctx, domain.ChatModel{
		ID: "default", Name: "Default", BaseURL: stub.URL, Model: "m", Enabled: true, IsDefault: true, CompletionTimeoutSeconds: 30,
	}); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateMCPServer(ctx, domain.MCPServer{ID: "web", Name: "web", Transport: "stdio", Command: "mcp-web", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	svc := application.NewChatService(httpchat.New(), repo, stubMCPProvider{output: "TOOL-OUT-MARKER results"}, nil, nil, repo, application.VisionConfig{})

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
	t.Cleanup(searchAPI.Close)
	adminAPI := httptest.NewServer(h.RoutesAdmin())
	t.Cleanup(adminAPI.Close)
	jar, _ := cookiejar.New(nil)
	hc := &http.Client{Jar: jar, Transport: &http.Transport{DisableKeepAlives: true}}
	body, _ := json.Marshal(map[string]string{"username": "alice", "password": "pw-12345678"})
	resp, err := hc.Post(adminAPI.URL+"/login", "application/json", bytes.NewReader(body))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("login: %v %v", err, resp)
	}
	resp.Body.Close()

	return chatExtrasEnv{
		t: t, alice: &e2eClient{t: t, base: searchAPI.URL, http: hc}, pinnedID: pinned.ID, mu: &mu, raw: &rawBodies,
	}
}

// reloadChatExtrasHistory simulates the page's loadPersistedChats: GET
// /account/api/chats, returning the pinned chat's own history.
func reloadChatExtrasHistory(e chatExtrasEnv) []any {
	e.t.Helper()
	code, _, raw := e.alice.call(http.MethodGet, "/account/api/chats", nil)
	if code != http.StatusOK {
		e.t.Fatalf("GET chats: %d %s", code, raw)
	}
	var chats []struct {
		ID      string `json:"id"`
		History []any  `json:"history"`
	}
	if err := json.Unmarshal(raw, &chats); err != nil {
		e.t.Fatal(err)
	}
	for _, c := range chats {
		if c.ID == e.pinnedID {
			return c.History
		}
	}
	e.t.Fatalf("pinned chat %s not listed: %s", e.pinnedID, raw)
	return nil
}

func assistantAt(t *testing.T, history []any, i int) map[string]any {
	t.Helper()
	if i >= len(history) {
		t.Fatalf("history has %d messages, want index %d: %v", len(history), i, history)
	}
	return history[i].(map[string]any)
}

// checkTurn1Extras asserts the assistant message produced by turn 1 (its
// answer, its two thinking rounds and its one tool result) however it was
// just fetched -- a fresh reload, after a resync PATCH, or after turn 2.
func checkTurn1Extras(t *testing.T, label string, m map[string]any) {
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

// patchChatExtras simulates the page's resync PATCH: the full history as
// loaded, with whatever extras it carries.
func patchChatExtras(e chatExtrasEnv, history any) {
	e.t.Helper()
	code, _, raw := e.alice.call(http.MethodPatch, "/account/api/chats/"+e.pinnedID, map[string]any{
		"title": "pinned", "agent_id": "", "history": history, "thinking": nil, "sampling": nil,
	})
	if code != http.StatusOK {
		e.t.Fatalf("PATCH: %d %s", code, raw)
	}
}

// runChatExtrasTurn1 drives the tool-call + reasoning turn, confirms the job
// result carries the extras, then reloads and checks the stored history.
func runChatExtrasTurn1(e chatExtrasEnv) []any {
	e.t.Helper()
	id1 := e.alice.start(map[string]any{"messages": []map[string]string{{"role": "user", "content": "tell me about cats"}}, "chat_id": e.pinnedID})
	job1 := e.alice.pollUntil(id1, "done")
	if job1["answer"] != "Cats are great." || job1["tool_results"] == nil || job1["thinking"] == nil {
		e.t.Fatalf("job 1 = %v", job1)
	}
	history := reloadChatExtrasHistory(e)
	if len(history) != 2 {
		e.t.Fatalf("history after turn 1 = %v", history)
	}
	checkTurn1Extras(e.t, "reload after turn 1", assistantAt(e.t, history, 1))
	if _, has := assistantAt(e.t, history, 0)["thinking"]; has {
		e.t.Error("the user message must carry no extras")
	}
	return history
}

// runChatExtrasTurn2 sends the wire-shaped history for turn 2, with a crafted
// client echoing turn 1's extras back inside the assistant message, and
// confirms: the stored history keeps the real turn-1 extras, the new answer
// carries none, nothing crafted ever reaches storage, and the single upstream
// request for this turn carries none of the extras either.
func runChatExtrasTurn2(e chatExtrasEnv) {
	e.t.Helper()
	before := e.bodyCount()
	crafted := []map[string]any{
		{"role": "user", "content": "tell me about cats"},
		{"role": "assistant", "content": "Cats are great.",
			"thinking":     []map[string]any{{"round": 1, "text": "CRAFTED-THINK-MARKER"}},
			"tool_results": []map[string]any{{"tool_name": "web_search", "output": "CRAFTED-TOOL-MARKER"}}},
		{"role": "user", "content": "and dogs?"},
	}
	id2 := e.alice.start(map[string]any{"messages": crafted, "chat_id": e.pinnedID})
	job2 := e.alice.pollUntil(id2, "done")
	if job2["answer"] != "Dogs too." {
		e.t.Fatalf("job 2 = %v", job2)
	}
	history := reloadChatExtrasHistory(e)
	if len(history) != 4 {
		e.t.Fatalf("history after turn 2 = %v", history)
	}
	checkTurn1Extras(e.t, "turn 1's extras after turn 2", assistantAt(e.t, history, 1))
	if m := assistantAt(e.t, history, 3); m["content"] != "Dogs too." || m["thinking"] != nil || m["tool_results"] != nil {
		e.t.Errorf("turn 2's message = %v", m)
	}
	if raw, _ := json.Marshal(history); strings.Contains(string(raw), "CRAFTED") {
		e.t.Errorf("a crafted client injected extras into the stored chat: %s", raw)
	}
	turn2 := e.bodiesSince(before)
	if len(turn2) != 1 {
		e.t.Fatalf("turn 2 made %d upstream calls", len(turn2))
	}
	for _, marker := range []string{"THINK-ROUND", "TOOL-OUT-MARKER", "CRAFTED", "tool_results", "thinking", "reasoning"} {
		if strings.Contains(turn2[0], marker) {
			e.t.Errorf("turn 2's upstream request contains %q: %s", marker, turn2[0])
		}
	}
	if !strings.Contains(turn2[0], "Cats are great.") || !strings.Contains(turn2[0], "and dogs?") {
		e.t.Errorf("turn 2's upstream request lost the history: %s", turn2[0])
	}
}

// checkChatExtrasOversizeTruncation PATCHes oversize thinking/tool-result
// extras and confirms they are truncated rather than rejected, and that a
// resync of the truncated copy is a no-op.
func checkChatExtrasOversizeTruncation(e chatExtrasEnv) {
	e.t.Helper()
	big := strings.Repeat("ü", 30000) // 60000 bytes
	patchChatExtras(e, []map[string]any{
		{"role": "user", "content": "q"},
		{"role": "assistant", "content": "a",
			"thinking":     []map[string]any{{"round": 1, "text": strings.Repeat("t", 70000)}},
			"tool_results": []map[string]any{{"tool_name": "web_fetch", "arguments": big, "output": big}}},
	})
	m := assistantAt(e.t, reloadChatExtrasHistory(e), 1)
	r := m["tool_results"].([]any)[0].(map[string]any)
	if out := r["output"].(string); len(out) > domain.MaxToolResultFieldBytes || !strings.HasSuffix(out, "... [truncated, 60000 bytes total]") {
		e.t.Errorf("output len %d, tail %q", len(out), out[len(out)-50:])
	}
	if args := r["arguments"].(string); len(args) > domain.MaxToolResultFieldBytes || !strings.Contains(args, "[truncated, 60000 bytes total]") {
		e.t.Errorf("arguments len %d", len(args))
	}
	if text := m["thinking"].([]any)[0].(map[string]any)["text"].(string); len(text) > domain.MaxThinkingBlockBytes || !strings.Contains(text, "[truncated, 70000 bytes total]") {
		e.t.Errorf("thinking len %d", len(text))
	}
	// A PATCH of the truncated copy changes nothing (the page resyncs what it loaded).
	again := reloadChatExtrasHistory(e)
	patchChatExtras(e, again)
	if a, b := mustJSON(again), mustJSON(reloadChatExtrasHistory(e)); a != b {
		e.t.Errorf("a resync of truncated extras changed them:\n%s\n%s", a, b)
	}
}

// checkChatExtrasMalformedRejected confirms a message that is not from an
// assistant cannot carry extras, and malformed extras shapes are 400s.
func checkChatExtrasMalformedRejected(e chatExtrasEnv) {
	e.t.Helper()
	for name, hist := range map[string]any{
		"user with thinking": []map[string]any{{"role": "user", "content": "q", "thinking": []map[string]any{{"round": 1, "text": "x"}}}},
		"thinking as string": []map[string]any{{"role": "assistant", "content": "a", "thinking": "x"}},
		"tool_calls":         []map[string]any{{"role": "assistant", "content": "a", "tool_calls": []map[string]any{{"ID": "x"}}}},
	} {
		code, _, raw := e.alice.call(http.MethodPatch, "/account/api/chats/"+e.pinnedID, map[string]any{"title": "pinned", "history": hist})
		if code != http.StatusBadRequest {
			e.t.Errorf("%s: %d %s", name, code, raw)
		}
	}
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
	env := setupChatExtrasEnv(t)

	// Turn 1 (tool call + reasoning), then a reload.
	history := runChatExtrasTurn1(env)

	// The page's resync PATCH (the full history with the extras, as loaded) keeps them.
	patchChatExtras(env, history)
	checkTurn1Extras(t, "after PATCH resync", assistantAt(t, reloadChatExtrasHistory(env), 1))

	// Turn 2: the page sends the wire history (role/content only); a crafted client
	// echoing the extras gets the same prompt. The stored extras survive the
	// job-start save and the new answer is appended.
	runChatExtrasTurn2(env)

	// Oversize extras written by a client are truncated, never rejected.
	checkChatExtrasOversizeTruncation(env)

	// A message that is not from an assistant cannot carry extras; malformed shapes are 400.
	checkChatExtrasMalformedRejected(env)
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

package restapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"searchengine/internal/adapters/restapi"
	"searchengine/internal/application"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// --- pinned chat CRUD: thinking / tool_results as display-only extras -----------------------

func patchChat(t *testing.T, f *accountChatFixture, id string, body any) *httptest.ResponseRecorder {
	t.Helper()
	data, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPatch, "/account/api/chats/"+id, bytes.NewReader(data))
	req.AddCookie(f.cookie)
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	return rec
}

type accountChatFixture struct {
	h      http.Handler
	cookie *http.Cookie
	store  *fakeChatStore
}

func newAccountChatFixture(t *testing.T) *accountChatFixture {
	t.Helper()
	userStore := &fakeUserStore{users: []domain.User{{ID: "u1", Username: "alice", PasswordHash: testUserPasswordHash}}}
	store := &fakeChatStore{}
	h, cookie := chatsAuthedHandler(t, userStore, store, userStore.users[0])
	return &accountChatFixture{h: h.RoutesSearch(), cookie: cookie, store: store}
}

func (f *accountChatFixture) create(t *testing.T, body any) (int, pinnedChatResp) {
	t.Helper()
	data, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/account/api/chats", bytes.NewReader(data))
	req.AddCookie(f.cookie)
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	var resp pinnedChatResp
	if rec.Code == http.StatusCreated {
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	}
	return rec.Code, resp
}

func (f *accountChatFixture) list(t *testing.T) []pinnedChatResp {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/account/api/chats", nil)
	req.AddCookie(f.cookie)
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	var out []pinnedChatResp
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("list: %v: %s", err, rec.Body.String())
	}
	return out
}

func pageShapedHistory() []map[string]any {
	return []map[string]any{
		{"role": "user", "content": "q"},
		{
			"role": "assistant", "content": "answer",
			"thinking":     []map[string]any{{"round": 1, "text": "THINK"}, {"round": 3, "text": "THINK-2"}},
			"tool_results": []map[string]any{{"tool_name": "web_search", "arguments": `{"query":"x"}`, "output": "OUT", "err": ""}},
		},
	}
}

// assertExtrasRoundTrip checks that a round-tripped history still carries the
// expected thinking/tool-result extras on its one assistant message. Extracted
// so it can be reused both as a standalone helper and from the resync checks.
func assertExtrasRoundTrip(t *testing.T, label string, h []domain.ChatMessage) {
	t.Helper()
	if len(h) != 2 || h[0].HasExtras() {
		t.Fatalf("%s: history = %+v", label, h)
	}
	a := h[1]
	if len(a.Thinking) != 2 || a.Thinking[1] != (domain.ReasoningBlock{Round: 3, Text: "THINK-2"}) {
		t.Errorf("%s: thinking = %+v", label, a.Thinking)
	}
	if len(a.ToolResults) != 1 || a.ToolResults[0] != (domain.ToolResultRecord{ToolName: "web_search", Arguments: `{"query":"x"}`, Output: "OUT", Round: 1}) {
		t.Errorf("%s: tool results = %+v", label, a.ToolResults)
	}
}

// patchWithResyncShapeAndAssert sends the page's resync PATCH (same shape sent
// back) and checks the response and stored history both still carry the
// extras, plus the exact wire JSON field names. Extracted from
// TestAccountChats_ExtrasRoundTripThroughCreateListAndPatch to separate the
// resync step from the old-style-PATCH step that follows it.
func patchWithResyncShapeAndAssert(t *testing.T, f *accountChatFixture, id string) {
	t.Helper()
	rec := patchChat(t, f, id, map[string]any{"title": "renamed", "agent_id": "", "history": pageShapedHistory()})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body.String())
	}
	var patched pinnedChatResp
	_ = json.Unmarshal(rec.Body.Bytes(), &patched)
	assertExtrasRoundTrip(t, "patch response", patched.History)
	assertExtrasRoundTrip(t, "stored after patch", f.list(t)[0].History)

	// The wire JSON names: thinking/round/text and tool_results/tool_name/arguments/output.
	for _, needle := range []string{`"thinking":[{"round":1,"text":"THINK"}`, `"tool_results":[{"tool_name":"web_search","arguments":"{\"query\":\"x\"}","output":"OUT","round":1}]`} {
		if !strings.Contains(rec.Body.String(), needle) {
			t.Errorf("response lacks %s: %s", needle, rec.Body.String())
		}
	}
}

func TestAccountChats_ExtrasRoundTripThroughCreateListAndPatch(t *testing.T) {
	f := newAccountChatFixture(t)
	code, created := f.create(t, map[string]any{"title": "c", "history": pageShapedHistory()})
	if code != http.StatusCreated {
		t.Fatalf("create: %d", code)
	}
	assertExtrasRoundTrip(t, "create response", created.History)
	listed := f.list(t)
	assertExtrasRoundTrip(t, "list", listed[0].History)

	patchWithResyncShapeAndAssert(t, f, created.ID)

	// A PATCH without the extras (an old page) is a full replace: they are gone.
	rec := patchChat(t, f, created.ID, map[string]any{"title": "renamed", "history": []map[string]string{{"role": "user", "content": "q"}, {"role": "assistant", "content": "answer"}}})
	if rec.Code != http.StatusOK || f.list(t)[0].History[1].HasExtras() {
		t.Errorf("old-style PATCH: %d %+v", rec.Code, f.list(t)[0].History)
	}
}

// oversizeExtrasHistory builds a two-message history with a tool_results
// array (60 entries, each with a 40000-byte output) big enough to exceed both
// the per-message count and byte budgets, plus a thinking array (25 entries)
// big enough to exceed the thinking cap. Extracted from
// TestAccountChats_OversizeExtrasAreTruncatedNotRejected to separate building
// the oversize fixture from asserting on the truncated result.
func oversizeExtrasHistory() []map[string]any {
	big := strings.Repeat("ö", 20000) // 40000 bytes
	var tools []map[string]any
	for i := 0; i < 60; i++ {
		tools = append(tools, map[string]any{"tool_name": "t", "output": big, "arguments": "a" + strings.Repeat("x", i)})
	}
	var thinking []map[string]any
	for i := 1; i <= 25; i++ {
		thinking = append(thinking, map[string]any{"round": i, "text": "t"})
	}
	return []map[string]any{
		{"role": "assistant", "content": "answer", "tool_results": tools},
		{"role": "assistant", "content": "thought a lot", "thinking": thinking},
	}
}

// assertToolResultsBoundedByCountAndBytes checks that the tool_results cap (at
// most 50 entries) and the per-message byte budget (256 KiB, so 50 x 16 KiB
// outputs can't all survive) were both applied, and that every surviving
// output was truncated with the expected marker. Extracted from
// TestAccountChats_OversizeExtrasAreTruncatedNotRejected alongside
// oversizeExtrasHistory for the same reason.
func assertToolResultsBoundedByCountAndBytes(t *testing.T, results []domain.ToolResultRecord) {
	t.Helper()
	if len(results) == 0 || len(results) > 50 {
		t.Fatalf("tool result cap: %d", len(results))
	}
	// 50 x 16 KiB output exceeds the 256 KiB per-message budget: the oldest results were dropped.
	if len(results) >= 50 {
		t.Errorf("byte budget not applied: %d results kept", len(results))
	}
	for _, r := range results {
		if len(r.Output) > domain.MaxToolResultFieldBytes || !strings.Contains(r.Output, "... [truncated, 40000 bytes total]") {
			t.Fatalf("output len %d: %.80q", len(r.Output), r.Output[len(r.Output)-60:])
		}
	}
}

func TestAccountChats_OversizeExtrasAreTruncatedNotRejected(t *testing.T) {
	f := newAccountChatFixture(t)
	code, created := f.create(t, map[string]any{"title": "c", "history": oversizeExtrasHistory()})
	if code != http.StatusCreated {
		t.Fatalf("create: %d", code)
	}
	a := created.History[0]
	if a.Content != "answer" {
		t.Errorf("the answer must never be touched: %q", a.Content)
	}
	if th := created.History[1].Thinking; len(th) != 20 || th[0].Round != 6 {
		t.Errorf("thinking cap: %+v", th)
	}
	assertToolResultsBoundedByCountAndBytes(t, a.ToolResults)
	// The stored copy equals the response (the store was handed the bounded history).
	stored := f.list(t)[0].History[0]
	if len(stored.ToolResults) != len(a.ToolResults) {
		t.Errorf("stored %d vs response %d", len(stored.ToolResults), len(a.ToolResults))
	}
	// Saving the already-truncated chat again changes nothing (idempotent resync).
	hist, _ := json.Marshal(created.History)
	var again []map[string]any
	_ = json.Unmarshal(hist, &again)
	rec := patchChat(t, f, created.ID, map[string]any{"title": "c", "history": again})
	var patched pinnedChatResp
	_ = json.Unmarshal(rec.Body.Bytes(), &patched)
	if rec.Code != http.StatusOK || !equalHistory(patched.History, created.History) {
		t.Errorf("resync of truncated extras changed them: %d", rec.Code)
	}
}

func equalHistory(a, b []domain.ChatMessage) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

func TestAccountChats_MalformedOrMisplacedExtrasAreRejected(t *testing.T) {
	cases := []struct {
		name    string
		message map[string]any
		want    string
	}{
		{"thinking on a user message", map[string]any{"role": "user", "content": "q", "thinking": []map[string]any{{"round": 1, "text": "x"}}}, "only valid on assistant"},
		{"tool_results on a user message", map[string]any{"role": "user", "content": "q", "tool_results": []map[string]any{{"tool_name": "t"}}}, "only valid on assistant"},
		{"thinking round zero", map[string]any{"role": "assistant", "content": "a", "thinking": []map[string]any{{"round": 0, "text": "x"}}}, "positive integer"},
		{"tool result without a name", map[string]any{"role": "assistant", "content": "a", "tool_results": []map[string]any{{"output": "x"}}}, "tool_name"},
		{"thinking not an array", map[string]any{"role": "assistant", "content": "a", "thinking": "text"}, "invalid JSON"},
		{"thinking round not an int", map[string]any{"role": "assistant", "content": "a", "thinking": []map[string]any{{"round": "1", "text": "x"}}}, "invalid JSON"},
		{"thinking text not a string", map[string]any{"role": "assistant", "content": "a", "thinking": []map[string]any{{"round": 1, "text": 5}}}, "invalid JSON"},
		{"tool_results not an array", map[string]any{"role": "assistant", "content": "a", "tool_results": map[string]any{"tool_name": "t"}}, "invalid JSON"},
		{"tool output not a string", map[string]any{"role": "assistant", "content": "a", "tool_results": []map[string]any{{"tool_name": "t", "output": 3}}}, "invalid JSON"},
		{"tool_calls", map[string]any{"role": "assistant", "content": "a", "tool_calls": []map[string]any{{"ID": "x"}}}, "not client-settable"},
		{"tool_call_id", map[string]any{"role": "assistant", "content": "a", "tool_call_id": "x"}, "not client-settable"},
		{"system role", map[string]any{"role": "system", "content": "a"}, "invalid role"},
		{"tool role", map[string]any{"role": "tool", "content": "a"}, "invalid role"},
		{"empty role", map[string]any{"content": "a"}, "invalid role"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newAccountChatFixture(t)
			body := map[string]any{"title": "c", "history": []map[string]any{tc.message}}
			data, _ := json.Marshal(body)
			req := httptest.NewRequest(http.MethodPost, "/account/api/chats", bytes.NewReader(data))
			req.AddCookie(f.cookie)
			rec := httptest.NewRecorder()
			f.h.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), tc.want) {
				t.Errorf("POST: %d %s", rec.Code, rec.Body.String())
			}
			_, created := f.create(t, map[string]any{"title": "c"})
			rec = patchChat(t, f, created.ID, body)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), tc.want) {
				t.Errorf("PATCH: %d %s", rec.Code, rec.Body.String())
			}
			if h := f.list(t)[0].History; len(h) != 0 {
				t.Errorf("a rejected PATCH changed the stored history: %+v", h)
			}
		})
	}
}

func TestAccountChats_BodyOverLimitIs413(t *testing.T) {
	f := newAccountChatFixture(t)
	_, created := f.create(t, map[string]any{"title": "c"})
	huge := strings.Repeat("x", 17<<20)
	body := `{"title":"c","history":[{"role":"user","content":"` + huge + `"}]}`
	for _, tc := range []struct{ method, path string }{{http.MethodPost, "/account/api/chats"}, {http.MethodPatch, "/account/api/chats/" + created.ID}} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(body))
		req.AddCookie(f.cookie)
		rec := httptest.NewRecorder()
		f.h.ServeHTTP(rec, req)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("%s: %d %.80s", tc.method, rec.Code, rec.Body.String())
		}
	}
	if h := f.list(t)[0].History; len(h) != 0 {
		t.Error("an oversize PATCH must change nothing")
	}
}

// --- POST /chat: extras are display-only, never part of the model's prompt ------------------

// promptRecorder is a ports.ChatCompleter recording every request's messages
// as JSON, answering from replies in order (the last one repeats).
type promptRecorder struct {
	mu      sync.Mutex
	replies []domain.ChatMessage
	prompts []string
	n       int
}

func (p *promptRecorder) Complete(_ context.Context, _ domain.ChatEndpoint, messages []domain.ChatMessage, _ []domain.ToolDef) (domain.ChatMessage, error) {
	raw, _ := json.Marshal(messages)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.prompts = append(p.prompts, string(raw))
	i := p.n
	p.n++
	if i >= len(p.replies) {
		i = len(p.replies) - 1
	}
	return p.replies[i], nil
}

func (p *promptRecorder) all() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.prompts, "\n")
}

func extrasChatFixture(t *testing.T, comp ports.ChatCompleter, servers *fakeMCPServerStore, provider *fakeMCPToolProvider) *jobsFixture {
	t.Helper()
	var mcpServers ports.MCPServerStore
	var tools ports.MCPToolProvider
	if servers != nil {
		mcpServers, tools = servers, provider
	}
	svc := application.NewChatService(&fakeChatEndpointStore{endpoint: domain.ChatEndpoint{Enabled: true, Model: "m"}}, comp, mcpServers, tools, nil, nil, nil, application.VisionConfig{})
	return newJobsFixtureWithService(t, svc)
}

func TestHandleChat_ExtrasInTheRequestNeverChangeThePrompt(t *testing.T) {
	rec := &promptRecorder{replies: []domain.ChatMessage{{Role: domain.ChatRoleAssistant, Content: "ok"}}}
	f := extrasChatFixture(t, rec, nil, nil)
	plain := []map[string]any{{"role": "user", "content": "q1"}, {"role": "assistant", "content": "a1"}, {"role": "user", "content": "q2"}}
	withExtras := []map[string]any{
		{"role": "user", "content": "q1"},
		{"role": "assistant", "content": "a1",
			"thinking":     []map[string]any{{"round": 1, "text": "UNIQUE-THINK-MARKER"}},
			"tool_results": []map[string]any{{"tool_name": "web_fetch", "arguments": "UNIQUE-ARGS-MARKER", "output": "UNIQUE-OUT-MARKER", "err": "UNIQUE-ERR-MARKER"}}},
		{"role": "user", "content": "q2"},
	}
	var usage [2]any
	var prompts [2]string
	for i, msgs := range [][]map[string]any{plain, withExtras} {
		id := f.start(t, f.alice, map[string]any{"messages": msgs})
		job := f.waitStatus(t, f.alice, id, "done")
		usage[i] = job["token_usage"]
		rec.mu.Lock()
		prompts[i] = rec.prompts[len(rec.prompts)-1]
		rec.mu.Unlock()
	}
	if strings.Contains(rec.all(), "UNIQUE-") || strings.Contains(rec.all(), "tool_results") || strings.Contains(rec.all(), "thinking") {
		t.Errorf("extras reached the model: %s", rec.all())
	}
	if prompts[0] != prompts[1] {
		t.Errorf("prompt differs with echoed extras:\n%s\n%s", prompts[0], prompts[1])
	}
	if !equalAny(usage[0], usage[1]) {
		t.Errorf("token usage differs: %v vs %v", usage[0], usage[1])
	}
}

func equalAny(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

func TestHandleChat_RejectsMalformedExtras(t *testing.T) {
	f := extrasChatFixture(t, &promptRecorder{replies: []domain.ChatMessage{{Role: domain.ChatRoleAssistant, Content: "ok"}}}, nil, nil)
	for name, m := range map[string]map[string]any{
		"round zero":   {"role": "assistant", "content": "a", "thinking": []map[string]any{{"round": 0, "text": "x"}}},
		"nameless":     {"role": "assistant", "content": "a", "tool_results": []map[string]any{{"output": "x"}}},
		"wrong shape":  {"role": "assistant", "content": "a", "thinking": "x"},
		"user message": {"role": "user", "content": "a", "tool_results": []map[string]any{{"tool_name": "t"}}},
	} {
		rec := f.do(t, f.alice, http.MethodPost, "/chat", map[string]any{"messages": []map[string]any{m, {"role": "user", "content": "q"}}})
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
}

// --- pinned chat persistence by the server-side job -----------------------------------------

func toolTurnFixture(t *testing.T, output, reasoning string) (*jobsFixture, *promptRecorder) {
	t.Helper()
	servers := &fakeMCPServerStore{servers: []domain.MCPServer{{ID: "s1", Name: "web", Transport: "stdio", Command: "mcp-web", Enabled: true}}}
	provider := &fakeMCPToolProvider{
		tools:   []domain.MCPTool{mcpTool("web_search", "Search the web.")},
		session: &fakeMCPSession{outputs: map[string]string{"web_search": output}},
	}
	call := toolCallMessage("call_1", "web_search", argsJSON("query", "cats"))
	call.Reasoning = reasoning
	final := domain.ChatMessage{Role: domain.ChatRoleAssistant, Content: "Cats are great."}
	rec := &promptRecorder{replies: []domain.ChatMessage{call, final}}
	return extrasChatFixture(t, rec, servers, provider), rec
}

// assertFirstTurnPersistedExtras checks that the first turn's assistant message
// was stored with its thinking/tool-result extras intact, bounded to
// domain.MaxToolResultFieldBytes, while the job's own live result keeps the
// full unbounded output. Extracted from
// TestRunChatJob_PersistsToolResultsAndThinkingWithTheAssistantMessage to
// separate the first turn's checks from the second turn's.
func assertFirstTurnPersistedExtras(t *testing.T, f *jobsFixture, job map[string]any) domain.ChatMessage {
	t.Helper()
	h := f.chats.history("u1", "chat-a")
	if len(h) != 4 {
		t.Fatalf("history = %+v", h)
	}
	last := h[3]
	if last.Role != domain.ChatRoleAssistant || last.Content != "Cats are great." {
		t.Fatalf("last = %+v", last)
	}
	if len(last.Thinking) != 1 || last.Thinking[0] != (domain.ReasoningBlock{Round: 1, Text: "THINK-ROUND-ONE"}) {
		t.Errorf("thinking = %+v", last.Thinking)
	}
	if len(last.ToolResults) != 1 || last.ToolResults[0].ToolName != "web_search" || last.ToolResults[0].Arguments != argsJSON("query", "cats") {
		t.Fatalf("tool results = %+v", last.ToolResults)
	}
	if out := last.ToolResults[0].Output; len(out) > domain.MaxToolResultFieldBytes || !strings.Contains(out, "[truncated, 40004 bytes total]") {
		t.Errorf("tool output not bounded: len %d", len(out))
	}
	// The live job result still has the full, unbounded output.
	if tr := job["tool_results"].([]any)[0].(map[string]any); len(tr["output"].(string)) != 40004 {
		t.Errorf("job result output was truncated: %d", len(tr["output"].(string)))
	}
	return last
}

// assertSecondTurnKeepsExtrasAwayFromModel runs the chat's second turn and
// checks the first turn's stored extras survive the job-start history
// replace, the second turn gets its own extras, and thinking never reaches
// the model in any completion. Extracted alongside
// assertFirstTurnPersistedExtras for the same reason.
func assertSecondTurnKeepsExtrasAwayFromModel(t *testing.T, f *jobsFixture, rec *promptRecorder) {
	t.Helper()
	rec.mu.Lock()
	rec.n = 0
	rec.mu.Unlock()
	id2 := f.start(t, f.alice, map[string]any{"messages": userMsgs("earlier", "earlier answer", "tell me about cats", "Cats are great.", "and dogs"), "chat_id": "chat-a"})
	f.waitStatus(t, f.alice, id2, "done")
	h := f.chats.history("u1", "chat-a")
	if len(h) != 6 || len(h[3].ToolResults) != 1 || len(h[3].Thinking) != 1 {
		t.Fatalf("stored extras lost by the next turn's job-start save: %+v", h)
	}
	if len(h[5].ToolResults) != 1 {
		t.Errorf("second turn's own extras missing: %+v", h[5])
	}
	// Thinking never reaches the model in any completion. (A tool output legitimately
	// appears in the SAME turn's follow-up completion, so only each turn's first
	// prompt is checked for it, below.)
	if strings.Contains(rec.all(), "THINK-ROUND") {
		t.Errorf("thinking reached the model: %s", rec.all())
	}
	rec.mu.Lock()
	firstPrompt := rec.prompts[2] // turn 2's first completion
	rec.mu.Unlock()
	if strings.Contains(firstPrompt, "THINK-ROUND-ONE") || strings.Contains(firstPrompt, "OUT-zzz") || strings.Contains(firstPrompt, "tool_results") {
		t.Errorf("turn 2's first prompt carries persisted extras: %s", firstPrompt)
	}
}

func TestRunChatJob_PersistsToolResultsAndThinkingWithTheAssistantMessage(t *testing.T) {
	f, rec := toolTurnFixture(t, "OUT-"+strings.Repeat("z", 40000), "THINK-ROUND-ONE")
	id := f.start(t, f.alice, map[string]any{"messages": userMsgs("earlier", "earlier answer", "tell me about cats"), "chat_id": "chat-a"})
	job := f.waitStatus(t, f.alice, id, "done")
	if job["answer"] != "Cats are great." || job["tool_results"] == nil || job["thinking"] == nil {
		t.Fatalf("job result = %v", job)
	}
	assertFirstTurnPersistedExtras(t, f, job)

	// Next turn: the page resends role/content only; the stored extras survive the
	// job-start history replace, and the model never sees any of them.
	assertSecondTurnKeepsExtrasAwayFromModel(t, f, rec)
}

func TestRunChatJob_NoExtrasWhenTheTurnProducedNone(t *testing.T) {
	rec := &promptRecorder{replies: []domain.ChatMessage{{Role: domain.ChatRoleAssistant, Content: "plain"}}}
	f := extrasChatFixture(t, rec, nil, nil)
	id := f.start(t, f.alice, map[string]any{"messages": userMsgs("earlier", "earlier answer", "q"), "chat_id": "chat-a"})
	f.waitStatus(t, f.alice, id, "done")
	h := f.chats.history("u1", "chat-a")
	if len(h) != 4 || h[3].HasExtras() {
		t.Errorf("history = %+v", h)
	}
	raw, _ := json.Marshal(h[3])
	if string(raw) != `{"role":"assistant","content":"plain"}` {
		t.Errorf("stored shape = %s", raw)
	}
}

func TestRunChatJob_JobStartKeepsExtrasOnlyForMatchingMessages(t *testing.T) {
	rec := &promptRecorder{replies: []domain.ChatMessage{{Role: domain.ChatRoleAssistant, Content: "ok"}}}
	f := extrasChatFixture(t, rec, nil, nil)
	f.chats.mu.Lock()
	f.chats.byOwner["u1"][0].History[1].Thinking = []domain.ReasoningBlock{{Round: 1, Text: "KEEP-ME"}}
	f.chats.byOwner["u1"][0].History[1].ToolResults = []domain.ToolResultRecord{{ToolName: "t"}}
	f.chats.mu.Unlock()
	// The user edited the earlier answer (content differs): its extras no longer apply.
	id := f.start(t, f.alice, map[string]any{"messages": userMsgs("earlier", "earlier answer EDITED", "q"), "chat_id": "chat-a"})
	f.waitStatus(t, f.alice, id, "done")
	if h := f.chats.history("u1", "chat-a"); h[1].HasExtras() || h[1].Content != "earlier answer EDITED" {
		t.Errorf("extras of a changed message must not be carried: %+v", h[1])
	}
	// A shorter / role-shifted history carries nothing either, and does not panic.
	f.chats.mu.Lock()
	f.chats.byOwner["u1"][0].History = []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "q", Thinking: nil}, {Role: domain.ChatRoleAssistant, Content: "a", Thinking: []domain.ReasoningBlock{{Round: 1, Text: "X"}}}}
	f.chats.mu.Unlock()
	id = f.start(t, f.alice, map[string]any{"messages": userMsgs("q", "a", "q2", "a2", "q3"), "chat_id": "chat-a"})
	f.waitStatus(t, f.alice, id, "done")
	if h := f.chats.history("u1", "chat-a"); len(h) != 6 || len(h[1].Thinking) != 1 || h[3].HasExtras() {
		t.Errorf("history = %+v", h)
	}
}

// getFailsAfterOwnership lets the ownership check's GetChat succeed and then
// fails the next one -- the job-start save's own read.
type getFailsAfterOwnership struct {
	*fakeChatStore
	mu    sync.Mutex
	calls int
}

func (g *getFailsAfterOwnership) GetChat(ctx context.Context, owner, id string) (domain.PersistedChat, error) {
	g.mu.Lock()
	g.calls++
	n := g.calls
	g.mu.Unlock()
	if n > 1 {
		return domain.PersistedChat{}, errors.New("read failed")
	}
	return g.fakeChatStore.GetChat(ctx, owner, id)
}

func TestRunChatJob_StoredChatUnreadableAtJobStartSkipsPersistenceButAnswers(t *testing.T) {
	rec := &promptRecorder{replies: []domain.ChatMessage{{Role: domain.ChatRoleAssistant, Content: "ok"}}}
	chats := newJobsChatStore()
	svc := application.NewChatService(&fakeChatEndpointStore{endpoint: domain.ChatEndpoint{Enabled: true, Model: "m"}}, rec, nil, nil, nil, nil, nil, application.VisionConfig{})
	f2 := newJobsFixtureWithStore(t, svc, chats, &getFailsAfterOwnership{fakeChatStore: chats})
	id := f2.start(t, f2.alice, map[string]any{"messages": userMsgs("earlier", "earlier answer", "q"), "chat_id": "chat-a"})
	job := f2.waitStatus(t, f2.alice, id, "done")
	if job["answer"] != "ok" {
		t.Errorf("job = %v", job)
	}
	if chats.appendCalls != 0 || chats.setCalls != 0 {
		t.Errorf("nothing may be written when the stored chat cannot be read: set=%d append=%d", chats.setCalls, chats.appendCalls)
	}
}

// newJobsChatStore is the jobs fixture's chat store: alice's pinned chat-a with
// one earlier exchange, bob's empty chat-b.
func newJobsChatStore() *fakeChatStore {
	return &fakeChatStore{byOwner: map[string][]domain.PersistedChat{
		"u1": {{ID: "chat-a", OwnerUserID: "u1", Title: "A", History: []domain.ChatMessage{
			{Role: domain.ChatRoleUser, Content: "earlier"}, {Role: domain.ChatRoleAssistant, Content: "earlier answer"},
		}}},
		"u2": {{ID: "chat-b", OwnerUserID: "u2", Title: "B"}},
	}}
}

func newJobsFixtureWithService(t *testing.T, svc *application.ChatService) *jobsFixture {
	t.Helper()
	chats := newJobsChatStore()
	return newJobsFixtureWithStore(t, svc, chats, chats)
}

// newJobsFixtureWithStore is newJobsFixture for a caller-built service and a
// store the handler talks to (chats stays the inspectable fake behind it).
func newJobsFixtureWithStore(t *testing.T, svc *application.ChatService, chats *fakeChatStore, store ports.ChatStore) *jobsFixture {
	t.Helper()
	users := &fakeUserStore{users: []domain.User{newTestUser("u1", "alice"), newTestUser("u2", "bob")}}
	h := restapi.New(restapi.Config{Search: &fakeSearch{}, Chat: svc, Users: users, Chats: store})
	f := &jobsFixture{h: h, chats: chats}
	f.alice = loginAs(t, h, "alice")
	f.bob = loginAs(t, h, "bob")
	return f
}

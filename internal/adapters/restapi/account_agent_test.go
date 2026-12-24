package restapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"searchengine/internal/adapters/restapi"
	"searchengine/internal/application"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// agentRunCompleter is a thread-safe recording ports.ChatCompleter for
// the agent-run callback tests (sub-runs execute concurrently).
type agentRunCompleter struct {
	mu        sync.Mutex
	answer    string
	responses []domain.ChatMessage
	// reasoning, when set, is returned as the plain answer's thinking text.
	reasoning string
	err       error
	// block, when non-nil, holds every call until closed or ctx is done.
	block chan struct{}
	// blockErr, when set, is returned verbatim once ctx is done while blocked
	// (instead of a wrapped ctx.Err()).
	blockErr error
	started  chan struct{}
	calls    int
	models   []string
	messages [][]domain.ChatMessage
	tools    [][]domain.ToolDef
}

func (c *agentRunCompleter) Complete(ctx context.Context, ep domain.ChatEndpoint, msgs []domain.ChatMessage, tools []domain.ToolDef) (domain.ChatMessage, error) {
	c.mu.Lock()
	idx := c.calls
	c.calls++
	c.models = append(c.models, ep.Model)
	c.messages = append(c.messages, msgs)
	c.tools = append(c.tools, tools)
	block, started := c.block, c.started
	c.mu.Unlock()
	if started != nil {
		started <- struct{}{}
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			if c.blockErr != nil {
				return domain.ChatMessage{}, c.blockErr
			}
			return domain.ChatMessage{}, fmt.Errorf("completion: %w", ctx.Err())
		}
	}
	if c.err != nil {
		return domain.ChatMessage{}, c.err
	}
	if len(c.responses) > 0 {
		if idx >= len(c.responses) {
			idx = len(c.responses) - 1
		}
		return c.responses[idx], nil
	}
	return domain.ChatMessage{Role: domain.ChatRoleAssistant, Content: c.answer, Reasoning: c.reasoning}, nil
}

func (c *agentRunCompleter) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// agentRunProvider is a thread-safe ports.MCPToolProvider recording every
// Open's servers and env, handing out a fresh session per Open.
type agentRunProvider struct {
	mu      sync.Mutex
	tools   []domain.MCPTool
	servers [][]domain.MCPServer
	envs    []map[string]string
}

func (p *agentRunProvider) Open(_ context.Context, servers []domain.MCPServer, env map[string]string) (ports.MCPSession, []domain.MCPTool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.servers = append(p.servers, servers)
	p.envs = append(p.envs, env)
	return &fakeMCPSession{outputs: map[string]string{"web_search": "result"}}, p.tools
}

func (p *agentRunProvider) last() ([]domain.MCPServer, map[string]string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.servers[len(p.servers)-1], p.envs[len(p.envs)-1]
}

// agentRunEnsurer counts EnsureChatModel calls.
type agentRunEnsurer struct {
	mu    sync.Mutex
	calls int
}

func (e *agentRunEnsurer) EnsureChatModel(context.Context, string) error {
	e.mu.Lock()
	e.calls++
	e.mu.Unlock()
	return nil
}

func (e *agentRunEnsurer) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.calls
}

// lockedUserStore makes fakeUserStore.GetUser (which bumps a plain
// counter) safe for concurrent sub-runs.
type lockedUserStore struct {
	mu sync.Mutex
	*fakeUserStore
}

func (s *lockedUserStore) GetUser(ctx context.Context, id string) (domain.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fakeUserStore.GetUser(ctx, id)
}

type agentRunFixture struct {
	h         *restapi.Handler
	completer *agentRunCompleter
	provider  *agentRunProvider
	ensurer   *agentRunEnsurer
	agents    *fakeAgentStore
	endpoint  *fakeChatEndpointStore
}

func webSearchPtr(v bool) *bool { return &v }

// newAgentRunFixture wires a search-server Handler with a real
// ChatService over fakes: an mcp-agent server (dropped for sub-runs), a
// web-search-gated mcp-web server and an mcp-files server, two agents,
// one enabled chat model "fast", and user u1 ("alice") with a custom
// prompt and one pinned chat.
func newAgentRunFixture(t *testing.T) *agentRunFixture {
	t.Helper()
	f := &agentRunFixture{
		completer: &agentRunCompleter{answer: "sub answer"},
		provider: &agentRunProvider{tools: []domain.MCPTool{
			mcpTool("ask_agent", "delegate"), mcpTool("ask_agents", "delegate many"),
			mcpTool("web_search", "search"), mcpTool("list_files", "files"),
		}},
		ensurer:  &agentRunEnsurer{},
		endpoint: &fakeChatEndpointStore{endpoint: domain.ChatEndpoint{Enabled: true, Model: "default-model"}},
		agents: &fakeAgentStore{agents: []domain.Agent{
			{ID: "a1", Name: "Researcher", SystemPrompt: "You research.", Enabled: true, MCPServerIDs: []string{"agent", "web", "files"}},
			{ID: "a2", Name: "Coder", SystemPrompt: "You code.", Enabled: true, MCPServerIDs: []string{"agent", "web", "files"}},
			{ID: "a3", Name: "Retired", Enabled: false},
		}},
	}
	servers := &fakeMCPServerStore{servers: []domain.MCPServer{
		{ID: "agent", Name: "agent", Transport: "stdio", Command: "/usr/bin/searchengine-mcp-agent", Enabled: true, Prompt: "agent-server-prompt"},
		{ID: "web", Name: "web", Transport: "stdio", Command: "mcp-web", Enabled: true, WebGated: true},
		{ID: "files", Name: "files", Transport: "stdio", Command: "mcp-files", Enabled: true},
	}}
	svc := application.NewChatService(f.endpoint, f.completer, servers, f.provider, f.agents, nil,
		&fakeChatModelStore{models: []domain.ChatModel{{ID: "fast", Name: "Fast", Model: "fast-upstream", Enabled: true}}},
		application.VisionConfig{})
	svc.SetChatModelEnsurer(f.ensurer)
	// The one global active model: sub-runs resolve it through ChatService.
	svc.SetActiveChatModelStore(&fakeActiveChatModelStore{rec: domain.ActiveChatModel{ModelID: "fast"}})
	f.h = restapi.New(restapi.Config{
		Chat: svc, Agents: f.agents,
		Users: &lockedUserStore{fakeUserStore: &fakeUserStore{users: []domain.User{{ID: "u1", Username: "alice", PasswordHash: testUserPasswordHash, CustomPrompt: "Be kind."}}}},
		Chats: &fakeChatStore{byOwner: map[string][]domain.PersistedChat{"u1": {{ID: testChatID, OwnerUserID: "u1"}}}},
	})
	return f
}

func (f *agentRunFixture) token() string {
	return restapi.AgentTokenForTest(f.h, "u1", testChatID, "a2", webSearchPtr(true))
}

func postAgentRun(h *restapi.Handler, token string, body any) *httptest.ResponseRecorder {
	var data []byte
	switch v := body.(type) {
	case string:
		data = []byte(v)
	default:
		data, _ = json.Marshal(v)
	}
	req := httptest.NewRequest(http.MethodPost, "/account/api/agent/run", bytes.NewReader(data))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	return rec
}

func decodeAgentRun(t *testing.T, rec *httptest.ResponseRecorder) (answer, agentID string, toolCalls int) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Answer    string `json:"answer"`
		AgentID   string `json:"agent_id"`
		ToolCalls int    `json:"tool_calls"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp.Answer, resp.AgentID, resp.ToolCalls
}

// assertSubRunRouting checks that the sub-run reached exactly the gated
// servers the parent's web-search claim allows, with a fresh files token and
// never the parent's own agent token. Extracted out of
// TestAgentRun_HappyPath_ClaimsPinnedAndDepthLimited to keep that test's own
// cognitive complexity down.
func assertSubRunRouting(t *testing.T, f *agentRunFixture) {
	t.Helper()
	servers, env := f.provider.last()
	var ids []string
	for _, s := range servers {
		ids = append(ids, s.ID)
	}
	if strings.Join(ids, ",") != "web,files" {
		t.Errorf("sub-run servers = %v, want web (web_search claim true) and files, never agent", ids)
	}
	if _, ok := env["SE_AGENT_API_TOKEN"]; ok {
		t.Error("sub-run must never receive SE_AGENT_API_TOKEN")
	}
	if env["SE_FILES_API_TOKEN"] == "" {
		t.Error("sub-run should get a fresh file token for the token's user/chat")
	}
}

// assertSubRunMessages checks the sub-run's prompt assembly: a leading
// sub-agent system prompt, both the user's custom prompt and the resolved
// agent's own prompt present, the mcp-agent server prompt dropped, and the
// trimmed task as the final user message. Extracted out of
// TestAgentRun_HappyPath_ClaimsPinnedAndDepthLimited to keep that test's own
// cognitive complexity down.
func assertSubRunMessages(t *testing.T, f *agentRunFixture) {
	t.Helper()
	msgs := f.completer.messages[0]
	if len(msgs) != 4 || msgs[0].Role != domain.ChatRoleSystem || !strings.Contains(msgs[0].Content, "sub-agent") {
		t.Fatalf("expected leading sub-agent system prompt, got %+v", msgs)
	}
	joined := ""
	for _, m := range msgs {
		joined += m.Role + ":" + m.Content + "\n"
	}
	for _, want := range []string{"Be kind.", "You code."} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q (user custom prompt / token's agent) in %s", want, joined)
		}
	}
	if strings.Contains(joined, "agent-server-prompt") {
		t.Error("mcp-agent server prompt must be dropped")
	}
	last := msgs[len(msgs)-1]
	if last.Role != domain.ChatRoleUser || last.Content != "summarize X" {
		t.Errorf("history must be exactly the trimmed task, got %+v", last)
	}
}

func TestAgentRun_HappyPath_ClaimsPinnedAndDepthLimited(t *testing.T) {
	f := newAgentRunFixture(t)
	rec := postAgentRun(f.h, f.token(), map[string]string{"task": "  summarize X  "})
	answer, agentID, toolCalls := decodeAgentRun(t, rec)
	if answer != "sub answer" || agentID != "a2" || toolCalls != 0 {
		t.Errorf("got %q, %q, %d", answer, agentID, toolCalls)
	}
	if got := f.ensurer.count(); got != 0 {
		t.Errorf("sub-run must skip EnsureChatModel, got %d calls", got)
	}
	if len(f.completer.models) != 1 || f.completer.models[0] != "fast-upstream" {
		t.Errorf("sub-run must use the active model: %v", f.completer.models)
	}
	assertSubRunRouting(t, f)
	var offered []string
	for _, td := range f.completer.tools[0] {
		offered = append(offered, td.Name)
	}
	if strings.Join(offered, ",") != "web_search,list_files" {
		t.Errorf("offered tools = %v", offered)
	}
	assertSubRunMessages(t, f)
}

func TestAgentRun_WebSearchClaimFalse_GatedServerInactive(t *testing.T) {
	f := newAgentRunFixture(t)
	tok := restapi.AgentTokenForTest(f.h, "u1", "", "", webSearchPtr(false))
	decodeAgentRun(t, postAgentRun(f.h, tok, map[string]string{"task": "t"}))
	servers, _ := f.provider.last()
	for _, s := range servers {
		if s.ID == "web" {
			t.Error("gated web server must be inactive when the parent turned web search off")
		}
	}
}

func TestAgentRun_AgentArg_ByIDByNameAndDefault(t *testing.T) {
	cases := []struct{ arg, want string }{{"a1", "a1"}, {"researcher", "a1"}, {"", "a2"}}
	for _, c := range cases {
		f := newAgentRunFixture(t)
		_, agentID, _ := decodeAgentRun(t, postAgentRun(f.h, f.token(), map[string]string{"task": "t", "agent": c.arg}))
		if agentID != c.want {
			t.Errorf("agent %q resolved to %q, want %q", c.arg, agentID, c.want)
		}
		joined := fmt.Sprint(f.completer.messages[0])
		if c.want == "a1" && !strings.Contains(joined, "You research.") {
			t.Errorf("agent a1's system prompt missing: %s", joined)
		}
	}
}

func TestAgentRun_UnknownOrDisabledAgent_400(t *testing.T) {
	for _, arg := range []string{"nobody", "a3", "Retired"} {
		f := newAgentRunFixture(t)
		rec := postAgentRun(f.h, f.token(), map[string]string{"task": "t", "agent": arg})
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "available: Coder, Researcher") {
			t.Errorf("%q: %d %s", arg, rec.Code, rec.Body.String())
		}
		if f.completer.callCount() != 0 {
			t.Errorf("%q: model must not run", arg)
		}
	}
}

func TestAgentRun_AgentListError_502(t *testing.T) {
	f := newAgentRunFixture(t)
	f.agents.listErr = errors.New("db down")
	rec := postAgentRun(f.h, f.token(), map[string]string{"task": "t", "agent": "a1"})
	if rec.Code != http.StatusBadGateway {
		t.Errorf("got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestAgentRun_BadRequests_400_AndBudgetRefunded(t *testing.T) {
	_, maxTotal, maxTask, _ := restapi.AgentRunLimitsForTest()
	f := newAgentRunFixture(t)
	tok := f.token()
	bodies := []any{
		"{not json", map[string]string{"task": ""}, map[string]string{"task": "   "},
		map[string]string{"task": strings.Repeat("x", maxTask+1)},
	}
	for i := 0; i < maxTotal+2; i++ {
		for _, b := range bodies {
			if rec := postAgentRun(f.h, tok, b); rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
			}
		}
	}
	if f.completer.callCount() != 0 {
		t.Error("model must not run for a rejected request")
	}
	// Rejected requests refund the run budget, so a valid one still works.
	decodeAgentRun(t, postAgentRun(f.h, tok, map[string]string{"task": "ok"}))
}

func TestAgentRun_Unauthorized_401(t *testing.T) {
	f := newAgentRunFixture(t)
	expired := f.token()
	restapi.ExpireAgentTokenForTest(f.h, expired)
	for name, tok := range map[string]string{"missing": "", "unknown": "not-a-token", "expired": expired} {
		if rec := postAgentRun(f.h, tok, map[string]string{"task": "t"}); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: got %d", name, rec.Code)
		}
	}
	// A real session cookie without a bearer token is not accepted.
	body, _ := json.Marshal(map[string]string{"username": "alice", "password": testUserPassword})
	login := httptest.NewRecorder()
	f.h.RoutesAdmin().ServeHTTP(login, httptest.NewRequest(http.MethodPost, "/login", bytes.NewReader(body)))
	if login.Code != http.StatusOK {
		t.Fatalf("login: %d", login.Code)
	}
	req := httptest.NewRequest(http.MethodPost, "/account/api/agent/run", strings.NewReader(`{"task":"t"}`))
	req.AddCookie(login.Result().Cookies()[0])
	rec := httptest.NewRecorder()
	f.h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("cookie-only caller: got %d", rec.Code)
	}
	if f.completer.callCount() != 0 {
		t.Error("no model call for unauthenticated requests")
	}
}

func TestAgentRun_SubRunToken_403(t *testing.T) {
	f := newAgentRunFixture(t)
	rec := postAgentRun(f.h, restapi.SubRunAgentTokenForTest(f.h, "u1"), map[string]string{"task": "t"})
	if rec.Code != http.StatusForbidden {
		t.Errorf("got %d: %s", rec.Code, rec.Body.String())
	}
	if f.completer.callCount() != 0 {
		t.Error("no model call for a sub-run token")
	}
}

func TestAgentRun_MethodNotAllowed_405(t *testing.T) {
	f := newAgentRunFixture(t)
	req := httptest.NewRequest(http.MethodGet, "/account/api/agent/run", nil)
	rec := httptest.NewRecorder()
	f.h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("got %d", rec.Code)
	}
}

func TestAgentRun_NotRoutedOnAdminMux(t *testing.T) {
	f := newAgentRunFixture(t)
	req := httptest.NewRequest(http.MethodPost, "/account/api/agent/run", strings.NewReader(`{"task":"t"}`))
	req.Header.Set("Authorization", "Bearer "+f.token())
	rec := httptest.NewRecorder()
	f.h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code == http.StatusOK {
		t.Error("admin mux must not serve the agent callback")
	}
	if f.completer.callCount() != 0 {
		t.Error("admin mux must not run a sub-agent")
	}
}

func TestAgentRun_ChatNotConfigured_503(t *testing.T) {
	h := restapi.New(restapi.Config{})
	rec := postAgentRun(h, "x", map[string]string{"task": "t"})
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("got %d", rec.Code)
	}
}

func TestAgentRun_UpstreamErrorMapping(t *testing.T) {
	t.Run("endpoint not configured 503", func(t *testing.T) {
		f := newAgentRunFixture(t)
		f.endpoint.endpoint.Enabled = false
		if rec := postAgentRun(f.h, f.token(), map[string]string{"task": "t"}); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("got %d", rec.Code)
		}
	})
	t.Run("generic 502", func(t *testing.T) {
		f := newAgentRunFixture(t)
		f.completer.err = errors.New("upstream exploded")
		rec := postAgentRun(f.h, f.token(), map[string]string{"task": "t"})
		if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "upstream exploded") {
			t.Errorf("got %d %s", rec.Code, rec.Body.String())
		}
	})
	for name, blockErr := range map[string]error{"wrapped deadline": nil, "opaque error after deadline": errors.New("connection reset")} {
		t.Run("timeout 504 "+name, func(t *testing.T) {
			defer restapi.SetAgentRunTimeoutForTest(30 * time.Millisecond)()
			f := newAgentRunFixture(t)
			f.completer.block = make(chan struct{})
			f.completer.blockErr = blockErr
			if rec := postAgentRun(f.h, f.token(), map[string]string{"task": "t"}); rec.Code != http.StatusGatewayTimeout {
				t.Errorf("got %d: %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestAgentRun_ToolCallsCountedAndAnswerTruncated(t *testing.T) {
	_, _, _, maxAnswer := restapi.AgentRunLimitsForTest()
	f := newAgentRunFixture(t)
	f.completer.responses = []domain.ChatMessage{
		toolCallMessage("c1", "web_search", argsJSON("query", "q")),
		{Role: domain.ChatRoleAssistant, Content: strings.Repeat("a", maxAnswer+500)},
	}
	answer, _, toolCalls := decodeAgentRun(t, postAgentRun(f.h, f.token(), map[string]string{"task": "t"}))
	if toolCalls != 1 {
		t.Errorf("tool_calls = %d", toolCalls)
	}
	if !strings.HasPrefix(answer, strings.Repeat("a", maxAnswer)) || !strings.Contains(answer, "truncated") || len(answer) > maxAnswer+100 {
		t.Errorf("answer not capped with a note: len=%d", len(answer))
	}
}

func TestAgentRun_ConcurrencyCap_429(t *testing.T) {
	maxConc, _, _, _ := restapi.AgentRunLimitsForTest()
	f := newAgentRunFixture(t)
	f.completer.block = make(chan struct{})
	f.completer.started = make(chan struct{}, maxConc)
	tok := f.token()

	var wg sync.WaitGroup
	codes := make(chan int, maxConc)
	for i := 0; i < maxConc; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes <- postAgentRun(f.h, tok, map[string]string{"task": "t"}).Code
		}()
	}
	for i := 0; i < maxConc; i++ {
		select {
		case <-f.completer.started:
		case <-time.After(5 * time.Second):
			t.Fatal("sub-runs did not start")
		}
	}
	if rec := postAgentRun(f.h, tok, map[string]string{"task": "t"}); rec.Code != http.StatusTooManyRequests {
		t.Errorf("over-cap request: got %d", rec.Code)
	}
	close(f.completer.block)
	wg.Wait()
	close(codes)
	for c := range codes {
		if c != http.StatusOK {
			t.Errorf("held request finished with %d", c)
		}
	}
	if got := f.ensurer.count(); got != 0 {
		t.Errorf("concurrent sub-runs must never touch the ensurer, got %d calls", got)
	}
	// Slots are free again.
	decodeAgentRun(t, postAgentRun(f.h, tok, map[string]string{"task": "t"}))
}

func TestAgentRun_TotalBudget_429(t *testing.T) {
	_, maxTotal, _, _ := restapi.AgentRunLimitsForTest()
	f := newAgentRunFixture(t)
	tok := f.token()
	for i := 0; i < maxTotal; i++ {
		decodeAgentRun(t, postAgentRun(f.h, tok, map[string]string{"task": "t"}))
	}
	if rec := postAgentRun(f.h, tok, map[string]string{"task": "t"}); rec.Code != http.StatusTooManyRequests {
		t.Errorf("got %d", rec.Code)
	}
}

// TestAgentRun_FullChain proves a real POST /chat mints SE_AGENT_API_TOKEN
// for the parent, the callback accepts it, and the sub-run -- unlike the
// parent -- skips the ensurer and carries no token or agent server.
func TestAgentRun_FullChain(t *testing.T) {
	f := newAgentRunFixture(t)
	body, _ := json.Marshal(map[string]string{"username": "alice", "password": testUserPassword})
	login := httptest.NewRecorder()
	f.h.RoutesAdmin().ServeHTTP(login, httptest.NewRequest(http.MethodPost, "/login", bytes.NewReader(body)))
	if login.Code != http.StatusOK {
		t.Fatalf("login: %d", login.Code)
	}
	chatBody, _ := json.Marshal(map[string]any{
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
		"agent_id": "a1", "chat_id": testChatID, "web_search": false,
	})
	req := httptest.NewRequest(http.MethodPost, "/chat", bytes.NewReader(chatBody))
	req.AddCookie(login.Result().Cookies()[0])
	rec := httptest.NewRecorder()
	f.h.RoutesSearch().ServeHTTP(rec, req)
	rec = awaitChatJob(t, f.h, login.Result().Cookies()[0], rec)
	if rec.Code != http.StatusOK {
		t.Fatalf("chat: %d %s", rec.Code, rec.Body.String())
	}
	servers, env := f.provider.last()
	token := env["SE_AGENT_API_TOKEN"]
	if token == "" {
		t.Fatal("parent turn must export SE_AGENT_API_TOKEN")
	}
	var parentIDs []string
	for _, s := range servers {
		parentIDs = append(parentIDs, s.ID)
	}
	if strings.Join(parentIDs, ",") != "agent,files" {
		t.Errorf("parent servers = %v (web gated off by web_search=false)", parentIDs)
	}
	if f.ensurer.count() != 1 {
		t.Fatalf("parent must ensure the model once, got %d", f.ensurer.count())
	}

	_, agentID, _ := decodeAgentRun(t, postAgentRun(f.h, token, map[string]string{"task": "t"}))
	if agentID != "a1" {
		t.Errorf("sub-run must inherit the parent's agent, got %q", agentID)
	}
	servers, env = f.provider.last()
	if _, ok := env["SE_AGENT_API_TOKEN"]; ok || len(servers) != 1 || servers[0].ID != "files" {
		t.Errorf("sub-run servers/env wrong: %+v %v", servers, env)
	}
	if f.ensurer.count() != 1 {
		t.Errorf("sub-run must not call the ensurer, total calls = %d", f.ensurer.count())
	}
	if got := f.completer.models[len(f.completer.models)-1]; got != "fast-upstream" {
		t.Errorf("sub-run model = %q", got)
	}
}

// activeAtWriteRecorder records the token's active-slot count at the
// instant the response body is first written.
type activeAtWriteRecorder struct {
	*httptest.ResponseRecorder
	h      *restapi.Handler
	token  string
	active int
	wrote  bool
}

func (r *activeAtWriteRecorder) Write(b []byte) (int, error) {
	if !r.wrote {
		r.wrote = true
		r.active = restapi.AgentTokenActiveForTest(r.h, r.token)
	}
	return r.ResponseRecorder.Write(b)
}

// TestAgentRun_SlotReleasedBeforeResponseWritten guards the race where a
// client that gets its answer immediately starts the next sub-run and hits
// a spurious 429 because the handler had not yet released its slot.
func TestAgentRun_SlotReleasedBeforeResponseWritten(t *testing.T) {
	for name, completer := range map[string]*agentRunCompleter{
		"success": {answer: "ok"},
		"error":   {err: errors.New("boom")},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAgentRunFixture(t)
			f.completer.answer, f.completer.err = completer.answer, completer.err
			tok := f.token()
			req := httptest.NewRequest(http.MethodPost, "/account/api/agent/run", strings.NewReader(`{"task":"t"}`))
			req.Header.Set("Authorization", "Bearer "+tok)
			rec := &activeAtWriteRecorder{ResponseRecorder: httptest.NewRecorder(), h: f.h, token: tok}
			f.h.RoutesSearch().ServeHTTP(rec, req)
			if !rec.wrote {
				t.Fatal("no response written")
			}
			if rec.active != 0 {
				t.Errorf("slot still held when the response was written: active=%d", rec.active)
			}
			if got := restapi.AgentTokenActiveForTest(f.h, tok); got != 0 {
				t.Errorf("slot leaked after the handler returned: active=%d", got)
			}
		})
	}
}

// TestAgentRun_ResponseNeverCarriesSubAgentThinking: the parent agent gets
// the sub-run's answer text only, never its reasoning.
func TestAgentRun_ResponseNeverCarriesSubAgentThinking(t *testing.T) {
	f := newAgentRunFixture(t)
	f.completer.reasoning = "SUB-PRIVATE-THOUGHT"
	rec := postAgentRun(f.h, f.token(), map[string]string{"task": "summarize X"})
	if answer, _, _ := decodeAgentRun(t, rec); answer != "sub answer" {
		t.Errorf("answer = %q", answer)
	}
	if body := rec.Body.String(); strings.Contains(body, "PRIVATE") || strings.Contains(body, "thinking") || strings.Contains(body, "reasoning") {
		t.Errorf("agent run response leaks thinking: %s", body)
	}
}

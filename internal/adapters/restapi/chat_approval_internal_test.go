package restapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"searchengine/internal/application"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// fixedMCPServerStore is a minimal ports.MCPServerStore fake: a fixed list
// of servers, no errors -- this file only needs ListMCPServers.
type fixedMCPServerStore struct{ servers []domain.MCPServer }

func (f fixedMCPServerStore) ListMCPServers(context.Context) ([]domain.MCPServer, error) {
	return f.servers, nil
}
func (fixedMCPServerStore) CreateMCPServer(context.Context, domain.MCPServer) error { return nil }
func (fixedMCPServerStore) UpdateMCPServer(context.Context, domain.MCPServer) error { return nil }
func (fixedMCPServerStore) DeleteMCPServer(context.Context, string) error           { return nil }

// fixedMCPSession is a minimal ports.MCPSession: every tool call succeeds
// with a fixed output, recording how many times it was actually invoked --
// an approval test's central assertion is often "this must never reach
// CallTool at all".
type fixedMCPSession struct {
	mu    sync.Mutex
	calls int
}

func (s *fixedMCPSession) CallTool(context.Context, string, string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	return "ok", nil
}
func (s *fixedMCPSession) Close() {}
func (s *fixedMCPSession) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// fixedMCPToolProvider always returns the same tools/session -- enough to
// let ChatService.Chat discover a tool belonging to a RequireApproval
// server.
type fixedMCPToolProvider struct {
	tools   []domain.MCPTool
	session *fixedMCPSession
}

func (p fixedMCPToolProvider) Open(context.Context, []domain.MCPServer, map[string]string) (ports.MCPSession, []domain.MCPTool) {
	return p.session, p.tools
}

// approvalTestChatService builds a ChatService with one RequireApproval
// server offering a single "run_shell" tool, backed by a ctxCompleter that
// always requests that tool on its first call and answers "done" on any
// follow-up -- the shared fixture for every test below.
func approvalTestChatService(session *fixedMCPSession) *application.ChatService {
	servers := fixedMCPServerStore{servers: []domain.MCPServer{
		{ID: "agent1", Name: "local agent", Transport: "http", BaseURL: "http://example.test", Enabled: true, RequireApproval: true},
	}}
	provider := fixedMCPToolProvider{
		tools:   []domain.MCPTool{{ServerID: "agent1", ServerName: "local agent", Name: "run_shell"}},
		session: session,
	}
	calls := 0
	fn := ctxCompleter{fn: func(ctx context.Context) (domain.ChatMessage, error) {
		calls++
		if calls == 1 {
			return domain.ChatMessage{Role: domain.ChatRoleAssistant, ToolCalls: []domain.ToolCall{
				{ID: "call_1", Name: "run_shell", Arguments: `{"command":"ls"}`},
			}}, nil
		}
		return domain.ChatMessage{Role: domain.ChatRoleAssistant, Content: "done"}, nil
	}}
	return application.NewChatService(fixedEndpointStore{domain.ChatEndpoint{Enabled: true, Model: "m"}}, fn, servers, provider, nil, nil, nil, application.VisionConfig{})
}

// TestRunChatJob_ApprovalRequired_ApprovedViaHTTPEndpoint drives the whole
// path end to end: runChatJob blocks on OnApprovalNeeded, the pending
// approval is visible via a poll (chatJobRunningBody.PendingApproval),
// POST /chat/jobs/{id}/approve (handleChatJobApprove) delivers approval,
// and the turn finishes successfully having actually called the tool.
func TestRunChatJob_ApprovalRequired_ApprovedViaHTTPEndpoint(t *testing.T) {
	session := &fixedMCPSession{}
	svc := approvalTestChatService(session)
	sessions := newSessionStore()
	if err := sessions.CreateSession(context.Background(), "tok-alice", time.Now().Add(time.Hour), domain.RoleUser, "alice"); err != nil {
		t.Fatal(err)
	}
	h := New(Config{Chat: svc, Sessions: sessions})
	job, _, err := h.chatJobs.create("alice", "", "")
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		h.runChatJob(job, []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "hi"}}, application.ChatOptions{}, "alice", "", false)
		close(done)
	}()

	// Wait for the pending approval to actually appear (polling, since the
	// goroutine above runs concurrently) -- bounded well under Go test's
	// own default timeout.
	deadline := time.Now().Add(5 * time.Second)
	var v chatJobView
	for time.Now().Before(deadline) {
		var ok bool
		v, ok = h.chatJobs.get("alice", job.id)
		if ok && v.status == chatJobRunning && v.pendingApproval != nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if v.pendingApproval == nil {
		t.Fatal("expected a pending approval to appear while the job runs")
	}
	if v.pendingApproval.serverName != "local agent" || v.pendingApproval.toolName != "run_shell" {
		t.Errorf("unexpected pending approval: %+v", v.pendingApproval)
	}
	body, ok := v.body().(chatJobRunningBody)
	if !ok || body.PendingApproval == nil || body.PendingApproval.Description != `run_shell(command=ls)` {
		t.Errorf("expected the running body to carry the pending approval, got %+v", body)
	}

	// Approve it through the real HTTP handler, exactly as a client would.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/chat/jobs/"+job.id+"/approve", strings.NewReader(`{"approved":true}`))
	req.SetPathValue("id", job.id)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "tok-alice"})
	h.handleChatJobApprove(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("expected runChatJob to finish after approval")
	}
	if session.callCount() != 1 {
		t.Errorf("expected CallTool invoked exactly once after approval, got %d", session.callCount())
	}
	final, ok := h.chatJobs.get("alice", job.id)
	if !ok || final.status != chatJobDone || final.result.Answer != "done" {
		t.Fatalf("expected the turn to finish successfully, got %+v ok=%v", final, ok)
	}
}

// waitForPendingApproval polls until job's pending approval appears (the
// turn runs on its own goroutine), bounded well under Go test's own
// default per-test timeout.
func waitForPendingApproval(t *testing.T, h *Handler, owner, jobID string) chatJobView {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if v, ok := h.chatJobs.get(owner, jobID); ok && v.status == chatJobRunning && v.pendingApproval != nil {
			return v
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("timed out waiting for a pending approval to appear")
	return chatJobView{}
}

// TestRunChatJob_ApprovalRequired_DeniedViaHTTPEndpoint proves a
// {"approved":false} POST finishes the turn with the tool call denied
// (never run), not an error -- the turn still gets whatever final answer
// the model gives once it sees the denial.
func TestRunChatJob_ApprovalRequired_DeniedViaHTTPEndpoint(t *testing.T) {
	session := &fixedMCPSession{}
	svc := approvalTestChatService(session)
	sessions := newSessionStore()
	if err := sessions.CreateSession(context.Background(), "tok-alice", time.Now().Add(time.Hour), domain.RoleUser, "alice"); err != nil {
		t.Fatal(err)
	}
	h := New(Config{Chat: svc, Sessions: sessions})
	job, _, err := h.chatJobs.create("alice", "", "")
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		h.runChatJob(job, []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "hi"}}, application.ChatOptions{}, "alice", "", false)
		close(done)
	}()
	waitForPendingApproval(t, h, "alice", job.id)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/chat/jobs/"+job.id+"/approve", strings.NewReader(`{"approved":false}`))
	req.SetPathValue("id", job.id)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "tok-alice"})
	h.handleChatJobApprove(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("expected runChatJob to finish after denial")
	}
	if session.callCount() != 0 {
		t.Errorf("expected CallTool never invoked after denial, got %d calls", session.callCount())
	}
	final, ok := h.chatJobs.get("alice", job.id)
	if !ok || final.status != chatJobDone {
		t.Fatalf("expected the turn to still finish (not error) after a denial, got %+v ok=%v", final, ok)
	}
}

// TestRunChatJob_ApprovalRequired_TimesOutAndAutoDenies proves
// OnApprovalNeeded's own chatApprovalTimeout branch fires (a clear timeout
// reason, not a bare denial) when nothing ever resolves the approval, and
// that the pending approval is cleared afterward (a late approve attempt
// then 409s).
func TestRunChatJob_ApprovalRequired_TimesOutAndAutoDenies(t *testing.T) {
	old := chatApprovalTimeout
	chatApprovalTimeout = 20 * time.Millisecond
	t.Cleanup(func() { chatApprovalTimeout = old })

	session := &fixedMCPSession{}
	svc := approvalTestChatService(session)
	h := New(Config{Chat: svc})
	job, _, err := h.chatJobs.create("alice", "", "")
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		h.runChatJob(job, []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "hi"}}, application.ChatOptions{}, "alice", "", false)
		close(done)
	}()
	waitForPendingApproval(t, h, "alice", job.id)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("expected runChatJob to finish after the approval timeout")
	}
	if session.callCount() != 0 {
		t.Errorf("expected CallTool never invoked after a timeout, got %d calls", session.callCount())
	}
	final, ok := h.chatJobs.get("alice", job.id)
	if !ok || final.status != chatJobDone || final.pendingApproval != nil {
		t.Fatalf("expected the turn finished with no lingering pending approval, got %+v ok=%v", final, ok)
	}

	// A late decision (racing the timeout) must 409, not silently succeed.
	resolved, found := h.chatJobs.resolvePendingApproval("alice", job.id, true)
	if !found || resolved {
		t.Errorf("expected found=true,resolved=false for a late approval attempt, got found=%v resolved=%v", found, resolved)
	}
}

// TestRunChatJob_ApprovalRequired_JobContextEndsWhileWaiting covers
// OnApprovalNeeded's own ctx.Done() branch: the job's context ending (here,
// a direct cancel -- the same thing DELETE /chat/jobs/{id} or hitting
// chatJobMaxRuntime would cause) while a decision is still outstanding
// auto-denies via ctx.Err() rather than hanging forever, and the pending
// approval is cleared so nothing lingers.
func TestRunChatJob_ApprovalRequired_JobContextEndsWhileWaiting(t *testing.T) {
	session := &fixedMCPSession{}
	svc := approvalTestChatService(session)
	h := New(Config{Chat: svc})
	job, _, err := h.chatJobs.create("alice", "", "")
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		h.runChatJob(job, []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "hi"}}, application.ChatOptions{}, "alice", "", false)
		close(done)
	}()
	waitForPendingApproval(t, h, "alice", job.id)

	job.cancel()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("expected runChatJob to finish after the job's own context ended")
	}
	if session.callCount() != 0 {
		t.Errorf("expected CallTool never invoked, got %d calls", session.callCount())
	}
	final, ok := h.chatJobs.get("alice", job.id)
	if !ok || final.status != chatJobCancelled || final.pendingApproval != nil {
		t.Fatalf("expected the turn cancelled with no lingering pending approval, got %+v ok=%v", final, ok)
	}
}

// TestHandleChatJobApprove_UnknownJobIs404AndNoPendingIs409 covers
// handleChatJobApprove's two non-200 branches directly.
func TestHandleChatJobApprove_UnknownJobIs404AndNoPendingIs409(t *testing.T) {
	sessions := newSessionStore()
	if err := sessions.CreateSession(context.Background(), "tok-alice", time.Now().Add(time.Hour), domain.RoleUser, "alice"); err != nil {
		t.Fatal(err)
	}
	h := New(Config{Sessions: sessions})

	approve := func(id string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/chat/jobs/"+id+"/approve", strings.NewReader(`{"approved":true}`))
		req.SetPathValue("id", id)
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "tok-alice"})
		h.handleChatJobApprove(rec, req)
		return rec
	}

	if rec := approve("unknown-job"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown job: expected 404, got %d", rec.Code)
	}

	job, _, err := h.chatJobs.create("alice", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if rec := approve(job.id); rec.Code != http.StatusConflict {
		t.Errorf("no pending approval: expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestHandleChatJobApprove_RequiresASession proves the handler refuses an
// unauthenticated request the same way every other chat job endpoint does.
func TestHandleChatJobApprove_RequiresASession(t *testing.T) {
	h := New(Config{})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/chat/jobs/x/approve", strings.NewReader(`{"approved":true}`))
	req.SetPathValue("id", "x")
	h.handleChatJobApprove(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", rec.Code)
	}
}

// TestHandleChatJobApprove_InvalidJSONIs400 covers the decodeJSON failure
// branch.
func TestHandleChatJobApprove_InvalidJSONIs400(t *testing.T) {
	sessions := newSessionStore()
	if err := sessions.CreateSession(context.Background(), "tok-alice", time.Now().Add(time.Hour), domain.RoleUser, "alice"); err != nil {
		t.Fatal(err)
	}
	h := New(Config{Sessions: sessions})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/chat/jobs/x/approve", strings.NewReader(`{not json`))
	req.SetPathValue("id", "x")
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "tok-alice"})
	h.handleChatJobApprove(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rec.Code)
	}
}

// TestBuildApprovalDescription_FallsBackToRawJSONForNonFlatArguments
// covers summarizeToolArguments' non-object-JSON fallback branch.
func TestBuildApprovalDescription_FallsBackToRawJSONForNonFlatArguments(t *testing.T) {
	got := buildApprovalDescription("weird_tool", `[1,2,3]`)
	want := `weird_tool([1,2,3])`
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if buildApprovalDescription("no_args_tool", "") != "no_args_tool()" {
		t.Errorf("expected empty arguments to render as no description text, got %q", buildApprovalDescription("no_args_tool", ""))
	}
}

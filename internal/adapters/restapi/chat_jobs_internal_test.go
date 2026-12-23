package restapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"searchengine/internal/application"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// testClock is a hand-advanced clock for the job store.
type testClock struct{ t time.Time }

func (c *testClock) now() time.Time          { return c.t }
func (c *testClock) advance(d time.Duration) { c.t = c.t.Add(d) }

func newTestJobStore() (*chatJobStore, *testClock) {
	clk := &testClock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	s := newChatJobStore()
	s.now = clk.now
	return s, clk
}

func mustCreate(t *testing.T, s *chatJobStore, owner, chatID, reqID string) *chatJob {
	t.Helper()
	j, isNew, err := s.create(owner, chatID, reqID)
	if err != nil || !isNew {
		t.Fatalf("create(%s,%s,%s): new=%v err=%v", owner, chatID, reqID, isNew, err)
	}
	return j
}

func TestChatJobStore_IDsAreUnguessableAndUnique(t *testing.T) {
	s, _ := newTestJobStore()
	seen := map[string]bool{}
	for i := 0; i < 3; i++ {
		j := mustCreate(t, s, fmt.Sprintf("u%d", i), "", "")
		if len(j.id) != 43 || seen[j.id] {
			t.Errorf("bad or duplicate id %q", j.id)
		}
		seen[j.id] = true
	}
}

func TestChatJobStore_GetIsOwnerScoped(t *testing.T) {
	s, _ := newTestJobStore()
	j := mustCreate(t, s, "alice", "", "")
	if _, ok := s.get("alice", j.id); !ok {
		t.Error("owner must see the job")
	}
	if _, ok := s.get("bob", j.id); ok {
		t.Error("a foreign job must read as not found")
	}
	if _, ok := s.get("alice", "unknown"); ok {
		t.Error("unknown id")
	}
	if _, ok := s.requestCancel("bob", j.id); ok {
		t.Error("a foreign job must not be cancellable")
	}
}

func TestChatJobStore_FinishedJobExpiresAfterTTL(t *testing.T) {
	s, clk := newTestJobStore()
	j := mustCreate(t, s, "alice", "", "req1")
	s.finish(j, chatJobOutcome{status: chatJobDone, result: &chatResponse{Answer: "a"}})
	clk.advance(chatJobTTL - time.Second)
	if _, ok := s.get("alice", j.id); !ok {
		t.Fatal("must still exist just before the TTL")
	}
	clk.advance(2 * time.Second)
	if _, ok := s.get("alice", j.id); ok {
		t.Fatal("must be gone after the TTL")
	}
	// Its request_id is free again.
	if _, isNew, err := s.create("alice", "", "req1"); err != nil || !isNew {
		t.Errorf("request_id must be reusable after expiry: new=%v err=%v", isNew, err)
	}
	if len(s.byRequest) != 1 {
		t.Errorf("request index must not leak: %v", s.byRequest)
	}
}

func TestChatJobStore_RunningJobStaysRunningUntilItsRuntimeCap(t *testing.T) {
	s, clk := newTestJobStore()
	j := mustCreate(t, s, "alice", "", "")
	clk.advance(chatJobMaxRuntime + chatJobStuckGrace/2)
	v, ok := s.get("alice", j.id)
	if !ok || v.status != chatJobRunning {
		t.Errorf("a running job is left alone until runtime cap + grace: %+v %v", v, ok)
	}
}

func TestChatJobStore_StuckRunningJobIsForceFinishedAs504(t *testing.T) {
	s, clk := newTestJobStore()
	j := mustCreate(t, s, "alice", "", "")
	clk.advance(chatJobMaxRuntime + chatJobStuckGrace + time.Second)
	v, ok := s.get("alice", j.id)
	if !ok || v.status != chatJobError || v.fail.statusCode != http.StatusGatewayTimeout {
		t.Fatalf("stuck job must be force-finished: %+v %v", v, ok)
	}
	if j.ctx.Err() == nil {
		t.Error("its context must be released")
	}
	// The slot is free again.
	for i := 0; i < chatJobsMaxRunningPerUser; i++ {
		mustCreate(t, s, "alice", "", "")
	}
}

func TestChatJobStore_PerUserAndGlobalRunningCaps(t *testing.T) {
	s, _ := newTestJobStore()
	var first *chatJob
	for i := 0; i < chatJobsMaxRunningPerUser; i++ {
		j := mustCreate(t, s, "alice", "", "")
		if first == nil {
			first = j
		}
	}
	if _, _, err := s.create("alice", "", ""); !errors.Is(err, errChatJobUserBusy) {
		t.Fatalf("want per-user cap, got %v", err)
	}
	// A finished job frees a slot.
	s.finish(first, chatJobOutcome{status: chatJobDone, result: &chatResponse{}})
	mustCreate(t, s, "alice", "", "")

	s2, _ := newTestJobStore()
	for i := 0; i < chatJobsMaxRunningGlobal; i++ {
		mustCreate(t, s2, fmt.Sprintf("user-%d", i), "", "")
	}
	if _, _, err := s2.create("one-more", "", ""); !errors.Is(err, errChatJobGlobalBusy) {
		t.Fatalf("want global cap, got %v", err)
	}
}

func TestChatJobStore_SameChatBusyAndRequestIDDedupeOrder(t *testing.T) {
	s, _ := newTestJobStore()
	j := mustCreate(t, s, "alice", "chat-1", "r1")
	_, _, err := s.create("alice", "chat-1", "r2")
	var busy *chatBusyError
	if !errors.As(err, &busy) || busy.jobID != j.id || busy.Error() == "" {
		t.Fatalf("want chat busy naming %s, got %v", j.id, err)
	}
	// The same request_id wins over the busy check: it is the same turn.
	got, isNew, err := s.create("alice", "chat-1", "r1")
	if err != nil || isNew || got != j {
		t.Errorf("dedupe: new=%v err=%v same=%v", isNew, err, got == j)
	}
	// Another user may use the same chat id string.
	mustCreate(t, s, "bob", "chat-1", "")
	// Not busy once finished.
	s.finish(j, chatJobOutcome{status: chatJobDone, result: &chatResponse{}})
	mustCreate(t, s, "alice", "chat-1", "")
}

func TestChatJobStore_FinishedPerOwnerCapEvictsOldestAndKeepsRunning(t *testing.T) {
	s, clk := newTestJobStore()
	running := mustCreate(t, s, "alice", "", "")
	var ids []string
	for i := 0; i < chatJobsMaxFinishedPerUser+3; i++ {
		clk.advance(time.Second)
		j := mustCreate(t, s, "alice", "", fmt.Sprintf("r%d", i))
		s.finish(j, chatJobOutcome{status: chatJobDone, result: &chatResponse{}})
		ids = append(ids, j.id)
	}
	clk.advance(time.Second)
	views := s.list("alice", "")
	finished := 0
	for _, v := range views {
		if v.status != chatJobRunning {
			finished++
		}
	}
	if finished != chatJobsMaxFinishedPerUser {
		t.Errorf("finished kept = %d, want %d", finished, chatJobsMaxFinishedPerUser)
	}
	if _, ok := s.get("alice", running.id); !ok {
		t.Error("running jobs are never evicted")
	}
	for _, old := range ids[:3] {
		if _, ok := s.get("alice", old); ok {
			t.Error("the oldest finished jobs must be evicted first")
		}
	}
	if _, ok := s.get("alice", ids[len(ids)-1]); !ok {
		t.Error("the newest finished job must be kept")
	}
	if len(s.byRequest) != chatJobsMaxFinishedPerUser {
		t.Errorf("request index must follow evictions: %d", len(s.byRequest))
	}
}

func TestChatJobStore_TotalCapEvictsOldestFinishedFirst(t *testing.T) {
	s, clk := newTestJobStore()
	// 500+ finished jobs spread over many owners so only the total cap bites.
	var oldest *chatJob
	for i := 0; i < chatJobsMaxTotal+10; i++ {
		clk.advance(time.Millisecond)
		j := mustCreate(t, s, fmt.Sprintf("owner-%d", i), "", "")
		s.finish(j, chatJobOutcome{status: chatJobDone, result: &chatResponse{}})
		if oldest == nil {
			oldest = j
		}
	}
	clk.advance(time.Millisecond)
	s.mu.Lock()
	s.sweepLocked(clk.now())
	n := len(s.jobs)
	_, oldestKept := s.jobs[oldest.id]
	s.mu.Unlock()
	if n > chatJobsMaxTotal {
		t.Errorf("store holds %d jobs, cap %d", n, chatJobsMaxTotal)
	}
	if oldestKept {
		t.Error("the oldest finished job must go first")
	}
}

func TestChatJobStore_CancelAndFinishIdempotence(t *testing.T) {
	s, _ := newTestJobStore()
	j := mustCreate(t, s, "alice", "", "")
	v, ok := s.requestCancel("alice", j.id)
	if !ok || v.status != chatJobCancelled || j.ctx.Err() == nil || !s.cancelWasRequested(j) {
		t.Fatalf("cancel: %+v ok=%v", v, ok)
	}
	if s.isRunning(j) {
		t.Error("cancelled job is not running")
	}
	// A late Chat result can't flip cancelled to done.
	if s.finish(j, chatJobOutcome{status: chatJobDone, result: &chatResponse{Answer: "late"}}) {
		t.Error("finish on a terminal job must be a no-op")
	}
	if v, _ := s.get("alice", j.id); v.status != chatJobCancelled || v.result != nil {
		t.Errorf("status flipped: %+v", v)
	}
	// Cancelling a done job leaves it as is.
	d := mustCreate(t, s, "alice", "", "")
	s.finish(d, chatJobOutcome{status: chatJobDone, result: &chatResponse{}})
	if v, _ := s.requestCancel("alice", d.id); v.status != chatJobDone || s.cancelWasRequested(d) {
		t.Errorf("cancel of a finished job must not change it: %+v", v)
	}
}

func TestChatJobView_Bodies(t *testing.T) {
	at := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	base := chatJobView{id: "j", chatID: "c", startedAt: at, finishedAt: at.Add(time.Minute), now: at.Add(90 * time.Second)}

	running := base
	running.status = chatJobRunning
	if b, ok := running.body().(chatJobRunningBody); !ok || b.ElapsedSeconds != 90 || b.FinishedAt != "" {
		t.Errorf("running: %+v", running.body())
	}
	done := base
	done.status, done.result = chatJobDone, &chatResponse{Answer: "a"}
	if b, ok := done.body().(chatJobDoneBody); !ok || b.Answer != "a" || b.FinishedAt == "" {
		t.Errorf("done: %+v", done.body())
	}
	failed := base
	failed.status, failed.fail = chatJobError, &chatJobFailure{statusCode: 502, fields: map[string]any{"error": "boom"}}
	m, ok := failed.body().(map[string]any)
	if !ok || m["status_code"] != 502 || m["error"] != "boom" || m["chat_id"] != "c" || m["finished_at"] == "" {
		t.Errorf("error: %+v", failed.body())
	}
	noChat := failed
	noChat.chatID = ""
	if m := noChat.body().(map[string]any); m["chat_id"] != nil {
		t.Errorf("no chat_id expected: %v", m)
	}
	cancelled := base
	cancelled.status = chatJobCancelled
	if b, ok := cancelled.body().(chatJobBase); !ok || b.Status != chatJobCancelled || b.FinishedAt == "" {
		t.Errorf("cancelled: %+v", cancelled.body())
	}
	if chatTime(time.Time{}) != "" {
		t.Error("zero time renders empty")
	}
}

func TestChatJobFailureFor(t *testing.T) {
	if f := chatJobFailureFor(errors.New("x")); f.statusCode != http.StatusBadGateway || f.fields["error"] != "x" {
		t.Errorf("%+v", f)
	}
}

func TestChatJobOwner(t *testing.T) {
	h := New(Config{})
	if _, ok := h.chatJobOwner(httptest.NewRequest(http.MethodGet, "/", nil)); ok {
		t.Error("no cookie means no owner")
	}
	bad := httptest.NewRequest(http.MethodGet, "/", nil)
	bad.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "not-a-session"})
	if _, ok := h.chatJobOwner(bad); ok {
		t.Error("an unknown session cookie means no owner")
	}
	// Session without a user id falls back to a hash of the cookie, and two
	// different cookies never share an owner key.
	store := newSessionStore()
	h = New(Config{Sessions: store})
	_ = store.CreateSession(context.Background(), "tok-a", time.Now().Add(time.Hour), domain.RoleAdmin, "")
	_ = store.CreateSession(context.Background(), "tok-b", time.Now().Add(time.Hour), domain.RoleAdmin, "")
	req := func(tok string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: tok})
		return r
	}
	a, okA := h.chatJobOwner(req("tok-a"))
	b, okB := h.chatJobOwner(req("tok-b"))
	if !okA || !okB || a == b || len(a) < 10 || a[:2] != "s:" || a == "s:tok-a" {
		t.Errorf("owner fallback: %q %q", a, b)
	}
	_ = store.CreateSession(context.Background(), "tok-u", time.Now().Add(time.Hour), domain.RoleUser, "u9")
	if o, ok := h.chatJobOwner(req("tok-u")); !ok || o != "u9" {
		t.Errorf("userID owner: %q %v", o, ok)
	}
}

// ctxCompleter returns after fn runs, handing it the turn context.
type ctxCompleter struct {
	fn func(ctx context.Context) (domain.ChatMessage, error)
}

func (c ctxCompleter) Complete(ctx context.Context, _ domain.ChatEndpoint, _ []domain.ChatMessage, _ []domain.ToolDef) (domain.ChatMessage, error) {
	return c.fn(ctx)
}

type fixedEndpointStore struct{ e domain.ChatEndpoint }

func (f fixedEndpointStore) GetChatEndpoint(context.Context) (domain.ChatEndpoint, error) {
	return f.e, nil
}
func (f fixedEndpointStore) SetChatEndpoint(context.Context, domain.ChatEndpoint) error { return nil }

func runJobDirect(t *testing.T, fn func(ctx context.Context) (domain.ChatMessage, error), prep func(j *chatJob)) chatJobView {
	t.Helper()
	svc := application.NewChatService(fixedEndpointStore{domain.ChatEndpoint{Enabled: true, Model: "m"}}, ctxCompleter{fn}, nil, nil, nil, nil, nil, application.VisionConfig{})
	h := New(Config{Chat: svc})
	j, _, err := h.chatJobs.create("alice", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if prep != nil {
		prep(j)
	}
	h.runChatJob(j, []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "hi"}}, application.ChatOptions{}, "alice", "", false)
	v, ok := h.chatJobs.get("alice", j.id)
	if !ok {
		t.Fatal("job vanished")
	}
	return v
}

func TestRunChatJob_TurnDeadlineIs504(t *testing.T) {
	v := runJobDirect(t, func(ctx context.Context) (domain.ChatMessage, error) {
		<-ctx.Done()
		return domain.ChatMessage{}, ctx.Err()
	}, func(j *chatJob) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
		j.ctx, j.cancel = ctx, cancel
	})
	if v.status != chatJobError || v.fail.statusCode != http.StatusGatewayTimeout || v.fail.fields["error"] != "chat turn exceeded the maximum run time" {
		t.Errorf("got %+v", v)
	}
}

func TestRunChatJob_CancelledContextWithoutErrorIsNotASuccess(t *testing.T) {
	// Chat returns a result even though the turn was cancelled (a partial
	// answer): that must not be reported as done.
	v := runJobDirect(t, func(ctx context.Context) (domain.ChatMessage, error) {
		return domain.ChatMessage{Role: domain.ChatRoleAssistant, Content: "partial"}, nil
	}, func(j *chatJob) { j.cancel() })
	if v.status != chatJobCancelled || v.result != nil {
		t.Errorf("got %+v", v)
	}
}

func TestRunChatJob_Success(t *testing.T) {
	v := runJobDirect(t, func(ctx context.Context) (domain.ChatMessage, error) {
		return domain.ChatMessage{Role: domain.ChatRoleAssistant, Content: "hello"}, nil
	}, nil)
	if v.status != chatJobDone || v.result.Answer != "hello" {
		t.Errorf("got %+v", v)
	}
}

func TestFinishInterruptedChatJob_LiveContextIsNotInterrupted(t *testing.T) {
	h := New(Config{})
	j, _, _ := h.chatJobs.create("alice", "", "")
	if h.finishInterruptedChatJob(j) {
		t.Error("a live job must not be finished")
	}
	j.cancel()
}

// The job handlers are always mounted behind requireAuthAPI; called directly
// (no session) they must still refuse rather than treat the caller as an owner.
func TestChatHandlers_RefuseWithoutASession(t *testing.T) {
	svc := application.NewChatService(fixedEndpointStore{domain.ChatEndpoint{Enabled: true, Model: "m"}}, ctxCompleter{func(context.Context) (domain.ChatMessage, error) {
		return domain.ChatMessage{}, errors.New("must not run")
	}}, nil, nil, nil, nil, nil, application.VisionConfig{})
	h := New(Config{Chat: svc})
	for name, call := range map[string]func(http.ResponseWriter, *http.Request){
		"post":    h.handleChat,
		"get":     h.handleChatJobGet,
		"delete":  h.handleChatJobDelete,
		"list":    h.handleChatJobList,
		"approve": h.handleChatJobApprove,
	} {
		method := http.MethodGet
		var body *strings.Reader = strings.NewReader("")
		switch name {
		case "post":
			method, body = http.MethodPost, strings.NewReader(`{"messages":[{"role":"user","content":"hi"}]}`)
		case "delete":
			method = http.MethodDelete
		case "approve":
			method, body = http.MethodPost, strings.NewReader(`{"approved":true}`)
		}
		rec := httptest.NewRecorder()
		call(rec, httptest.NewRequest(method, "/x", body))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: got %d", name, rec.Code)
		}
	}
}

func TestChatJobList_MethodNotAllowed(t *testing.T) {
	h := New(Config{})
	rec := httptest.NewRecorder()
	h.handleChatJobList(rec, httptest.NewRequest(http.MethodPost, "/chat/jobs", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("got %d", rec.Code)
	}
}

// TestChatJobStore_SetPartial_RunningJobIsVisibleViaGet proves setPartial's
// store write reaches both get() and view(), while the job is running.
func TestChatJobStore_SetPartial_RunningJobIsVisibleViaGet(t *testing.T) {
	s, _ := newTestJobStore()
	j := mustCreate(t, s, "alice", "", "")
	partial := &chatResponse{Answer: "ignored-field", ToolResults: []toolCallResultResponse{{ToolName: "t"}}}
	s.setPartial(j, partial)
	v, ok := s.get("alice", j.id)
	if !ok || v.status != chatJobRunning {
		t.Fatalf("job must still be running: %+v ok=%v", v, ok)
	}
	if v.partial != partial {
		t.Errorf("expected the exact partial pointer set, got %+v", v.partial)
	}
}

// TestChatJobStore_SetPartial_FinishedJobIsANoOp proves a late progress
// callback racing a finish/cancel can never resurrect a terminal job's
// displayed state (same still-running guard finishLocked already uses).
func TestChatJobStore_SetPartial_FinishedJobIsANoOp(t *testing.T) {
	s, _ := newTestJobStore()
	j := mustCreate(t, s, "alice", "", "")
	s.finish(j, chatJobOutcome{status: chatJobDone, result: &chatResponse{Answer: "final"}})
	s.setPartial(j, &chatResponse{Answer: "too-late"})
	v, ok := s.get("alice", j.id)
	if !ok || v.status != chatJobDone || v.partial != nil || v.result.Answer != "final" {
		t.Errorf("setPartial on a finished job must be a no-op, got %+v", v)
	}
}

// TestChatJobView_Body_RunningWithPartial extends TestChatJobView_Bodies'
// coverage of chatJobRunningBody: a stored partial's non-empty fields are
// rendered into the running job's own poll body, and a nil/empty partial
// renders exactly like today (no empty arrays, no token_usage key).
func TestChatJobView_Body_RunningWithPartial(t *testing.T) {
	at := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	base := chatJobView{id: "j", status: chatJobRunning, startedAt: at, now: at.Add(5 * time.Second)}

	none := base
	b, ok := none.body().(chatJobRunningBody)
	if !ok || len(b.ToolResults) != 0 || len(b.Thinking) != 0 || b.TokenUsage != nil {
		t.Errorf("no partial yet: expected everything omitted, got %+v", b)
	}

	withPartial := base
	withPartial.partial = &chatResponse{
		ToolResults: []toolCallResultResponse{{ToolName: "web_fetch", Output: "x"}},
		Thinking:    []thinkingBlockResponse{{Round: 1, Text: "thinking..."}},
		TokenUsage:  chatTokenUsageResponse{HistoryTokens: 42},
	}
	b, ok = withPartial.body().(chatJobRunningBody)
	if !ok || len(b.ToolResults) != 1 || b.ToolResults[0].ToolName != "web_fetch" ||
		len(b.Thinking) != 1 || b.Thinking[0].Text != "thinking..." ||
		b.TokenUsage == nil || b.TokenUsage.HistoryTokens != 42 {
		t.Errorf("with partial: got %+v", b)
	}

	emptyPartial := base
	emptyPartial.partial = &chatResponse{TokenUsage: chatTokenUsageResponse{}}
	b, ok = emptyPartial.body().(chatJobRunningBody)
	if !ok || len(b.ToolResults) != 0 || len(b.Thinking) != 0 || b.TokenUsage == nil {
		t.Errorf("empty-slice partial: tool_results/thinking stay omitted but token_usage (always present once a partial exists) is set, got %+v", b)
	}
}

// --- pending-approval store methods ---

func TestChatJobStore_SetPending_RunningJobIsVisibleViaGet(t *testing.T) {
	s, _ := newTestJobStore()
	j := mustCreate(t, s, "alice", "", "")
	ch := s.setPending(j, "srv", "confirm?")
	if ch == nil {
		t.Fatal("expected a non-nil channel for a running job")
	}
	v, ok := s.get("alice", j.id)
	if !ok || v.pending == nil || v.pending.serverName != "srv" || v.pending.message != "confirm?" {
		t.Fatalf("expected the pending approval visible via get, got %+v ok=%v", v, ok)
	}
}

func TestChatJobStore_SetPending_FinishedJobReturnsNilChannel(t *testing.T) {
	s, _ := newTestJobStore()
	j := mustCreate(t, s, "alice", "", "")
	s.finish(j, chatJobOutcome{status: chatJobDone, result: &chatResponse{}})
	if ch := s.setPending(j, "srv", "confirm?"); ch != nil {
		t.Error("expected a nil channel for a job that is no longer running")
	}
}

func TestChatJobStore_ResolvePending_DeliversAndClears(t *testing.T) {
	s, _ := newTestJobStore()
	j := mustCreate(t, s, "alice", "", "")
	ch := s.setPending(j, "srv", "confirm?")
	if err := s.resolvePending("alice", j.id, true); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	select {
	case got := <-ch:
		if !got {
			t.Error("expected the delivered decision to be true")
		}
	default:
		t.Fatal("expected a decision delivered on the channel")
	}
	v, _ := s.get("alice", j.id)
	if v.pending != nil {
		t.Error("expected the pending approval cleared after resolving")
	}
}

func TestChatJobStore_ResolvePending_NotFoundCases(t *testing.T) {
	s, _ := newTestJobStore()
	j := mustCreate(t, s, "alice", "", "")
	s.setPending(j, "srv", "confirm?")
	if err := s.resolvePending("alice", "unknown-id", true); !errors.Is(err, errChatJobNotFound) {
		t.Errorf("unknown id: got %v, want errChatJobNotFound", err)
	}
	if err := s.resolvePending("bob", j.id, true); !errors.Is(err, errChatJobNotFound) {
		t.Errorf("foreign owner: got %v, want errChatJobNotFound", err)
	}
}

func TestChatJobStore_ResolvePending_NoPendingToResolve(t *testing.T) {
	s, _ := newTestJobStore()
	j := mustCreate(t, s, "alice", "", "")
	if err := s.resolvePending("alice", j.id, true); !errors.Is(err, errChatJobNoPendingToResolve) {
		t.Errorf("got %v, want errChatJobNoPendingToResolve", err)
	}
	// Resolving twice: the second call finds nothing pending either.
	s.setPending(j, "srv", "confirm?")
	if err := s.resolvePending("alice", j.id, true); err != nil {
		t.Fatalf("unexpected error on first resolve: %v", err)
	}
	if err := s.resolvePending("alice", j.id, true); !errors.Is(err, errChatJobNoPendingToResolve) {
		t.Errorf("second resolve: got %v, want errChatJobNoPendingToResolve", err)
	}
}

func TestChatJobStore_ClearPendingIfCurrent_OnlyClearsItsOwnChannel(t *testing.T) {
	s, _ := newTestJobStore()
	j := mustCreate(t, s, "alice", "", "")
	ch1 := s.setPending(j, "srv1", "first?")
	// A stale reference to an already-superseded pending (e.g. a timeout
	// firing after a newer elicitation already replaced it) must not clobber
	// the current one.
	ch2 := s.setPending(j, "srv2", "second?")
	s.clearPendingIfCurrent(j, ch1)
	v, _ := s.get("alice", j.id)
	if v.pending == nil || v.pending.serverName != "srv2" {
		t.Fatalf("expected the current (second) pending untouched, got %+v", v.pending)
	}
	s.clearPendingIfCurrent(j, ch2)
	v, _ = s.get("alice", j.id)
	if v.pending != nil {
		t.Errorf("expected the current pending cleared, got %+v", v.pending)
	}
}

// TestRunChatJob_OnProgressReachesPartialWhileRunning proves runChatJob
// actually wires opts.OnProgress to chatJobStore.setPartial: a multi-round
// tool-calling turn (simulated by a completer whose first response carries
// a tool call and second is the final answer -- no real MCP session needed,
// since runToolCalls degrades a nil session to a per-call error result
// rather than panicking) must have its first round's tool result visible
// via the job store, WHILE THE JOB IS STILL RUNNING, before the turn's
// second completion call even returns.
func TestRunChatJob_OnProgressReachesPartialWhileRunning(t *testing.T) {
	var h *Handler
	var jobID string
	var sawPartialMidFlight bool
	calls := 0
	fn := func(ctx context.Context) (domain.ChatMessage, error) {
		calls++
		if calls == 1 {
			return domain.ChatMessage{Role: domain.ChatRoleAssistant, ToolCalls: []domain.ToolCall{
				{ID: "call_1", Name: "some_tool", Arguments: "{}"},
			}}, nil
		}
		// Second completion call: the first round's tool result must already
		// be visible in the store, and the job must still read as running
		// (runChatJob only calls finish after Chat returns).
		v, ok := h.chatJobs.get("alice", jobID)
		if ok && v.status == chatJobRunning && v.partial != nil && len(v.partial.ToolResults) == 1 {
			sawPartialMidFlight = true
		}
		return domain.ChatMessage{Role: domain.ChatRoleAssistant, Content: "final answer"}, nil
	}
	svc := application.NewChatService(fixedEndpointStore{domain.ChatEndpoint{Enabled: true, Model: "m"}}, ctxCompleter{fn}, nil, nil, nil, nil, nil, application.VisionConfig{})
	h = New(Config{Chat: svc})
	j, _, err := h.chatJobs.create("alice", "", "")
	if err != nil {
		t.Fatal(err)
	}
	jobID = j.id
	h.runChatJob(j, []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "hi"}}, application.ChatOptions{}, "alice", "", false)

	if !sawPartialMidFlight {
		t.Fatal("expected OnProgress's setPartial to make the first round's tool result visible before the turn finished")
	}
	v, ok := h.chatJobs.get("alice", j.id)
	if !ok || v.status != chatJobDone || v.result.Answer != "final answer" {
		t.Fatalf("expected the turn to finish normally afterwards: %+v ok=%v", v, ok)
	}
}

// --- POST /chat/jobs/{id}/approve: full end-to-end elicitation round trip ---
//
// chat_test.go's own fakeMCPToolProvider (package restapi_test) ignores the
// elicit func Open is handed entirely, so it can't exercise
// chatJobElicitFunc/handleChatJobApprove's real wait-for-a-human path. The
// small MCP fakes below actually call it, from inside a real (fake) tool
// call, same as a real MCP server's tool handler calling back into the
// elicitation handler mid CallTool.

// elicitMCPServerStore is a minimal ports.MCPServerStore fake -- just
// enough to make ChatService.Chat see one active server and call Open.
type elicitMCPServerStore struct{ servers []domain.MCPServer }

func (f *elicitMCPServerStore) ListMCPServers(context.Context) ([]domain.MCPServer, error) {
	return f.servers, nil
}
func (f *elicitMCPServerStore) CreateMCPServer(context.Context, domain.MCPServer) error { return nil }
func (f *elicitMCPServerStore) UpdateMCPServer(context.Context, domain.MCPServer) error { return nil }
func (f *elicitMCPServerStore) DeleteMCPServer(context.Context, string) error           { return nil }

// elicitSession is a ports.MCPSession whose one tool, when called, blocks on
// the elicit func Open was handed -- denied (or erroring) becomes the tool
// call's own error, approved becomes a plain text result, same shape
// mcpclient's real elicitationHandlerFor-driven round trip has.
type elicitSession struct {
	elicit              ports.ElicitFunc
	serverName, message string
}

func (s *elicitSession) CallTool(ctx context.Context, _, _ string) (string, error) {
	approved, err := s.elicit(ctx, s.serverName, s.message)
	if err != nil {
		return "", err
	}
	if !approved {
		return "", errors.New("user denied")
	}
	return "approved", nil
}
func (s *elicitSession) Close() {}

// elicitProvider is a minimal ports.MCPToolProvider fake exposing one tool,
// "confirm_action", backed by an elicitSession.
type elicitProvider struct{ serverName, message string }

func (p *elicitProvider) Open(_ context.Context, _ []domain.MCPServer, _ map[string]string, elicit ports.ElicitFunc) (ports.MCPSession, []domain.MCPTool) {
	return &elicitSession{elicit: elicit, serverName: p.serverName, message: p.message}, []domain.MCPTool{
		{Name: "confirm_action", InputSchema: json.RawMessage(`{"type":"object","properties":{}}`)},
	}
}

// toolThenFinalCompleter is a ports.ChatCompleter whose first call makes a
// tool call (triggering the elicitSession above) and whose second call (the
// follow-up round after the tool result) returns a plain final answer.
type toolThenFinalCompleter struct{ calls int }

func (c *toolThenFinalCompleter) Complete(context.Context, domain.ChatEndpoint, []domain.ChatMessage, []domain.ToolDef) (domain.ChatMessage, error) {
	c.calls++
	if c.calls == 1 {
		return domain.ChatMessage{Role: domain.ChatRoleAssistant, ToolCalls: []domain.ToolCall{
			{ID: "call_1", Name: "confirm_action", Arguments: "{}"},
		}}, nil
	}
	return domain.ChatMessage{Role: domain.ChatRoleAssistant, Content: "final answer"}, nil
}

// newElicitFixture builds a Handler whose single chat endpoint always routes
// through one active MCP server named serverName, whose one tool elicits
// message and blocks on the human's decision -- plus a logged-in session
// cookie to drive it through the real HTTP routes.
func newElicitFixture(t *testing.T, serverName, message string) (*Handler, *http.Cookie) {
	t.Helper()
	servers := &elicitMCPServerStore{servers: []domain.MCPServer{{ID: "s1", Name: serverName, Transport: "http", BaseURL: "http://example.invalid", Enabled: true}}}
	provider := &elicitProvider{serverName: serverName, message: message}
	svc := application.NewChatService(fixedEndpointStore{domain.ChatEndpoint{Enabled: true, Model: "m"}}, &toolThenFinalCompleter{},
		servers, provider, nil, nil, nil, application.VisionConfig{})
	store := newSessionStore()
	h := New(Config{Chat: svc, Sessions: store})
	tok := randomToken()
	if err := store.CreateSession(context.Background(), tok, time.Now().Add(time.Hour), domain.RoleAdmin, ""); err != nil {
		t.Fatal(err)
	}
	return h, &http.Cookie{Name: sessionCookieName, Value: tok}
}

// startElicitJob POSTs a turn that will elicit, returning its job id.
func startElicitJob(t *testing.T, h *Handler, cookie *http.Cookie) string {
	t.Helper()
	body := `{"messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(body))
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /chat: %d %s", rec.Code, rec.Body.String())
	}
	var accepted struct {
		JobID string `json:"job_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil || accepted.JobID == "" {
		t.Fatalf("bad 202 body %q", rec.Body.String())
	}
	return accepted.JobID
}

// waitPendingApproval polls GET /chat/jobs/{id} until pending_approval
// appears, returning its decoded body.
func waitPendingApproval(t *testing.T, h *Handler, cookie *http.Cookie, id string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		req := httptest.NewRequest(http.MethodGet, "/chat/jobs/"+id, nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.RoutesSearch().ServeHTTP(rec, req)
		var job map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &job)
		if job["pending_approval"] != nil {
			return job
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %s never reached pending_approval, last body %v", id, job)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func approveJob(h *Handler, cookie *http.Cookie, id string, approved bool) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]any{"approved": approved})
	req := httptest.NewRequest(http.MethodPost, "/chat/jobs/"+id+"/approve", bytes.NewReader(body))
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	return rec
}

func waitJobStatus(t *testing.T, h *Handler, cookie *http.Cookie, id, want string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		req := httptest.NewRequest(http.MethodGet, "/chat/jobs/"+id, nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.RoutesSearch().ServeHTTP(rec, req)
		var job map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &job)
		if job["status"] == want {
			return job
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %s stuck at %v, want %s", id, job["status"], want)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestChatJobApprove_ApprovedFlowsThroughToTheToolResult(t *testing.T) {
	h, cookie := newElicitFixture(t, "my-server", "please confirm the action")
	id := startElicitJob(t, h, cookie)
	pending := waitPendingApproval(t, h, cookie, id)
	pa, ok := pending["pending_approval"].(map[string]any)
	if !ok || pa["server_name"] != "my-server" || pa["message"] != "please confirm the action" {
		t.Fatalf("pending_approval = %v", pending["pending_approval"])
	}

	rec := approveJob(h, cookie, id, true)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != http.StatusOK || body["job_id"] != id || body["approved"] != true {
		t.Fatalf("approve: %d %v", rec.Code, body)
	}

	job := waitJobStatus(t, h, cookie, id, chatJobDone)
	if job["answer"] != "final answer" {
		t.Fatalf("job = %v", job)
	}
	results, ok := job["tool_results"].([]any)
	if !ok || len(results) != 1 {
		t.Fatalf("tool_results = %v", job["tool_results"])
	}
	tr := results[0].(map[string]any)
	if tr["output"] != "approved" || tr["err"] != nil {
		t.Errorf("tool result = %v", tr)
	}
	if job["pending_approval"] != nil {
		t.Errorf("a done job must not carry pending_approval: %v", job)
	}
}

func TestChatJobApprove_DeniedSurfacesAsAToolError(t *testing.T) {
	h, cookie := newElicitFixture(t, "my-server", "please confirm")
	id := startElicitJob(t, h, cookie)
	waitPendingApproval(t, h, cookie, id)

	rec := approveJob(h, cookie, id, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", rec.Code, rec.Body.String())
	}

	job := waitJobStatus(t, h, cookie, id, chatJobDone)
	results := job["tool_results"].([]any)
	tr := results[0].(map[string]any)
	if !strings.Contains(fmt.Sprint(tr["err"]), "user denied") {
		t.Errorf("tool result = %v", tr)
	}
}

func TestChatJobApprove_UnknownAndForeignJobAre404(t *testing.T) {
	h, cookie := newElicitFixture(t, "srv", "msg")
	id := startElicitJob(t, h, cookie)
	waitPendingApproval(t, h, cookie, id)

	if rec := approveJob(h, cookie, "nope", true); rec.Code != http.StatusNotFound {
		t.Errorf("unknown id: got %d %s", rec.Code, rec.Body.String())
	}

	store := h.sessions
	bobTok := randomToken()
	if err := store.CreateSession(context.Background(), bobTok, time.Now().Add(time.Hour), domain.RoleAdmin, ""); err != nil {
		t.Fatal(err)
	}
	bobCookie := &http.Cookie{Name: sessionCookieName, Value: bobTok}
	if rec := approveJob(h, bobCookie, id, true); rec.Code != http.StatusNotFound {
		t.Errorf("foreign job: got %d %s", rec.Code, rec.Body.String())
	}
	if rec := approveJob(h, nil, id, true); rec.Code != http.StatusUnauthorized {
		t.Errorf("anonymous: got %d %s", rec.Code, rec.Body.String())
	}

	// The real pending approval is untouched by any of the above.
	rec := approveJob(h, cookie, id, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("the owner's own approve must still work afterwards: %d %s", rec.Code, rec.Body.String())
	}
	waitJobStatus(t, h, cookie, id, chatJobDone)
}

func TestChatJobApprove_NoPendingToResolveIs409(t *testing.T) {
	h, cookie := newElicitFixture(t, "srv", "msg")

	// A running job that never elicits at all has nothing pending, ever.
	// Built directly against the store (no real background goroutine
	// attached) rather than racing a real turn's own background goroutine
	// to see whether it started eliciting yet -- that race is exactly what a
	// *second* resolve (below) legitimately depends on timing for, which
	// this plain case must not.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(cookie)
	owner, ok := h.chatJobOwner(req)
	if !ok {
		t.Fatal("expected an owner for the cookie")
	}
	neverElicits, _, err := h.chatJobs.create(owner, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer neverElicits.cancel()
	rec := approveJob(h, cookie, neverElicits.id, true)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), errChatJobNoPendingToResolve.Error()) {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}

	// Resolving a SECOND time, after it legitimately WAS pending and got
	// resolved, is also a 409 -- not resurrected, not a crash.
	id := startElicitJob(t, h, cookie)
	waitPendingApproval(t, h, cookie, id)
	if rec := approveJob(h, cookie, id, true); rec.Code != http.StatusOK {
		t.Fatalf("first real approve: %d %s", rec.Code, rec.Body.String())
	}
	waitJobStatus(t, h, cookie, id, chatJobDone)
	if rec := approveJob(h, cookie, id, true); rec.Code != http.StatusConflict {
		t.Errorf("approving a done job: got %d %s", rec.Code, rec.Body.String())
	}
}

// TestChatJobApprove_TimesOutAndAutoDenies proves chatJobElicitFunc's own
// timeout path: shrinking chatElicitTimeout makes the pending approval
// auto-deny itself with nobody ever calling POST .../approve, surfacing as
// the tool call's own error and the turn finishing normally (done), not
// stuck or errored as a whole.
func TestChatJobApprove_TimesOutAndAutoDenies(t *testing.T) {
	old := chatElicitTimeout
	chatElicitTimeout = 20 * time.Millisecond
	defer func() { chatElicitTimeout = old }()

	h, cookie := newElicitFixture(t, "srv", "msg")
	id := startElicitJob(t, h, cookie)
	waitPendingApproval(t, h, cookie, id)

	job := waitJobStatus(t, h, cookie, id, chatJobDone)
	results := job["tool_results"].([]any)
	tr := results[0].(map[string]any)
	if !strings.Contains(fmt.Sprint(tr["err"]), "timed out waiting for human approval") {
		t.Errorf("tool result = %v", tr)
	}
	// The pending approval is cleared once timed out -- a late POST .../approve
	// finds nothing to resolve.
	if rec := approveJob(h, cookie, id, true); rec.Code != http.StatusConflict {
		t.Errorf("late approve after timeout: got %d %s", rec.Code, rec.Body.String())
	}
}

// TestChatJobApprove_CancelDuringElicitationInterruptsCleanly proves DELETE
// /chat/jobs/{id} while a tool call is blocked waiting for a human decision
// unblocks it (via job.ctx.Done(), chatJobElicitFunc's third select case)
// and the turn still ends up cancelled overall -- not stuck forever, not
// misreported as done.
func TestChatJobApprove_CancelDuringElicitationInterruptsCleanly(t *testing.T) {
	h, cookie := newElicitFixture(t, "srv", "msg")
	id := startElicitJob(t, h, cookie)
	waitPendingApproval(t, h, cookie, id)

	req := httptest.NewRequest(http.MethodDelete, "/chat/jobs/"+id, nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE: %d %s", rec.Code, rec.Body.String())
	}

	job := waitJobStatus(t, h, cookie, id, chatJobCancelled)
	if job["pending_approval"] != nil {
		t.Errorf("a cancelled job must not carry pending_approval: %v", job)
	}
}

// TestChatJobApprove_MalformedBodyIs400 proves a non-JSON body is rejected
// by decodeJSON's own standard "invalid JSON body" 400, same as every other
// JSON-bodied endpoint in this file -- before resolvePending is even
// reached.
func TestChatJobApprove_MalformedBodyIs400(t *testing.T) {
	h, cookie := newElicitFixture(t, "srv", "msg")
	id := startElicitJob(t, h, cookie)
	waitPendingApproval(t, h, cookie, id)

	req := httptest.NewRequest(http.MethodPost, "/chat/jobs/"+id+"/approve", strings.NewReader("{not valid json"))
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}

	// Drain the still-pending turn so no background goroutine leaks past
	// this test (see the data-race-via-dangling-goroutine lesson in the
	// other tests in this file).
	if rec := approveJob(h, cookie, id, true); rec.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", rec.Code, rec.Body.String())
	}
	waitJobStatus(t, h, cookie, id, chatJobDone)
}

// TestChatJobElicitFunc_JobNoLongerRunningFailsImmediately white-box tests
// chatJobElicitFunc's own nil-channel guard: a job already in a terminal
// state when elicitation would start (e.g. force-finished by the sweep,
// or finished by some other path, right as a tool call began eliciting)
// fails the elicitation at once rather than blocking on a channel nobody
// will ever write to.
func TestChatJobElicitFunc_JobNoLongerRunningFailsImmediately(t *testing.T) {
	h := New(Config{})
	j, _, err := h.chatJobs.create("alice", "", "")
	if err != nil {
		t.Fatal(err)
	}
	h.chatJobs.finish(j, chatJobOutcome{status: chatJobDone, result: &chatResponse{}})

	approved, err := h.chatJobElicitFunc(j)(context.Background(), "srv", "msg")
	if approved || err == nil || !strings.Contains(err.Error(), "no longer running") {
		t.Errorf("got approved=%v err=%v", approved, err)
	}
}

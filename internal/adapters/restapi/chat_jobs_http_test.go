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

// gatedCompleter is a ports.ChatCompleter whose calls block until released
// (or their context ends), recording what each call saw -- the knob the job
// tests need to hold a turn "running".
type gatedCompleter struct {
	mu      sync.Mutex
	started chan struct{}
	release chan struct{}
	answer  string
	// reasoning, when set, is returned as the message's split-out thinking.
	reasoning string
	err       error
	panicWith any
	calls     int
	endpoints []domain.ChatEndpoint
	// ctxErrAtFinish is the turn context's error observed when a released
	// call returned: nil proves the turn context survived the request's.
	ctxErrAtFinish []error
	ctxCancelled   chan struct{}
}

func newGatedCompleter(answer string) *gatedCompleter {
	return &gatedCompleter{
		started: make(chan struct{}, 64), release: make(chan struct{}), answer: answer,
		ctxCancelled: make(chan struct{}, 64),
	}
}

func (g *gatedCompleter) Complete(ctx context.Context, e domain.ChatEndpoint, _ []domain.ChatMessage, _ []domain.ToolDef) (domain.ChatMessage, error) {
	g.mu.Lock()
	g.calls++
	g.endpoints = append(g.endpoints, e)
	panicWith, err := g.panicWith, g.err
	g.mu.Unlock()
	g.started <- struct{}{}
	if panicWith != nil {
		panic(panicWith)
	}
	select {
	case <-g.release:
	case <-ctx.Done():
		g.ctxCancelled <- struct{}{}
		return domain.ChatMessage{}, ctx.Err()
	}
	g.mu.Lock()
	g.ctxErrAtFinish = append(g.ctxErrAtFinish, ctx.Err())
	g.mu.Unlock()
	if err != nil {
		return domain.ChatMessage{}, err
	}
	return domain.ChatMessage{Role: domain.ChatRoleAssistant, Content: g.answer, Reasoning: g.reasoning}, nil
}

func (g *gatedCompleter) waitStarted(t *testing.T) {
	t.Helper()
	select {
	case <-g.started:
	case <-time.After(5 * time.Second):
		t.Fatal("completion never started")
	}
}

func (g *gatedCompleter) lastEndpoint() domain.ChatEndpoint {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.endpoints[len(g.endpoints)-1]
}

func (g *gatedCompleter) callCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls
}

// jobsFixture is a Handler with two signed-in users, alice (owner of the
// pinned chat "chat-a") and bob, plus the admin account.
type jobsFixture struct {
	h     *restapi.Handler
	alice *http.Cookie
	bob   *http.Cookie
	chats *fakeChatStore
	comp  *gatedCompleter
}

func newJobsFixture(t *testing.T, endpoint domain.ChatEndpoint, comp *gatedCompleter, svcSetup func(*application.ChatService), chatModels ports.ChatModelStore) *jobsFixture {
	t.Helper()
	endpoint.Enabled = true
	svc := application.NewChatService(&fakeChatEndpointStore{endpoint: endpoint}, comp, nil, nil, nil, nil, chatModels, application.VisionConfig{})
	if svcSetup != nil {
		svcSetup(svc)
	}
	users := &fakeUserStore{users: []domain.User{newTestUser("u1", "alice"), newTestUser("u2", "bob")}}
	chats := &fakeChatStore{byOwner: map[string][]domain.PersistedChat{
		"u1": {{ID: "chat-a", OwnerUserID: "u1", Title: "A", History: []domain.ChatMessage{
			{Role: domain.ChatRoleUser, Content: "earlier"}, {Role: domain.ChatRoleAssistant, Content: "earlier answer"},
		}}},
		"u2": {{ID: "chat-b", OwnerUserID: "u2", Title: "B"}},
	}}
	h := restapi.New(restapi.Config{Search: &fakeSearch{}, Chat: svc, Users: users, Chats: chats})
	f := &jobsFixture{h: h, chats: chats, comp: comp}
	f.alice = loginAs(t, h, "alice")
	f.bob = loginAs(t, h, "bob")
	return f
}

func loginAs(t *testing.T, h *restapi.Handler, username string) *http.Cookie {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"username": username, "password": testUserPassword})
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/login", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("login %s: %d %s", username, rec.Code, rec.Body.String())
	}
	return rec.Result().Cookies()[0]
}

func (f *jobsFixture) do(t *testing.T, cookie *http.Cookie, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rdr *bytes.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(data)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rdr)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	f.h.RoutesSearch().ServeHTTP(rec, req)
	return rec
}

func userMsgs(texts ...string) []map[string]string {
	out := make([]map[string]string, len(texts))
	for i, text := range texts {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		out[i] = map[string]string{"role": role, "content": text}
	}
	return out
}

// start POSTs a turn and returns its job id, requiring 202.
func (f *jobsFixture) start(t *testing.T, cookie *http.Cookie, body map[string]any) string {
	t.Helper()
	rec := f.do(t, cookie, http.MethodPost, "/chat", body)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /chat: %d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		JobID string `json:"job_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.JobID == "" {
		t.Fatalf("bad 202 body %q", rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); loc != "/chat/jobs/"+resp.JobID {
		t.Errorf("Location = %q", loc)
	}
	return resp.JobID
}

func (f *jobsFixture) job(t *testing.T, cookie *http.Cookie, id string) (int, map[string]any) {
	t.Helper()
	rec := f.do(t, cookie, http.MethodGet, "/chat/jobs/"+id, nil)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

// waitStatus polls until the job reaches want.
func (f *jobsFixture) waitStatus(t *testing.T, cookie *http.Cookie, id, want string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		code, job := f.job(t, cookie, id)
		if code != http.StatusOK {
			t.Fatalf("GET job: %d", code)
		}
		if job["status"] == want {
			return job
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %s stuck at %v, want %s", id, job["status"], want)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func oneUserMessage() map[string]any {
	return map[string]any{"messages": userMsgs("hi")}
}

func TestChatJobs_AcceptedThenDoneWithChatResponseFields(t *testing.T) {
	comp := newGatedCompleter("the answer")
	close(comp.release)
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m", MaxContextTokens: 100}, comp, nil, nil)
	rec := f.do(t, f.alice, http.MethodPost, "/chat", oneUserMessage())
	if rec.Code != http.StatusAccepted {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("202 must be no-store, got %q", rec.Header().Get("Cache-Control"))
	}
	var accepted map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &accepted)
	if accepted["status"] != "running" || len(accepted["job_id"].(string)) != 43 {
		t.Errorf("unexpected 202 body: %v", accepted)
	}
	if _, has := accepted["chat_id"]; has {
		t.Errorf("no chat_id without an owned pinned chat: %v", accepted)
	}
	job := f.waitStatus(t, f.alice, accepted["job_id"].(string), "done")
	if job["answer"] != "the answer" || job["started_at"] == nil || job["finished_at"] == nil {
		t.Errorf("unexpected done body: %v", job)
	}
	usage, ok := job["token_usage"].(map[string]any)
	if !ok || usage["max_context_tokens"] != float64(100) {
		t.Errorf("token_usage must be flattened into the done body: %v", job)
	}
	if _, has := job["elapsed_seconds"]; has {
		t.Errorf("a finished job has no elapsed_seconds: %v", job)
	}
	if _, has := job["error"]; has {
		t.Errorf("unexpected error key: %v", job)
	}
}

func TestChatJobs_RunningBodyAndNoStore(t *testing.T) {
	comp := newGatedCompleter("x")
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, nil, nil)
	id := f.start(t, f.alice, oneUserMessage())
	comp.waitStarted(t)
	rec := f.do(t, f.alice, http.MethodGet, "/chat/jobs/"+id, nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("got %d, cache-control %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	var job map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &job)
	if job["status"] != "running" || job["job_id"] != id || job["started_at"] == nil {
		t.Errorf("unexpected running body: %v", job)
	}
	if _, has := job["elapsed_seconds"]; !has {
		t.Errorf("running body needs elapsed_seconds: %v", job)
	}
	for _, k := range []string{"finished_at", "answer", "error"} {
		if _, has := job[k]; has {
			t.Errorf("running body must not carry %s: %v", k, job)
		}
	}
	close(comp.release)
	f.waitStatus(t, f.alice, id, "done")
}

func TestChatJobs_ForeignUnknownAndUnauthenticatedAre404Or401(t *testing.T) {
	comp := newGatedCompleter("x")
	close(comp.release)
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, nil, nil)
	id := f.start(t, f.alice, oneUserMessage())
	f.waitStatus(t, f.alice, id, "done")

	for _, c := range []struct {
		name, method, path string
		cookie             *http.Cookie
		want               int
	}{
		{"bob GET alice's job", http.MethodGet, "/chat/jobs/" + id, f.bob, http.StatusNotFound},
		{"bob DELETE alice's job", http.MethodDelete, "/chat/jobs/" + id, f.bob, http.StatusNotFound},
		{"unknown GET", http.MethodGet, "/chat/jobs/nope", f.alice, http.StatusNotFound},
		{"unknown DELETE", http.MethodDelete, "/chat/jobs/nope", f.alice, http.StatusNotFound},
		{"anonymous GET", http.MethodGet, "/chat/jobs/" + id, nil, http.StatusUnauthorized},
		{"anonymous DELETE", http.MethodDelete, "/chat/jobs/" + id, nil, http.StatusUnauthorized},
		{"anonymous list", http.MethodGet, "/chat/jobs", nil, http.StatusUnauthorized},
		{"anonymous POST", http.MethodPost, "/chat", nil, http.StatusUnauthorized},
		{"anonymous options", http.MethodGet, "/chat/options", nil, http.StatusUnauthorized},
		// Like GET /chat, a method no pattern serves falls through to the "/" catch-all.
		{"POST on a job falls through to the catch-all", http.MethodPost, "/chat/jobs/" + id, f.alice, http.StatusNotFound},
		{"POST on the list is not allowed", http.MethodPost, "/chat/jobs", f.alice, http.StatusMethodNotAllowed},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := f.do(t, c.cookie, c.method, c.path, nil)
			if rec.Code != c.want {
				t.Errorf("got %d %s, want %d", rec.Code, rec.Body.String(), c.want)
			}
			if c.want == http.StatusNotFound && c.method != http.MethodPost && strings.TrimSpace(rec.Body.String()) != "chat job not found" {
				t.Errorf("404 body %q", rec.Body.String())
			}
		})
	}
	// Alice's job is untouched by bob's DELETE.
	if _, job := f.job(t, f.alice, id); job["status"] != "done" {
		t.Errorf("foreign DELETE must not change the job: %v", job)
	}
}

func TestChatJobs_DeleteCancelsRunningTurnAndUpstream(t *testing.T) {
	comp := newGatedCompleter("never")
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, nil, nil)
	id := f.start(t, f.alice, map[string]any{"messages": userMsgs("hi"), "chat_id": "chat-a"})
	comp.waitStarted(t)

	rec := f.do(t, f.alice, http.MethodDelete, "/chat/jobs/"+id, nil)
	var del map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &del)
	if rec.Code != http.StatusOK || del["status"] != "cancelled" || del["job_id"] != id {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	// The upstream completion's context is cancelled.
	select {
	case <-comp.ctxCancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("DELETE must cancel the in-flight completion's context")
	}
	_, job := f.job(t, f.alice, id)
	if job["status"] != "cancelled" || job["finished_at"] == nil {
		t.Errorf("unexpected cancelled body: %v", job)
	}
	for _, k := range []string{"answer", "error", "status_code"} {
		if _, has := job[k]; has {
			t.Errorf("cancelled body must not carry %s: %v", k, job)
		}
	}
	// Even after the goroutine unwinds the job stays cancelled, and the
	// assistant message is never appended.
	time.Sleep(50 * time.Millisecond)
	if _, job := f.job(t, f.alice, id); job["status"] != "cancelled" {
		t.Errorf("cancelled must be final: %v", job)
	}
	if h := f.chats.history("u1", "chat-a"); len(h) != 1 || h[0].Content != "hi" {
		t.Errorf("a cancelled turn leaves just the user message saved, got %+v", h)
	}
	// DELETE again is idempotent.
	rec = f.do(t, f.alice, http.MethodDelete, "/chat/jobs/"+id, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"cancelled"`) {
		t.Errorf("repeat DELETE: %d %s", rec.Code, rec.Body.String())
	}
}

func TestChatJobs_DeleteOnFinishedJobKeepsItsStatus(t *testing.T) {
	comp := newGatedCompleter("done!")
	close(comp.release)
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, nil, nil)
	id := f.start(t, f.alice, oneUserMessage())
	f.waitStatus(t, f.alice, id, "done")
	rec := f.do(t, f.alice, http.MethodDelete, "/chat/jobs/"+id, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"done"`) {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	if _, job := f.job(t, f.alice, id); job["status"] != "done" || job["answer"] != "done!" {
		t.Errorf("DELETE must not remove or alter a finished job: %v", job)
	}
}

// The turn runs on a context detached from the request: a cancelled request
// (client gone) must not cancel the job.
func TestChatJobs_TurnSurvivesRequestContextCancel(t *testing.T) {
	comp := newGatedCompleter("still here")
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	data, _ := json.Marshal(oneUserMessage())
	req := httptest.NewRequest(http.MethodPost, "/chat", bytes.NewReader(data)).WithContext(ctx)
	req.AddCookie(f.alice)
	rec := httptest.NewRecorder()
	f.h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	var accepted struct {
		JobID string `json:"job_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &accepted)
	comp.waitStarted(t)
	cancel() // the client disconnects mid-turn
	time.Sleep(30 * time.Millisecond)
	close(comp.release)
	job := f.waitStatus(t, f.alice, accepted.JobID, "done")
	if job["answer"] != "still here" {
		t.Errorf("unexpected: %v", job)
	}
	comp.mu.Lock()
	defer comp.mu.Unlock()
	if len(comp.ctxErrAtFinish) != 1 || comp.ctxErrAtFinish[0] != nil {
		t.Errorf("the turn context must not be cancelled by the request's: %v", comp.ctxErrAtFinish)
	}
}

func TestChatJobs_PerUserCapAndRetryAfter(t *testing.T) {
	comp := newGatedCompleter("x")
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, nil, nil)
	var ids []string
	for i := 0; i < 3; i++ {
		ids = append(ids, f.start(t, f.alice, oneUserMessage()))
		comp.waitStarted(t)
	}
	rec := f.do(t, f.alice, http.MethodPost, "/chat", oneUserMessage())
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "5" ||
		!strings.Contains(rec.Body.String(), "too many chat turns in progress (max 3 per user); wait for one to finish or stop it") {
		t.Fatalf("got %d %q retry-after %q", rec.Code, rec.Body.String(), rec.Header().Get("Retry-After"))
	}
	if comp.callCount() != 3 {
		t.Errorf("a rejected turn must never reach the model, calls=%d", comp.callCount())
	}
	// Another user is not affected by alice's cap.
	f.start(t, f.bob, oneUserMessage())
	// Cancelling one frees a slot.
	f.do(t, f.alice, http.MethodDelete, "/chat/jobs/"+ids[0], nil)
	f.start(t, f.alice, oneUserMessage())
	close(comp.release)
}

func TestChatJobs_ChatBusy409ForSamePinnedChat(t *testing.T) {
	comp := newGatedCompleter("x")
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, nil, nil)
	id := f.start(t, f.alice, map[string]any{"messages": userMsgs("hi"), "chat_id": "chat-a"})
	comp.waitStarted(t)
	rec := f.do(t, f.alice, http.MethodPost, "/chat", map[string]any{"messages": userMsgs("again"), "chat_id": "chat-a"})
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != http.StatusConflict || body["error"] != "chat_busy" || body["job_id"] != id {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	// An unpinned turn is not blocked by it.
	f.start(t, f.alice, oneUserMessage())
	close(comp.release)
	f.waitStatus(t, f.alice, id, "done")
	// After it finished, the chat is free again.
	f.start(t, f.alice, map[string]any{"messages": userMsgs("hi", "x", "again"), "chat_id": "chat-a"})
}

func TestChatJobs_RequestIDDeduplicates(t *testing.T) {
	comp := newGatedCompleter("x")
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, nil, nil)
	body := map[string]any{"messages": userMsgs("hi"), "request_id": "req_1-A"}
	id1 := f.start(t, f.alice, body)
	comp.waitStarted(t)
	id2 := f.start(t, f.alice, body)
	if id1 != id2 {
		t.Errorf("same request_id must return the same job: %s vs %s", id1, id2)
	}
	// Same key from another user is a different job.
	if f.start(t, f.bob, body) == id1 {
		t.Error("request_id must be scoped to the owner")
	}
	close(comp.release)
	f.waitStatus(t, f.alice, id1, "done")
	// Still deduplicated after it finished (within the TTL).
	if id4 := f.start(t, f.alice, body); id4 != id1 {
		t.Errorf("finished job must still dedupe: %s vs %s", id4, id1)
	}
	if got := comp.callCount(); got != 2 {
		t.Errorf("one completion for alice's two POSTs plus one for bob, got %d", got)
	}
}

func TestChatJobs_ValidationIs400(t *testing.T) {
	comp := newGatedCompleter("x")
	close(comp.release)
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, nil, nil)
	long := strings.Repeat("a", 65)
	cases := []struct {
		name string
		body map[string]any
		want string
	}{
		{"empty messages", map[string]any{"messages": []any{}}, "messages must not be empty"},
		{"temperature", map[string]any{"messages": userMsgs("hi"), "sampling": map[string]any{"temperature": 2.5}}, "sampling: temperature must be between 0 and 2"},
		{"top_p", map[string]any{"messages": userMsgs("hi"), "sampling": map[string]any{"top_p": 0}}, "sampling: top_p must be greater than 0 and at most 1"},
		{"top_k", map[string]any{"messages": userMsgs("hi"), "sampling": map[string]any{"top_k": -1}}, "sampling: top_k must not be negative"},
		{"max_tokens uses the wire name", map[string]any{"messages": userMsgs("hi"), "sampling": map[string]any{"max_tokens": 0}}, "sampling: max_tokens must be greater than 0"},
		{"request_id charset", map[string]any{"messages": userMsgs("hi"), "request_id": "a b"}, "request_id may only contain"},
		{"request_id length", map[string]any{"messages": userMsgs("hi"), "request_id": long}, "request_id too long"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := f.do(t, f.alice, http.MethodPost, "/chat", c.body)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), c.want) {
				t.Errorf("got %d %q, want 400 %q", rec.Code, rec.Body.String(), c.want)
			}
		})
	}
	// Boundary values are accepted.
	ok := map[string]any{"messages": userMsgs("hi"), "sampling": map[string]any{"temperature": 0, "top_p": 1, "top_k": 0, "max_tokens": 1}, "request_id": strings.Repeat("a", 64)}
	if rec := f.do(t, f.alice, http.MethodPost, "/chat", ok); rec.Code != http.StatusAccepted {
		t.Errorf("boundary values must be accepted: %d %s", rec.Code, rec.Body.String())
	}
}

func TestChatJobs_ThinkingAndSamplingReachTheCompleter(t *testing.T) {
	comp := newGatedCompleter("x")
	close(comp.release)
	models := &fakeChatModelStore{models: []domain.ChatModel{{
		ID: "think", Name: "T", Model: "think-up", Enabled: true, ThinkingSupported: true, ThinkingDefault: true,
		Sampling: domain.ChatSampling{Temperature: fptrT(0.7), MaxOutputTokens: iptrT(1000)},
	}}}
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, func(svc *application.ChatService) {
		svc.SetActiveChatModelStore(&fakeActiveChatModelStore{rec: domain.ActiveChatModel{ModelID: "think"}})
	}, models)
	id := f.start(t, f.alice, map[string]any{
		"messages": userMsgs("hi"), "thinking": false,
		"sampling": map[string]any{"top_k": 5, "max_tokens": 5000},
	})
	f.waitStatus(t, f.alice, id, "done")
	e := comp.lastEndpoint()
	if e.EnableThinking == nil || *e.EnableThinking {
		t.Errorf("thinking=false must reach the endpoint as an explicit false: %v", e.EnableThinking)
	}
	if *e.Sampling.Temperature != 0.7 || *e.Sampling.TopK != 5 || *e.Sampling.MaxOutputTokens != 1000 {
		t.Errorf("want model temp 0.7, request top_k 5, max_tokens clamped to 1000: %+v", e.Sampling)
	}
	// Absent -> the model's default (true).
	id = f.start(t, f.alice, oneUserMessage())
	f.waitStatus(t, f.alice, id, "done")
	if e := comp.lastEndpoint(); e.EnableThinking == nil || !*e.EnableThinking {
		t.Errorf("default thinking must apply: %v", e.EnableThinking)
	}
}

func TestChatJobs_ThinkingIgnoredForUnsupportedModel(t *testing.T) {
	comp := newGatedCompleter("x")
	close(comp.release)
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, nil, nil)
	id := f.start(t, f.alice, map[string]any{"messages": userMsgs("hi"), "thinking": true})
	f.waitStatus(t, f.alice, id, "done")
	if e := comp.lastEndpoint(); e.EnableThinking != nil {
		t.Errorf("an unsupported model must never be sent the field: %v", *e.EnableThinking)
	}
}

func TestChatJobs_PreflightAnswersSynchronously(t *testing.T) {
	t.Run("endpoint disabled is a text 503", func(t *testing.T) {
		comp := newGatedCompleter("x")
		svc := application.NewChatService(&fakeChatEndpointStore{endpoint: domain.ChatEndpoint{Enabled: false}}, comp, nil, nil, nil, nil, nil, application.VisionConfig{})
		h, cookie := chatAuthedHandler(t, svc)
		rec := postChatRaw(t, h, cookie, oneUserMessage())
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "not configured") {
			t.Errorf("got %d %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("endpoint store error is a 502", func(t *testing.T) {
		svc := application.NewChatService(&fakeChatEndpointStore{getErr: errors.New("db down")}, newGatedCompleter("x"), nil, nil, nil, nil, nil, application.VisionConfig{})
		h, cookie := chatAuthedHandler(t, svc)
		rec := postChatRaw(t, h, cookie, oneUserMessage())
		if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "db down") {
			t.Errorf("got %d %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("model switch in progress is the gpu_mode_unavailable JSON", func(t *testing.T) {
		comp := newGatedCompleter("x")
		svc := application.NewChatService(&fakeChatEndpointStore{endpoint: domain.ChatEndpoint{Enabled: true, Model: "m"}}, comp, nil, nil, nil, nil, &fakeChatModelStore{}, application.VisionConfig{})
		svc.SetActiveChatModelStore(&fakeActiveChatModelStore{rec: domain.ActiveChatModel{SwitchingSince: time.Now()}})
		svc.SetChatModelEnsurer(fakeEnsurer{})
		h, cookie := chatAuthedHandler(t, svc)
		rec := postChatRaw(t, h, cookie, oneUserMessage())
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code != http.StatusServiceUnavailable || body["error"] != "gpu_mode_unavailable" || body["mode"] != "chat" || body["in_progress"] != true {
			t.Errorf("got %d %s", rec.Code, rec.Body.String())
		}
		if comp.callCount() != 0 {
			t.Error("no job may start")
		}
	})
}

// runChatJobErrorShapeCase drives one TestChatJobs_ErrorShapes table row: starts
// a chat job that fails with the case's ensurer error, waits for it, confirms
// the job HTTP response's status and the polled job body's shape, then lets
// the case's own check inspect the job. Extracted to pull one table row's
// handling out of the loop, since each row drives a full request/poll/assert
// cycle.
func runChatJobErrorShapeCase(t *testing.T, c struct {
	name   string
	err    error
	status int
	check  func(t *testing.T, job map[string]any)
}) {
	t.Helper()
	comp := newGatedCompleter("x")
	svc := application.NewChatService(&fakeChatEndpointStore{endpoint: domain.ChatEndpoint{Enabled: true, Model: "m"}}, comp, nil, nil, nil, nil, nil, application.VisionConfig{})
	svc.SetChatModelEnsurer(fakeEnsurer{err: c.err})
	h, cookie := chatAuthedHandler(t, svc)
	rec := postChatRaw(t, h, cookie, oneUserMessage())
	if rec.Code != http.StatusAccepted {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	var accepted struct {
		JobID string `json:"job_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &accepted)
	res := awaitChatJob(t, h, cookie, rec)
	if res.Code != c.status {
		t.Fatalf("status_code = %d, want %d: %s", res.Code, c.status, res.Body.String())
	}
	poll := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/chat/jobs/"+accepted.JobID, nil)
	req.AddCookie(cookie)
	h.RoutesSearch().ServeHTTP(poll, req)
	var job map[string]any
	_ = json.Unmarshal(poll.Body.Bytes(), &job)
	if poll.Code != http.StatusOK || job["status"] != "error" || job["status_code"] != float64(c.status) ||
		job["started_at"] == nil || job["finished_at"] == nil || job["job_id"] != accepted.JobID {
		t.Fatalf("unexpected error body (HTTP 200 always): %d %v", poll.Code, job)
	}
	c.check(t, job)
}

func TestChatJobs_ErrorShapes(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		check  func(t *testing.T, job map[string]any)
	}{
		{"upstream failure", errors.New("httpchat: boom"), 502, func(t *testing.T, job map[string]any) {
			if !strings.Contains(job["error"].(string), "httpchat: boom") {
				t.Errorf("error text: %v", job)
			}
		}},
		{"switching", fmt.Errorf("w: %w", ports.ErrChatModelSwitching), 503, func(t *testing.T, job map[string]any) {
			if job["error"] != "gpu_mode_unavailable" || job["mode"] != "chat" || job["in_progress"] != true {
				t.Errorf("shape: %v", job)
			}
		}},
		{"switch failed", fmt.Errorf("%w: rollback", ports.ErrChatModelSwitchFailed), 503, func(t *testing.T, job map[string]any) {
			if job["error"] != "gpu_mode_unavailable" || job["in_progress"] != false || !strings.Contains(job["detail"].(string), "rollback") {
				t.Errorf("shape: %v", job)
			}
		}},
		{"endpoint not configured", ports.ErrChatEndpointNotConfigured, 503, func(t *testing.T, job map[string]any) {
			if job["error"] != ports.ErrChatEndpointNotConfigured.Error() {
				t.Errorf("shape: %v", job)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			runChatJobErrorShapeCase(t, c)
		})
	}
}

func TestChatJobs_PanicInTurnBecomes500Job(t *testing.T) {
	comp := newGatedCompleter("x")
	comp.panicWith = "kaboom"
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, nil, nil)
	id := f.start(t, f.alice, oneUserMessage())
	job := f.waitStatus(t, f.alice, id, "error")
	if job["status_code"] != float64(500) || job["error"] != "internal error" {
		t.Errorf("unexpected: %v", job)
	}
	// The slot is free again.
	for i := 0; i < 3; i++ {
		f.start(t, f.alice, oneUserMessage())
	}
}

// assertRunningJobSummaryShape checks that a still-running job's list summary
// has chat_id/status/started_at but none of the fields only a finished job
// carries. Extracted from TestChatJobs_ListNewestFirstScopedAndFilteredByChat
// to separate the running-summary shape check from the surrounding
// list/filter/finish flow.
func assertRunningJobSummaryShape(t *testing.T, summary map[string]any) {
	t.Helper()
	if summary["chat_id"] != "chat-a" || summary["status"] != "running" || summary["started_at"] == nil {
		t.Errorf("summary fields: %v", summary)
	}
	for _, k := range []string{"answer", "finished_at", "token_usage"} {
		if _, has := summary[k]; has {
			t.Errorf("a running summary must not carry %s: %v", k, summary)
		}
	}
}

func TestChatJobs_ListNewestFirstScopedAndFilteredByChat(t *testing.T) {
	comp := newGatedCompleter("x")
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, nil, nil)
	first := f.start(t, f.alice, map[string]any{"messages": userMsgs("hi"), "chat_id": "chat-a"})
	comp.waitStarted(t)
	time.Sleep(5 * time.Millisecond)
	second := f.start(t, f.alice, oneUserMessage())
	f.start(t, f.bob, oneUserMessage())

	list := func(cookie *http.Cookie, query string) []map[string]any {
		rec := f.do(t, cookie, http.MethodGet, "/chat/jobs"+query, nil)
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("got %d, cache-control %q", rec.Code, rec.Header().Get("Cache-Control"))
		}
		var out []map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	all := list(f.alice, "")
	if len(all) != 2 || all[0]["job_id"] != second || all[1]["job_id"] != first {
		t.Errorf("newest first, own jobs only: %v", all)
	}
	assertRunningJobSummaryShape(t, all[1])
	if byChat := list(f.alice, "?chat_id=chat-a"); len(byChat) != 1 || byChat[0]["job_id"] != first {
		t.Errorf("chat_id filter: %v", byChat)
	}
	if none := list(f.alice, "?chat_id=other"); len(none) != 0 || none == nil {
		t.Errorf("an empty list must be [] : %v", none)
	}
	close(comp.release)
	f.waitStatus(t, f.alice, first, "done")
	if all := list(f.alice, ""); all[1]["finished_at"] == nil || all[1]["status"] != "done" {
		t.Errorf("finished summary needs finished_at: %v", all[1])
	}
}

// --- server-side pinned chat saving ---

func TestChatJobs_PinnedChatSavedAtStartAndAnswerAppended(t *testing.T) {
	comp := newGatedCompleter("fresh answer")
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, nil, nil)
	msgs := userMsgs("earlier", "earlier answer", "new question")
	rec := f.do(t, f.alice, http.MethodPost, "/chat", map[string]any{"messages": msgs, "chat_id": "chat-a"})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	var accepted map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &accepted)
	if accepted["chat_id"] != "chat-a" {
		t.Errorf("an owned pinned chat is echoed: %v", accepted)
	}
	comp.waitStarted(t)
	// Saved BEFORE the answer exists: a dropped connection loses nothing.
	if h := f.chats.history("u1", "chat-a"); len(h) != 3 || h[2].Content != "new question" {
		t.Fatalf("user message must be saved at job start, got %+v", h)
	}
	close(comp.release)
	id := accepted["job_id"].(string)
	job := f.waitStatus(t, f.alice, id, "done")
	if job["chat_id"] != "chat-a" {
		t.Errorf("chat_id on the job body: %v", job)
	}
	h := f.chats.history("u1", "chat-a")
	if len(h) != 4 || h[3].Role != "assistant" || h[3].Content != "fresh answer" {
		t.Errorf("answer must be appended before the job reports done, got %+v", h)
	}
}

func TestChatJobs_PinnedChatErrorKeepsUserMessageOnly(t *testing.T) {
	comp := newGatedCompleter("x")
	comp.err = errors.New("upstream down")
	close(comp.release)
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, nil, nil)
	id := f.start(t, f.alice, map[string]any{"messages": userMsgs("earlier", "earlier answer", "q"), "chat_id": "chat-a"})
	f.waitStatus(t, f.alice, id, "error")
	if h := f.chats.history("u1", "chat-a"); len(h) != 3 || h[2].Content != "q" {
		t.Errorf("history after an error: %+v", h)
	}
	if f.chats.appendCalls != 0 {
		t.Error("nothing may be appended on error")
	}
}

func TestChatJobs_AppendSkippedWhenHistoryChangedMeanwhile(t *testing.T) {
	comp := newGatedCompleter("late answer")
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, nil, nil)
	// A concurrent writer (e.g. the page's own PATCH) replaces the history
	// right before the job's append.
	f.chats.beforeAppend = func() {
		f.chats.mu.Lock()
		f.chats.byOwner["u1"][0].History = []domain.ChatMessage{{Role: "user", Content: "rewritten by another writer"}}
		f.chats.mu.Unlock()
	}
	id := f.start(t, f.alice, map[string]any{"messages": userMsgs("earlier", "earlier answer", "q"), "chat_id": "chat-a"})
	comp.waitStarted(t)
	close(comp.release)
	job := f.waitStatus(t, f.alice, id, "done")
	if job["answer"] != "late answer" {
		t.Errorf("the job itself still succeeds: %v", job)
	}
	if h := f.chats.history("u1", "chat-a"); len(h) != 1 || h[0].Content != "rewritten by another writer" {
		t.Errorf("the other writer's history must win, got %+v", h)
	}
}

func TestChatJobs_PinnedChatStoreFailuresNeverFailTheJob(t *testing.T) {
	t.Run("start save fails: job runs, nothing appended", func(t *testing.T) {
		comp := newGatedCompleter("ok")
		close(comp.release)
		f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, nil, nil)
		f.chats.setErr = errors.New("db down")
		id := f.start(t, f.alice, map[string]any{"messages": userMsgs("earlier", "earlier answer", "q"), "chat_id": "chat-a"})
		f.waitStatus(t, f.alice, id, "done")
		if f.chats.appendCalls != 0 {
			t.Error("must not append when the start save failed")
		}
	})
	t.Run("append error: job still done", func(t *testing.T) {
		comp := newGatedCompleter("ok")
		close(comp.release)
		f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, nil, nil)
		f.chats.appendErr = errors.New("db down")
		id := f.start(t, f.alice, map[string]any{"messages": userMsgs("earlier", "earlier answer", "q"), "chat_id": "chat-a"})
		f.waitStatus(t, f.alice, id, "done")
	})
}

func TestChatJobs_ForeignOrUnknownChatIDIsIgnored(t *testing.T) {
	comp := newGatedCompleter("ok")
	close(comp.release)
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, nil, nil)
	for _, chatID := range []string{"chat-b", "nope"} {
		rec := f.do(t, f.alice, http.MethodPost, "/chat", map[string]any{"messages": userMsgs("hi"), "chat_id": chatID})
		var accepted map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &accepted)
		if rec.Code != http.StatusAccepted || accepted["chat_id"] != nil {
			t.Errorf("%s: got %d %v", chatID, rec.Code, accepted)
		}
		f.waitStatus(t, f.alice, accepted["job_id"].(string), "done")
	}
	if f.chats.setCalls != 0 || f.chats.appendCalls != 0 {
		t.Errorf("a chat that is not the caller's must never be written: set=%d append=%d", f.chats.setCalls, f.chats.appendCalls)
	}
	if h := f.chats.history("u2", "chat-b"); len(h) != 0 {
		t.Errorf("bob's chat was touched: %+v", h)
	}
}

func TestChatJobs_AdminSessionHasItsOwnJobs(t *testing.T) {
	comp := newGatedCompleter("ok")
	close(comp.release)
	svc := application.NewChatService(&fakeChatEndpointStore{endpoint: domain.ChatEndpoint{Enabled: true, Model: "m"}}, comp, nil, nil, nil, nil, nil, application.VisionConfig{})
	h, cookie := chatAuthedHandler(t, svc)
	rec := postChatRaw(t, h, cookie, oneUserMessage())
	if rec.Code != http.StatusAccepted {
		t.Fatalf("got %d", rec.Code)
	}
	if res := awaitChatJob(t, h, cookie, rec); res.Code != http.StatusOK {
		t.Errorf("admin job: %d %s", res.Code, res.Body.String())
	}
}

// --- GET /chat/options ---

func optionsGet(t *testing.T, f *jobsFixture, method string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	rec := f.do(t, f.alice, method, "/chat/options", nil)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

// keysOf returns a map's keys, used by the /chat/options shape assertions to
// report an unexpected key set.
func keysOf(m map[string]any) []string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	return ks
}

// assertOptionsResponseNeverLeaksEndpointSecrets checks that none of the
// chat endpoint's own secret/identifying fields (model name, base URL, API
// key, system prompt, timeout) appear anywhere in the raw /chat/options
// response body. Extracted from TestChatOptions_ShapeRangesAndExactKeySet to
// separate the leak check from the response-shape checks that follow it.
func assertOptionsResponseNeverLeaksEndpointSecrets(t *testing.T, body string) {
	t.Helper()
	for _, leak := range []string{"SECRET", "secret.example", "77", "model", "timeout"} {
		if strings.Contains(strings.ToLower(body), strings.ToLower(leak)) {
			t.Errorf("/chat/options must not leak %q: %s", leak, body)
		}
	}
}

// assertSamplingShapeAndDefaults checks the sampling object's exact key set
// and the endpoint's configured defaults reflected in it. Extracted alongside
// assertOptionsResponseNeverLeaksEndpointSecrets for the same reason.
func assertSamplingShapeAndDefaults(t *testing.T, sampling map[string]any) {
	t.Helper()
	if len(sampling) != 6 {
		t.Errorf("sampling keys: %v", keysOf(sampling))
	}
	if sampling["temperature"] != 0.6 || sampling["top_p"] != nil || sampling["top_k"] != float64(0) ||
		sampling["max_tokens"] != float64(2048) || sampling["max_tokens_ceiling"] != float64(2048) {
		t.Errorf("sampling defaults: %v", sampling)
	}
	for _, k := range []string{"temperature", "top_p", "top_k", "max_tokens", "max_tokens_ceiling", "ranges"} {
		if _, has := sampling[k]; !has {
			t.Errorf("sampling lacks an explicit %s: %v", k, sampling)
		}
	}
}

// assertSamplingRanges checks the sampling object's "ranges" sub-object
// against the expected min/max bounds per field. Extracted alongside
// assertOptionsResponseNeverLeaksEndpointSecrets for the same reason.
func assertSamplingRanges(t *testing.T, sampling map[string]any) {
	t.Helper()
	want := map[string]map[string]any{
		"temperature": {"min": float64(0), "max": float64(2)},
		"top_p":       {"min_exclusive": float64(0), "max": float64(1)},
		"top_k":       {"min": float64(0)},
		"max_tokens":  {"min": float64(1)},
	}
	ranges := sampling["ranges"].(map[string]any)
	if len(ranges) != len(want) {
		t.Errorf("ranges: %v", ranges)
	}
	for name, w := range want {
		got, _ := ranges[name].(map[string]any)
		if len(got) != len(w) {
			t.Errorf("%s range = %v, want %v", name, got, w)
		}
		for k, v := range w {
			if got[k] != v {
				t.Errorf("%s.%s = %v, want %v", name, k, got[k], v)
			}
		}
	}
}

func TestChatOptions_ShapeRangesAndExactKeySet(t *testing.T) {
	comp := newGatedCompleter("x")
	f := newJobsFixture(t, domain.ChatEndpoint{
		Model: "SECRET-UPSTREAM", BaseURL: "https://secret.example/v1", APIKey: "SECRET-KEY", SystemPrompt: "SECRET-PROMPT",
		CompletionTimeoutSeconds: 77,
		ThinkingSupported:        true, ThinkingDefault: true,
		Sampling: domain.ChatSampling{Temperature: fptrT(0.6), TopK: iptrT(0), MaxOutputTokens: iptrT(2048)},
	}, comp, nil, nil)
	rec, out := optionsGet(t, f, http.MethodGet)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	assertOptionsResponseNeverLeaksEndpointSecrets(t, rec.Body.String())
	if got := keysOf(out); len(got) != 2 {
		t.Errorf("top-level keys: %v", got)
	}
	thinking := out["thinking"].(map[string]any)
	if len(thinking) != 2 || thinking["supported"] != true || thinking["default"] != true {
		t.Errorf("thinking: %v", thinking)
	}
	sampling := out["sampling"].(map[string]any)
	assertSamplingShapeAndDefaults(t, sampling)
	assertSamplingRanges(t, sampling)
}

func TestChatOptions_NullsWhenUnsetAndUnsupportedThinking(t *testing.T) {
	comp := newGatedCompleter("x")
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, nil, nil)
	rec, out := optionsGet(t, f, http.MethodGet)
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d", rec.Code)
	}
	for _, k := range []string{`"temperature":null`, `"top_p":null`, `"top_k":null`, `"max_tokens":null`, `"max_tokens_ceiling":null`} {
		if !strings.Contains(rec.Body.String(), k) {
			t.Errorf("lacks %s: %s", k, rec.Body.String())
		}
	}
	if th := out["thinking"].(map[string]any); th["supported"] != false || th["default"] != false {
		t.Errorf("thinking: %v", th)
	}
}

func TestChatOptions_FollowsTheActiveModel(t *testing.T) {
	comp := newGatedCompleter("x")
	models := &fakeChatModelStore{models: []domain.ChatModel{{
		ID: "think", Name: "T", Model: "think-up", Enabled: true, ThinkingSupported: true,
		Sampling: domain.ChatSampling{TopP: fptrT(0.9)},
	}}}
	active := &fakeActiveChatModelStore{rec: domain.ActiveChatModel{ModelID: "think"}}
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m", Sampling: domain.ChatSampling{TopP: fptrT(0.1)}}, comp, func(svc *application.ChatService) {
		svc.SetActiveChatModelStore(active)
	}, models)
	_, out := optionsGet(t, f, http.MethodGet)
	if s := out["sampling"].(map[string]any); s["top_p"] != 0.9 {
		t.Errorf("active row's values expected: %v", s)
	}
	if th := out["thinking"].(map[string]any); th["supported"] != true || th["default"] != true {
		t.Errorf("thinking: %v", th)
	}
}

func TestChatOptions_ErrorsAndMethods(t *testing.T) {
	t.Run("chat not configured", func(t *testing.T) {
		h, cookie := chatAuthedHandler(t, nil)
		req := httptest.NewRequest(http.MethodGet, "/chat/options", nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.RoutesSearch().ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("got %d", rec.Code)
		}
	})
	t.Run("endpoint disabled", func(t *testing.T) {
		svc := application.NewChatService(&fakeChatEndpointStore{}, newGatedCompleter("x"), nil, nil, nil, nil, nil, application.VisionConfig{})
		h, cookie := chatAuthedHandler(t, svc)
		req := httptest.NewRequest(http.MethodGet, "/chat/options", nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.RoutesSearch().ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("got %d %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("store error", func(t *testing.T) {
		svc := application.NewChatService(&fakeChatEndpointStore{getErr: errors.New("db down")}, newGatedCompleter("x"), nil, nil, nil, nil, nil, application.VisionConfig{})
		h, cookie := chatAuthedHandler(t, svc)
		req := httptest.NewRequest(http.MethodGet, "/chat/options", nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.RoutesSearch().ServeHTTP(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Errorf("got %d", rec.Code)
		}
	})
	t.Run("head and wrong method", func(t *testing.T) {
		f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, newGatedCompleter("x"), nil, nil)
		if rec, _ := optionsGet(t, f, http.MethodHead); rec.Code != http.StatusOK || rec.Body.Len() != 0 {
			t.Errorf("HEAD: %d %q", rec.Code, rec.Body.String())
		}
		if rec := f.do(t, f.alice, http.MethodPost, "/chat/options", nil); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST: %d", rec.Code)
		}
	})
}

func TestChatJobs_DoneBodyCarriesThinkingToItsOwnerOnly(t *testing.T) {
	comp := newGatedCompleter("the answer")
	comp.reasoning = "I weighed the options"
	close(comp.release)
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, nil, nil)
	id := f.start(t, f.alice, oneUserMessage())
	job := f.waitStatus(t, f.alice, id, "done")
	blocks, ok := job["thinking"].([]any)
	if !ok || len(blocks) != 1 {
		t.Fatalf("done body must carry thinking: %v", job)
	}
	block := blocks[0].(map[string]any)
	if block["round"] != float64(1) || block["text"] != "I weighed the options" || len(block) != 2 {
		t.Errorf("thinking block = %v", block)
	}
	if job["answer"] != "the answer" || strings.Contains(job["answer"].(string), "weighed") {
		t.Errorf("answer must stay free of thinking: %v", job["answer"])
	}

	// Another user, an anonymous caller and the job list never see it.
	rec := f.do(t, f.bob, http.MethodGet, "/chat/jobs/"+id, nil)
	if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "weighed") {
		t.Errorf("foreign GET: %d %s", rec.Code, rec.Body.String())
	}
	rec = f.do(t, nil, http.MethodGet, "/chat/jobs/"+id, nil)
	if rec.Code != http.StatusUnauthorized || strings.Contains(rec.Body.String(), "weighed") {
		t.Errorf("anonymous GET: %d %s", rec.Code, rec.Body.String())
	}
	for _, c := range []*http.Cookie{f.alice, f.bob} {
		if rec := f.do(t, c, http.MethodGet, "/chat/jobs", nil); strings.Contains(rec.Body.String(), "weighed") {
			t.Errorf("job list must not carry thinking: %s", rec.Body.String())
		}
	}
}

func TestChatJobs_ThinkingOmittedWhenNone(t *testing.T) {
	comp := newGatedCompleter("the answer")
	close(comp.release)
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, nil, nil)
	job := f.waitStatus(t, f.alice, f.start(t, f.alice, oneUserMessage()), "done")
	if _, has := job["thinking"]; has {
		t.Errorf("thinking must be omitted when empty: %v", job)
	}
}

// The turn's thinking is stored on the saved assistant message as a
// display-only extra (so it survives a reload), but a client cannot smuggle any
// into the history: reasoning fields are ignored, and thinking on a user
// message is refused.
func TestChatJobs_ThinkingPersistedOnTheAssistantMessageOnly(t *testing.T) {
	comp := newGatedCompleter("fresh answer")
	comp.reasoning = "PRIVATE-REASONING"
	close(comp.release)
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, nil, nil)
	forged := []map[string]any{
		{"role": "user", "content": "earlier", "reasoning": "FORGED", "reasoning_content": "FORGED"},
		{"role": "assistant", "content": "earlier answer", "thinking": []map[string]any{{"round": 1, "text": "FORGED-ECHO"}}},
		{"role": "user", "content": "new question"},
	}
	id := f.start(t, f.alice, map[string]any{"messages": forged, "chat_id": "chat-a"})
	job := f.waitStatus(t, f.alice, id, "done")
	if job["thinking"] == nil {
		t.Fatalf("the live job result still carries thinking: %v", job)
	}
	h := f.chats.history("u1", "chat-a")
	if len(h) != 4 || h[3].Content != "fresh answer" {
		t.Fatalf("history = %+v", h)
	}
	if len(h[3].Thinking) != 1 || h[3].Thinking[0] != (domain.ReasoningBlock{Round: 1, Text: "PRIVATE-REASONING"}) {
		t.Errorf("assistant message did not get the turn's thinking: %+v", h[3])
	}
	for i, m := range h[:3] {
		if m.Reasoning != "" || m.HasExtras() {
			t.Errorf("message %d carries extras it was never given: %+v", i, m)
		}
	}
	if raw, _ := json.Marshal(h); strings.Contains(string(raw), "FORGED") || strings.Contains(string(raw), "reasoning") {
		t.Errorf("stored history JSON carries forged text: %s", raw)
	}
	// Thinking on a user message is a 400, not silently kept.
	rec := f.do(t, f.alice, http.MethodPost, "/chat", map[string]any{"messages": []map[string]any{
		{"role": "user", "content": "q", "thinking": []map[string]any{{"round": 1, "text": "x"}}},
	}})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("thinking on a user message: %d %s", rec.Code, rec.Body.String())
	}
}

// An empty model answer (after the server's own retry) reaches the page as
// empty_answer: true with answer "" -- and is never appended to a pinned chat.
func TestChatJobs_EmptyAnswerFlagAndNoPinnedAppend(t *testing.T) {
	comp := newGatedCompleter("")
	close(comp.release)
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, nil, nil)
	id := f.start(t, f.alice, map[string]any{"messages": userMsgs("earlier", "earlier answer", "q"), "chat_id": "chat-a"})
	job := f.waitStatus(t, f.alice, id, "done")
	if job["empty_answer"] != true {
		t.Errorf("empty_answer must be true: %v", job)
	}
	if ans, ok := job["answer"].(string); !ok || ans != "" {
		t.Errorf("answer must stay an empty string: %v", job)
	}
	if comp.callCount() != 2 {
		t.Errorf("want the initial completion plus one retry, got %d", comp.callCount())
	}
	h := f.chats.history("u1", "chat-a")
	if len(h) != 3 || h[2].Role != "user" || h[2].Content != "q" {
		t.Errorf("history must end with the user message, got %+v", h)
	}
	if f.chats.appendCalls != 0 {
		t.Errorf("nothing may be appended for an empty answer, got %d append calls", f.chats.appendCalls)
	}
}

func TestChatJobs_EmptyAnswerFlagOmittedForRealAnswer(t *testing.T) {
	comp := newGatedCompleter("the answer")
	close(comp.release)
	f := newJobsFixture(t, domain.ChatEndpoint{Model: "m"}, comp, nil, nil)
	job := f.waitStatus(t, f.alice, f.start(t, f.alice, oneUserMessage()), "done")
	if _, has := job["empty_answer"]; has {
		t.Errorf("empty_answer must be omitted for a real answer: %v", job)
	}
}

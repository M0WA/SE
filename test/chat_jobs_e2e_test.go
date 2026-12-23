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
)

// gatedChatBackend is an OpenAI-style stub whose completions block until
// released, recording each request body and whether the caller (searchengine's
// httpchat client) hung up while waiting -- the proof that cancelling a chat
// job really aborts the upstream completion.
type gatedChatBackend struct {
	srv       *httptest.Server
	mu        sync.Mutex
	bodies    []map[string]any
	started   chan struct{}
	release   chan struct{}
	abandoned chan struct{}
}

func newGatedChatBackend(t *testing.T) *gatedChatBackend {
	t.Helper()
	g := &gatedChatBackend{
		started: make(chan struct{}, 16), release: make(chan struct{}), abandoned: make(chan struct{}, 16),
	}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		g.mu.Lock()
		g.bodies = append(g.bodies, body)
		g.mu.Unlock()
		g.started <- struct{}{}
		select {
		case <-g.release:
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"slow answer"}}]}`)
		case <-r.Context().Done():
			g.abandoned <- struct{}{}
		}
	}))
	t.Cleanup(func() {
		// Unblock anything still waiting so srv.Close() cannot hang.
		select {
		case <-g.release:
		default:
			close(g.release)
		}
		g.srv.Close()
	})
	return g
}

func (g *gatedChatBackend) waitStarted(t *testing.T) map[string]any {
	t.Helper()
	select {
	case <-g.started:
	case <-time.After(10 * time.Second):
		t.Fatal("upstream completion never started")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.bodies[len(g.bodies)-1]
}

type e2eClient struct {
	t    *testing.T
	base string
	http *http.Client
}

func (c *e2eClient) call(method, path string, body any) (int, http.Header, []byte) {
	c.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.base+path, rdr)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, out
}

func (c *e2eClient) pollUntil(id, want string) map[string]any {
	c.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		code, _, raw := c.call(http.MethodGet, "/chat/jobs/"+id, nil)
		var job map[string]any
		_ = json.Unmarshal(raw, &job)
		if code == http.StatusOK && job["status"] == want {
			return job
		}
		if time.Now().After(deadline) {
			c.t.Fatalf("job %s: want %s, last %d %s", id, want, code, raw)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (c *e2eClient) start(body map[string]any) string {
	c.t.Helper()
	code, hdr, raw := c.call(http.MethodPost, "/chat", body)
	if code != http.StatusAccepted {
		c.t.Fatalf("POST /chat: %d %s", code, raw)
	}
	var r struct {
		JobID string `json:"job_id"`
	}
	_ = json.Unmarshal(raw, &r)
	if r.JobID == "" || hdr.Get("Location") != "/chat/jobs/"+r.JobID {
		c.t.Fatalf("bad 202: %s (Location %q)", raw, hdr.Get("Location"))
	}
	return r.JobID
}

// TestChatJobs_EndToEndWithStubBackend wires the real stack (sqlrepo on
// SQLite, httpchat, ChatService, restapi over real HTTP with real login
// sessions) against a slow stub OpenAI backend and proves the whole job flow:
// immediate 202, the turn finishing server-side while nobody polls, the
// pinned chat saved by the server, per-chat thinking/sampling reaching the
// wire (sampling clamped to the model's ceiling), user scoping, cancel
// aborting the upstream request, and /chat/options not leaking the model.
func TestChatJobs_EndToEndWithStubBackend(t *testing.T) {
	ctx := context.Background()
	n := atomic.AddInt64(&dsnCounter, 1)
	repo, err := sqlrepo.New(ctx, "sqlite", fmt.Sprintf("file:chatjobs%d?mode=memory&cache=shared", n))
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	backend := newGatedChatBackend(t)
	if err := repo.SetChatEndpoint(ctx, domain.ChatEndpoint{
		BaseURL: backend.srv.URL, Model: "default-upstream", Enabled: true, CompletionTimeoutSeconds: 30,
		UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateChatModel(ctx, domain.ChatModel{
		ID: "secretmodel", Name: "Secret Model Name", Model: "secret-upstream-id", Enabled: true,
		Sampling:          domain.ChatSampling{Temperature: ptrF(0.7), MaxOutputTokens: ptrI(100)},
		ThinkingSupported: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetActiveChatModel(ctx, domain.ActiveChatModel{ModelID: "secretmodel"}); err != nil {
		t.Fatal(err)
	}
	svc := application.NewChatService(repo, httpchat.New(), nil, nil, nil, nil, repo, application.VisionConfig{})
	svc.SetActiveChatModelStore(repo)

	hash, err := bcrypt.GenerateFromPassword([]byte("pw-12345678"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, u := range []domain.User{{ID: "ua", Username: "alice"}, {ID: "ub", Username: "bob"}} {
		u.PasswordHash, u.CreatedAt, u.UpdatedAt = string(hash), now, now
		if err := repo.CreateUser(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	pinned, err := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "ua", Title: "pinned"})
	if err != nil {
		t.Fatal(err)
	}
	bobPinned, err := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "ub", Title: "bobs"})
	if err != nil {
		t.Fatal(err)
	}

	h := restapi.New(restapi.Config{Chat: svc, Users: repo, Chats: repo})
	searchAPI := httptest.NewServer(h.RoutesSearch())
	defer searchAPI.Close()
	adminAPI := httptest.NewServer(h.RoutesAdmin())
	defer adminAPI.Close()

	login := func(user string) *e2eClient {
		jar, _ := cookiejar.New(nil)
		c := &http.Client{Jar: jar, Transport: &http.Transport{DisableKeepAlives: true}}
		b, _ := json.Marshal(map[string]string{"username": user, "password": "pw-12345678"})
		resp, err := c.Post(adminAPI.URL+"/login", "application/json", bytes.NewReader(b))
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("login %s: %v %v", user, err, resp)
		}
		resp.Body.Close()
		return &e2eClient{t: t, base: searchAPI.URL, http: c}
	}
	alice, bob := login("alice"), login("bob")

	history := func(owner, id string) []domain.ChatMessage {
		t.Helper()
		c, err := repo.GetChat(ctx, owner, id)
		if err != nil {
			t.Fatal(err)
		}
		return c.History
	}

	t.Run("202 at once, turn finishes while nobody polls, server saves pinned chat", func(t *testing.T) {
		start := time.Now()
		id := alice.start(map[string]any{
			"messages": []map[string]string{{"role": "user", "content": "first question"}},
			"chat_id":  pinned.ID, "thinking": true,
			"sampling": map[string]any{"temperature": 0.2, "max_tokens": 5000},
		})
		body := backend.waitStarted(t)
		if time.Since(start) > 5*time.Second {
			t.Error("POST must not wait for the upstream")
		}
		// Request-supplied thinking and sampling reached the wire; max_tokens
		// is clamped to the model's ceiling (100).
		kw, _ := body["chat_template_kwargs"].(map[string]any)
		if kw["enable_thinking"] != true || body["temperature"] != 0.2 || body["max_tokens"] != float64(100) {
			t.Errorf("wire body: chat_template_kwargs=%v temperature=%v max_tokens=%v", body["chat_template_kwargs"], body["temperature"], body["max_tokens"])
		}
		if body["model"] != "secret-upstream-id" {
			t.Errorf("model = %v", body["model"])
		}
		// While running: user message already saved by the server, job listed.
		if h := history("ua", pinned.ID); len(h) != 1 || h[0].Content != "first question" {
			t.Errorf("history while running = %+v", h)
		}
		code, _, raw := alice.call(http.MethodGet, "/chat/jobs?chat_id="+pinned.ID, nil)
		if code != 200 || !strings.Contains(string(raw), id) || !strings.Contains(string(raw), `"running"`) {
			t.Errorf("list: %d %s", code, raw)
		}
		// Foreign user: 404 on poll and on cancel, empty list.
		if code, _, _ := bob.call(http.MethodGet, "/chat/jobs/"+id, nil); code != 404 {
			t.Errorf("bob poll = %d", code)
		}
		if code, _, _ := bob.call(http.MethodDelete, "/chat/jobs/"+id, nil); code != 404 {
			t.Errorf("bob cancel = %d", code)
		}
		if _, _, raw := bob.call(http.MethodGet, "/chat/jobs", nil); strings.TrimSpace(string(raw)) != "[]" {
			t.Errorf("bob list = %s", raw)
		}
		// A second tab for the same pinned chat is refused while running.
		if code, _, raw := alice.call(http.MethodPost, "/chat", map[string]any{
			"messages": []map[string]string{{"role": "user", "content": "x"}}, "chat_id": pinned.ID,
		}); code != 409 || !strings.Contains(string(raw), "chat_busy") {
			t.Errorf("second POST = %d %s", code, raw)
		}
		// Nobody polls for a while (client "dropped"), then the upstream answers.
		time.Sleep(300 * time.Millisecond)
		close(backend.release)
		job := alice.pollUntil(id, "done")
		if job["answer"] != "slow answer" {
			t.Errorf("answer = %v", job["answer"])
		}
		h := history("ua", pinned.ID)
		if len(h) != 2 || h[1].Role != domain.ChatRoleAssistant || h[1].Content != "slow answer" {
			t.Errorf("history after = %+v", h)
		}
	})

	t.Run("DELETE aborts the upstream request and keeps only the user message", func(t *testing.T) {
		backend.release = make(chan struct{}) // gate again
		id := alice.start(map[string]any{
			"messages": []map[string]string{{"role": "user", "content": "cancel me"}}, "chat_id": pinned.ID,
		})
		body := backend.waitStarted(t)
		kw, _ := body["chat_template_kwargs"].(map[string]any)
		if kw["enable_thinking"] != true {
			t.Errorf("model default thinking=true must be sent (thinking defaults on whenever supported), got %v", body["chat_template_kwargs"])
		}
		if body["temperature"] != 0.7 {
			t.Errorf("model default temperature = %v", body["temperature"])
		}
		code, _, raw := alice.call(http.MethodDelete, "/chat/jobs/"+id, nil)
		if code != 200 || !strings.Contains(string(raw), "cancelled") {
			t.Fatalf("DELETE: %d %s", code, raw)
		}
		select {
		case <-backend.abandoned:
		case <-time.After(10 * time.Second):
			t.Fatal("upstream request was not aborted after DELETE")
		}
		alice.pollUntil(id, "cancelled")
		time.Sleep(100 * time.Millisecond)
		h := history("ua", pinned.ID)
		if len(h) != 1 || h[0].Content != "cancel me" {
			t.Errorf("history after cancel = %+v", h)
		}
	})

	t.Run("a foreign chat_id is never written to", func(t *testing.T) {
		backend.release = make(chan struct{})
		id := alice.start(map[string]any{
			"messages": []map[string]string{{"role": "user", "content": "intrusion"}}, "chat_id": bobPinned.ID,
		})
		backend.waitStarted(t)
		alice.call(http.MethodDelete, "/chat/jobs/"+id, nil)
		<-backend.abandoned
		if h := history("ub", bobPinned.ID); len(h) != 0 {
			t.Errorf("bob's chat was modified: %+v", h)
		}
	})

	t.Run("/chat/options never names the model", func(t *testing.T) {
		code, _, raw := alice.call(http.MethodGet, "/chat/options", nil)
		if code != 200 {
			t.Fatalf("%d %s", code, raw)
		}
		for _, leak := range []string{"secret", "Secret", backend.srv.URL, "default-upstream"} {
			if strings.Contains(string(raw), leak) {
				t.Errorf("options leak %q: %s", leak, raw)
			}
		}
		var o struct {
			Thinking struct{ Supported, Default bool } `json:"thinking"`
			Sampling struct {
				MaxTokensCeiling int `json:"max_tokens_ceiling"`
			} `json:"sampling"`
		}
		_ = json.Unmarshal(raw, &o)
		if !o.Thinking.Supported || !o.Thinking.Default || o.Sampling.MaxTokensCeiling != 100 {
			t.Errorf("options = %s", raw)
		}
	})

	t.Run("unauthenticated requests are refused", func(t *testing.T) {
		anon := &e2eClient{t: t, base: searchAPI.URL, http: &http.Client{}}
		for _, p := range []struct{ m, path string }{
			{http.MethodPost, "/chat"}, {http.MethodGet, "/chat/options"},
			{http.MethodGet, "/chat/jobs"}, {http.MethodGet, "/chat/jobs/abc"}, {http.MethodDelete, "/chat/jobs/abc"},
		} {
			if code, _, _ := anon.call(p.m, p.path, nil); code != 401 && code != 403 && code != 302 {
				t.Errorf("%s %s anonymous = %d", p.m, p.path, code)
			}
		}
	})
}

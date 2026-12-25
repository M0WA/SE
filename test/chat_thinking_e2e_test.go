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

// chatThinkingEnv is the wired-up stack TestChatThinking_EndToEndWithStubBackend
// drives: a real repo+chat service+restapi stack with a stub upstream that
// answers from a fixed reasoning-bearing script, two logged-in users and one
// owner's pinned chat.
type chatThinkingEnv struct {
	t          *testing.T
	ctx        context.Context
	repo       *sqlrepo.Repository
	alice, bob *e2eClient
	pinnedID   string
	mu         *sync.Mutex
	raw        *[]string
}

func (e chatThinkingEnv) body(i int) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return (*e.raw)[i]
}

func (e chatThinkingEnv) bodies() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), *e.raw...)
}

func chatThinkingUser(text string) map[string]string {
	return map[string]string{"role": "user", "content": text}
}

// setupChatThinkingEnv builds the real stack (sqlrepo, httpchat, ChatService,
// restapi with real sessions) against a stub OpenAI backend whose three
// scripted replies carry reasoning text under both upstream field names
// (then none), with two logged-in users and one owner's pinned chat.
func setupChatThinkingEnv(t *testing.T) chatThinkingEnv {
	t.Helper()
	ctx := context.Background()
	n := atomic.AddInt64(&dsnCounter, 1)
	repo, err := sqlrepo.New(ctx, "sqlite", fmt.Sprintf("file:chatthinking%d?mode=memory&cache=shared", n))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { repo.Close() })

	// The stub answers each request from replies in order, recording raw bodies.
	var mu sync.Mutex
	var rawBodies []string
	replies := []string{
		`{"choices":[{"message":{"role":"assistant","content":"first answer","reasoning_content":"THOUGHT-ONE: weigh the options"}}]}`,
		`{"choices":[{"message":{"role":"assistant","content":"second answer","reasoning":"THOUGHT-TWO: newer vLLM field"}}]}`,
		`{"choices":[{"message":{"role":"assistant","content":"third answer"}}]}`,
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
	svc := application.NewChatService(httpchat.New(), nil, nil, nil, nil, repo, application.VisionConfig{})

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

	h := restapi.New(restapi.Config{Chat: svc, Users: repo, Chats: repo})
	searchAPI := httptest.NewServer(h.RoutesSearch())
	t.Cleanup(searchAPI.Close)
	adminAPI := httptest.NewServer(h.RoutesAdmin())
	t.Cleanup(adminAPI.Close)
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

	return chatThinkingEnv{
		t: t, ctx: ctx, repo: repo, alice: login("alice"), bob: login("bob"),
		pinnedID: pinned.ID, mu: &mu, raw: &rawBodies,
	}
}

// runChatThinkingTurn1 drives a turn with reasoning_content, checks the job
// result's thinking block, confirms another user cannot read it, and confirms
// the pinned chat stores it only as the assistant message's display-only
// extra, never inside the answer, and never on the user's own message.
func runChatThinkingTurn1(e chatThinkingEnv) {
	t := e.t
	t.Helper()
	id1 := e.alice.start(map[string]any{"messages": []map[string]string{chatThinkingUser("question one")}, "chat_id": e.pinnedID})
	job1 := e.alice.pollUntil(id1, "done")
	if job1["answer"] != "first answer" {
		t.Fatalf("answer = %v", job1["answer"])
	}
	blocks, _ := job1["thinking"].([]any)
	if len(blocks) != 1 {
		t.Fatalf("job result thinking = %v", job1["thinking"])
	}
	if b := blocks[0].(map[string]any); b["round"] != float64(1) || b["text"] != "THOUGHT-ONE: weigh the options" {
		t.Errorf("thinking block = %v", b)
	}

	if code, _, raw := e.bob.call(http.MethodGet, "/chat/jobs/"+id1, nil); code != 404 || strings.Contains(string(raw), "THOUGHT") {
		t.Errorf("bob poll: %d %s", code, raw)
	}
	chat, err := e.repo.GetChat(e.ctx, "ua", e.pinnedID)
	if err != nil {
		t.Fatal(err)
	}
	if len(chat.History) != 2 || chat.History[1].Content != "first answer" {
		t.Fatalf("pinned history = %+v", chat.History)
	}
	if th := chat.History[1].Thinking; len(th) != 1 || th[0].Text != "THOUGHT-ONE: weigh the options" || strings.Contains(chat.History[1].Content, "THOUGHT") {
		t.Errorf("thinking not stored as a display-only extra of the assistant message: %+v", chat.History[1])
	}
	if chat.History[0].HasExtras() {
		t.Errorf("user message carries extras: %+v", chat.History[0])
	}
}

// runChatThinkingTurn2 sends the wire-shaped history for a second turn, with
// the client echoing turn 1's thinking back inside the assistant message
// (as a crafted client, or a stale page, might) and confirms neither upstream
// request field name leaks it to the model.
func runChatThinkingTurn2(e chatThinkingEnv) {
	t := e.t
	t.Helper()
	id2 := e.alice.start(map[string]any{
		"messages": []map[string]any{
			{"role": "user", "content": "question one"},
			{"role": "assistant", "content": "first answer", "thinking": []map[string]any{{"round": 1, "text": "THOUGHT-ONE: weigh the options"}}, "reasoning_content": "THOUGHT-ONE: weigh the options"},
			{"role": "user", "content": "question two"},
		},
		"chat_id": e.pinnedID,
	})
	job2 := e.alice.pollUntil(id2, "done")
	blocks, _ := job2["thinking"].([]any)
	if job2["answer"] != "second answer" || len(blocks) != 1 || blocks[0].(map[string]any)["text"] != "THOUGHT-TWO: newer vLLM field" {
		t.Fatalf("turn 2 = %v", job2)
	}
	second := e.body(1)
	if !strings.Contains(second, "first answer") || !strings.Contains(second, "question two") {
		t.Fatalf("second upstream request lost the history: %s", second)
	}
	if strings.Contains(second, "THOUGHT") || strings.Contains(second, "reasoning") || strings.Contains(second, "thinking") {
		t.Errorf("second upstream request contains thinking: %s", second)
	}
}

// runChatThinkingTurn3 drives a turn whose stub reply carries no reasoning at
// all, confirms the job result has no "thinking" key, and confirms no request
// across all three turns ever carried any thinking text.
func runChatThinkingTurn3(e chatThinkingEnv) {
	t := e.t
	t.Helper()
	id3 := e.alice.start(map[string]any{"messages": []map[string]string{chatThinkingUser("question three")}})
	job3 := e.alice.pollUntil(id3, "done")
	if _, has := job3["thinking"]; has || job3["answer"] != "third answer" {
		t.Errorf("turn 3 = %v", job3)
	}
	for i, body := range e.bodies() {
		if strings.Contains(body, "THOUGHT") {
			t.Errorf("upstream request %d carries thinking: %s", i, body)
		}
	}
}

// TestChatThinking_EndToEndWithStubBackend proves, over the real stack
// (sqlrepo, httpchat, ChatService, restapi with real sessions) against a stub
// OpenAI backend that returns reasoning text, that the thinking reaches the
// job's owner in the job result, in either upstream field name -- and never
// anywhere it must not be: not in the answer, not in a later turn's upstream
// request, not for another user. (A pinned chat stores it as a display-only
// extra of the assistant message, see TestChatExtras_PersistAcrossReload.)
func TestChatThinking_EndToEndWithStubBackend(t *testing.T) {
	env := setupChatThinkingEnv(t)

	// Turn 1: reasoning_content.
	runChatThinkingTurn1(env)

	// Turn 2 (the page resends role/content only, as toWireHistory does -- but
	// even a client that echoes the thinking back inside a message must not get
	// it to the model): reasoning, the newer field name.
	runChatThinkingTurn2(env)

	// Turn 3: no reasoning from upstream -> no "thinking" key; and no request
	// so far ever carried any thinking text.
	runChatThinkingTurn3(env)
}

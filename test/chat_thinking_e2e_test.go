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

// TestChatThinking_EndToEndWithStubBackend proves, over the real stack
// (sqlrepo, httpchat, ChatService, restapi with real sessions) against a stub
// OpenAI backend that returns reasoning text, that the thinking reaches the
// job's owner in the job result, in either upstream field name -- and never
// anywhere it must not be: not in the answer, not in a later turn's upstream
// request, not for another user. (A pinned chat stores it as a display-only
// extra of the assistant message, see TestChatExtras_PersistAcrossReload.)
func TestChatThinking_EndToEndWithStubBackend(t *testing.T) {
	ctx := context.Background()
	n := atomic.AddInt64(&dsnCounter, 1)
	repo, err := sqlrepo.New(ctx, "sqlite", fmt.Sprintf("file:chatthinking%d?mode=memory&cache=shared", n))
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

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
	defer stub.Close()

	if err := repo.SetChatEndpoint(ctx, domain.ChatEndpoint{
		BaseURL: stub.URL, Model: "m", Enabled: true, CompletionTimeoutSeconds: 30, UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	svc := application.NewChatService(repo, httpchat.New(), nil, nil, nil, nil, repo, application.VisionConfig{})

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
	user := func(text string) map[string]string { return map[string]string{"role": "user", "content": text} }

	// Turn 1: reasoning_content.
	id1 := alice.start(map[string]any{"messages": []map[string]string{user("question one")}, "chat_id": pinned.ID})
	job1 := alice.pollUntil(id1, "done")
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

	// (a) Another user cannot read it; (c) the pinned chat stores it only as the
	// assistant message's display-only thinking block, never inside the answer.
	if code, _, raw := bob.call(http.MethodGet, "/chat/jobs/"+id1, nil); code != 404 || strings.Contains(string(raw), "THOUGHT") {
		t.Errorf("bob poll: %d %s", code, raw)
	}
	chat, err := repo.GetChat(ctx, "ua", pinned.ID)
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

	// Turn 2 (the page resends role/content only, as toWireHistory does -- but
	// even a client that echoes the thinking back inside a message must not get
	// it to the model): reasoning, the newer field name.
	id2 := alice.start(map[string]any{
		"messages": []map[string]any{
			{"role": "user", "content": "question one"},
			{"role": "assistant", "content": "first answer", "thinking": []map[string]any{{"round": 1, "text": "THOUGHT-ONE: weigh the options"}}, "reasoning_content": "THOUGHT-ONE: weigh the options"},
			{"role": "user", "content": "question two"},
		},
		"chat_id": pinned.ID,
	})
	job2 := alice.pollUntil(id2, "done")
	blocks, _ = job2["thinking"].([]any)
	if job2["answer"] != "second answer" || len(blocks) != 1 || blocks[0].(map[string]any)["text"] != "THOUGHT-TWO: newer vLLM field" {
		t.Fatalf("turn 2 = %v", job2)
	}
	mu.Lock()
	second := rawBodies[1]
	mu.Unlock()
	if !strings.Contains(second, "first answer") || !strings.Contains(second, "question two") {
		t.Fatalf("second upstream request lost the history: %s", second)
	}
	if strings.Contains(second, "THOUGHT") || strings.Contains(second, "reasoning") || strings.Contains(second, "thinking") {
		t.Errorf("second upstream request contains thinking: %s", second)
	}

	// Turn 3: no reasoning from upstream -> no "thinking" key; and no request
	// so far ever carried any thinking text.
	id3 := alice.start(map[string]any{"messages": []map[string]string{user("question three")}})
	job3 := alice.pollUntil(id3, "done")
	if _, has := job3["thinking"]; has || job3["answer"] != "third answer" {
		t.Errorf("turn 3 = %v", job3)
	}
	mu.Lock()
	defer mu.Unlock()
	for i, body := range rawBodies {
		if strings.Contains(body, "THOUGHT") {
			t.Errorf("upstream request %d carries thinking: %s", i, body)
		}
	}
}

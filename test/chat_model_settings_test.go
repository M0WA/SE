package integration_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"searchengine/internal/adapters/httpchat"
	"searchengine/internal/adapters/sqlrepo"
	"searchengine/internal/application"
	"searchengine/internal/domain"
)

// stubChatBackend is a tiny OpenAI-style server recording every
// /chat/completions request body (as a generic map, so "key absent" is
// distinguishable from "key present with zero value").
type stubChatBackend struct {
	srv    *httptest.Server
	mu     sync.Mutex
	bodies []map[string]any
}

func newStubChatBackend(t *testing.T) *stubChatBackend {
	t.Helper()
	s := &stubChatBackend{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		s.bodies = append(s.bodies, body)
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"stub answer"}}]}`)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *stubChatBackend) last(t *testing.T) map[string]any {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.bodies) == 0 {
		t.Fatal("stub backend received no completion request")
	}
	return s.bodies[len(s.bodies)-1]
}

func messageContents(body map[string]any) []string {
	var out []string
	msgs, _ := body["messages"].([]any)
	for _, m := range msgs {
		if mm, ok := m.(map[string]any); ok {
			c, _ := mm["content"].(string)
			out = append(out, c)
		}
	}
	return out
}

// TestChatTurn_PerModelSettingsReachBackend wires the real production stack
// (sqlrepo on SQLite, httpchat.Client, application.ChatService) against a
// stub OpenAI-style backend and proves that a turn against the active model
// sends that model's sampling parameters only when set, applies its prompt
// addition, and trims history to that model's own context budget.
func TestChatTurn_PerModelSettingsReachBackend(t *testing.T) {
	ctx := context.Background()
	n := atomic.AddInt64(&dsnCounter, 1)
	repo, err := sqlrepo.New(ctx, "sqlite", fmt.Sprintf("file:modelsettings%d?mode=memory&cache=shared", n))
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	backend := newStubChatBackend(t)
	if err := repo.SetChatEndpoint(ctx, domain.ChatEndpoint{WebSearchEnabled: true,
		BaseURL: backend.srv.URL, Model: "default-upstream", Enabled: true,
		SystemPrompt: "global prompt", MaxContextTokens: 100000, CompletionTimeoutSeconds: 30,
		Sampling:  domain.ChatSampling{Temperature: ptrF(0.3)},
		UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	for _, m := range []domain.ChatModel{
		{
			ID: "tuned", Name: "Tuned", Model: "tuned-upstream", Enabled: true,
			MaxContextTokens: 60, CompletionTimeoutSeconds: 20, SystemPromptAddition: "model specific rules",
			Sampling: domain.ChatSampling{Temperature: ptrF(0), TopP: ptrF(0.9), TopK: ptrI(0), MaxOutputTokens: ptrI(256)},
		},
		{ID: "bare", Name: "Bare", Model: "bare-upstream", Enabled: true},
	} {
		if err := repo.CreateChatModel(ctx, m); err != nil {
			t.Fatal(err)
		}
	}

	svc := application.NewChatService(repo, httpchat.New(), nil, nil, nil, nil, repo, application.VisionConfig{})
	svc.SetActiveChatModelStore(repo)

	history := []domain.ChatMessage{
		{Role: domain.ChatRoleUser, Content: strings.Repeat("a", 200)},
		{Role: domain.ChatRoleAssistant, Content: strings.Repeat("b", 200)},
		{Role: domain.ChatRoleUser, Content: "latest question"},
	}
	activate := func(id string) {
		t.Helper()
		if err := repo.SetActiveChatModel(ctx, domain.ActiveChatModel{ModelID: id}); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("row with sampling, addition and a small budget", func(t *testing.T) {
		activate("tuned")
		res, err := svc.Chat(ctx, history, application.ChatOptions{})
		if err != nil {
			t.Fatal(err)
		}
		body := backend.last(t)
		if body["model"] != "tuned-upstream" {
			t.Errorf("model = %v", body["model"])
		}
		// Explicit zero values are sent, not dropped.
		for key, want := range map[string]float64{"temperature": 0, "top_p": 0.9, "top_k": 0, "max_tokens": 256} {
			got, ok := body[key]
			if !ok || got != want {
				t.Errorf("%s = %v (present=%v), want %v", key, got, ok, want)
			}
		}
		contents := messageContents(body)
		// The backend gets one system message: the leading prompts are merged (some chat
		// templates reject a second system message), the global prompt first.
		if len(contents) < 2 || contents[0] != "global prompt\n\nmodel specific rules" {
			t.Errorf("want one system message with the global prompt then the model addition, got %q", contents)
		}
		if !res.ContextTrimmed || res.TokenUsage.MaxContextTokens != 60 {
			t.Errorf("want trimming to the row's budget 60, got trimmed=%v usage=%+v", res.ContextTrimmed, res.TokenUsage)
		}
		for _, c := range contents {
			if strings.HasPrefix(c, "aaaa") {
				t.Errorf("oldest message should have been trimmed away: %d messages sent", len(contents))
			}
		}
		if last := contents[len(contents)-1]; last != "latest question" {
			t.Errorf("newest message must survive trimming, got %q", last)
		}
	})

	t.Run("row with nothing set sends no sampling keys and no trimming", func(t *testing.T) {
		activate("bare")
		res, err := svc.Chat(ctx, history, application.ChatOptions{})
		if err != nil {
			t.Fatal(err)
		}
		body := backend.last(t)
		if body["model"] != "bare-upstream" {
			t.Errorf("model = %v", body["model"])
		}
		for _, key := range []string{"temperature", "top_p", "top_k", "max_tokens"} {
			if v, ok := body[key]; ok {
				t.Errorf("%s must be omitted when unset, got %v", key, v)
			}
		}
		contents := messageContents(body)
		if len(contents) != 4 || contents[0] != "global prompt" {
			t.Errorf("want global prompt + 3 untrimmed messages, got %d: %q", len(contents), contents)
		}
		if res.ContextTrimmed || res.TokenUsage.MaxContextTokens != 0 {
			t.Errorf("a budget of 0 must not trim nor inherit the endpoint's: %+v", res)
		}
	})

	t.Run("Default entry uses the endpoint's own values", func(t *testing.T) {
		activate("")
		res, err := svc.Chat(ctx, history, application.ChatOptions{})
		if err != nil {
			t.Fatal(err)
		}
		body := backend.last(t)
		if body["model"] != "default-upstream" || body["temperature"] != 0.3 {
			t.Errorf("want default-upstream at temperature 0.3, got %v / %v", body["model"], body["temperature"])
		}
		for _, key := range []string{"top_p", "top_k", "max_tokens"} {
			if _, ok := body[key]; ok {
				t.Errorf("%s must be omitted for the Default entry, got %v", key, body[key])
			}
		}
		if contents := messageContents(body); len(contents) != 4 {
			t.Errorf("the Default budget (100000) must not trim, got %d messages", len(contents))
		}
		if res.TokenUsage.MaxContextTokens != 100000 {
			t.Errorf("usage = %+v", res.TokenUsage)
		}
	})
}

func ptrF(v float64) *float64 { return &v }
func ptrI(v int) *int         { return &v }

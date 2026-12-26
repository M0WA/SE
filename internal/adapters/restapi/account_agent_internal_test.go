package restapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"searchengine/internal/domain"
)

type stubAgentStore struct {
	agents  []domain.Agent
	listErr error
}

func (s *stubAgentStore) ListAgents(context.Context) ([]domain.Agent, error) {
	return s.agents, s.listErr
}
func (s *stubAgentStore) CreateAgent(context.Context, domain.Agent) error { return nil }
func (s *stubAgentStore) UpdateAgent(context.Context, domain.Agent) error { return nil }
func (s *stubAgentStore) DeleteAgent(context.Context, string) error       { return nil }

func TestAgentTokenStore_IssueAndBegin(t *testing.T) {
	s := newAgentTokenStore()
	tok := s.issue(agentTokenRecord{userID: "u1", chatID: "c1", agentID: "a", active: 9, runs: 9})
	if tok == "" {
		t.Fatal("empty token")
	}
	rec, release, err := s.begin(tok)
	if err != nil {
		t.Fatal(err)
	}
	if rec.userID != "u1" || rec.chatID != "c1" || rec.agentID != "a" {
		t.Errorf("claims not preserved: %+v", rec)
	}
	release(true)
	if got := s.tokens[tok]; got.active != 0 || got.runs != 1 {
		t.Errorf("issue must reset counters; after one run: active=%d runs=%d", got.active, got.runs)
	}
}

func TestAgentTokenStore_Unknown(t *testing.T) {
	s := newAgentTokenStore()
	if _, _, err := s.begin("nope"); !errors.Is(err, errAgentTokenInvalid) {
		t.Errorf("err = %v", err)
	}
}

func TestAgentTokenStore_ExpiredEvicted(t *testing.T) {
	s := newAgentTokenStore()
	tok := s.issue(agentTokenRecord{userID: "u"})
	s.tokens[tok].expiresAt = time.Now().Add(-time.Second)
	if _, _, err := s.begin(tok); !errors.Is(err, errAgentTokenInvalid) {
		t.Errorf("err = %v", err)
	}
	if _, ok := s.tokens[tok]; ok {
		t.Error("expired token must be evicted")
	}
}

func TestAgentTokenStore_IssueSweepsExpired(t *testing.T) {
	s := newAgentTokenStore()
	old := s.issue(agentTokenRecord{userID: "u"})
	s.tokens[old].expiresAt = time.Now().Add(-time.Minute)
	fresh := s.issue(agentTokenRecord{userID: "u"})
	if _, ok := s.tokens[old]; ok {
		t.Error("expired entry must be swept by issue")
	}
	if _, ok := s.tokens[fresh]; !ok {
		t.Error("fresh entry must remain")
	}
}

func TestAgentTokenStore_SubRunRefused(t *testing.T) {
	s := newAgentTokenStore()
	tok := s.issue(agentTokenRecord{userID: "u", subRun: true})
	if _, _, err := s.begin(tok); !errors.Is(err, errAgentTokenSubRun) {
		t.Errorf("err = %v", err)
	}
}

func TestAgentTokenStore_ConcurrencyCapAndReleaseOnce(t *testing.T) {
	s := newAgentTokenStore()
	tok := s.issue(agentTokenRecord{userID: "u"})
	var releases []func(bool)
	for i := 0; i < agentRunMaxConcurrent; i++ {
		_, rel, err := s.begin(tok)
		if err != nil {
			t.Fatalf("begin %d: %v", i, err)
		}
		releases = append(releases, rel)
	}
	if _, _, err := s.begin(tok); !errors.Is(err, errAgentTooManyConcurrent) {
		t.Fatalf("err = %v", err)
	}
	releases[0](true)
	releases[0](true) // second call must be a no-op
	if got := s.tokens[tok].active; got != agentRunMaxConcurrent-1 {
		t.Fatalf("active = %d after double release", got)
	}
	if _, _, err := s.begin(tok); err != nil {
		t.Errorf("slot should be free again: %v", err)
	}
}

func TestAgentTokenStore_TotalBudgetAndRefund(t *testing.T) {
	s := newAgentTokenStore()
	tok := s.issue(agentTokenRecord{userID: "u"})
	for i := 0; i < agentRunMaxTotal; i++ {
		_, rel, err := s.begin(tok)
		if err != nil {
			t.Fatalf("begin %d: %v", i, err)
		}
		rel(true)
	}
	if _, _, err := s.begin(tok); !errors.Is(err, errAgentBudgetExhausted) {
		t.Fatalf("err = %v", err)
	}
	s.tokens[tok].runs = agentRunMaxTotal - 1
	_, rel, err := s.begin(tok)
	if err != nil {
		t.Fatal(err)
	}
	rel(false) // refunded: the request never ran
	if got := s.tokens[tok].runs; got != agentRunMaxTotal-1 {
		t.Errorf("runs = %d, want refund to %d", got, agentRunMaxTotal-1)
	}
}

func TestAgentBeginStatus(t *testing.T) {
	cases := map[error]int{
		errAgentTokenInvalid:      http.StatusUnauthorized,
		errAgentTokenSubRun:       http.StatusForbidden,
		errAgentTooManyConcurrent: http.StatusTooManyRequests,
		errAgentBudgetExhausted:   http.StatusTooManyRequests,
	}
	for err, want := range cases {
		if got := agentBeginStatus(err); got != want {
			t.Errorf("%v: %d, want %d", err, got, want)
		}
	}
}

func TestAgentAccessTokenFor(t *testing.T) {
	ctx := context.Background()
	h := &Handler{agentTokens: newAgentTokenStore(), chats: &stubChatStore{chats: []domain.PersistedChat{{ID: "mine", OwnerUserID: "u1"}}}}
	if h.agentAccessTokenFor(ctx, "", chatRequest{}) != "" {
		t.Error("no user must mint nothing")
	}
	if (&Handler{}).agentAccessTokenFor(ctx, "u1", chatRequest{}) != "" {
		t.Error("nil store must mint nothing")
	}
	tok := h.agentAccessTokenFor(ctx, "u1", chatRequest{ChatID: "mine", AgentID: "a"})
	rec := h.agentTokens.tokens[tok]
	if rec == nil || rec.userID != "u1" || rec.chatID != "mine" || rec.agentID != "a" {
		t.Fatalf("record: %+v", rec)
	}
	tok = h.agentAccessTokenFor(ctx, "u1", chatRequest{ChatID: "foreign"})
	if rec := h.agentTokens.tokens[tok]; rec.chatID != "" {
		t.Errorf("foreign chat id must be dropped: %+v", rec)
	}
}

func TestResolveAgentArg(t *testing.T) {
	ctx := context.Background()
	h := &Handler{agents: &stubAgentStore{agents: []domain.Agent{
		{ID: "a1", Name: "Researcher", Enabled: true},
		{ID: "a2", Name: "Coder", Enabled: true},
		{ID: "a3", Name: "Off", Enabled: false},
		{ID: "a4", Name: "dup", Enabled: true},
		{ID: "a5", Name: "DUP", Enabled: true},
	}}}
	ok := map[string]string{"": "", "  ": "", "a1": "a1", "researcher": "a1", " CODER ": "a2", "default": "", "Default": ""}
	for in, want := range ok {
		got, err := h.resolveAgentArg(ctx, in)
		if err != nil || got != want {
			t.Errorf("%q: got %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"a3", "off", "nobody", "dup"} {
		_, err := h.resolveAgentArg(ctx, in)
		if !errors.Is(err, errAgentUnknown) || !strings.Contains(err.Error(), "available: Coder, DUP, Researcher, dup") {
			t.Errorf("%q: err = %v", in, err)
		}
	}
	if _, err := h.resolveAgentArg(ctx, "dup"); !strings.Contains(err.Error(), "ambiguous") {
		t.Errorf("expected ambiguity message, got %v", err)
	}
	if _, err := (&Handler{}).resolveAgentArg(ctx, "x"); !errors.Is(err, errAgentUnknown) || !strings.Contains(err.Error(), "available: none") {
		t.Errorf("nil store: %v", err)
	}
	boom := &Handler{agents: &stubAgentStore{listErr: errors.New("db down")}}
	if _, err := boom.resolveAgentArg(ctx, "x"); err == nil || errors.Is(err, errAgentUnknown) {
		t.Errorf("list error must be a non-unknown error: %v", err)
	}

	// A real agent actually named "default" must still win by name match --
	// the "default" sentinel fallback is only reached when no such agent exists.
	named := &Handler{agents: &stubAgentStore{agents: []domain.Agent{
		{ID: "a9", Name: "default", Enabled: true},
	}}}
	if got, err := named.resolveAgentArg(ctx, "default"); err != nil || got != "a9" {
		t.Errorf("real agent named %q must take priority over the sentinel: got %q, %v", "default", got, err)
	}
}

func TestUserCustomPromptFor_NoSession(t *testing.T) {
	h := &Handler{}
	if got := h.userCustomPromptFor(httptest.NewRequest(http.MethodGet, "/", nil)); got != "" {
		t.Errorf("no session must yield an empty prompt, got %q", got)
	}
}

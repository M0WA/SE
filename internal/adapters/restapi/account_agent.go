package restapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"searchengine/internal/application"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// Caps for POST /account/api/agent/run -- the authoritative, server-side
// half of cmd/mcp-agent's limits (the client enforces the same numbers
// for fast UX, but a caller bypassing it still hits these).
const (
	// agentTokenTTL is longer than fileTokenTTL: sub-agents lengthen a turn.
	agentTokenTTL = 15 * time.Minute
	// agentRunMaxConcurrent bounds simultaneous sub-runs per parent turn (token).
	agentRunMaxConcurrent = 3
	// agentRunMaxTotal bounds the sub-runs one parent turn (token) may start.
	agentRunMaxTotal = 20
	// agentRunMaxTaskBytes bounds one task's text.
	agentRunMaxTaskBytes = 16000
	// agentRunMaxAnswerBytes bounds the answer returned for one task.
	agentRunMaxAnswerBytes = 32000
)

// agentRunTimeout is the server-side wall-clock backstop for one sub-run
// (cmd/mcp-agent's own -task-timeout is shorter). A var, not a const, so
// tests can shrink it.
var agentRunTimeout = 120 * time.Second

var (
	errAgentTokenInvalid      = errors.New("agent token missing, unknown or expired")
	errAgentTokenSubRun       = errors.New("agent token belongs to a sub-agent run: sub-agents cannot start sub-agents")
	errAgentTooManyConcurrent = errors.New("too many concurrent sub-agents for this turn")
	errAgentBudgetExhausted   = errors.New("sub-agent run budget for this turn is spent")
	errAgentUnknown           = errors.New("unknown or disabled agent")
)

// agentTokenRecord is what one per-turn agent token stands for. Every
// claim is fixed at mint time from the parent turn's own request --
// never taken from tool arguments or the callback's HTTP body, so a
// sub-run cannot widen its own scope (user, chat).
type agentTokenRecord struct {
	userID string
	// chatID is set only when the parent's chat_id was verified as one of
	// userID's own pinned chats at mint time, "" otherwise.
	chatID string
	// agentID is the parent's chatRequest value as sent ("" = endpoint
	// default, which Chat resolves identically for the sub-run). There is
	// no model claim: every turn, sub-runs included, uses the one global
	// admin-activated chat model, which ChatService resolves itself.
	agentID string
	// subRun marks a token belonging to a sub-agent run, which the
	// callback refuses (depth limit). Nothing mints one today -- a
	// sub-run never even receives a token -- it is defense in depth.
	subRun    bool
	expiresAt time.Time
	active    int
	runs      int
}

// agentTokenStore is the in-memory table of per-turn agent tokens, same
// idea as fileTokenStore (never DB-backed: minted and consumed inside one
// process's lifetime) plus per-token run accounting.
type agentTokenStore struct {
	mu     sync.Mutex
	tokens map[string]*agentTokenRecord
}

func newAgentTokenStore() *agentTokenStore {
	return &agentTokenStore{tokens: make(map[string]*agentTokenRecord)}
}

// issue stores rec (stamping its expiry) under a fresh token and returns
// it. Expired entries are swept on the way in so the map cannot grow
// without bound (a token is minted eagerly for every user turn).
func (s *agentTokenStore) issue(rec agentTokenRecord) string {
	token := randomToken()
	now := time.Now()
	rec.expiresAt = now.Add(agentTokenTTL)
	rec.active, rec.runs = 0, 0
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, r := range s.tokens {
		if now.After(r.expiresAt) {
			delete(s.tokens, k)
		}
	}
	s.tokens[token] = &rec
	return token
}

// begin validates token and reserves one sub-run slot against it. On
// success it returns a copy of the token's claims and a release func the
// caller must call exactly once (extra calls are no-ops): release(true)
// frees the concurrency slot, release(false) additionally refunds the
// total-run budget for a request rejected before any model call ran.
func (s *agentTokenStore) begin(token string) (agentTokenRecord, func(ran bool), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.tokens[token]
	if !ok {
		return agentTokenRecord{}, nil, errAgentTokenInvalid
	}
	if time.Now().After(rec.expiresAt) {
		delete(s.tokens, token)
		return agentTokenRecord{}, nil, errAgentTokenInvalid
	}
	if rec.subRun {
		return agentTokenRecord{}, nil, errAgentTokenSubRun
	}
	if rec.active >= agentRunMaxConcurrent {
		return agentTokenRecord{}, nil, errAgentTooManyConcurrent
	}
	if rec.runs >= agentRunMaxTotal {
		return agentTokenRecord{}, nil, errAgentBudgetExhausted
	}
	rec.active++
	rec.runs++
	var once sync.Once
	release := func(ran bool) {
		once.Do(func() {
			s.mu.Lock()
			rec.active--
			if !ran {
				rec.runs--
			}
			s.mu.Unlock()
		})
	}
	return *rec, release, nil
}

// agentAccessTokenFor mints the parent turn's agent token (exported to
// stdio MCP servers as SE_AGENT_API_TOKEN) -- "" when there is no
// signed-in user or no store, in which case cmd/mcp-agent's tools report
// themselves unavailable. chatID is kept only once userOwnsChat verified
// it, same as fileAccessTokenFor.
func (h *Handler) agentAccessTokenFor(ctx context.Context, userID string, req chatRequest) string {
	if userID == "" || h.agentTokens == nil {
		return ""
	}
	rec := agentTokenRecord{userID: userID, agentID: req.AgentID}
	if req.ChatID != "" && h.userOwnsChat(ctx, userID, req.ChatID) {
		rec.chatID = req.ChatID
	}
	return h.agentTokens.issue(rec)
}

// resolveAgentArg maps the callback's optional "agent" argument to an
// enabled domain.Agent ID: an exact ID match first, else a unique
// case-insensitive name match. "" resolves to "" (use the token's agent).
// Returns errAgentUnknown (wrapped, with the available names) for
// anything unresolvable, and a plain error for a store failure.
// listEnabledAgents lists only the enabled rows, nil-safe when h.agents is
// nil -- extracted out of resolveAgentArg.
func (h *Handler) listEnabledAgents(ctx context.Context) ([]domain.Agent, error) {
	if h.agents == nil {
		return nil, nil
	}
	all, err := h.agents.ListAgents(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing agents: %w", err)
	}
	var enabled []domain.Agent
	for _, a := range all {
		if a.Enabled {
			enabled = append(enabled, a)
		}
	}
	return enabled, nil
}

// agentUnknownError builds errAgentUnknown's wrapped message, naming every
// enabled agent (sorted) as what's available -- extracted out of
// resolveAgentArg.
func agentUnknownError(arg string, enabled []domain.Agent, ambiguous bool) error {
	names := make([]string, 0, len(enabled))
	for _, a := range enabled {
		names = append(names, a.Name)
	}
	sort.Strings(names)
	avail := "none"
	if len(names) > 0 {
		avail = strings.Join(names, ", ")
	}
	if ambiguous {
		return fmt.Errorf("%w %q: name is ambiguous; available: %s", errAgentUnknown, arg, avail)
	}
	return fmt.Errorf("%w %q; available: %s", errAgentUnknown, arg, avail)
}

func (h *Handler) resolveAgentArg(ctx context.Context, arg string) (string, error) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return "", nil
	}
	enabled, err := h.listEnabledAgents(ctx)
	if err != nil {
		return "", err
	}
	for _, a := range enabled {
		if a.ID == arg {
			return a.ID, nil
		}
	}
	var byName []string
	for _, a := range enabled {
		if strings.EqualFold(a.Name, arg) {
			byName = append(byName, a.ID)
		}
	}
	if len(byName) == 1 {
		return byName[0], nil
	}
	// A model calling ask_agent/ask_agents routinely fills its optional "agent"
	// argument with the literal string "default" instead of omitting it (a very
	// common LLM habit for an optional field it has no real preference for) --
	// treat that exactly like "" (use the token's own configured agent) UNLESS
	// an admin has actually named a real agent "default", in which case the
	// name match above already returned it and this is never reached.
	if strings.EqualFold(arg, "default") {
		return "", nil
	}
	return "", agentUnknownError(arg, enabled, len(byName) > 1)
}

type agentRunRequest struct {
	Task  string `json:"task"`
	Agent string `json:"agent,omitempty"`
}

type agentRunResponse struct {
	Answer    string `json:"answer"`
	AgentID   string `json:"agent_id"`
	ToolCalls int    `json:"tool_calls"`
}

// agentBeginStatus maps begin's sentinel errors to the HTTP status.
func agentBeginStatus(err error) int {
	switch {
	case errors.Is(err, errAgentTokenSubRun):
		return http.StatusForbidden
	case errors.Is(err, errAgentTooManyConcurrent), errors.Is(err, errAgentBudgetExhausted):
		return http.StatusTooManyRequests
	default:
		return http.StatusUnauthorized
	}
}

// handleAgentRun runs ONE depth-1 sub-agent turn for cmd/mcp-agent --
// POST /account/api/agent/run, bearer-authenticated by the parent turn's
// agent token (never a session cookie, deliberately not wrapped in
// requireAuthAPI; see RoutesSearch). The sub-run is a fresh, stateless
// ChatService turn as the token's user: on the instance's active
// chat model like the parent (SkipModelEnsure -- the parent turn already
// passed the switch-in-progress check and ensured the backend), without
// any agent tools (SubAgent), and never persisted as a chat.
func (h *Handler) handleAgentRun(w http.ResponseWriter, r *http.Request) {
	// Registered without a method prefix (a "POST " pattern would 404 a
	// GET via the "/" catch-all instead of answering 405).
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	if !requireConfigured(w, h.chat != nil, "chat") {
		return
	}
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if token == "" || h.agentTokens == nil {
		http.Error(w, authRequiredMsg, http.StatusUnauthorized)
		return
	}
	rec, release, err := h.agentTokens.begin(token)
	if err != nil {
		http.Error(w, err.Error(), agentBeginStatus(err))
		return
	}
	ran := false
	defer func() { release(ran) }()

	req, ok := decodeJSON[agentRunRequest](w, r)
	if !ok {
		return
	}
	task := strings.TrimSpace(req.Task)
	if task == "" {
		http.Error(w, "task must not be empty", http.StatusBadRequest)
		return
	}
	if len(task) > agentRunMaxTaskBytes {
		http.Error(w, fmt.Sprintf("task too long: %d bytes, maximum is %d", len(task), agentRunMaxTaskBytes), http.StatusBadRequest)
		return
	}
	agentID, err := h.resolveAgentArg(r.Context(), req.Agent)
	if err != nil {
		status := http.StatusBadRequest
		if !errors.Is(err, errAgentUnknown) {
			status = http.StatusBadGateway
		}
		http.Error(w, err.Error(), status)
		return
	}
	if agentID == "" {
		agentID = rec.agentID
	}

	// r.Context() on purpose (unlike detached background work): the
	// sub-run must die when the parent turn aborts or disconnects.
	ctx, cancel := context.WithTimeout(r.Context(), agentRunTimeout)
	defer cancel()
	ran = true
	result, err := h.chat.Chat(ctx, []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: task}}, application.ChatOptions{
		UserCustomPrompt: h.userCustomPromptForUser(ctx, rec.userID),
		UserAgent:        h.userAgentForMCPFetch(), AgentID: agentID,
		UserID: rec.userID, FileAccessToken: h.fileAccessTokenFor(ctx, rec.userID, rec.chatID),
		SubAgent: true, SkipModelEnsure: true,
	})
	// Free the concurrency slot BEFORE the response is written: once the
	// client has the answer it may immediately start its next queued
	// sub-run, which must not race the deferred release into a spurious 429.
	release(ran)
	switch {
	case errors.Is(err, ports.ErrNoDefaultChatModel):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
		http.Error(w, "sub-agent timed out", http.StatusGatewayTimeout)
	case err != nil:
		http.Error(w, err.Error(), http.StatusBadGateway)
	default:
		writeJSON(w, http.StatusOK, agentRunResponse{
			Answer:    domain.TruncateWithNote(result.Answer, agentRunMaxAnswerBytes),
			AgentID:   agentID,
			ToolCalls: len(result.ToolResults),
		})
	}
}

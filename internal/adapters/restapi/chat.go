package restapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	"searchengine/internal/application"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// maxChatMessages bounds how many turns a single POST /chat body may
// carry, so a malicious client can't force an arbitrarily large call to
// the upstream model.
//
// maxChatMessageContentLength bounds only a ChatRoleUser message's own
// length (see validateChatMessages) -- the length a client actually
// AUTHORS. It deliberately does NOT apply to ChatRoleAssistant messages:
// those are the client faithfully re-sending the server's own prior
// answer as context, since POST /chat is stateless per call (chat_id
// only scopes the file-access token -- see chatRequest.ChatID's own doc
// comment; it never loads persisted history server-side). A real
// incident: one answer with a large code sample exceeded the old,
// uniformly-applied 4000-char cap, so the very next turn -- which had to
// resend that answer as history -- was rejected outright with "message
// too long" before the server ever attempted a completion call, let
// alone the tool call the user had actually asked for. maxChatMessages
// above remains the real bound on total request size/cost; a
// deliberately larger value here just keeps the user-authored cap
// closer to what a real single turn (e.g. a long pasted question) can
// legitimately need.
const (
	maxChatMessages             = 50
	maxChatMessageContentLength = 32000
	// cacheControlHeader/cacheControlNoStore: every chat endpoint here that
	// returns live, per-request state (options, job status, pending
	// approval) sets Cache-Control: no-store so a browser/proxy never
	// serves a stale copy of it.
	cacheControlHeader  = "Cache-Control"
	cacheControlNoStore = "no-store"
)

type chatRequest struct {
	Messages []domain.ChatMessage `json:"messages"`
	// AgentID, when non-empty, overrides the serving domain.ChatModel's own
	// DefaultAgentID for this question; empty means use the model's own default.
	AgentID string `json:"agent_id,omitempty"`
	// ChatID, when non-empty, names the pinned PersistedChat this turn
	// belongs to -- fileAccessTokenFor scopes the turn's file-access token
	// to it. Ignored unless it's actually one of this user's own pinned chats.
	ChatID string `json:"chat_id,omitempty"`
	// Thinking is this chat's thinking-toggle value; nil follows the active
	// model's default, and a model without the switch ignores it.
	Thinking *bool `json:"thinking,omitempty"`
	// Sampling holds this chat's own sampling overrides (unset fields follow
	// the model; max_tokens is clamped to the model's configured ceiling).
	Sampling domain.ChatSampling `json:"sampling"`
	// RequestID is an optional client-generated idempotency key (1..64 chars
	// of [A-Za-z0-9_-]): a repeated POST with the same key from the same user
	// returns the original job instead of starting a second turn -- closes
	// the "request reached the server but the response was lost" gap on a
	// flaky phone connection.
	RequestID string `json:"request_id,omitempty"`
}

// maxChatRequestIDLen bounds chatRequest.RequestID.
const maxChatRequestIDLen = 64

type chatResponse struct {
	Answer string `json:"answer"`
	// EmptyAnswer is true when the model returned an empty answer even after
	// the server's retries (answer is then ""). The chat UI shows a
	// display-only notice for it; nothing is appended to the pinned chat.
	// Omitted (reads false) otherwise.
	EmptyAnswer bool `json:"empty_answer,omitempty"`
	// ContextTrimmed is true when older messages were dropped server-side
	// to fit the token budget -- omitted (reads false) when nothing was trimmed.
	ContextTrimmed bool `json:"context_trimmed,omitempty"`
	// ToolResults carries one entry per tool call the model made this turn
	// -- omitted when no MCP servers are configured or none was called.
	ToolResults []toolCallResultResponse `json:"tool_results,omitempty"`
	// Thinking carries the model's reasoning text (one block per upstream
	// completion that produced any), for the chat UI to show collapsed like a
	// tool result -- omitted when thinking is off or the backend returned
	// none. Display-only: never part of the next turn's request or the
	// model's context, and returned only to the job's own owner (jobs are
	// owner-scoped). A pinned chat stores it (bounded, see
	// domain.SanitizeMessageExtras) on the saved assistant message so it
	// survives a reload.
	Thinking []thinkingBlockResponse `json:"thinking,omitempty"`
	// TokenUsage is this turn's estimated context breakdown -- always
	// present, so the chat UI can show it for every answer.
	TokenUsage chatTokenUsageResponse `json:"token_usage"`
}

// chatTokenUsageResponse mirrors application.TokenUsage's field
// names/types/order exactly, so a plain type conversion works in handleChat.
type chatTokenUsageResponse struct {
	GlobalPromptTokens int `json:"global_prompt_tokens"`
	UserPromptTokens   int `json:"user_prompt_tokens"`
	AgentPromptTokens  int `json:"agent_prompt_tokens"`
	ToolPromptTokens   int `json:"tool_prompt_tokens"`
	// ToolDefinitionTokens is the estimated size of the tool definitions sent with the request.
	ToolDefinitionTokens int `json:"tool_definition_tokens"`
	HistoryTokens        int `json:"history_tokens"`
	MaxContextTokens     int `json:"max_context_tokens,omitempty"`
}

// toolCallResultResponse is the wire shape of one domain.ToolCallResult.
type toolCallResultResponse struct {
	ToolName  string `json:"tool_name"`
	Arguments string `json:"arguments,omitempty"`
	Output    string `json:"output,omitempty"`
	Err       string `json:"err,omitempty"`
	// Round lets the client interleave this result with the thinking blocks
	// (thinkingBlockResponse.Round) of the same turn in chronological order.
	Round int `json:"round"`
}

// thinkingBlockResponse is the wire shape of one domain.ReasoningBlock.
type thinkingBlockResponse struct {
	Round int    `json:"round"`
	Text  string `json:"text"`
}

func toThinkingBlockResponses(blocks []domain.ReasoningBlock) []thinkingBlockResponse {
	return mapSlice(blocks, func(b domain.ReasoningBlock) thinkingBlockResponse {
		return thinkingBlockResponse{Round: b.Round, Text: b.Text}
	})
}

// toToolCallResultResponses' empty-input case returns a zero-length
// (non-nil) slice, which is fine: omitempty treats it as empty either way.
func toToolCallResultResponses(results []domain.ToolCallResult) []toolCallResultResponse {
	return mapSlice(results, func(r domain.ToolCallResult) toolCallResultResponse {
		return toolCallResultResponse{ToolName: r.ToolName, Arguments: r.Arguments, Output: r.Output, Err: r.Err, Round: r.Round}
	})
}

// userCustomPromptFor resolves the session's custom chat prompt for
// injection into ChatOptions -- empty for no session, unconfigured
// h.users, or any lookup error. Best-effort and silent by design: a
// personalization nicety should never fail an otherwise-working turn.
func (h *Handler) userCustomPromptFor(r *http.Request) string {
	_, userID, ok := h.sessionRoleFor(r)
	if !ok {
		return ""
	}
	return h.userCustomPromptForUser(r.Context(), userID)
}

// userCustomPromptForUser is userCustomPromptFor for an already-resolved
// userID (the agent-run callback has the token's user, not a session).
func (h *Handler) userCustomPromptForUser(ctx context.Context, userID string) string {
	if userID == "" || h.users == nil {
		return ""
	}
	u, err := h.users.GetUser(ctx, userID)
	if err != nil {
		return ""
	}
	return u.CustomPrompt
}

// userAgentForMCPFetch reads the admin-configured User-Agent (same
// *domain.OperationalSettings crawls use) so mcp-web's "web_fetch" sends it
// instead of its own default. Nil-safe, like every h.<dependency> here.
func (h *Handler) userAgentForMCPFetch() string {
	if h.opSettings == nil {
		return ""
	}
	return h.opSettings.Get().UserAgent
}

// fileAccessTokenFor mints a short-lived bearer token for userID, letting
// cmd/mcp-files call back as this turn's user -- empty if userID is empty
// or h.files/h.fileTokens aren't configured. chatID is baked in only once
// verified via userOwnsChat; an unowned/nonexistent chatID is silently
// dropped rather than trusted, since mcp-files trusts a token's chatID unconditionally.
func (h *Handler) fileAccessTokenFor(ctx context.Context, userID, chatID string) string {
	if userID == "" || h.fileTokens == nil {
		return ""
	}
	if chatID != "" && !h.userOwnsChat(ctx, userID, chatID) {
		chatID = ""
	}
	return h.fileTokens.issue(userID, chatID)
}

// validateChatMessages enforces handleChat's constraints: bounded message
// count, a ChatRoleUser message's own bounded length (see
// maxChatMessageContentLength's own doc comment for why a
// ChatRoleAssistant message is exempt), only ChatRoleUser/ChatRoleAssistant,
// no tool-call fields, and well-formed display-only extras (see
// validateChatMessage). handleChat then drops the extras (StripMessageExtras)
// before the history is used for anything.
func validateChatMessages(messages []domain.ChatMessage) error {
	if len(messages) == 0 {
		return errors.New("messages must not be empty")
	}
	if len(messages) > maxChatMessages {
		return errors.New("too many messages")
	}
	for _, m := range messages {
		if m.Role == domain.ChatRoleUser && len(m.Content) > maxChatMessageContentLength {
			return errors.New("message too long")
		}
		if err := validateChatMessage(m); err != nil {
			return err
		}
	}
	return nil
}

// validateChatMessage checks one client-submitted message: only
// ChatRoleUser/ChatRoleAssistant, no tool-call fields, and the display-only
// thinking/tool_results extras only on an assistant message with a sane shape
// (a positive round per thinking block, a tool_name per tool result). Sizes
// are not rejected here: domain.SanitizeHistoryExtras truncates them.
func validateChatMessage(m domain.ChatMessage) error {
	if m.Role != domain.ChatRoleUser && m.Role != domain.ChatRoleAssistant {
		return errors.New("invalid role")
	}
	if len(m.ToolCalls) > 0 || m.ToolCallID != "" {
		return errors.New("tool_calls/tool_call_id are not client-settable")
	}
	if m.HasExtras() && m.Role != domain.ChatRoleAssistant {
		return errors.New("thinking/tool_results are only valid on assistant messages")
	}
	for _, b := range m.Thinking {
		if b.Round < 1 {
			return errors.New("thinking round must be a positive integer")
		}
	}
	for _, r := range m.ToolResults {
		if r.ToolName == "" {
			return errors.New("tool_results entries need a tool_name")
		}
	}
	return nil
}

// validatePersistedHistory checks a pinned chat's history on the way in
// (POST/PATCH /account/api/chats): every message passes validateChatMessage.
// Unlike a POST /chat body it may be empty and has no count or length cap
// (it is the whole stored conversation, bounded by the request body limit and
// the extras budgets instead).
func validatePersistedHistory(messages []domain.ChatMessage) error {
	for _, m := range messages {
		if err := validateChatMessage(m); err != nil {
			return err
		}
	}
	return nil
}

// carryMessageExtras returns messages with the display-only extras of the
// matching stored assistant messages put back: POST /chat history is
// role/content only (the extras are stripped), so a plain replace of the
// stored history at job start would wipe every earlier answer's thinking and
// tool blocks. A message keeps its stored extras only when the stored message
// at the same position has the same role and content.
func carryMessageExtras(messages, stored []domain.ChatMessage) []domain.ChatMessage {
	out := make([]domain.ChatMessage, len(messages))
	copy(out, messages)
	for i := range out {
		if i >= len(stored) || out[i].Role != domain.ChatRoleAssistant {
			continue
		}
		if s := stored[i]; s.Role == out[i].Role && s.Content == out[i].Content {
			out[i].Thinking, out[i].ToolResults = s.Thinking, s.ToolResults
		}
	}
	return out
}

// chatAvailableForGPUMode consults the cached (no network call --
// see GPUModeService.CachedMode's own doc comment) GPU mode and, if it's
// enabled and not currently "chat," writes a 503 explaining that plainly
// (gpu_mode_unavailable) instead of letting handleChat fall through to a
// confusing upstream connection error from httpchat. Reports true when
// the turn may proceed. A disabled/never-populated cache always reports
// available, since the vast majority of deployments never turn this
// feature on at all.
func (h *Handler) chatAvailableForGPUMode(w http.ResponseWriter) bool {
	if h.gpuModeService == nil {
		return true
	}
	st, enabled := h.gpuModeService.CachedMode()
	if !enabled || (st.Mode == domain.GPUModeChat && !st.InProgress) {
		return true
	}
	writeJSON(w, http.StatusServiceUnavailable, map[string]any{
		"error":       "gpu_mode_unavailable",
		"mode":        st.Mode,
		"in_progress": st.InProgress,
	})
	return false
}

// validateChatSampling range-checks a per-chat sampling override with
// domain.ChatSampling.Validate; the message is rewritten to the wire names
// (max_tokens, not the admin field's max_output_tokens) and prefixed.
func validateChatSampling(s domain.ChatSampling) error {
	if err := s.Validate(); err != nil {
		return fmt.Errorf("sampling: %s", strings.ReplaceAll(err.Error(), "max_output_tokens", "max_tokens"))
	}
	return nil
}

// validateRequestID accepts "" (none) or 1..maxChatRequestIDLen characters of
// [A-Za-z0-9_-].
func validateRequestID(id string) error {
	if len(id) > maxChatRequestIDLen {
		return errors.New("request_id too long")
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return errors.New("request_id may only contain letters, digits, '_' and '-'")
		}
	}
	return nil
}

// chatJobOwner is the key chat jobs are scoped by: the session's userID
// (admin sessions have one too), or a hash of the session cookie for a
// session without a user. false when there is no valid session cookie.
func (h *Handler) chatJobOwner(r *http.Request) (owner string, ok bool) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil {
		return "", false
	}
	if _, userID, valid := h.sessionRoleFor(r); !valid {
		return "", false
	} else if userID != "" {
		return userID, true
	}
	sum := sha256.Sum256([]byte(c.Value))
	return "s:" + hex.EncodeToString(sum[:]), true
}

// writeChatTurnUnavailable maps ErrNoDefaultChatModel/ErrChatModelSwitching
// to the synchronous 503 bodies POST /chat has always used, reporting
// whether err was one of them.
func writeChatTurnUnavailable(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, ports.ErrNoDefaultChatModel):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	case errors.Is(err, ports.ErrChatModelSwitching):
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": "gpu_mode_unavailable", "mode": domain.GPUModeChat, "in_progress": true,
		})
	default:
		return false
	}
	return true
}

// chatJobFailureFor maps a Chat error to a job failure: the same errors.Is
// mapping POST /chat used to apply synchronously, plus status_code.
func chatJobFailureFor(err error) *chatJobFailure {
	switch {
	case errors.Is(err, ports.ErrNoDefaultChatModel):
		return &chatJobFailure{statusCode: http.StatusServiceUnavailable, fields: map[string]any{"error": err.Error()}}
	case errors.Is(err, ports.ErrChatModelSwitching):
		return &chatJobFailure{statusCode: http.StatusServiceUnavailable, fields: map[string]any{
			"error": "gpu_mode_unavailable", "mode": domain.GPUModeChat, "in_progress": true,
		}}
	case errors.Is(err, ports.ErrChatModelSwitchFailed):
		return &chatJobFailure{statusCode: http.StatusServiceUnavailable, fields: map[string]any{
			"error": "gpu_mode_unavailable", "mode": domain.GPUModeChat, "in_progress": false, "detail": err.Error(),
		}}
	default:
		return &chatJobFailure{statusCode: http.StatusBadGateway, fields: map[string]any{"error": err.Error()}}
	}
}

// writeChatAdmissionError answers a failed chatJobStore.create.
func writeChatAdmissionError(w http.ResponseWriter, err error) {
	var busy *chatBusyError
	if errors.As(err, &busy) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "chat_busy", "job_id": busy.jobID})
		return
	}
	w.Header().Set("Retry-After", "5")
	http.Error(w, err.Error(), http.StatusTooManyRequests)
}

// startChatJob does everything a newly-created job needs before the handler
// returns: resolves everything that needs r.Context() (file/agent access
// tokens, the pinned chat's history save) and launches the turn itself on
// its own detached context (runChatJob) -- extracted out of handleChat to
// keep that function's own cognitive complexity down.
//
// Everything that needs r.Context() is resolved HERE, before the handler
// returns and the request context is cancelled: the turn itself runs
// detached (runChatJob).
func (h *Handler) startChatJob(r *http.Request, job *chatJob, req chatRequest, userID, chatID string) {
	req.ChatID = chatID
	opts := application.ChatOptions{
		UserCustomPrompt: h.userCustomPromptFor(r),
		UserAgent:        h.userAgentForMCPFetch(), AgentID: req.AgentID,
		UserID: userID, FileAccessToken: h.fileAccessTokenFor(r.Context(), userID, chatID),
		AgentAccessToken: h.agentAccessTokenFor(r.Context(), userID, req),
		Thinking:         req.Thinking, Sampling: req.Sampling,
	}
	// Persistence precedence (see runChatJob): at job start the server
	// stores the request's history -- the same full replace the page's
	// own PATCH does, but with the stored messages' thinking/tool-result
	// extras carried over, since the request has none -- so a dropped
	// connection or reload loses nothing.
	persist := false
	if chatID != "" && h.chats != nil {
		if toolSettings, err := h.saveChatHistoryAtJobStart(r.Context(), userID, chatID, req.Messages); err != nil {
			log.Printf("chat job %s: saving pinned chat %s history: %v", job.id, chatID, err)
		} else {
			persist = true
			opts.ToolSettings = toolSettings
		}
	}
	go h.runChatJob(job, req.Messages, opts, userID, chatID, persist)
}

// handleChat starts one chat turn against the admin-configured chat endpoint
// (h.chat) as a background job and answers 202 {job_id} at once -- the turn
// itself runs on a detached context, see runChatJob; the page polls GET
// /chat/jobs/{id}. A client-supplied message may only claim
// ChatRoleUser/ChatRoleAssistant -- RoleSystem/RoleTool are reserved for
// server-injected context, never client-settable, and ToolCalls/ToolCallID
// are populated only by ChatService itself. See validateChatMessages.
//
// Failures detectable up front still answer synchronously (400 validation,
// 503 GPU mode / endpoint unconfigured / model switching, 429 caps, 409
// busy chat); everything else surfaces through the job.
func (h *Handler) handleChat(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	if !requireConfigured(w, h.chat != nil, "chat") {
		return
	}
	req, ok := decodeJSON[chatRequest](w, r)
	if !ok {
		return
	}
	if err := validateChatMessages(req.Messages); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// Thinking blocks and tool results are display-only: whatever a client
	// echoes back is dropped here, before anything uses the history.
	req.Messages = domain.StripMessageExtras(req.Messages)
	if err := validateChatSampling(req.Sampling); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := validateRequestID(req.RequestID); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !h.chatAvailableForGPUMode(w) {
		return
	}
	if err := h.chat.Preflight(r.Context()); err != nil {
		if !writeChatTurnUnavailable(w, err) {
			http.Error(w, err.Error(), http.StatusBadGateway)
		}
		return
	}
	owner, ok := h.chatJobOwner(r)
	if !ok {
		http.Error(w, authRequiredMsg, http.StatusUnauthorized)
		return
	}

	_, userID, _ := h.sessionRoleFor(r)
	// chat_id only counts when it is one of this user's own pinned chats.
	chatID := ""
	if req.ChatID != "" && h.userOwnsChat(r.Context(), userID, req.ChatID) {
		chatID = req.ChatID
	}
	job, isNew, err := h.chatJobs.create(owner, chatID, req.RequestID)
	if err != nil {
		writeChatAdmissionError(w, err)
		return
	}
	if isNew {
		h.startChatJob(r, job, req, userID, chatID)
	}
	body := map[string]any{"job_id": job.id, "status": chatJobRunning}
	if job.chatID != "" {
		body["chat_id"] = job.chatID
	}
	w.Header().Set("Location", "/chat/jobs/"+job.id)
	w.Header().Set(cacheControlHeader, cacheControlNoStore)
	writeJSON(w, http.StatusAccepted, body)
}

// saveChatHistoryAtJobStart replaces the pinned chat's stored history with
// the job's own (extras-free) request history, keeping the display-only
// extras of every stored message that still matches (carryMessageExtras).
// Also returns the chat's own stored ToolSettings, so the caller can wire
// it into ChatOptions.ToolSettings for this turn -- a client never sends
// tool_settings with a plain POST /chat body (unlike Thinking/Sampling,
// which it does resend every turn from its own tab state); the only place
// a per-chat enable/network-access choice is ever recorded is the pinned
// chat record itself (set via PATCH /account/chats/{id}), so this read is
// the one place a real running turn can pick it up at all.
func (h *Handler) saveChatHistoryAtJobStart(ctx context.Context, userID, chatID string, messages []domain.ChatMessage) (map[string]domain.ChatToolSetting, error) {
	stored, err := h.chats.GetChat(ctx, userID, chatID)
	if err != nil {
		return nil, err
	}
	if err := h.chats.SetChatHistory(ctx, userID, chatID, carryMessageExtras(messages, stored.History)); err != nil {
		return nil, err
	}
	return stored.ToolSettings, nil
}

// chatPersistTimeout bounds the pinned-chat write at the end of a job (a
// fresh context: the turn's own may already be cancelled or expired).
const chatPersistTimeout = 10 * time.Second

// chatApprovalTimeout bounds how long runChatJob's OnApprovalNeeded
// closure waits for a human decision (POST /chat/jobs/{id}/approve)
// before auto-denying with a clear "timed out" reason instead of a bare
// denial. 3 minutes: long enough that someone mid-conversation, glancing
// back at the tab after being prompted, has a real chance to see and act
// on it; short enough that a forgotten/ignored prompt doesn't hold one of
// the caller's limited running-job slots (chatJobsMaxRunningPerUser, 3)
// for anywhere near chatJobMaxRuntime's own 10-minute ceiling on the whole
// turn. A var, not a const, so a test can shrink it instead of actually
// waiting 3 real minutes.
var chatApprovalTimeout = 3 * time.Minute

// maxApprovalDescriptionChars bounds buildApprovalDescription's rendered
// text, the same defensive-truncation treatment maxHookOutputCharsForModel
// gives a tool's own output -- a pathological argument blob must not blow
// up the job body a poll reads.
const maxApprovalDescriptionChars = 500

// buildApprovalDescription renders a human-readable one-line summary of a
// pending tool call for the chat UI's approval prompt: the tool name plus
// a best-effort "key=value, ..." rendering of argumentsJSON's own
// top-level fields, so a reviewer sees "run_shell(command=rm -rf /,
// cwd=/tmp)" rather than a raw, harder-to-skim JSON blob. Falls back to
// the raw JSON verbatim when it isn't a flat object (nested/array values,
// or simply not valid JSON) rather than guessing further.
func buildApprovalDescription(toolName, argumentsJSON string) string {
	return domain.TruncateWithNote(toolName+"("+summarizeToolArguments(argumentsJSON)+")", maxApprovalDescriptionChars)
}

func summarizeToolArguments(argumentsJSON string) string {
	if argumentsJSON == "" {
		return ""
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(argumentsJSON), &args); err != nil {
		return argumentsJSON
	}
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%v", k, args[k]))
	}
	return strings.Join(parts, ", ")
}

// runChatJob runs one turn to completion on job.ctx -- detached from the
// request that created it (CLAUDE.md's fire-and-forget pattern: never
// r.Context(), which cancels the instant the client disconnects) and bound
// only by chatJobMaxRuntime and DELETE /chat/jobs/{id}.
//
// Pinned-chat persistence precedence (persist is true only when the job-start
// SetChatHistory succeeded): (1) at start the request's history was
// full-replaced; (2) on success the assistant answer is appended ONLY if the
// stored history still ends at the job's user message (compare-and-set), and
// BEFORE the job is marked done, so "done" implies saved; if another writer
// changed it meanwhile the append is skipped and the page's own full-history
// resync is authoritative; (3) on error, cancel or timeout nothing is
// appended -- the user message stays saved; likewise nothing is appended when
// the answer is empty (result.EmptyAnswer). The appended assistant message
// carries the turn's thinking blocks and tool results as display-only extras
// (bounded by domain.SanitizeMessageExtras) so they survive a reload; they are
// never part of any later prompt (POST /chat and ChatService strip them).
// context_trimmed and empty_answer are not stored and reach the page through
// the job result alone.
func (h *Handler) runChatJob(job *chatJob, messages []domain.ChatMessage, opts application.ChatOptions, userID, chatID string, persist bool) {
	defer job.cancel()
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("chat job %s: panic: %v", job.id, rec)
			h.chatJobs.finish(job, chatJobOutcome{status: chatJobError, fail: &chatJobFailure{
				statusCode: http.StatusInternalServerError, fields: map[string]any{"error": "internal error"},
			}})
		}
	}()

	// Mirror the same conversions the success path below uses, just fired
	// during the turn instead of only at the end -- so a poll can render the
	// tool results/thinking gathered so far while the job is still running.
	opts.OnProgress = func(toolResults []domain.ToolCallResult, thinking []domain.ReasoningBlock, usage application.TokenUsage) {
		h.chatJobs.setPartial(job, &chatResponse{
			ToolResults: toToolCallResultResponses(toolResults),
			Thinking:    toThinkingBlockResponses(thinking),
			TokenUsage:  chatTokenUsageResponse(usage),
		})
	}
	// OnApprovalNeeded is only ever actually invoked by ChatService.Chat for
	// a tool whose owning server has RequireApproval set (see
	// application.buildToolApprovals) -- every other turn never reaches
	// this closure at all. It records the pending approval on this job
	// (visible to a concurrent poll via chatJobRunningBody.PendingApproval)
	// and blocks until one of three things resolves it: POST
	// /chat/jobs/{id}/approve delivers a decision (handleChatJobApprove ->
	// chatJobStore.resolvePendingApproval), chatApprovalTimeout elapses
	// with no decision (auto-deny, a clear timeout reason rather than a
	// bare "denied"), or the job's own context ends first (the turn itself
	// was cancelled or hit chatJobMaxRuntime while still waiting).
	opts.OnApprovalNeeded = func(ctx context.Context, serverName, toolName, argumentsJSON string) (bool, error) {
		p := h.chatJobs.setPendingApproval(job, serverName, toolName, buildApprovalDescription(toolName, argumentsJSON))
		if p == nil {
			return false, errors.New("chat job is no longer running")
		}
		select {
		case approved := <-p.decision:
			return approved, nil
		case <-time.After(chatApprovalTimeout):
			h.chatJobs.clearPendingApproval(job)
			return false, errors.New("timed out waiting for approval")
		case <-ctx.Done():
			h.chatJobs.clearPendingApproval(job)
			return false, ctx.Err()
		}
	}
	result, err := h.chat.Chat(job.ctx, messages, opts)
	if h.finishInterruptedChatJob(job) {
		return
	}
	if err != nil {
		h.chatJobs.finish(job, chatJobOutcome{status: chatJobError, fail: chatJobFailureFor(err)})
		return
	}
	resp := chatResponse{
		Answer: result.Answer, EmptyAnswer: result.EmptyAnswer, ContextTrimmed: result.ContextTrimmed,
		ToolResults: toToolCallResultResponses(result.ToolResults),
		Thinking:    toThinkingBlockResponses(result.Thinking),
		TokenUsage:  chatTokenUsageResponse(result.TokenUsage),
	}
	// An empty answer is never stored: the history must not gain an empty
	// assistant message (the page shows a display-only notice instead).
	if persist && result.Answer != "" && h.chatJobs.isRunning(job) {
		ctx, cancel := context.WithTimeout(context.Background(), chatPersistTimeout)
		applied, perr := h.chats.AppendChatMessageIfHistoryUnchanged(ctx, userID, chatID, messages,
			domain.SanitizeMessageExtras(domain.ChatMessage{
				Role: domain.ChatRoleAssistant, Content: result.Answer,
				Thinking: result.Thinking, ToolResults: domain.ToolResultRecords(result.ToolResults),
			}), domain.ChatTokenUsage(result.TokenUsage))
		cancel()
		if perr != nil || !applied {
			log.Printf("chat job %s: assistant message not appended to pinned chat %s (applied=%v err=%v)", job.id, chatID, applied, perr)
		}
	}
	h.chatJobs.finish(job, chatJobOutcome{status: chatJobDone, result: &resp})
}

// finishInterruptedChatJob classifies a turn whose context ended -- even when
// Chat returned a result, since a partial one must not count as success.
// Cancel (DELETE) wins over the deadline. It reports whether the job was
// finished here.
func (h *Handler) finishInterruptedChatJob(job *chatJob) bool {
	switch ctxErr := job.ctx.Err(); {
	case h.chatJobs.cancelWasRequested(job) || errors.Is(ctxErr, context.Canceled):
		h.chatJobs.finish(job, chatJobOutcome{status: chatJobCancelled})
	case errors.Is(ctxErr, context.DeadlineExceeded):
		h.chatJobs.finish(job, chatJobOutcome{status: chatJobError, fail: chatJobTimeoutFailure()})
	default:
		return false
	}
	return true
}

// chatJobBase is the part of every job body: id, status, optional chat_id
// and timestamps. Extra, state-specific fields are layered on by the writers
// below.
type chatJobBase struct {
	JobID      string `json:"job_id"`
	Status     string `json:"status"`
	ChatID     string `json:"chat_id,omitempty"`
	StartedAt  string `json:"started_at,omitempty"`
	FinishedAt string `json:"finished_at,omitempty"`
}

func chatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func (v chatJobView) base() chatJobBase {
	b := chatJobBase{JobID: v.id, Status: v.status, ChatID: v.chatID, StartedAt: chatTime(v.startedAt)}
	if v.status != chatJobRunning {
		b.FinishedAt = chatTime(v.finishedAt)
	}
	return b
}

// chatJobDoneBody flattens chatResponse into the job body.
type chatJobDoneBody struct {
	chatJobBase
	chatResponse
}

// chatJobRunningBody adds the elapsed time to a running job's body, plus
// (once the turn has made any progress) a snapshot of the tool results and
// thinking gathered so far, so the page can show them live instead of only
// once the job reaches a terminal state (see chatJobStore.setPartial).
// ToolResults/Thinking reuse chatResponse's own field types/json-tags
// exactly, so the wire shape matches between a running and a done job; a
// running job with nothing yet has them omitted entirely (empty slice,
// omitempty), same as today. TokenUsage is a pointer here (unlike
// chatResponse's own always-present value field) specifically so it, too,
// can be omitted while no progress has been reported yet.
type chatJobRunningBody struct {
	chatJobBase
	ElapsedSeconds int                      `json:"elapsed_seconds"`
	ToolResults    []toolCallResultResponse `json:"tool_results,omitempty"`
	Thinking       []thinkingBlockResponse  `json:"thinking,omitempty"`
	TokenUsage     *chatTokenUsageResponse  `json:"token_usage,omitempty"`
	// PendingApproval is set only while a RequireApproval tool call is
	// blocked waiting on POST /chat/jobs/{id}/approve -- see
	// chatJobStore.pendingApproval and runChatJob's OnApprovalNeeded
	// closure. Omitted (absent) the rest of the time, same convention as
	// every other optional field here.
	PendingApproval *pendingApprovalResponse `json:"pending_approval,omitempty"`
}

// pendingApprovalResponse is the wire shape of one chatJobStore.
// pendingApproval, naming the owning server/tool and a human-readable
// rendering of the call (see buildApprovalDescription) -- never the raw
// arguments JSON directly, so the chat UI never needs its own
// argument-formatting logic.
type pendingApprovalResponse struct {
	ServerName  string `json:"server_name"`
	ToolName    string `json:"tool_name"`
	Description string `json:"description"`
}

// writeNoStoreJSON is writeJSON with Cache-Control: no-store, for job and
// option bodies that must never be served from a cache.
func writeNoStoreJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set(cacheControlHeader, cacheControlNoStore)
	writeJSON(w, status, v)
}

// jobBody renders a snapshot as its poll response body.
func (v chatJobView) body() any {
	switch v.status {
	case chatJobRunning:
		rb := chatJobRunningBody{chatJobBase: v.base(), ElapsedSeconds: int(v.now.Sub(v.startedAt).Seconds())}
		if v.partial != nil {
			if len(v.partial.ToolResults) > 0 {
				rb.ToolResults = v.partial.ToolResults
			}
			if len(v.partial.Thinking) > 0 {
				rb.Thinking = v.partial.Thinking
			}
			usage := v.partial.TokenUsage
			rb.TokenUsage = &usage
		}
		if v.pendingApproval != nil {
			rb.PendingApproval = &pendingApprovalResponse{
				ServerName: v.pendingApproval.serverName, ToolName: v.pendingApproval.toolName,
				Description: v.pendingApproval.description,
			}
		}
		return rb
	case chatJobDone:
		return chatJobDoneBody{chatJobBase: v.base(), chatResponse: *v.result}
	case chatJobError:
		body := map[string]any{}
		b := v.base()
		body["job_id"], body["status"], body["started_at"], body["finished_at"] = b.JobID, b.Status, b.StartedAt, b.FinishedAt
		if b.ChatID != "" {
			body["chat_id"] = b.ChatID
		}
		for k, val := range v.fail.fields {
			body[k] = val
		}
		body["status_code"] = v.fail.statusCode
		return body
	default:
		return v.base()
	}
}

const chatJobNotFound = "chat job not found"

// handleChatJobGet reports one of the caller's own jobs. HTTP 200 for any
// existing job -- its state is in the body; unknown, foreign and expired ids
// are all 404, never telling them apart.
func (h *Handler) handleChatJobGet(w http.ResponseWriter, r *http.Request) {
	owner, ok := h.chatJobOwner(r)
	if !ok {
		http.Error(w, authRequiredMsg, http.StatusUnauthorized)
		return
	}
	v, found := h.chatJobs.get(owner, r.PathValue("id"))
	if !found {
		w.Header().Set(cacheControlHeader, cacheControlNoStore)
		http.Error(w, chatJobNotFound, http.StatusNotFound)
		return
	}
	writeNoStoreJSON(w, http.StatusOK, v.body())
}

// handleChatJobDelete cancels one of the caller's running jobs (idempotent:
// an already-finished job answers 200 with its unchanged status).
func (h *Handler) handleChatJobDelete(w http.ResponseWriter, r *http.Request) {
	owner, ok := h.chatJobOwner(r)
	if !ok {
		http.Error(w, authRequiredMsg, http.StatusUnauthorized)
		return
	}
	v, found := h.chatJobs.requestCancel(owner, r.PathValue("id"))
	if !found {
		w.Header().Set(cacheControlHeader, cacheControlNoStore)
		http.Error(w, chatJobNotFound, http.StatusNotFound)
		return
	}
	writeNoStoreJSON(w, http.StatusOK, map[string]string{"job_id": v.id, "status": v.status})
}

// chatJobApproveRequest is POST /chat/jobs/{id}/approve's body.
type chatJobApproveRequest struct {
	Approved bool `json:"approved"`
}

// msgNoPendingApproval is handleChatJobApprove's 409 body for a job that
// exists but has nothing awaiting a decision right now (already resolved,
// timed out, or there never was one this turn).
const msgNoPendingApproval = "no pending approval for this chat job"

// handleChatJobApprove resolves one of the caller's own running jobs'
// current pending approval (see chatJobStore.pendingApproval) -- the same
// ownership check GET /chat/jobs/{id} uses (chatJobOwner), since this is
// just another action on an already-owned job, not a new resource. 404 for
// an unknown/foreign/expired id (indistinguishable, same as every other
// job endpoint); 409 if the job exists but has no pending approval right
// now, same "nothing to act on" convention handleChatJobDelete's
// idempotent-on-a-finished-job behavior doesn't need but this genuinely
// does (unlike cancelling a finished job, approving when there's nothing
// to approve is a real client error worth surfacing distinctly).
func (h *Handler) handleChatJobApprove(w http.ResponseWriter, r *http.Request) {
	owner, ok := h.chatJobOwner(r)
	if !ok {
		http.Error(w, authRequiredMsg, http.StatusUnauthorized)
		return
	}
	req, ok := decodeJSON[chatJobApproveRequest](w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	resolved, found := h.chatJobs.resolvePendingApproval(owner, id, req.Approved)
	if !found {
		w.Header().Set(cacheControlHeader, cacheControlNoStore)
		http.Error(w, chatJobNotFound, http.StatusNotFound)
		return
	}
	if !resolved {
		w.Header().Set(cacheControlHeader, cacheControlNoStore)
		http.Error(w, msgNoPendingApproval, http.StatusConflict)
		return
	}
	writeNoStoreJSON(w, http.StatusOK, map[string]any{"job_id": id, "approved": req.Approved})
}

// chatJobSummary is one GET /chat/jobs entry: no answers.
type chatJobSummary struct {
	JobID      string `json:"job_id"`
	Status     string `json:"status"`
	ChatID     string `json:"chat_id,omitempty"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at,omitempty"`
}

// handleChatJobList lists the caller's own jobs still in the store, newest
// first, optionally for one ?chat_id= -- the page uses it after a reload to
// resume polling a running turn.
func (h *Handler) handleChatJobList(w http.ResponseWriter, r *http.Request) {
	if !requireGetOrHead(w, r) {
		return
	}
	owner, ok := h.chatJobOwner(r)
	if !ok {
		http.Error(w, authRequiredMsg, http.StatusUnauthorized)
		return
	}
	views := h.chatJobs.list(owner, r.URL.Query().Get("chat_id"))
	out := make([]chatJobSummary, len(views))
	for i, v := range views {
		out[i] = chatJobSummary{JobID: v.id, Status: v.status, ChatID: v.chatID, StartedAt: chatTime(v.startedAt)}
		if v.status != chatJobRunning {
			out[i].FinishedAt = chatTime(v.finishedAt)
		}
	}
	writeNoStoreJSON(w, http.StatusOK, out)
}

// chatOptionsRange is one sampling parameter's valid range; a zero bound is
// omitted where it does not apply.
type chatOptionsRange struct {
	Min          *float64 `json:"min,omitempty"`
	MinExclusive *float64 `json:"min_exclusive,omitempty"`
	Max          *float64 `json:"max,omitempty"`
}

type chatOptionsResponse struct {
	Thinking struct {
		Supported bool `json:"supported"`
		Default   bool `json:"default"`
	} `json:"thinking"`
	Sampling chatOptionsSampling `json:"sampling"`
}

type chatOptionsSampling struct {
	Temperature *float64 `json:"temperature"`
	TopP        *float64 `json:"top_p"`
	TopK        *int     `json:"top_k"`
	MaxTokens   *int     `json:"max_tokens"`
	Ranges      struct {
		Temperature chatOptionsRange `json:"temperature"`
		TopP        chatOptionsRange `json:"top_p"`
		TopK        chatOptionsRange `json:"top_k"`
		MaxTokens   chatOptionsRange `json:"max_tokens"`
	} `json:"ranges"`
	// MaxTokensCeiling is the model's configured max_tokens: the most a chat
	// may request (a larger request is clamped to it); null when unbounded.
	MaxTokensCeiling *int `json:"max_tokens_ceiling"`
}

func fptrOf(v float64) *float64 { return &v }

// handleChatOptions describes what a chat may tune on the ACTIVE model:
// whether it has a thinking switch (and its default) and the model's own
// sampling defaults with the valid ranges. It never names the model, its
// upstream id or any endpoint detail -- the active model is the admin's
// choice, not the user's.
func (h *Handler) handleChatOptions(w http.ResponseWriter, r *http.Request) {
	if !requireGetOrHead(w, r) {
		return
	}
	if !requireConfigured(w, h.chat != nil, "chat") {
		return
	}
	settings, err := h.chat.ModelSettings(r.Context())
	if errors.Is(err, ports.ErrNoDefaultChatModel) {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	var out chatOptionsResponse
	out.Thinking.Supported = settings.Thinking.Supported
	// Default always mirrors Supported -- see domain.ChatModel.Settings'
	// own doc comment: thinking defaults on for every user whenever the
	// model supports it, no separate admin toggle for that.
	out.Thinking.Default = settings.Thinking.Supported
	s := &out.Sampling
	s.Temperature, s.TopP, s.TopK, s.MaxTokens = settings.Sampling.Temperature, settings.Sampling.TopP, settings.Sampling.TopK, settings.Sampling.MaxOutputTokens
	s.MaxTokensCeiling = settings.Sampling.MaxOutputTokens
	s.Ranges.Temperature = chatOptionsRange{Min: fptrOf(domain.ChatTemperatureMin), Max: fptrOf(domain.ChatTemperatureMax)}
	s.Ranges.TopP = chatOptionsRange{MinExclusive: fptrOf(0), Max: fptrOf(domain.ChatTopPMax)}
	s.Ranges.TopK = chatOptionsRange{Min: fptrOf(domain.ChatTopKMin)}
	s.Ranges.MaxTokens = chatOptionsRange{Min: fptrOf(domain.ChatMaxTokensMin)}
	if r.Method == http.MethodHead {
		w.Header().Set(cacheControlHeader, cacheControlNoStore)
		return
	}
	writeNoStoreJSON(w, http.StatusOK, out)
}

// publicAgentResponse is the minimal, browser-facing shape of a
// domain.Agent -- narrower than admin.go's agentResponse (no
// mcp_server_ids/enabled): just enough to populate a dropdown.
type publicAgentResponse struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// handleChatAgents lists every enabled agent for the chat page's picker --
// unlike /admin/api/agents, reachable by any signed-in session, not just
// admin. Nil-safe: no agents configured just means an empty list, never an error.
func (h *Handler) handleChatAgents(w http.ResponseWriter, r *http.Request) {
	if !requireGetOrHead(w, r) {
		return
	}
	out := []publicAgentResponse{}
	if h.agents != nil {
		if agents, err := h.agents.ListAgents(r.Context()); err == nil {
			for _, a := range agents {
				if a.Enabled {
					out = append(out, publicAgentResponse{ID: a.ID, Name: a.Name, Description: a.Description})
				}
			}
		}
	}
	if r.Method == http.MethodHead {
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// chatMCPToolResponse is one entry of GET /chat/mcp-tools' array response --
// the live catalog of MCP tools available to the signed-in user's effective
// agent/server scope, with no completion call run (see
// ChatService.ListAvailableTools). Backs the new per-chat tool-settings
// folding box: the frontend fetches this once to know which toggles to
// render, then stores the user's choices via pinnedChatRequest.ToolSettings.
type chatMCPToolResponse struct {
	ServerID   string `json:"server_id"`
	ServerName string `json:"server_name"`
	ToolName   string `json:"tool_name"`
	// NetworkRelevant is true only for a tool whose server is a "stdio"
	// MCPServer (see domain.ChatToolSetting.NetworkEnabled's own doc
	// comment for why only that transport has a per-call network choice
	// to narrow) -- an "http"/relay server's tools are never network
	// relevant here, even though they obviously use the network, since
	// that access isn't something a per-tool toggle controls.
	NetworkRelevant bool `json:"network_relevant"`
}

// mcpServerTransports maps every admin-catalog server ID to its Transport,
// for handleChatMCPTools' NetworkRelevant computation -- domain.MCPTool
// itself carries no transport, only its origin ServerID, so this is a
// second, separate lookup rather than something ListAvailableTools' own
// return already has. Deliberately only the admin catalog, not also the
// caller's own self-service rows (unlike selectActiveServers' own two-store
// lookup): selectActiveServers force-filters every self-service row to
// Transport "http" before it can ever become an active server (see its own
// doc comment), so a self-service row's tools can never be "stdio" and
// never need this lookup at all. Best-effort, same as selectActiveServers:
// a lookup error just leaves this empty, never fails the caller.
func (h *Handler) mcpServerTransports(ctx context.Context) map[string]string {
	out := map[string]string{}
	if h.mcpServers != nil {
		if servers, err := h.mcpServers.ListMCPServers(ctx); err == nil {
			for _, s := range servers {
				out[s.ID] = s.Transport
			}
		}
	}
	return out
}

// handleChatMCPTools backs the chat page's per-tool settings folding box: it
// discovers every MCP tool available to the caller's agent/server scope,
// without running a chat turn, so the page can render an enable/network
// toggle per tool -- including one already explicitly disabled for a chat,
// since that state has to round-trip through the toggle too (unlike a real
// turn, nothing here is filtered by an existing PersistedChat.ToolSettings).
// Same authentication as POST /chat; an optional ?agent_id= narrows scope
// the same way chatRequest.AgentID does.
func (h *Handler) handleChatMCPTools(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, h.chat != nil, "chat") {
		return
	}
	_, userID, ok := h.sessionRoleFor(r)
	if !ok || userID == "" {
		http.Error(w, authRequiredMsg, http.StatusUnauthorized)
		return
	}
	opts := application.ChatOptions{
		AgentID: r.URL.Query().Get("agent_id"), UserID: userID,
		UserAgent: h.userAgentForMCPFetch(),
	}
	tools, err := h.chat.ListAvailableTools(r.Context(), opts)
	if errors.Is(err, ports.ErrNoDefaultChatModel) {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	transports := h.mcpServerTransports(r.Context())
	out := make([]chatMCPToolResponse, 0, len(tools))
	for _, tl := range tools {
		out = append(out, chatMCPToolResponse{
			ServerID: tl.ServerID, ServerName: tl.ServerName, ToolName: tl.Name,
			NetworkRelevant: transports[tl.ServerID] == "stdio",
		})
	}
	writeNoStoreJSON(w, http.StatusOK, out)
}

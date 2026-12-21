package restapi

import (
	"context"
	"errors"
	"net/http"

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
)

type chatRequest struct {
	Messages []domain.ChatMessage `json:"messages"`
	// WebSearch, when present, overrides the admin default for this
	// question: it gates GatedByWebSearch MCP servers, not a direct search.
	// Omitted (nil) falls back to domain.ChatEndpoint.WebSearchEnabled.
	WebSearch *bool `json:"web_search,omitempty"`
	// AgentID, when non-empty, overrides domain.ChatEndpoint.DefaultAgentID
	// for this question; empty means use the endpoint's own default.
	AgentID string `json:"agent_id,omitempty"`
	// ChatID, when non-empty, names the pinned PersistedChat this turn
	// belongs to -- fileAccessTokenFor scopes the turn's file-access token
	// to it. Ignored unless it's actually one of this user's own pinned chats.
	ChatID string `json:"chat_id,omitempty"`
	// ModelID, when non-empty, names an enabled chat_models row to use for
	// this turn instead of the endpoint default.
	ModelID string `json:"model_id,omitempty"`
}

type chatResponse struct {
	Answer string `json:"answer"`
	// ContextTrimmed is true when older messages were dropped server-side
	// to fit the token budget -- omitted (reads false) when nothing was trimmed.
	ContextTrimmed bool `json:"context_trimmed,omitempty"`
	// ToolResults carries one entry per tool call the model made this turn
	// -- omitted when no MCP servers are configured or none was called.
	ToolResults []toolCallResultResponse `json:"tool_results,omitempty"`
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
	HistoryTokens      int `json:"history_tokens"`
	MaxContextTokens   int `json:"max_context_tokens,omitempty"`
}

// toolCallResultResponse is the wire shape of one domain.ToolCallResult.
type toolCallResultResponse struct {
	ToolName  string `json:"tool_name"`
	Arguments string `json:"arguments,omitempty"`
	Output    string `json:"output,omitempty"`
	Err       string `json:"err,omitempty"`
}

// toToolCallResultResponses' empty-input case returns a zero-length
// (non-nil) slice, which is fine: omitempty treats it as empty either way.
func toToolCallResultResponses(results []domain.ToolCallResult) []toolCallResultResponse {
	return mapSlice(results, func(r domain.ToolCallResult) toolCallResultResponse {
		return toolCallResultResponse{ToolName: r.ToolName, Arguments: r.Arguments, Output: r.Output, Err: r.Err}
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
// no tool-call fields.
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
		if m.Role != domain.ChatRoleUser && m.Role != domain.ChatRoleAssistant {
			return errors.New("invalid role")
		}
		if len(m.ToolCalls) > 0 || m.ToolCallID != "" {
			return errors.New("tool_calls/tool_call_id are not client-settable")
		}
	}
	return nil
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

// handleChat answers one chat turn against the admin-configured chat
// endpoint (h.chat). A client-supplied message may only claim
// ChatRoleUser/ChatRoleAssistant -- RoleSystem/RoleTool are reserved for
// server-injected context, never client-settable, and ToolCalls/ToolCallID
// are populated only by ChatService itself. See validateChatMessages.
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
	if !h.chatAvailableForGPUMode(w) {
		return
	}

	_, userID, _ := h.sessionRoleFor(r)
	result, err := h.chat.Chat(r.Context(), req.Messages, application.ChatOptions{
		WebSearch: req.WebSearch, UserCustomPrompt: h.userCustomPromptFor(r),
		UserAgent: h.userAgentForMCPFetch(), AgentID: req.AgentID, ModelID: req.ModelID,
		UserID: userID, FileAccessToken: h.fileAccessTokenFor(r.Context(), userID, req.ChatID),
		AgentAccessToken: h.agentAccessTokenFor(r.Context(), userID, req),
	})
	if errors.Is(err, ports.ErrChatEndpointNotConfigured) {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if errors.Is(err, ports.ErrChatModelUnavailable) {
		http.Error(w, "model not available", http.StatusBadRequest)
		return
	}
	if errors.Is(err, ports.ErrChatModelSwitching) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": "gpu_mode_unavailable", "mode": domain.GPUModeChat, "in_progress": true,
		})
		return
	}
	if errors.Is(err, ports.ErrChatModelSwitchFailed) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": "gpu_mode_unavailable", "mode": domain.GPUModeChat, "in_progress": false,
			"detail": err.Error(),
		})
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, http.StatusOK, chatResponse{
		Answer: result.Answer, ContextTrimmed: result.ContextTrimmed,
		ToolResults: toToolCallResultResponses(result.ToolResults),
		TokenUsage:  chatTokenUsageResponse(result.TokenUsage),
	})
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

// publicChatModelResponse is the browser-facing shape of one picker entry --
// no upstream model id or other admin-only fields.
type publicChatModelResponse struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Default bool   `json:"default"`
}

// handleChatModels lists the chat model picker's entries for any signed-in
// session: a synthetic first entry (id "" = the endpoint default) when the
// chat endpoint is configured, then every enabled allow-list row in order.
// A nil store yields just the synthetic default (or [] if unconfigured).
func (h *Handler) handleChatModels(w http.ResponseWriter, r *http.Request) {
	if !requireGetOrHead(w, r) {
		return
	}
	out := []publicChatModelResponse{}
	if h.chatEndpoints != nil {
		if ep, err := h.chatEndpoints.GetChatEndpoint(r.Context()); err == nil && ep.Model != "" {
			out = append(out, publicChatModelResponse{Name: "Default (" + ep.Model + ")", Default: true})
		}
	}
	if h.chatModels != nil {
		models, err := h.chatModels.ListChatModels(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		for _, m := range models {
			if m.Enabled {
				out = append(out, publicChatModelResponse{ID: m.ID, Name: m.Name})
			}
		}
	}
	if r.Method == http.MethodHead {
		return
	}
	writeJSON(w, http.StatusOK, out)
}

package restapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

const (
	accountChatsFeatureName = "chats"
	accountChatNotFound     = "chat not found"
	// maxPinnedChatBodyBytes bounds a POST/PATCH /account/api/chats body (the
	// whole conversation, including the bounded thinking/tool-result extras of
	// every assistant message: at most domain.MaxHistoryExtrasBytes of them).
	// Bigger bodies are answered 413. packaging/nginx/searchengine.conf raises
	// nginx's client_max_body_size for this path to match.
	maxPinnedChatBodyBytes = 16 << 20
)

// pinnedChatRequest is the wire shape POST/PATCH /account/api/chats accepts --
// History reuses domain.ChatMessage's JSON shape directly, so syncing a tab
// is a straight round trip of what index.js already holds in memory: role and
// content, plus (assistant messages only) the display-only thinking and
// tool_results extras, which are bounded on the way in
// (domain.SanitizeHistoryExtras) and never reach a model prompt.
type pinnedChatRequest struct {
	Title   string               `json:"title"`
	AgentID string               `json:"agent_id"`
	History []domain.ChatMessage `json:"history"`
	// Thinking is the chat's own thinking toggle; null/absent follows the
	// model default. Sampling holds the chat's own overrides; null/absent
	// clears them (PATCH is a full replace).
	Thinking *bool                `json:"thinking"`
	Sampling *domain.ChatSampling `json:"sampling"`
	// WebSearch is the chat's own Web toggle; null/absent defaults true
	// (index.html's checkbox default) -- unlike Thinking there's no
	// model-dependent default to fall back to, so a request omitting it
	// isn't "unset," it's "use the ordinary default."
	WebSearch *bool `json:"web_search"`
	// ToolSettings is this chat's own per-tool enable/network-access
	// choices, keyed "<serverID>/<toolName>" -- matches
	// domain.PersistedChat.ToolSettings exactly (see ChatToolSetting's own
	// doc comment for the key shape and the default-on rule). Every other
	// field on this request is a full replace on PATCH (Title/History
	// resent whole, Sampling null-clears -- see its own comment above), so
	// ToolSettings follows the exact same convention for consistency and
	// simplicity: a null/absent top-level tool_settings clears every
	// override back to the implicit default-on state, same as Sampling;
	// there's no separate "keep whatever was saved" signal distinct from
	// "resend it." A per-tool entry absent from a non-nil map (the normal
	// case: a client only ever sends entries a user actually changed away
	// from default) still means default-on for that tool, per
	// ChatToolSetting's own doc comment -- that per-entry default is
	// unrelated to this top-level null/absent choice.
	ToolSettings map[string]chatToolSettingWire `json:"tool_settings"`
}

// chatToolSettingWire is one entry of pinnedChatRequest/Response's
// tool_settings map -- the wire shape of domain.ChatToolSetting.
type chatToolSettingWire struct {
	Enabled        bool `json:"enabled"`
	NetworkEnabled bool `json:"network_enabled"`
}

// toolSettingsValue is the request's tool_settings as the domain value (nil
// for a null/absent top-level field -- see ToolSettings' own doc comment).
func (r pinnedChatRequest) toolSettingsValue() map[string]domain.ChatToolSetting {
	if r.ToolSettings == nil {
		return nil
	}
	out := make(map[string]domain.ChatToolSetting, len(r.ToolSettings))
	for k, v := range r.ToolSettings {
		out[k] = domain.ChatToolSetting{Enabled: v.Enabled, NetworkEnabled: v.NetworkEnabled}
	}
	return out
}

// toToolSettingsResponse converts domain.PersistedChat.ToolSettings to its
// wire shape, nil staying nil (emitted as an explicit JSON null, same
// treatment as Sampling).
func toToolSettingsResponse(m map[string]domain.ChatToolSetting) map[string]chatToolSettingWire {
	if m == nil {
		return nil
	}
	out := make(map[string]chatToolSettingWire, len(m))
	for k, v := range m {
		out[k] = chatToolSettingWire{Enabled: v.Enabled, NetworkEnabled: v.NetworkEnabled}
	}
	return out
}

// samplingValue is the request's sampling as the domain value (zero for null).
func (r pinnedChatRequest) samplingValue() domain.ChatSampling {
	if r.Sampling == nil {
		return domain.ChatSampling{}
	}
	return *r.Sampling
}

// webSearchValue is the request's web_search as the domain value (true for
// null/absent -- see WebSearch's own doc comment).
func (r pinnedChatRequest) webSearchValue() bool {
	if r.WebSearch == nil {
		return true
	}
	return *r.WebSearch
}

type pinnedChatResponse struct {
	ID      string               `json:"id"`
	Title   string               `json:"title"`
	AgentID string               `json:"agent_id"`
	History []domain.ChatMessage `json:"history"`
	// Thinking and Sampling are emitted as explicit nulls when unset.
	Thinking  *bool                `json:"thinking"`
	Sampling  *domain.ChatSampling `json:"sampling"`
	WebSearch bool                 `json:"web_search"`
	// ToolSettings mirrors the request field of the same name -- see its
	// own doc comment on pinnedChatRequest.
	ToolSettings map[string]chatToolSettingWire `json:"tool_settings"`
	CreatedAt    string                         `json:"created_at"`
	UpdatedAt    string                         `json:"updated_at"`
	// TokenUsage is the most recent completed turn's context-window
	// breakdown, omitted entirely when the chat has none yet (never
	// completed a turn, or was saved before this field existed) -- the
	// client's reload-time usage ring stays empty/zero in that case.
	TokenUsage *chatTokenUsageResponse `json:"token_usage,omitempty"`
}

func toPinnedChatResponse(c domain.PersistedChat) pinnedChatResponse {
	history := c.History
	if history == nil {
		history = []domain.ChatMessage{}
	}
	var sampling *domain.ChatSampling
	if !c.Sampling.IsZero() {
		sampling = &c.Sampling
	}
	var tokenUsage *chatTokenUsageResponse
	if c.LastTokenUsage != nil {
		usage := chatTokenUsageResponse(*c.LastTokenUsage)
		tokenUsage = &usage
	}
	return pinnedChatResponse{
		ID: c.ID, Title: c.Title, AgentID: c.AgentID, History: history,
		Thinking: c.Thinking, Sampling: sampling, WebSearch: c.WebSearch,
		ToolSettings: toToolSettingsResponse(c.ToolSettings),
		CreatedAt:    c.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:    c.UpdatedAt.UTC().Format(time.RFC3339),
		TokenUsage:   tokenUsage,
	}
}

// decodePinnedChatRequest reads a POST/PATCH body, answering 413 for one over
// maxPinnedChatBodyBytes and 400 for malformed JSON (including a wrongly typed
// thinking/tool_results field).
func decodePinnedChatRequest(w http.ResponseWriter, r *http.Request) (pinnedChatRequest, bool) {
	var req pinnedChatRequest
	r.Body = http.MaxBytesReader(w, r.Body, maxPinnedChatBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "chat too large", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "invalid JSON body", http.StatusBadRequest)
		}
		return req, false
	}
	return req, true
}

// validatePinnedChatRequest checks the title, the history's messages and the
// sampling overrides, reporting false after writing a 400.
func validatePinnedChatRequest(w http.ResponseWriter, req pinnedChatRequest) bool {
	if req.Title == "" {
		http.Error(w, "title must not be empty", http.StatusBadRequest)
		return false
	}
	if err := validatePersistedHistory(req.History); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return false
	}
	if err := validateChatSampling(req.samplingValue()); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

// handleAccountChats lists (GET) or pins a new chat (POST) for the calling
// session's own userID -- mirrors handleAccountMCPServers' shape closely.
func (h *Handler) handleAccountChats(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, h.chats != nil, accountChatsFeatureName) {
		return
	}
	_, userID, ok := h.sessionRoleFor(r)
	if !ok || userID == "" {
		http.Error(w, authRequiredMsg, http.StatusUnauthorized)
		return
	}
	switch r.Method {
	case http.MethodGet:
		chats, err := h.chats.ListChats(r.Context(), userID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, mapSlice(chats, toPinnedChatResponse))
	case http.MethodPost:
		req, ok := decodePinnedChatRequest(w, r)
		if !ok {
			return
		}
		if !validatePinnedChatRequest(w, req) {
			return
		}
		c, err := h.chats.CreateChat(r.Context(), domain.PersistedChat{
			OwnerUserID: userID, Title: req.Title, AgentID: req.AgentID,
			History:  domain.SanitizeHistoryExtras(req.History),
			Thinking: req.Thinking, Sampling: req.samplingValue(), WebSearch: req.webSearchValue(),
			ToolSettings: req.toolSettingsValue(),
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusCreated, toPinnedChatResponse(c))
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleAccountUpdateChat replaces a pinned chat's Title/AgentID/History/Thinking/Sampling --
// used both for a plain rename and for resyncing history after each turn.
func (h *Handler) handleAccountUpdateChat(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, h.chats != nil, accountChatsFeatureName) {
		return
	}
	_, userID, ok := h.sessionRoleFor(r)
	if !ok || userID == "" {
		http.Error(w, authRequiredMsg, http.StatusUnauthorized)
		return
	}
	req, ok := decodePinnedChatRequest(w, r)
	if !ok {
		return
	}
	if !validatePinnedChatRequest(w, req) {
		return
	}
	c := domain.PersistedChat{
		ID: r.PathValue("id"), OwnerUserID: userID,
		Title: req.Title, AgentID: req.AgentID, History: domain.SanitizeHistoryExtras(req.History),
		Thinking: req.Thinking, Sampling: req.samplingValue(), WebSearch: req.webSearchValue(),
		ToolSettings: req.toolSettingsValue(),
	}
	err := h.chats.UpdateChat(r.Context(), c)
	respondOrNotFound(w, err, ports.ErrChatNotFound, accountChatNotFound, toPinnedChatResponse(c))
}

// handleAccountDeleteChat unpins one of the session's own chats -- cascades
// to delete every file attached to it (uploaded_files' FK on chats).
func (h *Handler) handleAccountDeleteChat(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, h.chats != nil, accountChatsFeatureName) {
		return
	}
	_, userID, ok := h.sessionRoleFor(r)
	if !ok || userID == "" {
		http.Error(w, authRequiredMsg, http.StatusUnauthorized)
		return
	}
	err := h.chats.DeleteChat(r.Context(), userID, r.PathValue("id"))
	if errors.Is(err, ports.ErrChatNotFound) {
		http.Error(w, accountChatNotFound, http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

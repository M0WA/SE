package restapi

import (
	"context"
	"fmt"
	"net/http"
	"time"
	"unicode/utf8"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

const (
	chatModelsFeatureName  = "chat models"
	msgChatModelNotFound   = "chat model not found"
	maxChatModelNameLen    = 100
	maxChatModelUpstreamID = 200
	// msgChatModelIsDefault is the 409 body for a DELETE, or a PATCH that
	// disables the row, targeting the one row currently flagged IsDefault --
	// the invariant domain.HasExactlyOneDefault documents (exactly one row,
	// always, once any row exists) is the REST layer's job to enforce on
	// every write (see domain.ChatModel.IsDefault's own doc comment). A
	// PATCH that merely omits is_default (or sends it false) on the current
	// default row is NOT refused this way -- see chatModelIsDefaultChange:
	// it silently keeps the row default instead, so an ordinary
	// full-replace settings edit doesn't need to know about is_default at
	// all. Same 409 convention as msgChatModelIsActive in this same file
	// for an analogous "can't pull the rug out" guard -- chosen over
	// admin_users.go's refuseIfLastAdmin precedent (400), since that guard
	// lives in a different domain (user accounts) and this file already
	// has a closer sibling for "this row is load-bearing right now".
	msgChatModelIsDefault = "chat model is the default model; make another model the default first"
)

// chatSettingsFields is the set of model-dependent properties (see
// domain.ChatModelSettings) shared, flattened by encoding/json, by the
// chat-models request/response. Sampling fields are pointers: null/omitted
// means unset (backend default), which differs from an explicit 0.
// Responses emit explicit nulls (no omitempty) so a UI can tell the two apart.
type chatSettingsFields struct {
	// MaxContextTokens 0 = auto-detect on save (best effort), else no
	// trimming; see domain.ChatModelSettings.
	MaxContextTokens int `json:"max_context_tokens"`
	// CompletionTimeoutSeconds 0 = httpchat's built-in default (600s).
	CompletionTimeoutSeconds int      `json:"completion_timeout_seconds"`
	Temperature              *float64 `json:"temperature"`
	TopP                     *float64 `json:"top_p"`
	TopK                     *int     `json:"top_k"`
	MaxOutputTokens          *int     `json:"max_output_tokens"`
	// ThinkingSupported: the model's chat template honours enable_thinking,
	// so the chat page offers a per-chat Thinking toggle, on by default for
	// every user -- no separate "default" setting; a model that supports
	// thinking always starts with it on.
	ThinkingSupported bool `json:"thinking_supported"`
}

// sampling returns f's sampling parameters as the domain type.
func (f chatSettingsFields) sampling() domain.ChatSampling {
	return domain.ChatSampling{Temperature: f.Temperature, TopP: f.TopP, TopK: f.TopK, MaxOutputTokens: f.MaxOutputTokens}
}

// chatSettingsFieldsFrom is the inverse of sampling() plus the two scalars.
func chatSettingsFieldsFrom(maxContextTokens, completionTimeoutSeconds int, s domain.ChatSampling, t domain.ChatThinking) chatSettingsFields {
	return chatSettingsFields{
		MaxContextTokens: maxContextTokens, CompletionTimeoutSeconds: completionTimeoutSeconds,
		Temperature: s.Temperature, TopP: s.TopP, TopK: s.TopK, MaxOutputTokens: s.MaxOutputTokens,
		ThinkingSupported: t.Supported,
	}
}

// validateChatSettingsFields range-checks f, reporting false after writing a
// 400 text/plain body. Temperature 0 and top_k 0 are valid explicit values.
func validateChatSettingsFields(w http.ResponseWriter, f chatSettingsFields) bool {
	var msg string
	switch {
	case f.MaxContextTokens < 0:
		msg = "max_context_tokens must not be negative"
	case f.CompletionTimeoutSeconds < 0:
		msg = "completion_timeout_seconds must not be negative"
	case f.CompletionTimeoutSeconds > domain.MaxChatCompletionTimeoutSeconds:
		msg = fmt.Sprintf("completion_timeout_seconds must not exceed %d", domain.MaxChatCompletionTimeoutSeconds)
	default:
		if err := f.sampling().Validate(); err != nil {
			msg = err.Error()
		}
	}
	if msg != "" {
		http.Error(w, msg, http.StatusBadRequest)
		return false
	}
	return true
}

// chatModelRequest is the wire shape of a chat-models POST/PATCH body --
// every field domain.ChatModel carries, now that ChatEndpoint has been
// promoted into it (see that type's own doc comment): BaseURL/APIKey/
// WebSearch*/SystemPrompt/DefaultAgentID are no longer a separate singleton
// endpoint's own values, they're this row's own, same as every other field
// below.
type chatModelRequest struct {
	Name     string `json:"name"`
	Model    string `json:"model"`
	Enabled  bool   `json:"enabled"`
	Position int    `json:"position"`
	// IsDefault flags this row as the one used when no explicit model id is
	// chosen -- see domain.ChatModel.IsDefault's own doc comment for the
	// invariant (exactly one row, always, once any row exists) this handler
	// enforces on every write: setting it true atomically clears it on
	// whichever row currently holds it (see demoteOtherDefault). DELETE and
	// a PATCH that would disable the current default row are refused (409,
	// msgChatModelIsDefault) -- make another row the default first. A PATCH
	// that merely leaves is_default false/omitted on the CURRENT default
	// row is not an error: it silently keeps that row default instead (see
	// chatModelIsDefaultChange) -- the only way to take default status away
	// is a different row's own is_default=true.
	IsDefault bool `json:"is_default"`
	// BaseURL is this model's own chat-completions endpoint base URL --
	// promoted from the former singleton ChatEndpoint.BaseURL, now
	// independent per row. Left blank is allowed (same leniency the former
	// chat-endpoint PATCH had): a row can be created before its connection
	// is configured.
	BaseURL string `json:"base_url"`
	APIKey  string `json:"api_key"`
	// ClearAPIKey is meaningful only to a PATCH: GET/POST's response never
	// echoes a stored key, so blank means "left unchanged," this flag means
	// "remove it" -- mirrors embeddingEndpointRequest.ClearAPIKey exactly.
	// Ignored by POST, which has no prior key.
	ClearAPIKey bool `json:"clear_api_key"`
	// WebSearchEnabled/WebSearchBaseURL/WebSearchResultCount mirror
	// domain.ChatModel's own same-named fields exactly -- promoted from the
	// former ChatEndpoint.
	WebSearchEnabled     bool   `json:"web_search_enabled"`
	WebSearchBaseURL     string `json:"web_search_base_url"`
	WebSearchResultCount int    `json:"web_search_result_count"`
	// SystemPrompt mirrors domain.ChatModel.SystemPrompt exactly -- empty is
	// the default (no persistent prompt injected). Promoted from the former
	// ChatEndpoint.SystemPrompt.
	SystemPrompt string `json:"system_prompt"`
	// DefaultAgentID mirrors domain.ChatModel.DefaultAgentID exactly --
	// empty means no agent specialization. Promoted from the former
	// ChatEndpoint.DefaultAgentID. Not cross-checked against agents, same
	// convention as domain.Agent.MCPServerIDs.
	DefaultAgentID string `json:"default_agent_id"`
	// SystemPromptAddition is appended as an extra system message after
	// this row's own SystemPrompt when this model serves a turn.
	SystemPromptAddition string `json:"system_prompt_addition"`
	chatSettingsFields
}

// chatModelResponse is chatModelRequest's response-side counterpart (adds
// ID, redacts APIKey to HasAPIKey -- same convention as
// embeddingEndpointResponse).
type chatModelResponse struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Model     string `json:"model"`
	Enabled   bool   `json:"enabled"`
	Position  int    `json:"position"`
	IsDefault bool   `json:"is_default"`
	BaseURL   string `json:"base_url"`
	// HasAPIKey reports only whether a key is set, never its value -- same
	// redacted-summary treatment toEmbeddingEndpointResponse already gives.
	HasAPIKey            bool   `json:"has_api_key"`
	WebSearchEnabled     bool   `json:"web_search_enabled"`
	WebSearchBaseURL     string `json:"web_search_base_url"`
	WebSearchResultCount int    `json:"web_search_result_count"`
	SystemPrompt         string `json:"system_prompt"`
	DefaultAgentID       string `json:"default_agent_id"`
	SystemPromptAddition string `json:"system_prompt_addition"`
	chatSettingsFields
}

func toChatModelResponse(m domain.ChatModel) chatModelResponse {
	return chatModelResponse{
		ID: m.ID, Name: m.Name, Model: m.Model, Enabled: m.Enabled, Position: m.Position,
		IsDefault: m.IsDefault, BaseURL: m.BaseURL, HasAPIKey: m.APIKey != "",
		WebSearchEnabled: m.WebSearchEnabled, WebSearchBaseURL: m.WebSearchBaseURL,
		WebSearchResultCount: m.WebSearchResultCount,
		SystemPrompt:         m.SystemPrompt,
		DefaultAgentID:       m.DefaultAgentID,
		SystemPromptAddition: m.SystemPromptAddition,
		chatSettingsFields:   chatSettingsFieldsFrom(m.MaxContextTokens, m.CompletionTimeoutSeconds, m.Sampling, m.Settings().Thinking),
	}
}

// chatModelFromRequest builds the row to store from a validated request,
// apiKey (already resolved: h.encryptAPIKey(req.APIKey) on create, or
// h.resolveUpdatedAPIKey's result on update) and isDefault (the invariant-
// enforcing caller's decision -- see handleAdminChatModels/
// handleAdminUpdateChatModel). MaxContextTokens 0 is auto-detected against
// the row's own BaseURL/APIKey/Model.
func (h *Handler) chatModelFromRequest(ctx context.Context, id string, req chatModelRequest, apiKey string, isDefault bool) domain.ChatModel {
	m := domain.ChatModel{
		ID: id, Name: req.Name, Model: req.Model, Enabled: req.Enabled, Position: req.Position,
		IsDefault: isDefault, BaseURL: req.BaseURL, APIKey: apiKey,
		WebSearchEnabled: req.WebSearchEnabled, WebSearchBaseURL: req.WebSearchBaseURL,
		WebSearchResultCount: req.WebSearchResultCount,
		SystemPrompt:         req.SystemPrompt, DefaultAgentID: req.DefaultAgentID,
		MaxContextTokens: req.MaxContextTokens, CompletionTimeoutSeconds: req.CompletionTimeoutSeconds,
		SystemPromptAddition: req.SystemPromptAddition, Sampling: req.sampling(),
		ThinkingSupported: req.ThinkingSupported, ThinkingDefault: req.ThinkingSupported,
	}
	if m.MaxContextTokens <= 0 {
		m.MaxContextTokens = h.autoDetectModelContextTokens(ctx, m)
	}
	return m
}

// chatModelExactProber is the capability httpchat.Client implements for
// per-row probing: exact id match only, no first-entry fallback (a GPU host
// serves one model, so a non-served row would otherwise inherit the served
// model's length).
type chatModelExactProber interface {
	ModelMaxContextTokensExact(ctx context.Context, model domain.ChatModel) (tokens int, ok bool, err error)
}

// chatModelContextProbeTimeout bounds the best-effort auto-detection call
// against the model's /models endpoint -- short enough not to stall a save,
// generous enough for a real round trip.
const chatModelContextProbeTimeout = 10 * time.Second

// autoDetectModelContextTokens best-effort probes m's own upstream endpoint
// -- its own BaseURL and decrypted APIKey, with m.Model as the id to match
// -- for its advertised max context length, now that every row (including
// the IsDefault one) owns its own connection instead of sharing one
// singleton ChatEndpoint's. Returns 0 (no trimming) whenever detection
// isn't possible: BaseURL/Model unset, no prober, the prober doesn't
// implement exact-match probing, or any error -- pure best-effort, never a
// reason to fail the save.
func (h *Handler) autoDetectModelContextTokens(ctx context.Context, m domain.ChatModel) int {
	if m.BaseURL == "" || m.Model == "" || h.chatModelProber == nil {
		return 0
	}
	prober, ok := h.chatModelProber.(chatModelExactProber)
	if !ok {
		return 0
	}
	probe := m
	probe.APIKey = h.decryptAPIKey(m.APIKey)
	probeCtx, cancel := context.WithTimeout(ctx, chatModelContextProbeTimeout)
	defer cancel()
	modelMax, ok, err := prober.ModelMaxContextTokensExact(probeCtx, probe)
	if err != nil || !ok {
		return 0
	}
	return domain.AutoMaxContextTokens(modelMax)
}

// validateChatModelRequest checks required/length rules and that Model is
// unique among existing rows (excluding selfID, "" on create). Reports false
// after writing 400.
func validateChatModelRequest(w http.ResponseWriter, req chatModelRequest, existing []domain.ChatModel, selfID string) bool {
	switch {
	case req.Name == "":
		http.Error(w, msgNameMustNotBeEmpty, http.StatusBadRequest)
	case utf8.RuneCountInString(req.Name) > maxChatModelNameLen:
		http.Error(w, "name too long", http.StatusBadRequest)
	case req.Model == "":
		http.Error(w, "model must not be empty", http.StatusBadRequest)
	case utf8.RuneCountInString(req.Model) > maxChatModelUpstreamID:
		http.Error(w, "model too long", http.StatusBadRequest)
	case utf8.RuneCountInString(req.SystemPromptAddition) > domain.MaxChatSystemPromptAdditionRunes:
		http.Error(w, "system_prompt_addition too long", http.StatusBadRequest)
	case req.WebSearchResultCount < 0:
		http.Error(w, "web_search_result_count must not be negative", http.StatusBadRequest)
	case !validateChatSettingsFields(w, req.chatSettingsFields):
		// validateChatSettingsFields already wrote the 400.
	default:
		for _, m := range existing {
			if m.ID != selfID && m.Model == req.Model {
				http.Error(w, "model already configured", http.StatusBadRequest)
				return false
			}
		}
		return true
	}
	return false
}

// demoteOtherDefault is the write-side half of domain.HasExactlyOneDefault's
// invariant: called whenever a create/update is about to set IsDefault=true
// on keepID, it finds whichever OTHER row currently holds IsDefault (there
// can be at most one, by the same invariant on every prior write) and
// persists it with IsDefault=false first -- so a single admin action
// ("make this the default") can never leave two rows flagged default, even
// for the instant between two separate writes. A fresh/empty existing (no
// row has it yet) is a no-op, same as keepID already being the holder.
// Reports false after writing a 500 on a demote failure.
func (h *Handler) demoteOtherDefault(ctx context.Context, w http.ResponseWriter, existing []domain.ChatModel, keepID string) bool {
	for _, m := range existing {
		if m.IsDefault && m.ID != keepID {
			m.IsDefault = false
			if err := h.chatModels.UpdateChatModel(ctx, m); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return false
			}
			break // HasExactlyOneDefault guarantees at most one other holder.
		}
	}
	return true
}

// handleAdminChatModels lists (GET) or creates (POST) allow-list rows. A new
// row's ID is minted from its name, deduped against existing IDs.
func (h *Handler) handleAdminChatModels(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, h.chatModels != nil, chatModelsFeatureName) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		models, err := h.chatModels.ListChatModels(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, mapSlice(models, toChatModelResponse))
	case http.MethodPost:
		h.handleAdminCreateChatModel(w, r)
	default:
		http.Error(w, msgMethodNotAllowed, http.StatusMethodNotAllowed)
	}
}

// handleAdminCreateChatModel is handleAdminChatModels' POST branch, split
// out to keep that function's own cognitive complexity (go:S3776) down.
//
// isDefault is req.IsDefault, EXCEPT the very first row ever created (the
// table is still empty): that one becomes the default regardless of what
// the request said, by convention -- a fresh admin-created row shouldn't
// leave the table in the zero-IsDefault state that's only tolerated before
// any row exists (see ports.ErrNoDefaultChatModel's own doc comment).
// Mirrors SeedDefaultChatModels' own seeding behavior at the data layer
// (its first row, seedHereticID, is IsDefault=true for the identical
// reason) for an instance that reaches zero rows through the admin API
// instead of never having been seeded.
func (h *Handler) handleAdminCreateChatModel(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeJSON[chatModelRequest](w, r)
	if !ok {
		return
	}
	h.chatModelsMu.Lock()
	defer h.chatModelsMu.Unlock()
	existing, err := h.chatModels.ListChatModels(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !validateChatModelRequest(w, req, existing, "") {
		return
	}
	ids := existingIDSet(existing, func(m domain.ChatModel) string { return m.ID })
	id := domain.NewChatModelID(req.Name, ids)
	isDefault := req.IsDefault || len(existing) == 0
	if isDefault && !h.demoteOtherDefault(r.Context(), w, existing, id) {
		return
	}
	m := h.chatModelFromRequest(r.Context(), id, req, h.encryptAPIKey(req.APIKey), isDefault)
	if err := h.chatModels.CreateChatModel(r.Context(), m); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, toChatModelResponse(m))
}

// allowChatModelEdit rejects (409) an update that would disable the active or
// switching-to row or change its upstream model id; renames, reordering and
// edits of the model-dependent settings (context budget, timeout, prompt
// addition, sampling) stay allowed -- ChatService reads them per turn, so
// they apply at once and never trigger a backend reload. Reports false after writing the response.
func (h *Handler) allowChatModelEdit(ctx context.Context, w http.ResponseWriter, id string, req chatModelRequest, existing []domain.ChatModel) bool {
	inUse, err := h.chatModelInUse(ctx, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return false
	}
	if !inUse {
		return true
	}
	for _, m := range existing {
		if m.ID == id && (!req.Enabled || m.Model != req.Model) {
			http.Error(w, msgChatModelIsActive, http.StatusConflict)
			return false
		}
	}
	return true
}

// chatModelIsDefaultChange resolves id's new IsDefault value for a PATCH: a
// plain edit of the row that is CURRENTLY the default (and stays enabled --
// see handleAdminUpdateChatModel's own refusal when it doesn't) keeps it
// default regardless of what req.IsDefault says -- a full-replace PATCH that
// simply doesn't mention is_default must not silently un-default the
// instance's only default row (domain.ChatModel.IsDefault's own doc comment:
// "can never ... have IsDefault unset without another row being promoted
// first"). The only way to take default status away from this row is a
// DIFFERENT row's own PATCH/POST setting is_default=true (see
// demoteOtherDefault), never this row's own request. wasFound is false only
// when id doesn't exist yet (a 404 either way, via UpdateChatModel).
func chatModelIsDefaultChange(current domain.ChatModel, wasFound bool, req chatModelRequest) bool {
	if wasFound && current.IsDefault {
		return true
	}
	return req.IsDefault
}

// findChatModel returns the row with id from models, ok=false if absent.
func findChatModel(models []domain.ChatModel, id string) (domain.ChatModel, bool) {
	for _, m := range models {
		if m.ID == id {
			return m, true
		}
	}
	return domain.ChatModel{}, false
}

// handleAdminUpdateChatModel fully replaces a row's editable fields; ID is
// never editable.
func (h *Handler) handleAdminUpdateChatModel(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, h.chatModels != nil, chatModelsFeatureName) {
		return
	}
	req, ok := decodeJSON[chatModelRequest](w, r)
	if !ok {
		return
	}
	h.chatModelsMu.Lock()
	defer h.chatModelsMu.Unlock()
	existing, err := h.chatModels.ListChatModels(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	id := r.PathValue("id")
	if !validateChatModelRequest(w, req, existing, id) {
		return
	}
	if !h.allowChatModelEdit(r.Context(), w, id, req, existing) {
		return
	}
	current, found := findChatModel(existing, id)
	if found && current.IsDefault && !req.Enabled {
		http.Error(w, msgChatModelIsDefault, http.StatusConflict)
		return
	}
	isDefault := chatModelIsDefaultChange(current, found, req)
	if isDefault && !(found && current.IsDefault) && !h.demoteOtherDefault(r.Context(), w, existing, id) {
		return
	}
	apiKey := h.resolveUpdatedAPIKey(current.APIKey, req.APIKey, req.ClearAPIKey)
	m := h.chatModelFromRequest(r.Context(), id, req, apiKey, isDefault)
	err = h.chatModels.UpdateChatModel(r.Context(), m)
	respondOrNotFound(w, err, ports.ErrChatModelNotFound, msgChatModelNotFound, toChatModelResponse(m))
}

func (h *Handler) handleAdminDeleteChatModel(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, h.chatModels != nil, chatModelsFeatureName) {
		return
	}
	id := r.PathValue("id")
	inUse, err := h.chatModelInUse(r.Context(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if inUse {
		http.Error(w, msgChatModelIsActive, http.StatusConflict)
		return
	}
	existing, err := h.chatModels.ListChatModels(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if current, found := findChatModel(existing, id); found && current.IsDefault {
		http.Error(w, msgChatModelIsDefault, http.StatusConflict)
		return
	}
	err = h.chatModels.DeleteChatModel(r.Context(), id)
	if err == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	respondOrNotFound(w, err, ports.ErrChatModelNotFound, msgChatModelNotFound, nil)
}

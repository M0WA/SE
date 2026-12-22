package restapi

import (
	"context"
	"fmt"
	"net/http"
	"unicode/utf8"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

const (
	chatModelsFeatureName  = "chat models"
	msgChatModelNotFound   = "chat model not found"
	maxChatModelNameLen    = 100
	maxChatModelUpstreamID = 200
)

// chatSettingsFields is the set of model-dependent properties (see
// domain.ChatModelSettings) shared, flattened by encoding/json, by the
// chat-models request/response and the chat-endpoint request/response (where
// they are the built-in Default entry's own values). Sampling fields are
// pointers: null/omitted means unset (backend default), which differs from an
// explicit 0. Responses emit explicit nulls (no omitempty) so a UI can tell
// the two apart.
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
	// so the chat page offers a per-chat Thinking toggle. ThinkingDefault is
	// the toggle's initial state and requires ThinkingSupported.
	ThinkingSupported bool `json:"thinking_supported"`
	ThinkingDefault   bool `json:"thinking_default"`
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
		ThinkingSupported: t.Supported, ThinkingDefault: t.Default,
	}
}

// thinking returns f's thinking-switch configuration as the domain type.
func (f chatSettingsFields) thinking() domain.ChatThinking {
	return domain.ChatThinking{Supported: f.ThinkingSupported, Default: f.ThinkingDefault}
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
		} else if err := f.thinking().Validate(); err != nil {
			msg = err.Error()
		}
	}
	if msg != "" {
		http.Error(w, msg, http.StatusBadRequest)
		return false
	}
	return true
}

type chatModelRequest struct {
	Name     string `json:"name"`
	Model    string `json:"model"`
	Enabled  bool   `json:"enabled"`
	Position int    `json:"position"`
	// SystemPromptAddition is appended as an extra system message after the
	// endpoint's global system prompt when this model serves a turn.
	SystemPromptAddition string `json:"system_prompt_addition"`
	chatSettingsFields
}

type chatModelResponse struct {
	ID                   string `json:"id"`
	Name                 string `json:"name"`
	Model                string `json:"model"`
	Enabled              bool   `json:"enabled"`
	Position             int    `json:"position"`
	SystemPromptAddition string `json:"system_prompt_addition"`
	chatSettingsFields
}

func toChatModelResponse(m domain.ChatModel) chatModelResponse {
	return chatModelResponse{
		ID: m.ID, Name: m.Name, Model: m.Model, Enabled: m.Enabled, Position: m.Position,
		SystemPromptAddition: m.SystemPromptAddition,
		chatSettingsFields:   chatSettingsFieldsFrom(m.MaxContextTokens, m.CompletionTimeoutSeconds, m.Sampling, m.Settings().Thinking),
	}
}

// chatModelFromRequest builds the row to store from a validated request.
// MaxContextTokens 0 is auto-detected for the row's own upstream id.
func (h *Handler) chatModelFromRequest(ctx context.Context, id string, req chatModelRequest) domain.ChatModel {
	m := domain.ChatModel{
		ID: id, Name: req.Name, Model: req.Model, Enabled: req.Enabled, Position: req.Position,
		MaxContextTokens: req.MaxContextTokens, CompletionTimeoutSeconds: req.CompletionTimeoutSeconds,
		SystemPromptAddition: req.SystemPromptAddition, Sampling: req.sampling(),
		ThinkingSupported: req.ThinkingSupported, ThinkingDefault: req.ThinkingDefault,
	}
	if m.MaxContextTokens <= 0 {
		m.MaxContextTokens = h.autoDetectModelContextTokens(ctx, m.Model)
	}
	return m
}

// chatModelExactProber is the capability httpchat.Client implements for
// per-row probing: exact id match only, no first-entry fallback (a GPU host
// serves one model, so a non-served row would otherwise inherit the served
// model's length). Asserted separately from chatModelProber.
type chatModelExactProber interface {
	ModelMaxContextTokensExact(ctx context.Context, endpoint domain.ChatEndpoint) (tokens int, ok bool, err error)
}

// autoDetectModelContextTokens best-effort probes the saved chat endpoint
// for upstream's advertised max context length, using the endpoint's
// BaseURL and decrypted APIKey with upstream as the model id. Returns 0
// (no trimming) whenever detection isn't possible -- unconfigured endpoint,
// no prober, no exact match, or any error; never a reason to fail the save.
func (h *Handler) autoDetectModelContextTokens(ctx context.Context, upstream string) int {
	if h.chatEndpoints == nil || h.chatModelProber == nil || upstream == "" {
		return 0
	}
	prober, ok := h.chatModelProber.(chatModelExactProber)
	if !ok {
		return 0
	}
	e, err := h.chatEndpoints.GetChatEndpoint(ctx)
	if err != nil || e.BaseURL == "" {
		return 0
	}
	e.APIKey = h.decryptAPIKey(e.APIKey)
	e.Model = upstream
	probeCtx, cancel := context.WithTimeout(ctx, chatModelContextProbeTimeout)
	defer cancel()
	modelMax, ok, err := prober.ModelMaxContextTokensExact(probeCtx, e)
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
		m := h.chatModelFromRequest(r.Context(), domain.NewChatModelID(req.Name, ids), req)
		if err := h.chatModels.CreateChatModel(r.Context(), m); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusCreated, toChatModelResponse(m))
	default:
		http.Error(w, msgMethodNotAllowed, http.StatusMethodNotAllowed)
	}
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
	m := h.chatModelFromRequest(r.Context(), id, req)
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
	err = h.chatModels.DeleteChatModel(r.Context(), id)
	if err == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	respondOrNotFound(w, err, ports.ErrChatModelNotFound, msgChatModelNotFound, nil)
}

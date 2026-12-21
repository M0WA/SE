package restapi

import (
	"context"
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

type chatModelRequest struct {
	Name     string `json:"name"`
	Model    string `json:"model"`
	Enabled  bool   `json:"enabled"`
	Position int    `json:"position"`
}

type chatModelResponse struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Model    string `json:"model"`
	Enabled  bool   `json:"enabled"`
	Position int    `json:"position"`
}

func toChatModelResponse(m domain.ChatModel) chatModelResponse {
	return chatModelResponse{ID: m.ID, Name: m.Name, Model: m.Model, Enabled: m.Enabled, Position: m.Position}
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
		m := domain.ChatModel{
			ID: domain.NewChatModelID(req.Name, ids), Name: req.Name, Model: req.Model,
			Enabled: req.Enabled, Position: req.Position,
		}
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
// switching-to row or change its upstream model id; renames and reordering
// stay allowed. Reports false after writing the response.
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
	m := domain.ChatModel{ID: id, Name: req.Name, Model: req.Model, Enabled: req.Enabled, Position: req.Position}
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

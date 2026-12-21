package restapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"searchengine/internal/application"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

const (
	activeChatModelFeatureName = "chat active model"
	// maxChatModelIDLen matches chat_models.id's column width.
	maxChatModelIDLen = 20
	// msgChatModelIsActive is the 409 body when an allow-list edit would
	// pull the rug from under the active (or switching-to) model.
	msgChatModelIsActive = "chat model is the active model; activate another first"
)

// activeChatModelService is the slice of application.ActiveChatModelService
// the handlers use -- an interface so tests can inject failures.
type activeChatModelService interface {
	Current(ctx context.Context) (domain.ActiveChatModel, error)
	Status(ctx context.Context) (domain.ActiveChatModelStatus, error)
	Switch(ctx context.Context, modelID string) (domain.ActiveChatModelStatus, bool, error)
}

// chatActiveModelRequest is PUT /admin/api/chat-active-model's body. ModelID
// is a pointer so an omitted field is rejected instead of silently meaning
// "the endpoint default" ("" is how a client asks for that explicitly).
type chatActiveModelRequest struct {
	ModelID *string `json:"model_id"`
}

// chatActiveModelResponse is the admin-facing status of the active chat
// model -- see domain.ActiveChatModelStatus.
type chatActiveModelResponse struct {
	ActiveModelID string `json:"active_model_id"`
	ActiveModel   string `json:"active_model"`
	DefaultModel  string `json:"default_model"`
	ServingModel  string `json:"serving_model"`
	InProgress    bool   `json:"in_progress"`
	TargetModelID string `json:"target_model_id"`
	TargetModel   string `json:"target_model"`
	Since         string `json:"since,omitempty"`
	Detail        string `json:"detail"`
	LastError     string `json:"last_error"`
	LastErrorAt   string `json:"last_error_at,omitempty"`
}

func rfc3339OrEmpty(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func toChatActiveModelResponse(s domain.ActiveChatModelStatus) chatActiveModelResponse {
	return chatActiveModelResponse{
		ActiveModelID: s.ActiveModelID, ActiveModel: s.ActiveModel, DefaultModel: s.DefaultModel,
		ServingModel: s.ServingModel, InProgress: s.InProgress,
		TargetModelID: s.TargetModelID, TargetModel: s.TargetModel,
		Since: rfc3339OrEmpty(s.Since), Detail: s.Detail,
		LastError: s.LastError, LastErrorAt: rfc3339OrEmpty(s.LastErrorAt),
	}
}

// handleAdminChatActiveModel serves GET (status) and PUT (switch) for the one
// instance-wide chat model. PUT validates, then starts the GPU host reload at
// once on a detached context (the service owns it) and answers 202; a switch
// that needs no reload completes synchronously with 200. Error bodies are
// plain text, as admin.js's checkResponse expects.
func (h *Handler) handleAdminChatActiveModel(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, h.activeChatModel != nil, activeChatModelFeatureName) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		st, err := h.activeChatModel.Status(r.Context())
		if err != nil {
			h.writeActiveChatModelError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, toChatActiveModelResponse(st))
	case http.MethodPut:
		req, ok := decodeJSON[chatActiveModelRequest](w, r)
		if !ok {
			return
		}
		if req.ModelID == nil {
			http.Error(w, "model_id is required (\"\" selects the endpoint default)", http.StatusBadRequest)
			return
		}
		if len(*req.ModelID) > maxChatModelIDLen {
			http.Error(w, "model_id too long", http.StatusBadRequest)
			return
		}
		st, started, err := h.activeChatModel.Switch(r.Context(), *req.ModelID)
		if err != nil {
			h.writeActiveChatModelError(w, err)
			return
		}
		status := http.StatusOK
		if started {
			status = http.StatusAccepted
		}
		writeJSON(w, status, toChatActiveModelResponse(st))
	default:
		http.Error(w, msgMethodNotAllowed, http.StatusMethodNotAllowed)
	}
}

// writeActiveChatModelError maps the service's sentinels to status codes.
func (h *Handler) writeActiveChatModelError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, application.ErrActiveModelUnknown):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, application.ErrActiveModelBusy):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, application.ErrActiveModelSwitchFailed):
		http.Error(w, err.Error(), http.StatusBadGateway)
	case errors.Is(err, ports.ErrChatEndpointNotConfigured):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// chatModelInUse reports whether id is the persisted active model or the
// target of a running switch -- the rows the allow-list CRUD must not delete,
// disable or re-point (the chat path would otherwise silently fall back to
// the endpoint default and then reload the GPU host). A nil service means
// nothing can be active.
func (h *Handler) chatModelInUse(ctx context.Context, id string) (bool, error) {
	if h.activeChatModel == nil {
		return false, nil
	}
	rec, err := h.activeChatModel.Current(ctx)
	if err != nil {
		return false, err
	}
	return rec.ModelID == id || (rec.Switching(time.Now()) && rec.TargetID == id), nil
}

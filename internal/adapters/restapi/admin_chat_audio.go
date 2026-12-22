package restapi

import (
	"errors"
	"net/http"
	"time"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

type chatAudioRequest struct {
	TranscribeEnabled bool   `json:"transcribe_enabled"`
	TranscribeBaseURL string `json:"transcribe_base_url"`
	TranscribeAPIKey  string `json:"transcribe_api_key"`
	TranscribeModel   string `json:"transcribe_model"`
	// ClearTranscribeAPIKey mirrors chatVisionRequest.ClearCaptionAPIKey --
	// see chatEndpointRequest.ClearAPIKey for the shared "blank means
	// unchanged" convention.
	ClearTranscribeAPIKey bool `json:"clear_transcribe_api_key"`
}

type chatAudioResponse struct {
	TranscribeEnabled bool   `json:"transcribe_enabled"`
	TranscribeBaseURL string `json:"transcribe_base_url"`
	// HasTranscribeAPIKey reports only whether a key is set, never its
	// value, like chatVisionResponse.HasCaptionAPIKey.
	HasTranscribeAPIKey bool      `json:"has_transcribe_api_key"`
	TranscribeModel     string    `json:"transcribe_model"`
	UpdatedAt           time.Time `json:"updated_at"`
}

func toChatAudioResponse(a domain.ChatAudioSettings) chatAudioResponse {
	return chatAudioResponse{
		TranscribeEnabled: a.TranscribeEnabled, TranscribeBaseURL: a.TranscribeBaseURL,
		HasTranscribeAPIKey: a.TranscribeAPIKey != "", TranscribeModel: a.TranscribeModel,
		UpdatedAt: a.UpdatedAt,
	}
}

// handleAdminChatAudio is single-row CRUD for the chat audio settings (GET
// current config, PATCH to upsert), mirroring handleAdminChatVision. A GET
// never fails just for being unconfigured: it returns the zero settings.
func (h *Handler) handleAdminChatAudio(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, h.chatAudio != nil, "chat audio settings") {
		return
	}
	switch r.Method {
	case http.MethodGet:
		a, err := h.chatAudio.GetChatAudioSettings(r.Context())
		if errors.Is(err, ports.ErrChatAudioSettingsNotConfigured) {
			writeJSON(w, http.StatusOK, chatAudioResponse{})
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, toChatAudioResponse(a))
	case http.MethodPatch:
		req, ok := decodeJSON[chatAudioRequest](w, r)
		if !ok {
			return
		}
		apiKey := ""
		existing, err := h.chatAudio.GetChatAudioSettings(r.Context())
		if err == nil {
			apiKey = existing.TranscribeAPIKey
		} else if !errors.Is(err, ports.ErrChatAudioSettingsNotConfigured) {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		apiKey = h.resolveUpdatedAPIKey(apiKey, req.TranscribeAPIKey, req.ClearTranscribeAPIKey)
		a := domain.ChatAudioSettings{
			TranscribeEnabled: req.TranscribeEnabled, TranscribeBaseURL: req.TranscribeBaseURL,
			TranscribeAPIKey: apiKey, TranscribeModel: req.TranscribeModel,
			UpdatedAt: time.Now().UTC(),
		}
		if err := h.chatAudio.SetChatAudioSettings(r.Context(), a); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, toChatAudioResponse(a))
	default:
		http.Error(w, msgMethodNotAllowed, http.StatusMethodNotAllowed)
	}
}

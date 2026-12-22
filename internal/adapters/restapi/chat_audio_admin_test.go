package restapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"searchengine/internal/adapters/restapi"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// fakeChatAudioStore is a minimal ports.ChatAudioStore fake, same shape as
// fakeChatVisionStore.
type fakeChatAudioStore struct {
	settings domain.ChatAudioSettings
	getErr   error
	setErr   error
}

func (f *fakeChatAudioStore) GetChatAudioSettings(ctx context.Context) (domain.ChatAudioSettings, error) {
	if f.getErr != nil {
		return domain.ChatAudioSettings{}, f.getErr
	}
	return f.settings, nil
}

func (f *fakeChatAudioStore) SetChatAudioSettings(ctx context.Context, a domain.ChatAudioSettings) error {
	if f.setErr != nil {
		return f.setErr
	}
	f.settings = a
	return nil
}

// chatAudioResp mirrors admin_chat_audio.go's unexported chatAudioResponse wire shape.
type chatAudioResp struct {
	TranscribeEnabled   bool      `json:"transcribe_enabled"`
	TranscribeBaseURL   string    `json:"transcribe_base_url"`
	HasTranscribeAPIKey bool      `json:"has_transcribe_api_key"`
	TranscribeModel     string    `json:"transcribe_model"`
	UpdatedAt           time.Time `json:"updated_at"`
}

func adminAuthedHandlerWithChatAudio(t *testing.T, store ports.ChatAudioStore) (*restapi.Handler, *http.Cookie) {
	t.Helper()
	return adminAuthedHandlerFromConfig(t, restapi.Config{
		Admin: &fakeAdminRepo{}, Debug: &fakeDebugSearch{}, ChatAudioStore: store,
	})
}

func getChatAudio(t *testing.T, h *restapi.Handler, cookie *http.Cookie) (int, chatAudioResp) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/admin/api/chat-audio", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	var resp chatAudioResp
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decoding get response: %v", err)
		}
	}
	return rec.Code, resp
}

func patchChatAudio(t *testing.T, h *restapi.Handler, cookie *http.Cookie, body map[string]interface{}) *httptest.ResponseRecorder {
	t.Helper()
	data, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPatch, "/admin/api/chat-audio", bytes.NewReader(data))
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	return rec
}

func TestHandleAdminChatAudio_NotConfigured(t *testing.T) {
	h, cookie := adminAuthedHandler(t, &fakeAdminRepo{}, &fakeDebugSearch{})
	req := httptest.NewRequest(http.MethodGet, "/admin/api/chat-audio", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("expected 503, got %d", rec.Code)
	}
}

func TestHandleAdminChatAudio_RequiresAdminLogin(t *testing.T) {
	h, _ := adminAuthedHandlerWithChatAudio(t, &fakeChatAudioStore{})
	req := httptest.NewRequest(http.MethodGet, "/admin/api/chat-audio", nil)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code == http.StatusOK {
		t.Errorf("expected a non-200 without a session, got %d", rec.Code)
	}
}

func TestHandleAdminChatAudio_MethodNotAllowed(t *testing.T) {
	h, cookie := adminAuthedHandlerWithChatAudio(t, &fakeChatAudioStore{})
	req := httptest.NewRequest(http.MethodDelete, "/admin/api/chat-audio", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected 405, got %d", rec.Code)
	}
}

// TestHandleAdminChatAudio_GetDefaultsWhenNothingSaved proves a GET never
// fails just because nothing's been saved yet.
func TestHandleAdminChatAudio_GetDefaultsWhenNothingSaved(t *testing.T) {
	store := &fakeChatAudioStore{getErr: ports.ErrChatAudioSettingsNotConfigured}
	h, cookie := adminAuthedHandlerWithChatAudio(t, store)
	code, resp := getChatAudio(t, h, cookie)
	if code != http.StatusOK {
		t.Fatalf("expected 200, got %d", code)
	}
	if resp.TranscribeEnabled || resp.HasTranscribeAPIKey || resp.TranscribeBaseURL != "" || resp.TranscribeModel != "" {
		t.Errorf("expected zero-ish defaults, got %+v", resp)
	}
}

func TestHandleAdminChatAudio_GetSavedValueMasksKey(t *testing.T) {
	h, cookie := adminAuthedHandlerWithChatAudio(t, &fakeChatAudioStore{})
	patchChatAudio(t, h, cookie, map[string]interface{}{
		"transcribe_enabled": true, "transcribe_base_url": "https://x/v1",
		"transcribe_api_key": "sk-secret", "transcribe_model": "openai/whisper-large-v3",
	})

	code, resp := getChatAudio(t, h, cookie)
	if code != http.StatusOK {
		t.Fatalf("expected 200, got %d", code)
	}
	if !resp.TranscribeEnabled || resp.TranscribeBaseURL != "https://x/v1" ||
		resp.TranscribeModel != "openai/whisper-large-v3" || !resp.HasTranscribeAPIKey {
		t.Errorf("expected transcribe fields, got %+v", resp)
	}
}

func TestHandleAdminChatAudio_GetStoreError(t *testing.T) {
	store := &fakeChatAudioStore{getErr: errors.New("db unavailable")}
	h, cookie := adminAuthedHandlerWithChatAudio(t, store)
	code, _ := getChatAudio(t, h, cookie)
	if code != http.StatusInternalServerError {
		t.Errorf("expected 500, got %d", code)
	}
}

// TestHandleAdminChatAudio_PatchCreatesNewConfig proves a PATCH with no
// prior saved config creates one, never echoing the API key back.
func TestHandleAdminChatAudio_PatchCreatesNewConfig(t *testing.T) {
	store := &fakeChatAudioStore{getErr: ports.ErrChatAudioSettingsNotConfigured}
	h, cookie := adminAuthedHandlerWithChatAudio(t, store)
	rec := patchChatAudio(t, h, cookie, map[string]interface{}{
		"transcribe_enabled": true, "transcribe_base_url": "https://x/v1",
		"transcribe_api_key": "sk-test", "transcribe_model": "whisper",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "sk-test") {
		t.Errorf("expected the response to never contain the API key, got: %s", rec.Body.String())
	}
	var resp chatAudioResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if !resp.TranscribeEnabled || resp.TranscribeModel != "whisper" || !resp.HasTranscribeAPIKey {
		t.Errorf("unexpected response: %+v", resp)
	}
	if resp.UpdatedAt.IsZero() {
		t.Errorf("expected UpdatedAt set, got zero value")
	}
	if store.settings.TranscribeAPIKey == "" {
		t.Errorf("expected a stored API key, got empty")
	}
}

// TestHandleAdminChatAudio_PatchBlankAPIKeyPreservesExisting proves the
// "blank means unchanged" convention.
func TestHandleAdminChatAudio_PatchBlankAPIKeyPreservesExisting(t *testing.T) {
	store := &fakeChatAudioStore{}
	h, cookie := adminAuthedHandlerWithChatAudio(t, store)
	patchChatAudio(t, h, cookie, map[string]interface{}{
		"transcribe_base_url": "https://x/v1", "transcribe_api_key": "sk-keep-me", "transcribe_model": "whisper",
	})
	keptStored := store.settings.TranscribeAPIKey

	rec := patchChatAudio(t, h, cookie, map[string]interface{}{
		"transcribe_base_url": "https://x/v1", "transcribe_model": "whisper-2",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if keptStored == "" || store.settings.TranscribeAPIKey != keptStored {
		t.Errorf("expected the existing API key to survive a PATCH that left it blank, got %q want %q", store.settings.TranscribeAPIKey, keptStored)
	}
	if store.settings.TranscribeModel != "whisper-2" {
		t.Errorf("expected model updated, got %q", store.settings.TranscribeModel)
	}
}

// TestHandleAdminChatAudio_PatchClearAPIKeyRemovesIt proves
// clear_transcribe_api_key is the explicit way to remove a configured key.
func TestHandleAdminChatAudio_PatchClearAPIKeyRemovesIt(t *testing.T) {
	store := &fakeChatAudioStore{}
	h, cookie := adminAuthedHandlerWithChatAudio(t, store)
	patchChatAudio(t, h, cookie, map[string]interface{}{
		"transcribe_base_url": "https://x/v1", "transcribe_api_key": "sk-remove-me",
	})

	rec := patchChatAudio(t, h, cookie, map[string]interface{}{
		"transcribe_base_url": "https://x/v1", "clear_transcribe_api_key": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if store.settings.TranscribeAPIKey != "" {
		t.Errorf("expected clear_transcribe_api_key to remove the stored key, got %q", store.settings.TranscribeAPIKey)
	}
}

func TestHandleAdminChatAudio_PatchInvalidJSON(t *testing.T) {
	h, cookie := adminAuthedHandlerWithChatAudio(t, &fakeChatAudioStore{})
	req := httptest.NewRequest(http.MethodPatch, "/admin/api/chat-audio", strings.NewReader("not json"))
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rec.Code)
	}
}

func TestHandleAdminChatAudio_PatchLookupErrorPropagates(t *testing.T) {
	store := &fakeChatAudioStore{getErr: errors.New("db unavailable")}
	h, cookie := adminAuthedHandlerWithChatAudio(t, store)
	rec := patchChatAudio(t, h, cookie, map[string]interface{}{"transcribe_base_url": "https://x/v1"})
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("expected 500, got %d", rec.Code)
	}
}

func TestHandleAdminChatAudio_PatchStoreError(t *testing.T) {
	store := &fakeChatAudioStore{getErr: ports.ErrChatAudioSettingsNotConfigured, setErr: errors.New("write failed")}
	h, cookie := adminAuthedHandlerWithChatAudio(t, store)
	rec := patchChatAudio(t, h, cookie, map[string]interface{}{"transcribe_base_url": "https://x/v1"})
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("expected 500, got %d", rec.Code)
	}
}

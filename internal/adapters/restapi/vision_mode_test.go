package restapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"searchengine/internal/adapters/restapi"
	"searchengine/internal/application"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// newGPUModeServiceForTest wraps application.NewGPUModeService with a
// throwaway fakeFileStore for every test in this file that doesn't
// itself care about the save-generated-video-to-files side effect --
// see TestHandleVisionResult_SavesGeneratedFileOnce/
// TestHandleVisionGenerate_PassesChatIDThrough below for the tests that
// do, which construct application.NewGPUModeService directly instead.
func newGPUModeServiceForTest(store ports.GPUModeStore, controller ports.GPUModeController) *application.GPUModeService {
	return application.NewGPUModeService(store, controller, &fakeFileStore{})
}

// fakeGPUModeController is a local copy of internal/application's own
// unexported test fake -- restapi_test can't reach it from a different
// package. fakeGPUModeStore itself is already defined in
// gpu_mode_admin_test.go (same package, shared here directly).
type fakeGPUModeController struct {
	status    domain.GPUModeStatus
	statusErr error
	switchErr error

	generateJobID  string
	generateErr    error
	generateResult domain.GPUGenerateResult
	generateResErr error
	lastOpts       domain.VisionGenerateOptions
	viewContent    string
	viewBody       io.ReadCloser
	viewErr        error
}

func (f *fakeGPUModeController) Status(context.Context, domain.GPUModeSettings) (domain.GPUModeStatus, error) {
	return f.status, f.statusErr
}

func (f *fakeGPUModeController) ChatModel(context.Context, domain.GPUModeSettings) (domain.GPUModeStatus, error) {
	return f.status, f.statusErr
}

func (f *fakeGPUModeController) SetChatModel(context.Context, domain.GPUModeSettings, string) (domain.GPUModeStatus, error) {
	return f.status, f.switchErr
}

func (f *fakeGPUModeController) Switch(_ context.Context, _ domain.GPUModeSettings, target domain.GPUMode) (domain.GPUModeStatus, error) {
	if f.switchErr != nil {
		return f.status, f.switchErr
	}
	return domain.GPUModeStatus{Mode: f.status.Mode, Target: target, InProgress: true}, nil
}

func (f *fakeGPUModeController) Generate(_ context.Context, _ domain.GPUModeSettings, opts domain.VisionGenerateOptions) (string, error) {
	f.lastOpts = opts
	return f.generateJobID, f.generateErr
}

func (f *fakeGPUModeController) GenerateResult(context.Context, domain.GPUModeSettings, string) (domain.GPUGenerateResult, error) {
	return f.generateResult, f.generateResErr
}

func (f *fakeGPUModeController) ViewAsset(context.Context, domain.GPUModeSettings, string) (string, io.ReadCloser, error) {
	return f.viewContent, f.viewBody, f.viewErr
}

// gpuModeAuthedHandler mirrors chatAuthedHandler, wiring GPUModeService
// (and, optionally, Chat) instead.
func gpuModeAuthedHandler(t *testing.T, svc *application.GPUModeService, chat *application.ChatService) (*restapi.Handler, *http.Cookie) {
	t.Helper()
	h := restapi.New(restapi.Config{
		Search: &fakeSearch{}, Chat: chat, GPUModeService: svc,
		Users: testAdminUsersStore(),
	})
	body, _ := json.Marshal(map[string]string{"username": testAdminUser, "password": testAdminPass})
	req := httptest.NewRequest(http.MethodPost, "/login", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("expected a session cookie after login")
	}
	return h, cookies[0]
}

func doVisionRequest(t *testing.T, h *restapi.Handler, cookie *http.Cookie, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshaling request body: %v", err)
		}
		reader = bytes.NewReader(data)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	return rec
}

func TestHandleVisionMode_NilServiceIs404(t *testing.T) {
	h, cookie := gpuModeAuthedHandler(t, nil, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodGet, "/vision/api/mode", nil)
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rec.Code)
	}
}

// TestHandleVisionMode_MethodNotAllowed proves a non-GET/POST request
// never reaches handleVisionMode's own requireMethod check: since
// "/vision/api/mode" is registered only as "GET ..."/"POST ...", the mux
// falls through to the "/" catch-all (handleIndex), which 404s instead of
// the 405 requireMethod would give -- same reasoning as
// TestHandleChat_MethodNotAllowed.
func TestHandleVisionMode_MethodNotAllowed(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodDelete, "/vision/api/mode", nil)
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404 (falls through to the \"/\" catch-all), got %d", rec.Code)
	}
}

func TestHandleVisionMode_NotEnabledIs404(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{getErr: ports.ErrGPUModeSettingsNotConfigured}, &fakeGPUModeController{})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodGet, "/vision/api/mode", nil)
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rec.Code)
	}
}

func TestHandleVisionMode_StoreErrorIs502(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{getErr: errors.New("db down")}, &fakeGPUModeController{})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodGet, "/vision/api/mode", nil)
	if rec.Code != http.StatusBadGateway {
		t.Errorf("expected 502, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleVisionMode_ControllerErrorIs502(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{statusErr: errors.New("unreachable")})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodGet, "/vision/api/mode", nil)
	if rec.Code != http.StatusBadGateway {
		t.Errorf("expected 502, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleVisionMode_Success(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{status: domain.GPUModeStatus{Mode: domain.GPUModeChat}})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodGet, "/vision/api/mode", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if resp["mode"] != "chat" {
		t.Errorf("expected mode=chat, got %v", resp)
	}
}

func TestHandleVisionModeSwitch_NilServiceIs404(t *testing.T) {
	h, cookie := gpuModeAuthedHandler(t, nil, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodPost, "/vision/api/mode", map[string]string{"mode": "vision"})
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rec.Code)
	}
}

func TestHandleVisionModeSwitch_InvalidJSON(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodPost, "/vision/api/mode", "{not json")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rec.Code)
	}
}

func TestHandleVisionModeSwitch_InvalidMode(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodPost, "/vision/api/mode", map[string]string{"mode": "sleep"})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rec.Code)
	}
}

func TestHandleVisionModeSwitch_NotEnabledIs404(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{getErr: ports.ErrGPUModeSettingsNotConfigured}, &fakeGPUModeController{})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodPost, "/vision/api/mode", map[string]string{"mode": "vision"})
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rec.Code)
	}
}

func TestHandleVisionModeSwitch_ConflictIs409(t *testing.T) {
	controller := &fakeGPUModeController{
		status:    domain.GPUModeStatus{Mode: domain.GPUModeChat, Target: domain.GPUModeVision, InProgress: true},
		switchErr: fmt.Errorf("busy: %w", ports.ErrGPUModeSwitchConflict),
	}
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}}, controller)
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodPost, "/vision/api/mode", map[string]string{"mode": "chat"})
	if rec.Code != http.StatusConflict {
		t.Errorf("expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleVisionModeSwitch_ControllerErrorIs502(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{switchErr: errors.New("unreachable")})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodPost, "/vision/api/mode", map[string]string{"mode": "vision"})
	if rec.Code != http.StatusBadGateway {
		t.Errorf("expected 502, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleVisionModeSwitch_Success(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodPost, "/vision/api/mode", map[string]string{"mode": "vision"})
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if resp["target"] != "vision" || resp["in_progress"] != true {
		t.Errorf("expected an in-progress switch to vision, got %v", resp)
	}
}

func TestHandleVisionModeSwitch_RateLimitedIs429(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	// First switch succeeds; the second, immediately after, must be
	// blocked by the global dwell (see application.GPUModeService.Switch).
	doVisionRequest(t, h, cookie, http.MethodPost, "/vision/api/mode", map[string]string{"mode": "vision"})
	rec := doVisionRequest(t, h, cookie, http.MethodPost, "/vision/api/mode", map[string]string{"mode": "chat"})
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("expected 429, got %d: %s", rec.Code, rec.Body.String())
	}
}

// --- handleVisionGenerate/handleVisionResult/handleVisionAsset ---

func TestHandleVisionGenerate_NilServiceIs404(t *testing.T) {
	h, cookie := gpuModeAuthedHandler(t, nil, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodPost, "/vision/api/generate", map[string]string{"prompt": "a cat"})
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rec.Code)
	}
}

func TestHandleVisionGenerate_EmptyPromptIs400(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodPost, "/vision/api/generate", map[string]string{"prompt": ""})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rec.Code)
	}
}

func TestHandleVisionGenerate_InvalidJSON(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	req := httptest.NewRequest(http.MethodPost, "/vision/api/generate", bytes.NewReader([]byte("{not json")))
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rec.Code)
	}
}

func TestHandleVisionGenerate_NotEnabledIs404(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{getErr: ports.ErrGPUModeSettingsNotConfigured}, &fakeGPUModeController{})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodPost, "/vision/api/generate", map[string]string{"prompt": "a cat"})
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rec.Code)
	}
}

func TestHandleVisionGenerate_NotInVisionModeIs409(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}},
		&fakeGPUModeController{generateErr: fmt.Errorf("wrapped: %w", ports.ErrGPUGenerateNotInVisionMode)})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodPost, "/vision/api/generate", map[string]string{"prompt": "a cat"})
	if rec.Code != http.StatusConflict {
		t.Errorf("expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleVisionGenerate_ControllerErrorIs502(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}},
		&fakeGPUModeController{generateErr: errors.New("unreachable")})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodPost, "/vision/api/generate", map[string]string{"prompt": "a cat"})
	if rec.Code != http.StatusBadGateway {
		t.Errorf("expected 502, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleVisionGenerate_Success(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}},
		&fakeGPUModeController{generateJobID: "abc-123"})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodPost, "/vision/api/generate", map[string]string{"prompt": "a cat"})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if resp["job_id"] != "abc-123" {
		t.Errorf("expected job_id=abc-123, got %v", resp)
	}
}

func TestHandleVisionGenerate_InvalidAspectRatioIs400(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodPost, "/vision/api/generate",
		map[string]any{"prompt": "a cat", "aspect_ratio": "not-a-real-ratio"})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleVisionGenerate_NegativeDurationIs400(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodPost, "/vision/api/generate",
		map[string]any{"prompt": "a cat", "duration_seconds": -1})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestHandleVisionGenerate_LargeDurationIsAccepted proves duration_seconds
// has no invented upper bound -- see visionMinDurationSeconds's own doc
// comment.
func TestHandleVisionGenerate_LargeDurationIsAccepted(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{generateJobID: "abc-123"})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodPost, "/vision/api/generate",
		map[string]any{"prompt": "a cat", "duration_seconds": 999})
	if rec.Code != http.StatusAccepted {
		t.Errorf("expected 202, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleVisionGenerate_OptionsPassThrough(t *testing.T) {
	controller := &fakeGPUModeController{generateJobID: "abc-123"}
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}}, controller)
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodPost, "/vision/api/generate", map[string]any{
		"prompt": "a cat", "aspect_ratio": "1:1 (Square)", "duration_seconds": 7,
		"megapixels": 1.2, "negative_prompt": "blurry", "enhance_prompt": true,
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d: %s", rec.Code, rec.Body.String())
	}
	want := domain.VisionGenerateOptions{
		Prompt: "a cat", AspectRatio: "1:1 (Square)", DurationSeconds: 7,
		Megapixels: 1.2, NegativePrompt: "blurry", EnhancePrompt: true,
	}
	if controller.lastOpts != want {
		t.Errorf("expected options passed through, got %+v want %+v", controller.lastOpts, want)
	}
}

func TestHandleVisionGenerate_InvalidMegapixelsIs400(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodPost, "/vision/api/generate",
		map[string]any{"prompt": "a cat", "megapixels": 20.0})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestHandleVisionGenerate_ChatIDFlowsThroughToSavedFile is an
// end-to-end check (through the real application.GPUModeService, not
// newGPUModeServiceForTest's throwaway fake) that a chat_id given at
// submit time results in GET /vision/api/result later reporting a
// file_id once the job is done -- proving the whole request/response
// wiring (not just GPUModeService's own already-thoroughly-unit-tested
// internals) actually threads chat_id/file_id end to end.
func TestHandleVisionGenerate_ChatIDFlowsThroughToSavedFile(t *testing.T) {
	files := &fakeFileStore{}
	controller := &fakeGPUModeController{
		generateJobID:  "abc-123",
		generateResult: domain.GPUGenerateResult{Status: "done", ViewURL: "/gpu/api/view?filename=out.mp4"},
		viewContent:    "video/mp4",
		viewBody:       io.NopCloser(strings.NewReader("video-bytes")),
	}
	svc := application.NewGPUModeService(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}}, controller, files)
	h, cookie := gpuModeAuthedHandler(t, svc, nil)

	rec := doVisionRequest(t, h, cookie, http.MethodPost, "/vision/api/generate", map[string]string{"prompt": "a cat", "chat_id": "chat-42"})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d: %s", rec.Code, rec.Body.String())
	}

	rec = doVisionRequest(t, h, cookie, http.MethodGet, "/vision/api/result?job_id=abc-123", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if resp["file_id"] == nil || resp["file_id"] == "" {
		t.Fatalf("expected a non-empty file_id, got %v", resp)
	}
	var foundChatID string
	for _, ownerFiles := range files.byOwner {
		for _, f := range ownerFiles {
			foundChatID = f.meta.ChatID
		}
	}
	if foundChatID != "chat-42" {
		t.Fatalf("expected the submitted chat_id threaded through to the saved file, got %+v", files.byOwner)
	}
}

func TestHandleVisionResult_NilServiceIs404(t *testing.T) {
	h, cookie := gpuModeAuthedHandler(t, nil, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodGet, "/vision/api/result?job_id=abc-123", nil)
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rec.Code)
	}
}

func TestHandleVisionResult_MissingJobIDIs400(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodGet, "/vision/api/result", nil)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rec.Code)
	}
}

func TestHandleVisionResult_NotEnabledIs404(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{getErr: ports.ErrGPUModeSettingsNotConfigured}, &fakeGPUModeController{})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodGet, "/vision/api/result?job_id=abc-123", nil)
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rec.Code)
	}
}

func TestHandleVisionResult_ControllerErrorIs502(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}},
		&fakeGPUModeController{generateResErr: errors.New("unreachable")})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodGet, "/vision/api/result?job_id=abc-123", nil)
	if rec.Code != http.StatusBadGateway {
		t.Errorf("expected 502, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleVisionResult_PendingHasNoViewURL(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}},
		&fakeGPUModeController{generateResult: domain.GPUGenerateResult{Status: "pending"}})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodGet, "/vision/api/result?job_id=abc-123", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if resp["status"] != "pending" || resp["view_url"] != nil {
		t.Errorf("expected pending with no view_url, got %v", resp)
	}
}

// TestHandleVisionResult_IncludesProgressWhenObserved proves a
// GPUGenerateResult.Progress set by the controller is round-tripped into
// the JSON response's progress field -- the only new wire contract this
// change adds.
func TestHandleVisionResult_IncludesProgressWhenObserved(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}},
		&fakeGPUModeController{generateResult: domain.GPUGenerateResult{
			Status:   "pending",
			Progress: &domain.GPUGenerateProgress{Value: 7, Max: 20},
		}})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodGet, "/vision/api/result?job_id=abc-123", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	progress, ok := resp["progress"].(map[string]any)
	if !ok {
		t.Fatalf("expected a progress object, got %v", resp)
	}
	if progress["value"] != 7.0 || progress["max"] != 20.0 {
		t.Errorf("expected progress {7 20}, got %v", progress)
	}
}

// TestHandleVisionResult_OmitsProgressWhenNotObserved proves the
// progress key is absent entirely (not a null) when the controller
// result has none -- including on an otherwise-pending result, matching
// the wire contract's "present only once a sampling update has been
// observed" rule.
func TestHandleVisionResult_OmitsProgressWhenNotObserved(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}},
		&fakeGPUModeController{generateResult: domain.GPUGenerateResult{Status: "pending"}})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodGet, "/vision/api/result?job_id=abc-123", nil)
	if strings.Contains(rec.Body.String(), "progress") {
		t.Fatalf("expected no progress key in response, got %s", rec.Body.String())
	}
}

func TestHandleVisionResult_DoneRewritesViewURLThroughSearchServer(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}},
		&fakeGPUModeController{generateResult: domain.GPUGenerateResult{Status: "done", ViewURL: "/gpu/api/view?filename=out.mp4"}})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodGet, "/vision/api/result?job_id=abc-123", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if resp["view_url"] != "/vision/api/asset?job_id=abc-123" {
		t.Errorf("expected the view_url rewritten to this service's own /vision/api/asset, got %v", resp)
	}
}

func TestHandleVisionAsset_NilServiceIs404(t *testing.T) {
	h, cookie := gpuModeAuthedHandler(t, nil, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodGet, "/vision/api/asset?job_id=abc-123", nil)
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rec.Code)
	}
}

func TestHandleVisionAsset_MissingJobIDIs400(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodGet, "/vision/api/asset", nil)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rec.Code)
	}
}

func TestHandleVisionAsset_NotEnabledIs404(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{getErr: ports.ErrGPUModeSettingsNotConfigured}, &fakeGPUModeController{})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodGet, "/vision/api/asset?job_id=abc-123", nil)
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rec.Code)
	}
}

func TestHandleVisionAsset_ResultControllerErrorIs502(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}},
		&fakeGPUModeController{generateResErr: errors.New("unreachable")})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodGet, "/vision/api/asset?job_id=abc-123", nil)
	if rec.Code != http.StatusBadGateway {
		t.Errorf("expected 502, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleVisionAsset_NotDoneIs404(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}},
		&fakeGPUModeController{generateResult: domain.GPUGenerateResult{Status: "pending"}})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodGet, "/vision/api/asset?job_id=abc-123", nil)
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleVisionAsset_ViewAssetErrorIs502(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}},
		&fakeGPUModeController{
			generateResult: domain.GPUGenerateResult{Status: "done", ViewURL: "/gpu/api/view?filename=out.mp4"},
			viewErr:        errors.New("unreachable"),
		})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodGet, "/vision/api/asset?job_id=abc-123", nil)
	if rec.Code != http.StatusBadGateway {
		t.Errorf("expected 502, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleVisionAsset_Success(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}},
		&fakeGPUModeController{
			generateResult: domain.GPUGenerateResult{Status: "done", ViewURL: "/gpu/api/view?filename=out.mp4"},
			viewContent:    "video/mp4",
			viewBody:       io.NopCloser(strings.NewReader("video-bytes")),
		})
	h, cookie := gpuModeAuthedHandler(t, svc, nil)
	rec := doVisionRequest(t, h, cookie, http.MethodGet, "/vision/api/asset?job_id=abc-123", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Type") != "video/mp4" {
		t.Errorf("expected Content-Type video/mp4, got %q", rec.Header().Get("Content-Type"))
	}
	if rec.Body.String() != "video-bytes" {
		t.Errorf("expected the asset bytes streamed through, got %q", rec.Body.String())
	}
}

// --- handleChat's own GPU-mode availability check ---

func TestHandleChat_GPUModeVisionMakesChatUnavailable(t *testing.T) {
	svc := newGPUModeServiceForTest(
		&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}},
		&fakeGPUModeController{status: domain.GPUModeStatus{Mode: domain.GPUModeVision, InProgress: false}},
	)
	// Populate the cache the same way cmd/search's own background poll
	// would, before any chat request arrives.
	svc.RefreshCache(context.Background())

	chatSvc := application.NewChatService(&fakeChatCompleter{answer: "hi"}, nil, nil, nil, nil, &fakeChatEndpointStore{endpoint: domain.ChatModel{Enabled: true}}, application.VisionConfig{})
	h, cookie := gpuModeAuthedHandler(t, svc, chatSvc)

	rec := doVisionRequest(t, h, cookie, http.MethodPost, "/chat", map[string]any{
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
	})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if resp["error"] != "gpu_mode_unavailable" || resp["mode"] != "vision" {
		t.Errorf("unexpected response body: %v", resp)
	}
}

func TestHandleChat_GPUModeChatAllowsChatThrough(t *testing.T) {
	svc := newGPUModeServiceForTest(
		&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}},
		&fakeGPUModeController{status: domain.GPUModeStatus{Mode: domain.GPUModeChat}},
	)
	svc.RefreshCache(context.Background())

	chatSvc := application.NewChatService(&fakeChatCompleter{answer: "hi there"}, nil, nil, nil, nil, &fakeChatEndpointStore{endpoint: domain.ChatModel{Enabled: true}}, application.VisionConfig{})
	h, cookie := gpuModeAuthedHandler(t, svc, chatSvc)

	rec := awaitChatJob(t, h, cookie, doVisionRequest(t, h, cookie, http.MethodPost, "/chat", map[string]any{
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleChat_GPUModeDisabledAllowsChatThrough(t *testing.T) {
	svc := newGPUModeServiceForTest(&fakeGPUModeStore{getErr: ports.ErrGPUModeSettingsNotConfigured}, &fakeGPUModeController{})
	svc.RefreshCache(context.Background())

	chatSvc := application.NewChatService(&fakeChatCompleter{answer: "hi there"}, nil, nil, nil, nil, &fakeChatEndpointStore{endpoint: domain.ChatModel{Enabled: true}}, application.VisionConfig{})
	h, cookie := gpuModeAuthedHandler(t, svc, chatSvc)

	rec := awaitChatJob(t, h, cookie, doVisionRequest(t, h, cookie, http.MethodPost, "/chat", map[string]any{
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleChat_NilGPUModeServiceAllowsChatThrough(t *testing.T) {
	chatSvc := application.NewChatService(&fakeChatCompleter{answer: "hi there"}, nil, nil, nil, nil, &fakeChatEndpointStore{endpoint: domain.ChatModel{Enabled: true}}, application.VisionConfig{})
	h, cookie := chatAuthedHandler(t, chatSvc)

	rec := postChat(t, h, cookie, map[string]any{
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleChat_GPUModeChatInProgressMakesChatUnavailable(t *testing.T) {
	svc := newGPUModeServiceForTest(
		&fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true}},
		&fakeGPUModeController{status: domain.GPUModeStatus{Mode: domain.GPUModeChat, InProgress: true}},
	)
	svc.RefreshCache(context.Background())

	chatSvc := application.NewChatService(&fakeChatCompleter{answer: "hi"}, nil, nil, nil, nil, &fakeChatEndpointStore{endpoint: domain.ChatModel{Enabled: true}}, application.VisionConfig{})
	h, cookie := gpuModeAuthedHandler(t, svc, chatSvc)
	rec := doVisionRequest(t, h, cookie, http.MethodPost, "/chat", map[string]any{
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
	})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["mode"] != "chat" || resp["in_progress"] != true {
		t.Errorf("unexpected body: %v", resp)
	}
}

type fakeEnsurer struct{ err error }

func (f fakeEnsurer) EnsureChatModel(context.Context, string) error { return f.err }

func TestHandleChat_ChatModelEnsureErrors(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		inProgress bool
		detail     bool
	}{
		{"switching", fmt.Errorf("wrapped: %w", ports.ErrChatModelSwitching), true, false},
		{"failed", fmt.Errorf("%w: rollback", ports.ErrChatModelSwitchFailed), false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			chatSvc := application.NewChatService(&fakeChatCompleter{answer: "hi"}, nil, nil, nil, nil, &fakeChatEndpointStore{endpoint: domain.ChatModel{Enabled: true}}, application.VisionConfig{})
			chatSvc.SetChatModelEnsurer(fakeEnsurer{err: c.err})
			h, cookie := chatAuthedHandler(t, chatSvc)
			rec := postChat(t, h, cookie, map[string]any{
				"messages": []map[string]string{{"role": "user", "content": "hi"}},
			})
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("expected 503, got %d: %s", rec.Code, rec.Body.String())
			}
			var resp map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("decoding: %v", err)
			}
			if resp["error"] != "gpu_mode_unavailable" || resp["mode"] != "chat" || resp["in_progress"] != c.inProgress {
				t.Errorf("unexpected body: %v", resp)
			}
			if _, has := resp["detail"]; has != c.detail {
				t.Errorf("detail presence = %v, want %v: %v", has, c.detail, resp)
			}
		})
	}
}

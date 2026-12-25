package application

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

type fakeGPUModeStore struct {
	cfg       domain.GPUModeSettings
	notConfig bool
	err       error
}

func (f *fakeGPUModeStore) GetGPUModeSettings(ctx context.Context) (domain.GPUModeSettings, error) {
	if f.notConfig {
		return domain.GPUModeSettings{}, ports.ErrGPUModeSettingsNotConfigured
	}
	if f.err != nil {
		return domain.GPUModeSettings{}, f.err
	}
	return f.cfg, nil
}

func (f *fakeGPUModeStore) SetGPUModeSettings(ctx context.Context, v domain.GPUModeSettings) error {
	f.cfg = v
	return nil
}

type fakeGPUModeController struct {
	status    domain.GPUModeStatus
	statusErr error
	switchErr error

	switchCalls int
	lastTarget  domain.GPUMode

	// chatSeq is returned by ChatModel in order (the last one repeats);
	// empty falls back to status.
	chatSeq      []domain.GPUModeStatus
	chatCalls    int
	chatErr      error
	chatErrAfter int // ChatModel errors on calls > chatErrAfter once chatErr is set
	chatErrUntil int // when > 0, errors only on calls <= chatErrUntil
	setChatErr   error
	setChatCalls int
	lastChatID   string
	setChatHook  func()

	generateJobID  string
	generateErr    error
	generateResult domain.GPUGenerateResult
	generateResErr error
	lastOpts       domain.VisionGenerateOptions
	viewContent    string
	viewBody       io.ReadCloser
	viewErr        error
}

func (f *fakeGPUModeController) Status(ctx context.Context, cfg domain.GPUModeSettings) (domain.GPUModeStatus, error) {
	return f.status, f.statusErr
}

func (f *fakeGPUModeController) ChatModel(ctx context.Context, cfg domain.GPUModeSettings) (domain.GPUModeStatus, error) {
	f.chatCalls++
	if f.chatErr != nil && f.chatCalls > f.chatErrAfter && (f.chatErrUntil == 0 || f.chatCalls <= f.chatErrUntil) {
		return domain.GPUModeStatus{}, f.chatErr
	}
	if len(f.chatSeq) == 0 {
		return f.status, nil
	}
	i := f.chatCalls - 1
	if i >= len(f.chatSeq) {
		i = len(f.chatSeq) - 1
	}
	return f.chatSeq[i], nil
}

func (f *fakeGPUModeController) SetChatModel(ctx context.Context, cfg domain.GPUModeSettings, id string) (domain.GPUModeStatus, error) {
	f.setChatCalls++
	f.lastChatID = id
	if f.setChatHook != nil {
		f.setChatHook()
	}
	return f.status, f.setChatErr
}

func (f *fakeGPUModeController) Switch(ctx context.Context, cfg domain.GPUModeSettings, target domain.GPUMode) (domain.GPUModeStatus, error) {
	f.switchCalls++
	f.lastTarget = target
	return f.status, f.switchErr
}

func (f *fakeGPUModeController) Generate(ctx context.Context, cfg domain.GPUModeSettings, opts domain.VisionGenerateOptions) (string, error) {
	f.lastOpts = opts
	return f.generateJobID, f.generateErr
}

func (f *fakeGPUModeController) GenerateResult(ctx context.Context, cfg domain.GPUModeSettings, jobID string) (domain.GPUGenerateResult, error) {
	return f.generateResult, f.generateResErr
}

func (f *fakeGPUModeController) ViewAsset(ctx context.Context, cfg domain.GPUModeSettings, viewURL string) (string, io.ReadCloser, error) {
	return f.viewContent, f.viewBody, f.viewErr
}

func newTestGPUModeService(store *fakeGPUModeStore, controller *fakeGPUModeController) *GPUModeService {
	return newTestGPUModeServiceWithFiles(store, controller, nil)
}

func newTestGPUModeServiceWithFiles(store *fakeGPUModeStore, controller *fakeGPUModeController, files ports.FileStore) *GPUModeService {
	s := NewGPUModeService(store, controller, files)
	s.now = time.Now
	return s
}

// fakeFileStore is a minimal ports.FileStore fake -- only SaveFile is
// exercised by GPUModeService, the rest just need to satisfy the
// interface.
type fakeFileStore struct {
	saveErr    error
	saved      []domain.UploadedFile
	savedData  [][]byte
	nextFileID string
}

func (f *fakeFileStore) ListFiles(context.Context, string) ([]domain.UploadedFile, error) {
	return nil, nil
}
func (f *fakeFileStore) ListFilesForChat(context.Context, string, string) ([]domain.UploadedFile, error) {
	return nil, nil
}
func (f *fakeFileStore) SaveFile(_ context.Context, ownerUserID, chatID, filename, contentType string, data []byte) (domain.UploadedFile, error) {
	if f.saveErr != nil {
		return domain.UploadedFile{}, f.saveErr
	}
	id := f.nextFileID
	if id == "" {
		id = "file-1"
	}
	uf := domain.UploadedFile{ID: id, OwnerUserID: ownerUserID, ChatID: chatID, Filename: filename, ContentType: contentType, Size: int64(len(data))}
	f.saved = append(f.saved, uf)
	f.savedData = append(f.savedData, data)
	return uf, nil
}
func (f *fakeFileStore) GetFile(context.Context, string, string) (domain.UploadedFile, []byte, error) {
	return domain.UploadedFile{}, nil, nil
}
func (f *fakeFileStore) DeleteFile(context.Context, string, string) error { return nil }

func TestGPUModeService_Status_NotConfiguredMeansDisabledNotError(t *testing.T) {
	s := newTestGPUModeService(&fakeGPUModeStore{notConfig: true}, &fakeGPUModeController{})
	st, enabled, err := s.Status(context.Background())
	if err != nil || enabled || st != (domain.GPUModeStatus{}) {
		t.Fatalf("expected disabled/no-error, got st=%+v enabled=%v err=%v", st, enabled, err)
	}
}

func TestGPUModeService_Status_ExplicitlyDisabledMeansDisabled(t *testing.T) {
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: false}}, &fakeGPUModeController{})
	_, enabled, err := s.Status(context.Background())
	if err != nil || enabled {
		t.Fatalf("expected disabled/no-error, got enabled=%v err=%v", enabled, err)
	}
}

func TestGPUModeService_Status_StoreErrorPropagates(t *testing.T) {
	wantErr := errors.New("db down")
	s := newTestGPUModeService(&fakeGPUModeStore{err: wantErr}, &fakeGPUModeController{})
	_, _, err := s.Status(context.Background())
	if !errors.Is(err, wantErr) {
		t.Fatalf("expected store error to propagate, got %v", err)
	}
}

func TestGPUModeService_Status_EnabledCallsControllerAndCaches(t *testing.T) {
	want := domain.GPUModeStatus{Mode: domain.GPUModeChat}
	s := newTestGPUModeService(
		&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}},
		&fakeGPUModeController{status: want},
	)
	st, enabled, err := s.Status(context.Background())
	if err != nil || !enabled || st != want {
		t.Fatalf("unexpected result: st=%+v enabled=%v err=%v", st, enabled, err)
	}
	cached, cacheEnabled := s.CachedMode()
	if !cacheEnabled || cached != want {
		t.Fatalf("expected Status to populate the cache, got cached=%+v enabled=%v", cached, cacheEnabled)
	}
}

func TestGPUModeService_Status_ControllerErrorStillReportsEnabled(t *testing.T) {
	wantErr := errors.New("gpu-control unreachable")
	s := newTestGPUModeService(
		&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}},
		&fakeGPUModeController{statusErr: wantErr},
	)
	_, enabled, err := s.Status(context.Background())
	if !enabled {
		t.Fatal("expected enabled=true even when the live call fails")
	}
	if !errors.Is(err, wantErr) {
		t.Fatalf("expected controller error to propagate, got %v", err)
	}
}

func TestGPUModeService_RefreshCache_DisabledClearsCache(t *testing.T) {
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{status: domain.GPUModeStatus{Mode: domain.GPUModeChat}})
	s.RefreshCache(context.Background())
	if _, enabled := s.CachedMode(); !enabled {
		t.Fatal("expected cache populated after first refresh")
	}

	s.settings = &fakeGPUModeStore{notConfig: true}
	s.RefreshCache(context.Background())
	if _, enabled := s.CachedMode(); enabled {
		t.Fatal("expected cache cleared once disabled")
	}
}

func TestGPUModeService_RefreshCache_StoreErrorLeavesCacheUntouched(t *testing.T) {
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{status: domain.GPUModeStatus{Mode: domain.GPUModeVision}})
	s.RefreshCache(context.Background())

	s.settings = &fakeGPUModeStore{err: errors.New("db down")}
	s.RefreshCache(context.Background())
	cached, enabled := s.CachedMode()
	if !enabled || cached.Mode != domain.GPUModeVision {
		t.Fatalf("expected stale cache preserved on store error, got %+v enabled=%v", cached, enabled)
	}
}

func TestGPUModeService_RefreshCache_LiveErrorLeavesCacheUntouched(t *testing.T) {
	controller := &fakeGPUModeController{status: domain.GPUModeStatus{Mode: domain.GPUModeChat}}
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, controller)
	s.RefreshCache(context.Background())

	controller.statusErr = errors.New("timeout")
	s.RefreshCache(context.Background())
	cached, enabled := s.CachedMode()
	if !enabled || cached.Mode != domain.GPUModeChat {
		t.Fatalf("expected stale cache preserved on live error, got %+v enabled=%v", cached, enabled)
	}
}

func TestGPUModeService_CachedMode_DefaultsToDisabled(t *testing.T) {
	s := newTestGPUModeService(&fakeGPUModeStore{notConfig: true}, &fakeGPUModeController{})
	if _, enabled := s.CachedMode(); enabled {
		t.Fatal("expected a fresh service to report disabled")
	}
}

func TestGPUModeService_Switch_NotEnabledReturnsErrGPUModeNotEnabled(t *testing.T) {
	s := newTestGPUModeService(&fakeGPUModeStore{notConfig: true}, &fakeGPUModeController{})
	_, err := s.Switch(context.Background(), "acct1", domain.GPUModeVision)
	if !errors.Is(err, ErrGPUModeNotEnabled) {
		t.Fatalf("expected ErrGPUModeNotEnabled, got %v", err)
	}
}

func TestGPUModeService_Switch_StoreErrorPropagates(t *testing.T) {
	wantErr := errors.New("db down")
	s := newTestGPUModeService(&fakeGPUModeStore{err: wantErr}, &fakeGPUModeController{})
	_, err := s.Switch(context.Background(), "acct1", domain.GPUModeVision)
	if !errors.Is(err, wantErr) {
		t.Fatalf("expected store error to propagate, got %v", err)
	}
}

func TestGPUModeService_Switch_Success(t *testing.T) {
	want := domain.GPUModeStatus{Mode: domain.GPUModeChat, Target: domain.GPUModeVision, InProgress: true}
	controller := &fakeGPUModeController{status: want}
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, controller)

	st, err := s.Switch(context.Background(), "acct1", domain.GPUModeVision)
	if err != nil {
		t.Fatalf("Switch: %v", err)
	}
	if st != want {
		t.Fatalf("unexpected status: %+v", st)
	}
	if controller.switchCalls != 1 || controller.lastTarget != domain.GPUModeVision {
		t.Fatalf("expected exactly one Switch(vision) call, got calls=%d target=%s", controller.switchCalls, controller.lastTarget)
	}
	if cached, enabled := s.CachedMode(); !enabled || cached != want {
		t.Fatalf("expected a successful Switch to populate the cache, got %+v enabled=%v", cached, enabled)
	}
}

func TestGPUModeService_Switch_ControllerErrorStillConsumesDwellAndRateLimit(t *testing.T) {
	controller := &fakeGPUModeController{switchErr: errors.New("gpu-control unreachable")}
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, controller)

	_, err := s.Switch(context.Background(), "acct1", domain.GPUModeVision)
	if err == nil {
		t.Fatal("expected the controller error to propagate")
	}
	// A second immediate attempt must still be blocked by dwell, proving
	// the gate is applied before the (failing) live call, not after.
	_, err2 := s.Switch(context.Background(), "acct1", domain.GPUModeChat)
	if !errors.Is(err2, ErrGPUModeSwitchTooSoon) {
		t.Fatalf("expected ErrGPUModeSwitchTooSoon on the immediate retry, got %v", err2)
	}
}

func TestGPUModeService_Switch_DwellBlocksImmediateSecondSwitch(t *testing.T) {
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{})
	fixed := time.Now()
	s.now = func() time.Time { return fixed }

	if _, err := s.Switch(context.Background(), "acct1", domain.GPUModeVision); err != nil {
		t.Fatalf("first switch: %v", err)
	}
	_, err := s.Switch(context.Background(), "acct2", domain.GPUModeChat)
	if !errors.Is(err, ErrGPUModeSwitchTooSoon) {
		t.Fatalf("expected ErrGPUModeSwitchTooSoon (dwell is global, not per-account), got %v", err)
	}
}

func TestGPUModeService_Switch_DwellClearsAfterInterval(t *testing.T) {
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{})
	current := time.Now()
	s.now = func() time.Time { return current }

	if _, err := s.Switch(context.Background(), "acct1", domain.GPUModeVision); err != nil {
		t.Fatalf("first switch: %v", err)
	}
	current = current.Add(gpuModeSwitchDwell + time.Second)
	if _, err := s.Switch(context.Background(), "acct1", domain.GPUModeChat); err != nil {
		t.Fatalf("expected the second switch to succeed once the dwell interval passes, got %v", err)
	}
}

func TestGPUModeService_Switch_PerAccountRateLimit(t *testing.T) {
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{})
	current := time.Now()
	s.now = func() time.Time { return current }

	for i := 0; i < gpuModeSwitchRateLimit; i++ {
		// Advance past the dwell each time so only the rate limit is
		// under test here, not the global dwell.
		current = current.Add(gpuModeSwitchDwell + time.Second)
		if _, err := s.Switch(context.Background(), "acct1", domain.GPUModeVision); err != nil {
			t.Fatalf("switch %d: unexpected error %v", i, err)
		}
	}
	current = current.Add(gpuModeSwitchDwell + time.Second)
	_, err := s.Switch(context.Background(), "acct1", domain.GPUModeVision)
	if !errors.Is(err, ErrGPUModeRateLimited) {
		t.Fatalf("expected ErrGPUModeRateLimited on the %dth switch, got %v", gpuModeSwitchRateLimit+1, err)
	}
}

func TestGPUModeService_Switch_RateLimitWindowSlidesAndFreesUp(t *testing.T) {
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{})
	current := time.Now()
	s.now = func() time.Time { return current }

	for i := 0; i < gpuModeSwitchRateLimit; i++ {
		current = current.Add(gpuModeSwitchDwell + time.Second)
		if _, err := s.Switch(context.Background(), "acct1", domain.GPUModeVision); err != nil {
			t.Fatalf("switch %d: unexpected error %v", i, err)
		}
	}
	// Move past the rate-limit window entirely -- every earlier switch
	// should have aged out, freeing the account back up.
	current = current.Add(gpuModeRateLimitWindow + time.Minute)
	if _, err := s.Switch(context.Background(), "acct1", domain.GPUModeVision); err != nil {
		t.Fatalf("expected the account to be free again once the window slides, got %v", err)
	}
}

func TestGPUModeService_Switch_RateLimitIsPerAccount(t *testing.T) {
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{})
	current := time.Now()
	s.now = func() time.Time { return current }

	for i := 0; i < gpuModeSwitchRateLimit; i++ {
		current = current.Add(gpuModeSwitchDwell + time.Second)
		if _, err := s.Switch(context.Background(), "acct1", domain.GPUModeVision); err != nil {
			t.Fatalf("acct1 switch %d: unexpected error %v", i, err)
		}
	}
	current = current.Add(gpuModeSwitchDwell + time.Second)
	if _, err := s.Switch(context.Background(), "acct2", domain.GPUModeVision); err != nil {
		t.Fatalf("expected a different account to be unaffected by acct1's rate limit, got %v", err)
	}
}

func TestGPUModeService_Generate_NotEnabled(t *testing.T) {
	s := newTestGPUModeService(&fakeGPUModeStore{notConfig: true}, &fakeGPUModeController{})
	if _, err := s.Generate(context.Background(), "user1", "chat1", domain.VisionGenerateOptions{Prompt: "a cat"}); !errors.Is(err, ErrGPUModeNotEnabled) {
		t.Fatalf("expected ErrGPUModeNotEnabled, got %v", err)
	}
}

func TestGPUModeService_Generate_StoreErrorPropagates(t *testing.T) {
	wantErr := errors.New("db down")
	s := newTestGPUModeService(&fakeGPUModeStore{err: wantErr}, &fakeGPUModeController{})
	if _, err := s.Generate(context.Background(), "user1", "chat1", domain.VisionGenerateOptions{Prompt: "a cat"}); !errors.Is(err, wantErr) {
		t.Fatalf("expected store error to propagate, got %v", err)
	}
}

func TestGPUModeService_Generate_Success(t *testing.T) {
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{generateJobID: "abc-123"})
	id, err := s.Generate(context.Background(), "user1", "chat1", domain.VisionGenerateOptions{Prompt: "a cat"})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if id != "abc-123" {
		t.Fatalf("expected abc-123, got %q", id)
	}
}

func TestGPUModeService_Generate_ControllerErrorPropagates(t *testing.T) {
	wantErr := errors.New("gpu-control unreachable")
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{generateErr: wantErr})
	if _, err := s.Generate(context.Background(), "user1", "chat1", domain.VisionGenerateOptions{Prompt: "a cat"}); !errors.Is(err, wantErr) {
		t.Fatalf("expected controller error to propagate, got %v", err)
	}
}

func TestGPUModeService_Generate_OptionsPassThrough(t *testing.T) {
	controller := &fakeGPUModeController{generateJobID: "abc-123"}
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, controller)
	opts := domain.VisionGenerateOptions{
		Prompt:          "a cat",
		AspectRatio:     "9:16 (Portrait Widescreen)",
		DurationSeconds: 8,
		Megapixels:      1.2,
		NegativePrompt:  "blurry",
		EnhancePrompt:   true,
	}
	if _, err := s.Generate(context.Background(), "user1", "chat1", opts); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if controller.lastOpts != opts {
		t.Fatalf("expected opts passed through unchanged, got %+v want %+v", controller.lastOpts, opts)
	}
}

func TestGPUModeService_GenerateResult_NotEnabled(t *testing.T) {
	s := newTestGPUModeService(&fakeGPUModeStore{notConfig: true}, &fakeGPUModeController{})
	if _, err := s.GenerateResult(context.Background(), "user1", "abc-123"); !errors.Is(err, ErrGPUModeNotEnabled) {
		t.Fatalf("expected ErrGPUModeNotEnabled, got %v", err)
	}
}

func TestGPUModeService_GenerateResult_StoreErrorPropagates(t *testing.T) {
	wantErr := errors.New("db down")
	s := newTestGPUModeService(&fakeGPUModeStore{err: wantErr}, &fakeGPUModeController{})
	if _, err := s.GenerateResult(context.Background(), "user1", "abc-123"); !errors.Is(err, wantErr) {
		t.Fatalf("expected store error to propagate, got %v", err)
	}
}

func TestGPUModeService_GenerateResult_Success(t *testing.T) {
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}},
		&fakeGPUModeController{generateResult: domain.GPUGenerateResult{Status: "done", ViewURL: "/gpu/api/view?filename=out.mp4"}})
	result, err := s.GenerateResult(context.Background(), "user1", "abc-123")
	if err != nil {
		t.Fatalf("GenerateResult: %v", err)
	}
	if result.Status != "done" || result.ViewURL == "" {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestGPUModeService_GenerateResult_ControllerErrorPropagates(t *testing.T) {
	wantErr := errors.New("gpu-control unreachable")
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{generateResErr: wantErr})
	if _, err := s.GenerateResult(context.Background(), "user1", "abc-123"); !errors.Is(err, wantErr) {
		t.Fatalf("expected controller error to propagate, got %v", err)
	}
}

func TestGPUModeService_GenerateResult_SavesGeneratedFileOnce(t *testing.T) {
	controller := &fakeGPUModeController{
		generateJobID:  "abc-123",
		generateResult: domain.GPUGenerateResult{Status: "done", ViewURL: "/gpu/api/view?filename=out.mp4"},
		viewContent:    "video/mp4",
		viewBody:       io.NopCloser(strings.NewReader("video-bytes")),
	}
	files := &fakeFileStore{}
	s := newTestGPUModeServiceWithFiles(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, controller, files)

	jobID, err := s.Generate(context.Background(), "user1", "chat1", domain.VisionGenerateOptions{Prompt: "a cat"})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	result, err := s.GenerateResult(context.Background(), "user1", jobID)
	if err != nil {
		t.Fatalf("GenerateResult: %v", err)
	}
	if result.FileID == "" {
		t.Fatalf("expected a non-empty FileID, got %+v", result)
	}
	if len(files.saved) != 1 {
		t.Fatalf("expected exactly one saved file, got %d", len(files.saved))
	}
	if files.saved[0].OwnerUserID != "user1" || files.saved[0].ChatID != "chat1" {
		t.Fatalf("expected the file saved under user1/chat1, got %+v", files.saved[0])
	}
	if files.saved[0].ContentType != "video/mp4" {
		t.Fatalf("expected content type video/mp4, got %q", files.saved[0].ContentType)
	}
	if string(files.savedData[0]) != "video-bytes" {
		t.Fatalf("expected the fetched bytes saved, got %q", files.savedData[0])
	}

	// A second poll of the same already-done job must not save again.
	result2, err := s.GenerateResult(context.Background(), "user1", jobID)
	if err != nil {
		t.Fatalf("GenerateResult (second poll): %v", err)
	}
	if result2.FileID != "" {
		t.Fatalf("expected an empty FileID on the second poll, got %q", result2.FileID)
	}
	if len(files.saved) != 1 {
		t.Fatalf("expected still exactly one saved file after a second poll, got %d", len(files.saved))
	}
}

func TestGPUModeService_GenerateResult_SavesUnattachedWhenChatIDEmpty(t *testing.T) {
	controller := &fakeGPUModeController{
		generateJobID:  "abc-123",
		generateResult: domain.GPUGenerateResult{Status: "done", ViewURL: "/gpu/api/view?filename=out.mp4"},
		viewContent:    "video/mp4",
		viewBody:       io.NopCloser(strings.NewReader("video-bytes")),
	}
	files := &fakeFileStore{}
	s := newTestGPUModeServiceWithFiles(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, controller, files)

	jobID, err := s.Generate(context.Background(), "user1", "", domain.VisionGenerateOptions{Prompt: "a cat"})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	result, err := s.GenerateResult(context.Background(), "user1", jobID)
	if err != nil {
		t.Fatalf("GenerateResult: %v", err)
	}
	if result.FileID == "" {
		t.Fatal("expected a FileID even with no chat id")
	}
	if len(files.saved) != 1 || files.saved[0].OwnerUserID != "user1" || files.saved[0].ChatID != "" {
		t.Fatalf("expected one unattached saved file owned by user1, got %+v", files.saved)
	}
}

func TestGPUModeService_GenerateResult_SkipsSaveWhenFilesNil(t *testing.T) {
	controller := &fakeGPUModeController{
		generateJobID:  "abc-123",
		generateResult: domain.GPUGenerateResult{Status: "done", ViewURL: "/gpu/api/view?filename=out.mp4"},
	}
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, controller)

	jobID, err := s.Generate(context.Background(), "user1", "chat1", domain.VisionGenerateOptions{Prompt: "a cat"})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	result, err := s.GenerateResult(context.Background(), "user1", jobID)
	if err != nil {
		t.Fatalf("GenerateResult: %v", err)
	}
	if result.FileID != "" {
		t.Fatalf("expected an empty FileID with no FileStore wired, got %q", result.FileID)
	}
}

func TestGPUModeService_GenerateResult_SaveFailureDoesNotFailRequest(t *testing.T) {
	controller := &fakeGPUModeController{
		generateJobID:  "abc-123",
		generateResult: domain.GPUGenerateResult{Status: "done", ViewURL: "/gpu/api/view?filename=out.mp4"},
		viewContent:    "video/mp4",
		viewBody:       io.NopCloser(strings.NewReader("video-bytes")),
	}
	files := &fakeFileStore{saveErr: errors.New("disk full")}
	s := newTestGPUModeServiceWithFiles(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, controller, files)

	jobID, err := s.Generate(context.Background(), "user1", "chat1", domain.VisionGenerateOptions{Prompt: "a cat"})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	result, err := s.GenerateResult(context.Background(), "user1", jobID)
	if err != nil {
		t.Fatalf("expected GenerateResult to still succeed despite the save failure, got %v", err)
	}
	if result.Status != "done" {
		t.Fatalf("expected status done, got %q", result.Status)
	}
	if result.FileID != "" {
		t.Fatalf("expected an empty FileID after a save failure, got %q", result.FileID)
	}
}

func TestGPUModeService_GenerateResult_SaveSkipsWhenViewAssetFails(t *testing.T) {
	controller := &fakeGPUModeController{
		generateJobID:  "abc-123",
		generateResult: domain.GPUGenerateResult{Status: "done", ViewURL: "/gpu/api/view?filename=out.mp4"},
		viewErr:        errors.New("unreachable"),
	}
	files := &fakeFileStore{}
	s := newTestGPUModeServiceWithFiles(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, controller, files)

	jobID, err := s.Generate(context.Background(), "user1", "chat1", domain.VisionGenerateOptions{Prompt: "a cat"})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	result, err := s.GenerateResult(context.Background(), "user1", jobID)
	if err != nil {
		t.Fatalf("expected GenerateResult to still succeed, got %v", err)
	}
	if result.FileID != "" {
		t.Fatalf("expected an empty FileID when fetching the asset fails, got %q", result.FileID)
	}
	if len(files.saved) != 0 {
		t.Fatalf("expected no saved file, got %d", len(files.saved))
	}
}

// erroringReadCloser mirrors httpgpumode's own test helper -- exercises
// "reading asset" without a real fault.
type erroringReadCloser struct{}

func (erroringReadCloser) Read(p []byte) (int, error) { return 0, errors.New("simulated read failure") }
func (erroringReadCloser) Close() error               { return nil }

func TestGPUModeService_GenerateResult_SaveSkipsWhenReadingAssetFails(t *testing.T) {
	controller := &fakeGPUModeController{
		generateJobID:  "abc-123",
		generateResult: domain.GPUGenerateResult{Status: "done", ViewURL: "/gpu/api/view?filename=out.mp4"},
		viewContent:    "video/mp4",
		viewBody:       erroringReadCloser{},
	}
	files := &fakeFileStore{}
	s := newTestGPUModeServiceWithFiles(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, controller, files)

	jobID, err := s.Generate(context.Background(), "user1", "chat1", domain.VisionGenerateOptions{Prompt: "a cat"})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	result, err := s.GenerateResult(context.Background(), "user1", jobID)
	if err != nil {
		t.Fatalf("expected GenerateResult to still succeed, got %v", err)
	}
	if result.FileID != "" {
		t.Fatalf("expected an empty FileID when reading the asset fails, got %q", result.FileID)
	}
}

func TestGPUModeService_GenerateResult_SaveFallsBackToVideoMP4WhenContentTypeEmpty(t *testing.T) {
	controller := &fakeGPUModeController{
		generateJobID:  "abc-123",
		generateResult: domain.GPUGenerateResult{Status: "done", ViewURL: "/gpu/api/view?filename=out.mp4"},
		viewContent:    "",
		viewBody:       io.NopCloser(strings.NewReader("video-bytes")),
	}
	files := &fakeFileStore{}
	s := newTestGPUModeServiceWithFiles(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, controller, files)

	jobID, err := s.Generate(context.Background(), "user1", "chat1", domain.VisionGenerateOptions{Prompt: "a cat"})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if _, err := s.GenerateResult(context.Background(), "user1", jobID); err != nil {
		t.Fatalf("GenerateResult: %v", err)
	}
	if len(files.saved) != 1 || files.saved[0].ContentType != "video/mp4" {
		t.Fatalf("expected a fallback content type of video/mp4, got %+v", files.saved)
	}
}

func TestGPUModeService_GenerateResult_UnknownJobIDSkipsSave(t *testing.T) {
	controller := &fakeGPUModeController{
		generateResult: domain.GPUGenerateResult{Status: "done", ViewURL: "/gpu/api/view?filename=out.mp4"},
	}
	files := &fakeFileStore{}
	s := newTestGPUModeServiceWithFiles(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, controller, files)

	// Never called Generate for this job id -- GenerateResult must not
	// panic or save anything.
	result, err := s.GenerateResult(context.Background(), "user1", "never-submitted")
	if err != nil {
		t.Fatalf("GenerateResult: %v", err)
	}
	if result.FileID != "" {
		t.Fatalf("expected an empty FileID for an unknown job id, got %q", result.FileID)
	}
	if len(files.saved) != 0 {
		t.Fatalf("expected no saved file, got %d", len(files.saved))
	}
}

func TestGPUModeService_GenerateResult_RejectsMismatchedOwner(t *testing.T) {
	controller := &fakeGPUModeController{
		generateResult: domain.GPUGenerateResult{Status: "done", ViewURL: "/gpu/api/view?filename=out.mp4"},
	}
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, controller)

	jobID, err := s.Generate(context.Background(), "user1", "chat1", domain.VisionGenerateOptions{Prompt: "a cat"})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if _, err := s.GenerateResult(context.Background(), "someone-else", jobID); !errors.Is(err, ErrGPUGenerateJobNotOwned) {
		t.Fatalf("expected ErrGPUGenerateJobNotOwned, got %v", err)
	}
}

func TestGPUModeService_GenerateResult_AllowsMatchingOwner(t *testing.T) {
	controller := &fakeGPUModeController{
		generateResult: domain.GPUGenerateResult{Status: "pending"},
	}
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, controller)

	jobID, err := s.Generate(context.Background(), "user1", "chat1", domain.VisionGenerateOptions{Prompt: "a cat"})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if _, err := s.GenerateResult(context.Background(), "user1", jobID); err != nil {
		t.Fatalf("expected the actual owner to be allowed through, got %v", err)
	}
}

// TestGPUModeService_GenerateResult_EvictsTerminalJobAfterTTL proves a
// job generateJobs stops accumulating once it's done and nobody's
// polling it anymore -- the regression this guards against is
// generateJobs growing without bound over a long-running process's
// lifetime, since nothing used to ever delete an entry.
func TestGPUModeService_GenerateResult_EvictsTerminalJobAfterTTL(t *testing.T) {
	controller := &fakeGPUModeController{
		generateJobID:  "job-1",
		generateResult: domain.GPUGenerateResult{Status: "done", ViewURL: "/gpu/api/view?filename=out.mp4"},
	}
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, controller)
	current := time.Now()
	s.now = func() time.Time { return current }

	jobID, err := s.Generate(context.Background(), "user1", "chat1", domain.VisionGenerateOptions{Prompt: "a cat"})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if _, err := s.GenerateResult(context.Background(), "user1", jobID); err != nil {
		t.Fatalf("GenerateResult: %v", err)
	}
	s.mu.Lock()
	rec, ok := s.generateJobs[jobID]
	s.mu.Unlock()
	if !ok || !rec.terminal {
		t.Fatalf("expected the done job to be marked terminal, got %+v ok=%v", rec, ok)
	}

	// Just short of the terminal TTL, the record must still be there --
	// a client re-checking a finished job's status shortly after must
	// still get a working ownership check.
	current = current.Add(gpuModeGenerateJobTerminalTTL - time.Second)
	controller.generateJobID = "job-2"
	if _, err := s.Generate(context.Background(), "user2", "chat2", domain.VisionGenerateOptions{Prompt: "a dog"}); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	s.mu.Lock()
	_, stillThere := s.generateJobs[jobID]
	s.mu.Unlock()
	if !stillThere {
		t.Fatal("expected the finished job to survive just short of its TTL")
	}

	// Past the terminal TTL since it was last polled, the next sweep
	// (triggered here by a second, unrelated Generate call) must drop it.
	current = current.Add(2 * time.Second)
	controller.generateJobID = "job-3"
	if _, err := s.Generate(context.Background(), "user3", "chat3", domain.VisionGenerateOptions{Prompt: "a bird"}); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	s.mu.Lock()
	_, stillThere = s.generateJobs[jobID]
	count := len(s.generateJobs)
	s.mu.Unlock()
	if stillThere {
		t.Fatal("expected the finished, long-idle job to have been evicted")
	}
	if count != 2 {
		t.Fatalf("expected generateJobs to hold only the two still-live jobs, got %d", count)
	}
}

// TestGPUModeService_GenerateResult_MarksFailedJobTerminal proves a
// "failed" job (not just a "done" one) is also marked terminal, so it's
// bounded by the shorter terminal TTL rather than leaking as if it were
// still pending.
func TestGPUModeService_GenerateResult_MarksFailedJobTerminal(t *testing.T) {
	controller := &fakeGPUModeController{
		generateJobID:  "job-1",
		generateResult: domain.GPUGenerateResult{Status: "failed", Error: "comfyui blew up"},
	}
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, controller)

	jobID, err := s.Generate(context.Background(), "user1", "chat1", domain.VisionGenerateOptions{Prompt: "a cat"})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if _, err := s.GenerateResult(context.Background(), "user1", jobID); err != nil {
		t.Fatalf("GenerateResult: %v", err)
	}
	s.mu.Lock()
	rec, ok := s.generateJobs[jobID]
	s.mu.Unlock()
	if !ok || !rec.terminal {
		t.Fatalf("expected the failed job to be marked terminal, got %+v ok=%v", rec, ok)
	}
}

// TestGPUModeService_Generate_EvictsAbandonedPendingJobAfterTTL proves a
// job nobody ever polls even once (so it never reaches "terminal") is
// still bounded, just via the much longer abandoned-job TTL -- otherwise
// a client that submits a job and never checks on it would leak an entry
// forever.
func TestGPUModeService_Generate_EvictsAbandonedPendingJobAfterTTL(t *testing.T) {
	controller := &fakeGPUModeController{generateJobID: "job-1"}
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, controller)
	current := time.Now()
	s.now = func() time.Time { return current }

	jobID, err := s.Generate(context.Background(), "user1", "chat1", domain.VisionGenerateOptions{Prompt: "a cat"})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}

	// Still well short of being "abandoned", even though it's already
	// past the much shorter terminal TTL -- it never reached terminal.
	current = current.Add(gpuModeGenerateJobTerminalTTL + time.Hour)
	controller.generateJobID = "job-2"
	if _, err := s.Generate(context.Background(), "user2", "chat2", domain.VisionGenerateOptions{Prompt: "a dog"}); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	s.mu.Lock()
	_, stillThere := s.generateJobs[jobID]
	s.mu.Unlock()
	if !stillThere {
		t.Fatal("expected a never-polled, still-pending job to survive the shorter terminal TTL")
	}

	// Past the abandoned-job TTL, it finally gets swept.
	current = current.Add(gpuModeGenerateJobAbandonedTTL)
	controller.generateJobID = "job-3"
	if _, err := s.Generate(context.Background(), "user3", "chat3", domain.VisionGenerateOptions{Prompt: "a bird"}); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	s.mu.Lock()
	_, stillThere = s.generateJobs[jobID]
	s.mu.Unlock()
	if stillThere {
		t.Fatal("expected the never-polled, long-abandoned job to have been evicted")
	}
}

func TestGPUModeService_ViewAsset_NotEnabled(t *testing.T) {
	s := newTestGPUModeService(&fakeGPUModeStore{notConfig: true}, &fakeGPUModeController{})
	if _, _, err := s.ViewAsset(context.Background(), "/gpu/api/view?filename=out.mp4"); !errors.Is(err, ErrGPUModeNotEnabled) {
		t.Fatalf("expected ErrGPUModeNotEnabled, got %v", err)
	}
}

func TestGPUModeService_ViewAsset_StoreErrorPropagates(t *testing.T) {
	wantErr := errors.New("db down")
	s := newTestGPUModeService(&fakeGPUModeStore{err: wantErr}, &fakeGPUModeController{})
	if _, _, err := s.ViewAsset(context.Background(), "/gpu/api/view?filename=out.mp4"); !errors.Is(err, wantErr) {
		t.Fatalf("expected store error to propagate, got %v", err)
	}
}

func TestGPUModeService_ViewAsset_Success(t *testing.T) {
	body := io.NopCloser(strings.NewReader("video-bytes"))
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}},
		&fakeGPUModeController{viewContent: "video/mp4", viewBody: body})
	ct, gotBody, err := s.ViewAsset(context.Background(), "/gpu/api/view?filename=out.mp4")
	if err != nil {
		t.Fatalf("ViewAsset: %v", err)
	}
	defer gotBody.Close()
	if ct != "video/mp4" {
		t.Fatalf("expected video/mp4, got %q", ct)
	}
}

func TestGPUModeService_ViewAsset_ControllerErrorPropagates(t *testing.T) {
	wantErr := errors.New("gpu-control unreachable")
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, &fakeGPUModeController{viewErr: wantErr})
	if _, _, err := s.ViewAsset(context.Background(), "/gpu/api/view?filename=out.mp4"); !errors.Is(err, wantErr) {
		t.Fatalf("expected controller error to propagate, got %v", err)
	}
}

// --- EnsureChatModel ---

func chatSt(model string, mode domain.GPUMode, inProgress bool, detail string) domain.GPUModeStatus {
	return domain.GPUModeStatus{Mode: mode, InProgress: inProgress, ChatModel: model, Detail: detail}
}

func newEnsureService(c *fakeGPUModeController) *GPUModeService {
	s := newTestGPUModeService(&fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true}}, c)
	return s
}

func TestEnsureChatModel_NoopCases(t *testing.T) {
	var nilSvc *GPUModeService
	if err := nilSvc.EnsureChatModel(context.Background(), "m"); err != nil {
		t.Errorf("nil service: %v", err)
	}
	c := &fakeGPUModeController{}
	if err := newEnsureService(c).EnsureChatModel(context.Background(), ""); err != nil || c.chatCalls != 0 {
		t.Errorf("empty model must be a no-op, err=%v calls=%d", err, c.chatCalls)
	}
	// Not enabled / not configured.
	off := newTestGPUModeService(&fakeGPUModeStore{notConfig: true}, c)
	if err := off.EnsureChatModel(context.Background(), "m"); err != nil || c.chatCalls != 0 {
		t.Errorf("not configured must be a no-op, err=%v", err)
	}
	disabled := newTestGPUModeService(&fakeGPUModeStore{}, c)
	if err := disabled.EnsureChatModel(context.Background(), "m"); err != nil || c.chatCalls != 0 {
		t.Errorf("disabled must be a no-op, err=%v", err)
	}
}

func TestEnsureChatModel_StoreError(t *testing.T) {
	s := newTestGPUModeService(&fakeGPUModeStore{err: errors.New("db down")}, &fakeGPUModeController{})
	if err := s.EnsureChatModel(context.Background(), "m"); !errors.Is(err, ports.ErrChatModelSwitchFailed) {
		t.Errorf("expected ErrChatModelSwitchFailed, got %v", err)
	}
}

func TestEnsureChatModel_AlreadyActive(t *testing.T) {
	c := &fakeGPUModeController{status: chatSt("m", domain.GPUModeChat, false, "")}
	s := newEnsureService(c)
	if err := s.EnsureChatModel(context.Background(), "m"); err != nil {
		t.Fatal(err)
	}
	if c.setChatCalls != 0 {
		t.Error("must not switch")
	}
	if s.CachedChatModel() != "m" {
		t.Errorf("cache not updated: %q", s.CachedChatModel())
	}
}

func TestEnsureChatModel_UnsupportedGPUControl(t *testing.T) {
	c := &fakeGPUModeController{status: chatSt("", domain.GPUModeChat, false, "")}
	if err := newEnsureService(c).EnsureChatModel(context.Background(), "m"); err != nil || c.setChatCalls != 0 {
		t.Errorf("empty chat_model must be a no-op, err=%v", err)
	}
}

func TestEnsureChatModel_ReadError(t *testing.T) {
	c := &fakeGPUModeController{chatErr: errors.New("unreachable")}
	if err := newEnsureService(c).EnsureChatModel(context.Background(), "m"); !errors.Is(err, ports.ErrChatModelSwitchFailed) {
		t.Errorf("expected ErrChatModelSwitchFailed, got %v", err)
	}
}

func TestEnsureChatModel_BusyStates(t *testing.T) {
	for name, st := range map[string]domain.GPUModeStatus{
		"in progress": chatSt("old", domain.GPUModeChat, true, ""),
		"vision":      chatSt("old", domain.GPUModeVision, false, ""),
	} {
		t.Run(name, func(t *testing.T) {
			c := &fakeGPUModeController{status: st}
			if err := newEnsureService(c).EnsureChatModel(context.Background(), "m"); !errors.Is(err, ports.ErrChatModelSwitching) {
				t.Errorf("expected ErrChatModelSwitching, got %v", err)
			}
			if c.setChatCalls != 0 {
				t.Error("must not start a switch")
			}
		})
	}
}

func TestEnsureChatModel_UnknownModeRecovers(t *testing.T) {
	c := &fakeGPUModeController{
		status: chatSt("m", domain.GPUModeUnknown, false, "rollback failed"),
	}
	s := newEnsureService(c)
	// SetChatModel starts the reload; the turn is not blocked on it.
	if err := s.EnsureChatModel(context.Background(), "m"); !errors.Is(err, ports.ErrChatModelSwitching) {
		t.Fatalf("expected ErrChatModelSwitching, got %v", err)
	}
	if st, _ := s.CachedMode(); !st.InProgress {
		t.Error("cache must mark the reload in progress")
	}
	if c.setChatCalls != 1 || c.lastChatID != "m" {
		t.Errorf("SetChatModel calls=%d id=%q", c.setChatCalls, c.lastChatID)
	}
}

func TestEnsureChatModel_UnknownModelOnGPUHostIsNoop(t *testing.T) {
	c := &fakeGPUModeController{
		status:     chatSt("old", domain.GPUModeChat, false, ""),
		setChatErr: fmt.Errorf("wrapped: %w", ports.ErrUnknownChatModel),
	}
	if err := newEnsureService(c).EnsureChatModel(context.Background(), "external"); err != nil {
		t.Errorf("unknown id must be a no-op, got %v", err)
	}
	if c.setChatCalls != 1 {
		t.Errorf("SetChatModel calls=%d", c.setChatCalls)
	}
}

func TestEnsureChatModel_MismatchStartsExactlyOneReloadAndReturnsSwitching(t *testing.T) {
	c := &fakeGPUModeController{status: chatSt("old", domain.GPUModeChat, false, "")}
	s := newEnsureService(c)
	err := s.EnsureChatModel(context.Background(), "m")
	if !errors.Is(err, ports.ErrChatModelSwitching) {
		t.Fatalf("expected ErrChatModelSwitching, got %v", err)
	}
	if c.setChatCalls != 1 || c.lastChatID != "m" {
		t.Errorf("SetChatModel calls=%d id=%q", c.setChatCalls, c.lastChatID)
	}
	if c.chatCalls != 1 {
		t.Errorf("must not poll for completion, ChatModel calls=%d", c.chatCalls)
	}
}

func TestEnsureChatModel_CancelledCallerStillStartsReload(t *testing.T) {
	c := &fakeGPUModeController{status: chatSt("old", domain.GPUModeChat, false, "")}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := newEnsureService(c).EnsureChatModel(ctx, "m"); !errors.Is(err, ports.ErrChatModelSwitching) {
		t.Errorf("expected ErrChatModelSwitching, got %v", err)
	}
	if c.setChatCalls != 1 {
		t.Errorf("SetChatModel calls=%d", c.setChatCalls)
	}
}

// syncGPUController is a race-safe controller: it counts calls atomically
// and always reports the same chat status.
type syncGPUController struct {
	*fakeGPUModeController
	reads, sets atomic.Int64
	st          domain.GPUModeStatus
}

func (c *syncGPUController) ChatModel(context.Context, domain.GPUModeSettings) (domain.GPUModeStatus, error) {
	c.reads.Add(1)
	return c.st, nil
}

func (c *syncGPUController) SetChatModel(context.Context, domain.GPUModeSettings, string) (domain.GPUModeStatus, error) {
	c.sets.Add(1)
	return c.st, nil
}

func TestEnsureChatModel_ConcurrentNoopsNeverSwitching(t *testing.T) {
	c := &syncGPUController{fakeGPUModeController: &fakeGPUModeController{}, st: chatSt("m", domain.GPUModeChat, false, "")}
	s := newEnsureService(c.fakeGPUModeController)
	s.controller = c
	const n = 64
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- s.EnsureChatModel(context.Background(), "m")
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("a concurrent no-op check must pass, got %v", err)
		}
	}
	if c.sets.Load() != 0 || c.reads.Load() != n {
		t.Errorf("reads=%d sets=%d", c.reads.Load(), c.sets.Load())
	}
}

func TestEnsureChatModel_ConcurrentWhileSwitchRunningGetsSwitching(t *testing.T) {
	c := &syncGPUController{fakeGPUModeController: &fakeGPUModeController{}, st: chatSt("m", domain.GPUModeChat, true, "reloading")}
	s := newEnsureService(c.fakeGPUModeController)
	s.controller = c
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.EnsureChatModel(context.Background(), "m"); !errors.Is(err, ports.ErrChatModelSwitching) {
				t.Errorf("expected ErrChatModelSwitching, got %v", err)
			}
		}()
	}
	wg.Wait()
	if c.sets.Load() != 0 {
		t.Errorf("a running switch must not trigger another, sets=%d", c.sets.Load())
	}
}

func TestEnsureChatModel_SetConflict(t *testing.T) {
	c := &fakeGPUModeController{
		status:     chatSt("old", domain.GPUModeChat, false, ""),
		setChatErr: ports.ErrGPUModeSwitchConflict,
	}
	if err := newEnsureService(c).EnsureChatModel(context.Background(), "m"); !errors.Is(err, ports.ErrChatModelSwitching) {
		t.Errorf("expected ErrChatModelSwitching, got %v", err)
	}
}

func TestEnsureChatModel_SetError(t *testing.T) {
	c := &fakeGPUModeController{
		status:     chatSt("old", domain.GPUModeChat, false, ""),
		setChatErr: errors.New("400 unknown model"),
	}
	err := newEnsureService(c).EnsureChatModel(context.Background(), "m")
	if !errors.Is(err, ports.ErrChatModelSwitchFailed) || !strings.Contains(err.Error(), "unknown model") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestCachedChatModel_DisabledIsEmpty(t *testing.T) {
	s := newEnsureService(&fakeGPUModeController{})
	if s.CachedChatModel() != "" {
		t.Error("expected empty before any refresh")
	}
}

func TestRefreshCache_CachesChatModel(t *testing.T) {
	s := newEnsureService(&fakeGPUModeController{status: chatSt("m", domain.GPUModeChat, false, "")})
	s.RefreshCache(context.Background())
	if s.CachedChatModel() != "m" {
		t.Errorf("got %q", s.CachedChatModel())
	}
}

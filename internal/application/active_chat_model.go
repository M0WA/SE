package application

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"sync"
	"time"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// Sentinels ActiveChatModelService.Switch returns; restapi maps them to
// 400, 409 and 502. ports.ErrNoDefaultChatModel passes through unchanged
// (503).
var (
	// ErrActiveModelUnknown: the id is not an enabled chat_models row.
	ErrActiveModelUnknown = errors.New("unknown or disabled chat model")
	// ErrActiveModelBusy: a switch is already running (here, in another
	// process, or on the GPU host).
	ErrActiveModelBusy = errors.New("a chat model switch is already in progress")
	// ErrActiveModelSwitchFailed: gpu-control was unreachable or rejected
	// the request. The cause is wrapped; the active model is unchanged.
	ErrActiveModelSwitchFailed = errors.New("switching the chat model failed")
)

const (
	activeModelPollInterval = 2 * time.Second
	// activeModelMaxWait bounds the background wait for a reload. It must
	// stay below domain.ActiveChatModelSwitchStale.
	activeModelMaxWait = 25 * time.Minute
	// activeModelCallTimeout bounds the synchronous part of Switch (the
	// GPU host status read plus the reload request), detached from the
	// admin request so a disconnect can't leave a half-started switch.
	activeModelCallTimeout = 30 * time.Second
	// activeModelReadTimeout bounds each live GPU host status read.
	activeModelReadTimeout = 10 * time.Second

	activeModelPersistRetries = 3
	activeModelPersistDelay   = time.Second
)

// activeSwitchJob is the in-memory record of the one switch this process is
// running -- the DB marker (domain.ActiveChatModel.SwitchingSince) is what
// other processes see.
type activeSwitchJob struct {
	targetID   string
	target     string
	since      time.Time
	detail     string
	lastStatus domain.GPUModeStatus
}

// ActiveChatModelService is the admin-only use case behind
// /admin/api/chat-active-model: it owns which chat model the whole instance
// uses, and the GPU host reload that makes the choice real.
//
// The persisted id changes ONLY after gpu-control confirms the reload. A
// "switching" marker is written first so cmd/search (which reads the same row
// per turn) answers 503 at once and never self-heals against an admin-owned
// switch -- without it a turn arriving after gpu-control finished but before
// the new id was persisted would reload the backend back to the old model.
//
// Single-instance: the in-memory job guards one process; across processes
// the marker and gpu-control's own 409 prevent a double reload.
type ActiveChatModelService struct {
	active ports.ActiveChatModelStore
	// models is the sole chat-model config source now that ChatEndpoint has
	// been promoted into ChatModel (see domain.ChatModel's own doc
	// comment) -- every row, including the one flagged IsDefault, is
	// listed from here; there is no more separate single-row
	// ports.ChatEndpointStore to read alongside it.
	models     ports.ChatModelStore
	gpu        ports.GPUModeStore
	controller ports.GPUModeController

	now            func() time.Time
	pollInterval   time.Duration
	maxWait        time.Duration
	persistRetries int
	persistDelay   time.Duration

	mu  sync.Mutex
	job *activeSwitchJob
	// wg tracks the background await goroutine (tests wait on it).
	wg sync.WaitGroup
}

// NewActiveChatModelService wires the real dependencies. gpu must return the
// decrypted GPU-mode settings (the same wrapper cmd/search uses).
func NewActiveChatModelService(active ports.ActiveChatModelStore, models ports.ChatModelStore, gpu ports.GPUModeStore, controller ports.GPUModeController) *ActiveChatModelService {
	return &ActiveChatModelService{
		active: active, models: models, gpu: gpu, controller: controller,
		now: time.Now, pollInterval: activeModelPollInterval, maxWait: activeModelMaxWait,
		persistRetries: activeModelPersistRetries, persistDelay: activeModelPersistDelay,
	}
}

// Current returns the persisted active-model row (zero value if none).
func (s *ActiveChatModelService) Current(ctx context.Context) (domain.ActiveChatModel, error) {
	return s.active.GetActiveChatModel(ctx)
}

// gpuConfig returns the GPU-mode settings when the feature is configured and
// enabled; (zero, false, nil) when it is off.
func (s *ActiveChatModelService) gpuConfig(ctx context.Context) (domain.GPUModeSettings, bool, error) {
	cfg, err := s.gpu.GetGPUModeSettings(ctx)
	if errors.Is(err, ports.ErrGPUModeSettingsNotConfigured) {
		return domain.GPUModeSettings{}, false, nil
	}
	if err != nil {
		return domain.GPUModeSettings{}, false, fmt.Errorf("reading gpu mode settings: %w", err)
	}
	return cfg, cfg.Enabled, nil
}

// Switch makes modelID ("" = the row flagged IsDefault) the instance-wide
// active chat model. started=false means it completed synchronously (a
// no-op, GPU mode off, nothing to reload on the GPU host, or Vision mode
// where the selection is only recorded); started=true means a reload is
// running in the background and the returned status has InProgress set.
func (s *ActiveChatModelService) Switch(ctx context.Context, modelID string) (domain.ActiveChatModelStatus, bool, error) {
	models, err := s.models.ListChatModels(ctx)
	if err != nil {
		return domain.ActiveChatModelStatus{}, false, fmt.Errorf("listing chat models: %w", err)
	}
	// domain.ResolveActiveChatModel panics if models has no IsDefault row
	// (see its own doc comment) -- a genuinely unconfigured instance (or
	// this package's own merged test fake simulating one) must be caught
	// here first.
	if _, ok := domain.DefaultChatModel(models); !ok {
		return domain.ActiveChatModelStatus{}, false, ports.ErrNoDefaultChatModel
	}
	upstream, ok := domain.ResolveActiveChatModel(modelID, models)
	if !ok {
		return domain.ActiveChatModelStatus{}, false, ErrActiveModelUnknown
	}

	rec, cfg, gpuOn, err := s.beginSwitch(ctx, modelID, upstream)
	if err != nil {
		if errors.Is(err, errSwitchNoop) {
			st, serr := s.Status(ctx)
			return st, false, serr
		}
		return domain.ActiveChatModelStatus{}, false, err
	}
	if !gpuOn {
		// beginSwitch already persisted the new id.
		st, serr := s.Status(ctx)
		return st, false, serr
	}

	// From here the marker is written and the job registered: every path
	// that does not hand off to the await goroutine must end the job.
	started, err := s.requestReload(ctx, rec, cfg, modelID, upstream)
	if !started {
		s.endJob()
	}
	if err != nil {
		return domain.ActiveChatModelStatus{}, false, err
	}
	st, serr := s.Status(ctx)
	if started && !st.InProgress {
		// The goroutine already finished against a fast GPU host; the
		// request still reports what it started.
		st.InProgress = true
		st.TargetModelID, st.TargetModel, st.Since = modelID, upstream, s.now()
	}
	return st, started, serr
}

// errSwitchNoop is beginSwitch's internal "already active" signal.
var errSwitchNoop = errors.New("already the active chat model")

// beginSwitch is Switch's locked first half: rejects a concurrent switch or
// a no-op, completes immediately when GPU mode is off, and otherwise writes
// the DB marker and registers the job (gpuOn=true).
func (s *ActiveChatModelService) beginSwitch(ctx context.Context, modelID, upstream string) (rec domain.ActiveChatModel, cfg domain.GPUModeSettings, gpuOn bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job != nil {
		return rec, cfg, false, ErrActiveModelBusy
	}
	rec, err = s.active.GetActiveChatModel(ctx)
	if err != nil {
		return rec, cfg, false, fmt.Errorf("reading active chat model: %w", err)
	}
	now := s.now()
	if rec.Switching(now) {
		// Another process, or a leftover marker younger than the stale bound.
		return rec, cfg, false, ErrActiveModelBusy
	}
	if rec.ModelID == modelID {
		return rec, cfg, false, errSwitchNoop
	}
	cfg, gpuOn, err = s.gpuConfig(ctx)
	if err != nil {
		return rec, cfg, false, err
	}
	if !gpuOn {
		return rec, cfg, false, s.complete(ctx, modelID)
	}
	marker := rec
	marker.TargetID, marker.SwitchingSince = modelID, now
	marker.LastError, marker.LastErrorAt, marker.UpdatedAt = "", time.Time{}, now
	if err := s.active.SetActiveChatModel(ctx, marker); err != nil {
		return rec, cfg, false, fmt.Errorf("recording switch marker: %w", err)
	}
	s.job = &activeSwitchJob{targetID: modelID, target: upstream, since: now}
	return rec, cfg, true, nil
}

// requestReload is Switch's second half, run with the marker written: asks
// gpu-control to reload (detached from the admin request) and either
// finishes synchronously (started=false) or hands off to await
// (started=true). A non-nil error always comes with started=false.
func (s *ActiveChatModelService) requestReload(ctx context.Context, rec domain.ActiveChatModel, cfg domain.GPUModeSettings, modelID, upstream string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), activeModelCallTimeout)
	defer cancel()

	st, err := s.controller.ChatModel(ctx, cfg)
	if err != nil {
		return false, s.failSwitch(ctx, rec, fmt.Errorf("reading chat model from gpu-control: %w", err))
	}
	switch {
	case st.ChatModel == "":
		// gpu-control has no chat-model registry: nothing to reload.
		return false, s.complete(ctx, modelID)
	case st.InProgress:
		return false, s.abortSwitch(ctx, rec, ErrActiveModelBusy)
	case st.ChatModel == upstream && st.Mode == domain.GPUModeChat:
		return false, s.complete(ctx, modelID)
	}

	st, err = s.controller.SetChatModel(ctx, cfg, upstream)
	switch {
	case errors.Is(err, ports.ErrGPUModeSwitchConflict):
		return false, s.abortSwitch(ctx, rec, ErrActiveModelBusy)
	case errors.Is(err, ports.ErrUnknownChatModel):
		// Not a GPU-host model (an external endpoint model): nothing to reload.
		return false, s.complete(ctx, modelID)
	case err != nil:
		return false, s.failSwitch(ctx, rec, err)
	case !st.InProgress:
		// 200: the selection was recorded (Vision mode) or nothing to do.
		return false, s.complete(ctx, modelID)
	}

	s.mu.Lock()
	s.job.lastStatus, s.job.detail = st, st.Detail
	s.mu.Unlock()
	s.wg.Add(1)
	go s.await(rec, cfg, modelID, upstream)
	return true, nil
}

// await polls gpu-control until the reload requested by requestReload is no
// longer in progress, then persists the outcome. It runs on its own context
// (never the admin request's) bounded by maxWait.
func (s *ActiveChatModelService) await(rec domain.ActiveChatModel, cfg domain.GPUModeSettings, modelID, upstream string) {
	defer s.wg.Done()
	defer s.endJob()
	ctx, cancel := context.WithTimeout(context.Background(), s.maxWait)
	defer cancel()
	ticker := time.NewTicker(s.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			s.persistOutcome(s.failSwitch(context.Background(), rec, errors.New("timed out waiting for gpu-control")))
			return
		case <-ticker.C:
		}
		rctx, rcancel := context.WithTimeout(ctx, activeModelReadTimeout)
		st, err := s.controller.ChatModel(rctx, cfg)
		rcancel()
		if err != nil {
			log.Printf("active chat model: polling gpu-control: %v", err)
			continue
		}
		s.mu.Lock()
		s.job.lastStatus, s.job.detail = st, st.Detail
		s.mu.Unlock()
		if st.InProgress {
			continue
		}
		if st.ChatModel == upstream && st.Mode == domain.GPUModeChat {
			s.persistOutcome(s.complete(context.Background(), modelID))
		} else {
			s.persistOutcome(s.failSwitch(context.Background(), rec, errors.New(switchFailureDetail(st.Detail))))
		}
		return
	}
}

// persistOutcome logs a background outcome's error (there is no caller to
// return it to). A failed persist leaves the marker in place on purpose.
func (s *ActiveChatModelService) persistOutcome(err error) {
	if err != nil && !errors.Is(err, ErrActiveModelSwitchFailed) {
		log.Printf("active chat model: persisting switch outcome: %v", err)
	}
}

func switchFailureDetail(detail string) string {
	if detail == "" {
		return "switch failed"
	}
	return detail
}

func (s *ActiveChatModelService) endJob() {
	s.mu.Lock()
	s.job = nil
	s.mu.Unlock()
}

// persist upserts rec, retrying a few times: after gpu-control has switched,
// losing the write would strand the marker.
func (s *ActiveChatModelService) persist(ctx context.Context, rec domain.ActiveChatModel) error {
	var err error
	for attempt := 0; attempt < s.persistRetries; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return fmt.Errorf("persisting active chat model: %w", errors.Join(err, ctx.Err()))
			case <-time.After(s.persistDelay):
			}
		}
		if err = s.active.SetActiveChatModel(ctx, rec); err == nil {
			return nil
		}
		log.Printf("active chat model: persist attempt %d/%d: %v", attempt+1, s.persistRetries, err)
	}
	return fmt.Errorf("persisting active chat model: %w", err)
}

// complete persists id as the active model, clearing the marker and any
// previous error in the same upsert.
func (s *ActiveChatModelService) complete(ctx context.Context, id string) error {
	return s.persist(ctx, domain.ActiveChatModel{ModelID: id, UpdatedAt: s.now()})
}

// abortSwitch clears the marker without recording an error (the switch never
// started) and returns cause. The old id and previous last_error are kept.
func (s *ActiveChatModelService) abortSwitch(ctx context.Context, rec domain.ActiveChatModel, cause error) error {
	rec.TargetID, rec.SwitchingSince, rec.UpdatedAt = "", time.Time{}, s.now()
	if err := s.persist(ctx, rec); err != nil {
		return err
	}
	return cause
}

// failSwitch clears the marker, keeps the old id and records cause as the
// last error; it returns ErrActiveModelSwitchFailed wrapping cause.
func (s *ActiveChatModelService) failSwitch(ctx context.Context, rec domain.ActiveChatModel, cause error) error {
	now := s.now()
	msg := redactURLs(cause.Error())
	rec.TargetID, rec.SwitchingSince, rec.UpdatedAt = "", time.Time{}, now
	rec.LastError, rec.LastErrorAt = msg, now
	if err := s.persist(ctx, rec); err != nil {
		return err
	}
	return fmt.Errorf("%w: %s", ErrActiveModelSwitchFailed, msg)
}

var urlPattern = regexp.MustCompile(`https?://[^\s"']+`)

// redactURLs hides the gpu-control address: a transport error from the HTTP
// client embeds the full request URL, and the cause is stored and shown on
// the admin status endpoint.
func redactURLs(msg string) string {
	return urlPattern.ReplaceAllString(msg, "<gpu-control>")
}

// Status is the admin view: persisted id, running or failed switch, and what
// the GPU host actually serves. A fresh marker with no local job (this
// process restarted mid-switch, or the final persist failed) is reconciled
// against a live gpu-control read.
func (s *ActiveChatModelService) Status(ctx context.Context) (domain.ActiveChatModelStatus, error) {
	models, err := s.models.ListChatModels(ctx)
	if err != nil && !errors.Is(err, ports.ErrNoDefaultChatModel) {
		return domain.ActiveChatModelStatus{}, fmt.Errorf("listing chat models: %w", err)
	}
	if errors.Is(err, ports.ErrNoDefaultChatModel) {
		// Tolerated, same as the old endpointModel()'s ErrChatEndpointNotConfigured:
		// a genuinely normal state for a fresh, not-yet-configured instance.
		models = nil
	}
	// rec is read BEFORE the job snapshot: the opposite order could pair a
	// "no job" snapshot with a marker a new Switch just wrote and misread it
	// as an orphan.
	rec, err := s.active.GetActiveChatModel(ctx)
	if err != nil {
		return domain.ActiveChatModelStatus{}, fmt.Errorf("reading active chat model: %w", err)
	}
	def, haveDefault := domain.DefaultChatModel(models)
	if !haveDefault {
		// domain.ResolveActiveChatModel panics without an IsDefault row (see
		// its own doc comment) -- nothing below may call it.
		return domain.ActiveChatModelStatus{ActiveModelID: rec.ModelID, LastError: rec.LastError, LastErrorAt: rec.LastErrorAt}, nil
	}
	defaultModel := def.Model
	cfg, gpuOn, gerr := s.gpuConfig(ctx)
	if gerr != nil {
		return domain.ActiveChatModelStatus{}, gerr
	}
	job := s.snapshotJob()

	detail := ""
	serving := ""
	if job == nil && gpuOn {
		var st domain.GPUModeStatus
		var live bool
		rec, st, live = s.readLive(ctx, cfg, rec, models)
		if live {
			serving, detail = st.ChatModel, st.Detail
		}
	} else if job != nil {
		serving, detail = job.lastStatus.ChatModel, job.detail
	} else if rec.Switching(s.now()) {
		// GPU mode was turned off mid-switch: nothing left to wait for.
		rec = s.reconcile(ctx, rec, domain.GPUModeStatus{Detail: "gpu mode is not enabled"}, models)
	}

	active, _ := domain.ResolveActiveChatModel(rec.ModelID, models)
	out := domain.ActiveChatModelStatus{
		ActiveModelID: rec.ModelID, ActiveModel: active, DefaultModel: defaultModel,
		ServingModel: serving, LastError: rec.LastError, LastErrorAt: rec.LastErrorAt,
	}
	switch {
	case job != nil:
		out.InProgress, out.TargetModelID, out.TargetModel, out.Since, out.Detail = true, job.targetID, job.target, job.since, detail
	case rec.Switching(s.now()):
		target, _ := domain.ResolveActiveChatModel(rec.TargetID, models)
		out.InProgress, out.TargetModelID, out.TargetModel, out.Since, out.Detail = true, rec.TargetID, target, rec.SwitchingSince, detail
	}
	return out, nil
}

func (s *ActiveChatModelService) snapshotJob() *activeSwitchJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job == nil {
		return nil
	}
	cp := *s.job
	return &cp
}

// readLive reads gpu-control (bounded) for Status when no local job runs, and
// reconciles an orphaned fresh marker with what it reports. live=false means
// the read failed. The returned rec reflects any reconcile write.
func (s *ActiveChatModelService) readLive(ctx context.Context, cfg domain.GPUModeSettings, rec domain.ActiveChatModel, models []domain.ChatModel) (domain.ActiveChatModel, domain.GPUModeStatus, bool) {
	rctx, cancel := context.WithTimeout(ctx, activeModelReadTimeout)
	defer cancel()
	st, err := s.controller.ChatModel(rctx, cfg)
	if err != nil {
		log.Printf("active chat model: reading gpu-control status: %v", err)
		return rec, domain.GPUModeStatus{}, false
	}
	if !rec.Switching(s.now()) || st.InProgress {
		return rec, st, true
	}
	return s.reconcile(ctx, rec, st, models), st, true
}

// reconcile settles an orphaned fresh marker once gpu-control is idle: the
// target is serving in chat mode -> complete, otherwise fail with gpu-
// control's detail. It re-checks under the lock that no local job started
// meanwhile, so it can never clear a live switch's marker. models must
// contain an IsDefault row (callers already guarantee this -- see Status's
// own haveDefault guard).
func (s *ActiveChatModelService) reconcile(ctx context.Context, rec domain.ActiveChatModel, st domain.GPUModeStatus, models []domain.ChatModel) domain.ActiveChatModel {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job != nil {
		return rec
	}
	target, ok := domain.ResolveActiveChatModel(rec.TargetID, models)
	if ok && st.ChatModel == target && st.Mode == domain.GPUModeChat {
		if err := s.complete(ctx, rec.TargetID); err != nil {
			log.Printf("active chat model: reconciling: %v", err)
			return rec
		}
		return domain.ActiveChatModel{ModelID: rec.TargetID, UpdatedAt: s.now()}
	}
	cause := switchFailureDetail(st.Detail)
	if !ok {
		cause = "the target chat model is no longer available"
	}
	if err := s.failSwitch(ctx, rec, errors.New(cause)); err != nil && !errors.Is(err, ErrActiveModelSwitchFailed) {
		log.Printf("active chat model: reconciling: %v", err)
		return rec
	}
	now := s.now()
	rec.TargetID, rec.SwitchingSince, rec.UpdatedAt = "", time.Time{}, now
	rec.LastError, rec.LastErrorAt = redactURLs(cause), now
	return rec
}

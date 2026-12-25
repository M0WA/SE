package application

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// scriptedGPU is a race-safe ports.GPUModeController whose ChatModel answers
// come from a swappable function (call is 1-based).
type scriptedGPU struct {
	*fakeGPUModeController
	mu        sync.Mutex
	read      func(call int) (domain.GPUModeStatus, error)
	readCalls int
	setSt     domain.GPUModeStatus
	setErr    error
	sets      []string
}

func (c *scriptedGPU) ChatModel(context.Context, domain.GPUModeSettings) (domain.GPUModeStatus, error) {
	c.mu.Lock()
	c.readCalls++
	n, fn := c.readCalls, c.read
	c.mu.Unlock()
	return fn(n)
}

func (c *scriptedGPU) SetChatModel(_ context.Context, _ domain.GPUModeSettings, id string) (domain.GPUModeStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sets = append(c.sets, id)
	return c.setSt, c.setErr
}

func (c *scriptedGPU) setRead(fn func(int) (domain.GPUModeStatus, error)) {
	c.mu.Lock()
	c.read = fn
	c.mu.Unlock()
}

func (c *scriptedGPU) setCalls() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.sets...)
}

func constRead(st domain.GPUModeStatus) func(int) (domain.GPUModeStatus, error) {
	return func(int) (domain.GPUModeStatus, error) { return st, nil }
}

type activeFixture struct {
	svc       *ActiveChatModelService
	store     *fakeActiveChatModelStore
	endpoints *fakeChatEndpointStore // merged: default row ("default-model") + models' extra rows
	models    *fakeChatModelStore
	gpu       *fakeGPUModeStore
	ctl       *scriptedGPU
}

// newActiveFixture builds a service with GPU mode enabled, an endpoint whose
// default model is "default-model", testModels, and a GPU host that idles
// serving "old-upstream" in chat mode.
func newActiveFixture() *activeFixture {
	f := &activeFixture{
		store:  &fakeActiveChatModelStore{},
		models: &fakeChatModelStore{models: testModels},
		gpu:    &fakeGPUModeStore{cfg: domain.GPUModeSettings{Enabled: true, ControlBaseURL: "http://gpu"}},
		ctl: &scriptedGPU{
			fakeGPUModeController: &fakeGPUModeController{},
			read:                  constRead(chatSt("old-upstream", domain.GPUModeChat, false, "")),
			setSt:                 chatSt("old-upstream", domain.GPUModeChat, true, "stopping the old model"),
		},
	}
	f.endpoints = &fakeChatEndpointStore{endpoint: domain.ChatModel{Enabled: true, Model: "default-model"}, extra: f.models}
	f.svc = NewActiveChatModelService(f.store, f.endpoints, f.gpu, f.ctl)
	f.svc.pollInterval = time.Millisecond
	f.svc.persistDelay = time.Millisecond
	return f
}

func (f *activeFixture) lastSet() domain.ActiveChatModel {
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	return f.store.rec
}

func (f *activeFixture) setCount() int {
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	return len(f.store.sets)
}

// assertSyncSwitchOffGPU runs a Switch with GPU mode off and checks it
// completes synchronously, without ever consulting the GPU host.
func assertSyncSwitchOffGPU(t *testing.T, f *activeFixture) {
	t.Helper()
	st, started, err := f.svc.Switch(context.Background(), "fast")
	if err != nil || started {
		t.Fatalf("started=%v err=%v", started, err)
	}
	if rec := f.lastSet(); rec.ModelID != "fast" || !rec.SwitchingSince.IsZero() {
		t.Errorf("unexpected record %+v", rec)
	}
	if st.ActiveModelID != "fast" || st.ActiveModel != "fast-upstream" || st.InProgress || st.DefaultModel != "default-model" {
		t.Errorf("unexpected status %+v", st)
	}
	if f.ctl.readCalls != 0 {
		t.Error("GPU host must not be consulted")
	}
}

func TestActiveChatModel_Switch_GPUModeOffCompletesSynchronously(t *testing.T) {
	for name, gpu := range map[string]*fakeGPUModeStore{
		"not configured": {notConfig: true},
		"disabled":       {cfg: domain.GPUModeSettings{Enabled: false}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newActiveFixture()
			f.svc.gpu = gpu
			assertSyncSwitchOffGPU(t, f)
		})
	}
}

func TestActiveChatModel_Switch_DefaultIDIsValid(t *testing.T) {
	f := newActiveFixture()
	f.store.rec = domain.ActiveChatModel{ModelID: "fast"}
	f.svc.gpu = &fakeGPUModeStore{notConfig: true}
	st, _, err := f.svc.Switch(context.Background(), "")
	if err != nil || st.ActiveModelID != "" || st.ActiveModel != "default-model" {
		t.Fatalf("status %+v err %v", st, err)
	}
}

func TestActiveChatModel_Switch_SameIDIsNoop(t *testing.T) {
	f := newActiveFixture()
	f.store.rec = domain.ActiveChatModel{ModelID: "fast"}
	st, started, err := f.svc.Switch(context.Background(), "fast")
	if err != nil || started || st.ActiveModelID != "fast" {
		t.Fatalf("status %+v started=%v err=%v", st, started, err)
	}
	if f.setCount() != 0 || len(f.ctl.setCalls()) != 0 {
		t.Error("a no-op must not write or reload")
	}
	// The default id is a no-op for a fresh install too.
	g := newActiveFixture()
	if _, started, err := g.svc.Switch(context.Background(), ""); err != nil || started || g.setCount() != 0 {
		t.Errorf("default no-op: started=%v err=%v sets=%d", started, err, g.setCount())
	}
}

// assertSwitchRejected runs Switch(id) and checks it fails with wantErr.
func assertSwitchRejected(t *testing.T, f *activeFixture, id string, wantErr error) {
	t.Helper()
	if _, _, err := f.svc.Switch(context.Background(), id); !errors.Is(err, wantErr) {
		t.Errorf("got %v", err)
	}
}

func TestActiveChatModel_Switch_Rejections(t *testing.T) {
	boom := errors.New("db down")
	t.Run("unknown id", func(t *testing.T) {
		assertSwitchRejected(t, newActiveFixture(), "nope", ErrActiveModelUnknown)
	})
	t.Run("disabled id", func(t *testing.T) {
		assertSwitchRejected(t, newActiveFixture(), "off", ErrActiveModelUnknown)
	})
	t.Run("endpoint not configured", func(t *testing.T) {
		f := newActiveFixture()
		f.endpoints.getErr = ports.ErrNoDefaultChatModel
		assertSwitchRejected(t, f, "fast", ports.ErrNoDefaultChatModel)
	})
	t.Run("model list error", func(t *testing.T) {
		f := newActiveFixture()
		f.models.err = boom
		assertSwitchRejected(t, f, "fast", boom)
	})
	t.Run("active read error", func(t *testing.T) {
		f := newActiveFixture()
		f.store.getErr = boom
		assertSwitchRejected(t, f, "fast", boom)
	})
	t.Run("gpu settings error", func(t *testing.T) {
		f := newActiveFixture()
		f.svc.gpu = &fakeGPUModeStore{err: boom}
		assertSwitchRejected(t, f, "fast", boom)
	})
	t.Run("marker write error", func(t *testing.T) {
		f := newActiveFixture()
		f.store.setErr = boom
		_, _, err := f.svc.Switch(context.Background(), "fast")
		if !errors.Is(err, boom) || f.svc.job != nil {
			t.Errorf("err=%v job=%v", err, f.svc.job)
		}
	})
	t.Run("fresh marker from another process", func(t *testing.T) {
		f := newActiveFixture()
		f.store.rec = domain.ActiveChatModel{TargetID: "fast", SwitchingSince: time.Now().Add(-time.Minute)}
		if _, _, err := f.svc.Switch(context.Background(), "fast"); !errors.Is(err, ErrActiveModelBusy) {
			t.Errorf("got %v", err)
		}
		if f.setCount() != 0 {
			t.Error("a busy rejection must not write")
		}
	})
}

func TestActiveChatModel_Switch_StaleMarkerIsIgnored(t *testing.T) {
	f := newActiveFixture()
	f.svc.gpu = &fakeGPUModeStore{notConfig: true}
	f.store.rec = domain.ActiveChatModel{TargetID: "x", SwitchingSince: time.Now().Add(-2 * domain.ActiveChatModelSwitchStale)}
	if _, _, err := f.svc.Switch(context.Background(), "fast"); err != nil {
		t.Fatal(err)
	}
}

func TestActiveChatModel_Switch_NothingToReloadOnGPUHost(t *testing.T) {
	cases := map[string]func(*activeFixture){
		"no registry": func(f *activeFixture) { f.ctl.setRead(constRead(domain.GPUModeStatus{})) },
		"already serving": func(f *activeFixture) {
			f.ctl.setRead(constRead(chatSt("fast-upstream", domain.GPUModeChat, false, "")))
		},
		"unknown on host":  func(f *activeFixture) { f.ctl.setErr = fmt.Errorf("x: %w", ports.ErrUnknownChatModel) },
		"vision selection": func(f *activeFixture) { f.ctl.setSt = chatSt("fast-upstream", domain.GPUModeVision, false, "") },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := newActiveFixture()
			setup(f)
			st, started, err := f.svc.Switch(context.Background(), "fast")
			if err != nil || started {
				t.Fatalf("started=%v err=%v", started, err)
			}
			rec := f.lastSet()
			if rec.ModelID != "fast" || !rec.SwitchingSince.IsZero() || rec.TargetID != "" {
				t.Errorf("expected completed record, got %+v", rec)
			}
			if f.svc.job != nil || st.InProgress {
				t.Errorf("job=%v status=%+v", f.svc.job, st)
			}
		})
	}
}

func TestActiveChatModel_Switch_AlreadyServingDoesNotCallSetChatModel(t *testing.T) {
	f := newActiveFixture()
	f.ctl.setRead(constRead(chatSt("fast-upstream", domain.GPUModeChat, false, "")))
	if _, _, err := f.svc.Switch(context.Background(), "fast"); err != nil {
		t.Fatal(err)
	}
	if len(f.ctl.setCalls()) != 0 {
		t.Error("must not reload a backend that already serves the target")
	}
}

func TestActiveChatModel_Switch_BusyKeepsOldIDAndRecordsNoError(t *testing.T) {
	cases := map[string]func(*activeFixture){
		"gpu host in progress": func(f *activeFixture) {
			f.ctl.setRead(constRead(chatSt("old-upstream", domain.GPUModeChat, true, "")))
		},
		"set conflict": func(f *activeFixture) { f.ctl.setErr = ports.ErrGPUModeSwitchConflict },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := newActiveFixture()
			f.store.rec = domain.ActiveChatModel{ModelID: "old", LastError: "earlier", LastErrorAt: time.Now()}
			setup(f)
			if _, _, err := f.svc.Switch(context.Background(), "fast"); !errors.Is(err, ErrActiveModelBusy) {
				t.Fatalf("got %v", err)
			}
			rec := f.lastSet()
			if rec.ModelID != "old" || !rec.SwitchingSince.IsZero() || rec.LastError != "earlier" {
				t.Errorf("expected marker cleared and the rest kept, got %+v", rec)
			}
			if f.svc.job != nil {
				t.Error("job must end")
			}
		})
	}
}

func TestActiveChatModel_Switch_GPUHostFailureRecordsLastError(t *testing.T) {
	cases := map[string]func(*activeFixture){
		"read error": func(f *activeFixture) {
			f.ctl.setRead(func(int) (domain.GPUModeStatus, error) { return domain.GPUModeStatus{}, errors.New("unreachable") })
		},
		"set error": func(f *activeFixture) { f.ctl.setErr = errors.New("rejected (status 400)") },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := newActiveFixture()
			f.store.rec = domain.ActiveChatModel{ModelID: "old"}
			setup(f)
			_, started, err := f.svc.Switch(context.Background(), "fast")
			if !errors.Is(err, ErrActiveModelSwitchFailed) || started {
				t.Fatalf("started=%v err=%v", started, err)
			}
			rec := f.lastSet()
			if rec.ModelID != "old" || rec.LastError == "" || rec.LastErrorAt.IsZero() || !rec.SwitchingSince.IsZero() {
				t.Errorf("unexpected record %+v", rec)
			}
		})
	}
}

func TestActiveChatModel_Switch_PersistFailureKeepsMarker(t *testing.T) {
	f := newActiveFixture()
	f.ctl.setErr = errors.New("rejected")
	f.store.onSet = func(domain.ActiveChatModel) {} // marker write succeeds first
	calls := 0
	f.store.onSet = func(domain.ActiveChatModel) {
		calls++
		if calls == 1 {
			f.store.mu.Lock()
			f.store.setErr = errors.New("db down")
			f.store.mu.Unlock()
		}
	}
	_, _, err := f.svc.Switch(context.Background(), "fast")
	if err == nil || errors.Is(err, ErrActiveModelSwitchFailed) {
		t.Fatalf("expected the persistence error, got %v", err)
	}
	if rec := f.lastSet(); rec.SwitchingSince.IsZero() {
		t.Errorf("the marker must stay when the outcome could not be persisted: %+v", rec)
	}
}

func TestActiveChatModel_Persist_RetriesThenSucceeds(t *testing.T) {
	f := newActiveFixture()
	f.svc.gpu = &fakeGPUModeStore{notConfig: true}
	var mu sync.Mutex
	failures := 2
	flaky := &flakyActiveStore{fakeActiveChatModelStore: f.store, failures: &failures, mu: &mu}
	f.svc.active = flaky
	if _, _, err := f.svc.Switch(context.Background(), "fast"); err != nil {
		t.Fatalf("expected success after retries, got %v", err)
	}
	if f.lastSet().ModelID != "fast" {
		t.Errorf("record %+v", f.lastSet())
	}
}

type flakyActiveStore struct {
	*fakeActiveChatModelStore
	failures *int
	mu       *sync.Mutex
}

func (s *flakyActiveStore) SetActiveChatModel(ctx context.Context, a domain.ActiveChatModel) error {
	s.mu.Lock()
	if *s.failures > 0 {
		*s.failures--
		s.mu.Unlock()
		return errors.New("blip")
	}
	s.mu.Unlock()
	return s.fakeActiveChatModelStore.SetActiveChatModel(ctx, a)
}

func TestActiveChatModel_Persist_ContextCancelledBetweenRetries(t *testing.T) {
	f := newActiveFixture()
	f.store.setErr = errors.New("db down")
	f.svc.persistDelay = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := f.svc.persist(ctx, domain.ActiveChatModel{}); err == nil {
		t.Fatal("expected an error")
	}
}

func TestActiveChatModel_Persist_GivesUpAfterRetries(t *testing.T) {
	f := newActiveFixture()
	f.store.setErr = errors.New("db down")
	if err := f.svc.persist(context.Background(), domain.ActiveChatModel{}); err == nil || !strings.Contains(err.Error(), "db down") {
		t.Fatalf("got %v", err)
	}
}

// startSwitch starts a 202 reload whose polls report in-progress until
// finish is called with the final status.
func startSwitch(t *testing.T, f *activeFixture) {
	t.Helper()
	f.store.rec = domain.ActiveChatModel{ModelID: "old"}
	f.ctl.setRead(func(call int) (domain.GPUModeStatus, error) {
		if call == 1 {
			return chatSt("old-upstream", domain.GPUModeChat, false, ""), nil
		}
		return chatSt("old-upstream", domain.GPUModeChat, true, "stopping the old model"), nil
	})
	st, started, err := f.svc.Switch(context.Background(), "fast")
	if err != nil || !started {
		t.Fatalf("started=%v err=%v", started, err)
	}
	if !st.InProgress || st.TargetModelID != "fast" || st.TargetModel != "fast-upstream" || st.ActiveModelID != "old" {
		t.Fatalf("unexpected 202 status %+v", st)
	}
}

func TestActiveChatModel_Switch_AsyncSuccessPersistsOnlyAfterReload(t *testing.T) {
	f := newActiveFixture()
	startSwitch(t, f)

	// While the reload runs: old id persisted, marker set, a second switch is busy.
	rec := f.lastSet()
	if rec.ModelID != "old" || rec.TargetID != "fast" || rec.SwitchingSince.IsZero() {
		t.Fatalf("expected old id + marker while switching, got %+v", rec)
	}
	if _, _, err := f.svc.Switch(context.Background(), "fast"); !errors.Is(err, ErrActiveModelBusy) {
		t.Errorf("second switch: got %v", err)
	}
	st, err := f.svc.Status(context.Background())
	if err != nil || !st.InProgress || st.TargetModelID != "fast" || st.Detail != "stopping the old model" || st.ActiveModelID != "old" {
		t.Errorf("status while switching: %+v err=%v", st, err)
	}

	f.ctl.setRead(constRead(chatSt("fast-upstream", domain.GPUModeChat, false, "")))
	f.svc.wg.Wait()
	rec = f.lastSet()
	if rec.ModelID != "fast" || !rec.SwitchingSince.IsZero() || rec.TargetID != "" || rec.LastError != "" {
		t.Errorf("unexpected completed record %+v", rec)
	}
	if got := f.ctl.setCalls(); len(got) != 1 || got[0] != "fast-upstream" {
		t.Errorf("SetChatModel calls: %v", got)
	}
	st, _ = f.svc.Status(context.Background())
	if st.InProgress || st.ActiveModelID != "fast" || st.ServingModel != "fast-upstream" {
		t.Errorf("status after: %+v", st)
	}
}

func TestActiveChatModel_Switch_AsyncFailureKeepsOldID(t *testing.T) {
	cases := map[string]domain.GPUModeStatus{
		"rolled back":    chatSt("old-upstream", domain.GPUModeChat, false, "switch to fast failed: not ready; restored old"),
		"mode unknown":   chatSt("fast-upstream", domain.GPUModeUnknown, false, "rollback failed"),
		"no detail text": chatSt("old-upstream", domain.GPUModeChat, false, ""),
	}
	for name, final := range cases {
		t.Run(name, func(t *testing.T) {
			f := newActiveFixture()
			startSwitch(t, f)
			f.ctl.setRead(constRead(final))
			f.svc.wg.Wait()
			rec := f.lastSet()
			if rec.ModelID != "old" || !rec.SwitchingSince.IsZero() || rec.LastError == "" || rec.LastErrorAt.IsZero() {
				t.Errorf("unexpected record %+v", rec)
			}
			st, _ := f.svc.Status(context.Background())
			if st.InProgress || st.LastError == "" || st.ActiveModelID != "old" {
				t.Errorf("status: %+v", st)
			}
		})
	}
}

func TestActiveChatModel_Switch_AsyncToleratesPollErrors(t *testing.T) {
	f := newActiveFixture()
	f.store.rec = domain.ActiveChatModel{ModelID: "old"}
	f.ctl.setRead(func(call int) (domain.GPUModeStatus, error) {
		switch call {
		case 1:
			return chatSt("old-upstream", domain.GPUModeChat, false, ""), nil
		case 2:
			return domain.GPUModeStatus{}, errors.New("blip")
		case 3:
			return chatSt("old-upstream", domain.GPUModeChat, true, ""), nil
		}
		return chatSt("fast-upstream", domain.GPUModeChat, false, ""), nil
	})
	if _, started, err := f.svc.Switch(context.Background(), "fast"); err != nil || !started {
		t.Fatalf("started=%v err=%v", started, err)
	}
	f.svc.wg.Wait()
	if f.lastSet().ModelID != "fast" {
		t.Errorf("record %+v", f.lastSet())
	}
}

func TestActiveChatModel_Switch_AsyncTimeout(t *testing.T) {
	f := newActiveFixture()
	f.svc.maxWait = 30 * time.Millisecond
	startSwitch(t, f)
	f.svc.wg.Wait()
	rec := f.lastSet()
	if rec.ModelID != "old" || !strings.Contains(rec.LastError, "timed out") || !rec.SwitchingSince.IsZero() {
		t.Errorf("unexpected record %+v", rec)
	}
}

func TestActiveChatModel_Switch_ReloadSurvivesCancelledRequestContext(t *testing.T) {
	f := newActiveFixture()
	f.store.rec = domain.ActiveChatModel{ModelID: "old"}
	f.ctl.setRead(func(call int) (domain.GPUModeStatus, error) {
		if call == 1 {
			return chatSt("old-upstream", domain.GPUModeChat, false, ""), nil
		}
		return chatSt("fast-upstream", domain.GPUModeChat, false, ""), nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	if _, started, err := f.svc.Switch(ctx, "fast"); err != nil || !started {
		t.Fatalf("started=%v err=%v", started, err)
	}
	cancel() // the admin's HTTP request is gone
	f.svc.wg.Wait()
	if f.lastSet().ModelID != "fast" {
		t.Errorf("the reload must finish detached from the request: %+v", f.lastSet())
	}
}

// afterFirstModelsRead runs hook just before the second ListChatModels
// call (Switch's own nested Status read), i.e. after the reload was
// requested.
type afterFirstModelsRead struct {
	ports.ChatModelStore
	mu    sync.Mutex
	calls int
	hook  func()
}

func (e *afterFirstModelsRead) ListChatModels(ctx context.Context) ([]domain.ChatModel, error) {
	e.mu.Lock()
	e.calls++
	run := e.calls == 2
	e.mu.Unlock()
	if run {
		e.hook()
	}
	return e.ChatModelStore.ListChatModels(ctx)
}

func TestActiveChatModel_Switch_FastGPUHostStillReportsStarted(t *testing.T) {
	f := newActiveFixture()
	f.store.rec = domain.ActiveChatModel{ModelID: "old"}
	f.ctl.setRead(func(call int) (domain.GPUModeStatus, error) {
		if call == 1 {
			return chatSt("old-upstream", domain.GPUModeChat, false, ""), nil
		}
		return chatSt("fast-upstream", domain.GPUModeChat, false, ""), nil
	})
	// Let the whole reload finish before Switch builds its answer.
	f.svc.models = &afterFirstModelsRead{ChatModelStore: f.endpoints, hook: func() { f.svc.wg.Wait() }}
	st, started, err := f.svc.Switch(context.Background(), "fast")
	if err != nil || !started || !st.InProgress || st.TargetModelID != "fast" || st.TargetModel != "fast-upstream" {
		t.Fatalf("status %+v started=%v err=%v", st, started, err)
	}
	if st.ActiveModelID != "fast" {
		t.Errorf("the persisted state is already switched: %+v", st)
	}
}

func TestActiveChatModel_StatusPollingRacesTheReload(t *testing.T) {
	f := newActiveFixture()
	startSwitch(t, f)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if _, err := f.svc.Status(context.Background()); err != nil {
					t.Errorf("status: %v", err)
					return
				}
			}
		}()
	}
	f.ctl.setRead(constRead(chatSt("fast-upstream", domain.GPUModeChat, false, "")))
	wg.Wait()
	f.svc.wg.Wait()
	if f.lastSet().ModelID != "fast" {
		t.Errorf("record %+v", f.lastSet())
	}
}

func TestActiveChatModel_Status_Basics(t *testing.T) {
	f := newActiveFixture()
	f.store.rec = domain.ActiveChatModel{ModelID: "fast", LastError: "old failure", LastErrorAt: time.Now()}
	f.ctl.setRead(constRead(chatSt("fast-upstream", domain.GPUModeChat, false, "")))
	st, err := f.svc.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.ActiveModelID != "fast" || st.ActiveModel != "fast-upstream" || st.DefaultModel != "default-model" ||
		st.ServingModel != "fast-upstream" || st.InProgress || st.LastError != "old failure" {
		t.Errorf("unexpected status %+v", st)
	}
}

// assertStatusNoEndpoint checks Status is a no-error empty-default when the
// chat endpoint itself isn't configured.
func assertStatusNoEndpoint(t *testing.T, f *activeFixture) {
	t.Helper()
	f.endpoints.getErr = ports.ErrNoDefaultChatModel
	st, err := f.svc.Status(context.Background())
	if err != nil || st.DefaultModel != "" {
		t.Errorf("status %+v err %v", st, err)
	}
}

// assertStatusStaleIDFallsBackToDefault checks a recorded model id that no
// longer exists still reports as active while the served model falls back
// to the endpoint's default.
func assertStatusStaleIDFallsBackToDefault(t *testing.T, f *activeFixture) {
	t.Helper()
	f.store.rec = domain.ActiveChatModel{ModelID: "gone"}
	st, _ := f.svc.Status(context.Background())
	if st.ActiveModelID != "gone" || st.ActiveModel != "default-model" {
		t.Errorf("status %+v", st)
	}
}

// assertStatusGPUOffHasNoServingModel checks Status never consults the GPU
// host, and reports no serving model, when GPU mode isn't configured.
func assertStatusGPUOffHasNoServingModel(t *testing.T, f *activeFixture) {
	t.Helper()
	f.svc.gpu = &fakeGPUModeStore{notConfig: true}
	st, _ := f.svc.Status(context.Background())
	if st.ServingModel != "" || f.ctl.readCalls != 0 {
		t.Errorf("status %+v", st)
	}
}

// assertStatusLiveReadFailureIsSwallowed checks a GPU-host read error doesn't
// fail Status outright, just leaves the serving model unknown.
func assertStatusLiveReadFailureIsSwallowed(t *testing.T, f *activeFixture) {
	t.Helper()
	f.ctl.setRead(func(int) (domain.GPUModeStatus, error) { return domain.GPUModeStatus{}, errors.New("down") })
	st, err := f.svc.Status(context.Background())
	if err != nil || st.ServingModel != "" {
		t.Errorf("status %+v err %v", st, err)
	}
}

func TestActiveChatModel_Status_Variants(t *testing.T) {
	boom := errors.New("db down")
	t.Run("no endpoint", func(t *testing.T) { assertStatusNoEndpoint(t, newActiveFixture()) })
	t.Run("stale active id falls back to default", func(t *testing.T) {
		assertStatusStaleIDFallsBackToDefault(t, newActiveFixture())
	})
	t.Run("gpu off has no serving model", func(t *testing.T) {
		assertStatusGPUOffHasNoServingModel(t, newActiveFixture())
	})
	t.Run("live read failure", func(t *testing.T) {
		assertStatusLiveReadFailureIsSwallowed(t, newActiveFixture())
	})
	for name, mutate := range map[string]func(*activeFixture){
		"endpoint error": func(f *activeFixture) { f.endpoints.getErr = boom },
		"models error":   func(f *activeFixture) { f.models.err = boom },
		"active error":   func(f *activeFixture) { f.store.getErr = boom },
		"gpu error":      func(f *activeFixture) { f.svc.gpu = &fakeGPUModeStore{err: boom} },
	} {
		t.Run(name, func(t *testing.T) {
			f := newActiveFixture()
			mutate(f)
			if _, err := f.svc.Status(context.Background()); !errors.Is(err, boom) {
				t.Errorf("got %v", err)
			}
		})
	}
}

func TestActiveChatModel_Current(t *testing.T) {
	f := newActiveFixture()
	f.store.rec = domain.ActiveChatModel{ModelID: "fast"}
	got, err := f.svc.Current(context.Background())
	if err != nil || got.ModelID != "fast" {
		t.Errorf("got %+v, %v", got, err)
	}
}

func orphanMarker(target string, age time.Duration) domain.ActiveChatModel {
	return domain.ActiveChatModel{ModelID: "old", TargetID: target, SwitchingSince: time.Now().Add(-age)}
}

// assertReconcileGPUHostStillReloading checks Status reports the in-progress
// switch, without writing, while the GPU host is still mid-reload.
func assertReconcileGPUHostStillReloading(t *testing.T, f *activeFixture) {
	t.Helper()
	f.store.rec = orphanMarker("fast", time.Minute)
	f.ctl.setRead(constRead(chatSt("old-upstream", domain.GPUModeChat, true, "starting")))
	st, _ := f.svc.Status(context.Background())
	if !st.InProgress || st.TargetModelID != "fast" || st.TargetModel != "fast-upstream" || st.Detail != "starting" {
		t.Errorf("status %+v", st)
	}
	if f.setCount() != 0 {
		t.Error("must not write while the GPU host is still working")
	}
}

// assertReconcileTargetServingCompletes checks reconcile completes the
// switch once the GPU host reports it's now serving the target model.
func assertReconcileTargetServingCompletes(t *testing.T, f *activeFixture) {
	t.Helper()
	f.store.rec = orphanMarker("fast", time.Minute)
	f.ctl.setRead(constRead(chatSt("fast-upstream", domain.GPUModeChat, false, "")))
	st, _ := f.svc.Status(context.Background())
	if st.InProgress || st.ActiveModelID != "fast" {
		t.Errorf("status %+v", st)
	}
	if rec := f.lastSet(); rec.ModelID != "fast" || !rec.SwitchingSince.IsZero() {
		t.Errorf("record %+v", rec)
	}
}

// assertReconcileTargetNotServingFails checks reconcile falls back to
// whatever the GPU host is actually serving, carrying its detail as the
// stored last_error.
func assertReconcileTargetNotServingFails(t *testing.T, f *activeFixture) {
	t.Helper()
	f.store.rec = orphanMarker("fast", time.Minute)
	f.ctl.setRead(constRead(chatSt("old-upstream", domain.GPUModeChat, false, "restored old")))
	st, _ := f.svc.Status(context.Background())
	if st.InProgress || st.ActiveModelID != "old" || st.LastError != "restored old" || st.LastErrorAt.IsZero() {
		t.Errorf("status %+v", st)
	}
	if rec := f.lastSet(); rec.ModelID != "old" || rec.LastError != "restored old" || !rec.SwitchingSince.IsZero() {
		t.Errorf("record %+v", rec)
	}
}

// assertReconcileTargetRowDeleted checks reconcile reports a clear error
// when the target model row was deleted while the switch was in flight.
func assertReconcileTargetRowDeleted(t *testing.T, f *activeFixture) {
	t.Helper()
	f.store.rec = orphanMarker("deleted", time.Minute)
	f.ctl.setRead(constRead(chatSt("old-upstream", domain.GPUModeChat, false, "")))
	st, _ := f.svc.Status(context.Background())
	if st.InProgress || !strings.Contains(st.LastError, "no longer available") {
		t.Errorf("status %+v", st)
	}
}

// assertReconcileGPUModeOffMeanwhile checks reconcile reports a clear error
// when GPU mode was switched off while the switch was in flight.
func assertReconcileGPUModeOffMeanwhile(t *testing.T, f *activeFixture) {
	t.Helper()
	f.svc.gpu = &fakeGPUModeStore{notConfig: true}
	f.store.rec = orphanMarker("fast", time.Minute)
	st, _ := f.svc.Status(context.Background())
	if st.InProgress || st.LastError != "gpu mode is not enabled" {
		t.Errorf("status %+v", st)
	}
}

// assertReconcileStaleMarkerIgnored checks a marker older than the stale
// threshold is left alone rather than reconciled.
func assertReconcileStaleMarkerIgnored(t *testing.T, f *activeFixture) {
	t.Helper()
	f.store.rec = orphanMarker("fast", 2*domain.ActiveChatModelSwitchStale)
	st, _ := f.svc.Status(context.Background())
	if st.InProgress || f.setCount() != 0 {
		t.Errorf("status %+v sets=%d", st, f.setCount())
	}
}

// assertReconcileReadFailureLeavesMarker checks a GPU-host read error during
// reconcile leaves the marker as still in-progress, unwritten.
func assertReconcileReadFailureLeavesMarker(t *testing.T, f *activeFixture) {
	t.Helper()
	f.store.rec = orphanMarker("fast", time.Minute)
	f.ctl.setRead(func(int) (domain.GPUModeStatus, error) { return domain.GPUModeStatus{}, errors.New("down") })
	st, _ := f.svc.Status(context.Background())
	if !st.InProgress || f.setCount() != 0 {
		t.Errorf("status %+v sets=%d", st, f.setCount())
	}
}

// assertReconcilePersistFailureKeepsMarker checks that when persisting the
// reconciled outcome fails, a later Status call still sees the switch as
// in-progress rather than losing track of it.
func assertReconcilePersistFailureKeepsMarker(t *testing.T, f *activeFixture) {
	t.Helper()
	f.store.rec = orphanMarker("fast", time.Minute)
	f.store.setErr = errors.New("db down")
	f.ctl.setRead(constRead(chatSt("fast-upstream", domain.GPUModeChat, false, "")))
	if st, _ := f.svc.Status(context.Background()); !st.InProgress {
		t.Errorf("status %+v", st)
	}
	f.ctl.setRead(constRead(chatSt("old-upstream", domain.GPUModeChat, false, "")))
	if st, _ := f.svc.Status(context.Background()); !st.InProgress {
		t.Errorf("status %+v", st)
	}
}

// assertReconcileLocalJobBlocksReconcile checks reconcile leaves a marker
// untouched when a switch is already running in this same process.
func assertReconcileLocalJobBlocksReconcile(t *testing.T, f *activeFixture) {
	t.Helper()
	f.store.rec = orphanMarker("fast", time.Minute)
	f.svc.job = &activeSwitchJob{targetID: "fast"}
	modelsWithDefault := append([]domain.ChatModel{{Model: "default-model", IsDefault: true}}, testModels...)
	got := f.svc.reconcile(context.Background(), f.store.rec, chatSt("old-upstream", domain.GPUModeChat, false, ""), modelsWithDefault)
	if got.SwitchingSince.IsZero() || f.setCount() != 0 {
		t.Errorf("reconcile touched a live job: %+v", got)
	}
}

func TestActiveChatModel_Status_ReconcilesAnOrphanedMarker(t *testing.T) {
	t.Run("gpu host still reloading", func(t *testing.T) {
		assertReconcileGPUHostStillReloading(t, newActiveFixture())
	})
	t.Run("target is serving: completes", func(t *testing.T) {
		assertReconcileTargetServingCompletes(t, newActiveFixture())
	})
	t.Run("target not serving: fails with detail", func(t *testing.T) {
		assertReconcileTargetNotServingFails(t, newActiveFixture())
	})
	t.Run("target row deleted meanwhile", func(t *testing.T) {
		assertReconcileTargetRowDeleted(t, newActiveFixture())
	})
	t.Run("gpu mode switched off meanwhile", func(t *testing.T) {
		assertReconcileGPUModeOffMeanwhile(t, newActiveFixture())
	})
	t.Run("stale marker is ignored", func(t *testing.T) {
		assertReconcileStaleMarkerIgnored(t, newActiveFixture())
	})
	t.Run("read failure leaves the marker", func(t *testing.T) {
		assertReconcileReadFailureLeavesMarker(t, newActiveFixture())
	})
	t.Run("persist failure keeps the marker", func(t *testing.T) {
		assertReconcilePersistFailureKeepsMarker(t, newActiveFixture())
	})
	t.Run("a local job blocks reconcile", func(t *testing.T) {
		assertReconcileLocalJobBlocksReconcile(t, newActiveFixture())
	})
}

func TestActiveChatModel_PersistOutcome_LogsOnly(t *testing.T) {
	f := newActiveFixture()
	f.svc.persistOutcome(nil)
	f.svc.persistOutcome(errors.New("db down"))
	f.svc.persistOutcome(ErrActiveModelSwitchFailed)
}

// getFailsAfter wraps a store so GetActiveChatModel errors once n calls have
// succeeded.
type getFailsAfter struct {
	*fakeActiveChatModelStore
	mu sync.Mutex
	n  int
}

func (s *getFailsAfter) GetActiveChatModel(ctx context.Context) (domain.ActiveChatModel, error) {
	s.mu.Lock()
	s.n--
	fail := s.n < 0
	s.mu.Unlock()
	if fail {
		return domain.ActiveChatModel{}, errors.New("db down")
	}
	return s.fakeActiveChatModelStore.GetActiveChatModel(ctx)
}

func TestActiveChatModel_Switch_StatusErrorAfterCompletionIsReturned(t *testing.T) {
	t.Run("no-op", func(t *testing.T) {
		f := newActiveFixture()
		f.store.rec = domain.ActiveChatModel{ModelID: "fast"}
		f.svc.active = &getFailsAfter{fakeActiveChatModelStore: f.store, n: 1}
		if _, _, err := f.svc.Switch(context.Background(), "fast"); err == nil {
			t.Error("expected the status error")
		}
	})
	t.Run("gpu off", func(t *testing.T) {
		f := newActiveFixture()
		f.svc.gpu = &fakeGPUModeStore{notConfig: true}
		f.svc.active = &getFailsAfter{fakeActiveChatModelStore: f.store, n: 1}
		if _, _, err := f.svc.Switch(context.Background(), "fast"); err == nil {
			t.Error("expected the status error")
		}
	})
	t.Run("gpu host path", func(t *testing.T) {
		f := newActiveFixture()
		f.ctl.setRead(constRead(domain.GPUModeStatus{}))
		f.svc.active = &getFailsAfter{fakeActiveChatModelStore: f.store, n: 1}
		if _, _, err := f.svc.Switch(context.Background(), "fast"); err == nil {
			t.Error("expected the status error")
		}
	})
}

func TestActiveChatModel_AbortSwitch_PersistFailureIsReturned(t *testing.T) {
	f := newActiveFixture()
	f.ctl.setErr = ports.ErrGPUModeSwitchConflict
	calls := 0
	f.store.onSet = func(domain.ActiveChatModel) {
		calls++
		if calls == 1 { // after the marker write
			f.store.mu.Lock()
			f.store.setErr = errors.New("db down")
			f.store.mu.Unlock()
		}
	}
	_, _, err := f.svc.Switch(context.Background(), "fast")
	if err == nil || errors.Is(err, ErrActiveModelBusy) {
		t.Fatalf("expected the persistence error, got %v", err)
	}
}

// A transport error embeds the gpu-control URL; neither the stored last_error,
// the returned error nor the status may show it.
func TestActiveChatModel_FailureRedactsGPUControlURL(t *testing.T) {
	const leak = `httpgpumode: calling control service: Get "http://10.1.2.3:9000/chat-model": dial tcp 10.1.2.3:9000: connection refused`
	f := newActiveFixture()
	f.store.rec = domain.ActiveChatModel{ModelID: "old"}
	f.ctl.setRead(func(int) (domain.GPUModeStatus, error) { return domain.GPUModeStatus{}, errors.New(leak) })
	_, _, err := f.svc.Switch(context.Background(), "fast")
	if err == nil || strings.Contains(err.Error(), "10.1.2.3:9000/") || strings.Contains(err.Error(), "http://") {
		t.Fatalf("error leaks the URL: %v", err)
	}
	if rec := f.lastSet(); strings.Contains(rec.LastError, "http://") || !strings.Contains(rec.LastError, "<gpu-control>") {
		t.Errorf("stored last_error not redacted: %q", rec.LastError)
	}

	// Orphan reconcile path: detail text from gpu-control itself.
	g := newActiveFixture()
	g.store.rec = orphanMarker("fast", time.Minute)
	g.ctl.setRead(constRead(chatSt("old-upstream", domain.GPUModeChat, false, "rolled back, see http://10.1.2.3:9000/log")))
	st, _ := g.svc.Status(context.Background())
	if strings.Contains(st.LastError, "http://") {
		t.Errorf("reconciled last_error not redacted: %q", st.LastError)
	}
	if rec := g.lastSet(); strings.Contains(rec.LastError, "http://") {
		t.Errorf("stored reconciled last_error not redacted: %q", rec.LastError)
	}
}

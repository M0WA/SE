package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeUnits is a scriptable unitRunner: each unit name maps to whether
// Start/Stop should fail, and IsActive results are seeded directly.
type fakeUnits struct {
	mu sync.Mutex

	startErr map[string]error
	stopErr  map[string]error
	active   map[string]bool
	// states overrides State's answer per unit (default: "active" when
	// active, else "inactive").
	states map[string]string

	started []string
	stopped []string
	// calls records "start:<unit>"/"stop:<unit>" in call order.
	calls []string
}

func newFakeUnits() *fakeUnits {
	return &fakeUnits{
		startErr: map[string]error{},
		stopErr:  map[string]error{},
		active:   map[string]bool{},
		states:   map[string]string{},
	}
}

func (f *fakeUnits) State(_ context.Context, unit string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if st, ok := f.states[unit]; ok {
		return st
	}
	if f.active[unit] {
		return "active"
	}
	return "inactive"
}

func (f *fakeUnits) Start(_ context.Context, unit string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = append(f.started, unit)
	f.calls = append(f.calls, "start:"+unit)
	if err := f.startErr[unit]; err != nil {
		return err
	}
	f.active[unit] = true
	return nil
}

func (f *fakeUnits) Stop(_ context.Context, unit string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = append(f.stopped, unit)
	f.calls = append(f.calls, "stop:"+unit)
	if err := f.stopErr[unit]; err != nil {
		return err
	}
	f.active[unit] = false
	return nil
}

func (f *fakeUnits) IsActive(_ context.Context, unit string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.active[unit]
}

// fakeReady reports ready for a url once callsUntilReady calls have been
// made against it (0 means ready immediately); a url absent from the map
// is never ready.
type fakeReady struct {
	mu              sync.Mutex
	callsUntilReady map[string]int
	calls           map[string]int
}

func newFakeReady() *fakeReady {
	return &fakeReady{callsUntilReady: map[string]int{}, calls: map[string]int{}}
}

func (f *fakeReady) Ready(_ context.Context, url, _ string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	need, ok := f.callsUntilReady[url]
	if !ok {
		return false
	}
	f.calls[url]++
	return f.calls[url] > need
}

func newTestController(units unitRunner, ready readinessChecker) *Controller {
	return &Controller{
		mode:          ModeUnknown,
		units:         units,
		ready:         ready,
		now:           time.Now,
		chatUnit:      "vllm-chat.service",
		comfyUnit:     "comfyui.service",
		comfyReadyURL: "http://comfy/ready",
		vllmReadyURL:  "http://vllm/ready",
		switchTimeout: 2 * time.Second,
		pollInterval:  time.Millisecond,
	}
}

func waitForNotInProgress(t *testing.T, c *Controller) Status {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := c.Status()
		if !st.InProgress {
			return st
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("timed out waiting for switch to finish")
	return Status{}
}

func TestSwitch_ChatToVisionSucceeds(t *testing.T) {
	units := newFakeUnits()
	units.active["vllm-chat.service"] = true
	ready := newFakeReady()
	ready.callsUntilReady["http://comfy/ready"] = 0

	c := newTestController(units, ready)
	c.mode = ModeChat

	st, code, err := c.Switch(ModeVision)
	if err != nil {
		t.Fatalf("Switch: %v", err)
	}
	if code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", code)
	}
	if !st.InProgress || st.Target != ModeVision {
		t.Fatalf("expected in-progress switch to vision, got %+v", st)
	}

	final := waitForNotInProgress(t, c)
	if final.Mode != ModeVision {
		t.Fatalf("expected final mode vision, got %+v", final)
	}
	if final.Detail != "" {
		t.Fatalf("expected empty detail on success, got %q", final.Detail)
	}
}

func TestSwitch_VisionToChatSucceeds(t *testing.T) {
	units := newFakeUnits()
	units.active["comfyui.service"] = true
	ready := newFakeReady()
	ready.callsUntilReady["http://vllm/ready"] = 0

	c := newTestController(units, ready)
	c.mode = ModeVision

	_, code, err := c.Switch(ModeChat)
	if err != nil {
		t.Fatalf("Switch: %v", err)
	}
	if code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", code)
	}

	final := waitForNotInProgress(t, c)
	if final.Mode != ModeChat {
		t.Fatalf("expected final mode chat, got %+v", final)
	}
}

func TestSwitch_AlreadyInTargetModeReturns200WithoutStarting(t *testing.T) {
	units := newFakeUnits()
	ready := newFakeReady()
	c := newTestController(units, ready)
	c.mode = ModeChat

	st, code, err := c.Switch(ModeChat)
	if err != nil {
		t.Fatalf("Switch: %v", err)
	}
	if code != http.StatusOK {
		t.Fatalf("expected 200, got %d", code)
	}
	if st.InProgress {
		t.Fatalf("expected not in progress, got %+v", st)
	}
	if len(units.started) != 0 || len(units.stopped) != 0 {
		t.Fatalf("expected no unit calls, got started=%v stopped=%v", units.started, units.stopped)
	}
}

func TestSwitch_ConcurrentSwitchToDifferentTargetReturns409(t *testing.T) {
	units := newFakeUnits()
	units.active["vllm-chat.service"] = true
	ready := newFakeReady()
	// Never becomes ready, so the first switch stays in-progress for the
	// duration of this test.
	c := newTestController(units, ready)
	c.mode = ModeChat
	c.switchTimeout = 5 * time.Second

	_, code, err := c.Switch(ModeVision)
	if err != nil || code != http.StatusAccepted {
		t.Fatalf("expected first switch accepted, got code=%d err=%v", code, err)
	}

	_, code2, err2 := c.Switch(ModeChat)
	if err2 == nil {
		t.Fatal("expected an error for a conflicting concurrent switch")
	}
	if code2 != http.StatusConflict {
		t.Fatalf("expected 409, got %d", code2)
	}
}

func TestSwitch_ConcurrentSwitchToSameTargetIsIdempotent202(t *testing.T) {
	units := newFakeUnits()
	units.active["vllm-chat.service"] = true
	ready := newFakeReady() // never ready -- stays in progress
	c := newTestController(units, ready)
	c.mode = ModeChat
	c.switchTimeout = 5 * time.Second

	_, code, err := c.Switch(ModeVision)
	if err != nil || code != http.StatusAccepted {
		t.Fatalf("expected first switch accepted, got code=%d err=%v", code, err)
	}
	st, code2, err2 := c.Switch(ModeVision)
	if err2 != nil {
		t.Fatalf("expected no error for same-target re-request, got %v", err2)
	}
	if code2 != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", code2)
	}
	if !st.InProgress || st.Target != ModeVision {
		t.Fatalf("expected still in progress toward vision, got %+v", st)
	}
}

func TestSwitch_StopUnitFailurePropagates(t *testing.T) {
	units := newFakeUnits()
	units.active["vllm-chat.service"] = true
	units.stopErr["vllm-chat.service"] = errors.New("systemctl: connection refused")
	ready := newFakeReady()

	c := newTestController(units, ready)
	c.mode = ModeChat

	_, _, err := c.Switch(ModeVision)
	if err != nil {
		t.Fatalf("Switch itself should not error synchronously: %v", err)
	}
	final := waitForNotInProgress(t, c)
	if final.Mode != ModeUnknown {
		t.Fatalf("expected mode unknown after a failed switch, got %+v", final)
	}
	if final.Detail == "" {
		t.Fatal("expected a non-empty failure detail")
	}
}

func TestSwitch_StartUnitFailurePropagates(t *testing.T) {
	units := newFakeUnits()
	units.active["vllm-chat.service"] = true
	units.startErr["comfyui.service"] = errors.New("unit not found")
	ready := newFakeReady()

	c := newTestController(units, ready)
	c.mode = ModeChat

	c.Switch(ModeVision)
	final := waitForNotInProgress(t, c)
	if final.Mode != ModeUnknown {
		t.Fatalf("expected mode unknown after a failed start, got %+v", final)
	}
}

func TestSwitch_ChatSwitchStopComfyFailurePropagates(t *testing.T) {
	units := newFakeUnits()
	units.active["comfyui.service"] = true
	units.stopErr["comfyui.service"] = errors.New("systemctl: connection refused")
	ready := newFakeReady()

	c := newTestController(units, ready)
	c.mode = ModeVision

	c.Switch(ModeChat)
	final := waitForNotInProgress(t, c)
	if final.Mode != ModeUnknown {
		t.Fatalf("expected mode unknown after a failed stop, got %+v", final)
	}
}

func TestSwitch_ChatSwitchStartChatFailurePropagates(t *testing.T) {
	units := newFakeUnits()
	units.active["comfyui.service"] = true
	units.startErr["vllm-chat.service"] = errors.New("unit not found")
	ready := newFakeReady()

	c := newTestController(units, ready)
	c.mode = ModeVision

	c.Switch(ModeChat)
	final := waitForNotInProgress(t, c)
	if final.Mode != ModeUnknown {
		t.Fatalf("expected mode unknown after a failed start, got %+v", final)
	}
}

func TestSwitch_ChatSwitchReadinessTimeout(t *testing.T) {
	units := newFakeUnits()
	units.active["comfyui.service"] = true
	ready := newFakeReady() // never ready

	c := newTestController(units, ready)
	c.mode = ModeVision
	c.switchTimeout = 30 * time.Millisecond
	c.pollInterval = time.Millisecond

	c.Switch(ModeChat)
	final := waitForNotInProgress(t, c)
	if final.Mode != ModeUnknown {
		t.Fatalf("expected mode unknown after a readiness timeout, got %+v", final)
	}
}

func TestSwitch_ReadinessArrivesAfterSomePolling(t *testing.T) {
	units := newFakeUnits()
	units.active["vllm-chat.service"] = true
	ready := newFakeReady()
	ready.callsUntilReady["http://comfy/ready"] = 2 // not ready immediately, ready on the 3rd check

	c := newTestController(units, ready)
	c.mode = ModeChat
	c.switchTimeout = 2 * time.Second
	c.pollInterval = time.Millisecond

	c.Switch(ModeVision)
	final := waitForNotInProgress(t, c)
	if final.Mode != ModeVision {
		t.Fatalf("expected final mode vision, got %+v", final)
	}
}

func TestSwitch_ReadinessNeverArrivesTimesOut(t *testing.T) {
	units := newFakeUnits()
	units.active["vllm-chat.service"] = true
	ready := newFakeReady() // never ready

	c := newTestController(units, ready)
	c.mode = ModeChat
	c.switchTimeout = 30 * time.Millisecond
	c.pollInterval = time.Millisecond

	c.Switch(ModeVision)
	final := waitForNotInProgress(t, c)
	if final.Mode != ModeUnknown {
		t.Fatalf("expected mode unknown after a readiness timeout, got %+v", final)
	}
}

func TestSwitch_UnknownTargetFails(t *testing.T) {
	units := newFakeUnits()
	ready := newFakeReady()
	c := newTestController(units, ready)
	c.mode = ModeChat

	// Bypass the exported Switch (which only accepts chat/vision at the
	// handler layer) to exercise runSwitch's own default branch directly.
	c.mu.Lock()
	c.inProgress = true
	c.target = ModeUnknown
	c.since = time.Now()
	c.mu.Unlock()
	c.runSwitch(ModeUnknown)

	final := c.Status()
	if final.Mode != ModeUnknown || final.Detail == "" {
		t.Fatalf("expected a failure detail for an unknown target, got %+v", final)
	}
}

func TestDetectInitialMode(t *testing.T) {
	tests := []struct {
		name        string
		chatActive  bool
		comfyActive bool
		want        Mode
	}{
		{"chat active only", true, false, ModeChat},
		{"comfy active only", false, true, ModeVision},
		{"neither active", false, false, ModeUnknown},
		{"both active (inconsistent)", true, true, ModeUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			units := newFakeUnits()
			units.active["vllm-chat.service"] = tt.chatActive
			units.active["comfyui.service"] = tt.comfyActive
			c := newTestController(units, newFakeReady())
			c.DetectInitialMode(context.Background())
			if got := c.Status().Mode; got != tt.want {
				t.Fatalf("expected mode %s, got %s", tt.want, got)
			}
		})
	}
}

func TestEffectiveTimeout_FallsBackToDefaultWhenUnset(t *testing.T) {
	c := newTestController(newFakeUnits(), newFakeReady())
	c.switchTimeout = 0
	if got := c.effectiveTimeout(); got != defaultSwitchTimeout {
		t.Fatalf("expected default switch timeout, got %s", got)
	}
}

func TestEffectivePollInterval_FallsBackToDefaultWhenUnset(t *testing.T) {
	c := newTestController(newFakeUnits(), newFakeReady())
	c.pollInterval = 0
	if got := c.effectivePollInterval(); got != defaultPollInterval {
		t.Fatalf("expected default poll interval, got %s", got)
	}
}

func TestHTTPReadinessChecker(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/bad", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	mux.HandleFunc("/needs-auth", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	checker := httpReadinessChecker{client: srv.Client()}
	if !checker.Ready(context.Background(), srv.URL+"/ok", "") {
		t.Fatal("expected /ok to report ready")
	}
	if checker.Ready(context.Background(), srv.URL+"/bad", "") {
		t.Fatal("expected /bad to report not ready")
	}
	if checker.Ready(context.Background(), "://not-a-url", "") {
		t.Fatal("expected a malformed URL to report not ready")
	}
	if checker.Ready(context.Background(), "http://127.0.0.1:1/nothing-listens-here", "") {
		t.Fatal("expected an unreachable URL to report not ready")
	}
	if checker.Ready(context.Background(), srv.URL+"/needs-auth", "") {
		t.Fatal("expected /needs-auth without a bearer token to report not ready")
	}
	if !checker.Ready(context.Background(), srv.URL+"/needs-auth", "secret-token") {
		t.Fatal("expected /needs-auth with the correct bearer token to report ready")
	}
}

func TestNewController_UsesRealDependencies(t *testing.T) {
	c := NewController(ControllerConfig{ChatUnit: "a.service", ComfyUnit: "b.service"})
	if _, ok := c.units.(*realUnitRunner); !ok {
		t.Fatal("expected NewController to wire realUnitRunner")
	}
	if _, ok := c.ready.(httpReadinessChecker); !ok {
		t.Fatal("expected NewController to wire httpReadinessChecker")
	}
	if c.comfyClientID == "" {
		t.Fatal("expected NewController to generate a non-empty comfyClientID")
	}
	if c.generateProgressByJob == nil {
		t.Fatal("expected NewController to initialize generateProgressByJob")
	}
}

// TestNewController_ComfyClientIDUniquePerInstance proves two
// Controllers never accidentally share one comfyClientID (which would
// make ComfyUI deliver one's progress messages to the other's own
// websocket reader) -- not a security property, just correctness.
func TestNewController_ComfyClientIDUniquePerInstance(t *testing.T) {
	a := NewController(ControllerConfig{ChatUnit: "a.service", ComfyUnit: "b.service"})
	b := NewController(ControllerConfig{ChatUnit: "a.service", ComfyUnit: "b.service"})
	if a.comfyClientID == b.comfyClientID {
		t.Fatalf("expected distinct comfyClientID per Controller, both got %q", a.comfyClientID)
	}
}

// TestRunSwitch_EnteringVisionResetsGenerateProgressByJob proves
// generateProgressByJob is reset the same way knownGenerateJobs already
// is (see TestRunSwitch_EnteringVisionResetsKnownGenerateJobs in
// generate_test.go) -- a fresh ComfyUI process means fresh progress
// bookkeeping too, since a stale entry would otherwise outlive the job
// id it was keyed by.
func TestRunSwitch_EnteringVisionResetsGenerateProgressByJob(t *testing.T) {
	units := newFakeUnits()
	ready := newFakeReady()
	ready.callsUntilReady["http://comfy/ready"] = 0
	c := newTestController(units, ready)
	c.pollInterval = time.Millisecond
	c.generateProgressByJob = map[string]generateProgress{"stale-job": {Value: 1, Max: 2}}
	c.runSwitch(ModeVision)
	if c.mode != ModeVision {
		t.Fatalf("expected the switch to succeed, got mode=%v detail=%q", c.mode, c.detail)
	}
	if _, known := c.generateProgressByJob["stale-job"]; known {
		t.Fatal("expected generateProgressByJob to be reset once a switch into ModeVision completes")
	}
}

// writeFakeSystemctl installs a fake "systemctl" executable earlier on
// PATH for the duration of the test, mirroring how tests elsewhere in
// this repo (e.g. dockersandbox) verify a real exec.CommandContext
// invocation against a real (if fake) binary rather than mocking the
// call away entirely. "start"/"stop" exit 0 unless the unit name is
// listed in FAKE_SYSTEMCTL_FAIL (comma-separated); "is-active --quiet"
// exits 0 only for a unit listed in FAKE_SYSTEMCTL_ACTIVE.
func writeFakeSystemctl(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
# The unit is always the last argument, after "--".
for a in "$@"; do last="$a"; done
if [ "$1" = "is-active" ]; then
  unit="$last"
  if [ "$2" != "--quiet" ]; then
    case ",$FAKE_SYSTEMCTL_ACTIVE," in *",$unit,"*) echo active; exit 0 ;; esac
    case ",$FAKE_SYSTEMCTL_FAILED," in *",$unit,"*) echo failed; exit 3 ;; esac
    echo inactive; exit 3
  fi
  case ",$FAKE_SYSTEMCTL_ACTIVE," in
    *",$unit,"*) exit 0 ;;
    *) exit 3 ;;
  esac
fi
if [ "$1" = "start" ] || [ "$1" = "stop" ]; then
  unit="$last"
  if [ "$2" != "--" ]; then exit 2; fi
  case ",$FAKE_SYSTEMCTL_FAIL," in
    *",$unit,"*) exit 1 ;;
    *) exit 0 ;;
  esac
fi
exit 0
`
	path := dir + "/systemctl"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("writing fake systemctl: %v", err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
}

func TestRealUnitRunner_StartStopIsActive(t *testing.T) {
	writeFakeSystemctl(t)
	t.Setenv("FAKE_SYSTEMCTL_ACTIVE", "vllm-chat.service")
	t.Setenv("FAKE_SYSTEMCTL_FAIL", "comfyui.service")

	r := realUnitRunner{}
	ctx := context.Background()

	if !r.IsActive(ctx, "vllm-chat.service") {
		t.Fatal("expected vllm-chat.service to report active")
	}
	if r.IsActive(ctx, "comfyui.service") {
		t.Fatal("expected comfyui.service to report inactive")
	}
	if err := r.Start(ctx, "comfyui.service"); err == nil {
		t.Fatal("expected Start to fail for comfyui.service per fake script")
	}
	if err := r.Stop(ctx, "vllm-chat.service"); err != nil {
		t.Fatalf("expected Stop to succeed for vllm-chat.service, got %v", err)
	}
}

func TestRealUnitRunner_State(t *testing.T) {
	writeFakeSystemctl(t)
	t.Setenv("FAKE_SYSTEMCTL_ACTIVE", "vllm-chat.service")
	t.Setenv("FAKE_SYSTEMCTL_FAILED", "vllm-chat-alt.service")
	r := realUnitRunner{}
	ctx := context.Background()
	for unit, want := range map[string]string{
		"vllm-chat.service":     "active",
		"vllm-chat-alt.service": "failed",
		"comfyui.service":       "inactive",
	} {
		if got := r.State(ctx, unit); got != want {
			t.Errorf("State(%s) = %q, want %q", unit, got, want)
		}
	}
}

func TestRealUnitRunner_State_SystemctlMissing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	r := realUnitRunner{}
	if got := r.State(context.Background(), "x.service"); got != "" {
		t.Fatalf("State = %q, want empty when systemctl cannot run", got)
	}
}

func TestUnitDead(t *testing.T) {
	for state, want := range map[string]bool{
		"failed": true, "inactive": true,
		"deactivating": false, "active": false, "activating": false, "": false, "reloading": false,
	} {
		if got := unitDead(state); got != want {
			t.Errorf("unitDead(%q) = %v, want %v", state, got, want)
		}
	}
}

func TestEffectiveDeadGrace(t *testing.T) {
	c := &Controller{}
	if got := c.effectiveDeadGrace(); got != defaultDeadGrace {
		t.Fatalf("default = %v", got)
	}
	c.deadGrace = -1
	if got := c.effectiveDeadGrace(); got != 0 {
		t.Fatalf("negative = %v", got)
	}
	c.deadGrace = time.Second
	if got := c.effectiveDeadGrace(); got != time.Second {
		t.Fatalf("set = %v", got)
	}
}

func waitReadyController(units *fakeUnits) *Controller {
	c := newTestController(units, newFakeReady())
	c.pollInterval = time.Millisecond
	c.deadGrace = -1
	c.switchTimeout = 5 * time.Second
	return c
}

func TestWaitReady_FailsFastWhenUnitDead(t *testing.T) {
	units := newFakeUnits()
	units.states["u.service"] = "failed"
	c := waitReadyController(units)
	start := time.Now()
	err := c.waitReady(context.Background(), "http://never", "", "u.service")
	if err == nil || !strings.Contains(err.Error(), "u.service is failed") {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("did not fail fast")
	}
}

func TestWaitReady_ActivatingKeepsWaitingUntilTimeout(t *testing.T) {
	units := newFakeUnits()
	units.states["u.service"] = "activating"
	c := waitReadyController(units)
	c.switchTimeout = 30 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	err := c.waitReady(ctx, "http://never", "", "u.service")
	if err == nil || !strings.Contains(err.Error(), "not ready within") {
		t.Fatalf("err = %v", err)
	}
}

func TestWaitReady_GraceDelaysDeadCheck(t *testing.T) {
	units := newFakeUnits()
	units.states["u.service"] = "failed"
	c := waitReadyController(units)
	c.deadGrace = time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	err := c.waitReady(ctx, "http://never", "", "u.service")
	if err == nil || !strings.Contains(err.Error(), "not ready within") {
		t.Fatalf("err = %v", err)
	}
}

func TestWaitReady_DeadCounterResetsOnRecovery(t *testing.T) {
	units := newFakeUnits()
	c := waitReadyController(units)
	// Flip failed/activating on every State call: never 2 in a row.
	flap := &flapUnits{fakeUnits: units}
	c.units = flap
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	err := c.waitReady(ctx, "http://never", "", "u.service")
	if err == nil || !strings.Contains(err.Error(), "not ready within") {
		t.Fatalf("err = %v", err)
	}
}

// TestWaitReady_DeactivatingThenActivatingIsAlive proves a unit that stops
// and auto-restarts (deactivating, deactivating, activating, then ready) is
// never treated as dead.
func TestWaitReady_DeactivatingThenActivatingIsAlive(t *testing.T) {
	units := newFakeUnits()
	c := waitReadyController(units)
	seq := &seqUnits{fakeUnits: units, states: []string{"deactivating", "deactivating", "activating", "activating"}}
	c.units = seq
	ready := &countReady{after: 6}
	c.ready = ready
	if err := c.waitReady(context.Background(), "http://x", "", "u.service"); err != nil {
		t.Fatalf("err = %v", err)
	}
	if seq.n < 3 {
		t.Fatalf("state polled %d times, want the whole sequence consumed", seq.n)
	}
}

type seqUnits struct {
	*fakeUnits
	states []string
	n      int
}

func (s *seqUnits) State(context.Context, string) string {
	st := s.states[len(s.states)-1]
	if s.n < len(s.states) {
		st = s.states[s.n]
	}
	s.n++
	return st
}

// countReady reports ready from its after-th call on.
type countReady struct {
	n, after int
}

func (c *countReady) Ready(context.Context, string, string) bool {
	c.n++
	return c.n >= c.after
}

type flapUnits struct {
	*fakeUnits
	n int
}

func (f *flapUnits) State(context.Context, string) string {
	f.n++
	if f.n%2 == 1 {
		return "failed"
	}
	return "activating"
}

func TestWaitReady_EmptyUnitSkipsStateCheck(t *testing.T) {
	units := newFakeUnits()
	units.states["u.service"] = "failed"
	c := waitReadyController(units)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := c.waitReady(ctx, "http://never", "", ""); err == nil || !strings.Contains(err.Error(), "not ready within") {
		t.Fatalf("err = %v", err)
	}
}

func TestSwitchChatModel_TargetCrashFailsFastAndRollsBack(t *testing.T) {
	units := newFakeUnits()
	c := registryController(units, newFakeReady(), &fakeState{})
	c.mode = ModeChat
	c.switchTimeout = 10 * time.Second
	c.deadGrace = -1
	units.states[altUnit] = "failed"
	flip := &flipReady{units: units, readyUnit: defUnit}
	c.ready = flip
	start := time.Now()
	c.SwitchChatModel(altModel)
	final := waitForNotInProgress(t, c)
	if time.Since(start) > 5*time.Second {
		t.Fatal("did not fail fast")
	}
	if final.Mode != ModeChat || final.ChatModel != defModel ||
		!strings.Contains(final.Detail, altUnit+" is failed") || !strings.Contains(final.Detail, "restored "+defModel) {
		t.Fatalf("%+v", final)
	}
}

func TestRealUnitRunner_SystemctlPath_FallsBackWhenNotFoundOnPATH(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // an empty dir on PATH -- "systemctl" can't resolve
	r := &realUnitRunner{}
	if got := r.systemctlPath(); got != "systemctl" {
		t.Fatalf("expected fallback to the literal \"systemctl\", got %q", got)
	}
}

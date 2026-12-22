package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	defModel = "vllm/default"
	altModel = "vllm/alt"
	defUnit  = "vllm-chat.service"
	altUnit  = "vllm-chat-alt.service"
)

type fakeState struct {
	loaded  string
	loadErr error
	saveErr error
	saved   []string
}

func (f *fakeState) Load() (string, error) { return f.loaded, f.loadErr }
func (f *fakeState) Save(id string) error {
	if f.saveErr != nil {
		return f.saveErr
	}
	f.saved = append(f.saved, id)
	return nil
}

func registryController(units unitRunner, ready readinessChecker, st stateStore) *Controller {
	c := newTestController(units, ready)
	c.chatModels = []ChatModelEntry{{defModel, defUnit}, {altModel, altUnit}}
	c.state = st
	c.loadSelection()
	return c
}

func TestParseChatModels(t *testing.T) {
	got, err := parseChatModels(" a = x.service , b/c=y.service,, ")
	if err != nil {
		t.Fatal(err)
	}
	want := []ChatModelEntry{{"a", "x.service"}, {"b/c", "y.service"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	if got, err := parseChatModels(""); err != nil || got != nil {
		t.Fatalf("empty: %v %v", got, err)
	}
	for _, bad := range []string{"-x.service", "a=-x.service", "a=--now.service", "noequals", "=x.service", "a=", "a=x.service,a=y.service", "a=x", "a=../x.service", "a=x y.service", "a=/etc/x.service"} {
		if _, err := parseChatModels(bad); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

func TestBuildRegistry(t *testing.T) {
	if reg, err := buildRegistry("", ""); err != nil || reg != nil {
		t.Fatalf("unconfigured: %v %v", reg, err)
	}
	if _, err := buildRegistry("a=x.service", ""); err == nil {
		t.Fatal("models without default must error")
	}
	if _, err := buildRegistry("bad", "d"); err == nil {
		t.Fatal("parse error must propagate")
	}
	if _, err := buildRegistry("d=x.service", "d"); err == nil {
		t.Fatal("default collision must error")
	}
	reg, err := buildRegistry("a=x.service", " d ")
	if err != nil {
		t.Fatal(err)
	}
	want := []ChatModelEntry{{"d", "vllm-chat.service"}, {"a", "x.service"}}
	if !reflect.DeepEqual(reg, want) {
		t.Fatalf("got %v", reg)
	}
	if reg, err := buildRegistry("", "d"); err != nil || len(reg) != 1 {
		t.Fatalf("default only: %v %v", reg, err)
	}
}

func TestFileStateStore(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "state.json")
	s := fileStateStore{path: path}
	if id, err := s.Load(); id != "" || err != nil {
		t.Fatalf("missing: %q %v", id, err)
	}
	if err := s.Save("m1"); err != nil {
		t.Fatal(err)
	}
	if id, err := s.Load(); id != "m1" || err != nil {
		t.Fatalf("load: %q %v", id, err)
	}
	fi, _ := os.Stat(path)
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Fatalf("temp file left behind: %v", entries)
	}
	if err := os.WriteFile(path, []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(); err == nil {
		t.Fatal("corrupt must error")
	}
	// unreadable: path is a directory
	if _, err := (fileStateStore{path: dir}).Load(); err == nil {
		t.Fatal("directory read must error")
	}
}

func TestFileStateStore_SaveErrors(t *testing.T) {
	dir := t.TempDir()
	// MkdirAll fails: parent is a regular file.
	f := filepath.Join(dir, "file")
	_ = os.WriteFile(f, nil, 0o600)
	if err := (fileStateStore{path: filepath.Join(f, "x", "s.json")}).Save("a"); err == nil {
		t.Fatal("expected mkdir error")
	}
	// CreateTemp fails: read-only dir.
	ro := filepath.Join(dir, "ro")
	_ = os.Mkdir(ro, 0o500)
	if os.Geteuid() != 0 {
		if err := (fileStateStore{path: filepath.Join(ro, "s.json")}).Save("a"); err == nil {
			t.Fatal("expected create-temp error")
		}
	}
	// Rename fails: destination is a non-empty directory.
	dst := filepath.Join(dir, "dst")
	_ = os.MkdirAll(filepath.Join(dst, "child"), 0o700)
	if err := (fileStateStore{path: dst}).Save("a"); err == nil {
		t.Fatal("expected rename error")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".state-") {
			t.Fatalf("temp left: %s", e.Name())
		}
	}
}

func TestWriteAndClose_Errors(t *testing.T) {
	f, _ := os.CreateTemp(t.TempDir(), "x")
	_ = f.Close()
	if err := writeAndClose(f, []byte("a")); err == nil {
		t.Fatal("chmod on closed file must error")
	}
	// Write error: file opened read-only.
	p := filepath.Join(t.TempDir(), "ro")
	_ = os.WriteFile(p, nil, 0o600)
	ro, _ := os.Open(p)
	if err := writeAndClose(ro, []byte("a")); err == nil {
		t.Fatal("write on read-only file must error")
	}
}

func TestLoadSelection(t *testing.T) {
	cases := []struct {
		name string
		st   *fakeState
		want string
	}{
		{"nothing saved", &fakeState{}, defModel},
		{"saved ok", &fakeState{loaded: altModel}, altModel},
		{"unknown id", &fakeState{loaded: "zzz"}, defModel},
		{"load error", &fakeState{loadErr: errors.New("boom")}, defModel},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := registryController(newFakeUnits(), newFakeReady(), tc.st)
			if c.selectedModel != tc.want {
				t.Fatalf("got %q", c.selectedModel)
			}
		})
	}
	c := newTestController(newFakeUnits(), newFakeReady())
	c.loadSelection()
	if c.selectedModel != "" {
		t.Fatal("empty registry selects nothing")
	}
	c = newTestController(newFakeUnits(), newFakeReady())
	c.chatModels = []ChatModelEntry{{defModel, defUnit}}
	c.loadSelection() // nil state
	if c.selectedModel != defModel {
		t.Fatal("nil state falls back to default")
	}
}

func TestChatUnitFor(t *testing.T) {
	c := registryController(newFakeUnits(), newFakeReady(), nil)
	if c.chatUnitFor(altModel) != altUnit || c.chatUnitFor("zz") != defUnit {
		t.Fatal("chatUnitFor")
	}
}

func TestDetectInitialMode_Registry(t *testing.T) {
	// one active (alt) beats persisted
	units := newFakeUnits()
	units.active[altUnit] = true
	c := registryController(units, newFakeReady(), &fakeState{loaded: defModel})
	c.DetectInitialMode(context.Background())
	if st := c.Status(); st.Mode != ModeChat || st.ChatModel != altModel {
		t.Fatalf("%+v", st)
	}
	// comfy active: vision, selection stays persisted
	units = newFakeUnits()
	units.active["comfyui.service"] = true
	c = registryController(units, newFakeReady(), &fakeState{loaded: altModel})
	c.DetectInitialMode(context.Background())
	if st := c.Status(); st.Mode != ModeVision || st.ChatModel != altModel {
		t.Fatalf("%+v", st)
	}
	// none
	c = registryController(newFakeUnits(), newFakeReady(), nil)
	c.DetectInitialMode(context.Background())
	if c.Status().Mode != ModeUnknown {
		t.Fatal("none -> unknown")
	}
	// chat + comfy
	units = newFakeUnits()
	units.active[defUnit] = true
	units.active["comfyui.service"] = true
	c = registryController(units, newFakeReady(), nil)
	c.DetectInitialMode(context.Background())
	if c.Status().Mode != ModeUnknown || len(units.stopped) != 0 {
		t.Fatal("chat+comfy -> unknown, nothing stopped")
	}
}

func TestDetectInitialMode_TwoActiveKeepsPersisted(t *testing.T) {
	units := newFakeUnits()
	units.active[defUnit] = true
	units.active[altUnit] = true
	c := registryController(units, newFakeReady(), &fakeState{loaded: altModel})
	c.DetectInitialMode(context.Background())
	st := c.Status()
	if st.Mode != ModeChat || st.ChatModel != altModel {
		t.Fatalf("%+v", st)
	}
	if !reflect.DeepEqual(units.stopped, []string{defUnit}) {
		t.Fatalf("stopped %v", units.stopped)
	}
}

func TestDetectInitialMode_TwoActiveNoneMatchesSelected(t *testing.T) {
	units := newFakeUnits()
	units.active[altUnit] = true
	units.active["extra.service"] = true
	c := registryController(units, newFakeReady(), nil)
	c.chatModels = append(c.chatModels, ChatModelEntry{"x", "extra.service"})
	c.chatModels = c.chatModels[1:] // selected default no longer active
	c.DetectInitialMode(context.Background())
	if len(units.stopped) != 1 || c.Status().Mode != ModeChat {
		t.Fatalf("stopped %v mode %v", units.stopped, c.Status().Mode)
	}
}

func TestDetectInitialMode_TwoActiveStopFails(t *testing.T) {
	units := newFakeUnits()
	units.active[defUnit] = true
	units.active[altUnit] = true
	units.stopErr[altUnit] = errors.New("nope")
	c := registryController(units, newFakeReady(), nil)
	c.DetectInitialMode(context.Background())
	if c.Status().Mode != ModeUnknown {
		t.Fatal("a failed stop leaves two active -> unknown")
	}
}

func TestSwitchToVisionStopsAllRegistryUnits(t *testing.T) {
	units := newFakeUnits()
	units.active[altUnit] = true
	ready := newFakeReady()
	ready.callsUntilReady["http://comfy/ready"] = 0
	c := registryController(units, ready, nil)
	c.mode = ModeChat
	c.selectedModel = altModel
	c.Switch(ModeVision)
	waitForNotInProgress(t, c)
	want := []string{"stop:" + defUnit, "stop:" + altUnit, "start:comfyui.service"}
	if !reflect.DeepEqual(units.calls, want) {
		t.Fatalf("calls %v", units.calls)
	}
}

func TestSwitchToVisionStopErrorOnRegistryUnit(t *testing.T) {
	units := newFakeUnits()
	units.stopErr[altUnit] = errors.New("x")
	c := registryController(units, newFakeReady(), nil)
	c.mode = ModeChat
	c.Switch(ModeVision)
	if st := waitForNotInProgress(t, c); st.Mode != ModeUnknown {
		t.Fatalf("%+v", st)
	}
}

func TestSwitchToChatStartsSelectedUnit(t *testing.T) {
	units := newFakeUnits()
	ready := newFakeReady()
	ready.callsUntilReady["http://vllm/ready"] = 0
	c := registryController(units, ready, &fakeState{loaded: altModel})
	c.mode = ModeVision
	c.Switch(ModeChat)
	waitForNotInProgress(t, c)
	// Every other chat unit is stopped before the selected one starts, so
	// a leftover backend (failed rollback) can never run beside it.
	want := []string{"stop:comfyui.service", "stop:" + defUnit, "start:" + altUnit}
	if !reflect.DeepEqual(units.calls, want) {
		t.Fatalf("calls %v", units.calls)
	}
}

func TestSwitchToChatStopsOtherChatUnitFirst(t *testing.T) {
	units := newFakeUnits()
	units.stopErr[defUnit] = errors.New("stuck")
	c := registryController(units, newFakeReady(), &fakeState{loaded: altModel})
	c.mode = ModeVision
	c.Switch(ModeChat)
	st := waitForNotInProgress(t, c)
	if st.Mode != ModeUnknown || !strings.Contains(st.Detail, defUnit) {
		t.Fatalf("%+v", st)
	}
	for _, call := range units.calls {
		if call == "start:"+altUnit {
			t.Fatalf("second backend started although %s would not stop: %v", defUnit, units.calls)
		}
	}
}

func TestSwitchChatModel_UnknownModeRecovers(t *testing.T) {
	for _, id := range []string{defModel, altModel} {
		t.Run(id, func(t *testing.T) { checkUnknownModeRecovery(t, id) })
	}
}

// checkUnknownModeRecovery starts from "alt unit active, mode unknown"
// and asserts switching to id (even the id already selected) stops comfy and
// the other unit, starts id's unit and persists the selection.
func checkUnknownModeRecovery(t *testing.T, id string) {
	t.Helper()
	units := newFakeUnits()
	units.active[altUnit] = true
	ready := newFakeReady()
	ready.callsUntilReady["http://vllm/ready"] = 0
	state := &fakeState{}
	c := registryController(units, ready, state)
	if c.Status().Mode != ModeUnknown {
		t.Fatal("setup: want unknown mode")
	}
	st, code, err := c.SwitchChatModel(id)
	if err != nil || code != http.StatusAccepted || st.ChatModel != id {
		t.Fatalf("%d %v %+v", code, err, st)
	}
	st = waitForNotInProgress(t, c)
	if st.Mode != ModeChat || st.ChatModel != id {
		t.Fatalf("%+v", st)
	}
	unit := c.chatUnitFor(id)
	other := defUnit
	if unit == defUnit {
		other = altUnit
	}
	want := []string{"stop:comfyui.service", "stop:" + other, "start:" + unit}
	if !reflect.DeepEqual(units.calls, want) {
		t.Fatalf("calls %v", units.calls)
	}
	if len(state.saved) != 1 || state.saved[0] != id {
		t.Fatalf("saved %v", state.saved)
	}
}

func TestSwitchChatModel_UnknownModeSaveFailureInDetail(t *testing.T) {
	ready := newFakeReady()
	ready.callsUntilReady["http://vllm/ready"] = 0
	c := registryController(newFakeUnits(), ready, &fakeState{saveErr: errors.New("ro")})
	if _, code, err := c.SwitchChatModel(defModel); err != nil || code != http.StatusAccepted {
		t.Fatalf("%d %v", code, err)
	}
	// A failed save is logged; the recovery itself still completes.
	if st := waitForNotInProgress(t, c); st.Mode != ModeChat {
		t.Fatalf("%+v", st)
	}
}

func TestSwitchChatModel_Success(t *testing.T) {
	units := newFakeUnits()
	units.active[defUnit] = true
	ready := newFakeReady()
	ready.callsUntilReady["http://vllm/ready"] = 0
	st := &fakeState{}
	c := registryController(units, ready, st)
	c.mode = ModeChat

	got, code, err := c.SwitchChatModel(altModel)
	if err != nil || code != http.StatusAccepted {
		t.Fatalf("%d %v", code, err)
	}
	if !got.InProgress || got.Mode != ModeChat || got.Target != ModeChat || got.ChatModel != altModel ||
		got.Detail != "switching chat model to "+altModel {
		t.Fatalf("in-progress status %+v", got)
	}
	final := waitForNotInProgress(t, c)
	if final.Mode != ModeChat || final.ChatModel != altModel || final.Detail != "" {
		t.Fatalf("%+v", final)
	}
	want := []string{"stop:" + defUnit, "start:" + altUnit}
	if !reflect.DeepEqual(units.calls, want) {
		t.Fatalf("order %v", units.calls)
	}
	if !reflect.DeepEqual(st.saved, []string{altModel}) {
		t.Fatalf("saved %v", st.saved)
	}
}

func TestSwitchChatModel_SaveFailureReportedInDetail(t *testing.T) {
	units := newFakeUnits()
	ready := newFakeReady()
	ready.callsUntilReady["http://vllm/ready"] = 0
	c := registryController(units, ready, &fakeState{saveErr: errors.New("ro fs")})
	c.mode = ModeChat
	c.SwitchChatModel(altModel)
	st := waitForNotInProgress(t, c)
	if st.ChatModel != altModel || !strings.Contains(st.Detail, "ro fs") {
		t.Fatalf("%+v", st)
	}
}

func TestSwitchChatModel_NotReadyRollbackOK(t *testing.T) {
	units := newFakeUnits()
	units.active[defUnit] = true
	ready := newFakeReady()
	c := registryController(units, ready, &fakeState{})
	c.mode = ModeChat
	c.switchTimeout = 40 * time.Millisecond
	// old model becomes ready only after the new fails: new never ready
	// because both share the URL, so make ready flip once rollback starts.
	flip := &flipReady{units: units, readyUnit: defUnit}
	c.ready = flip
	c.SwitchChatModel(altModel)
	final := waitForNotInProgress(t, c)
	if final.Mode != ModeChat || final.ChatModel != defModel || !strings.Contains(final.Detail, "restored "+defModel) {
		t.Fatalf("%+v", final)
	}
	want := []string{"stop:" + defUnit, "start:" + altUnit, "stop:" + altUnit, "start:" + defUnit}
	if !reflect.DeepEqual(units.calls, want) {
		t.Fatalf("calls %v", units.calls)
	}
}

// flipReady reports ready only while readyUnit is active.
type flipReady struct {
	units     *fakeUnits
	readyUnit string
}

func (f *flipReady) Ready(_ context.Context, _, _ string) bool {
	return f.units.IsActive(context.Background(), f.readyUnit)
}

func TestSwitchChatModel_NotReadyRollbackFails(t *testing.T) {
	units := newFakeUnits()
	c := registryController(units, newFakeReady(), &fakeState{})
	c.mode = ModeChat
	c.switchTimeout = 20 * time.Millisecond
	c.SwitchChatModel(altModel)
	final := waitForNotInProgress(t, c)
	if final.Mode != ModeUnknown || final.ChatModel != defModel ||
		!strings.Contains(final.Detail, "rollback to "+defModel+" failed") {
		t.Fatalf("%+v", final)
	}
}

func TestSwitchChatModel_StopAndStartErrors(t *testing.T) {
	// stop old fails: rollback stops new (ok), starts old (ok) but not ready
	units := newFakeUnits()
	units.stopErr[defUnit] = errors.New("stuck")
	c := registryController(units, newFakeReady(), nil)
	c.mode = ModeChat
	c.switchTimeout = 20 * time.Millisecond
	c.SwitchChatModel(altModel)
	if final := waitForNotInProgress(t, c); final.Mode != ModeUnknown || !strings.Contains(final.Detail, "stopping "+defUnit) {
		t.Fatalf("%+v", final)
	}
	// start new fails, rollback ok
	units = newFakeUnits()
	units.startErr[altUnit] = errors.New("no unit")
	c = registryController(units, newFakeReady(), nil)
	c.mode = ModeChat
	c.ready = &flipReady{units: units, readyUnit: defUnit}
	c.SwitchChatModel(altModel)
	if final := waitForNotInProgress(t, c); final.Mode != ModeChat || !strings.Contains(final.Detail, "starting "+altUnit) {
		t.Fatalf("%+v", final)
	}
	// rollback: stopping new fails
	units = newFakeUnits()
	units.startErr[altUnit] = errors.New("no unit")
	units.stopErr[altUnit] = errors.New("stuck")
	c = registryController(units, newFakeReady(), nil)
	c.mode = ModeChat
	c.SwitchChatModel(altModel)
	if final := waitForNotInProgress(t, c); final.Mode != ModeUnknown || !strings.Contains(final.Detail, "rollback") {
		t.Fatalf("%+v", final)
	}
	// rollback: starting old fails
	units = newFakeUnits()
	units.startErr[altUnit] = errors.New("no unit")
	units.startErr[defUnit] = errors.New("gone")
	c = registryController(units, newFakeReady(), nil)
	c.mode = ModeChat
	c.SwitchChatModel(altModel)
	if final := waitForNotInProgress(t, c); final.Mode != ModeUnknown || !strings.Contains(final.Detail, "starting "+defUnit) {
		t.Fatalf("%+v", final)
	}
}

func TestSwitchChatModel_VisionRecordsOnly(t *testing.T) {
	units := newFakeUnits()
	st := &fakeState{}
	c := registryController(units, newFakeReady(), st)
	c.mode = ModeVision
	got, code, err := c.SwitchChatModel(altModel)
	if err != nil || code != http.StatusOK || got.ChatModel != altModel || got.InProgress {
		t.Fatalf("%+v %d %v", got, code, err)
	}
	if len(units.calls) != 0 || !reflect.DeepEqual(st.saved, []string{altModel}) {
		t.Fatalf("calls %v saved %v", units.calls, st.saved)
	}
	// save failure surfaces in detail
	c = registryController(units, newFakeReady(), &fakeState{saveErr: errors.New("ro")})
	c.mode = ModeVision
	got, code, _ = c.SwitchChatModel(altModel)
	if code != http.StatusOK || !strings.Contains(got.Detail, "ro") {
		t.Fatalf("%+v", got)
	}
}

func TestSwitchChatModel_SameIDNoop(t *testing.T) {
	units := newFakeUnits()
	c := registryController(units, newFakeReady(), nil)
	c.mode = ModeChat
	_, code, err := c.SwitchChatModel(defModel)
	if err != nil || code != http.StatusOK || len(units.calls) != 0 {
		t.Fatalf("%d %v %v", code, err, units.calls)
	}
}

func TestSwitchChatModel_ErrorCodes(t *testing.T) {
	c := newTestController(newFakeUnits(), newFakeReady())
	if _, code, err := c.SwitchChatModel("a"); code != http.StatusNotFound || !errors.Is(err, ErrChatModelNotConfigured) {
		t.Fatalf("%d %v", code, err)
	}
	c = registryController(newFakeUnits(), newFakeReady(), nil)
	c.mode = ModeChat
	if _, code, err := c.SwitchChatModel("zzz"); code != http.StatusBadRequest || !errors.Is(err, ErrUnknownChatModel) {
		t.Fatalf("%d %v", code, err)
	}
}

func TestSwitchChatModel_ConflictsWithModeSwitch(t *testing.T) {
	units := newFakeUnits()
	c := registryController(units, newFakeReady(), nil)
	c.mode = ModeChat
	c.switchTimeout = 5 * time.Second
	c.Switch(ModeVision) // never ready: stays in flight
	if _, code, _ := c.SwitchChatModel(altModel); code != http.StatusConflict {
		t.Fatalf("model switch during mode switch: %d", code)
	}
}

func TestModeSwitchDuringModelSwitchConflicts(t *testing.T) {
	units := newFakeUnits()
	c := registryController(units, newFakeReady(), nil)
	c.mode = ModeChat
	c.switchTimeout = 5 * time.Second
	c.SwitchChatModel(altModel) // never ready: stays in flight
	for _, target := range []Mode{ModeVision, ModeChat} {
		st, code, err := c.Switch(target)
		if code != http.StatusConflict || err == nil || !strings.Contains(err.Error(), altModel) {
			t.Fatalf("%s: %d %v", target, code, err)
		}
		if st.ChatModel != altModel {
			t.Fatalf("%+v", st)
		}
	}
	if _, code, err := c.SwitchChatModel(altModel); code != http.StatusConflict || err == nil {
		t.Fatalf("same id in flight: %d", code)
	}
}

func TestSwitchChatModel_NilStateStore(t *testing.T) {
	ready := newFakeReady()
	ready.callsUntilReady["http://vllm/ready"] = 0
	c := registryController(newFakeUnits(), ready, nil)
	c.mode = ModeChat
	c.SwitchChatModel(altModel)
	if st := waitForNotInProgress(t, c); st.ChatModel != altModel || st.Detail != "" {
		t.Fatalf("%+v", st)
	}
}

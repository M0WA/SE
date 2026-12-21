package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// fakeAdmin is a stateful stand-in for the admin/search endpoints the
// all-models orchestration talks to.
type fakeAdmin struct {
	mu          sync.Mutex
	gpuMode     bool // GET /vision/api/mode: 200 vs 404
	activeCode  int  // GET active-model status override (0 = normal)
	defaultName string
	rows        []adminChatModel
	activeID    string
	inProgress  int // remaining polls that still report in_progress
	target      string
	lastError   string
	failIDs     map[string]bool // PUT of these ids is a 502 and leaves the old id
	chatCode    int             // POST /chat status (0 = 200)
	puts        []string        // every PUT model_id, in order
	loginFails  bool
}

func (f *fakeAdmin) upstreamOf(id string) (string, bool) {
	if id == "" {
		return f.defaultName, true
	}
	for _, r := range f.rows {
		if r.ID == id {
			return r.Model, true
		}
	}
	return "", false
}

func (f *fakeAdmin) statusBody() map[string]any {
	serving, _ := f.upstreamOf(f.activeID)
	inProgress := f.inProgress > 0
	body := map[string]any{
		"active_model_id": f.activeID, "default_model": f.defaultName, "serving_model": serving,
		"in_progress": inProgress, "last_error": f.lastError,
	}
	if inProgress {
		body["target_model_id"] = f.target
	}
	return body
}

func (f *fakeAdmin) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/vision/api/mode", func(w http.ResponseWriter, r *http.Request) {
		if !f.gpuMode {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"in_progress": false})
	})
	mux.HandleFunc(pathAdminChatModels, func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(f.rows)
	})
	mux.HandleFunc(pathAdminActiveModel, func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.activeCode != 0 {
			http.Error(w, "x", f.activeCode)
			return
		}
		if r.Method == http.MethodGet {
			if f.inProgress > 0 {
				f.inProgress--
				if f.inProgress == 0 {
					f.activeID = f.target
				}
			}
			_ = json.NewEncoder(w).Encode(f.statusBody())
			return
		}
		var req struct {
			ModelID string `json:"model_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.puts = append(f.puts, req.ModelID)
		if _, ok := f.upstreamOf(req.ModelID); !ok {
			http.Error(w, "unknown", http.StatusBadRequest)
			return
		}
		if req.ModelID == f.activeID {
			_ = json.NewEncoder(w).Encode(f.statusBody())
			return
		}
		if f.failIDs[req.ModelID] {
			f.lastError = "load failed"
			http.Error(w, "switch failed", http.StatusBadGateway)
			return
		}
		f.lastError = ""
		f.target, f.inProgress = req.ModelID, 2
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(f.statusBody())
	})
	mux.HandleFunc("/chat", func(w http.ResponseWriter, r *http.Request) {
		if f.chatCode != 0 {
			http.Error(w, "x", f.chatCode)
			return
		}
		_, _ = w.Write([]byte(`{"answer":"PONG"}`))
	})
	mux.HandleFunc(pathAdminChatModels+"/", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "guarded", http.StatusConflict)
	})
	return mux
}

func newFake(t *testing.T, f *fakeAdmin) *client {
	t.Helper()
	oldTimeout, oldPoll := activeModelWaitTimeout, activeModelPollInterval
	activeModelWaitTimeout, activeModelPollInterval = 2*time.Second, time.Millisecond
	t.Cleanup(func() { activeModelWaitTimeout, activeModelPollInterval = oldTimeout, oldPoll })
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	return &client{base: srv.URL, host: "fake", http: srv.Client()}
}

func standardFake() *fakeAdmin {
	return &fakeAdmin{
		gpuMode: true, defaultName: "default-upstream", activeID: "",
		rows: []adminChatModel{
			{ID: "b", Name: "Second", Model: "second-upstream", Enabled: true, Position: 20},
			{ID: "off", Name: "Disabled", Model: "off-upstream", Enabled: false, Position: 5},
			{ID: "a", Name: "First", Model: "first-upstream", Enabled: true, Position: 10},
			{ID: "dup", Name: "Dup of default", Model: "default-upstream", Enabled: true, Position: 15},
		},
	}
}

func labels(ts []modelTarget) []string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = t.Label
	}
	return out
}

func TestDiscoverModelsOrdersDefaultFirstThenEnabledByPosition(t *testing.T) {
	f := standardFake()
	f.activeID = "a"
	plan, err := newFake(t, f).discoverModels(true)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Switching || plan.OriginalID != "a" {
		t.Fatalf("plan = %+v", plan)
	}
	got := strings.Join(labels(plan.Targets), "|")
	want := "Default (default-upstream)|First|Second"
	if got != want {
		t.Fatalf("targets = %q, want %q (disabled and same-upstream rows skipped)", got, want)
	}
	if plan.Targets[0].ID != "" || plan.Targets[1].ID != "a" || plan.Targets[2].Upstream != "second-upstream" {
		t.Fatalf("targets = %+v", plan.Targets)
	}
	if s := plan.summary(); !strings.Contains(s, "3 chat model(s)") || !strings.Contains(s, "(First)") {
		t.Fatalf("summary = %q", s)
	}
}

func TestDiscoverModelsWaitsOutARunningSwitch(t *testing.T) {
	f := standardFake()
	f.inProgress, f.target = 2, "b"
	plan, err := newFake(t, f).discoverModels(true)
	if err != nil {
		t.Fatal(err)
	}
	if plan.OriginalID != "b" {
		t.Fatalf("OriginalID = %q, want the settled id b", plan.OriginalID)
	}
}

func TestDiscoverModelsFallbacks(t *testing.T) {
	t.Run("all-models=false makes no request", func(t *testing.T) {
		c := &client{base: "http://127.0.0.1:1", http: &http.Client{}}
		plan, err := c.discoverModels(false)
		if err != nil || plan.Switching || !strings.Contains(plan.summary(), "single run") {
			t.Fatalf("plan = %+v, err = %v", plan, err)
		}
	})
	t.Run("GPU mode disabled (404)", func(t *testing.T) {
		f := standardFake()
		f.gpuMode = false
		plan, err := newFake(t, f).discoverModels(true)
		if err != nil || plan.Switching || !strings.Contains(plan.Note, "GPU mode is not enabled") {
			t.Fatalf("plan = %+v, err = %v", plan, err)
		}
	})
	for _, code := range []int{http.StatusNotFound, http.StatusServiceUnavailable} {
		f := standardFake()
		f.activeCode = code
		plan, err := newFake(t, f).discoverModels(true)
		if err != nil || plan.Switching || !strings.Contains(plan.Note, "not available") {
			t.Fatalf("code %d: plan = %+v, err = %v", code, plan, err)
		}
	}
	t.Run("unexpected status is an error plus a single-run plan", func(t *testing.T) {
		f := standardFake()
		f.activeCode = http.StatusInternalServerError
		plan, err := newFake(t, f).discoverModels(true)
		if err == nil || plan.Switching {
			t.Fatalf("plan = %+v, err = %v", plan, err)
		}
	})
	t.Run("no models at all", func(t *testing.T) {
		f := standardFake()
		f.defaultName, f.rows = "", nil
		plan, err := newFake(t, f).discoverModels(true)
		if err != nil || plan.Switching || !strings.Contains(plan.Note, "no chat models") {
			t.Fatalf("plan = %+v, err = %v", plan, err)
		}
	})
	t.Run("unreachable host", func(t *testing.T) {
		c := &client{base: "http://127.0.0.1:1", http: &http.Client{Timeout: time.Second}}
		if plan, err := c.discoverModels(true); err == nil || plan.Switching {
			t.Fatalf("plan = %+v, err = %v", plan, err)
		}
	})
}

func TestLabelChecks(t *testing.T) {
	in := []check{{"mcp-web tool: web_fetch", nil}}
	got := labelChecks("Qwen3.6 27B Heretic", in)
	if got[0].name != "[Qwen3.6 27B Heretic] mcp-web tool: web_fetch" {
		t.Fatalf("name = %q", got[0].name)
	}
	if in[0].name != "mcp-web tool: web_fetch" {
		t.Fatal("input slice must not be modified")
	}
	if same := labelChecks("", in); same[0].name != in[0].name {
		t.Fatalf("empty label must keep names, got %q", same[0].name)
	}
	if modelLabel(adminChatModel{Name: "N", Model: "m"}) != "N" || modelLabel(adminChatModel{Model: "m"}) != "m" {
		t.Fatal("modelLabel must prefer the name, fall back to the upstream id")
	}
}

func okLogin() error { return nil }

func TestRunForModelsVisitsEveryModelAndRestoresTheOriginal(t *testing.T) {
	f := standardFake()
	f.activeID = "b"
	c := newFake(t, f)
	plan, err := c.discoverModels(true)
	if err != nil {
		t.Fatal(err)
	}
	var visited []string
	total := c.runForModels(plan, okLogin, func(label string) tally {
		visited = append(visited, label)
		return tally{passed: 2}
	})
	if got := strings.Join(visited, "|"); got != "Default (default-upstream)|First|Second" {
		t.Fatalf("visited = %q", got)
	}
	// 3 x (activate + per-model 2) + 2 row-guard checks + 1 restore.
	if total.failed != 0 || total.passed != 3+6+2+1 {
		t.Fatalf("total = %+v", total)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.activeID != "b" || f.inProgress != 0 {
		t.Fatalf("original model not restored: active %q, in progress %d", f.activeID, f.inProgress)
	}
	if last := f.puts[len(f.puts)-1]; last != "b" {
		t.Fatalf("last PUT = %q, want the restore of b (puts %v)", last, f.puts)
	}
}

func TestRunForModelsFailedSwitchCountsOnceAndContinues(t *testing.T) {
	f := standardFake()
	f.failIDs = map[string]bool{"a": true}
	c := newFake(t, f)
	plan, _ := c.discoverModels(true)
	var visited []string
	total := c.runForModels(plan, okLogin, func(label string) tally {
		visited = append(visited, label)
		return tally{passed: 1}
	})
	if got := strings.Join(visited, "|"); got != "Default (default-upstream)|Second" {
		t.Fatalf("visited = %q, the failed model must be skipped and the loop must go on", got)
	}
	if total.failed != 1 {
		t.Fatalf("total = %+v, want exactly one failure", total)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.activeID != "" {
		t.Fatalf("active = %q, want the original default restored", f.activeID)
	}
}

func TestRunForModelsRestoresAfterAPanic(t *testing.T) {
	f := standardFake()
	c := newFake(t, f)
	plan, _ := c.discoverModels(true)
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected the panic to propagate")
			}
		}()
		c.runForModels(plan, okLogin, func(label string) tally {
			if label == "First" {
				panic("boom")
			}
			return tally{}
		})
	}()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.activeID != "" || f.inProgress != 0 {
		t.Fatalf("not restored after a panic: active %q, in progress %d", f.activeID, f.inProgress)
	}
}

func TestRunForModelsReportsAFailedRestore(t *testing.T) {
	f := standardFake()
	f.activeID = "a"
	c := newFake(t, f)
	plan, _ := c.discoverModels(true)
	// The original row disappears mid-run, so restoring it is rejected.
	total := c.runForModels(plan, okLogin, func(label string) tally {
		f.mu.Lock()
		f.rows = f.rows[:1]
		f.mu.Unlock()
		return tally{}
	})
	if total.failed == 0 {
		t.Fatalf("total = %+v, want the failed restore counted", total)
	}
}

func TestRunForModelsLoginFailureFailsEachModelAndRestore(t *testing.T) {
	f := standardFake()
	c := newFake(t, f)
	plan, _ := c.discoverModels(true)
	called := false
	total := c.runForModels(plan, func() error { return http.ErrNoCookie }, func(string) tally {
		called = true
		return tally{}
	})
	if called || total.failed != len(plan.Targets)+1 {
		t.Fatalf("called %v, total %+v", called, total)
	}
}

func TestRunForModelsSingleRunNeverSwitches(t *testing.T) {
	f := standardFake()
	c := newFake(t, f)
	var labelSeen = "unset"
	total := c.runForModels(modelPlan{Note: "x"}, okLogin, func(label string) tally {
		labelSeen = label
		return tally{passed: 1}
	})
	if labelSeen != "" || total.passed != 1 || len(f.puts) != 0 {
		t.Fatalf("label %q, total %+v, puts %v", labelSeen, total, f.puts)
	}
}

func TestActivateModelVerifications(t *testing.T) {
	t.Run("chat never served again", func(t *testing.T) {
		f := standardFake()
		f.chatCode = http.StatusBadRequest
		c := newFake(t, f)
		err := c.activateModel(modelTarget{ID: "a", Label: "First", Upstream: "first-upstream"}, okLogin)
		if err == nil || !strings.Contains(err.Error(), "chat after activating") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("wrong serving model", func(t *testing.T) {
		f := standardFake()
		c := newFake(t, f)
		err := c.activateModel(modelTarget{ID: "a", Label: "First", Upstream: "something-else"}, okLogin)
		if err == nil || !strings.Contains(err.Error(), "expected the GPU host to serve") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestCheckActiveRowGuarded(t *testing.T) {
	c := newFake(t, standardFake())
	if err := c.checkActiveRowGuarded("a")(); err != nil {
		t.Fatal(err)
	}
}

func TestTallyAndSum(t *testing.T) {
	var a tally
	a.add(tally{1, 2, 3})
	a.add(tally{1, 1, 1})
	if a.sum() != 9 || a.failed != 3 {
		t.Fatalf("a = %+v", a)
	}
}

func TestRunForModelsRestoresOnASignal(t *testing.T) {
	for _, tc := range []struct {
		name     string
		original string
		wantCode int
	}{{"ok", "", 130}, {"failed restore", "gone", 1}} {
		t.Run(tc.name, func(t *testing.T) {
			f := standardFake()
			c := newFake(t, f)
			plan, _ := c.discoverModels(true)
			plan.OriginalID = tc.original
			codes := make(chan int, 1)
			old := exitFunc
			exitFunc = func(code int) { codes <- code }
			t.Cleanup(func() { exitFunc = old })
			release := make(chan struct{})
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				c.runForModels(plan, okLogin, func(label string) tally {
					if label == "First" {
						_ = syscall.Kill(syscall.Getpid(), syscall.SIGINT)
						select {
						case code := <-codes:
							codes <- code
						case <-time.After(5 * time.Second):
						}
						close(release)
					}
					return tally{}
				})
			}()
			select {
			case code := <-codes:
				if code != tc.wantCode {
					t.Fatalf("exit code = %d, want %d", code, tc.wantCode)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("signal did not trigger the restore and exit")
			}
			<-release
			<-finished
			if tc.original == "" {
				f.mu.Lock()
				defer f.mu.Unlock()
				if f.activeID != "" {
					t.Fatalf("active = %q, want the original restored by the signal handler", f.activeID)
				}
			}
		})
	}
}

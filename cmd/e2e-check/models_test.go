package main

import (
	"encoding/json"
	"fmt"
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
	failIDs     map[string]bool  // PUT of these ids is a 502 and leaves the old id
	chatCode    int              // POST /chat status (0 = 200)
	puts        []string         // every PUT model_id, in order
	patchBodies []map[string]any // every PATCH body sent to a chat-models row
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

func (f *fakeAdmin) handleVisionMode(w http.ResponseWriter, r *http.Request) {
	if !f.gpuMode {
		http.NotFound(w, r)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"in_progress": false})
}

func (f *fakeAdmin) handleChatModelsList(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = json.NewEncoder(w).Encode(f.rows)
}

// pollActiveModel advances a running switch by one poll, settling it (moving
// activeID to target) once the simulated in-progress countdown reaches zero.
func (f *fakeAdmin) pollActiveModel() {
	if f.inProgress > 0 {
		f.inProgress--
		if f.inProgress == 0 {
			f.activeID = f.target
		}
	}
}

// putActiveModel handles a PUT to the active-model endpoint: it rejects an
// unknown model id, no-ops on the model already active, honors a configured
// failure, and otherwise starts a simulated switch.
func (f *fakeAdmin) putActiveModel(w http.ResponseWriter, r *http.Request) {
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
}

// handleActiveModel is the GET/PUT active-model status endpoint. Extracted
// out of handler(), along with pollActiveModel/putActiveModel, to keep
// handler()'s own cognitive complexity under control.
func (f *fakeAdmin) handleActiveModel(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.activeCode != 0 {
		http.Error(w, "x", f.activeCode)
		return
	}
	if r.Method == http.MethodGet {
		f.pollActiveModel()
		_ = json.NewEncoder(w).Encode(f.statusBody())
		return
	}
	f.putActiveModel(w, r)
}

// handleChat answers POST /chat with 202 + a job, and handleChatJob answers
// GET /chat/jobs/{id} with the finished reply -- the same protocol chatRaw
// follows against the real server. f.chatCode != 0 is a synchronous refusal
// (e.g. 503), which chatRaw passes through untouched.
func (f *fakeAdmin) handleChat(w http.ResponseWriter, r *http.Request) {
	if f.chatCode != 0 {
		http.Error(w, "x", f.chatCode)
		return
	}
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.Write([]byte(`{"job_id":"job1","status":"running"}`))
}

func (f *fakeAdmin) handleChatJob(w http.ResponseWriter, r *http.Request) {
	_, _ = w.Write([]byte(`{"job_id":"job1","status":"done","answer":"PONG"}`))
}

func (f *fakeAdmin) handleChatModelRowGuard(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPatch {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.patchBodies = append(f.patchBodies, body)
		f.mu.Unlock()
	}
	http.Error(w, "guarded", http.StatusConflict)
}

func (f *fakeAdmin) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/vision/api/mode", f.handleVisionMode)
	mux.HandleFunc(pathAdminChatModels, f.handleChatModelsList)
	mux.HandleFunc(pathAdminActiveModel, f.handleActiveModel)
	mux.HandleFunc("/chat", f.handleChat)
	mux.HandleFunc("/chat/jobs/job1", f.handleChatJob)
	mux.HandleFunc(pathAdminChatModels+"/", f.handleChatModelRowGuard)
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
	t.Run("all-models=false makes no request", checkDiscoverModelsAllModelsFalse)
	t.Run("GPU mode disabled (404)", checkDiscoverModelsGPUModeDisabled)
	for _, code := range []int{http.StatusNotFound, http.StatusServiceUnavailable} {
		checkDiscoverModelsUnavailableStatus(t, code)
	}
	t.Run("unexpected status is an error plus a single-run plan", checkDiscoverModelsUnexpectedStatus)
	t.Run("no models at all", checkDiscoverModelsNoModels)
	t.Run("unreachable host", checkDiscoverModelsUnreachableHost)
}

func checkDiscoverModelsAllModelsFalse(t *testing.T) {
	c := &client{base: "http://127.0.0.1:1", http: &http.Client{}}
	plan, err := c.discoverModels(false)
	if err != nil || plan.Switching || !strings.Contains(plan.summary(), "single run") {
		t.Fatalf("plan = %+v, err = %v", plan, err)
	}
}

func checkDiscoverModelsGPUModeDisabled(t *testing.T) {
	f := standardFake()
	f.gpuMode = false
	plan, err := newFake(t, f).discoverModels(true)
	if err != nil || plan.Switching || !strings.Contains(plan.Note, "GPU mode is not enabled") {
		t.Fatalf("plan = %+v, err = %v", plan, err)
	}
}

// checkDiscoverModelsUnavailableStatus runs discoverModels against a fake
// that answers active-model status with the given HTTP code, expecting a
// graceful "not available" single-run plan. Extracted, along with its
// sibling checkDiscoverModels* helpers, to keep TestDiscoverModelsFallbacks
// under the cognitive-complexity limit.
func checkDiscoverModelsUnavailableStatus(t *testing.T, code int) {
	t.Helper()
	f := standardFake()
	f.activeCode = code
	plan, err := newFake(t, f).discoverModels(true)
	if err != nil || plan.Switching || !strings.Contains(plan.Note, "not available") {
		t.Fatalf("code %d: plan = %+v, err = %v", code, plan, err)
	}
}

func checkDiscoverModelsUnexpectedStatus(t *testing.T) {
	f := standardFake()
	f.activeCode = http.StatusInternalServerError
	plan, err := newFake(t, f).discoverModels(true)
	if err == nil || plan.Switching {
		t.Fatalf("plan = %+v, err = %v", plan, err)
	}
}

func checkDiscoverModelsNoModels(t *testing.T) {
	f := standardFake()
	f.defaultName, f.rows = "", nil
	plan, err := newFake(t, f).discoverModels(true)
	if err != nil || plan.Switching || !strings.Contains(plan.Note, "no chat models") {
		t.Fatalf("plan = %+v, err = %v", plan, err)
	}
}

func checkDiscoverModelsUnreachableHost(t *testing.T) {
	c := &client{base: "http://127.0.0.1:1", http: &http.Client{Timeout: time.Second}}
	if plan, err := c.discoverModels(true); err == nil || plan.Switching {
		t.Fatalf("plan = %+v, err = %v", plan, err)
	}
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
	f := standardFake()
	f.rows[2].MaxContextTokens, f.rows[2].Temperature = 24576, pf(0)
	c = newFake(t, f)
	if err := c.checkActiveRowGuarded("a")(); err != nil {
		t.Fatal(err)
	}
	// PATCH is a full replace: the disable attempt must carry the row's own settings, null sampling as null.
	if len(f.patchBodies) != 1 {
		t.Fatalf("patch bodies = %v", f.patchBodies)
	}
	b := f.patchBodies[0]
	if b["enabled"] != false || b["max_context_tokens"] != float64(24576) || b["temperature"] != float64(0) {
		t.Fatalf("body = %v", b)
	}
	if v, ok := b["top_p"]; !ok || v != nil {
		t.Fatalf("top_p must be sent as null, got %v (present %v)", v, ok)
	}
}

func TestChatModelRequestBodyAndSettingsEquality(t *testing.T) {
	a := adminChatModel{Name: "n", Model: "m", MaxContextTokens: 5, Temperature: pf(0), TopK: pi(0)}
	b := a
	if !sameChatModelSettings(a, b) {
		t.Fatal("identical settings must compare equal")
	}
	b.Temperature = nil
	if sameChatModelSettings(a, b) {
		t.Fatal("0 temperature and null temperature are different")
	}
	b = a
	b.TopK = pi(1)
	if sameChatModelSettings(a, b) {
		t.Fatal("different top_k")
	}
	b = a
	b.SystemPromptAddition = "x"
	if sameChatModelSettings(a, b) {
		t.Fatal("different addition")
	}
	body := a.requestBody()
	if len(body) != 12 {
		t.Fatalf("body has %d keys: %v", len(body), body)
	}
	raw, _ := json.Marshal(body)
	if !strings.Contains(string(raw), `"top_p":null`) || !strings.Contains(string(raw), `"temperature":0`) {
		t.Fatalf("body json = %s", raw)
	}
}

func jsonServer(t *testing.T, path string, status int, body string) *client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &client{base: srv.URL, host: "fake", http: srv.Client()}
}

func TestCheckAdminChatEndpointSettings(t *testing.T) {
	ok := `{"max_context_tokens":24576,"completion_timeout_seconds":240,"temperature":null,"top_p":0.9,"top_k":0,"max_output_tokens":null,"thinking_supported":true,"thinking_default":false}`
	for _, tc := range []struct {
		name, body string
		status     int
		want       string
	}{
		{"ok", ok, 200, ""},
		{"status", ok, 500, "expected 200"},
		{"missing timeout", `{"max_context_tokens":1,"temperature":null,"top_p":null,"top_k":null,"max_output_tokens":null}`, 200, "no \"completion_timeout_seconds\""},
		{"null timeout", `{"max_context_tokens":1,"completion_timeout_seconds":null,"temperature":null,"top_p":null,"top_k":null,"max_output_tokens":null}`, 200, "must be a number, got null"},
		{"string sampling", `{"max_context_tokens":1,"completion_timeout_seconds":1,"temperature":"hot","top_p":null,"top_k":null,"max_output_tokens":null}`, 200, "number or null"},
		{"missing thinking key", `{"max_context_tokens":1,"completion_timeout_seconds":1,"temperature":null,"top_p":null,"top_k":null,"max_output_tokens":null}`, 200, "no \"thinking_supported\""},
		{"non-boolean thinking", `{"max_context_tokens":1,"completion_timeout_seconds":1,"temperature":null,"top_p":null,"top_k":null,"max_output_tokens":null,"thinking_supported":"yes","thinking_default":false}`, 200, "must be a boolean"},
		{"not json", `x`, 200, "invalid character"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := jsonServer(t, pathAdminChatEndpoint, tc.status, tc.body).checkAdminChatEndpointSettings()
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestCheckPublicChatNoModelSettings(t *testing.T) {
	usage := `"token_usage":{"global_prompt_tokens":1,"user_prompt_tokens":0,"agent_prompt_tokens":0,"tool_prompt_tokens":0,"history_tokens":2,"max_context_tokens":24576}`
	for _, tc := range []struct {
		name, body string
		want       string
	}{
		{"ok", `{"answer":"PONG",` + usage + `}`, ""},
		{"top-level leak", `{"answer":"PONG","temperature":0.5,` + usage + `}`, "must not carry \"temperature\""},
		{"no usage", `{"answer":"PONG"}`, "token_usage missing"},
		{"usage leak", `{"answer":"PONG","token_usage":{"global_prompt_tokens":1,"system_prompt_addition":"x"}}`, "unexpected key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := jsonServer(t, "/chat", 200, tc.body).checkPublicChatNoModelSettings()
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// settingsFake is an admin API stand-in for the chat-model CRUD/validation checks: it validates like the
// real server (the same 400 messages) and stores rows in memory.
// validateChatModelSettings applies settingsFake's validation rules (the
// same bounds the real admin server enforces) to a chat-model request body,
// returning the 400 message for the first rule violated, or "" if none.
// Extracted out of settingsFake to keep its own cognitive complexity under
// control.
func validateChatModelSettings(b map[string]any) string {
	num := func(k string) (float64, bool) { v, ok := b[k].(float64); return v, ok }
	if v, ok := num("max_context_tokens"); ok && v < 0 {
		return "max_context_tokens must not be negative"
	}
	if v, ok := num("completion_timeout_seconds"); ok && v < 0 {
		return "completion_timeout_seconds must not be negative"
	}
	if v, ok := num("completion_timeout_seconds"); ok && v > 1800 {
		return "completion_timeout_seconds must not exceed 1800"
	}
	if v, ok := num("temperature"); ok && (v < 0 || v > 2) {
		return "temperature must be between 0 and 2"
	}
	if v, ok := num("top_p"); ok && (v <= 0 || v > 1) {
		return "top_p must be greater than 0 and at most 1"
	}
	if v, ok := num("top_k"); ok && v < 0 {
		return "top_k must not be negative"
	}
	if v, ok := num("max_output_tokens"); ok && v <= 0 {
		return "max_output_tokens must be greater than 0"
	}
	if s, _ := b["system_prompt_addition"].(string); len(s) > 20000 {
		return "system_prompt_addition too long"
	}
	return ""
}

// settingsFakeState backs settingsFake's http.Handler: it holds the
// in-memory chat-model rows and validation toggle each handler method
// needs, so the endpoint handlers can be named methods instead of closures
// nested inside settingsFake itself (also extracted to keep settingsFake's
// own cognitive complexity under control).
type settingsFakeState struct {
	mu          sync.Mutex
	rows        map[string]adminChatModel
	n           int
	endpoint    map[string]any
	leakInvalid bool
}

func (s *settingsFakeState) handleChatEndpoint(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Method == http.MethodGet {
		_ = json.NewEncoder(w).Encode(s.endpoint)
		return
	}
	var b map[string]any
	_ = json.NewDecoder(r.Body).Decode(&b)
	if msg := validateChatModelSettings(b); msg != "" {
		http.Error(w, msg, http.StatusBadRequest)
		return
	}
	_ = json.NewEncoder(w).Encode(s.endpoint)
}

func (s *settingsFakeState) handleChatModels(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Method == http.MethodGet {
		list := []adminChatModel{}
		for _, m := range s.rows {
			list = append(list, m)
		}
		_ = json.NewEncoder(w).Encode(list)
		return
	}
	var b map[string]any
	_ = json.NewDecoder(r.Body).Decode(&b)
	raw, _ := json.Marshal(b)
	var m adminChatModel
	_ = json.Unmarshal(raw, &m)
	for _, o := range s.rows {
		if o.Model == m.Model {
			http.Error(w, "duplicate", http.StatusBadRequest)
			return
		}
	}
	if msg := validateChatModelSettings(b); msg != "" && !s.leakInvalid {
		http.Error(w, msg, http.StatusBadRequest)
		return
	}
	s.n++
	m.ID = fmt.Sprintf("row%d", s.n)
	s.rows[m.ID] = m
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(m)
}

func (s *settingsFakeState) handleChatModelRow(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := strings.TrimPrefix(r.URL.Path, pathAdminChatModels+"/")
	if _, ok := s.rows[id]; !ok {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodDelete {
		delete(s.rows, id)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var m adminChatModel
	_ = json.NewDecoder(r.Body).Decode(&m)
	m.ID = id
	s.rows[id] = m
	_ = json.NewEncoder(w).Encode(m)
}

func settingsFake(t *testing.T, leakInvalid bool) *client {
	t.Helper()
	state := &settingsFakeState{
		rows:        map[string]adminChatModel{},
		leakInvalid: leakInvalid,
		endpoint:    map[string]any{"model": "up", "max_context_tokens": 100, "completion_timeout_seconds": 5, "temperature": nil, "top_p": nil, "top_k": nil, "max_output_tokens": nil, "thinking_supported": false, "thinking_default": false},
	}
	mux := http.NewServeMux()
	mux.HandleFunc(pathAdminChatEndpoint, state.handleChatEndpoint)
	mux.HandleFunc(pathAdminChatModels, state.handleChatModels)
	mux.HandleFunc(pathAdminChatModels+"/", state.handleChatModelRow)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &client{base: srv.URL, host: "fake", http: srv.Client()}
}

func TestCheckAdminChatModelCRUDRoundTripsSettings(t *testing.T) {
	if err := settingsFake(t, false).checkAdminChatModelCRUD(); err != nil {
		t.Fatal(err)
	}
}

func TestCheckAdminChatModelSettingsValidation(t *testing.T) {
	if err := settingsFake(t, false).checkAdminChatModelSettingsValidation(); err != nil {
		t.Fatal(err)
	}
	// A server that accepts an out-of-range row is a failure, and the stray row is cleaned up.
	if err := settingsFake(t, true).checkAdminChatModelSettingsValidation(); err == nil || !strings.Contains(err.Error(), "expected 400") {
		t.Fatalf("err = %v", err)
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
		t.Run(tc.name, func(t *testing.T) { checkRunForModelsRestoresOnASignal(t, tc.original, tc.wantCode) })
	}
}

// checkRunForModelsRestoresOnASignal drives one TestRunForModelsRestoresOnASignal
// case: it starts runForModels in the background, sends SIGINT mid-run, and
// verifies the process exits with wantCode and (when the restore succeeds)
// that the original model id is restored. Extracted to keep the table test
// itself under the cognitive-complexity limit.
func checkRunForModelsRestoresOnASignal(t *testing.T, original string, wantCode int) {
	t.Helper()
	f := standardFake()
	c := newFake(t, f)
	plan, _ := c.discoverModels(true)
	plan.OriginalID = original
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
		if code != wantCode {
			t.Fatalf("exit code = %d, want %d", code, wantCode)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("signal did not trigger the restore and exit")
	}
	<-release
	<-finished
	if original == "" {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.activeID != "" {
			t.Fatalf("active = %q, want the original restored by the signal handler", f.activeID)
		}
	}
}

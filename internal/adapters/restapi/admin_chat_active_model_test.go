package restapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"searchengine/internal/adapters/restapi"
	"searchengine/internal/application"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// fakeActiveChatModelStore is a mutex-guarded ports.ActiveChatModelStore.
type fakeActiveChatModelStore struct {
	mu     sync.Mutex
	rec    domain.ActiveChatModel
	getErr error
	setErr error
}

func (f *fakeActiveChatModelStore) GetActiveChatModel(context.Context) (domain.ActiveChatModel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rec, f.getErr
}

func (f *fakeActiveChatModelStore) SetActiveChatModel(_ context.Context, a domain.ActiveChatModel) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.setErr != nil {
		return f.setErr
	}
	f.rec = a
	return nil
}

func (f *fakeActiveChatModelStore) get() domain.ActiveChatModel {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rec
}

// activeGPUController is a race-safe GPU controller whose chat-model read is
// swappable; it embeds the package's fakeGPUModeController for the rest.
type activeGPUController struct {
	*fakeGPUModeController
	mu     sync.Mutex
	read   func(call int) domain.GPUModeStatus
	calls  int
	setSt  domain.GPUModeStatus
	setErr error
}

func (c *activeGPUController) ChatModel(context.Context, domain.GPUModeSettings) (domain.GPUModeStatus, error) {
	c.mu.Lock()
	c.calls++
	n, fn := c.calls, c.read
	c.mu.Unlock()
	return fn(n), nil
}

func (c *activeGPUController) SetChatModel(context.Context, domain.GPUModeSettings, string) (domain.GPUModeStatus, error) {
	return c.setSt, c.setErr
}

func (c *activeGPUController) setRead(fn func(int) domain.GPUModeStatus) {
	c.mu.Lock()
	c.read = fn
	c.mu.Unlock()
}

func gpuSt(model string, mode domain.GPUMode, inProgress bool, detail string) domain.GPUModeStatus {
	return domain.GPUModeStatus{Mode: mode, InProgress: inProgress, ChatModel: model, Detail: detail}
}

const activeChatModelPath = "/admin/api/chat-active-model"

type activeModelFixture struct {
	h      *restapi.Handler
	cookie *http.Cookie
	store  *fakeActiveChatModelStore
	models *fakeChatModelStore
	gpu    *fakeGPUModeStore
	ctl    *activeGPUController
	svc    *application.ActiveChatModelService
}

func newActiveModelFixture(t *testing.T) *activeModelFixture {
	t.Helper()
	f := &activeModelFixture{
		store: &fakeActiveChatModelStore{},
		// dflt is the IsDefault row -- the former singleton ChatEndpoint's
		// Model "dflt", now just another row (see domain.ChatModel's own
		// doc comment); fast/off are the former allow-list rows.
		models: &fakeChatModelStore{models: []domain.ChatModel{
			{ID: "dflt", Name: "Default", Model: "dflt", Enabled: true, IsDefault: true},
			{ID: "fast", Name: "Fast", Model: "fast-up", Enabled: true},
			{ID: "off", Name: "Off", Model: "off-up", Enabled: false},
		}},
		gpu: &fakeGPUModeStore{settings: domain.GPUModeSettings{Enabled: true, ControlBaseURL: "http://gpu"}},
		ctl: &activeGPUController{
			fakeGPUModeController: &fakeGPUModeController{},
			read:                  func(int) domain.GPUModeStatus { return gpuSt("dflt", domain.GPUModeChat, false, "") },
			setSt:                 gpuSt("dflt", domain.GPUModeChat, true, "switching"),
		},
	}
	f.svc = application.NewActiveChatModelService(f.store, f.models, f.gpu, f.ctl)
	f.h, f.cookie = adminAuthedHandlerFromConfig(t, restapi.Config{
		Admin: &fakeAdminRepo{}, Debug: &fakeDebugSearch{}, ChatModels: f.models, ActiveChatModel: f.svc,
	})
	return f
}

func (f *activeModelFixture) do(method string, body interface{}) *httptest.ResponseRecorder {
	return adminChatModelsDo(f.h, f.cookie, method, activeChatModelPath, body)
}

type activeModelResp struct {
	ActiveModelID string `json:"active_model_id"`
	ActiveModel   string `json:"active_model"`
	DefaultModel  string `json:"default_model"`
	ServingModel  string `json:"serving_model"`
	InProgress    bool   `json:"in_progress"`
	TargetModelID string `json:"target_model_id"`
	TargetModel   string `json:"target_model"`
	Since         string `json:"since"`
	Detail        string `json:"detail"`
	LastError     string `json:"last_error"`
	LastErrorAt   string `json:"last_error_at"`
}

func decodeActive(t *testing.T, rec *httptest.ResponseRecorder) activeModelResp {
	t.Helper()
	var r activeModelResp
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		t.Fatalf("bad JSON %q: %v", rec.Body.String(), err)
	}
	return r
}

func TestAdminChatActiveModel_Auth(t *testing.T) {
	f := newActiveModelFixture(t)
	// Anonymous: 401. A plain user's session: 403.
	anon := httptest.NewRecorder()
	f.h.RoutesAdmin().ServeHTTP(anon, httptest.NewRequest(http.MethodGet, activeChatModelPath, nil))
	if anon.Code != http.StatusUnauthorized {
		t.Errorf("anonymous: expected 401, got %d", anon.Code)
	}
	userStore := &fakeUserStore{users: []domain.User{{ID: "u1", Username: "alice", PasswordHash: testUserPasswordHash}}}
	h := restapi.New(restapi.Config{Users: userStore, ActiveChatModel: f.svc})
	body, _ := json.Marshal(map[string]string{"username": "alice", "password": testUserPassword})
	login := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(login, httptest.NewRequest(http.MethodPost, "/login", bytes.NewReader(body)))
	req := httptest.NewRequest(http.MethodPut, activeChatModelPath, strings.NewReader(`{"model_id":"fast"}`))
	req.AddCookie(login.Result().Cookies()[0])
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("plain user: expected 403, got %d", rec.Code)
	}
	if f.store.get().ModelID != "" {
		t.Error("a forbidden request must not change the active model")
	}
}

func TestAdminChatActiveModel_NotConfiguredAndMethod(t *testing.T) {
	h, cookie := adminChatModelsHandler(t, nil)
	rec := adminChatModelsDo(h, cookie, http.MethodGet, activeChatModelPath, nil)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "chat active model not configured") {
		t.Errorf("expected 503, got %d %s", rec.Code, rec.Body.String())
	}
	f := newActiveModelFixture(t)
	for _, m := range []string{http.MethodPost, http.MethodDelete, http.MethodPatch} {
		if rec := f.do(m, nil); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s: expected 405, got %d", m, rec.Code)
		}
	}
}

func TestAdminChatActiveModel_GetShape(t *testing.T) {
	f := newActiveModelFixture(t)
	f.store.rec = domain.ActiveChatModel{ModelID: "fast", LastError: "earlier", LastErrorAt: time.Now()}
	f.ctl.setRead(func(int) domain.GPUModeStatus { return gpuSt("fast-up", domain.GPUModeChat, false, "") })
	rec := f.do(http.MethodGet, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	got := decodeActive(t, rec)
	if got.ActiveModelID != "fast" || got.ActiveModel != "fast-up" || got.DefaultModel != "dflt" ||
		got.ServingModel != "fast-up" || got.InProgress || got.LastError != "earlier" || got.LastErrorAt == "" || got.Since != "" {
		t.Errorf("unexpected body %s", rec.Body.String())
	}
	f.store.getErr = errors.New("db down")
	if rec := f.do(http.MethodGet, nil); rec.Code != http.StatusInternalServerError {
		t.Errorf("store error: expected 500, got %d", rec.Code)
	}
}

func TestAdminChatActiveModel_PutValidation(t *testing.T) {
	f := newActiveModelFixture(t)
	for name, c := range map[string]struct {
		body interface{}
		want int
	}{
		"bad json":      {`{nope`, http.StatusBadRequest},
		"missing field": {map[string]string{}, http.StatusBadRequest},
		"too long":      {map[string]string{"model_id": strings.Repeat("x", 21)}, http.StatusBadRequest},
		"unknown":       {map[string]string{"model_id": "nope"}, http.StatusBadRequest},
		"disabled":      {map[string]string{"model_id": "off"}, http.StatusBadRequest},
	} {
		if rec := f.do(http.MethodPut, c.body); rec.Code != c.want {
			t.Errorf("%s: expected %d, got %d %s", name, c.want, rec.Code, rec.Body.String())
		}
	}
	if f.store.get().ModelID != "" || !f.store.get().SwitchingSince.IsZero() {
		t.Errorf("a rejected request must not touch the record: %+v", f.store.get())
	}
}

func TestAdminChatActiveModel_PutNoopAndSynchronous200(t *testing.T) {
	f := newActiveModelFixture(t)
	// Same as persisted ("" = default): 200 no-op.
	rec := f.do(http.MethodPut, map[string]string{"model_id": ""})
	if rec.Code != http.StatusOK {
		t.Fatalf("no-op: got %d %s", rec.Code, rec.Body.String())
	}
	// GPU mode off: completes synchronously with 200.
	f.gpu.getErr = ports.ErrGPUModeSettingsNotConfigured
	rec = f.do(http.MethodPut, map[string]string{"model_id": "fast"})
	got := decodeActive(t, rec)
	if rec.Code != http.StatusOK || got.ActiveModelID != "fast" || got.ActiveModel != "fast-up" || got.InProgress {
		t.Errorf("got %d %s", rec.Code, rec.Body.String())
	}
	if f.store.get().ModelID != "fast" {
		t.Errorf("record %+v", f.store.get())
	}
}

func TestAdminChatActiveModel_Put202ThenCompletes(t *testing.T) {
	f := newActiveModelFixture(t)
	f.ctl.setRead(func(call int) domain.GPUModeStatus {
		if call == 1 {
			return gpuSt("dflt", domain.GPUModeChat, false, "")
		}
		return gpuSt("dflt", domain.GPUModeChat, true, "loading fast-up")
	})
	rec := f.do(http.MethodPut, map[string]string{"model_id": "fast"})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d %s", rec.Code, rec.Body.String())
	}
	got := decodeActive(t, rec)
	if !got.InProgress || got.TargetModelID != "fast" || got.TargetModel != "fast-up" || got.ActiveModelID != "" || got.Since == "" {
		t.Errorf("unexpected 202 body %s", rec.Body.String())
	}
	if rec := f.do(http.MethodPut, map[string]string{"model_id": "fast"}); rec.Code != http.StatusConflict {
		t.Errorf("second switch while running: expected 409, got %d %s", rec.Code, rec.Body.String())
	}

	// Poll the status endpoint until the (detached) reload has finished.
	f.ctl.setRead(func(int) domain.GPUModeStatus { return gpuSt("fast-up", domain.GPUModeChat, false, "") })
	deadline := time.Now().Add(30 * time.Second)
	for {
		st := decodeActive(t, f.do(http.MethodGet, nil))
		if !st.InProgress {
			if st.ActiveModelID != "fast" || st.ServingModel != "fast-up" || st.LastError != "" {
				t.Fatalf("finished with unexpected status %+v", st)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("switch did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAdminChatActiveModel_ReloadIsDetachedFromTheRequest(t *testing.T) {
	f := newActiveModelFixture(t)
	f.ctl.setRead(func(call int) domain.GPUModeStatus {
		if call == 1 {
			return gpuSt("dflt", domain.GPUModeChat, false, "")
		}
		return gpuSt("fast-up", domain.GPUModeChat, false, "")
	})
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPut, activeChatModelPath, strings.NewReader(`{"model_id":"fast"}`)).WithContext(ctx)
	req.AddCookie(f.cookie)
	rec := httptest.NewRecorder()
	f.h.RoutesAdmin().ServeHTTP(rec, req)
	cancel() // the admin closes the tab right after the 202
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d %s", rec.Code, rec.Body.String())
	}
	deadline := time.Now().Add(30 * time.Second)
	for f.store.get().ModelID != "fast" {
		if time.Now().After(deadline) {
			t.Fatalf("reload did not complete after the request context was cancelled: %+v", f.store.get())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// assertGPUControlRejectedLeavesNoRecord checks the 502 branch of a failed
// active-model switch: the PUT itself, that no switch record was left
// behind, and that the status endpoint reports the error without appearing
// in progress. Extracted out of TestAdminChatActiveModel_PutFailureStatusCodes
// to keep that test's own cognitive complexity down.
func assertGPUControlRejectedLeavesNoRecord(t *testing.T, f *activeModelFixture) {
	t.Helper()
	f.ctl.setErr = errors.New("boom")
	rec := f.do(http.MethodPut, map[string]string{"model_id": "fast"})
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.store.get(); rec.ModelID != "" || rec.LastError == "" || !rec.SwitchingSince.IsZero() {
		t.Errorf("record %+v", rec)
	}
	if st := decodeActive(t, f.do(http.MethodGet, nil)); st.LastError == "" || st.InProgress {
		t.Errorf("status %+v", st)
	}
}

func TestAdminChatActiveModel_PutFailureStatusCodes(t *testing.T) {
	t.Run("502 gpu-control rejected", func(t *testing.T) {
		assertGPUControlRejectedLeavesNoRecord(t, newActiveModelFixture(t))
	})
	t.Run("409 gpu-control busy", func(t *testing.T) {
		f := newActiveModelFixture(t)
		f.ctl.setErr = ports.ErrGPUModeSwitchConflict
		if rec := f.do(http.MethodPut, map[string]string{"model_id": "fast"}); rec.Code != http.StatusConflict {
			t.Errorf("got %d", rec.Code)
		}
	})
	t.Run("409 fresh marker", func(t *testing.T) {
		f := newActiveModelFixture(t)
		f.store.rec = domain.ActiveChatModel{TargetID: "fast", SwitchingSince: time.Now()}
		if rec := f.do(http.MethodPut, map[string]string{"model_id": "fast"}); rec.Code != http.StatusConflict {
			t.Errorf("got %d", rec.Code)
		}
	})
	t.Run("503 no default chat model configured", func(t *testing.T) {
		f := newActiveModelFixture(t)
		// No row flagged IsDefault -- a genuinely unconfigured instance (see
		// ports.ErrNoDefaultChatModel's own doc comment), the direct
		// replacement for the former ErrChatEndpointNotConfigured.
		f.models.models = []domain.ChatModel{{ID: "fast", Name: "Fast", Model: "fast-up", Enabled: true}}
		if rec := f.do(http.MethodPut, map[string]string{"model_id": "fast"}); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("got %d", rec.Code)
		}
	})
	t.Run("500 store failure", func(t *testing.T) {
		f := newActiveModelFixture(t)
		f.store.getErr = errors.New("db down")
		if rec := f.do(http.MethodPut, map[string]string{"model_id": "fast"}); rec.Code != http.StatusInternalServerError {
			t.Errorf("got %d", rec.Code)
		}
	})
}

func TestAdminChatActiveModel_ErrorBodiesArePlainText(t *testing.T) {
	f := newActiveModelFixture(t)
	rec := f.do(http.MethodPut, map[string]string{"model_id": "nope"})
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("error body must be text/plain for admin.js checkResponse, got %q", ct)
	}
}

// newActiveRowGuardFixture wires an activeModelFixture with two chat-model
// rows ("fast", "other") and active set to the given model ID, for
// TestAdminChatModels_ActiveRowGuard's subtests.
func newActiveRowGuardFixture(t *testing.T, active string) *activeModelFixture {
	t.Helper()
	f := newActiveModelFixture(t)
	f.models.models = []domain.ChatModel{
		{ID: "fast", Name: "Fast", Model: "fast-up", Enabled: true},
		{ID: "other", Name: "Other", Model: "other-up", Enabled: true},
	}
	f.store.rec = domain.ActiveChatModel{ModelID: active}
	return f
}

// patchActiveRowGuardModel sends the PATCH used by
// TestAdminChatModels_ActiveRowGuard's subtests against the given chat-model
// row.
func patchActiveRowGuardModel(f *activeModelFixture, id string, body map[string]interface{}) *httptest.ResponseRecorder {
	return adminChatModelsDo(f.h, f.cookie, http.MethodPatch, chatModelsPath+"/"+id, body)
}

// assertNonActiveRowDeletableAndActivePatchable checks that deleting a
// non-active row succeeds and that a no-op patch of the active row still
// succeeds. Extracted out of TestAdminChatModels_ActiveRowGuard to keep that
// test's own cognitive complexity down.
func assertNonActiveRowDeletableAndActivePatchable(t *testing.T, f *activeModelFixture) {
	t.Helper()
	if rec := adminChatModelsDo(f.h, f.cookie, http.MethodDelete, chatModelsPath+"/other", nil); rec.Code != http.StatusNoContent {
		t.Errorf("got %d", rec.Code)
	}
	if rec := patchActiveRowGuardModel(f, "fast", map[string]interface{}{"name": "Fast", "model": "fast-up", "enabled": true}); rec.Code != http.StatusOK {
		t.Errorf("no-change patch of the active row: got %d", rec.Code)
	}
}

// assertStoreFailureIs500 checks that a store read failure surfaces as 500
// for both the delete and patch active-row guards. Extracted out of
// TestAdminChatModels_ActiveRowGuard to keep that test's own cognitive
// complexity down.
func assertStoreFailureIs500(t *testing.T, f *activeModelFixture) {
	t.Helper()
	f.store.getErr = errors.New("db down")
	if rec := adminChatModelsDo(f.h, f.cookie, http.MethodDelete, chatModelsPath+"/fast", nil); rec.Code != http.StatusInternalServerError {
		t.Errorf("delete: got %d", rec.Code)
	}
	if rec := patchActiveRowGuardModel(f, "fast", map[string]interface{}{"name": "x", "model": "fast-up"}); rec.Code != http.StatusInternalServerError {
		t.Errorf("patch: got %d", rec.Code)
	}
}

func TestAdminChatModels_ActiveRowGuard(t *testing.T) {
	newFixture := newActiveRowGuardFixture
	patch := patchActiveRowGuardModel
	t.Run("delete active", func(t *testing.T) {
		f := newFixture(t, "fast")
		rec := adminChatModelsDo(f.h, f.cookie, http.MethodDelete, chatModelsPath+"/fast", nil)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "active model") {
			t.Errorf("got %d %s", rec.Code, rec.Body.String())
		}
		if len(f.models.models) != 2 {
			t.Error("the row must survive")
		}
	})
	t.Run("delete target of a running switch", func(t *testing.T) {
		f := newFixture(t, "")
		f.store.rec = domain.ActiveChatModel{TargetID: "other", SwitchingSince: time.Now()}
		if rec := adminChatModelsDo(f.h, f.cookie, http.MethodDelete, chatModelsPath+"/other", nil); rec.Code != http.StatusConflict {
			t.Errorf("got %d", rec.Code)
		}
	})
	t.Run("stale marker target is deletable", func(t *testing.T) {
		f := newFixture(t, "")
		f.store.rec = domain.ActiveChatModel{TargetID: "other", SwitchingSince: time.Now().Add(-2 * domain.ActiveChatModelSwitchStale)}
		if rec := adminChatModelsDo(f.h, f.cookie, http.MethodDelete, chatModelsPath+"/other", nil); rec.Code != http.StatusNoContent {
			t.Errorf("got %d", rec.Code)
		}
	})
	t.Run("non-active row unaffected", func(t *testing.T) {
		assertNonActiveRowDeletableAndActivePatchable(t, newFixture(t, "fast"))
	})
	t.Run("disable active", func(t *testing.T) {
		f := newFixture(t, "fast")
		if rec := patch(f, "fast", map[string]interface{}{"name": "Fast", "model": "fast-up", "enabled": false}); rec.Code != http.StatusConflict {
			t.Errorf("got %d", rec.Code)
		}
	})
	t.Run("change upstream model of active", func(t *testing.T) {
		f := newFixture(t, "fast")
		if rec := patch(f, "fast", map[string]interface{}{"name": "Fast", "model": "changed", "enabled": true}); rec.Code != http.StatusConflict {
			t.Errorf("got %d", rec.Code)
		}
	})
	t.Run("rename and reorder active", func(t *testing.T) {
		f := newFixture(t, "fast")
		rec := patch(f, "fast", map[string]interface{}{"name": "Renamed", "model": "fast-up", "enabled": true, "position": 7})
		if rec.Code != http.StatusOK || f.models.models[0].Name != "Renamed" {
			t.Errorf("got %d %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("store error is 500", func(t *testing.T) {
		assertStoreFailureIs500(t, newFixture(t, "fast"))
	})
	t.Run("no service wired means no guard", func(t *testing.T) {
		store := &fakeChatModelStore{models: []domain.ChatModel{{ID: "a", Name: "A", Model: "ma", Enabled: true}}}
		h, cookie := adminChatModelsHandler(t, store)
		if rec := adminChatModelsDo(h, cookie, http.MethodDelete, chatModelsPath+"/a", nil); rec.Code != http.StatusNoContent {
			t.Errorf("got %d", rec.Code)
		}
	})
}

func TestHandleChat_IgnoresModelIDAndUsesActiveModel(t *testing.T) {
	store := &fakeChatModelStore{models: []domain.ChatModel{
		{ID: "fast", Name: "Fast", Model: "fast-up", Enabled: true},
		{ID: "slow", Name: "Slow", Model: "slow-up", Enabled: true},
	}}
	completer := &agentRunCompleter{answer: "ok"}
	svc := application.NewChatService(
		completer, nil, nil, nil, nil,
		&fakeChatEndpointStore{endpoint: domain.ChatModel{Enabled: true, Model: "dflt"}, extra: store},
		application.VisionConfig{})
	svc.SetActiveChatModelStore(&fakeActiveChatModelStore{rec: domain.ActiveChatModel{ModelID: "fast"}})
	h, cookie := chatAuthedHandler(t, svc)
	msgs := []map[string]string{{"role": "user", "content": "hi"}}
	// A stray model_id in the body must not select anything.
	for _, id := range []string{"slow", "bogus"} {
		rec := postChat(t, h, cookie, map[string]interface{}{"messages": msgs, "model_id": id})
		if rec.Code != http.StatusOK {
			t.Fatalf("model_id %q: expected 200, got %d: %s", id, rec.Code, rec.Body.String())
		}
	}
	if len(completer.models) != 2 || completer.models[0] != "fast-up" || completer.models[1] != "fast-up" {
		t.Errorf("every turn must use the active model, got %v", completer.models)
	}
}

func TestPublicChatModelsRouteIsGone(t *testing.T) {
	h, cookie := chatAuthedHandler(t, nil)
	req := httptest.NewRequest(http.MethodGet, "/chat/models", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rec.Code)
	}
}

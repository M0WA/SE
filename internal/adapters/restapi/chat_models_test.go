package restapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"searchengine/internal/adapters/restapi"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

type fakeChatModelStore struct {
	models    []domain.ChatModel
	listErr   error
	createErr error
	updateErr error
	deleteErr error
}

func (f *fakeChatModelStore) ListChatModels(ctx context.Context) ([]domain.ChatModel, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.models, nil
}

func (f *fakeChatModelStore) CreateChatModel(ctx context.Context, m domain.ChatModel) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.models = append(f.models, m)
	return nil
}

func (f *fakeChatModelStore) UpdateChatModel(ctx context.Context, m domain.ChatModel) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	for i, e := range f.models {
		if e.ID == m.ID {
			f.models[i] = m
			return nil
		}
	}
	return ports.ErrChatModelNotFound
}

func (f *fakeChatModelStore) DeleteChatModel(ctx context.Context, id string) error {
	if f.deleteErr != nil {
		return f.deleteErr
	}
	for i, e := range f.models {
		if e.ID == id {
			f.models = append(f.models[:i], f.models[i+1:]...)
			return nil
		}
	}
	return ports.ErrChatModelNotFound
}

type chatModelResp struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Model    string `json:"model"`
	Enabled  bool   `json:"enabled"`
	Position int    `json:"position"`
}

func adminChatModelsHandler(t *testing.T, store ports.ChatModelStore) (*restapi.Handler, *http.Cookie) {
	t.Helper()
	cfg := restapi.Config{Admin: &fakeAdminRepo{}, Debug: &fakeDebugSearch{}}
	if store != nil {
		cfg.ChatModels = store
	}
	return adminAuthedHandlerFromConfig(t, cfg)
}

func adminChatModelsDo(h *restapi.Handler, cookie *http.Cookie, method, path string, body interface{}) *httptest.ResponseRecorder {
	var data []byte
	switch v := body.(type) {
	case string:
		data = []byte(v)
	case nil:
	default:
		data, _ = json.Marshal(v)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(data))
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	return rec
}

const chatModelsPath = "/admin/api/chat-models"

func TestAdminChatModels_NotConfigured(t *testing.T) {
	h, cookie := adminChatModelsHandler(t, nil)
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, chatModelsPath}, {http.MethodPatch, chatModelsPath + "/x"}, {http.MethodDelete, chatModelsPath + "/x"},
	} {
		if rec := adminChatModelsDo(h, cookie, c.method, c.path, `{}`); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s: expected 503, got %d", c.method, c.path, rec.Code)
		}
	}
}

func TestAdminChatModels_MethodNotAllowed(t *testing.T) {
	h, cookie := adminChatModelsHandler(t, &fakeChatModelStore{})
	if rec := adminChatModelsDo(h, cookie, http.MethodPut, chatModelsPath, nil); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected 405, got %d", rec.Code)
	}
}

func TestAdminChatModels_CreateThenList(t *testing.T) {
	store := &fakeChatModelStore{}
	h, cookie := adminChatModelsHandler(t, store)
	rec := adminChatModelsDo(h, cookie, http.MethodPost, chatModelsPath, map[string]interface{}{
		"name": "Fast Model", "model": "fast-1", "enabled": true, "position": 2,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	var created chatModelResp
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if created.ID != "fast_model" || created.Model != "fast-1" || !created.Enabled || created.Position != 2 {
		t.Errorf("unexpected created row: %+v", created)
	}
	// Same name, different model -> ID deduped.
	rec = adminChatModelsDo(h, cookie, http.MethodPost, chatModelsPath, map[string]interface{}{"name": "Fast Model", "model": "fast-2"})
	var second chatModelResp
	_ = json.Unmarshal(rec.Body.Bytes(), &second)
	if rec.Code != http.StatusCreated || second.ID == created.ID {
		t.Errorf("expected a deduped ID, got %d %+v", rec.Code, second)
	}
	rec = adminChatModelsDo(h, cookie, http.MethodGet, chatModelsPath, nil)
	var list []chatModelResp
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if rec.Code != http.StatusOK || len(list) != 2 {
		t.Errorf("expected 200 with 2 rows, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestAdminChatModels_CreateValidation(t *testing.T) {
	store := &fakeChatModelStore{models: []domain.ChatModel{{ID: "a", Name: "A", Model: "taken"}}}
	h, cookie := adminChatModelsHandler(t, store)
	long := func(n int) string { return string(bytes.Repeat([]byte("x"), n)) }
	for name, body := range map[string]interface{}{
		"bad json":       `{nope`,
		"empty name":     map[string]interface{}{"model": "m"},
		"long name":      map[string]interface{}{"name": long(101), "model": "m"},
		"empty model":    map[string]interface{}{"name": "n"},
		"long model":     map[string]interface{}{"name": "n", "model": long(201)},
		"duplicate":      map[string]interface{}{"name": "n", "model": "taken"},
		"exactly maxlen": nil,
	} {
		if body == nil {
			continue
		}
		if rec := adminChatModelsDo(h, cookie, http.MethodPost, chatModelsPath, body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: expected 400, got %d", name, rec.Code)
		}
	}
	if len(store.models) != 1 {
		t.Errorf("invalid requests must not create rows, have %d", len(store.models))
	}
}

func TestAdminChatModels_StoreErrors(t *testing.T) {
	ok := map[string]interface{}{"name": "n", "model": "m"}
	boom := errors.New("boom")
	h, cookie := adminChatModelsHandler(t, &fakeChatModelStore{listErr: boom})
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, chatModelsPath}, {http.MethodPost, chatModelsPath}, {http.MethodPatch, chatModelsPath + "/x"},
	} {
		if rec := adminChatModelsDo(h, cookie, c.method, c.path, ok); rec.Code != http.StatusInternalServerError {
			t.Errorf("list error %s: expected 500, got %d", c.method, rec.Code)
		}
	}
	h, cookie = adminChatModelsHandler(t, &fakeChatModelStore{createErr: boom})
	if rec := adminChatModelsDo(h, cookie, http.MethodPost, chatModelsPath, ok); rec.Code != http.StatusInternalServerError {
		t.Errorf("create error: expected 500, got %d", rec.Code)
	}
	h, cookie = adminChatModelsHandler(t, &fakeChatModelStore{updateErr: boom})
	if rec := adminChatModelsDo(h, cookie, http.MethodPatch, chatModelsPath+"/x", ok); rec.Code != http.StatusInternalServerError {
		t.Errorf("update error: expected 500, got %d", rec.Code)
	}
	h, cookie = adminChatModelsHandler(t, &fakeChatModelStore{deleteErr: boom})
	if rec := adminChatModelsDo(h, cookie, http.MethodDelete, chatModelsPath+"/x", nil); rec.Code != http.StatusInternalServerError {
		t.Errorf("delete error: expected 500, got %d", rec.Code)
	}
}

func TestAdminChatModels_UpdateAndDelete(t *testing.T) {
	store := &fakeChatModelStore{models: []domain.ChatModel{
		{ID: "a", Name: "A", Model: "ma", Enabled: true}, {ID: "b", Name: "B", Model: "mb"},
	}}
	h, cookie := adminChatModelsHandler(t, store)

	// Full replace; keeping own model value is not a duplicate.
	rec := adminChatModelsDo(h, cookie, http.MethodPatch, chatModelsPath+"/a", map[string]interface{}{
		"name": "A2", "model": "ma", "enabled": false, "position": 5,
	})
	var got chatModelResp
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if rec.Code != http.StatusOK || got.Name != "A2" || got.Enabled || got.Position != 5 || store.models[0].Name != "A2" {
		t.Fatalf("unexpected update: %d %s", rec.Code, rec.Body.String())
	}
	if rec := adminChatModelsDo(h, cookie, http.MethodPatch, chatModelsPath+"/a", map[string]interface{}{"name": "A", "model": "mb"}); rec.Code != http.StatusBadRequest {
		t.Errorf("duplicate against another row: expected 400, got %d", rec.Code)
	}
	if rec := adminChatModelsDo(h, cookie, http.MethodPatch, chatModelsPath+"/a", `{bad`); rec.Code != http.StatusBadRequest {
		t.Errorf("bad json: expected 400, got %d", rec.Code)
	}
	if rec := adminChatModelsDo(h, cookie, http.MethodPatch, chatModelsPath+"/zzz", map[string]interface{}{"name": "Z", "model": "mz"}); rec.Code != http.StatusNotFound {
		t.Errorf("update missing: expected 404, got %d", rec.Code)
	}

	if rec := adminChatModelsDo(h, cookie, http.MethodDelete, chatModelsPath+"/a", nil); rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Errorf("delete: expected empty 204, got %d %q", rec.Code, rec.Body.String())
	}
	if rec := adminChatModelsDo(h, cookie, http.MethodDelete, chatModelsPath+"/a", nil); rec.Code != http.StatusNotFound {
		t.Errorf("second delete: expected 404, got %d", rec.Code)
	}
	if len(store.models) != 1 {
		t.Errorf("expected 1 row left, got %d", len(store.models))
	}
}

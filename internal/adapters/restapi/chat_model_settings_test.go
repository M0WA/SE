package restapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"searchengine/internal/adapters/restapi"
	"searchengine/internal/adapters/settingscrypto"
	"searchengine/internal/application"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// exactProber is a ports.ChatCompleter fake implementing the exact-match
// probing capability; it records the model each probe saw and answers
// with "served" only for that exact upstream id (like httpchat's exact mode).
type exactProber struct {
	servedID string
	tokens   int
	err      error
	seen     []domain.ChatModel
}

func (f *exactProber) Complete(context.Context, domain.ChatModel, []domain.ChatMessage, []domain.ToolDef) (domain.ChatMessage, error) {
	return domain.ChatMessage{}, errors.New("exactProber: Complete unexpectedly called")
}

func (f *exactProber) ModelMaxContextTokensExact(_ context.Context, m domain.ChatModel) (int, bool, error) {
	f.seen = append(f.seen, m)
	if f.err != nil {
		return 0, false, f.err
	}
	return f.tokens, m.Model == f.servedID, nil
}

// fakeChatModelProber is a ports.ChatCompleter fake that does NOT implement
// chatModelExactProber (no ModelMaxContextTokensExact method) -- proves
// autoDetectModelContextTokens's capability assertion degrades to 0 rather
// than panicking when the configured prober lacks per-row exact probing.
type fakeChatModelProber struct {
	tokens int
	ok     bool
}

func (f *fakeChatModelProber) Complete(context.Context, domain.ChatModel, []domain.ChatMessage, []domain.ToolDef) (domain.ChatMessage, error) {
	return domain.ChatMessage{}, errors.New("fakeChatModelProber: Complete unexpectedly called")
}

// settingsResp decodes the full chat-models wire shape, with pointers so a
// test can tell null from 0.
type settingsResp struct {
	ID                       string   `json:"id"`
	Name                     string   `json:"name"`
	Model                    string   `json:"model"`
	Enabled                  bool     `json:"enabled"`
	Position                 int      `json:"position"`
	SystemPromptAddition     string   `json:"system_prompt_addition"`
	MaxContextTokens         int      `json:"max_context_tokens"`
	CompletionTimeoutSeconds int      `json:"completion_timeout_seconds"`
	Temperature              *float64 `json:"temperature"`
	TopP                     *float64 `json:"top_p"`
	TopK                     *int     `json:"top_k"`
	MaxOutputTokens          *int     `json:"max_output_tokens"`
}

func settingsHandler(t *testing.T, store *fakeChatModelStore, prober ports.ChatCompleter, key []byte) (*restapi.Handler, interface{}) {
	t.Helper()
	cfg := restapi.Config{Admin: &fakeAdminRepo{}, Debug: &fakeDebugSearch{}, ChatModels: store, SettingsEncryptionKey: key}
	if prober != nil {
		cfg.ChatModelProber = prober
	}
	h, cookie := adminAuthedHandlerFromConfig(t, cfg)
	return h, cookie
}

func TestAdminChatModels_SettingsRoundTripAndNullSampling(t *testing.T) {
	store := &fakeChatModelStore{}
	h, c := settingsHandler(t, store, nil, nil)
	cookie := c.(*http.Cookie)
	rec := adminChatModelsDo(h, cookie, http.MethodPost, chatModelsPath, map[string]interface{}{
		"name": "Tuned", "model": "tuned-1", "enabled": true, "system_prompt_addition": "Be brief.",
		"max_context_tokens": 24576, "completion_timeout_seconds": 600,
		"temperature": 0, "top_p": 0.95, "top_k": 0, "max_output_tokens": 2048,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	var created settingsResp
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if created.SystemPromptAddition != "Be brief." || created.MaxContextTokens != 24576 || created.CompletionTimeoutSeconds != 600 ||
		created.Temperature == nil || *created.Temperature != 0 || created.TopP == nil || *created.TopP != 0.95 ||
		created.TopK == nil || *created.TopK != 0 || created.MaxOutputTokens == nil || *created.MaxOutputTokens != 2048 {
		t.Errorf("unexpected created row: %+v", created)
	}
	stored := store.models[0]
	if stored.MaxContextTokens != 24576 || stored.Sampling.TopK == nil || *stored.Sampling.TopK != 0 || stored.SystemPromptAddition != "Be brief." {
		t.Errorf("settings not passed to the store: %+v", stored)
	}

	// A row without sampling: explicit null in create response AND in list.
	rec = adminChatModelsDo(h, cookie, http.MethodPost, chatModelsPath, map[string]interface{}{"name": "Bare", "model": "bare-1"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	for _, body := range []string{rec.Body.String(), adminChatModelsDo(h, cookie, http.MethodGet, chatModelsPath, nil).Body.String()} {
		for _, k := range []string{`"temperature":null`, `"top_p":null`, `"top_k":null`, `"max_output_tokens":null`, `"system_prompt_addition":""`, `"max_context_tokens":0`, `"completion_timeout_seconds":0`} {
			if !strings.Contains(body, k) {
				t.Errorf("response lacks %s: %s", k, body)
			}
		}
	}

	// PATCH is a full replace: omitted settings reset to 0/""/null.
	rec = adminChatModelsDo(h, cookie, http.MethodPatch, chatModelsPath+"/tuned", map[string]interface{}{"name": "Tuned", "model": "tuned-1", "enabled": true})
	var upd settingsResp
	_ = json.Unmarshal(rec.Body.Bytes(), &upd)
	if rec.Code != http.StatusOK || upd.Temperature != nil || upd.TopK != nil || upd.SystemPromptAddition != "" || upd.CompletionTimeoutSeconds != 0 {
		t.Errorf("full replace expected: %d %s", rec.Code, rec.Body.String())
	}
}

func TestAdminChatModels_SettingsValidation(t *testing.T) {
	long := strings.Repeat("é", domain.MaxChatSystemPromptAdditionRunes+1)
	cases := []struct {
		name string
		body map[string]interface{}
		want string
	}{
		{"negative context", map[string]interface{}{"max_context_tokens": -1}, "max_context_tokens must not be negative"},
		{"negative timeout", map[string]interface{}{"completion_timeout_seconds": -1}, "completion_timeout_seconds must not be negative"},
		{"timeout cap", map[string]interface{}{"completion_timeout_seconds": 1801}, "completion_timeout_seconds must not exceed 1800"},
		{"temp low", map[string]interface{}{"temperature": -0.1}, "temperature must be between 0 and 2"},
		{"temp high", map[string]interface{}{"temperature": 2.1}, "temperature must be between 0 and 2"},
		{"top_p zero", map[string]interface{}{"top_p": 0}, "top_p must be greater than 0 and at most 1"},
		{"top_p high", map[string]interface{}{"top_p": 1.1}, "top_p must be greater than 0 and at most 1"},
		{"top_k negative", map[string]interface{}{"top_k": -1}, "top_k must not be negative"},
		{"max_output zero", map[string]interface{}{"max_output_tokens": 0}, "max_output_tokens must be greater than 0"},
		{"addition too long", map[string]interface{}{"system_prompt_addition": long}, "system_prompt_addition too long"},
		{"web search count", map[string]interface{}{"web_search_result_count": -1}, "web_search_result_count must not be negative"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			store := &fakeChatModelStore{models: []domain.ChatModel{{ID: "row", Name: "Row", Model: "row-up", Enabled: true}}}
			h, ck := settingsHandler(t, store, nil, nil)
			cookie := ck.(*http.Cookie)
			body := map[string]interface{}{"name": "N", "model": "new-up", "enabled": true}
			for k, v := range c.body {
				body[k] = v
			}
			assertChatModelValidationRejected(t, h, cookie, http.MethodPost, chatModelsPath, body, c.want, "create")
			body["model"] = "row-up"
			assertChatModelValidationRejected(t, h, cookie, http.MethodPatch, chatModelsPath+"/row", body, c.want, "update")
			if len(store.models) != 1 || store.models[0].SystemPromptAddition != "" {
				t.Errorf("invalid requests must not change the store: %+v", store.models)
			}
		})
	}
}

// assertChatModelValidationRejected sends one create/update request and
// checks it was rejected with 400 and the expected validation message; label
// ("create"/"update") identifies which call failed in the test output.
func assertChatModelValidationRejected(t *testing.T, h *restapi.Handler, cookie *http.Cookie, method, path string, body map[string]interface{}, want, label string) {
	t.Helper()
	rec := adminChatModelsDo(h, cookie, method, path, body)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), want) {
		t.Errorf("%s: got %d %q, want 400 %q", label, rec.Code, rec.Body.String(), want)
	}
}

func TestAdminChatModels_ValidBoundaryValues(t *testing.T) {
	store := &fakeChatModelStore{}
	h, ck := settingsHandler(t, store, nil, nil)
	rec := adminChatModelsDo(h, ck.(*http.Cookie), http.MethodPost, chatModelsPath, map[string]interface{}{
		"name": "N", "model": "m", "completion_timeout_seconds": 1800,
		"temperature": 2, "top_p": 1, "top_k": 0, "max_output_tokens": 1,
		"system_prompt_addition": strings.Repeat("é", domain.MaxChatSystemPromptAdditionRunes),
	})
	if rec.Code != http.StatusCreated {
		t.Errorf("boundary values must be accepted, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestAdminChatModels_ActiveRowSettingsEditAllowedWithoutReload(t *testing.T) {
	f := newActiveModelFixture(t)
	f.models.models = []domain.ChatModel{{ID: "fast", Name: "Fast", Model: "fast-up", Enabled: true}}
	f.store.rec = domain.ActiveChatModel{ModelID: "fast"}
	rec := adminChatModelsDo(f.h, f.cookie, http.MethodPatch, chatModelsPath+"/fast", map[string]interface{}{
		"name": "Fast", "model": "fast-up", "enabled": true,
		"max_context_tokens": 1000, "completion_timeout_seconds": 5, "system_prompt_addition": "x", "temperature": 0.2,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("settings edit of the active row must be allowed, got %d %s", rec.Code, rec.Body.String())
	}
	if got := f.models.models[0]; got.MaxContextTokens != 1000 || got.Sampling.Temperature == nil {
		t.Errorf("not stored: %+v", got)
	}
	if f.ctl.calls != 0 || f.store.rec.ModelID != "fast" {
		t.Errorf("a settings edit must not touch the GPU host or the active record (ctl calls=%d, rec=%+v)", f.ctl.calls, f.store.rec)
	}
	// Disabling or re-pointing still conflicts.
	for name, body := range map[string]map[string]interface{}{
		"disable":     {"name": "Fast", "model": "fast-up", "enabled": false, "max_context_tokens": 1000},
		"re-upstream": {"name": "Fast", "model": "other", "enabled": true, "max_context_tokens": 1000},
	} {
		if rec := adminChatModelsDo(f.h, f.cookie, http.MethodPatch, chatModelsPath+"/fast", body); rec.Code != http.StatusConflict {
			t.Errorf("%s: expected 409, got %d", name, rec.Code)
		}
	}
}

// TestAdminChatModels_AutoDetectsContextPerRowWithDecryptedKey proves
// autoDetectModelContextTokens probes a row's OWN base_url/api_key (promoted
// from the former singleton ChatEndpoint -- see domain.ChatModel's own doc
// comment), decrypting the sealed stored key for the probe.
func TestAdminChatModels_AutoDetectsContextPerRowWithDecryptedKey(t *testing.T) {
	key, err := settingscrypto.ParseKey(testSettingsEncryptionKey)
	if err != nil {
		t.Fatal(err)
	}
	prober := &exactProber{servedID: "served-up", tokens: 32768}
	store := &fakeChatModelStore{}
	h, ck := settingsHandler(t, store, prober, key)
	cookie := ck.(*http.Cookie)

	rec := adminChatModelsDo(h, cookie, http.MethodPost, chatModelsPath, map[string]interface{}{
		"name": "Served", "model": "served-up", "base_url": "http://gpu/v1", "api_key": "plain-secret",
	})
	var got settingsResp
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if rec.Code != http.StatusCreated || got.MaxContextTokens != 24576 {
		t.Fatalf("expected 201 with the detected 24576, got %d %s", rec.Code, rec.Body.String())
	}
	if len(prober.seen) != 1 || prober.seen[0].APIKey != "plain-secret" || prober.seen[0].BaseURL != "http://gpu/v1" || prober.seen[0].Model != "served-up" {
		t.Errorf("the probe must use the row's own base_url/upstream id and the decrypted key, saw %+v", prober.seen)
	}
	if len(store.models) != 1 || store.models[0].APIKey == "plain-secret" || store.models[0].APIKey == "" {
		t.Errorf("the stored key must stay sealed, got %q", store.models[0].APIKey)
	}

	// A row that is not the served model: exact match fails -> 0, save still OK.
	rec = adminChatModelsDo(h, cookie, http.MethodPost, chatModelsPath, map[string]interface{}{
		"name": "Other", "model": "other-up", "base_url": "http://gpu/v1", "api_key": "plain-secret",
	})
	got = settingsResp{}
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if rec.Code != http.StatusCreated || got.MaxContextTokens != 0 {
		t.Errorf("a non-served row must store 0, got %d %s", rec.Code, rec.Body.String())
	}

	// PATCH with 0 re-probes (api_key omitted keeps the existing sealed key,
	// still decrypted for the probe); an explicit value skips the probe.
	n := len(prober.seen)
	rec = adminChatModelsDo(h, cookie, http.MethodPatch, chatModelsPath+"/served", map[string]interface{}{
		"name": "Served", "model": "served-up", "enabled": true, "base_url": "http://gpu/v1", "max_context_tokens": 5000,
	})
	got = settingsResp{}
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if rec.Code != http.StatusOK || got.MaxContextTokens != 5000 || len(prober.seen) != n {
		t.Errorf("explicit value must win without probing: %d %s probes=%d", rec.Code, rec.Body.String(), len(prober.seen)-n)
	}
	rec = adminChatModelsDo(h, cookie, http.MethodPatch, chatModelsPath+"/served", map[string]interface{}{
		"name": "Served", "model": "served-up", "enabled": true, "base_url": "http://gpu/v1",
	})
	got = settingsResp{}
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if rec.Code != http.StatusOK || got.MaxContextTokens != 24576 {
		t.Errorf("PATCH with 0 must re-detect, got %d %s", rec.Code, rec.Body.String())
	}
	if len(prober.seen) != n+1 || prober.seen[n].APIKey != "plain-secret" {
		t.Errorf("the re-probe must still see the decrypted key, saw %+v", prober.seen)
	}
}

// TestAdminChatModels_AutoDetectFailuresStoreZeroAndStillSave proves
// detection failures of every kind are best-effort: the save still
// succeeds, with MaxContextTokens left at 0.
func TestAdminChatModels_AutoDetectFailuresStoreZeroAndStillSave(t *testing.T) {
	cases := map[string]struct {
		body   map[string]interface{}
		prober ports.ChatCompleter
	}{
		"probe error": {
			map[string]interface{}{"name": "N", "model": "m", "base_url": "http://gpu/v1"},
			&exactProber{err: errors.New("refused")},
		},
		"no base_url": {
			map[string]interface{}{"name": "N", "model": "m"},
			&exactProber{servedID: "m", tokens: 100},
		},
		"no prober configured": {
			map[string]interface{}{"name": "N", "model": "m", "base_url": "http://gpu/v1"},
			nil,
		},
		"prober without exact capability": {
			map[string]interface{}{"name": "N", "model": "m", "base_url": "http://gpu/v1"},
			&fakeChatModelProber{tokens: 100, ok: true},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			store := &fakeChatModelStore{}
			h, ck := settingsHandler(t, store, c.prober, nil)
			rec := adminChatModelsDo(h, ck.(*http.Cookie), http.MethodPost, chatModelsPath, c.body)
			var got settingsResp
			_ = json.Unmarshal(rec.Body.Bytes(), &got)
			if rec.Code != http.StatusCreated || got.MaxContextTokens != 0 || len(store.models) != 1 {
				t.Errorf("expected a successful save with 0, got %d %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestHandleChat_TokenUsageEchoesActiveModelBudgetAndLeaksNothingNew(t *testing.T) {
	store := &fakeChatModelStore{models: []domain.ChatModel{{
		ID: "fast", Name: "Fast", Model: "fast-up", Enabled: true,
		MaxContextTokens: 4321, CompletionTimeoutSeconds: 9, SystemPromptAddition: "SECRET-ADDITION",
		Sampling: domain.ChatSampling{Temperature: fptrT(0.5), TopK: iptrT(3)},
	}}}
	svc := application.NewChatService(
		&fakeChatCompleter{answer: "ok"}, nil, nil, nil, nil,
		&fakeChatEndpointStore{endpoint: domain.ChatModel{Enabled: true, Model: "dflt", MaxContextTokens: 99999}, extra: store},
		application.VisionConfig{})
	svc.SetActiveChatModelStore(&fakeActiveChatModelStore{rec: domain.ActiveChatModel{ModelID: "fast"}})
	h, cookie := chatAuthedHandler(t, svc)
	rec := postChat(t, h, cookie, map[string]interface{}{"messages": []map[string]string{{"role": "user", "content": "hi"}}})
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"system_prompt_addition", "temperature", "top_p", "top_k", "max_output_tokens", "completion_timeout_seconds"} {
		if _, ok := raw[k]; ok {
			t.Errorf("public chat response must not contain %q", k)
		}
	}
	if strings.Contains(rec.Body.String(), "SECRET-ADDITION") {
		t.Error("the system prompt addition must not leak into the public response")
	}
	var usage struct {
		MaxContextTokens int `json:"max_context_tokens"`
	}
	if err := json.Unmarshal(raw["token_usage"], &usage); err != nil || usage.MaxContextTokens != 4321 {
		t.Errorf("token_usage.max_context_tokens must be the active model's 4321, got %s (%v)", raw["token_usage"], err)
	}
}

func fptrT(v float64) *float64 { return &v }
func iptrT(v int) *int         { return &v }

// TestAdminChatModels_PatchResetsSamplingToExplicitNulls proves PATCH is a
// full replace for the model-dependent settings too: a later PATCH that
// omits sampling resets it to explicit nulls, same as
// TestAdminChatModels_SettingsRoundTripAndNullSampling's own PATCH case, but
// starting from a saved non-null value (the former
// TestHandleAdminChatEndpoint_CompletionTimeoutAndSamplingPersistThroughGet's
// GET-after-PATCH regression, now that there is no more separate chat
// endpoint to GET -- the chat-models response is the only thing to check).
func TestAdminChatModels_PatchResetsSamplingToExplicitNulls(t *testing.T) {
	store := &fakeChatModelStore{}
	h, ck := settingsHandler(t, store, nil, nil)
	cookie := ck.(*http.Cookie)
	rec := adminChatModelsDo(h, cookie, http.MethodPost, chatModelsPath, map[string]interface{}{
		"name": "N", "model": "m", "max_context_tokens": 6000,
		"completion_timeout_seconds": 450, "temperature": 0, "top_p": 0.9, "top_k": 0, "max_output_tokens": 1024,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = adminChatModelsDo(h, cookie, http.MethodPatch, chatModelsPath+"/n", map[string]interface{}{"name": "N", "model": "m", "enabled": true, "max_context_tokens": 6000})
	for _, k := range []string{`"temperature":null`, `"top_p":null`, `"top_k":null`, `"max_output_tokens":null`, `"completion_timeout_seconds":0`} {
		if !strings.Contains(rec.Body.String(), k) {
			t.Errorf("response lacks %s: %s", k, rec.Body.String())
		}
	}
}

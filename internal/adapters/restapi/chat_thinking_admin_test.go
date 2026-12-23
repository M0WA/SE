package restapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"searchengine/internal/domain"
)

// thinkingFields is the request/response shape: thinking_supported only --
// thinking_default was removed (see domain.ChatThinking.Default's own doc
// comment): the switch always defaults on for every user whenever a model
// supports it, so there is nothing left to send or echo independently.
type thinkingFields struct {
	ThinkingSupported bool `json:"thinking_supported"`
}

func TestAdminChatModels_ThinkingFlagsRoundTripAndFullReplace(t *testing.T) {
	store := &fakeChatModelStore{}
	h, c := settingsHandler(t, store, nil, nil, nil)
	cookie := c.(*http.Cookie)
	rec := adminChatModelsDo(h, cookie, http.MethodPost, chatModelsPath, map[string]interface{}{
		"name": "Thinker", "model": "think-1", "enabled": true, "thinking_supported": true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	var created thinkingFields
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if !created.ThinkingSupported {
		t.Errorf("create response: %s", rec.Body.String())
	}
	if m := store.models[0]; !m.ThinkingSupported {
		t.Errorf("flag not passed to the store: %+v", m)
	}
	// GET carries it, explicitly (also false), for a row without it.
	adminChatModelsDo(h, cookie, http.MethodPost, chatModelsPath, map[string]interface{}{"name": "Plain", "model": "plain-1"})
	list := adminChatModelsDo(h, cookie, http.MethodGet, chatModelsPath, nil).Body.String()
	if !strings.Contains(list, `"thinking_supported":true`) || !strings.Contains(list, `"thinking_supported":false`) {
		t.Errorf("list lacks the flag: %s", list)
	}
	// PATCH is a full replace: an omitted flag resets to false.
	rec = adminChatModelsDo(h, cookie, http.MethodPatch, chatModelsPath+"/thinker", map[string]interface{}{"name": "Thinker", "model": "think-1", "enabled": true})
	var upd thinkingFields
	_ = json.Unmarshal(rec.Body.Bytes(), &upd)
	if rec.Code != http.StatusOK || upd.ThinkingSupported {
		t.Errorf("full replace expected: %d %s", rec.Code, rec.Body.String())
	}
	rec = adminChatModelsDo(h, cookie, http.MethodPatch, chatModelsPath+"/thinker", map[string]interface{}{"name": "Thinker", "model": "think-1", "enabled": true, "thinking_supported": true})
	_ = json.Unmarshal(rec.Body.Bytes(), &upd)
	if rec.Code != http.StatusOK || !upd.ThinkingSupported {
		t.Errorf("supported: %d %s", rec.Code, rec.Body.String())
	}
}

func TestAdminChatModels_ThinkingEditAllowedOnActiveRow(t *testing.T) {
	f := newActiveModelFixture(t)
	f.models.models = []domain.ChatModel{{ID: "fast", Name: "Fast", Model: "fast-up", Enabled: true}}
	f.store.rec = domain.ActiveChatModel{ModelID: "fast"}
	rec := adminChatModelsDo(f.h, f.cookie, http.MethodPatch, chatModelsPath+"/fast", map[string]interface{}{
		"name": "Fast", "model": "fast-up", "enabled": true, "thinking_supported": true,
	})
	if rec.Code != http.StatusOK || !f.models.models[0].ThinkingSupported || f.ctl.calls != 0 {
		t.Errorf("got %d %s (ctl calls=%d)", rec.Code, rec.Body.String(), f.ctl.calls)
	}
}

func TestHandleAdminChatEndpoint_ThinkingFlagPersistsThroughGet(t *testing.T) {
	repo := newSettingsStoreTestRepo(t)
	h, cookie := adminAuthedHandlerWithChatEndpoints(t, repo)
	rec := patchChatEndpoint(t, h, cookie, map[string]interface{}{
		"base_url": "https://example.com/v1", "model": "m", "max_context_tokens": 1000,
		"thinking_supported": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	greq := httptest.NewRequest(http.MethodGet, "/admin/api/chat-endpoint", nil)
	greq.AddCookie(cookie)
	grec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(grec, greq)
	for _, body := range []string{rec.Body.String(), grec.Body.String()} {
		var got thinkingFields
		_ = json.Unmarshal([]byte(body), &got)
		if !got.ThinkingSupported {
			t.Errorf("flag missing: %s", body)
		}
	}
	// A later PATCH without it resets it (full replace) -- explicit false.
	rec = patchChatEndpoint(t, h, cookie, map[string]interface{}{"base_url": "https://example.com/v1", "model": "m", "max_context_tokens": 1000})
	if !strings.Contains(rec.Body.String(), `"thinking_supported":false`) {
		t.Errorf("reset expected: %s", rec.Body.String())
	}
}

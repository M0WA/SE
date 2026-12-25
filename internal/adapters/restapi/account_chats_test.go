package restapi_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"searchengine/internal/adapters/restapi"
	"searchengine/internal/domain"
)

// pinnedChatResp mirrors account_chats.go's unexported wire type, same as
// fileResponse/mcpServerResp do for this external _test package.
type pinnedChatResp struct {
	ID        string               `json:"id"`
	Title     string               `json:"title"`
	AgentID   string               `json:"agent_id"`
	History   []domain.ChatMessage `json:"history"`
	CreatedAt string               `json:"created_at"`
	UpdatedAt string               `json:"updated_at"`
}

func chatsAuthedHandler(t *testing.T, userStore *fakeUserStore, chatStore *fakeChatStore, u domain.User) (*restapi.Handler, *http.Cookie) {
	t.Helper()
	cfg := restapi.Config{Users: userStore}
	if chatStore != nil {
		cfg.Chats = chatStore
	}
	h := restapi.New(cfg)
	body, _ := json.Marshal(map[string]string{"username": u.Username, "password": testUserPassword})
	req := httptest.NewRequest(http.MethodPost, "/login", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	h.RoutesAdmin().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("user login failed: %d %s", rec.Code, rec.Body.String())
	}
	return h, rec.Result().Cookies()[0]
}

func createTestChat(t *testing.T, h *restapi.Handler, cookie *http.Cookie, body map[string]interface{}) (int, pinnedChatResp) {
	t.Helper()
	data, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/account/api/chats", bytes.NewReader(data))
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	var resp pinnedChatResp
	if rec.Code == http.StatusCreated {
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	}
	return rec.Code, resp
}

func TestHandleAccountChats_NotConfigured(t *testing.T) {
	userStore := &fakeUserStore{users: []domain.User{{ID: "u1", Username: "alice", PasswordHash: testUserPasswordHash}}}
	h, cookie := chatsAuthedHandler(t, userStore, nil, userStore.users[0])
	req := httptest.NewRequest(http.MethodGet, "/account/api/chats", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("expected 503, got %d", rec.Code)
	}
}

func TestHandleAccountChats_Unauthenticated(t *testing.T) {
	h := restapi.New(restapi.Config{Users: &fakeUserStore{}, Chats: &fakeChatStore{}})
	req := httptest.NewRequest(http.MethodGet, "/account/api/chats", nil)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", rec.Code)
	}
}

func TestHandleAccountChats_CreateThenList(t *testing.T) {
	userStore := &fakeUserStore{users: []domain.User{{ID: "u1", Username: "alice", PasswordHash: testUserPasswordHash}}}
	h, cookie := chatsAuthedHandler(t, userStore, &fakeChatStore{}, userStore.users[0])

	code, created := createTestChat(t, h, cookie, map[string]interface{}{
		"title": "My chat", "agent_id": "researcher",
		"history": []map[string]string{{"role": "user", "content": "hi"}},
	})
	if code != http.StatusCreated {
		t.Fatalf("expected 201, got %d", code)
	}
	if created.ID == "" || created.Title != "My chat" || created.AgentID != "researcher" {
		t.Errorf("unexpected created chat: %+v", created)
	}
	if len(created.History) != 1 || created.History[0].Content != "hi" {
		t.Errorf("expected history round tripped, got %+v", created.History)
	}

	req := httptest.NewRequest(http.MethodGet, "/account/api/chats", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	var list []pinnedChatResp
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decoding list response: %v", err)
	}
	if len(list) != 1 || list[0].ID != created.ID {
		t.Errorf("expected the created chat listed, got %+v", list)
	}
}

func TestHandleAccountChats_ListStoreErrorIsInternalServerError(t *testing.T) {
	userStore := &fakeUserStore{users: []domain.User{{ID: "u1", Username: "alice", PasswordHash: testUserPasswordHash}}}
	h, cookie := chatsAuthedHandler(t, userStore, &fakeChatStore{listErr: errors.New("boom")}, userStore.users[0])
	req := httptest.NewRequest(http.MethodGet, "/account/api/chats", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("expected 500, got %d", rec.Code)
	}
}

func TestHandleAccountChats_CreateStoreErrorIsInternalServerError(t *testing.T) {
	userStore := &fakeUserStore{users: []domain.User{{ID: "u1", Username: "alice", PasswordHash: testUserPasswordHash}}}
	h, cookie := chatsAuthedHandler(t, userStore, &fakeChatStore{createErr: errors.New("boom")}, userStore.users[0])
	code, _ := createTestChat(t, h, cookie, map[string]interface{}{"title": "x"})
	if code != http.StatusInternalServerError {
		t.Errorf("expected 500, got %d", code)
	}
}

func TestHandleAccountChats_CreateMalformedJSONIsBadRequest(t *testing.T) {
	userStore := &fakeUserStore{users: []domain.User{{ID: "u1", Username: "alice", PasswordHash: testUserPasswordHash}}}
	h, cookie := chatsAuthedHandler(t, userStore, &fakeChatStore{}, userStore.users[0])
	req := httptest.NewRequest(http.MethodPost, "/account/api/chats", bytes.NewReader([]byte("not json")))
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rec.Code)
	}
}

func TestHandleAccountChats_CreateEmptyTitleRejected(t *testing.T) {
	userStore := &fakeUserStore{users: []domain.User{{ID: "u1", Username: "alice", PasswordHash: testUserPasswordHash}}}
	h, cookie := chatsAuthedHandler(t, userStore, &fakeChatStore{}, userStore.users[0])
	code, _ := createTestChat(t, h, cookie, map[string]interface{}{"title": ""})
	if code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", code)
	}
}

func TestHandleAccountChats_MethodNotAllowed(t *testing.T) {
	userStore := &fakeUserStore{users: []domain.User{{ID: "u1", Username: "alice", PasswordHash: testUserPasswordHash}}}
	h, cookie := chatsAuthedHandler(t, userStore, &fakeChatStore{}, userStore.users[0])
	req := httptest.NewRequest(http.MethodDelete, "/account/api/chats", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected 405, got %d", rec.Code)
	}
}

func TestHandleAccountUpdateChat_RenamesAndResyncsHistory(t *testing.T) {
	userStore := &fakeUserStore{users: []domain.User{{ID: "u1", Username: "alice", PasswordHash: testUserPasswordHash}}}
	h, cookie := chatsAuthedHandler(t, userStore, &fakeChatStore{}, userStore.users[0])
	_, created := createTestChat(t, h, cookie, map[string]interface{}{"title": "original"})

	body, _ := json.Marshal(map[string]interface{}{
		"title": "renamed", "agent_id": "deep_research",
		"history": []map[string]string{{"role": "user", "content": "q"}, {"role": "assistant", "content": "a"}},
	})
	req := httptest.NewRequest(http.MethodPatch, "/account/api/chats/"+created.ID, bytes.NewReader(body))
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var updated pinnedChatResp
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if updated.Title != "renamed" || updated.AgentID != "deep_research" || len(updated.History) != 2 {
		t.Errorf("unexpected updated chat: %+v", updated)
	}
}

func TestHandleAccountUpdateChat_NotFound(t *testing.T) {
	userStore := &fakeUserStore{users: []domain.User{{ID: "u1", Username: "alice", PasswordHash: testUserPasswordHash}}}
	h, cookie := chatsAuthedHandler(t, userStore, &fakeChatStore{}, userStore.users[0])
	body, _ := json.Marshal(map[string]interface{}{"title": "x"})
	req := httptest.NewRequest(http.MethodPatch, "/account/api/chats/missing", bytes.NewReader(body))
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rec.Code)
	}
}

func TestHandleAccountUpdateChat_EmptyTitleRejected(t *testing.T) {
	userStore := &fakeUserStore{users: []domain.User{{ID: "u1", Username: "alice", PasswordHash: testUserPasswordHash}}}
	h, cookie := chatsAuthedHandler(t, userStore, &fakeChatStore{}, userStore.users[0])
	_, created := createTestChat(t, h, cookie, map[string]interface{}{"title": "original"})
	body, _ := json.Marshal(map[string]interface{}{"title": ""})
	req := httptest.NewRequest(http.MethodPatch, "/account/api/chats/"+created.ID, bytes.NewReader(body))
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rec.Code)
	}
}

// TestHandleAccountUpdateChat_WrongOwnerNotFound proves a session can't
// touch another user's chat -- looks identical to a nonexistent ID.
func TestHandleAccountUpdateChat_WrongOwnerNotFound(t *testing.T) {
	userStore := &fakeUserStore{users: []domain.User{
		{ID: "u1", Username: "alice", PasswordHash: testUserPasswordHash},
		{ID: "u2", Username: "bob", PasswordHash: testUserPasswordHash},
	}}
	chatStore := &fakeChatStore{}
	hAlice, aliceCookie := chatsAuthedHandler(t, userStore, chatStore, userStore.users[0])
	_, created := createTestChat(t, hAlice, aliceCookie, map[string]interface{}{"title": "alice's chat"})

	hBob, bobCookie := chatsAuthedHandler(t, userStore, chatStore, userStore.users[1])
	body, _ := json.Marshal(map[string]interface{}{"title": "hijacked"})
	req := httptest.NewRequest(http.MethodPatch, "/account/api/chats/"+created.ID, bytes.NewReader(body))
	req.AddCookie(bobCookie)
	rec := httptest.NewRecorder()
	hBob.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected bob renaming alice's chat to report 404, got %d", rec.Code)
	}
}

func TestHandleAccountUpdateChat_MalformedJSONIsBadRequest(t *testing.T) {
	userStore := &fakeUserStore{users: []domain.User{{ID: "u1", Username: "alice", PasswordHash: testUserPasswordHash}}}
	h, cookie := chatsAuthedHandler(t, userStore, &fakeChatStore{}, userStore.users[0])
	req := httptest.NewRequest(http.MethodPatch, "/account/api/chats/x", bytes.NewReader([]byte("not json")))
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rec.Code)
	}
}

func TestHandleAccountUpdateChat_StoreErrorIsInternalServerError(t *testing.T) {
	userStore := &fakeUserStore{users: []domain.User{{ID: "u1", Username: "alice", PasswordHash: testUserPasswordHash}}}
	h, cookie := chatsAuthedHandler(t, userStore, &fakeChatStore{updateErr: errors.New("boom")}, userStore.users[0])
	body, _ := json.Marshal(map[string]interface{}{"title": "x"})
	req := httptest.NewRequest(http.MethodPatch, "/account/api/chats/c1", bytes.NewReader(body))
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("expected 500, got %d", rec.Code)
	}
}

func TestHandleAccountDeleteChat_Success(t *testing.T) {
	userStore := &fakeUserStore{users: []domain.User{{ID: "u1", Username: "alice", PasswordHash: testUserPasswordHash}}}
	h, cookie := chatsAuthedHandler(t, userStore, &fakeChatStore{}, userStore.users[0])
	_, created := createTestChat(t, h, cookie, map[string]interface{}{"title": "to delete"})

	req := httptest.NewRequest(http.MethodDelete, "/account/api/chats/"+created.ID, nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	listReq := httptest.NewRequest(http.MethodGet, "/account/api/chats", nil)
	listReq.AddCookie(cookie)
	listRec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(listRec, listReq)
	var list []pinnedChatResp
	_ = json.Unmarshal(listRec.Body.Bytes(), &list)
	if len(list) != 0 {
		t.Errorf("expected no chats after delete, got %+v", list)
	}
}

func TestHandleAccountDeleteChat_NotFound(t *testing.T) {
	userStore := &fakeUserStore{users: []domain.User{{ID: "u1", Username: "alice", PasswordHash: testUserPasswordHash}}}
	h, cookie := chatsAuthedHandler(t, userStore, &fakeChatStore{}, userStore.users[0])
	req := httptest.NewRequest(http.MethodDelete, "/account/api/chats/missing", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rec.Code)
	}
}

func TestHandleAccountDeleteChat_StoreErrorIsInternalServerError(t *testing.T) {
	userStore := &fakeUserStore{users: []domain.User{{ID: "u1", Username: "alice", PasswordHash: testUserPasswordHash}}}
	h, cookie := chatsAuthedHandler(t, userStore, &fakeChatStore{deleteErr: errors.New("boom")}, userStore.users[0])
	req := httptest.NewRequest(http.MethodDelete, "/account/api/chats/c1", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("expected 500, got %d", rec.Code)
	}
}

func chatsDo(h *restapi.Handler, cookie *http.Cookie, method, path string, body interface{}) *httptest.ResponseRecorder {
	data, _ := json.Marshal(body)
	req := httptest.NewRequest(method, path, bytes.NewReader(data))
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	return rec
}

func TestHandleAccountChats_ThinkingAndSamplingRoundTripThroughCreateListPatch(t *testing.T) {
	userStore := &fakeUserStore{users: []domain.User{{ID: "u1", Username: "alice", PasswordHash: testUserPasswordHash}}}
	h, cookie := chatsAuthedHandler(t, userStore, &fakeChatStore{}, userStore.users[0])

	rec := chatsDo(h, cookie, http.MethodPost, "/account/api/chats", map[string]interface{}{
		"title": "tuned", "thinking": false,
		"sampling": map[string]interface{}{"temperature": 0, "top_k": 0, "max_tokens": 256},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		ID       string `json:"id"`
		Thinking *bool  `json:"thinking"`
		Sampling *struct {
			Temperature *float64 `json:"temperature"`
			TopP        *float64 `json:"top_p"`
			TopK        *int     `json:"top_k"`
			MaxTokens   *int     `json:"max_tokens"`
		} `json:"sampling"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if created.Thinking == nil || *created.Thinking || created.Sampling == nil ||
		created.Sampling.Temperature == nil || *created.Sampling.Temperature != 0 ||
		created.Sampling.TopK == nil || *created.Sampling.TopK != 0 || *created.Sampling.MaxTokens != 256 || created.Sampling.TopP != nil {
		t.Errorf("create response: %s", rec.Body.String())
	}
	list := chatsDo(h, cookie, http.MethodGet, "/account/api/chats", nil).Body.String()
	if !strings.Contains(list, `"thinking":false`) || !strings.Contains(list, `"max_tokens":256`) {
		t.Errorf("list must carry both: %s", list)
	}

	// PATCH is a full replace: absent == null clears them, explicit nulls.
	rec = chatsDo(h, cookie, http.MethodPatch, "/account/api/chats/"+created.ID, map[string]interface{}{"title": "tuned"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"thinking":null`) || !strings.Contains(rec.Body.String(), `"sampling":null`) {
		t.Errorf("patch must clear: %d %s", rec.Code, rec.Body.String())
	}
	list = chatsDo(h, cookie, http.MethodGet, "/account/api/chats", nil).Body.String()
	if !strings.Contains(list, `"thinking":null`) || !strings.Contains(list, `"sampling":null`) {
		t.Errorf("cleared in the store: %s", list)
	}
	// PATCH can set them again.
	rec = chatsDo(h, cookie, http.MethodPatch, "/account/api/chats/"+created.ID, map[string]interface{}{
		"title": "tuned", "thinking": true, "sampling": map[string]interface{}{"top_p": 0.5},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"thinking":true`) || !strings.Contains(rec.Body.String(), `"top_p":0.5`) {
		t.Errorf("patch set: %d %s", rec.Code, rec.Body.String())
	}
	// An empty sampling object is stored as none.
	rec = chatsDo(h, cookie, http.MethodPatch, "/account/api/chats/"+created.ID, map[string]interface{}{"title": "tuned", "sampling": map[string]interface{}{}})
	if !strings.Contains(rec.Body.String(), `"sampling":null`) {
		t.Errorf("empty sampling object is no override: %s", rec.Body.String())
	}
}

// TestHandleAccountChats_WebSearchDefaultsTrueAndRoundTrips proves web_search
// behaves like the checkbox it mirrors: absent on create defaults true
// (unlike thinking, which defaults null), an explicit false round-trips,
// and PATCH can flip it either way.
func TestHandleAccountChats_WebSearchDefaultsTrueAndRoundTrips(t *testing.T) {
	userStore := &fakeUserStore{users: []domain.User{{ID: "u1", Username: "alice", PasswordHash: testUserPasswordHash}}}
	h, cookie := chatsAuthedHandler(t, userStore, &fakeChatStore{}, userStore.users[0])

	rec := chatsDo(h, cookie, http.MethodPost, "/account/api/chats", map[string]interface{}{"title": "defaulted"})
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"web_search":true`) {
		t.Errorf("expected web_search true by default, got %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)

	rec = chatsDo(h, cookie, http.MethodPost, "/account/api/chats", map[string]interface{}{"title": "off", "web_search": false})
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"web_search":false`) {
		t.Errorf("expected an explicit false to survive, got %d %s", rec.Code, rec.Body.String())
	}

	rec = chatsDo(h, cookie, http.MethodPatch, "/account/api/chats/"+created.ID, map[string]interface{}{"title": "defaulted", "web_search": false})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"web_search":false`) {
		t.Errorf("expected PATCH to flip web_search false, got %d %s", rec.Code, rec.Body.String())
	}
	// PATCH omitting web_search is "use the ordinary default" (true), same as create -- not
	// "leave it alone" the way an omitted thinking/sampling is "clear it."
	rec = chatsDo(h, cookie, http.MethodPatch, "/account/api/chats/"+created.ID, map[string]interface{}{"title": "defaulted"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"web_search":true`) {
		t.Errorf("expected PATCH omitting web_search to default true, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestHandleAccountChats_SamplingValidation(t *testing.T) {
	userStore := &fakeUserStore{users: []domain.User{{ID: "u1", Username: "alice", PasswordHash: testUserPasswordHash}}}
	h, cookie := chatsAuthedHandler(t, userStore, &fakeChatStore{}, userStore.users[0])
	_, created := createTestChat(t, h, cookie, map[string]interface{}{"title": "x"})
	cases := []struct {
		name     string
		sampling map[string]interface{}
		want     string
	}{
		{"temperature", map[string]interface{}{"temperature": 3}, "sampling: temperature must be between 0 and 2"},
		{"top_p", map[string]interface{}{"top_p": 0}, "sampling: top_p must be greater than 0 and at most 1"},
		{"top_k", map[string]interface{}{"top_k": -1}, "sampling: top_k must not be negative"},
		{"max_tokens", map[string]interface{}{"max_tokens": 0}, "sampling: max_tokens must be greater than 0"},
	}
	for _, c := range cases {
		for _, call := range []struct{ method, path string }{
			{http.MethodPost, "/account/api/chats"}, {http.MethodPatch, "/account/api/chats/" + created.ID},
		} {
			rec := chatsDo(h, cookie, call.method, call.path, map[string]interface{}{"title": "x", "sampling": c.sampling})
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), c.want) {
				t.Errorf("%s %s: got %d %q", c.name, call.method, rec.Code, rec.Body.String())
			}
		}
	}
}

// TestHandleAccountChats_TokenUsageOmittedThenSurfaced proves GET
// /account/api/chats omits token_usage entirely for a chat that has never
// completed a turn, and surfaces it (toPinnedChatResponse's conversion from
// domain.ChatTokenUsage) once the store carries a LastTokenUsage -- the same
// shape AppendChatMessageIfHistoryUnchanged sets after a completed turn.
func TestHandleAccountChats_TokenUsageOmittedThenSurfaced(t *testing.T) {
	userStore := &fakeUserStore{users: []domain.User{{ID: "u1", Username: "alice", PasswordHash: testUserPasswordHash}}}
	store := &fakeChatStore{}
	h, cookie := chatsAuthedHandler(t, userStore, store, userStore.users[0])

	_, created := createTestChat(t, h, cookie, map[string]interface{}{"title": "x"})

	list := chatsDo(h, cookie, http.MethodGet, "/account/api/chats", nil).Body.String()
	if strings.Contains(list, "token_usage") {
		t.Errorf("a chat with no completed turn must omit token_usage entirely, got %s", list)
	}

	usage := domain.ChatTokenUsage{GlobalPromptTokens: 1, UserPromptTokens: 2, AgentPromptTokens: 3, ToolPromptTokens: 4, ToolDefinitionTokens: 5, HistoryTokens: 6, MaxContextTokens: 7}
	store.mu.Lock()
	chats := store.byOwner["u1"]
	for i := range chats {
		if chats[i].ID == created.ID {
			chats[i].LastTokenUsage = &usage
		}
	}
	store.mu.Unlock()

	list = chatsDo(h, cookie, http.MethodGet, "/account/api/chats", nil).Body.String()
	for _, want := range []string{
		`"global_prompt_tokens":1`, `"user_prompt_tokens":2`, `"agent_prompt_tokens":3`,
		`"tool_prompt_tokens":4`, `"tool_definition_tokens":5`, `"history_tokens":6`, `"max_context_tokens":7`,
	} {
		if !strings.Contains(list, want) {
			t.Errorf("expected list to carry %s, got %s", want, list)
		}
	}
}

// TestHandleAccountChats_ToolSettingsRoundTripThroughCreateListPatchAndClears
// proves tool_settings follows the same full-replace/null-clears convention
// as Sampling (see pinnedChatRequest.ToolSettings' own doc comment): it
// round-trips through create/list, an absent field on PATCH clears it to
// null (not "leave whatever was saved alone"), and PATCH can set it again.
func TestHandleAccountChats_ToolSettingsRoundTripThroughCreateListPatchAndClears(t *testing.T) {
	userStore := &fakeUserStore{users: []domain.User{{ID: "u1", Username: "alice", PasswordHash: testUserPasswordHash}}}
	h, cookie := chatsAuthedHandler(t, userStore, &fakeChatStore{}, userStore.users[0])

	rec := chatsDo(h, cookie, http.MethodPost, "/account/api/chats", map[string]interface{}{
		"title": "tools",
		"tool_settings": map[string]interface{}{
			"relay1/run_shell": map[string]interface{}{"enabled": false, "network_enabled": true},
		},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if !strings.Contains(rec.Body.String(), `"relay1/run_shell":{"enabled":false,"network_enabled":true}`) {
		t.Errorf("create response: %s", rec.Body.String())
	}

	list := chatsDo(h, cookie, http.MethodGet, "/account/api/chats", nil).Body.String()
	if !strings.Contains(list, `"relay1/run_shell":{"enabled":false,"network_enabled":true}`) {
		t.Errorf("list must carry it: %s", list)
	}

	// PATCH is a full replace: absent == null clears it, same as sampling.
	rec = chatsDo(h, cookie, http.MethodPatch, "/account/api/chats/"+created.ID, map[string]interface{}{"title": "tools"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"tool_settings":null`) {
		t.Errorf("patch must clear: %d %s", rec.Code, rec.Body.String())
	}
	list = chatsDo(h, cookie, http.MethodGet, "/account/api/chats", nil).Body.String()
	if !strings.Contains(list, `"tool_settings":null`) {
		t.Errorf("cleared in the store: %s", list)
	}

	// PATCH can set it again, with a different tool.
	rec = chatsDo(h, cookie, http.MethodPatch, "/account/api/chats/"+created.ID, map[string]interface{}{
		"title": "tools",
		"tool_settings": map[string]interface{}{
			"sandbox/run_python": map[string]interface{}{"enabled": true, "network_enabled": false},
		},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"sandbox/run_python":{"enabled":true,"network_enabled":false}`) {
		t.Errorf("patch set: %d %s", rec.Code, rec.Body.String())
	}
}

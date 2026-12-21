package restapi_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"searchengine/internal/adapters/restapi"
	"searchengine/internal/domain"
)

func getIndexSearch(h *restapi.Handler, method, target, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	if key != "" {
		req.Header.Set("X-Internal-API-Key", key)
	}
	rec := httptest.NewRecorder()
	h.RoutesSearch().ServeHTTP(rec, req)
	return rec
}

func TestHandleIndexSearch_Success(t *testing.T) {
	fs := &fakeSearch{results: []domain.SearchResult{{URL: "http://a", Title: "A", Score: 1}}}
	h := restapi.New(restapi.Config{Search: fs, InternalVisionAPIKey: "k"})
	rec := getIndexSearch(h, http.MethodGet, "/search/api/index?q=katzen&top_k=3&sort=recency", "k")
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if fs.gotQ != "katzen" || fs.gotOpts.TopK != 3 || fs.gotOpts.Sort != "recency" {
		t.Errorf("unexpected search args: %q %+v", fs.gotQ, fs.gotOpts)
	}
	if !strings.Contains(rec.Body.String(), `"url":"http://a"`) {
		t.Errorf("results missing from body: %s", rec.Body.String())
	}
}

func TestHandleIndexSearch_TopKIsCapped(t *testing.T) {
	fs := &fakeSearch{}
	h := restapi.New(restapi.Config{Search: fs, InternalVisionAPIKey: "k"})
	if rec := getIndexSearch(h, http.MethodGet, "/search/api/index?q=x&top_k=500", "k"); rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	if fs.gotOpts.TopK != 20 {
		t.Errorf("want top_k capped to 20, got %d", fs.gotOpts.TopK)
	}
}

func TestHandleIndexSearch_Refusals(t *testing.T) {
	fs := &fakeSearch{}
	cases := []struct {
		name   string
		cfg    restapi.Config
		method string
		key    string
		want   int
	}{
		{"wrong method", restapi.Config{Search: fs, InternalVisionAPIKey: "k"}, http.MethodPost, "k", http.StatusMethodNotAllowed},
		{"no key sent", restapi.Config{Search: fs, InternalVisionAPIKey: "k"}, http.MethodGet, "", http.StatusUnauthorized},
		{"wrong key", restapi.Config{Search: fs, InternalVisionAPIKey: "k"}, http.MethodGet, "nope", http.StatusUnauthorized},
		{"no key configured", restapi.Config{Search: fs}, http.MethodGet, "anything", http.StatusUnauthorized},
		{"search not wired", restapi.Config{InternalVisionAPIKey: "k"}, http.MethodGet, "k", http.StatusServiceUnavailable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := getIndexSearch(restapi.New(c.cfg), c.method, "/search/api/index?q=x", c.key)
			if rec.Code != c.want {
				t.Errorf("want %d, got %d", c.want, rec.Code)
			}
		})
	}
}

func TestHandleIndexSearch_SearchErrorIs400(t *testing.T) {
	fs := &fakeSearch{err: errors.New("bad query")}
	h := restapi.New(restapi.Config{Search: fs, InternalVisionAPIKey: "k"})
	if rec := getIndexSearch(h, http.MethodGet, "/search/api/index?q=%22", "k"); rec.Code != http.StatusBadRequest {
		t.Errorf("want 400, got %d", rec.Code)
	}
}

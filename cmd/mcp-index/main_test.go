package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func connectedTestServer(t *testing.T, ic *indexClient) *mcp.ClientSession {
	t.Helper()
	server := newServer(ic)
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1"}, nil)
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	ctx := context.Background()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("connecting server: %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })
	clientSession, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("connecting client: %v", err)
	}
	t.Cleanup(func() { _ = clientSession.Close() })
	return clientSession
}

func textContent(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	if len(result.Content) != 1 {
		t.Fatalf("expected 1 content block, got %d: %+v", len(result.Content), result.Content)
	}
	tc, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected text content, got %T", result.Content[0])
	}
	return tc.Text
}

func TestTruncate(t *testing.T) {
	if got := truncate("abc", 5); got != "abc" {
		t.Errorf("short string changed: %q", got)
	}
	if got := truncate("abcdef", 3); got != "abc... (truncated)" {
		t.Errorf("long string: %q", got)
	}
}

func TestOnlyTheSearchToolIsListed(t *testing.T) {
	cs := connectedTestServer(t, &indexClient{baseURL: "http://unused", apiKey: "k", http: http.DefaultClient})
	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 1 || tools.Tools[0].Name != "search" {
		t.Errorf("want exactly the search tool, got %+v", tools.Tools)
	}
}

func callSearch(t *testing.T, cs *mcp.ClientSession, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "search", Arguments: args})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	return res
}

func TestSearchTool_ReturnsTheSearchResponse(t *testing.T) {
	var gotKey, gotQ, gotTopK string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey, gotQ, gotTopK = r.Header.Get("X-Internal-API-Key"), r.URL.Query().Get("q"), r.URL.Query().Get("top_k")
		if r.URL.Path != "/search/api/index" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"query":"raft","results":[{"url":"http://a"}]}`))
	}))
	defer srv.Close()
	cs := connectedTestServer(t, &indexClient{baseURL: srv.URL, apiKey: "k", http: srv.Client()})

	res := callSearch(t, cs, map[string]any{"query": "raft consensus", "top_k": 3})
	if res.IsError || !strings.Contains(textContent(t, res), `"url":"http://a"`) {
		t.Fatalf("unexpected result: %+v", res)
	}
	if gotKey != "k" || gotQ != "raft consensus" || gotTopK != "3" {
		t.Errorf("request carried key=%q q=%q top_k=%q", gotKey, gotQ, gotTopK)
	}
}

func TestSearchTool_DefaultsAndClampsTopK(t *testing.T) {
	var topKs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		topKs = append(topKs, r.URL.Query().Get("top_k"))
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	cs := connectedTestServer(t, &indexClient{baseURL: srv.URL, apiKey: "k", http: srv.Client()})
	for _, args := range []map[string]any{{"query": "a"}, {"query": "a", "top_k": 999}} {
		if res := callSearch(t, cs, args); res.IsError {
			t.Fatalf("unexpected error: %+v", res)
		}
	}
	if len(topKs) != 2 || topKs[0] != "5" || topKs[1] != "20" {
		t.Errorf("want top_k 5 then 20, got %v", topKs)
	}
}

func TestSearchTool_Errors(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte("nope"))
	}))
	defer srv.Close()
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()

	cases := []struct {
		name    string
		index   *indexClient
		status  int
		query   string
		wantMsg string
	}{
		{"not wired", nil, 0, "x", "not configured"},
		{"no key", &indexClient{baseURL: srv.URL, http: srv.Client()}, 0, "x", "not configured"},
		{"empty query", &indexClient{baseURL: srv.URL, apiKey: "k", http: srv.Client()}, http.StatusOK, " ", "must not be empty"},
		{"server error", &indexClient{baseURL: srv.URL, apiKey: "k", http: srv.Client()}, http.StatusUnauthorized, "x", "status 401"},
		{"unreachable", &indexClient{baseURL: deadURL, apiKey: "k", http: &http.Client{}}, 0, "x", "calling the index"},
		{"bad url", &indexClient{baseURL: "http://bad host", apiKey: "k", http: &http.Client{}}, 0, "x", "building index request"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			status = c.status
			if status == 0 {
				status = http.StatusOK
			}
			cs := connectedTestServer(t, c.index)
			res := callSearch(t, cs, map[string]any{"query": c.query})
			if !res.IsError || !strings.Contains(textContent(t, res), c.wantMsg) {
				t.Errorf("want error containing %q, got %+v", c.wantMsg, res)
			}
		})
	}
}

func TestSearchTool_TruncatedBodyIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte("short"))
	}))
	defer srv.Close()
	cs := connectedTestServer(t, &indexClient{baseURL: srv.URL, apiKey: "k", http: srv.Client()})
	res := callSearch(t, cs, map[string]any{"query": "x"})
	if !res.IsError || !strings.Contains(textContent(t, res), "reading the index response") {
		t.Errorf("want a read error, got %+v", res)
	}
}

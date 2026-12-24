// Command mcp-index is a first-party MCP server exposing one tool, "search":
// a hybrid (keyword + semantic) search over this deployment's own crawled
// index, through search-server's internal /search/api/index route.
// Spawned as a stdio subprocess by internal/adapters/mcpclient, not a
// systemd service. Unlike mcp-web's web_search it never leaves the host and
// only knows pages this instance's crawler has indexed.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"searchengine/internal/bootstrap"
)

const (
	// callTimeout bounds one search-server call. 30s, not 10s: a hybrid
	// query's semantic leg embeds the query text via the configured chat
	// embedding endpoint before BM25/vector search even runs, and that
	// round trip alone can exceed 10s under real load (observed live:
	// several real queries timed out here with no server-side error at
	// all -- h.search.Search was just still running when this client gave
	// up waiting for response headers).
	callTimeout = 30 * time.Second
	// maxResponseBytes caps how much of a response is ever read.
	maxResponseBytes = 1 << 20
	defaultTopK      = 5
	maxTopK          = 20
)

type searchArgs struct {
	Query string `json:"query" jsonschema:"the search query; supports +required, -excluded, \"exact phrase\" and site:host terms"`
	TopK  int    `json:"top_k,omitempty" jsonschema:"how many results to return (default 5, at most 20)"`
}

// indexClient reaches search-server: its own base URL plus the shared
// internal key (CHAT_VISION_INTERNAL_API_KEY, which application.ChatService
// puts in every spawned MCP process's environment).
type indexClient struct {
	baseURL string
	apiKey  string
	http    *http.Client
}

func main() {
	baseURL := flag.String("base-url", "http://127.0.0.1:8080", "search-server's own base URL")
	flag.Parse()
	ic := &indexClient{
		baseURL: strings.TrimRight(*baseURL, "/"),
		apiKey:  bootstrap.GetEnv("CHAT_VISION_INTERNAL_API_KEY", ""),
		http:    &http.Client{Timeout: callTimeout},
	}
	if err := newServer(ic).Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		log.Fatal(err)
	}
}

// newServer builds the mcp.Server, factored out of main so a test can
// connect via an in-memory transport instead of a real stdio subprocess.
func newServer(ic *indexClient) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "mcp-index", Version: "1"}, nil)
	mcp.AddTool(server, &mcp.Tool{
		Name: "search",
		Description: "Search this deployment's OWN crawled index of web pages (the documents its crawler has " +
			"fetched and indexed), using the same hybrid keyword and semantic ranking as the site's search page. " +
			"Use it for questions about content this instance may already hold, or to look up a page that was " +
			"crawled on purpose, and before reaching for web_search when the answer is likely in the index. Each " +
			"result has a url, title, snippet and score. It only knows pages that were crawled, so an empty " +
			"result does not mean the web lacks the answer -- fall back to web_search if it is available. Fetch " +
			"the page with web_fetch when a snippet is not enough.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, args searchArgs) (*mcp.CallToolResult, any, error) {
		text, err := ic.search(ctx, args.Query, args.TopK)
		if err != nil {
			return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}},
			}, nil, nil
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
	})
	return server
}

// search calls search-server's internal /search/api/index route and returns
// the JSON body ({"query":..., "results":[...]}) as text.
func (ic *indexClient) search(ctx context.Context, query string, topK int) (string, error) {
	if ic == nil || ic.apiKey == "" {
		return "", fmt.Errorf("index search is not configured on this deployment (no internal API key)")
	}
	if strings.TrimSpace(query) == "" {
		return "", fmt.Errorf("query must not be empty")
	}
	if topK <= 0 {
		topK = defaultTopK
	}
	if topK > maxTopK {
		topK = maxTopK
	}
	u := ic.baseURL + "/search/api/index?" + url.Values{
		"q":     {query},
		"top_k": {strconv.Itoa(topK)},
	}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", fmt.Errorf("building index request: %w", err)
	}
	req.Header.Set("X-Internal-API-Key", ic.apiKey)
	resp, err := ic.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("calling the index: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return "", fmt.Errorf("reading the index response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("index search returned status %d: %s", resp.StatusCode, truncate(strings.TrimSpace(string(body)), 500))
	}
	return string(body), nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "... (truncated)"
}

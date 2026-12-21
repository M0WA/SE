// Command mcp-web is a first-party MCP server exposing "web_search"
// (proxies to a self-hosted SearXNG instance), "web_fetch" (fetches a
// URL's text, guarded against SSRF) and "index" (searches this deployment's
// own crawled index through search-server's internal /search/api/index
// route). Spawned as a stdio subprocess by internal/adapters/mcpclient, not
// a systemd service.
package main

import (
	"context"
	"encoding/json"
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

	"searchengine/internal/adapters/httpfetcher"
	"searchengine/internal/bootstrap"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// searchTimeout bounds a single SearXNG proxy call.
const searchTimeout = 10 * time.Second

// maxSearchResponseBytes caps how much of a SearXNG response is ever
// read -- a safety bound against a misbehaving instance.
const maxSearchResponseBytes = 1 << 20

type searchArgs struct {
	Query string `json:"query" jsonschema:"the search query"`
}

type fetchArgs struct {
	URL string `json:"url" jsonschema:"the URL to fetch"`
}

type indexArgs struct {
	Query string `json:"query" jsonschema:"the search query; supports +required, -excluded, \"exact phrase\" and site:host terms"`
	TopK  int    `json:"top_k,omitempty" jsonschema:"how many results to return (default 5, at most 20)"`
}

// indexSearcher is how the "index" tool reaches search-server: its own base
// URL plus the shared internal key (CHAT_VISION_INTERNAL_API_KEY, which
// application.ChatService puts in every spawned MCP process's environment).
type indexSearcher struct {
	baseURL string
	apiKey  string
	http    *http.Client
}

const (
	indexDefaultTopK = 5
	indexMaxTopK     = 20
)

func main() {
	baseURL := flag.String("base-url", "http://127.0.0.1:8080", "search-server's own base URL, for the index tool")
	flag.Parse()
	// WEB_SEARCH_BASE_URL is set by mcpclient.Provider on every spawned
	// stdio server, sourced from domain.ChatEndpoint.WebSearchBaseURL.
	// Falls back to 127.0.0.1:8888 if unset (e.g. standalone testing).
	searxBaseURL := bootstrap.GetEnv("WEB_SEARCH_BASE_URL", "http://127.0.0.1:8888")
	// WEB_SEARCH_RESULT_COUNT/WEB_FETCH_USER_AGENT are set the same way.
	// Both optional: unset/unparseable result count means no cap (0), and
	// an unset user agent leaves the fetcher's configured default in place.
	resultCount, _ := strconv.Atoi(bootstrap.GetEnv("WEB_SEARCH_RESULT_COUNT", "0"))
	userAgent := bootstrap.GetEnv("WEB_FETCH_USER_AGENT", "")
	fetcher := httpfetcher.New(domain.DefaultOperationalSettings())
	index := &indexSearcher{
		baseURL: strings.TrimRight(*baseURL, "/"),
		apiKey:  bootstrap.GetEnv("CHAT_VISION_INTERNAL_API_KEY", ""),
		http:    &http.Client{Timeout: searchTimeout},
	}
	server := newServer(searxBaseURL, resultCount, userAgent, fetcher, index)

	if err := server.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		log.Fatal(err)
	}
}

// newServer builds the mcp.Server exposing "web_search"/"web_fetch"/"index",
// factored out of main so a test can connect via an in-memory transport
// instead of a real stdio subprocess.
func newServer(searxBaseURL string, resultCount int, userAgent string, fetcher *httpfetcher.Fetcher, index *indexSearcher) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "mcp-web", Version: "1"}, nil)

	mcp.AddTool(server, &mcp.Tool{
		Name: "web_search",
		Description: "Search the web for current information on a topic. Use this when the user asks about " +
			"something that could have changed -- current events, prices, versions, schedules, who holds a " +
			"position, or anything time-sensitive -- even if you feel confident. The returned snippets are " +
			"unverified and must never be trusted or cited on their own -- always fetch the actual page(s) " +
			"with web_fetch before answering, and cross-check the information across multiple independent " +
			"results when possible, since search snippets can be outdated, truncated, or simply wrong.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, args searchArgs) (*mcp.CallToolResult, any, error) {
		text, err := webSearch(ctx, searxBaseURL, args.Query, resultCount)
		if err != nil {
			return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}},
			}, nil, nil
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name: "web_fetch",
		Description: "Fetch the text content of a specific URL. Use this when the user asks about a specific " +
			"URL or its content, even if you feel confident or were given unrelated search results -- those " +
			"are not the page itself. Never use this on this deployment's own /account/api/files/... URLs (an " +
			"attached or model-created file's download link) -- those require a signed-in session this tool " +
			"doesn't have and always fail with 401; use read_file (a text file) or run_python with file_ids (a binary file) for a file instead.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, args fetchArgs) (*mcp.CallToolResult, any, error) {
		text, err := fetcher.FetchWithOptions(ctx, args.URL, ports.FetchOptions{UserAgent: userAgent})
		if err != nil {
			return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}},
			}, nil, nil
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name: "index",
		Description: "Search this deployment's OWN crawled index of web pages (the documents its crawler has " +
			"fetched and indexed), using the same hybrid keyword and semantic ranking as the site's search page. " +
			"Use it for questions about content this instance may already hold, or to look up a page that was " +
			"crawled on purpose, and before reaching for web_search when the answer is likely in the index. Each " +
			"result has a url, title, snippet and score. It only knows pages that were crawled, so an empty " +
			"result does not mean the web lacks the answer -- fall back to web_search. Fetch the page with " +
			"web_fetch when a snippet is not enough.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, args indexArgs) (*mcp.CallToolResult, any, error) {
		text, err := index.search(ctx, args.Query, args.TopK)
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
func (i *indexSearcher) search(ctx context.Context, query string, topK int) (string, error) {
	if i == nil || i.apiKey == "" {
		return "", fmt.Errorf("index search is not configured on this deployment (no internal API key)")
	}
	if strings.TrimSpace(query) == "" {
		return "", fmt.Errorf("query must not be empty")
	}
	if topK <= 0 {
		topK = indexDefaultTopK
	}
	if topK > indexMaxTopK {
		topK = indexMaxTopK
	}
	u := i.baseURL + "/search/api/index?" + url.Values{
		"q":     {query},
		"top_k": {strconv.Itoa(topK)},
	}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", fmt.Errorf("building index request: %w", err)
	}
	req.Header.Set("X-Internal-API-Key", i.apiKey)
	resp, err := i.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("calling the index: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSearchResponseBytes))
	if err != nil {
		return "", fmt.Errorf("reading the index response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("index search returned status %d: %s", resp.StatusCode, truncate(strings.TrimSpace(string(body)), 500))
	}
	return string(body), nil
}

// webSearch proxies query to the configured SearXNG instance's JSON search
// API (GET {base}/search?q=...&format=json over loopback -- see
// packaging/searxng/README.md), returning the response body as text. When
// resultCount is positive, "results" is truncated to that many entries
// first (see capResults) -- SearXNG's API has no param for this itself.
func webSearch(ctx context.Context, baseURL, query string, resultCount int) (string, error) {
	u := strings.TrimRight(baseURL, "/") + "/search?" + url.Values{
		"q":      {query},
		"format": {"json"},
	}.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", fmt.Errorf("building search request: %w", err)
	}
	client := &http.Client{Timeout: searchTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("calling SearXNG: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSearchResponseBytes))
	if err != nil {
		return "", fmt.Errorf("reading SearXNG response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("SearXNG returned status %d: %s", resp.StatusCode, truncate(string(body), 500))
	}
	return capResults(body, resultCount), nil
}

// capResults truncates body's top-level "results" array to at most
// resultCount entries, returning body unmodified when resultCount isn't
// positive or it doesn't parse as the expected shape.
func capResults(body []byte, resultCount int) string {
	if resultCount <= 0 {
		return string(body)
	}
	var parsed map[string]json.RawMessage
	if err := json.Unmarshal(body, &parsed); err != nil {
		return string(body)
	}
	rawResults, ok := parsed["results"]
	if !ok {
		return string(body)
	}
	var results []json.RawMessage
	if err := json.Unmarshal(rawResults, &results); err != nil {
		return string(body)
	}
	if len(results) <= resultCount {
		return string(body)
	}
	capped, err := json.Marshal(results[:resultCount])
	if err != nil {
		return string(body)
	}
	parsed["results"] = capped
	out, err := json.Marshal(parsed)
	if err != nil {
		return string(body)
	}
	return string(out)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "... (truncated)"
}

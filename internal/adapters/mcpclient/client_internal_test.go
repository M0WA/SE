package mcpclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	gosdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"searchengine/internal/domain"
)

// TestConnect_HTTPTransport_CallToolNotBoundByConnectTimeout is the
// regression test for a real bug: connect's "http" branch used to build its
// http.Client with Timeout: connectTimeout, and the go-sdk reuses that same
// client for every request over the session's whole lifetime, not just
// Connect -- so a real CallTool round trip (bounded by its own much longer
// callTimeout, 5 minutes) was ALSO capped at connectTimeout (10s) by the
// underlying http.Client, failing with "Client.Timeout exceeded while
// awaiting headers" long before callTimeout or any server-side timeout
// (e.g. the mcp-relay's own 4-minute wait for a host-agent's result) ever
// got a chance to matter. Shrinks connectTimeout (a var for exactly this)
// well below a deliberately slow tool handler's own delay, then proves the
// call still succeeds -- it would have failed with the pre-fix code.
func TestConnect_HTTPTransport_CallToolNotBoundByConnectTimeout(t *testing.T) {
	orig := connectTimeout
	connectTimeout = 20 * time.Millisecond
	defer func() { connectTimeout = orig }()

	slowDelay := 150 * time.Millisecond // comfortably longer than the shrunk connectTimeout
	server := gosdkmcp.NewServer(&gosdkmcp.Implementation{Name: "slow-helper", Version: "1"}, nil)
	type slowArgs struct{}
	gosdkmcp.AddTool(server, &gosdkmcp.Tool{Name: "slow", Description: "Replies after a delay."},
		func(ctx context.Context, req *gosdkmcp.CallToolRequest, args slowArgs) (*gosdkmcp.CallToolResult, any, error) {
			time.Sleep(slowDelay)
			return &gosdkmcp.CallToolResult{Content: []gosdkmcp.Content{&gosdkmcp.TextContent{Text: "done"}}}, nil, nil
		})
	handler := gosdkmcp.NewStreamableHTTPHandler(func(*http.Request) *gosdkmcp.Server { return server }, &gosdkmcp.StreamableHTTPOptions{Stateless: true})
	srv := httptest.NewServer(handler)
	defer srv.Close()

	mcpServer := domain.MCPServer{ID: "s1", Name: "slow", Transport: "http", BaseURL: srv.URL, Enabled: true}
	p := New()
	session, tools := p.Open(context.Background(), []domain.MCPServer{mcpServer}, nil)
	t.Cleanup(session.Close)
	if len(tools) != 1 || tools[0].Name != "slow" {
		t.Fatalf("expected the 'slow' tool discovered, got %+v", tools)
	}

	out, err := session.CallTool(context.Background(), "slow", "{}")
	if err != nil {
		t.Fatalf("CallTool: expected success (a call slower than connectTimeout but within callTimeout must not fail), got: %v", err)
	}
	if out != "done" {
		t.Errorf("expected %q, got %q", "done", out)
	}
}

package mcpclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
	"time"

	gosdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"searchengine/internal/domain"
)

// TestMinimalStdioEnv_ForwardsTMPDIR is the regression test for a real bug:
// a stdio MCP server spawned under a ProtectSystem=strict systemd unit
// inherited no TMPDIR, so a tool like mcp-sandbox that calls os.MkdirTemp("",
// ...) fell back to Go's hardcoded "/tmp" default -- which that hardening
// makes read-only -- instead of the deployment's own writable TMPDIR. See
// packaging/searchengine.env's TMPDIR and this package's connect doc comment.
func TestMinimalStdioEnv_ForwardsTMPDIR(t *testing.T) {
	t.Setenv("TMPDIR", "/var/lib/searchengine/tmp")

	env := minimalStdioEnv(map[string]string{"FOO": "bar"})

	if !slices.Contains(env, "TMPDIR=/var/lib/searchengine/tmp") {
		t.Errorf("expected TMPDIR to be forwarded, got %v", env)
	}
}

// TestMinimalStdioEnv_NoTMPDIRSet_OmitsIt covers the branch where the
// parent process itself has no TMPDIR set (e.g. local dev, CI) -- the
// spawned process should fall back to Go's own default, not get a bogus
// "TMPDIR=" entry.
func TestMinimalStdioEnv_NoTMPDIRSet_OmitsIt(t *testing.T) {
	orig, hadOrig := os.LookupEnv("TMPDIR")
	os.Unsetenv("TMPDIR")
	defer func() {
		if hadOrig {
			os.Setenv("TMPDIR", orig)
		}
	}()

	env := minimalStdioEnv(nil)

	for _, kv := range env {
		if len(kv) >= 7 && kv[:7] == "TMPDIR=" {
			t.Errorf("expected no TMPDIR entry when unset, got %v", env)
		}
	}
}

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

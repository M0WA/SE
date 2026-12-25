package mcpclient_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"searchengine/internal/adapters/mcpclient"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// TestHelperMCPServer is not a real test -- it's a stdio MCP server spawned
// as a subprocess by re-executing this test binary with
// "-test.run=TestHelperMCPServer" and MCP_TEST_STDIO_HELPER=1 (see
// stdioServerCommand); a normal `go test` run skips it immediately. Mirrors
// os/exec's "TestHelperProcess" pattern, the only realistic way to exercise
// mcpclient's real "stdio" transport without a separately-built binary.
func TestHelperMCPServer(t *testing.T) {
	if os.Getenv("MCP_TEST_STDIO_HELPER") != "1" {
		t.Skip("not invoked as the stdio helper subprocess")
	}

	type echoArgs struct {
		Message string `json:"message" jsonschema:"message to echo back"`
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "test-helper", Version: "1"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "echo", Description: "Echoes the message back, with a configured env var appended."},
		func(ctx context.Context, req *mcp.CallToolRequest, args echoArgs) (*mcp.CallToolResult, any, error) {
			text := args.Message + "|" + os.Getenv("MCP_TEST_ENV_VALUE")
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
		})
	mcp.AddTool(server, &mcp.Tool{Name: "always_error", Description: "Always returns a tool-level error."},
		func(ctx context.Context, req *mcp.CallToolRequest, args echoArgs) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "boom"}}}, nil, nil
		})
	type getEnvArgs struct {
		Key string `json:"key" jsonschema:"environment variable name to look up in this process's own environment"`
	}
	mcp.AddTool(server, &mcp.Tool{Name: "get_env", Description: "Returns this process's own value of the named environment variable (empty if unset)."},
		func(ctx context.Context, req *mcp.CallToolRequest, args getEnvArgs) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: os.Getenv(args.Key)}}}, nil, nil
		})

	// os.Exit skips the go test summary line, which would otherwise
	// corrupt the JSON-RPC stream on stdout.
	_ = server.Run(context.Background(), &mcp.StdioTransport{})
	os.Exit(0)
}

// stdioServerCommand returns the Command/Args that make mcpclient spawn
// THIS test binary and land in TestHelperMCPServer's real branch --
// env["MCP_TEST_STDIO_HELPER"]="1" (merged into the child's environment by
// Provider.Open/connect, same as any other admin-configured env) is what
// actually selects that branch.
func stdioServerCommand() (string, []string) {
	return os.Args[0], []string{"-test.run=TestHelperMCPServer"}
}

func TestProvider_Open_StdioTool_CallSucceeds(t *testing.T) {
	command, args := stdioServerCommand()
	server := domain.MCPServer{ID: "s1", Name: "helper", Transport: "stdio", Command: command, Args: args, Enabled: true}

	p := mcpclient.New()
	session, tools := p.Open(context.Background(), []domain.MCPServer{server}, map[string]string{
		"MCP_TEST_STDIO_HELPER": "1",
		"MCP_TEST_ENV_VALUE":    "hello-env",
	})
	t.Cleanup(session.Close)

	if len(tools) != 3 {
		t.Fatalf("expected 3 discovered tools, got %+v", tools)
	}
	var found bool
	for _, tool := range tools {
		if tool.Name == "echo" {
			found = true
			if tool.ServerID != "s1" || tool.ServerName != "helper" {
				t.Errorf("expected the tool tagged with its origin server, got %+v", tool)
			}
		}
	}
	if !found {
		t.Fatalf("expected an 'echo' tool discovered, got %+v", tools)
	}

	out, err := session.CallTool(context.Background(), "echo", `{"message":"hi"}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "hi|hello-env" {
		t.Errorf("expected the echoed message plus the env var value, got %q", out)
	}
}

// TestProvider_Open_StdioProcess_DoesNotInheritParentEnv proves the fix for
// a real secret-leak bug: connect's "stdio" branch used to build the
// child's environment with os.Environ() (this whole test process's own
// environment) plus the admin-configured env map appended on top, so a
// spawned stdio MCP server inherited everything this process happened to
// have set -- including, in production, DB_DSN and
// SETTINGS_ENCRYPTION_KEY. A variable set here via t.Setenv (this test
// process's own environment, standing in for a parent-only secret the
// child has no business seeing) must never reach the spawned process.
func TestProvider_Open_StdioProcess_DoesNotInheritParentEnv(t *testing.T) {
	t.Setenv("MCP_TEST_PARENT_ONLY_SECRET", "leaked-secret-value")

	command, args := stdioServerCommand()
	server := domain.MCPServer{ID: "s1", Name: "helper", Transport: "stdio", Command: command, Args: args, Enabled: true}

	p := mcpclient.New()
	session, _ := p.Open(context.Background(), []domain.MCPServer{server}, map[string]string{
		"MCP_TEST_STDIO_HELPER": "1",
	})
	t.Cleanup(session.Close)

	out, err := session.CallTool(context.Background(), "get_env", `{"key":"MCP_TEST_PARENT_ONLY_SECRET"}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "" {
		t.Errorf("expected the spawned process to NOT inherit this test process's own MCP_TEST_PARENT_ONLY_SECRET, got %q", out)
	}
}

func TestProvider_Open_Disabled_SkippedEntirely(t *testing.T) {
	command, args := stdioServerCommand()
	server := domain.MCPServer{ID: "s1", Name: "helper", Transport: "stdio", Command: command, Args: args, Enabled: false}

	p := mcpclient.New()
	session, tools := p.Open(context.Background(), []domain.MCPServer{server}, nil)
	t.Cleanup(session.Close)

	if len(tools) != 0 {
		t.Fatalf("expected no tools discovered for a disabled server, got %+v", tools)
	}
}

func TestProvider_Open_UnknownTransport_SkippedNotFatal(t *testing.T) {
	server := domain.MCPServer{ID: "s1", Name: "bad", Transport: "carrier-pigeon", Enabled: true}

	p := mcpclient.New()
	session, tools := p.Open(context.Background(), []domain.MCPServer{server}, nil)
	t.Cleanup(session.Close)

	if session == nil {
		t.Fatal("expected a non-nil session even when every server fails to connect")
	}
	if len(tools) != 0 {
		t.Fatalf("expected no tools for an unknown transport, got %+v", tools)
	}
}

func TestProvider_Open_ConnectionFailure_SkippedNotFatal(t *testing.T) {
	server := domain.MCPServer{ID: "s1", Name: "missing", Transport: "stdio", Command: "/no/such/binary-xyz", Enabled: true}

	p := mcpclient.New()
	session, tools := p.Open(context.Background(), []domain.MCPServer{server}, nil)
	t.Cleanup(session.Close)

	if len(tools) != 0 {
		t.Fatalf("expected no tools when the command can't even be spawned, got %+v", tools)
	}
}

// TestProvider_Open_SelfServiceStdio_RefusedEvenWithAValidCommand proves a
// SelfService=true server pointed at a real, working stdio helper is still
// refused (the refusal is about SelfService, not a connection failure).
func TestProvider_Open_SelfServiceStdio_RefusedEvenWithAValidCommand(t *testing.T) {
	command, args := stdioServerCommand()
	server := domain.MCPServer{ID: "s1", Name: "helper", Transport: "stdio", Command: command, Args: args, Enabled: true, SelfService: true}

	p := mcpclient.New()
	session, tools := p.Open(context.Background(), []domain.MCPServer{server}, map[string]string{"MCP_TEST_STDIO_HELPER": "1"})
	t.Cleanup(session.Close)

	if len(tools) != 0 {
		t.Fatalf("expected no tools discovered for a self-service stdio server, got %+v", tools)
	}
}

// newToolHTTPServer spins up a minimal Streamable-HTTP MCP server exposing
// one "echo_<suffix>"-style reply tool for each name given, each returning
// "<suffix>:<message>" so a test can tell which server actually answered a
// CallTool -- used to build the two-colliding-servers collision tests
// below without needing two separate stdio helper binaries.
func newToolHTTPServer(t *testing.T, suffix string, toolNames ...string) *httptest.Server {
	t.Helper()
	server := mcp.NewServer(&mcp.Implementation{Name: "collision-helper-" + suffix, Version: "1"}, nil)
	type echoArgs struct {
		Message string `json:"message"`
	}
	for _, name := range toolNames {
		mcp.AddTool(server, &mcp.Tool{Name: name, Description: "test tool"},
			func(ctx context.Context, req *mcp.CallToolRequest, args echoArgs) (*mcp.CallToolResult, any, error) {
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: suffix + ":" + args.Message}}}, nil, nil
			})
	}
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

// TestProvider_Open_ToolNameCollision_BothReachable proves two active
// servers each exposing a tool named "shared" no longer shadow one
// another the way the old "skip the later one" behavior did: both are
// discovered, both are CallTool-able, and each routes to its own server's
// connection -- the regression test for the fix. The first server's
// "shared" registration keeps its bare name (ModelName == Name ==
// "shared"); the second server's gets a disambiguated ModelName. Each
// server's own non-colliding tool ("only_a"/"only_b") is unaffected,
// proving disambiguation applies only to the specific colliding pair.
func TestProvider_Open_ToolNameCollision_BothReachable(t *testing.T) {
	srvA := newToolHTTPServer(t, "a", "shared", "only_a")
	srvB := newToolHTTPServer(t, "b", "shared", "only_b")
	first := domain.MCPServer{ID: "s1", Name: "first", Transport: "http", BaseURL: srvA.URL, Enabled: true}
	second := domain.MCPServer{ID: "s2", Name: "second", Transport: "http", BaseURL: srvB.URL, Enabled: true}

	p := mcpclient.New()
	session, tools := p.Open(context.Background(), []domain.MCPServer{first, second}, nil)
	t.Cleanup(session.Close)

	if len(tools) != 4 {
		t.Fatalf("expected all 4 tools discovered (2 per server), got %+v", tools)
	}

	byKey := map[[2]string]domain.MCPTool{}
	for _, tool := range tools {
		byKey[[2]string{tool.ServerID, tool.Name}] = tool
	}
	sharedA, sharedB := byKey[[2]string{"s1", "shared"}], byKey[[2]string{"s2", "shared"}]
	onlyA, onlyB := byKey[[2]string{"s1", "only_a"}], byKey[[2]string{"s2", "only_b"}]

	if sharedA.ModelName != "shared" {
		t.Errorf("expected the FIRST server's colliding tool to keep its bare name unchanged, got ModelName %q", sharedA.ModelName)
	}
	if sharedB.ModelName == "" || sharedB.ModelName == "shared" {
		t.Errorf("expected the SECOND server's colliding tool to get a disambiguated ModelName, got %q", sharedB.ModelName)
	}
	if onlyA.ModelName != "only_a" || onlyB.ModelName != "only_b" {
		t.Errorf("expected each server's own non-colliding tool to keep its bare name, got %q / %q", onlyA.ModelName, onlyB.ModelName)
	}

	// Both "shared" tools must still be independently callable, each
	// routing to its OWN server's connection -- not just discovered/listed.
	outA, err := session.CallTool(context.Background(), sharedA.ModelName, `{"message":"hi"}`)
	if err != nil {
		t.Fatalf("unexpected error calling the first server's tool: %v", err)
	}
	if outA != "a:hi" {
		t.Errorf("expected the first server's own response, got %q", outA)
	}
	outB, err := session.CallTool(context.Background(), sharedB.ModelName, `{"message":"hi"}`)
	if err != nil {
		t.Fatalf("unexpected error calling the second server's tool: %v", err)
	}
	if outB != "b:hi" {
		t.Errorf("expected the second server's own response, got %q", outB)
	}
}

func TestSession_CallTool_UnknownToolName(t *testing.T) {
	p := mcpclient.New()
	session, _ := p.Open(context.Background(), nil, nil)
	t.Cleanup(session.Close)

	_, err := session.CallTool(context.Background(), "no_such_tool", "")
	if err == nil {
		t.Fatal("expected an error for an unrouteable tool name")
	}
}

func TestSession_CallTool_ToolLevelErrorSurfaced(t *testing.T) {
	command, args := stdioServerCommand()
	server := domain.MCPServer{ID: "s1", Name: "helper", Transport: "stdio", Command: command, Args: args, Enabled: true}

	p := mcpclient.New()
	session, _ := p.Open(context.Background(), []domain.MCPServer{server}, map[string]string{"MCP_TEST_STDIO_HELPER": "1"})
	t.Cleanup(session.Close)

	_, err := session.CallTool(context.Background(), "always_error", `{"message":"x"}`)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected the tool's own error text surfaced, got %v", err)
	}
}

func TestSession_CallTool_InvalidArgumentsJSON(t *testing.T) {
	command, args := stdioServerCommand()
	server := domain.MCPServer{ID: "s1", Name: "helper", Transport: "stdio", Command: command, Args: args, Enabled: true}

	p := mcpclient.New()
	session, _ := p.Open(context.Background(), []domain.MCPServer{server}, map[string]string{"MCP_TEST_STDIO_HELPER": "1"})
	t.Cleanup(session.Close)

	_, err := session.CallTool(context.Background(), "echo", "{not json")
	if err == nil {
		t.Fatal("expected an error for arguments that aren't valid JSON")
	}
}

func TestProvider_Open_HTTPTransport_BearerHeaderSent(t *testing.T) {
	var gotAuth string
	server := mcp.NewServer(&mcp.Implementation{Name: "http-helper", Version: "1"}, nil)
	type pingArgs struct{}
	mcp.AddTool(server, &mcp.Tool{Name: "ping", Description: "Replies pong."},
		func(ctx context.Context, req *mcp.CallToolRequest, args pingArgs) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong"}}}, nil, nil
		})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		handler.ServeHTTP(w, r)
	}))
	defer srv.Close()

	// SelfService: true here too -- proves connect's own "stdio" refusal
	// (see TestProvider_Open_SelfServiceStdio_RefusedEvenWithAValidCommand)
	// is transport-specific, not a blanket ban on self-service servers: a
	// personal server is always "http" in practice, and must keep working
	// normally.
	mcpServer := domain.MCPServer{ID: "s1", Name: "remote", Transport: "http", BaseURL: srv.URL, APIKey: "sk-test", Enabled: true, SelfService: true}
	p := mcpclient.New()
	session, tools := p.Open(context.Background(), []domain.MCPServer{mcpServer}, nil)
	t.Cleanup(session.Close)

	if len(tools) != 1 || tools[0].Name != "ping" {
		t.Fatalf("expected the 'ping' tool discovered over http, got %+v", tools)
	}
	if gotAuth != "Bearer sk-test" {
		t.Errorf("expected the configured API key sent as a Bearer token, got %q", gotAuth)
	}

	out, err := session.CallTool(context.Background(), "ping", "{}")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "pong" {
		t.Errorf("expected 'pong', got %q", out)
	}
}

func TestProvider_Open_HTTPTransport_BlockedURL_SkippedNotFatal(t *testing.T) {
	mcpServer := domain.MCPServer{ID: "s1", Name: "metadata", Transport: "http", BaseURL: "http://169.254.169.254/", Enabled: true}
	p := mcpclient.New()
	session, tools := p.Open(context.Background(), []domain.MCPServer{mcpServer}, nil)
	t.Cleanup(session.Close)

	if len(tools) != 0 {
		t.Fatalf("expected no tools discovered from a blocked (link-local/metadata) endpoint, got %+v", tools)
	}
	if _, err := session.CallTool(context.Background(), "anything", "{}"); err == nil {
		t.Error("expected an error calling a tool that was never registered")
	}
}

// TestProvider_Open_HTTPTransport_ListToolsFailure_SkippedNotFatal proves a
// server that connects/initializes fine but fails the subsequent
// "tools/list" call is skipped (logged, session closed), same as a
// connect-time failure -- never fails the whole Open call.
func TestProvider_Open_HTTPTransport_ListToolsFailure_SkippedNotFatal(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "http-helper", Version: "1"}, nil)
	type pingArgs struct{}
	mcp.AddTool(server, &mcp.Tool{Name: "ping", Description: "Replies pong."},
		func(ctx context.Context, req *mcp.CallToolRequest, args pingArgs) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong"}}}, nil, nil
		})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		// Let the initialize handshake through, but fail the "tools/list"
		// request that follows it -- proving Open's own ListTools error
		// branch, distinct from a connect-time failure.
		if bytes.Contains(body, []byte(`"method":"tools/list"`)) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer srv.Close()

	mcpServer := domain.MCPServer{ID: "s1", Name: "remote", Transport: "http", BaseURL: srv.URL, Enabled: true}
	p := mcpclient.New()
	session, tools := p.Open(context.Background(), []domain.MCPServer{mcpServer}, nil)
	t.Cleanup(session.Close)

	if len(tools) != 0 {
		t.Fatalf("expected no tools discovered when listing tools fails, got %+v", tools)
	}
}

// TestSession_CallTool_TransportErrorSurfaced proves conn.session.CallTool
// itself failing (a transport-level error, not a tool-level IsError
// result) is surfaced as-is -- distinct from
// TestSession_CallTool_ToolLevelErrorSurfaced.
func TestSession_CallTool_TransportErrorSurfaced(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "http-helper", Version: "1"}, nil)
	type pingArgs struct{}
	mcp.AddTool(server, &mcp.Tool{Name: "ping", Description: "Replies pong."},
		func(ctx context.Context, req *mcp.CallToolRequest, args pingArgs) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong"}}}, nil, nil
		})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true})
	srv := httptest.NewServer(handler)

	mcpServer := domain.MCPServer{ID: "s1", Name: "remote", Transport: "http", BaseURL: srv.URL, Enabled: true}
	p := mcpclient.New()
	session, tools := p.Open(context.Background(), []domain.MCPServer{mcpServer}, nil)
	t.Cleanup(session.Close)
	if len(tools) != 1 {
		t.Fatalf("expected the 'ping' tool discovered, got %+v", tools)
	}

	// Pull the rug out from under the now-open session before calling its
	// tool, forcing conn.session.CallTool to fail at the transport level.
	srv.Close()

	_, err := session.CallTool(context.Background(), "ping", "{}")
	if err == nil {
		t.Fatal("expected a transport-level error calling a tool on a now-dead server")
	}
	if strings.Contains(err.Error(), "tool error:") {
		t.Errorf("expected a transport error, not a tool-level IsError result, got %v", err)
	}
}

var _ ports.MCPToolProvider = (*mcpclient.Provider)(nil)
var _ ports.MCPSession = (*mcpclient.Session)(nil)

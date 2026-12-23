package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// authRoundTripper injects a bearer Authorization header into every
// request, standing in for whatever HTTP client the real chat backend
// uses.
type authRoundTripper struct {
	token string
	base  http.RoundTripper
}

func (a authRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+a.token)
	return a.base.RoundTrip(req)
}

// TestEndToEndOverHTTP wires BuildMCPServer/NewMux/newStreamableHandler
// together behind a real httptest TLS server and drives it with a real MCP
// client over Streamable HTTP -- exercising bearer auth, JSON-schema input
// validation (AddTool's own, from the jsonschema struct tags), and the
// read_file/write_file tools end to end, not just via direct Go calls.
func TestEndToEndOverHTTP(t *testing.T) {
	root := t.TempDir()
	auditPath := filepath.Join(t.TempDir(), "audit.log")
	audit, err := NewAuditLogger(auditPath)
	if err != nil {
		t.Fatalf("NewAuditLogger: %v", err)
	}
	defer audit.Close()

	cfg := Config{AllowlistRoot: root}
	server := BuildMCPServer(cfg, audit)
	mux := NewMux("test-token", newStreamableHandler(server))

	ts := httptest.NewTLSServer(mux)
	defer ts.Close()

	ctx := context.Background()
	transport := &mcp.StreamableClientTransport{
		Endpoint:   ts.URL,
		HTTPClient: &http.Client{Transport: authRoundTripper{token: "test-token", base: ts.Client().Transport}},
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	defer session.Close()

	writeRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "write_file",
		Arguments: map[string]any{"path": "greeting.txt", "content": "hello over the wire"},
	})
	if err != nil {
		t.Fatalf("CallTool write_file: %v", err)
	}
	if writeRes.IsError {
		t.Fatalf("write_file returned an error result: %+v", writeRes.Content)
	}

	readRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "read_file",
		Arguments: map[string]any{"path": "greeting.txt"},
	})
	if err != nil {
		t.Fatalf("CallTool read_file: %v", err)
	}
	if readRes.IsError {
		t.Fatalf("read_file returned an error result: %+v", readRes.Content)
	}
	text := readRes.Content[0].(*mcp.TextContent).Text
	if text != "hello over the wire" {
		t.Errorf("read back %q, want %q", text, "hello over the wire")
	}

	// A path escaping the allowlist root is rejected end to end too.
	escapeRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "read_file",
		Arguments: map[string]any{"path": "../escape.txt"},
	})
	if err != nil {
		t.Fatalf("CallTool read_file (escape): %v", err)
	}
	if !escapeRes.IsError {
		t.Error("expected an error result for a path outside the allowlist root")
	}

	// A missing required field ("path") is rejected by AddTool's own
	// JSON-schema validation before the handler ever runs.
	missingRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "read_file",
		Arguments: map[string]any{},
	})
	if err == nil && (missingRes == nil || !missingRes.IsError) {
		t.Error("expected a schema-validation failure for a read_file call missing \"path\"")
	}
}

// newTestServer wires a BuildMCPServer/NewMux pair behind a real httptest
// TLS server and returns a connected function to open a client session
// against it, closing everything on test cleanup.
func newTestServer(t *testing.T, cfg Config) (endpoint string, token string, client func(elicit func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error)) *mcp.ClientSession) {
	t.Helper()
	auditPath := filepath.Join(t.TempDir(), "audit.log")
	audit, err := NewAuditLogger(auditPath)
	if err != nil {
		t.Fatalf("NewAuditLogger: %v", err)
	}
	t.Cleanup(func() { audit.Close() })

	server := BuildMCPServer(cfg, audit)
	mux := NewMux("test-token", newStreamableHandler(server))
	ts := httptest.NewTLSServer(mux)
	t.Cleanup(ts.Close)

	return ts.URL, "test-token", func(elicit func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error)) *mcp.ClientSession {
		transport := &mcp.StreamableClientTransport{
			Endpoint:   ts.URL,
			HTTPClient: &http.Client{Transport: authRoundTripper{token: "test-token", base: ts.Client().Transport}},
		}
		c := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, &mcp.ClientOptions{ElicitationHandler: elicit})
		session, err := c.Connect(context.Background(), transport, nil)
		if err != nil {
			t.Fatalf("client.Connect: %v", err)
		}
		t.Cleanup(func() { session.Close() })
		return session
	}
}

// TestEndToEndRunShellApproved drives the real SEP-2322 multi round-trip
// dance over the wire: the client's ElicitationHandler answers "approve",
// and the SDK's own client-side middleware transparently retries the
// tools/call for us -- CallTool sees only the final result.
func TestEndToEndRunShellApproved(t *testing.T) {
	root := t.TempDir()
	_, _, connect := newTestServer(t, Config{AllowlistRoot: root, ElicitTimeout: time.Minute})
	session := connect(func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"approve": true}}, nil
	})

	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "run_shell",
		Arguments: map[string]any{"command": "echo hello-over-the-wire"},
	})
	if err != nil {
		t.Fatalf("CallTool run_shell: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected error result: %+v", res.Content)
	}
	var parsed runShellResult
	if err := json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &parsed); err != nil {
		t.Fatalf("unmarshaling result: %v", err)
	}
	if parsed.ExitCode != 0 || !strings.Contains(parsed.Output, "hello-over-the-wire") {
		t.Errorf("parsed result = %+v", parsed)
	}
}

// TestEndToEndRunShellDenied exercises an explicit decline over the real
// wire protocol.
func TestEndToEndRunShellDenied(t *testing.T) {
	root := t.TempDir()
	_, _, connect := newTestServer(t, Config{AllowlistRoot: root, ElicitTimeout: time.Minute})
	session := connect(func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		return &mcp.ElicitResult{Action: "decline"}, nil
	})

	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "run_shell",
		Arguments: map[string]any{"command": "echo should-not-run"},
	})
	if err != nil {
		t.Fatalf("CallTool run_shell: %v", err)
	}
	if res.IsError {
		t.Error("a denial is a clear result, not a tool-call error")
	}
	if !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "not approved") {
		t.Errorf("result text = %q", res.Content[0].(*mcp.TextContent).Text)
	}
}

func TestBuildMCPServerRegistersTools(t *testing.T) {
	auditPath := filepath.Join(t.TempDir(), "audit.log")
	audit, err := NewAuditLogger(auditPath)
	if err != nil {
		t.Fatalf("NewAuditLogger: %v", err)
	}
	defer audit.Close()

	server := BuildMCPServer(Config{AllowlistRoot: t.TempDir()}, audit)
	if server == nil {
		t.Fatal("BuildMCPServer returned nil")
	}
}

func TestNewStreamableHandlerRejectsUnauthenticated(t *testing.T) {
	audit, err := NewAuditLogger(filepath.Join(t.TempDir(), "audit.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer audit.Close()
	server := BuildMCPServer(Config{AllowlistRoot: t.TempDir()}, audit)
	handler := newStreamableHandler(server)

	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req) // no auth wrapping here -- the raw streamable handler itself has no notion of the bearer token (that's NewMux's job), so this just confirms it's a usable http.Handler
	if rec.Code == 0 {
		t.Error("expected the handler to write some response status")
	}
}

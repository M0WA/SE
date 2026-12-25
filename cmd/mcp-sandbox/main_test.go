package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"searchengine/internal/adapters/dockersandbox"
)

// requireDockerTests mirrors internal/adapters/dockersandbox's own gate --
// these tests spawn real containers, so they're opt-in the same way.
func requireDockerTests(t *testing.T) {
	t.Helper()
	if os.Getenv("SE_DOCKER_TESTS") == "" {
		t.Skip("skipping: set SE_DOCKER_TESTS=1 to run real-Docker sandbox tests")
	}
}

// connectedTestServer wires newServer's mcp.Server to a real mcp.Client
// over an in-memory transport, mirroring cmd/mcp-web/cmd/mcp-datetime's
// own test helper -- exercises each tool exactly as a real chat turn
// would, through CallTool, not by calling runInSandbox directly.
func connectedTestServer(t *testing.T, runner *dockersandbox.Runner, network, systemPackages bool, files *filesClient, toolSettings ...map[string]chatToolSetting) *mcp.ClientSession {
	t.Helper()
	return connectedTestServerInstallOnly(t, runner, network, systemPackages, false, files, toolSettings...)
}

// connectedTestServerInstallOnly is connectedTestServer with the install-only network mode
// selectable (the mode a Web-off turn runs in). toolSettings is variadic purely so every
// pre-existing call site above (none of which cares about per-tool settings) stays unchanged --
// at most one value is ever passed.
func connectedTestServerInstallOnly(t *testing.T, runner *dockersandbox.Runner, network, systemPackages, installOnly bool, files *filesClient, toolSettings ...map[string]chatToolSetting) *mcp.ClientSession {
	t.Helper()
	var settings map[string]chatToolSetting
	if len(toolSettings) > 0 {
		settings = toolSettings[0]
	}
	server := newServer(runner, network, systemPackages, installOnly, files, settings)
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

func TestRunPythonTool_Success(t *testing.T) {
	requireDockerTests(t)
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{}), false, false, nil)
	result, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "run_python",
		Arguments: map[string]any{"code": "print('hi')"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.IsError {
		t.Fatalf("expected success, got error result: %s", textContent(t, result))
	}
	var got runResult
	if err := json.Unmarshal([]byte(textContent(t, result)), &got); err != nil {
		t.Fatalf("decoding tool result: %v", err)
	}
	if got.ExitCode != 0 || got.Stdout != "hi\n" {
		t.Errorf("unexpected result: %+v", got)
	}
}

func TestRunGoTool_Success(t *testing.T) {
	requireDockerTests(t)
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{Timeout: 60 * time.Second}), false, false, nil)
	code := "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"hi\")\n}\n"
	result, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "run_go",
		Arguments: map[string]any{"code": code},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.IsError {
		t.Fatalf("expected success, got error result: %s", textContent(t, result))
	}
	var got runResult
	if err := json.Unmarshal([]byte(textContent(t, result)), &got); err != nil {
		t.Fatalf("decoding tool result: %v", err)
	}
	if got.ExitCode != 0 || got.Stdout != "hi\n" {
		t.Errorf("unexpected result: %+v", got)
	}
}

func TestRunPythonTool_NonZeroExitIsNotAToolError(t *testing.T) {
	requireDockerTests(t)
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{}), false, false, nil)
	result, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "run_python",
		Arguments: map[string]any{"code": "import sys\nsys.exit(3)\n"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.IsError {
		t.Fatalf("expected a non-zero exit to be reported as ordinary content, not a tool error: %s", textContent(t, result))
	}
	var got runResult
	if err := json.Unmarshal([]byte(textContent(t, result)), &got); err != nil {
		t.Fatalf("decoding tool result: %v", err)
	}
	if got.ExitCode != 3 {
		t.Errorf("expected exit_code 3, got %+v", got)
	}
}

func TestRunPythonTool_InfrastructureFailureIsToolError(t *testing.T) {
	requireDockerTests(t)
	t.Setenv("PATH", t.TempDir())
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{}), false, false, nil)
	result, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "run_python",
		Arguments: map[string]any{"code": "print(1)"},
	})
	if err != nil {
		t.Fatalf("unexpected transport-level error: %v", err)
	}
	if !result.IsError {
		t.Fatalf("expected an infrastructure failure (docker missing) to be a tool error, got: %s", textContent(t, result))
	}
}

func TestRunPythonTool_NetworkBlockedByDefault(t *testing.T) {
	requireDockerTests(t)
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{}), false, false, nil)
	result, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "run_python",
		Arguments: map[string]any{"code": "import urllib.request\ntry:\n" +
			"    urllib.request.urlopen('http://example.com', timeout=3)\n" +
			"    print('reached')\n" +
			"except Exception:\n" +
			"    print('blocked')\n"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var got runResult
	if err := json.Unmarshal([]byte(textContent(t, result)), &got); err != nil {
		t.Fatalf("decoding tool result: %v", err)
	}
	if got.Stdout != "blocked\n" {
		t.Errorf("expected network blocked by default, got %+v", got)
	}
}

func TestRunPythonTool_NetworkAllowedWhenServerConfiguredWithIt(t *testing.T) {
	requireDockerTests(t)
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{}), true, false, nil)
	result, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "run_python",
		Arguments: map[string]any{"code": "import urllib.request\n" +
			"r = urllib.request.urlopen('http://example.com', timeout=5)\n" +
			"print('status', r.status)\n"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var got runResult
	if err := json.Unmarshal([]byte(textContent(t, result)), &got); err != nil {
		t.Fatalf("decoding tool result: %v", err)
	}
	if got.ExitCode != 0 {
		t.Errorf("expected a successful network fetch when this server is configured with -network, got %+v", got)
	}
}

// TestListTools_PackagesParamOnlyPresentWhenNetworkEnabled proves the
// "packages" input-schema property (and the "Pass \"packages\"..."
// description sentence) exist only for a network-enabled server -- never
// exposed-but-silently-ignored (see runArgsWithPackages' own doc comment).
func TestListTools_PackagesParamOnlyPresentWhenNetworkEnabled(t *testing.T) {
	requireDockerTests(t)

	withoutNetwork := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{}), false, false, nil)
	listWithout, err := withoutNetwork.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("listing tools (no network): %v", err)
	}
	for _, tool := range listWithout.Tools {
		if strings.Contains(tool.Description, "packages") {
			t.Errorf("expected no mention of packages in %q's description without -network, got %q", tool.Name, tool.Description)
		}
		schema, _ := tool.InputSchema.(map[string]any)
		props, _ := schema["properties"].(map[string]any)
		if _, ok := props["packages"]; ok {
			t.Errorf("expected no \"packages\" input property on %q without -network, got schema %+v", tool.Name, tool.InputSchema)
		}
	}

	withNetwork := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{}), true, false, nil)
	listWith, err := withNetwork.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("listing tools (with network): %v", err)
	}
	for _, tool := range listWith.Tools {
		schema, _ := tool.InputSchema.(map[string]any)
		props, _ := schema["properties"].(map[string]any)
		if _, ok := props["packages"]; !ok {
			t.Errorf("expected a \"packages\" input property on %q with -network, got schema %+v", tool.Name, tool.InputSchema)
		}
	}
}

// TestListTools_SystemPackagesParamOnlyPresentWhenBothNetworkAndSystemPackagesEnabled proves
// "system_packages" is gated on BOTH flags together, not just -network the way "packages" is --
// network alone must not leak it. Schema-only (ListTools), no container ever spawned, so this
// doesn't touch the provisioning path main_test.go's SystemPackages tests do.
func TestListTools_SystemPackagesParamOnlyPresentWhenBothNetworkAndSystemPackagesEnabled(t *testing.T) {
	requireDockerTests(t)

	hasSystemPackagesProp := func(t *testing.T, network, systemPackages bool) bool {
		t.Helper()
		cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{}), network, systemPackages, nil)
		list, err := cs.ListTools(context.Background(), nil)
		if err != nil {
			t.Fatalf("listing tools (network=%v, systemPackages=%v): %v", network, systemPackages, err)
		}
		for _, tool := range list.Tools {
			schema, _ := tool.InputSchema.(map[string]any)
			props, _ := schema["properties"].(map[string]any)
			if _, ok := props["system_packages"]; ok {
				return true
			}
		}
		return false
	}

	if hasSystemPackagesProp(t, false, false) {
		t.Error("expected no system_packages property with neither flag set")
	}
	if hasSystemPackagesProp(t, true, false) {
		t.Error("expected no system_packages property with -network alone (matches -packages' own gating, not this)")
	}
	if !hasSystemPackagesProp(t, true, true) {
		t.Error("expected a system_packages property with both -network and -system-packages set")
	}
}

// TestRunPythonTool_PackagesInstalledEndToEnd proves the "packages"
// argument actually reaches dockersandbox and gets installed -- "six" is
// tiny/pure-Python, chosen only to keep this test fast (mirrors
// dockersandbox's own TestRun_PythonPackagesInstalledWhenNetworkEnabled,
// one layer up through the real MCP tool-call path instead of calling
// Runner.Run directly).
func TestRunPythonTool_PackagesInstalledEndToEnd(t *testing.T) {
	requireDockerTests(t)
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{Timeout: 30 * time.Second}), true, false, nil)
	result, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "run_python",
		Arguments: map[string]any{
			"code":     "import six\nprint('six version', six.__version__)\n",
			"packages": []string{"six"},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var got runResult
	if err := json.Unmarshal([]byte(textContent(t, result)), &got); err != nil {
		t.Fatalf("decoding tool result: %v", err)
	}
	if got.ExitCode != 0 || !strings.Contains(got.Stdout, "six version") {
		t.Errorf("expected six installed and importable via the packages argument, got %+v", got)
	}
}

// TestRunPythonTool_SystemPackagesInstalledEndToEnd proves the "system_packages" argument
// reaches dockersandbox's own SystemPackages field through the real MCP tool-call path (mirrors
// dockersandbox's own TestRun_SystemPackagesInstalledOnDebianImage, one layer up) -- jq is a
// small, fast-installing real apt package, not present in python:3-slim by default.
func TestRunPythonTool_SystemPackagesInstalledEndToEnd(t *testing.T) {
	requireDockerTests(t)
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{Timeout: 60 * time.Second}), true, true, nil)
	result, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "run_python",
		Arguments: map[string]any{
			"code":            "import subprocess\nprint(subprocess.run(['jq', '--version'], capture_output=True, text=True).stdout.strip())\n",
			"system_packages": []string{"jq"},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var got runResult
	if err := json.Unmarshal([]byte(textContent(t, result)), &got); err != nil {
		t.Fatalf("decoding tool result: %v", err)
	}
	if got.ExitCode != 0 || !strings.Contains(got.Stdout, "jq-") {
		t.Errorf("expected jq installed and runnable via the system_packages argument, got %+v", got)
	}
}

func TestRunPythonTool_TimeoutReported(t *testing.T) {
	requireDockerTests(t)
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{Timeout: 2 * time.Second}), false, false, nil)
	result, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "run_python",
		Arguments: map[string]any{"code": "import time\ntime.sleep(30)\n"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var got runResult
	if err := json.Unmarshal([]byte(textContent(t, result)), &got); err != nil {
		t.Fatalf("decoding tool result: %v", err)
	}
	if !got.TimedOut {
		t.Errorf("expected timed_out=true, got %+v", got)
	}
}

func TestEnvBool(t *testing.T) {
	t.Setenv("SE_TEST_BOOL_UNSET_EXAMPLE", "")
	if envBool("SE_TEST_BOOL_UNSET_EXAMPLE", true) != true {
		t.Error("expected the fallback for an unset env var")
	}
	t.Setenv("SE_TEST_BOOL_TRUE", "true")
	if envBool("SE_TEST_BOOL_TRUE", false) != true {
		t.Error("expected true for SE_TEST_BOOL_TRUE=true")
	}
	t.Setenv("SE_TEST_BOOL_GARBAGE", "not-a-bool")
	if envBool("SE_TEST_BOOL_GARBAGE", true) != true {
		t.Error("expected the fallback for an unparseable value, not a crash")
	}
}

func TestEnvDuration(t *testing.T) {
	t.Setenv("SE_TEST_DURATION_UNSET_EXAMPLE", "")
	if envDuration("SE_TEST_DURATION_UNSET_EXAMPLE", 5*time.Second) != 5*time.Second {
		t.Error("expected the fallback for an unset env var")
	}
	t.Setenv("SE_TEST_DURATION_SET", "90s")
	if envDuration("SE_TEST_DURATION_SET", time.Second) != 90*time.Second {
		t.Error("expected 90s for SE_TEST_DURATION_SET=90s")
	}
	t.Setenv("SE_TEST_DURATION_GARBAGE", "not-a-duration")
	if envDuration("SE_TEST_DURATION_GARBAGE", time.Second) != time.Second {
		t.Error("expected the fallback for an unparseable value, not a crash")
	}
}

func TestSplitNonEmpty(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{"empty string", "", nil},
		{"single value", "8.8.8.8", []string{"8.8.8.8"}},
		{"multiple values", "8.8.8.8,1.1.1.1", []string{"8.8.8.8", "1.1.1.1"}},
		{"trims whitespace around each value", " 8.8.8.8 , 1.1.1.1 ", []string{"8.8.8.8", "1.1.1.1"}},
		{"drops empty entries from stray/trailing commas", "8.8.8.8,,1.1.1.1,", []string{"8.8.8.8", "1.1.1.1"}},
		{"only commas and whitespace yields nil", " , , ", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := splitNonEmpty(tc.in)
			if len(got) != len(tc.want) {
				t.Fatalf("splitNonEmpty(%q) = %v, want %v", tc.in, got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("splitNonEmpty(%q) = %v, want %v", tc.in, got, tc.want)
				}
			}
		})
	}
}

// fakeFilesServer simulates search-server's GET /account/api/files/{id} --
// enough to exercise filesClient.fetch/resolveFiles without a real
// search-server: checks the bearer token, sets Content-Disposition (the
// real handler's own filename-carrying mechanism), and serves fixed bytes.
func fakeFilesServer(t *testing.T, wantToken, filename string, data []byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+wantToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFilesClient_Fetch_ReturnsFilenameFromContentDispositionAndData(t *testing.T) {
	srv := fakeFilesServer(t, "tok123", "notes.txt", []byte("hello"))
	fc := &filesClient{baseURL: srv.URL, token: "tok123", http: srv.Client()}

	name, data, err := fc.fetch(context.Background(), "f1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if name != "notes.txt" || string(data) != "hello" {
		t.Errorf("got (%q, %q), want (\"notes.txt\", \"hello\")", name, data)
	}
}

func TestFilesClient_Fetch_NonOKStatusIsAnError(t *testing.T) {
	srv := fakeFilesServer(t, "tok123", "notes.txt", []byte("hello"))
	fc := &filesClient{baseURL: srv.URL, token: "wrong-token", http: srv.Client()}

	if _, _, err := fc.fetch(context.Background(), "f1"); err == nil {
		t.Fatal("expected an error for a 401 response")
	}
}

func TestFilesClient_Fetch_FallsBackToFileIDWhenContentDispositionIsMissing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hello"))
	}))
	t.Cleanup(srv.Close)
	fc := &filesClient{baseURL: srv.URL, token: "tok123", http: srv.Client()}

	name, data, err := fc.fetch(context.Background(), "f1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if name != "f1" || string(data) != "hello" {
		t.Errorf("expected the fileID itself as a filename fallback, got (%q, %q)", name, data)
	}
}

func TestFilesClient_Fetch_FileTooLargeIsAnError(t *testing.T) {
	srv := fakeFilesServer(t, "tok123", "big.bin", make([]byte, maxSandboxInputFileBytes+1))
	fc := &filesClient{baseURL: srv.URL, token: "tok123", http: srv.Client()}

	if _, _, err := fc.fetch(context.Background(), "f1"); err == nil {
		t.Fatal("expected an error for a file over maxSandboxInputFileBytes")
	}
}

func TestResolveFiles_EmptyFileIDsIsANoOp(t *testing.T) {
	got, err := resolveFiles(context.Background(), nil, nil)
	if err != nil || got != nil {
		t.Fatalf("expected (nil, nil) for no file_ids, got (%v, %v)", got, err)
	}
}

func TestResolveFiles_NoTokenReturnsClearError(t *testing.T) {
	_, err := resolveFiles(context.Background(), &filesClient{}, []string{"f1"})
	if err == nil || err != errNoToken {
		t.Fatalf("expected errNoToken, got %v", err)
	}
}

func TestResolveFiles_NilFilesClientReturnsClearError(t *testing.T) {
	_, err := resolveFiles(context.Background(), nil, []string{"f1"})
	if err == nil || err != errNoToken {
		t.Fatalf("expected errNoToken, got %v", err)
	}
}

func TestResolveFiles_WrapsAFetchFailureWithTheOffendingFileID(t *testing.T) {
	srv := fakeFilesServer(t, "tok123", "notes.txt", []byte("hello"))
	fc := &filesClient{baseURL: srv.URL, token: "wrong-token", http: srv.Client()}

	_, err := resolveFiles(context.Background(), fc, []string{"f1"})
	if err == nil || !strings.Contains(err.Error(), `"f1"`) {
		t.Fatalf("expected an error naming the offending file_id \"f1\", got %v", err)
	}
}

func TestResolveFiles_FetchesEachRequestedFileKeyedByFilename(t *testing.T) {
	srv := fakeFilesServer(t, "tok123", "input.csv", []byte("a,b\n1,2\n"))
	fc := &filesClient{baseURL: srv.URL, token: "tok123", http: srv.Client()}

	got, err := resolveFiles(context.Background(), fc, []string{"f1"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(got["input.csv"]) != "a,b\n1,2\n" {
		t.Errorf("unexpected resolved files: %v", got)
	}
}

func TestRunPythonTool_FileIDsMakesAnUploadedFileReadable(t *testing.T) {
	requireDockerTests(t)
	srv := fakeFilesServer(t, "tok123", "input.csv", []byte("a,b\n1,2\n"))
	fc := &filesClient{baseURL: srv.URL, token: "tok123", http: srv.Client()}
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{}), false, false, fc)

	result, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "run_python",
		Arguments: map[string]any{"code": "print(open('input.csv').read())", "file_ids": []string{"f1"}},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.IsError {
		t.Fatalf("expected success, got error result: %s", textContent(t, result))
	}
	var got runResult
	if err := json.Unmarshal([]byte(textContent(t, result)), &got); err != nil {
		t.Fatalf("decoding tool result: %v", err)
	}
	if got.ExitCode != 0 || strings.TrimSpace(got.Stdout) != "a,b\n1,2" {
		t.Errorf("unexpected result: %+v", got)
	}
}

func TestRunPythonTool_FileIDsWithoutASignedInUserIsAToolError(t *testing.T) {
	// No docker needed: resolveFiles's no-token check fails before runInSandbox ever calls
	// runner.Run, so this never actually touches Docker.
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{}), false, false, &filesClient{})
	result, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "run_python",
		Arguments: map[string]any{"code": "print('unused')", "file_ids": []string{"f1"}},
	})
	if err != nil {
		t.Fatalf("unexpected transport error: %v", err)
	}
	if !result.IsError {
		t.Fatal("expected a tool error for file_ids with no signed-in user")
	}
	if !strings.Contains(textContent(t, result), "no signed-in user") {
		t.Errorf("expected a clear no-signed-in-user message, got %q", textContent(t, result))
	}
}

func TestInstallOnlyFromEnv(t *testing.T) {
	cases := []struct {
		name    string
		network bool
		env     string
		want    bool
	}{
		{"network on, web off", true, "0", true},
		{"network on, web on", true, "1", false},
		{"network on, unset", true, "", false},
		{"network on, other value", true, "off", false},
		{"network off, web off", false, "0", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("SE_WEB_ENABLED", c.env)
			if got := installOnlyFromEnv(c.network); got != c.want {
				t.Errorf("installOnlyFromEnv(%v) with SE_WEB_ENABLED=%q = %v, want %v", c.network, c.env, got, c.want)
			}
		})
	}
}

// TestListTools_InstallOnlyDescribesPackagesOnlyNetwork proves a Web-off turn tells the model the
// network is only for package installs, still offers "packages", and does not claim network access.
func TestListTools_InstallOnlyDescribesPackagesOnlyNetwork(t *testing.T) {
	cs := connectedTestServerInstallOnly(t, dockersandbox.New(dockersandbox.Limits{}), true, true, true, nil)
	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(tools.Tools) != 2 {
		t.Fatalf("expected 2 tools, got %d", len(tools.Tools))
	}
	for _, tool := range tools.Tools {
		if !strings.Contains(tool.Description, "Internet access is switched off") || strings.Contains(tool.Description, "DOES have network access") {
			t.Errorf("%s: unexpected network note in %q", tool.Name, tool.Description)
		}
		schema, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatalf("marshalling schema: %v", err)
		}
		if !strings.Contains(string(schema), "packages") {
			t.Errorf("%s: expected the packages parameter to stay available, schema %s", tool.Name, schema)
		}
	}
}

func TestParseChatToolSettingsEnv(t *testing.T) {
	if got := parseChatToolSettingsEnv(""); got != nil {
		t.Errorf("expected nil for an empty env var, got %+v", got)
	}
	if got := parseChatToolSettingsEnv("not json"); got != nil {
		t.Errorf("expected nil for an unparseable env var, got %+v", got)
	}
	got := parseChatToolSettingsEnv(`{"run_python":{"enabled":false,"network_enabled":true},"run_go":{"enabled":true,"network_enabled":false}}`)
	want := map[string]chatToolSetting{
		"run_python": {Enabled: false, NetworkEnabled: true},
		"run_go":     {Enabled: true, NetworkEnabled: false},
	}
	if len(got) != len(want) || got["run_python"] != want["run_python"] || got["run_go"] != want["run_go"] {
		t.Errorf("parseChatToolSettingsEnv(...) = %+v, want %+v", got, want)
	}
}

func TestToolDisabled(t *testing.T) {
	if toolDisabled("run_python", nil) {
		t.Error("expected a nil settings map to leave every tool enabled")
	}
	settings := map[string]chatToolSetting{"run_python": {Enabled: false}, "run_go": {Enabled: true}}
	if !toolDisabled("run_python", settings) {
		t.Error("expected run_python to be disabled")
	}
	if toolDisabled("run_go", settings) {
		t.Error("expected run_go (enabled:true) to not be disabled")
	}
	if toolDisabled("run_go_other", settings) {
		t.Error("expected a tool with no entry at all to default to enabled")
	}
}

func TestEffectiveInstallOnly(t *testing.T) {
	cases := []struct {
		name        string
		toolName    string
		settings    map[string]chatToolSetting
		network     bool
		installOnly bool
		want        bool
	}{
		{"no settings, network on, not already install-only", "run_python", nil, true, false, false},
		{"already install-only stays install-only regardless of settings", "run_python", map[string]chatToolSetting{"run_python": {NetworkEnabled: true}}, true, true, true},
		{"network off is a no-op even with network_enabled:false", "run_python", map[string]chatToolSetting{"run_python": {NetworkEnabled: false}}, false, false, false},
		{"tool's own network_enabled:false narrows it on", "run_python", map[string]chatToolSetting{"run_python": {NetworkEnabled: false}}, true, false, true},
		{"a different tool's network_enabled:false doesn't affect this one", "run_go", map[string]chatToolSetting{"run_python": {NetworkEnabled: false}}, true, false, false},
		{"explicit network_enabled:true leaves it unnarrowed", "run_python", map[string]chatToolSetting{"run_python": {NetworkEnabled: true}}, true, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := effectiveInstallOnly(c.toolName, c.settings, c.network, c.installOnly); got != c.want {
				t.Errorf("effectiveInstallOnly(%q, %+v, network=%v, installOnly=%v) = %v, want %v", c.toolName, c.settings, c.network, c.installOnly, got, c.want)
			}
		})
	}
}

// TestRunPythonTool_DisabledByChatToolSettingsRefusesToRun proves a tool explicitly disabled via
// SE_CHAT_TOOL_SETTINGS_JSON (here passed directly to newServer through the test helper) returns
// a clear tool error without ever reaching dockersandbox -- no SE_DOCKER_TESTS gate needed, since
// a disabled tool must never get as far as spawning a container.
func TestRunPythonTool_DisabledByChatToolSettingsRefusesToRun(t *testing.T) {
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{}), false, false, nil,
		map[string]chatToolSetting{"run_python": {Enabled: false}})
	result, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "run_python",
		Arguments: map[string]any{"code": "print('should never run')"},
	})
	if err != nil {
		t.Fatalf("unexpected transport error: %v", err)
	}
	if !result.IsError {
		t.Fatal("expected a tool error for a tool disabled via chat tool settings")
	}
	if !strings.Contains(textContent(t, result), "disabled") {
		t.Errorf("expected a clear disabled message, got %q", textContent(t, result))
	}
}

// TestRunGoTool_OtherToolStaysEnabledWhenOnlyRunPythonIsDisabled proves per-tool granularity: with
// run_python disabled, run_go on the very same server still runs normally.
func TestRunGoTool_OtherToolStaysEnabledWhenOnlyRunPythonIsDisabled(t *testing.T) {
	requireDockerTests(t)
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{Timeout: 60 * time.Second}), false, false, nil,
		map[string]chatToolSetting{"run_python": {Enabled: false}})
	code := "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"hi\")\n}\n"
	result, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "run_go",
		Arguments: map[string]any{"code": code},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.IsError {
		t.Fatalf("expected run_go to stay enabled, got error result: %s", textContent(t, result))
	}
}

// TestRunPythonTool_PerToolNetworkDisabledBlocksNetworkEvenWithDashNetwork proves the per-tool
// network_enabled:false override actually narrows the sandbox's own network access for that call,
// even though the admin's -network flag is on and SE_WEB_ENABLED isn't involved at all.
func TestRunPythonTool_PerToolNetworkDisabledBlocksNetworkEvenWithDashNetwork(t *testing.T) {
	requireDockerTests(t)
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{Timeout: 30 * time.Second}), true, false, nil,
		map[string]chatToolSetting{"run_python": {Enabled: true, NetworkEnabled: false}})
	result, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "run_python",
		Arguments: map[string]any{"code": "import urllib.request\ntry:\n" +
			"    urllib.request.urlopen('http://example.com', timeout=4)\n" +
			"    print('reached')\n" +
			"except Exception:\n" +
			"    print('blocked')\n"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var got runResult
	if err := json.Unmarshal([]byte(textContent(t, result)), &got); err != nil {
		t.Fatalf("decoding tool result: %v", err)
	}
	if got.Stdout != "blocked\n" {
		t.Errorf("expected network blocked by the per-tool network_enabled:false override, got %+v", got)
	}
}

// TestRunPythonTool_PerToolNetworkDisabledIsANoOpWithoutDashNetwork proves a per-tool
// network_enabled:false can never grant MORE than the admin's own -network ceiling: with -network
// itself off, the override is simply a no-op, not an error.
func TestRunPythonTool_PerToolNetworkDisabledIsANoOpWithoutDashNetwork(t *testing.T) {
	requireDockerTests(t)
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{}), false, false, nil,
		map[string]chatToolSetting{"run_python": {Enabled: true, NetworkEnabled: false}})
	result, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "run_python",
		Arguments: map[string]any{"code": "print('ran fine')"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.IsError {
		t.Fatalf("expected success, got error result: %s", textContent(t, result))
	}
}

// TestRunPythonTool_InstallOnlyBlocksNetworkForTheCode runs a real call through the tool in the
// Web-off mode: a package installs, the code's own network access is blocked.
func TestRunPythonTool_InstallOnlyBlocksNetworkForTheCode(t *testing.T) {
	requireDockerTests(t)
	cs := connectedTestServerInstallOnly(t, dockersandbox.New(dockersandbox.Limits{Timeout: 60 * time.Second}), true, false, true, nil)
	result, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "run_python",
		Arguments: map[string]any{
			"packages": []string{"six"},
			"code": "import six, urllib.request\nprint('six', six.__version__)\ntry:\n" +
				"    urllib.request.urlopen('http://example.com', timeout=4)\n    print('reached')\n" +
				"except Exception:\n    print('blocked')\n",
		},
	})
	if err != nil || result.IsError {
		t.Fatalf("CallTool: err=%v result=%+v", err, result)
	}
	out := textContent(t, result)
	if !strings.Contains(out, "six") || !strings.Contains(out, "blocked") || strings.Contains(out, "reached") {
		t.Errorf("expected six installed and the network blocked, got %s", out)
	}
}

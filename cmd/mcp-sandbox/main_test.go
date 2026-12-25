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
	"searchengine/internal/adapters/mcptoolsettings"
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
// toolSettings is variadic purely so every call site that doesn't care about per-tool settings
// can omit it -- at most one value is ever passed. There is no more admin network flag to pass:
// each tool call's own network access is decided solely by toolSettings, see effectiveNetwork.
func connectedTestServer(t *testing.T, runner *dockersandbox.Runner, systemPackages bool, files *filesClient, toolSettings ...map[string]mcptoolsettings.ToolSetting) *mcp.ClientSession {
	t.Helper()
	var settings map[string]mcptoolsettings.ToolSetting
	if len(toolSettings) > 0 {
		settings = toolSettings[0]
	}
	server := newServer(runner, systemPackages, files, settings)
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
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{}), false, nil)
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
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{Timeout: 60 * time.Second}), false, nil)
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
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{}), false, nil)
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
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{}), false, nil)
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

// TestRunPythonTool_NetworkAllowedByDefault proves the new default-on contract: with no per-tool
// setting at all (nil toolSettings, the common case for a chat that never touched this tool's
// Network access checkbox), the code gets real network access -- there is no more admin -network
// flag that would otherwise leave it blocked.
func TestRunPythonTool_NetworkAllowedByDefault(t *testing.T) {
	requireDockerTests(t)
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{}), false, nil)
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
		t.Errorf("expected a successful network fetch by default (no per-tool setting), got %+v", got)
	}
}

// TestRunPythonTool_NetworkBlockedWhenExplicitlyDisabled proves the chat's own per-tool
// network_enabled:false setting is now the SOLE thing that can take the code's network away --
// with no packages requested, there's nothing to install either, so the call gets no network at
// all (network=false, see effectiveNetwork's own truth table).
func TestRunPythonTool_NetworkBlockedWhenExplicitlyDisabled(t *testing.T) {
	requireDockerTests(t)
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{}), false, nil,
		map[string]mcptoolsettings.ToolSetting{"run_python": {Enabled: true, NetworkEnabled: false}})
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
		t.Errorf("expected network blocked by an explicit network_enabled:false setting, got %+v", got)
	}
}

// TestListTools_PackagesParamAlwaysPresent proves the "packages" input-schema property is always
// offered now, never gated behind an admin network flag the way it used to be -- installing a
// requested package always has network regardless of a tool's own Network access setting (see
// effectiveNetwork), including when that setting is explicitly off.
func TestListTools_PackagesParamAlwaysPresent(t *testing.T) {
	requireDockerTests(t)

	cases := []struct {
		name     string
		settings map[string]mcptoolsettings.ToolSetting
	}{
		{"no settings at all (default-on code network)", nil},
		{"this tool's own Network access explicitly off", map[string]mcptoolsettings.ToolSetting{"run_python": {Enabled: true, NetworkEnabled: false}, "run_go": {Enabled: true, NetworkEnabled: false}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{}), false, nil, c.settings)
			list, err := cs.ListTools(context.Background(), nil)
			if err != nil {
				t.Fatalf("listing tools: %v", err)
			}
			for _, tool := range list.Tools {
				if !strings.Contains(tool.Description, "packages") {
					t.Errorf("expected a mention of packages in %q's description, got %q", tool.Name, tool.Description)
				}
				schema, _ := tool.InputSchema.(map[string]any)
				props, _ := schema["properties"].(map[string]any)
				if _, ok := props["packages"]; !ok {
					t.Errorf("expected a \"packages\" input property on %q, got schema %+v", tool.Name, tool.InputSchema)
				}
			}
		})
	}
}

// TestListTools_SystemPackagesParamOnlyPresentWhenSystemPackagesEnabled proves "system_packages"
// is gated solely on -system-packages now -- there is no more admin network flag for it to also
// depend on. Schema-only (ListTools), no container ever spawned, so this doesn't touch the
// provisioning path main_test.go's SystemPackages tests do.
func TestListTools_SystemPackagesParamOnlyPresentWhenSystemPackagesEnabled(t *testing.T) {
	requireDockerTests(t)

	hasSystemPackagesProp := func(t *testing.T, systemPackages bool) bool {
		t.Helper()
		cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{}), systemPackages, nil)
		list, err := cs.ListTools(context.Background(), nil)
		if err != nil {
			t.Fatalf("listing tools (systemPackages=%v): %v", systemPackages, err)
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

	if hasSystemPackagesProp(t, false) {
		t.Error("expected no system_packages property with -system-packages unset")
	}
	if !hasSystemPackagesProp(t, true) {
		t.Error("expected a system_packages property with -system-packages set")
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
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{Timeout: 30 * time.Second}), false, nil)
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
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{Timeout: 60 * time.Second}), true, nil)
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
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{Timeout: 2 * time.Second}), false, nil)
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
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{}), false, fc)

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
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{}), false, &filesClient{})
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

// TestListTools_DescribesCodeNetworkOffStillOffersPackages proves a tool whose own
// network_enabled:false setting takes its code's network away still tells the model installs
// always get network regardless, still offers "packages", and does not claim the code itself has
// network access.
func TestListTools_DescribesCodeNetworkOffStillOffersPackages(t *testing.T) {
	settings := map[string]mcptoolsettings.ToolSetting{
		"run_python": {Enabled: true, NetworkEnabled: false},
		"run_go":     {Enabled: true, NetworkEnabled: false},
	}
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{}), true, nil, settings)
	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(tools.Tools) != 2 {
		t.Fatalf("expected 2 tools, got %d", len(tools.Tools))
	}
	for _, tool := range tools.Tools {
		if !strings.Contains(tool.Description, "switched Network access off") || strings.Contains(tool.Description, "code DOES have network access") {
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
	if got := mcptoolsettings.ParseEnv(""); got != nil {
		t.Errorf("expected nil for an empty env var, got %+v", got)
	}
	if got := mcptoolsettings.ParseEnv("not json"); got != nil {
		t.Errorf("expected nil for an unparseable env var, got %+v", got)
	}
	got := mcptoolsettings.ParseEnv(`{"run_python":{"enabled":false,"network_enabled":true},"run_go":{"enabled":true,"network_enabled":false}}`)
	want := map[string]mcptoolsettings.ToolSetting{
		"run_python": {Enabled: false, NetworkEnabled: true},
		"run_go":     {Enabled: true, NetworkEnabled: false},
	}
	if len(got) != len(want) || got["run_python"] != want["run_python"] || got["run_go"] != want["run_go"] {
		t.Errorf("mcptoolsettings.ParseEnv(...) = %+v, want %+v", got, want)
	}
}

func TestToolDisabled(t *testing.T) {
	if toolDisabled("run_python", nil) {
		t.Error("expected a nil settings map to leave every tool enabled")
	}
	settings := map[string]mcptoolsettings.ToolSetting{"run_python": {Enabled: false}, "run_go": {Enabled: true}}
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

func TestCodeNetworkFor(t *testing.T) {
	if !codeNetworkFor("run_python", nil) {
		t.Error("expected a nil settings map to default every tool's code to network-on")
	}
	settings := map[string]mcptoolsettings.ToolSetting{"run_python": {NetworkEnabled: false}, "run_go": {NetworkEnabled: true}}
	if codeNetworkFor("run_python", settings) {
		t.Error("expected an explicit network_enabled:false to turn this tool's code network off")
	}
	if !codeNetworkFor("run_go", settings) {
		t.Error("expected an explicit network_enabled:true to leave this tool's code network on")
	}
	if !codeNetworkFor("run_go_other", settings) {
		t.Error("expected a tool with no entry at all to default to network-on")
	}
}

func TestRequestsInstall(t *testing.T) {
	if requestsInstall(nil, nil) {
		t.Error("expected no packages and no system_packages to not request an install")
	}
	if !requestsInstall([]string{"six"}, nil) {
		t.Error("expected a non-empty packages to request an install")
	}
	if !requestsInstall(nil, []string{"jq"}) {
		t.Error("expected a non-empty system_packages to request an install")
	}
}

// TestEffectiveNetwork covers the full truth table: codeNetwork (via toolSettings) crossed with
// wantsInstall, see effectiveNetwork's own doc comment for the table this mirrors.
func TestEffectiveNetwork(t *testing.T) {
	cases := []struct {
		name            string
		toolName        string
		settings        map[string]mcptoolsettings.ToolSetting
		wantsInstall    bool
		wantNetwork     bool
		wantInstallOnly bool
	}{
		{"no settings, no packages: default-on code network, nothing to install", "run_python", nil, false, true, false},
		{"no settings, with packages: still full network, matches the default anyway", "run_python", nil, true, true, false},
		{"explicit network off, no packages: no network needed, none given", "run_python",
			map[string]mcptoolsettings.ToolSetting{"run_python": {NetworkEnabled: false}}, false, false, false},
		{"explicit network off, with packages: install-only, code stays isolated", "run_python",
			map[string]mcptoolsettings.ToolSetting{"run_python": {NetworkEnabled: false}}, true, true, true},
		{"explicit network on, with packages: full network, matches the default anyway", "run_python",
			map[string]mcptoolsettings.ToolSetting{"run_python": {NetworkEnabled: true}}, true, true, false},
		{"explicit network on, no packages: full network, nothing to install", "run_python",
			map[string]mcptoolsettings.ToolSetting{"run_python": {NetworkEnabled: true}}, false, true, false},
		{"a different tool's network-off setting doesn't affect this one", "run_go",
			map[string]mcptoolsettings.ToolSetting{"run_python": {NetworkEnabled: false}}, true, true, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			network, installOnly := effectiveNetwork(c.toolName, c.settings, c.wantsInstall)
			if network != c.wantNetwork || installOnly != c.wantInstallOnly {
				t.Errorf("effectiveNetwork(%q, %+v, wantsInstall=%v) = (network=%v, installOnly=%v), want (network=%v, installOnly=%v)",
					c.toolName, c.settings, c.wantsInstall, network, installOnly, c.wantNetwork, c.wantInstallOnly)
			}
		})
	}
}

// TestRunPythonTool_DisabledByChatToolSettingsRefusesToRun proves a tool explicitly disabled via
// SE_CHAT_TOOL_SETTINGS_JSON (here passed directly to newServer through the test helper) returns
// a clear tool error without ever reaching dockersandbox -- no SE_DOCKER_TESTS gate needed, since
// a disabled tool must never get as far as spawning a container.
func TestRunPythonTool_DisabledByChatToolSettingsRefusesToRun(t *testing.T) {
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{}), false, nil,
		map[string]mcptoolsettings.ToolSetting{"run_python": {Enabled: false}})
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
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{Timeout: 60 * time.Second}), false, nil,
		map[string]mcptoolsettings.ToolSetting{"run_python": {Enabled: false}})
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

// TestRunPythonTool_PerToolNetworkDisabledBlocksCodeNetwork proves the per-tool
// network_enabled:false setting actually blocks the sandbox's own code network access for that
// call -- the chat's own setting is now the sole, authoritative decision, with no admin ceiling
// involved at all.
func TestRunPythonTool_PerToolNetworkDisabledBlocksCodeNetwork(t *testing.T) {
	requireDockerTests(t)
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{Timeout: 30 * time.Second}), false, nil,
		map[string]mcptoolsettings.ToolSetting{"run_python": {Enabled: true, NetworkEnabled: false}})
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

// TestRunPythonTool_NetworkDisabledDoesNotBreakCodeThatDoesntNeedNetwork proves a tool whose own
// network_enabled:false setting takes its code's network away still runs completely normally when
// the code never actually tries to use the network -- network=false is simply what the call gets,
// not an error.
func TestRunPythonTool_NetworkDisabledDoesNotBreakCodeThatDoesntNeedNetwork(t *testing.T) {
	requireDockerTests(t)
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{}), false, nil,
		map[string]mcptoolsettings.ToolSetting{"run_python": {Enabled: true, NetworkEnabled: false}})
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

// TestRunPythonTool_InstallOnlyBlocksNetworkForTheCode runs a real call through the tool with its
// own network_enabled:false override set: packages still install, but the code's own network
// access is blocked.
func TestRunPythonTool_InstallOnlyBlocksNetworkForTheCode(t *testing.T) {
	requireDockerTests(t)
	cs := connectedTestServer(t, dockersandbox.New(dockersandbox.Limits{Timeout: 60 * time.Second}), false, nil,
		map[string]mcptoolsettings.ToolSetting{"run_python": {Enabled: true, NetworkEnabled: false}})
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

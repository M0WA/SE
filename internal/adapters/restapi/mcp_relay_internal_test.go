package restapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	gosdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"searchengine/internal/adapters/mcpclient"
	"searchengine/internal/adapters/settingscrypto"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// fixedUserMCPServerStore is a minimal ports.UserMCPServerStore fake for
// this file's tests -- only GetUserMCPServerByID is exercised by
// relayAuthedServer; the rest are never called.
type fixedUserMCPServerStore struct {
	byID map[string]domain.MCPServer
	err  error
}

func (f fixedUserMCPServerStore) ListUserMCPServers(context.Context, string) ([]domain.MCPServer, error) {
	return nil, nil
}
func (fixedUserMCPServerStore) CreateUserMCPServer(context.Context, string, domain.MCPServer) error {
	return nil
}
func (fixedUserMCPServerStore) UpdateUserMCPServer(context.Context, string, domain.MCPServer) error {
	return nil
}
func (fixedUserMCPServerStore) DeleteUserMCPServer(context.Context, string, string) error { return nil }
func (f fixedUserMCPServerStore) GetUserMCPServerByID(ctx context.Context, id string) (domain.MCPServer, error) {
	if f.err != nil {
		return domain.MCPServer{}, f.err
	}
	s, ok := f.byID[id]
	if !ok {
		return domain.MCPServer{}, ports.ErrUserMCPServerNotFound
	}
	return s, nil
}

var relayTestServer = domain.MCPServer{ID: "srv1", Name: "My Agent", Transport: "http", BaseURL: "https://se.mo-sys.de/mcp-relay/srv1", APIKey: "sk-relay-secret", Enabled: true, Kind: domain.MCPServerKindRelay}

func relayTestHandler() *Handler {
	return New(Config{UserMCPServers: fixedUserMCPServerStore{byID: map[string]domain.MCPServer{"srv1": relayTestServer}}})
}

func TestRelayAuthedServer_NotConfigured(t *testing.T) {
	h := New(Config{})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/mcp-relay/srv1/next-job", nil)
	if _, ok := h.relayAuthedServer(rec, req, "srv1"); ok {
		t.Error("expected false")
	}
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("expected 503, got %d", rec.Code)
	}
}

func TestRelayAuthedServer_UnknownID(t *testing.T) {
	h := relayTestHandler()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/mcp-relay/unknown/next-job", nil)
	req.Header.Set("Authorization", "Bearer sk-relay-secret")
	if _, ok := h.relayAuthedServer(rec, req, "unknown"); ok {
		t.Error("expected false")
	}
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rec.Code)
	}
}

func TestRelayAuthedServer_DirectKindRowIs404(t *testing.T) {
	h := New(Config{UserMCPServers: fixedUserMCPServerStore{byID: map[string]domain.MCPServer{
		"srv1": {ID: "srv1", Name: "normal", Transport: "http", BaseURL: "https://example.com/mcp", APIKey: "sk-test"},
	}}})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/mcp-relay/srv1/next-job", nil)
	req.Header.Set("Authorization", "Bearer sk-test")
	if _, ok := h.relayAuthedServer(rec, req, "srv1"); ok {
		t.Error("expected a non-relay-kind row to report not found")
	}
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rec.Code)
	}
}

func TestRelayAuthedServer_ListErrorIs404(t *testing.T) {
	h := New(Config{UserMCPServers: fixedUserMCPServerStore{err: errors.New("db down")}})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/mcp-relay/srv1/next-job", nil)
	req.Header.Set("Authorization", "Bearer sk-relay-secret")
	if _, ok := h.relayAuthedServer(rec, req, "srv1"); ok {
		t.Error("expected false")
	}
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rec.Code)
	}
}

func TestRelayAuthedServer_WrongOrMissingBearerIs401(t *testing.T) {
	h := relayTestHandler()
	for name, header := range map[string]string{"wrong key": "Bearer not-the-key", "missing": ""} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/mcp-relay/srv1/next-job", nil)
			if header != "" {
				req.Header.Set("Authorization", header)
			}
			if _, ok := h.relayAuthedServer(rec, req, "srv1"); ok {
				t.Error("expected false")
			}
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("expected 401, got %d", rec.Code)
			}
		})
	}
}

func TestRelayAuthedServer_EmptyAPIKeyNeverAuthenticates(t *testing.T) {
	// A relay row can never actually have an empty APIKey in practice (see
	// msgRelayAPIKeyRequired), but relayAuthedServer defends against it
	// anyway rather than treating "" == "" as a match.
	h := New(Config{UserMCPServers: fixedUserMCPServerStore{byID: map[string]domain.MCPServer{
		"srv1": {ID: "srv1", Kind: domain.MCPServerKindRelay},
	}}})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/mcp-relay/srv1/next-job", nil)
	req.Header.Set("Authorization", "Bearer ")
	if _, ok := h.relayAuthedServer(rec, req, "srv1"); ok {
		t.Error("expected false for an empty stored APIKey")
	}
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", rec.Code)
	}
}

func TestRelayAuthedServer_Success(t *testing.T) {
	h := relayTestHandler()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/mcp-relay/srv1/next-job", nil)
	req.Header.Set("Authorization", "Bearer sk-relay-secret")
	srv, ok := h.relayAuthedServer(rec, req, "srv1")
	if !ok || srv.ID != "srv1" {
		t.Errorf("expected success, got ok=%v srv=%+v", ok, srv)
	}
}

// TestRelayAuthedServer_DecryptsSealedAPIKeyBeforeComparing is a real
// reported bug: with SETTINGS_ENCRYPTION_KEY configured, a relay row's
// stored APIKey is settingscrypto-sealed ciphertext, but
// relayAuthedServer used to compare it directly against the host-agent's
// plaintext bearer token -- a mismatch on every single request, so a
// correctly-configured local-mcp-agent got 401 unconditionally once
// encryption was turned on. The server's own APIKey must be decrypted
// first, same as every other stored API key this package checks against a
// live caller.
func TestRelayAuthedServer_DecryptsSealedAPIKeyBeforeComparing(t *testing.T) {
	key, err := settingscrypto.ParseKey("00000000000000000000000000000000000000000000000000000000000000ab")
	if err != nil {
		t.Fatalf("parsing test key: %v", err)
	}
	sealed, err := settingscrypto.Encrypt(key, "sk-relay-secret")
	if err != nil {
		t.Fatalf("sealing test key: %v", err)
	}
	srv := relayTestServer
	srv.APIKey = sealed
	h := New(Config{
		UserMCPServers:        fixedUserMCPServerStore{byID: map[string]domain.MCPServer{"srv1": srv}},
		SettingsEncryptionKey: key,
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/mcp-relay/srv1/next-job", nil)
	req.Header.Set("Authorization", "Bearer sk-relay-secret")
	got, ok := h.relayAuthedServer(rec, req, "srv1")
	if !ok || got.ID != "srv1" {
		t.Errorf("expected success against the sealed key's plaintext, got ok=%v srv=%+v (status %d)", ok, got, rec.Code)
	}
}

func TestHandleMCPRelayNextJob_Unauthorized(t *testing.T) {
	h := relayTestHandler()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/mcp-relay/srv1/next-job", nil)
	req.SetPathValue("id", "srv1")
	h.handleMCPRelayNextJob(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", rec.Code)
	}
}

func TestHandleMCPRelayNextJob_TimesOutAs204(t *testing.T) {
	old := relayNextJobTimeout
	relayNextJobTimeout = 20 * time.Millisecond
	t.Cleanup(func() { relayNextJobTimeout = old })

	h := relayTestHandler()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/mcp-relay/srv1/next-job", nil)
	req.SetPathValue("id", "srv1")
	req.Header.Set("Authorization", "Bearer sk-relay-secret")
	h.handleMCPRelayNextJob(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Errorf("expected 204, got %d", rec.Code)
	}
}

func TestHandleMCPRelayNextJob_MethodNotAllowed(t *testing.T) {
	h := relayTestHandler()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/mcp-relay/srv1/next-job", nil)
	h.handleMCPRelayNextJob(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected 405, got %d", rec.Code)
	}
}

func TestHandleMCPRelayNextJob_DeliversAQueuedJob(t *testing.T) {
	h := relayTestHandler()
	go func() {
		// Give the handler's own NextJob call a moment to start blocking.
		time.Sleep(20 * time.Millisecond)
		if _, err := h.relayBroker.EnqueueJob("srv1", "run_shell", `{"command":"ls"}`); err != nil {
			t.Errorf("unexpected EnqueueJob error: %v", err)
		}
	}()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/mcp-relay/srv1/next-job", nil)
	req.SetPathValue("id", "srv1")
	req.Header.Set("Authorization", "Bearer sk-relay-secret")
	h.handleMCPRelayNextJob(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var body relayNextJobResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if body.ToolName != "run_shell" || body.ArgumentsJSON != `{"command":"ls"}` || body.JobID == "" {
		t.Errorf("unexpected body: %+v", body)
	}
}

func TestHandleMCPRelay_Unauthorized(t *testing.T) {
	h := relayTestHandler()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/mcp-relay/srv1", bytes.NewReader([]byte(`{}`)))
	req.SetPathValue("id", "srv1")
	h.handleMCPRelay(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", rec.Code)
	}
}

// TestRunRelayTool_NoAgentConnected and TestRunRelayTool_TimesOut exercise
// runRelayTool's own two failure branches directly -- the full protocol
// round trip (TestHandleMCPRelay_FullRoundTrip) only ever exercises its
// happy path.
func TestRunRelayTool_NoAgentConnected(t *testing.T) {
	old := relayEnqueueGraceTimeout
	relayEnqueueGraceTimeout = 20 * time.Millisecond
	t.Cleanup(func() { relayEnqueueGraceTimeout = old })

	h := relayTestHandler()
	res, err := h.runRelayTool(context.Background(), "srv1", "run_shell", runShellArgs{Command: "ls"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError || flattenMCPContent(res.Content) != errRelayNoAgentConnected.Error() {
		t.Errorf("unexpected result: %+v", res)
	}
}

func TestRunRelayTool_TimesOut(t *testing.T) {
	old := relayToolCallTimeout
	relayToolCallTimeout = 20 * time.Millisecond
	t.Cleanup(func() { relayToolCallTimeout = old })

	h := relayTestHandler()
	// A poller blocked in NextJob makes EnqueueJob succeed, but nothing
	// ever calls SubmitResult -- runRelayTool's own WaitResult must then
	// time out on its own, shorter, bound.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		h.relayBroker.NextJob(ctx, "srv1")
	}()
	time.Sleep(20 * time.Millisecond)

	res, err := h.runRelayTool(context.Background(), "srv1", "run_shell", runShellArgs{Command: "ls"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError || flattenMCPContent(res.Content) != "timed out waiting for the host agent to respond" {
		t.Errorf("unexpected result: %+v", res)
	}
}

// TestRunRelayTool_EncodingErrorSurfacesAsToolError covers runRelayTool's
// json.Marshal failure branch -- unreachable with any of the three real
// typed args structs (none can fail to marshal), so this passes a value
// that genuinely can't, to prove the branch itself behaves rather than
// leaving it permanently untested.
func TestRunRelayTool_EncodingErrorSurfacesAsToolError(t *testing.T) {
	h := relayTestHandler()
	res, err := h.runRelayTool(context.Background(), "srv1", "run_shell", make(chan int))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Errorf("expected IsError, got %+v", res)
	}
}

func TestHandleMCPRelayResult_Unauthorized(t *testing.T) {
	h := relayTestHandler()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/mcp-relay/srv1/jobs/job1/result", bytes.NewReader([]byte(`{}`)))
	req.SetPathValue("id", "srv1")
	h.handleMCPRelayResult(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", rec.Code)
	}
}

func TestHandleMCPRelayResult_MethodNotAllowed(t *testing.T) {
	h := relayTestHandler()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/mcp-relay/srv1/jobs/job1/result", nil)
	h.handleMCPRelayResult(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected 405, got %d", rec.Code)
	}
}

func TestHandleMCPRelayResult_InvalidJSONIs400(t *testing.T) {
	h := relayTestHandler()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/mcp-relay/srv1/jobs/job1/result", bytes.NewReader([]byte(`{not json`)))
	req.SetPathValue("id", "srv1")
	req.Header.Set("Authorization", "Bearer sk-relay-secret")
	h.handleMCPRelayResult(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rec.Code)
	}
}

func TestHandleMCPRelayResult_DeliversToWaitingCall(t *testing.T) {
	old := relayEnqueueGraceTimeout
	relayEnqueueGraceTimeout = 20 * time.Millisecond
	t.Cleanup(func() { relayEnqueueGraceTimeout = old })

	h := relayTestHandler()
	job, err := h.relayBroker.EnqueueJob("srv1", "run_shell", `{}`)
	// No poller is waiting, so EnqueueJob itself fails once the (shrunk)
	// grace period elapses -- reach into the broker directly instead to set
	// up an in-flight job the way a real tools/call would (see
	// TestHandleMCPRelay_FullRoundTrip for the real end-to-end path
	// exercising EnqueueJob's own success branch too).
	if err == errRelayNoAgentConnected {
		st := h.relayBroker.stateFor("srv1")
		job = &relayJob{id: randomToken(), serverID: "srv1", resultCh: make(chan relayJobResult, 1)}
		st.inFlight[job.id] = job
	} else if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/mcp-relay/srv1/jobs/"+job.id+"/result", bytes.NewReader([]byte(`{"output":"done","is_error":false}`)))
	req.SetPathValue("id", "srv1")
	req.SetPathValue("jobID", job.id)
	req.Header.Set("Authorization", "Bearer sk-relay-secret")
	h.handleMCPRelayResult(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	select {
	case r := <-job.resultCh:
		if r.output != "done" || r.isError {
			t.Errorf("unexpected result: %+v", r)
		}
	default:
		t.Error("expected the result delivered to the job's channel")
	}
}

// TestHandleMCPRelay_FullRoundTrip is the key end-to-end proof: a real MCP
// client (github.com/modelcontextprotocol/go-sdk/mcp, the exact same
// package mcpclient.Provider uses) dials this handler over plain HTTP via
// StreamableClientTransport with an Authorization: Bearer header -- EXACTLY
// what mcpclient.connect does for any "http" MCPServer with an APIKey
// (TestProvider_Open_HTTPTransport_BearerHeaderSent in
// internal/adapters/mcpclient/client_test.go already proves mcpclient
// sends that same header/value) -- lists tools (expects run_shell/
// read_file/write_file), then calls run_shell while a goroutine plays the
// host-agent's part of the protocol (long-poll next-job, post a result),
// and checks the tool result the MCP client receives matches exactly what
// the simulated host-agent sent back.
// relayServeOneJob plays one long-poll/result round of the host-agent's own
// protocol: poll next-job, reply output for whatever tool it was (keyed by
// tool name so one shared helper covers all three relay tools).
func relayServeOneJob(srv *httptest.Server, outputs map[string]string) error {
	client := &http.Client{Timeout: 10 * time.Second}
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/mcp-relay/srv1/next-job", nil)
	req.Header.Set("Authorization", "Bearer sk-relay-secret")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("next-job: unexpected status %d", resp.StatusCode)
	}
	var job relayNextJobResponse
	if err := json.NewDecoder(resp.Body).Decode(&job); err != nil {
		return err
	}
	output, ok := outputs[job.ToolName]
	if !ok {
		return fmt.Errorf("unexpected tool %q", job.ToolName)
	}
	resultBody, _ := json.Marshal(relayResultRequest{Output: output, IsError: false})
	resReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp-relay/srv1/jobs/"+job.JobID+"/result", bytes.NewReader(resultBody))
	resReq.Header.Set("Authorization", "Bearer sk-relay-secret")
	resResp, err := client.Do(resReq)
	if err != nil {
		return err
	}
	defer resResp.Body.Close()
	if resResp.StatusCode != http.StatusOK {
		return fmt.Errorf("result: unexpected status %d", resResp.StatusCode)
	}
	return nil
}

// TestHandleMCPRelay_FullRoundTrip is the key end-to-end proof: a real MCP
// client (github.com/modelcontextprotocol/go-sdk/mcp, the exact same
// package mcpclient.Provider uses) dials this handler over plain HTTP via
// StreamableClientTransport with an Authorization: Bearer header -- EXACTLY
// what mcpclient.connect does for any "http" MCPServer with an APIKey
// (TestProvider_Open_HTTPTransport_BearerHeaderSent in
// internal/adapters/mcpclient/client_test.go already proves mcpclient
// sends that same header/value) -- lists tools (expects run_shell/
// read_file/write_file) and calls all three while a goroutine plays the
// host-agent's part of the protocol for each (long-poll next-job, post a
// result), checking every tool result the MCP client receives matches
// exactly what the simulated host-agent sent back.
// TestHandleMCPRelay_RejectsNoBrowserOnPublicHost reproduces the real
// production bug this file's handler.go change fixes: search-server always
// listens on a loopback address (127.0.0.1:8080) behind nginx, which
// forwards the public domain straight through via `proxy_set_header Host
// $host` (see packaging/nginx/searchengine.conf) -- so every real
// /mcp-relay/{id} request arrives at a loopback listener with a
// non-loopback Host header. The go-sdk's StreamableHTTPHandler DNS-
// rebinding guard (mcp.StreamableHTTPOptions.DisableLocalhostProtection,
// default false) rejects exactly that shape with a 403 "invalid Host
// header" -- which is why TestHandleMCPRelay_FullRoundTrip above never
// caught this: httptest.NewServer's own srv.URL is 127.0.0.1, so its Host
// header is loopback too, and the guard never fires. This test uses
// hostRewriteRoundTripper to force a non-loopback Host on the wire while
// still dialing the real httptest.NewServer listener, the only way to
// exercise the guard at all (a plain httptest.NewRequest, as every other
// test in this file uses, never populates http.LocalAddrContextKey in the
// first place, so the guard is skipped unconditionally there too).
func TestHandleMCPRelay_RejectsNoBrowserOnPublicHost(t *testing.T) {
	h := relayTestHandler()
	srv := httptest.NewServer(h.RoutesSearch())
	defer srv.Close()

	httpClient := &http.Client{Transport: bearerRoundTripper{apiKey: "sk-relay-secret",
		base: hostRewriteRoundTripper{host: "se.mo-sys.de", base: http.DefaultTransport}}}
	transport := &gosdkmcp.StreamableClientTransport{Endpoint: srv.URL + "/mcp-relay/srv1", HTTPClient: httpClient}
	mcpClient := gosdkmcp.NewClient(&gosdkmcp.Implementation{Name: "test-client", Version: "1"}, nil)
	session, err := mcpClient.Connect(context.Background(), transport, nil)
	if err != nil {
		t.Fatalf("connect behind a loopback listener with a public Host header must succeed (DisableLocalhostProtection), got: %v", err)
	}
	defer session.Close()
}

func TestHandleMCPRelay_FullRoundTrip(t *testing.T) {
	h := relayTestHandler()
	srv := httptest.NewServer(h.RoutesSearch())
	defer srv.Close()

	outputs := map[string]string{
		"run_shell":  "total 0\nfile.txt",
		"read_file":  "file content here",
		"write_file": "ok",
	}
	hostDone := make(chan error, 1)
	go func() {
		for i := 0; i < len(outputs); i++ {
			if err := relayServeOneJob(srv, outputs); err != nil {
				hostDone <- err
				return
			}
		}
		hostDone <- nil
	}()

	mcpClient := gosdkmcp.NewClient(&gosdkmcp.Implementation{Name: "test-client", Version: "1"}, nil)
	httpClient := &http.Client{Transport: bearerRoundTripper{apiKey: "sk-relay-secret", base: http.DefaultTransport}}
	transport := &gosdkmcp.StreamableClientTransport{Endpoint: srv.URL + "/mcp-relay/srv1", HTTPClient: httpClient}
	session, err := mcpClient.Connect(context.Background(), transport, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer session.Close()

	tools, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	assertRelayToolsAdvertised(t, tools.Tools, "run_shell", "read_file", "write_file")
	for _, tool := range tools.Tools {
		if !strings.Contains(tool.Description, relayTestServer.Name) {
			t.Errorf("%s: description %q does not name the connected host (%q)", tool.Name, tool.Description, relayTestServer.Name)
		}
	}

	callsArgs := map[string]map[string]any{
		"run_shell":  {"command": "ls"},
		"read_file":  {"path": "/tmp/x"},
		"write_file": {"path": "/tmp/x", "content": "hi"},
	}
	for toolName, wantOutput := range outputs {
		result, text := callRelayToolRetryingNoAgent(t, session, toolName, callsArgs[toolName])
		if result.IsError || text != wantOutput {
			t.Errorf("%s: unexpected tool result: isError=%v text=%q", toolName, result.IsError, text)
		}
	}

	if err := <-hostDone; err != nil {
		t.Fatalf("simulated host-agent error: %v", err)
	}
}

// assertRelayToolsAdvertised checks that every name in want appears among
// the tools the relay's ListTools call returned.
func assertRelayToolsAdvertised(t *testing.T, got []*gosdkmcp.Tool, want ...string) {
	t.Helper()
	seen := make(map[string]bool, len(want))
	for _, tool := range got {
		seen[tool.Name] = true
	}
	for _, name := range want {
		if !seen[name] {
			t.Errorf("expected tool %q advertised, got %+v", name, got)
		}
	}
}

// callRelayToolRetryingNoAgent calls a relay tool, retrying briefly on "no
// agent is currently connected". Only the very first call races the
// simulated host-agent's goroutine actually reaching its blocking GET
// .../next-job (real network + handler scheduling latency, not just this
// goroutine's own dispatch) -- EnqueueJob fails fast with "no agent
// connected" if it loses that race, exactly as it would in production for an
// agent that hasn't polled yet. Retrying briefly is deterministic and fast on
// an idle machine, tolerant of a loaded CI runner, and still a real failure
// if no agent ever shows up.
func callRelayToolRetryingNoAgent(t *testing.T, session *gosdkmcp.ClientSession, toolName string, args map[string]any) (*gosdkmcp.CallToolResult, string) {
	t.Helper()
	var result *gosdkmcp.CallToolResult
	var err error
	var text string
	deadline := time.Now().Add(2 * time.Second)
	for {
		result, err = mcpClient0CallTool(session, toolName, args)
		if err != nil {
			break
		}
		text = flattenMCPContent(result.Content)
		if !result.IsError || !strings.Contains(text, "no agent is currently connected") || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("CallTool(%s): %v", toolName, err)
	}
	return result, text
}

// TestMCPClientProvider_Open_AgainstRelayHandler_FullRoundTrip is
// TestHandleMCPRelay_FullRoundTrip's stronger sibling: it drives the
// relay endpoint through the actual PRODUCTION client code path --
// mcpclient.Provider.Open, the exact same call ChatService.Chat makes for
// every real chat turn -- rather than a hand-built MCP client, as direct
// proof that mcpclient genuinely needs zero changes for a Kind="relay"
// self-service server (this test's domain.MCPServer is exactly the shape
// account_mcp_servers.go produces for one: Transport "http",
// SelfService true, BaseURL pointing at this handler's own
// /mcp-relay/{id}).
func TestMCPClientProvider_Open_AgainstRelayHandler_FullRoundTrip(t *testing.T) {
	h := relayTestHandler()
	srv := httptest.NewServer(h.RoutesSearch())
	defer srv.Close()

	hostDone := make(chan error, 1)
	go func() {
		client := &http.Client{Timeout: 10 * time.Second}
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/mcp-relay/srv1/next-job", nil)
		req.Header.Set("Authorization", "Bearer sk-relay-secret")
		resp, err := client.Do(req)
		if err != nil {
			hostDone <- err
			return
		}
		defer resp.Body.Close()
		var job relayNextJobResponse
		if err := json.NewDecoder(resp.Body).Decode(&job); err != nil {
			hostDone <- err
			return
		}
		resultBody, _ := json.Marshal(relayResultRequest{Output: "pong", IsError: false})
		resReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp-relay/srv1/jobs/"+job.JobID+"/result", bytes.NewReader(resultBody))
		resReq.Header.Set("Authorization", "Bearer sk-relay-secret")
		resResp, err := client.Do(resReq)
		if err == nil {
			resResp.Body.Close()
		}
		hostDone <- err
	}()
	time.Sleep(50 * time.Millisecond)

	relayServer := domain.MCPServer{
		ID: "srv1", Name: "My Agent", Transport: "http",
		BaseURL: srv.URL + "/mcp-relay/srv1", APIKey: "sk-relay-secret",
		Enabled: true, SelfService: true,
	}
	provider := mcpclient.New()
	session, tools := provider.Open(context.Background(), []domain.MCPServer{relayServer}, nil)
	defer session.Close()

	wantTools := map[string]bool{"run_shell": false, "read_file": false, "write_file": false}
	for _, tool := range tools {
		if _, ok := wantTools[tool.Name]; ok {
			wantTools[tool.Name] = true
		}
	}
	for name, seen := range wantTools {
		if !seen {
			t.Errorf("expected tool %q discovered via mcpclient.Provider.Open, got %+v", name, tools)
		}
	}

	output, err := session.CallTool(context.Background(), "run_shell", `{"command":"echo hi"}`)
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if output != "pong" {
		t.Errorf("expected %q, got %q", "pong", output)
	}
	if err := <-hostDone; err != nil {
		t.Fatalf("simulated host-agent error: %v", err)
	}
}

// bearerRoundTripper mirrors mcpclient's own unexported bearerTransport --
// a local copy since that type isn't exported for a test in another
// package to reuse.
type bearerRoundTripper struct {
	apiKey string
	base   http.RoundTripper
}

func (t bearerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+t.apiKey)
	return t.base.RoundTrip(req)
}

// hostRewriteRoundTripper overwrites req.Host before sending, so the
// connection itself still reaches httptest.NewServer's real loopback
// listener (required for TestHandleMCPRelay_RejectsNoBrowserOnPublicHost
// below to reproduce the bug at all -- see that test's own doc comment)
// while the request line/Host header looks exactly like what nginx
// actually sends in production: proxy_set_header Host $host passes the
// public domain straight through to the loopback upstream.
type hostRewriteRoundTripper struct {
	host string
	base http.RoundTripper
}

func (t hostRewriteRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Host = t.host
	return t.base.RoundTrip(req)
}

func mcpClient0CallTool(session *gosdkmcp.ClientSession, name string, args map[string]any) (*gosdkmcp.CallToolResult, error) {
	return session.CallTool(context.Background(), &gosdkmcp.CallToolParams{Name: name, Arguments: args})
}

func flattenMCPContent(content []gosdkmcp.Content) string {
	var out string
	for _, c := range content {
		if tc, ok := c.(*gosdkmcp.TextContent); ok {
			out += tc.Text
		}
	}
	return out
}

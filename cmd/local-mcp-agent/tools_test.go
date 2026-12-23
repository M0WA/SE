package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func readAuditEntries(t *testing.T, path string) []AuditEntry {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading audit log: %v", err)
	}
	var entries []AuditEntry
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if line == "" {
			continue
		}
		var e AuditEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("unmarshaling audit line %q: %v", line, err)
		}
		entries = append(entries, e)
	}
	return entries
}

func newTestDeps(t *testing.T, root string, elicitTimeout time.Duration) (toolDeps, string) {
	t.Helper()
	auditPath := filepath.Join(t.TempDir(), "audit.log")
	audit, err := NewAuditLogger(auditPath)
	if err != nil {
		t.Fatalf("NewAuditLogger: %v", err)
	}
	t.Cleanup(func() { audit.Close() })
	return toolDeps{allowlistRoot: root, elicitTimeout: elicitTimeout, audit: audit}, auditPath
}

// emptyReq builds a *mcp.CallToolRequest suitable for exercising a "round
// 1" call (no InputResponses yet) -- handleRunShell never touches
// req.Session, only req.Params, so no live transport/session is needed to
// unit-test it directly.
func emptyReq() *mcp.CallToolRequest {
	return &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{}}
}

// retryReq builds the "round 2" request a real MCP client (or this SDK's
// own legacy-protocol compatibility middleware) would send back: the same
// RequestState handleRunShell issued on round 1, plus the client's answer
// to approvalInputKey.
func retryReq(state string, answer *mcp.ElicitResult) *mcp.CallToolRequest {
	return &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{
		RequestState:   state,
		InputResponses: mcp.InputResponseMap{approvalInputKey: answer},
	}}
}

func TestEvaluateRunShellApproval(t *testing.T) {
	future := time.Now().Add(time.Hour).Format(time.RFC3339Nano)
	past := time.Now().Add(-time.Hour).Format(time.RFC3339Nano)

	cases := []struct {
		name     string
		state    string
		resp     mcp.InputResponse
		approved bool
		reason   string
	}{
		{"approved", future, &mcp.ElicitResult{Action: "accept", Content: map[string]any{"approve": true}}, true, "approved"},
		{"declined via form", future, &mcp.ElicitResult{Action: "accept", Content: map[string]any{"approve": false}}, false, "declined"},
		{"declined", future, &mcp.ElicitResult{Action: "decline"}, false, "declined"},
		{"cancelled", future, &mcp.ElicitResult{Action: "cancel"}, false, "cancelled"},
		{"missing approve key", future, &mcp.ElicitResult{Action: "accept", Content: map[string]any{}}, false, "declined"},
		{"nil response", future, nil, false, "no elicitation answer received"},
		{"wrong response type", future, &mcp.ListRootsResult{}, false, "no elicitation answer received"},
		{"past deadline overrides approval", past, &mcp.ElicitResult{Action: "accept", Content: map[string]any{"approve": true}}, false, "no response within the approval timeout"},
		{"unparseable state does not block approval", "not-a-timestamp", &mcp.ElicitResult{Action: "accept", Content: map[string]any{"approve": true}}, true, "approved"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			approved, reason := evaluateRunShellApproval(tc.state, tc.resp)
			if approved != tc.approved || reason != tc.reason {
				t.Errorf("evaluateRunShellApproval(%q, %v) = (%v, %q), want (%v, %q)", tc.state, tc.resp, approved, reason, tc.approved, tc.reason)
			}
		})
	}
}

func TestRunCommandSuccess(t *testing.T) {
	dir := t.TempDir()
	output, exitCode, timedOut, err := runCommand(context.Background(), "echo hello", dir)
	if err != nil {
		t.Fatalf("runCommand: %v", err)
	}
	if timedOut {
		t.Error("expected timedOut=false")
	}
	if exitCode != 0 {
		t.Errorf("exitCode = %d, want 0", exitCode)
	}
	if !strings.Contains(output, "hello") {
		t.Errorf("output = %q, want it to contain %q", output, "hello")
	}
}

func TestRunCommandNonZeroExit(t *testing.T) {
	_, exitCode, timedOut, err := runCommand(context.Background(), "exit 3", t.TempDir())
	if err != nil {
		t.Fatalf("runCommand: %v", err)
	}
	if exitCode != 3 {
		t.Errorf("exitCode = %d, want 3", exitCode)
	}
	if timedOut {
		t.Error("expected timedOut=false")
	}
}

func TestRunCommandTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, _, timedOut, err := runCommand(ctx, "sleep 2", t.TempDir())
	if err != nil {
		t.Fatalf("runCommand: %v", err)
	}
	if !timedOut {
		t.Error("expected timedOut=true")
	}
}

func TestRunCommandOutputTruncated(t *testing.T) {
	output, _, _, err := runCommand(context.Background(), "yes | head -c 2000000", t.TempDir())
	if err != nil {
		t.Fatalf("runCommand: %v", err)
	}
	if !strings.Contains(output, "truncated") {
		t.Errorf("expected a truncation notice in output, got %d bytes without one", len(output))
	}
	if len(output) > maxExecOutputBytes+200 {
		t.Errorf("output len = %d, want roughly capped at maxExecOutputBytes (%d)", len(output), maxExecOutputBytes)
	}
}

func TestRunCommandStartFailure(t *testing.T) {
	_, _, _, err := runCommand(context.Background(), "echo hi", "/no/such/directory/at/all")
	if err == nil {
		t.Fatal("expected an error when the working directory doesn't exist")
	}
}

func TestLimitedWriter(t *testing.T) {
	var buf bytes.Buffer
	lw := &limitedWriter{w: &buf, limit: 5}

	n, err := lw.Write([]byte("hello world"))
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if n != len("hello world") {
		t.Errorf("Write returned n=%d, want %d (full original length, no short-write)", n, len("hello world"))
	}
	if buf.String() != "hello" {
		t.Errorf("buffered = %q, want %q", buf.String(), "hello")
	}
	if !lw.truncated {
		t.Error("expected truncated=true")
	}

	// A second write once already at the cap should be a no-op, not an
	// error, and still report truncated.
	n2, err := lw.Write([]byte("more"))
	if err != nil {
		t.Fatalf("second Write: %v", err)
	}
	if n2 != len("more") {
		t.Errorf("second Write n = %d, want %d", n2, len("more"))
	}
	if buf.String() != "hello" {
		t.Errorf("buffered after second write = %q, want unchanged %q", buf.String(), "hello")
	}
}

func TestHandleRunShellEmptyCommand(t *testing.T) {
	root := t.TempDir()
	deps, _ := newTestDeps(t, root, time.Second)

	res, _, err := handleRunShell(context.Background(), emptyReq(), deps, runShellArgs{})
	if err != nil {
		t.Fatalf("handleRunShell: %v", err)
	}
	if !res.IsError {
		t.Error("expected IsError for an empty command")
	}
}

func TestHandleRunShellRejectedCwd(t *testing.T) {
	root := t.TempDir()
	deps, auditPath := newTestDeps(t, root, time.Second)

	res, _, err := handleRunShell(context.Background(), emptyReq(), deps, runShellArgs{Command: "echo hi", Cwd: "../escape"})
	if err != nil {
		t.Fatalf("handleRunShell: %v", err)
	}
	if !res.IsError {
		t.Error("expected IsError for a cwd outside the allowlist root")
	}
	entries := readAuditEntries(t, auditPath)
	if len(entries) != 1 || entries[0].Status != "rejected" {
		t.Errorf("audit entries = %+v, want one \"rejected\" entry", entries)
	}
}

func TestHandleRunShellCwdNotADirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "notadir"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	deps, auditPath := newTestDeps(t, root, time.Second)

	res, _, err := handleRunShell(context.Background(), emptyReq(), deps, runShellArgs{Command: "echo hi", Cwd: "notadir"})
	if err != nil {
		t.Fatalf("handleRunShell: %v", err)
	}
	if !res.IsError {
		t.Error("expected IsError for a cwd that is not a directory")
	}
	entries := readAuditEntries(t, auditPath)
	if len(entries) != 1 || entries[0].Status != "rejected" {
		t.Errorf("audit entries = %+v", entries)
	}
}

func TestHandleRunShellFirstRoundAsksForApproval(t *testing.T) {
	root := t.TempDir()
	deps, auditPath := newTestDeps(t, root, time.Second)

	res, _, err := handleRunShell(context.Background(), emptyReq(), deps, runShellArgs{Command: "echo hello"})
	if err != nil {
		t.Fatalf("handleRunShell: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected error result on round 1: %+v", res.Content)
	}
	if len(res.InputRequests) != 1 {
		t.Fatalf("InputRequests = %+v, want exactly one", res.InputRequests)
	}
	if _, ok := res.InputRequests[approvalInputKey].(*mcp.ElicitParams); !ok {
		t.Errorf("InputRequests[%q] type = %T, want *mcp.ElicitParams", approvalInputKey, res.InputRequests[approvalInputKey])
	}
	if res.RequestState == "" {
		t.Error("expected a non-empty RequestState to carry the approval deadline across the round trip")
	}
	if entries := readAuditEntries(t, auditPath); len(entries) != 0 {
		t.Errorf("round 1 should not audit-log yet (no outcome exists), got %+v", entries)
	}
}

func TestHandleRunShellApprovedAndExecuted(t *testing.T) {
	root := t.TempDir()
	deps, auditPath := newTestDeps(t, root, time.Second)

	round1, _, err := handleRunShell(context.Background(), emptyReq(), deps, runShellArgs{Command: "echo hello"})
	if err != nil {
		t.Fatalf("handleRunShell (round 1): %v", err)
	}

	req2 := retryReq(round1.RequestState, &mcp.ElicitResult{Action: "accept", Content: map[string]any{"approve": true}})
	res, _, err := handleRunShell(context.Background(), req2, deps, runShellArgs{Command: "echo hello"})
	if err != nil {
		t.Fatalf("handleRunShell (round 2): %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected error result: %+v", res.Content)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	var parsed runShellResult
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		t.Fatalf("unmarshaling result: %v (%q)", err, text)
	}
	if parsed.ExitCode != 0 || !strings.Contains(parsed.Output, "hello") {
		t.Errorf("parsed result = %+v", parsed)
	}

	entries := readAuditEntries(t, auditPath)
	if len(entries) != 1 || entries[0].Status != "executed" {
		t.Errorf("audit entries = %+v, want one \"executed\" entry", entries)
	}
}

func TestHandleRunShellDenied(t *testing.T) {
	root := t.TempDir()
	deps, auditPath := newTestDeps(t, root, time.Second)

	round1, _, err := handleRunShell(context.Background(), emptyReq(), deps, runShellArgs{Command: "echo hello"})
	if err != nil {
		t.Fatalf("handleRunShell (round 1): %v", err)
	}

	req2 := retryReq(round1.RequestState, &mcp.ElicitResult{Action: "decline"})
	res, _, err := handleRunShell(context.Background(), req2, deps, runShellArgs{Command: "echo hello"})
	if err != nil {
		t.Fatalf("handleRunShell (round 2): %v", err)
	}
	if res.IsError {
		t.Error("a denial is reported as a clear result, not a tool error")
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(text, "not approved") {
		t.Errorf("result text = %q", text)
	}
	entries := readAuditEntries(t, auditPath)
	if len(entries) != 1 || entries[0].Status != "denied" {
		t.Errorf("audit entries = %+v, want one \"denied\" entry", entries)
	}
}

func TestHandleRunShellTimedOut(t *testing.T) {
	root := t.TempDir()
	deps, auditPath := newTestDeps(t, root, time.Second)

	// Simulate an answer that arrives after this handler's own approval
	// deadline already passed -- overridden to a denial regardless of what
	// the (late) answer actually said.
	pastState := time.Now().Add(-time.Minute).Format(time.RFC3339Nano)
	req2 := retryReq(pastState, &mcp.ElicitResult{Action: "accept", Content: map[string]any{"approve": true}})
	res, _, err := handleRunShell(context.Background(), req2, deps, runShellArgs{Command: "echo hello"})
	if err != nil {
		t.Fatalf("handleRunShell (round 2): %v", err)
	}
	if res.IsError {
		t.Error("a timeout is reported as a clear result, not a tool error")
	}
	entries := readAuditEntries(t, auditPath)
	if len(entries) != 1 || entries[0].Status != "timed_out" {
		t.Errorf("audit entries = %+v, want one \"timed_out\" entry", entries)
	}
}

func TestHandleReadFile(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("hi there"), 0o644); err != nil {
		t.Fatal(err)
	}
	deps, auditPath := newTestDeps(t, root, time.Second)

	res, _, err := handleReadFile(deps, readFileArgs{Path: "f.txt"})
	if err != nil {
		t.Fatalf("handleReadFile: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected error: %+v", res.Content)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if text != "hi there" {
		t.Errorf("content = %q", text)
	}
	entries := readAuditEntries(t, auditPath)
	if len(entries) != 1 || entries[0].Status != "executed" {
		t.Errorf("audit entries = %+v", entries)
	}
}

func TestHandleReadFileRejectedPath(t *testing.T) {
	root := t.TempDir()
	deps, auditPath := newTestDeps(t, root, time.Second)

	res, _, err := handleReadFile(deps, readFileArgs{Path: "../escape.txt"})
	if err != nil {
		t.Fatalf("handleReadFile: %v", err)
	}
	if !res.IsError {
		t.Error("expected IsError for a path outside the allowlist root")
	}
	entries := readAuditEntries(t, auditPath)
	if len(entries) != 1 || entries[0].Status != "rejected" {
		t.Errorf("audit entries = %+v", entries)
	}
}

func TestHandleReadFileNotFound(t *testing.T) {
	root := t.TempDir()
	deps, auditPath := newTestDeps(t, root, time.Second)

	res, _, err := handleReadFile(deps, readFileArgs{Path: "missing.txt"})
	if err != nil {
		t.Fatalf("handleReadFile: %v", err)
	}
	if !res.IsError {
		t.Error("expected IsError for a missing file")
	}
	entries := readAuditEntries(t, auditPath)
	if len(entries) != 1 || entries[0].Status != "error" {
		t.Errorf("audit entries = %+v", entries)
	}
}

func TestHandleReadFileTooLarge(t *testing.T) {
	root := t.TempDir()
	big := make([]byte, maxFileBytes+1)
	if err := os.WriteFile(filepath.Join(root, "big.bin"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	deps, auditPath := newTestDeps(t, root, time.Second)

	res, _, err := handleReadFile(deps, readFileArgs{Path: "big.bin"})
	if err != nil {
		t.Fatalf("handleReadFile: %v", err)
	}
	if !res.IsError {
		t.Error("expected IsError for an oversized file")
	}
	entries := readAuditEntries(t, auditPath)
	if len(entries) != 1 || entries[0].Status != "rejected" {
		t.Errorf("audit entries = %+v", entries)
	}
}

func TestHandleWriteFile(t *testing.T) {
	root := t.TempDir()
	deps, auditPath := newTestDeps(t, root, time.Second)

	res, _, err := handleWriteFile(deps, writeFileArgs{Path: "out.txt", Content: "hello"})
	if err != nil {
		t.Fatalf("handleWriteFile: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected error: %+v", res.Content)
	}
	data, err := os.ReadFile(filepath.Join(root, "out.txt"))
	if err != nil {
		t.Fatalf("reading written file: %v", err)
	}
	if string(data) != "hello" {
		t.Errorf("file content = %q", data)
	}
	var parsed writeFileResult
	if err := json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &parsed); err != nil {
		t.Fatalf("unmarshaling result: %v", err)
	}
	if parsed.BytesWritten != 5 {
		t.Errorf("BytesWritten = %d, want 5", parsed.BytesWritten)
	}
	entries := readAuditEntries(t, auditPath)
	if len(entries) != 1 || entries[0].Status != "executed" {
		t.Errorf("audit entries = %+v", entries)
	}
}

func TestHandleWriteFileRejectedPath(t *testing.T) {
	root := t.TempDir()
	deps, auditPath := newTestDeps(t, root, time.Second)

	res, _, err := handleWriteFile(deps, writeFileArgs{Path: "../escape.txt", Content: "x"})
	if err != nil {
		t.Fatalf("handleWriteFile: %v", err)
	}
	if !res.IsError {
		t.Error("expected IsError for a path outside the allowlist root")
	}
	if _, statErr := os.Stat(filepath.Join(filepath.Dir(root), "escape.txt")); statErr == nil {
		t.Error("file was written outside the allowlist root")
	}
	entries := readAuditEntries(t, auditPath)
	if len(entries) != 1 || entries[0].Status != "rejected" {
		t.Errorf("audit entries = %+v", entries)
	}
}

func TestHandleWriteFileTooLarge(t *testing.T) {
	root := t.TempDir()
	deps, auditPath := newTestDeps(t, root, time.Second)

	res, _, err := handleWriteFile(deps, writeFileArgs{Path: "out.txt", Content: strings.Repeat("x", maxFileBytes+1)})
	if err != nil {
		t.Fatalf("handleWriteFile: %v", err)
	}
	if !res.IsError {
		t.Error("expected IsError for oversized content")
	}
	if _, statErr := os.Stat(filepath.Join(root, "out.txt")); statErr == nil {
		t.Error("oversized content should not have been written")
	}
	entries := readAuditEntries(t, auditPath)
	if len(entries) != 1 || entries[0].Status != "rejected" {
		t.Errorf("audit entries = %+v", entries)
	}
}

func TestHandleWriteFileError(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "target"), 0o755); err != nil {
		t.Fatal(err)
	}
	deps, auditPath := newTestDeps(t, root, time.Second)

	res, _, err := handleWriteFile(deps, writeFileArgs{Path: "target", Content: "x"})
	if err != nil {
		t.Fatalf("handleWriteFile: %v", err)
	}
	if !res.IsError {
		t.Error("expected IsError when the target path is a directory")
	}
	entries := readAuditEntries(t, auditPath)
	if len(entries) != 1 || entries[0].Status != "error" {
		t.Errorf("audit entries = %+v", entries)
	}
}

func TestErrorResult(t *testing.T) {
	res := errorResult("boom")
	if !res.IsError {
		t.Error("expected IsError=true")
	}
	if res.Content[0].(*mcp.TextContent).Text != "boom" {
		t.Errorf("text = %q", res.Content[0].(*mcp.TextContent).Text)
	}
}

func TestCwdOrRoot(t *testing.T) {
	if got := cwdOrRoot(""); got != "." {
		t.Errorf("cwdOrRoot(\"\") = %q, want \".\"", got)
	}
	if got := cwdOrRoot("sub"); got != "sub" {
		t.Errorf("cwdOrRoot(\"sub\") = %q, want \"sub\"", got)
	}
}

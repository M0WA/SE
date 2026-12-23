package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func newTestExecutor(t *testing.T) (*ToolExecutor, string) {
	t.Helper()
	root := t.TempDir()
	auditPath := filepath.Join(t.TempDir(), "audit.log")
	audit, err := NewAuditLogger(auditPath)
	if err != nil {
		t.Fatalf("NewAuditLogger: %v", err)
	}
	t.Cleanup(func() { audit.Close() })
	return &ToolExecutor{AllowlistRoot: root, Audit: audit}, auditPath
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}

func TestExecute_UnknownTool(t *testing.T) {
	exec, _ := newTestExecutor(t)
	res := exec.Execute(context.Background(), Job{ID: "1", Tool: "frobnicate"})
	if res.Error == "" {
		t.Fatal("expected error for unknown tool")
	}
	if res.ID != "1" {
		t.Errorf("ID = %q", res.ID)
	}
}

func TestRunShell_Success(t *testing.T) {
	exec, auditPath := newTestExecutor(t)
	res := exec.Execute(context.Background(), Job{
		ID:   "job-1",
		Tool: "run_shell",
		Args: mustJSON(t, runShellArgs{Command: "echo hello"}),
	})
	if res.Error != "" {
		t.Fatalf("unexpected error: %s", res.Error)
	}
	var out runShellResult
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}
	if out.ExitCode != 0 {
		t.Errorf("ExitCode = %d", out.ExitCode)
	}
	if !strings.Contains(out.Output, "hello") {
		t.Errorf("Output = %q", out.Output)
	}
	data, _ := os.ReadFile(auditPath)
	if !strings.Contains(string(data), "executed") {
		t.Errorf("expected audit log to record execution, got %q", data)
	}
}

func TestRunShell_NonZeroExit(t *testing.T) {
	exec, _ := newTestExecutor(t)
	res := exec.Execute(context.Background(), Job{
		ID:   "job-2",
		Tool: "run_shell",
		Args: mustJSON(t, runShellArgs{Command: "exit 7"}),
	})
	if res.Error != "" {
		t.Fatalf("unexpected top-level error: %s", res.Error)
	}
	var out runShellResult
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}
	if out.ExitCode != 7 {
		t.Errorf("ExitCode = %d, want 7", out.ExitCode)
	}
}

func TestRunShell_EmptyCommand(t *testing.T) {
	exec, _ := newTestExecutor(t)
	res := exec.Execute(context.Background(), Job{
		ID:   "job-3",
		Tool: "run_shell",
		Args: mustJSON(t, runShellArgs{Command: ""}),
	})
	if res.Error == "" {
		t.Fatal("expected error for empty command")
	}
}

func TestRunShell_InvalidArgs(t *testing.T) {
	exec, _ := newTestExecutor(t)
	res := exec.Execute(context.Background(), Job{ID: "j", Tool: "run_shell", Args: json.RawMessage(`not json`)})
	if res.Error == "" {
		t.Fatal("expected error for invalid args")
	}
}

func TestRunShell_CwdEscapesRoot(t *testing.T) {
	exec, _ := newTestExecutor(t)
	res := exec.Execute(context.Background(), Job{
		ID:   "job-4",
		Tool: "run_shell",
		Args: mustJSON(t, runShellArgs{Command: "pwd", Cwd: "../../etc"}),
	})
	if res.Error == "" {
		t.Fatal("expected rejection for cwd escaping allowlist root")
	}
}

func TestRunShell_CwdNotADirectory(t *testing.T) {
	exec, _ := newTestExecutor(t)
	if err := os.WriteFile(filepath.Join(exec.AllowlistRoot, "file.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := exec.Execute(context.Background(), Job{
		ID:   "job-5",
		Tool: "run_shell",
		Args: mustJSON(t, runShellArgs{Command: "pwd", Cwd: "file.txt"}),
	})
	if res.Error == "" {
		t.Fatal("expected rejection for a cwd that is not a directory")
	}
}

func TestRunShell_ValidCwd(t *testing.T) {
	exec, _ := newTestExecutor(t)
	if err := os.Mkdir(filepath.Join(exec.AllowlistRoot, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	res := exec.Execute(context.Background(), Job{
		ID:   "job-6",
		Tool: "run_shell",
		Args: mustJSON(t, runShellArgs{Command: "pwd", Cwd: "sub"}),
	})
	if res.Error != "" {
		t.Fatalf("unexpected error: %s", res.Error)
	}
	var out runShellResult
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}
	if !strings.Contains(out.Output, "sub") {
		t.Errorf("expected pwd output to contain 'sub', got %q", out.Output)
	}
}

func TestRunShell_Timeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sleep/sh differ on windows")
	}
	exec, _ := newTestExecutor(t)
	origTimeout, origWaitDelay := execTimeout, execWaitDelay
	execTimeout = 50 * time.Millisecond
	execWaitDelay = 100 * time.Millisecond
	defer func() { execTimeout, execWaitDelay = origTimeout, origWaitDelay }()

	res := exec.Execute(context.Background(), Job{
		ID:   "job-7",
		Tool: "run_shell",
		Args: mustJSON(t, runShellArgs{Command: "sleep 30"}),
	})
	if res.Error != "" {
		t.Fatalf("unexpected top-level error: %s", res.Error)
	}
	var out runShellResult
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}
	if !out.TimedOut {
		t.Error("expected TimedOut to be true")
	}
}

func TestRunShell_OutputCapped(t *testing.T) {
	exec, _ := newTestExecutor(t)
	res := exec.Execute(context.Background(), Job{
		ID:   "job-8",
		Tool: "run_shell",
		Args: mustJSON(t, runShellArgs{Command: "yes | head -c 2000000"}),
	})
	if res.Error != "" {
		t.Fatalf("unexpected error: %s", res.Error)
	}
	var out runShellResult
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}
	if len(out.Output) > maxExecOutputBytes {
		t.Errorf("output len = %d, exceeds cap %d", len(out.Output), maxExecOutputBytes)
	}
}

func TestReadFile_Success(t *testing.T) {
	exec, _ := newTestExecutor(t)
	if err := os.WriteFile(filepath.Join(exec.AllowlistRoot, "f.txt"), []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := exec.Execute(context.Background(), Job{
		ID:   "r1",
		Tool: "read_file",
		Args: mustJSON(t, readFileArgs{Path: "f.txt"}),
	})
	if res.Error != "" {
		t.Fatalf("unexpected error: %s", res.Error)
	}
	var out readFileResult
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}
	if out.Content != "hello world" {
		t.Errorf("Content = %q", out.Content)
	}
}

func TestReadFile_InvalidArgs(t *testing.T) {
	exec, _ := newTestExecutor(t)
	res := exec.Execute(context.Background(), Job{ID: "r", Tool: "read_file", Args: json.RawMessage(`not json`)})
	if res.Error == "" {
		t.Fatal("expected error for invalid args")
	}
}

func TestReadFile_EscapesRoot(t *testing.T) {
	exec, _ := newTestExecutor(t)
	res := exec.Execute(context.Background(), Job{
		ID:   "r2",
		Tool: "read_file",
		Args: mustJSON(t, readFileArgs{Path: "../../etc/passwd"}),
	})
	if res.Error == "" {
		t.Fatal("expected rejection for path escaping allowlist root")
	}
}

func TestReadFile_NotFound(t *testing.T) {
	exec, _ := newTestExecutor(t)
	res := exec.Execute(context.Background(), Job{
		ID:   "r3",
		Tool: "read_file",
		Args: mustJSON(t, readFileArgs{Path: "nope.txt"}),
	})
	if res.Error == "" {
		t.Fatal("expected error for nonexistent file")
	}
}

func TestReadFile_TooLarge(t *testing.T) {
	exec, _ := newTestExecutor(t)
	big := make([]byte, maxFileBytes+1)
	if err := os.WriteFile(filepath.Join(exec.AllowlistRoot, "big.txt"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	res := exec.Execute(context.Background(), Job{
		ID:   "r4",
		Tool: "read_file",
		Args: mustJSON(t, readFileArgs{Path: "big.txt"}),
	})
	if res.Error == "" {
		t.Fatal("expected error for file exceeding size limit")
	}
}

func TestReadFile_IsADirectory(t *testing.T) {
	exec, _ := newTestExecutor(t)
	if err := os.Mkdir(filepath.Join(exec.AllowlistRoot, "adir"), 0o755); err != nil {
		t.Fatal(err)
	}
	res := exec.Execute(context.Background(), Job{
		ID:   "r5",
		Tool: "read_file",
		Args: mustJSON(t, readFileArgs{Path: "adir"}),
	})
	if res.Error == "" {
		t.Fatal("expected error reading a directory as a file")
	}
}

func TestWriteFile_Success(t *testing.T) {
	exec, _ := newTestExecutor(t)
	res := exec.Execute(context.Background(), Job{
		ID:   "w1",
		Tool: "write_file",
		Args: mustJSON(t, writeFileArgs{Path: "out.txt", Content: "hi there"}),
	})
	if res.Error != "" {
		t.Fatalf("unexpected error: %s", res.Error)
	}
	var out writeFileResult
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}
	if out.BytesWritten != len("hi there") {
		t.Errorf("BytesWritten = %d", out.BytesWritten)
	}
	data, err := os.ReadFile(filepath.Join(exec.AllowlistRoot, "out.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "hi there" {
		t.Errorf("file content = %q", data)
	}
}

func TestWriteFile_InvalidArgs(t *testing.T) {
	exec, _ := newTestExecutor(t)
	res := exec.Execute(context.Background(), Job{ID: "w", Tool: "write_file", Args: json.RawMessage(`not json`)})
	if res.Error == "" {
		t.Fatal("expected error for invalid args")
	}
}

func TestWriteFile_EscapesRoot(t *testing.T) {
	exec, _ := newTestExecutor(t)
	res := exec.Execute(context.Background(), Job{
		ID:   "w2",
		Tool: "write_file",
		Args: mustJSON(t, writeFileArgs{Path: "../escape.txt", Content: "x"}),
	})
	if res.Error == "" {
		t.Fatal("expected rejection for path escaping allowlist root")
	}
}

func TestWriteFile_TooLarge(t *testing.T) {
	exec, _ := newTestExecutor(t)
	res := exec.Execute(context.Background(), Job{
		ID:   "w3",
		Tool: "write_file",
		Args: mustJSON(t, writeFileArgs{Path: "big.txt", Content: strings.Repeat("a", maxFileBytes+1)}),
	})
	if res.Error == "" {
		t.Fatal("expected error for content exceeding size limit")
	}
}

func TestLimitedBuffer_CapsAcrossMultipleWrites(t *testing.T) {
	var b limitedBuffer
	threeQuarters := make([]byte, maxExecOutputBytes/4*3)
	n, err := b.Write(threeQuarters)
	if err != nil || n != len(threeQuarters) {
		t.Fatalf("first Write: n=%d err=%v", n, err)
	}
	// Second write (a full cap's worth) is strictly bigger than what's
	// left (a quarter of the cap) -- exercises the "truncate to
	// remaining" partial-write branch, distinct from the exactly-full and
	// already-full cases below.
	full := make([]byte, maxExecOutputBytes)
	n, err = b.Write(full)
	if err != nil || n != len(full) {
		t.Fatalf("second Write: n=%d err=%v", n, err)
	}
	if b.buf.Len() != maxExecOutputBytes {
		t.Fatalf("buf.Len() = %d, want %d", b.buf.Len(), maxExecOutputBytes)
	}
	// Buffer is now exactly full -- a further write must be silently
	// dropped (remaining <= 0 branch), not grow the buffer further.
	n, err = b.Write([]byte("overflow"))
	if err != nil || n != len("overflow") {
		t.Fatalf("third Write: n=%d err=%v", n, err)
	}
	if b.buf.Len() != maxExecOutputBytes {
		t.Errorf("buf.Len() after overflow write = %d, want unchanged %d", b.buf.Len(), maxExecOutputBytes)
	}
}

func TestOkResult_MarshalError(t *testing.T) {
	exec, _ := newTestExecutor(t)
	// A channel can't be JSON-marshaled -- exercises okResult's own
	// marshal-error fallback.
	res := exec.okResult(Job{ID: "j"}, make(chan int))
	if res.Error == "" {
		t.Fatal("expected a marshal error")
	}
}

func TestRunShell_CommandFailsToStart(t *testing.T) {
	exec, _ := newTestExecutor(t)
	orig := shellPath
	shellPath = "/no/such/shell-binary"
	defer func() { shellPath = orig }()

	res := exec.Execute(context.Background(), Job{
		ID:   "job-9",
		Tool: "run_shell",
		Args: mustJSON(t, runShellArgs{Command: "echo hi"}),
	})
	if res.Error == "" {
		t.Fatal("expected an error when the shell binary itself can't be started")
	}
}

func TestWriteFile_ParentMissing(t *testing.T) {
	exec, _ := newTestExecutor(t)
	res := exec.Execute(context.Background(), Job{
		ID:   "w4",
		Tool: "write_file",
		Args: mustJSON(t, writeFileArgs{Path: "nosuchdir/out.txt", Content: "x"}),
	})
	if res.Error == "" {
		t.Fatal("expected error writing into a nonexistent parent directory")
	}
}

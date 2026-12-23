// This file implements the three tools this agent executes locally:
// run_shell (runs a shell command), read_file and write_file (both gated
// by ResolveInRoot's allowlist check, see allowlist.go). Unlike the
// earlier, now-superseded design, no confirmation/elicitation logic lives
// here at all: the backend's own generalized approval gate decides whether
// a job is allowed to run at all before it is ever sent to this agent, so
// by the time Execute is called the job is simply run, and its outcome --
// success or failure -- is reported honestly. Every execution, whatever its
// outcome, is recorded via Audit (see audit.go).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"time"
)

const (
	// maxExecOutputBytes caps how much combined stdout+stderr a single
	// run_shell call captures and returns -- a runaway command (e.g. one
	// that floods stdout) must not be able to exhaust this process's
	// memory or balloon the result posted back to the relay.
	maxExecOutputBytes = 1 << 20 // 1 MiB

	// maxFileBytes caps a single read_file/write_file call -- generous
	// enough for ordinary config/source files, small enough that a huge
	// file can't be read wholesale into memory or blow up the posted
	// result. Mirrors this repo's own maxSandboxInputFileBytes/
	// maxUploadedFileBytes-style ceilings (cmd/mcp-sandbox/main.go).
	maxFileBytes = 10 << 20 // 10 MiB

)

// execTimeout bounds how long a single run_shell command may run before
// it's killed and reported as timed out. A var, not a const, so tests can
// shrink it instead of actually waiting 5 minutes to exercise the timeout
// path.
var execTimeout = 5 * time.Minute

// execWaitDelay is cmd.WaitDelay's value -- see its own comment at the
// call site below. A var, not a const, for the same reason as execTimeout.
var execWaitDelay = 5 * time.Second

// shellPath is the shell run_shell invokes commands through. A var, not a
// const, so a test can point it at a nonexistent path to exercise the
// "command failed to even start" error path distinctly from a command that
// started and exited non-zero.
var shellPath = "/bin/sh"

// Job is one unit of work received from the relay -- see client.go for the
// wire shape this is decoded from.
type Job struct {
	ID   string          `json:"id"`
	Tool string          `json:"tool"`
	Args json.RawMessage `json:"args"`
}

// JobResult is this agent's report of what happened executing a Job --
// posted back to the relay via client.go. Exactly one of Output/Error is
// set: a job that fails to execute (bad args, a rejected path, a command
// that errors or times out) still gets a JobResult, with Error describing
// why, never a silently dropped job.
type JobResult struct {
	ID     string          `json:"id"`
	Output json.RawMessage `json:"output,omitempty"`
	Error  string          `json:"error,omitempty"`
}

type runShellArgs struct {
	Command string `json:"command"`
	Cwd     string `json:"cwd,omitempty"`
}

type runShellResult struct {
	ExitCode int    `json:"exit_code"`
	TimedOut bool   `json:"timed_out"`
	Output   string `json:"output"`
}

type readFileArgs struct {
	Path string `json:"path"`
}

type readFileResult struct {
	Content string `json:"content"`
}

type writeFileArgs struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type writeFileResult struct {
	BytesWritten int    `json:"bytes_written"`
	Path         string `json:"path"`
}

// ToolExecutor executes a Job's tool locally and records it via Audit.
type ToolExecutor struct {
	AllowlistRoot string
	Audit         *AuditLogger
}

// Execute runs job.Tool with job.Args and returns the JobResult to post
// back to the relay. It never panics or returns a Go error itself -- any
// failure (unknown tool, bad args, a rejected path, a failed command) is
// captured as JobResult.Error instead, since the relay expects exactly one
// result per job, success or failure.
func (e *ToolExecutor) Execute(ctx context.Context, job Job) JobResult {
	switch job.Tool {
	case "run_shell":
		return e.runShell(ctx, job)
	case "read_file":
		return e.readFile(job)
	case "write_file":
		return e.writeFile(job)
	default:
		msg := fmt.Sprintf("unknown tool %q", job.Tool)
		e.Audit.Log(AuditEntry{JobID: job.ID, Tool: job.Tool, Status: "rejected", Detail: msg})
		return JobResult{ID: job.ID, Error: msg}
	}
}

func (e *ToolExecutor) runShell(ctx context.Context, job Job) JobResult {
	var args runShellArgs
	if err := json.Unmarshal(job.Args, &args); err != nil {
		return e.rejectf(job, nil, "invalid run_shell args: %v", err)
	}
	auditArgs := map[string]any{"command": args.Command, "cwd": args.Cwd}
	if args.Command == "" {
		return e.rejectf(job, auditArgs, "command must not be empty")
	}

	cwd := e.AllowlistRoot
	if args.Cwd != "" {
		resolved, err := ResolveInRoot(e.AllowlistRoot, args.Cwd)
		if err != nil {
			return e.rejectf(job, auditArgs, "%v", err)
		}
		cwd = resolved
	}
	info, err := os.Stat(cwd)
	if err != nil || !info.IsDir() {
		return e.rejectf(job, auditArgs, "cwd %q is not an existing directory", args.Cwd)
	}

	execCtx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()

	cmd := exec.CommandContext(execCtx, shellPath, "-c", args.Command)
	cmd.Dir = cwd
	var out limitedBuffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	// WaitDelay bounds how long Wait (called inside Run) waits for
	// Stdout/Stderr's copying goroutines after the process is
	// killed/exits -- without it, a killed command whose output pipe is
	// still held open by an orphaned grandchild (e.g. a shell command
	// that forks a background process instead of exec-replacing into it)
	// would make Run block for however long that grandchild keeps
	// running, defeating execTimeout's own bound entirely.
	cmd.WaitDelay = execWaitDelay

	runErr := cmd.Run()
	timedOut := execCtx.Err() == context.DeadlineExceeded

	result := runShellResult{Output: out.String(), TimedOut: timedOut}
	if timedOut {
		result.ExitCode = -1
	} else if runErr != nil {
		if exitErr, ok := runErr.(*exec.ExitError); ok {
			result.ExitCode = exitErr.ExitCode()
		} else {
			e.Audit.Log(AuditEntry{JobID: job.ID, Tool: "run_shell", Args: auditArgs, Status: "error", Detail: runErr.Error()})
			return JobResult{ID: job.ID, Error: fmt.Sprintf("running command: %v", runErr)}
		}
	}

	status := "executed"
	detail := ""
	if timedOut {
		detail = "timed out"
	}
	e.Audit.Log(AuditEntry{JobID: job.ID, Tool: "run_shell", Args: auditArgs, Status: status, Detail: detail})

	return e.okResult(job, result)
}

func (e *ToolExecutor) readFile(job Job) JobResult {
	var args readFileArgs
	if err := json.Unmarshal(job.Args, &args); err != nil {
		return e.rejectf(job, nil, "invalid read_file args: %v", err)
	}
	auditArgs := map[string]any{"path": args.Path}

	path, err := ResolveInRoot(e.AllowlistRoot, args.Path)
	if err != nil {
		return e.rejectf(job, auditArgs, "%v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		return e.rejectf(job, auditArgs, "stat %q: %v", args.Path, err)
	}
	if info.Size() > maxFileBytes {
		return e.rejectf(job, auditArgs, "file %q is %d bytes, exceeds the %d byte limit", args.Path, info.Size(), maxFileBytes)
	}

	content, err := os.ReadFile(path)
	if err != nil {
		e.Audit.Log(AuditEntry{JobID: job.ID, Tool: "read_file", Args: auditArgs, Status: "error", Detail: err.Error()})
		return JobResult{ID: job.ID, Error: fmt.Sprintf("reading %q: %v", args.Path, err)}
	}

	e.Audit.Log(AuditEntry{JobID: job.ID, Tool: "read_file", Args: auditArgs, Status: "executed"})
	return e.okResult(job, readFileResult{Content: string(content)})
}

func (e *ToolExecutor) writeFile(job Job) JobResult {
	var args writeFileArgs
	if err := json.Unmarshal(job.Args, &args); err != nil {
		return e.rejectf(job, nil, "invalid write_file args: %v", err)
	}
	auditArgs := map[string]any{"path": args.Path, "bytes": len(args.Content)}

	if len(args.Content) > maxFileBytes {
		return e.rejectf(job, auditArgs, "content is %d bytes, exceeds the %d byte limit", len(args.Content), maxFileBytes)
	}

	path, err := ResolveInRoot(e.AllowlistRoot, args.Path)
	if err != nil {
		return e.rejectf(job, auditArgs, "%v", err)
	}

	if err := os.WriteFile(path, []byte(args.Content), 0o644); err != nil {
		e.Audit.Log(AuditEntry{JobID: job.ID, Tool: "write_file", Args: auditArgs, Status: "error", Detail: err.Error()})
		return JobResult{ID: job.ID, Error: fmt.Sprintf("writing %q: %v", args.Path, err)}
	}

	e.Audit.Log(AuditEntry{JobID: job.ID, Tool: "write_file", Args: auditArgs, Status: "executed"})
	return e.okResult(job, writeFileResult{BytesWritten: len(args.Content), Path: args.Path})
}

// rejectf logs a "rejected" audit entry (bad args, a path outside the
// allowlist, etc -- rejected before anything was actually executed) and
// returns the matching JobResult.
func (e *ToolExecutor) rejectf(job Job, auditArgs map[string]any, format string, a ...any) JobResult {
	msg := fmt.Sprintf(format, a...)
	e.Audit.Log(AuditEntry{JobID: job.ID, Tool: job.Tool, Args: auditArgs, Status: "rejected", Detail: msg})
	return JobResult{ID: job.ID, Error: msg}
}

// okResult marshals a tool-specific result struct into a successful
// JobResult. Marshaling one of this file's own plain result structs cannot
// fail in practice; handled anyway rather than silently dropping the
// result.
func (e *ToolExecutor) okResult(job Job, v any) JobResult {
	out, err := json.Marshal(v)
	if err != nil {
		return JobResult{ID: job.ID, Error: fmt.Sprintf("marshaling result: %v", err)}
	}
	return JobResult{ID: job.ID, Output: out}
}

// limitedBuffer is a bytes.Buffer that silently stops accepting writes past
// maxExecOutputBytes rather than growing unbounded.
type limitedBuffer struct {
	buf bytes.Buffer
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	remaining := maxExecOutputBytes - b.buf.Len()
	if remaining <= 0 {
		return len(p), nil
	}
	if len(p) > remaining {
		b.buf.Write(p[:remaining])
	} else {
		b.buf.Write(p)
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string { return b.buf.String() }

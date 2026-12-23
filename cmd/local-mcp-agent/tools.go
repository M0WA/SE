// This file implements the three tools exposed over MCP: run_shell (gated
// by an elicitation round trip to the connected client, implemented via
// the SEP-2322 "multi round-trip request" pattern -- see handleRunShell's
// own comment for why, not the older, now-rejected-on-current-protocol
// ServerSession.Elicit API) and read_file/write_file (gated by
// ResolveInRoot's allowlist check). Every call, whatever its outcome, is
// recorded via toolDeps.audit -- see audit.go.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// maxExecOutputBytes caps how much combined stdout+stderr a single
	// run_shell call captures and returns -- a runaway command (e.g. one
	// that floods stdout) must not be able to exhaust this process's
	// memory or balloon the chat response.
	maxExecOutputBytes = 1 << 20 // 1 MiB

	// maxFileBytes caps a single read_file/write_file call -- generous
	// enough for ordinary config/source files, small enough that a huge
	// file can't be read wholesale into memory or blow up the chat
	// response. Mirrors this repo's own maxSandboxInputFileBytes/
	// maxUploadedFileBytes-style ceilings (cmd/mcp-sandbox/main.go).
	maxFileBytes = 10 << 20 // 10 MiB

	// defaultExecTimeout bounds how long a single approved run_shell
	// command may run before it's killed and reported as timed out --
	// independent of, and starting only after, the elicitation wait.
	defaultExecTimeout = 5 * time.Minute
)

// toolDeps bundles everything the tool handlers need, so newServer (below)
// can wire them once instead of threading individual values through every
// closure signature.
type toolDeps struct {
	allowlistRoot string
	elicitTimeout time.Duration
	audit         *AuditLogger
}

type runShellArgs struct {
	Command string `json:"command" jsonschema:"the exact shell command line to execute, e.g. 'ls -la'. Runs via /bin/sh -c, so shell syntax (pipes, redirects, globs) works."`
	Cwd     string `json:"cwd,omitempty" jsonschema:"working directory to run the command in, as a path relative to the configured allowlist root; empty means the allowlist root itself"`
}

type runShellResult struct {
	ExitCode int    `json:"exit_code"`
	TimedOut bool   `json:"timed_out"`
	Output   string `json:"output"`
}

type readFileArgs struct {
	Path string `json:"path" jsonschema:"path of the file to read, relative to the configured allowlist root"`
}

type writeFileArgs struct {
	Path    string `json:"path" jsonschema:"path of the file to write, relative to the configured allowlist root; parent directories are not created automatically"`
	Content string `json:"content" jsonschema:"the full text content to write, replacing the file's existing content if any"`
}

type writeFileResult struct {
	BytesWritten int    `json:"bytes_written"`
	Path         string `json:"path"`
}

// addTools registers run_shell/read_file/write_file on server.
func addTools(server *mcp.Server, deps toolDeps) {
	mcp.AddTool(server, &mcp.Tool{
		Name: "run_shell",
		Description: "Run a shell command on this machine. Before executing, the person on the other end " +
			"is asked to explicitly approve the exact command and working directory -- this call blocks " +
			"until they answer or a timeout passes, and the command only actually runs if approved. " +
			"Returns the command's exit code and combined stdout/stderr.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, args runShellArgs) (*mcp.CallToolResult, any, error) {
		return handleRunShell(ctx, req, deps, args)
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "read_file",
		Description: "Read a text file from this machine. The path must resolve inside the configured allowlist root directory.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, args readFileArgs) (*mcp.CallToolResult, any, error) {
		return handleReadFile(deps, args)
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "write_file",
		Description: "Write (overwrite) a text file on this machine. The path must resolve inside the configured allowlist root directory.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, args writeFileArgs) (*mcp.CallToolResult, any, error) {
		return handleWriteFile(deps, args)
	})
}

// approvalInputKey is this handler's own label for its one input request --
// the key the client must echo back in InputResponses (see
// mcp.InputRequestMap's doc comment); it has no wire meaning beyond this
// handler matching its own request to its own response.
const approvalInputKey = "approve"

func handleRunShell(ctx context.Context, req *mcp.CallToolRequest, deps toolDeps, args runShellArgs) (*mcp.CallToolResult, any, error) {
	if args.Command == "" {
		return errorResult("command must not be empty"), nil, nil
	}

	cwd, err := ResolveInRoot(deps.allowlistRoot, cwdOrRoot(args.Cwd))
	if err != nil {
		deps.audit.Log(AuditEntry{Tool: "run_shell", Args: shellAuditArgs(args), Status: "rejected", Detail: err.Error()})
		return errorResult(err.Error()), nil, nil
	}
	info, err := os.Stat(cwd)
	if err != nil || !info.IsDir() {
		msg := fmt.Sprintf("cwd %q is not an existing directory", args.Cwd)
		deps.audit.Log(AuditEntry{Tool: "run_shell", Args: shellAuditArgs(args), Status: "rejected", Detail: msg})
		return errorResult(msg), nil, nil
	}

	if len(req.Params.InputResponses) == 0 {
		// First round of the SEP-2322 "multi round-trip request" pattern:
		// ask the connected client to approve this exact command/cwd and
		// return immediately. This handler does NOT block here -- see this
		// package's own doc comment at the top of this file for why a
		// direct, blocking ServerSession.Elicit call (the pre-SEP-2322 API)
		// is not used: it is rejected outright once the session negotiates
		// protocol version 2026-07-28 or later. The SDK re-invokes this
		// handler with InputResponses populated once an answer exists,
		// whether that answer came back over a second, client-driven
		// tools/call (current protocol) or via this same SDK transparently
		// calling the legacy ServerSession.Elicit API for an older client
		// (see mrtr.go's serverMultiRoundTripMiddleware) -- either way this
		// function's own logic below is identical.
		deadline := time.Now().Add(deps.elicitTimeout)
		return &mcp.CallToolResult{
			InputRequests: mcp.InputRequestMap{
				approvalInputKey: &mcp.ElicitParams{
					Message: fmt.Sprintf("local-mcp-agent wants to run a shell command on your machine:\n\n$ %s\n\nworking directory: %s\n\nAllow it to run?", args.Command, cwd),
					RequestedSchema: &jsonschema.Schema{
						Type: "object",
						Properties: map[string]*jsonschema.Schema{
							"approve": {Type: "boolean", Description: "true to allow this exact command to run now, false to deny it"},
						},
						Required: []string{"approve"},
					},
				},
			},
			// RequestState carries our own approval deadline across the
			// round trip (an opaque string from the SDK's point of view) --
			// since nothing about SEP-2322 itself bounds how long a client
			// takes to answer, this handler enforces its own bound itself,
			// on the retry, rather than hanging the question open forever.
			RequestState: deadline.Format(time.RFC3339Nano),
		}, nil, nil
	}

	approved, reason := evaluateRunShellApproval(req.Params.RequestState, req.Params.InputResponses[approvalInputKey])
	if !approved {
		status := "denied"
		if reason == "no response within the approval timeout" {
			status = "timed_out"
		}
		deps.audit.Log(AuditEntry{Tool: "run_shell", Args: shellAuditArgs(args), Status: status, Detail: reason})
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{
			Text: "Command was not approved (" + reason + "); it was not run.",
		}}}, nil, nil
	}

	output, exitCode, timedOut, runErr := runCommand(ctx, args.Command, cwd)
	detail := reason
	if runErr != nil {
		detail = runErr.Error()
	}
	deps.audit.Log(AuditEntry{Tool: "run_shell", Args: shellAuditArgs(args), Status: "executed", Detail: detail})

	out, err := json.Marshal(runShellResult{ExitCode: exitCode, TimedOut: timedOut, Output: output})
	if err != nil {
		return errorResult("encoding result: " + err.Error()), nil, nil
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(out)}}}, nil, nil
}

func handleReadFile(deps toolDeps, args readFileArgs) (*mcp.CallToolResult, any, error) {
	path, err := ResolveInRoot(deps.allowlistRoot, args.Path)
	if err != nil {
		deps.audit.Log(AuditEntry{Tool: "read_file", Args: map[string]any{"path": args.Path}, Status: "rejected", Detail: err.Error()})
		return errorResult(err.Error()), nil, nil
	}

	data, err := os.ReadFile(path)
	if err != nil {
		deps.audit.Log(AuditEntry{Tool: "read_file", Args: map[string]any{"path": args.Path}, Status: "error", Detail: err.Error()})
		return errorResult("reading file: " + err.Error()), nil, nil
	}
	if len(data) > maxFileBytes {
		msg := fmt.Sprintf("file is too large to read (over %d bytes)", maxFileBytes)
		deps.audit.Log(AuditEntry{Tool: "read_file", Args: map[string]any{"path": args.Path}, Status: "rejected", Detail: msg})
		return errorResult(msg), nil, nil
	}

	deps.audit.Log(AuditEntry{Tool: "read_file", Args: map[string]any{"path": args.Path}, Status: "executed"})
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}}, nil, nil
}

func handleWriteFile(deps toolDeps, args writeFileArgs) (*mcp.CallToolResult, any, error) {
	if len(args.Content) > maxFileBytes {
		msg := fmt.Sprintf("content is too large to write (over %d bytes)", maxFileBytes)
		deps.audit.Log(AuditEntry{Tool: "write_file", Args: map[string]any{"path": args.Path}, Status: "rejected", Detail: msg})
		return errorResult(msg), nil, nil
	}

	path, err := ResolveInRoot(deps.allowlistRoot, args.Path)
	if err != nil {
		deps.audit.Log(AuditEntry{Tool: "write_file", Args: map[string]any{"path": args.Path}, Status: "rejected", Detail: err.Error()})
		return errorResult(err.Error()), nil, nil
	}

	if err := os.WriteFile(path, []byte(args.Content), 0o644); err != nil {
		deps.audit.Log(AuditEntry{Tool: "write_file", Args: map[string]any{"path": args.Path}, Status: "error", Detail: err.Error()})
		return errorResult("writing file: " + err.Error()), nil, nil
	}

	deps.audit.Log(AuditEntry{Tool: "write_file", Args: map[string]any{"path": args.Path}, Status: "executed"})
	out, err := json.Marshal(writeFileResult{BytesWritten: len(args.Content), Path: args.Path})
	if err != nil {
		return errorResult("encoding result: " + err.Error()), nil, nil
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(out)}}}, nil, nil
}

// evaluateRunShellApproval interprets the result of the run_shell
// elicitation round trip: the opaque RequestState this handler itself set
// on the first round (its own approval deadline, see handleRunShell) and
// the InputResponse the client supplied for approvalInputKey, if any. It
// reports approved=true only when the client explicitly accepted the form
// with approve=true, before the deadline; anything else (an explicit
// decline, a dismiss/cancel, a malformed/missing response, or an answer
// that arrived after the deadline) is treated as a denial, never as an
// error -- the caller returns a clear "not approved" result rather than
// something that looks like a bug.
func evaluateRunShellApproval(state string, resp mcp.InputResponse) (approved bool, reason string) {
	if deadline, err := time.Parse(time.RFC3339Nano, state); err == nil && time.Now().After(deadline) {
		return false, "no response within the approval timeout"
	}

	res, ok := resp.(*mcp.ElicitResult)
	if !ok || res == nil {
		return false, "no elicitation answer received"
	}
	switch res.Action {
	case "accept":
		if v, ok := res.Content["approve"].(bool); ok && v {
			return true, "approved"
		}
		return false, "declined"
	case "decline":
		return false, "declined"
	default: // "cancel", or any future action value
		return false, "cancelled"
	}
}

// runCommand executes command via /bin/sh -c in dir, capturing combined
// stdout+stderr up to maxExecOutputBytes and bounded by defaultExecTimeout
// (independent of, and starting only once, the elicitation wait is over).
func runCommand(ctx context.Context, command, dir string) (output string, exitCode int, timedOut bool, err error) {
	cctx, cancel := context.WithTimeout(ctx, defaultExecTimeout)
	defer cancel()

	cmd := exec.CommandContext(cctx, "/bin/sh", "-c", command)
	cmd.Dir = dir
	var buf bytes.Buffer
	limited := &limitedWriter{w: &buf, limit: maxExecOutputBytes}
	cmd.Stdout = limited
	cmd.Stderr = limited

	runErr := cmd.Run()
	timedOut = errors.Is(cctx.Err(), context.DeadlineExceeded)
	output = buf.String()
	if limited.truncated {
		output += fmt.Sprintf("\n[...output truncated at %d bytes...]", maxExecOutputBytes)
	}
	if runErr == nil {
		return output, 0, timedOut, nil
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		return output, exitErr.ExitCode(), timedOut, nil
	}
	if timedOut {
		return output, -1, true, nil
	}
	return output, -1, false, runErr
}

// limitedWriter copies up to limit bytes into w, silently discarding
// anything beyond it (and recording that truncation happened) rather than
// erroring -- a command that writes a lot of output should still be
// reported, just capped, not treated as a tool failure.
type limitedWriter struct {
	w         io.Writer
	limit     int
	written   int
	truncated bool
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	original := len(p)
	if l.written >= l.limit {
		l.truncated = true
		return original, nil
	}
	remaining := l.limit - l.written
	if len(p) > remaining {
		l.truncated = true
		p = p[:remaining]
	}
	n, err := l.w.Write(p)
	l.written += n
	if err != nil {
		return n, err
	}
	// Report the full original length, not just what was actually
	// buffered, so callers (cmd.Run's internal io.Copy) never see a
	// spurious io.ErrShortWrite once the cap is hit.
	return original, nil
}

func errorResult(msg string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: msg}}}
}

func cwdOrRoot(cwd string) string {
	if cwd == "" {
		return "."
	}
	return cwd
}

func shellAuditArgs(args runShellArgs) map[string]any {
	return map[string]any{"command": args.Command, "cwd": args.Cwd}
}

package restapi

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"searchengine/internal/domain"
)

// relayNextJobTimeout bounds one GET /mcp-relay/{id}/next-job long-poll
// call -- the host-agent's own retry loop (see cmd/local-mcp-agent, a
// separate change): a plain "retry on 204" pattern, matching this repo's
// existing polling idiom (GET /chat/jobs/{id}) rather than adding a
// websocket dependency (none exists in go.mod today). 45s: comfortably
// under nginx's 300s proxy_read_timeout on this path (see
// packaging/nginx/searchengine.conf -- /mcp-relay/* falls under its
// catch-all `location /`, which already sets that), long enough that a
// quiet connection isn't churning a new HTTPS request every second or two,
// short enough that a host-agent shutting down (or this process
// restarting) is noticed and retried promptly rather than leaving a
// client-side connection hanging for a very long time. A var, not a
// const, so a test can shrink it instead of actually waiting 45 real
// seconds.
var relayNextJobTimeout = 45 * time.Second

// relayToolCallTimeout bounds how long the chat-service-facing MCP
// handler (handleMCPRelay, via runRelayTool) waits for a host-agent's
// result after queuing one. Must stay comfortably under mcpclient's own
// callTimeout (5 minutes, internal/adapters/mcpclient/client.go) --
// otherwise mcpclient's own deadline would cut the HTTP response off
// first, surfacing as a confusing raw transport error instead of this
// package's own clear "timed out waiting for the host agent to respond"
// tool-result text. 4 minutes leaves a full minute of margin. A var, not
// a const, so a test can shrink it instead of actually waiting 4 real
// minutes.
var relayToolCallTimeout = 4 * time.Minute

// relayEnqueueGraceTimeout bounds how long EnqueueJob waits for a
// host-agent to be blocked in NextJob before giving up with
// errRelayNoAgentConnected -- see that var's own doc comment for why this
// can't be zero. A var, not a const, so a test can shrink it instead of
// actually waiting real seconds.
var relayEnqueueGraceTimeout = 2 * time.Second

// relayAuthedServer resolves serverID (via findRelayServer, checking both
// ports.UserMCPServerStore and ports.MCPServerStore -- a relay row can live
// in either catalog, see domain.MCPServer.Kind) and checks the request's
// "Authorization: Bearer <APIKey>" header against its own stored APIKey
// (subtle-constant-time, via requestHasSecretHeader -- never ==) -- shared
// by all three mcp-relay endpoints below. Reports (row, true) on success;
// on failure it has already written the response and the caller must
// return at once: 503 if neither store is configured at all, 404 for an
// unknown id or a row that isn't actually Kind="relay" (a "direct" row's
// BaseURL is whatever the owner typed, never this instance itself, so this
// path is meaningless for it), 401 for a missing/wrong bearer token. 404
// and 401 are deliberately not distinguished further than that split -- an
// attacker probing a relay id learns only "wrong" either way, never
// whether the id itself exists.
func (h *Handler) relayAuthedServer(w http.ResponseWriter, r *http.Request, serverID string) (domain.MCPServer, bool) {
	if h.userMCPServers == nil && h.mcpServers == nil {
		http.Error(w, "mcp relay not configured", http.StatusServiceUnavailable)
		return domain.MCPServer{}, false
	}
	srv, found := h.findRelayServer(r.Context(), serverID)
	if !found || srv.EffectiveKind() != domain.MCPServerKindRelay {
		http.Error(w, "mcp relay server not found", http.StatusNotFound)
		return domain.MCPServer{}, false
	}
	// srv.APIKey is the sealed (settingscrypto-encrypted) value as stored --
	// decrypt before comparing it against the bearer token the host-agent
	// actually sends in plaintext, same as every other stored API key this
	// package checks against a live caller (e.g. resolveCandidateAPIKey). A
	// real bug this fixes: with encryption configured, this comparison
	// always failed (comparing ciphertext to plaintext), so even a
	// correctly-configured host-agent got 401 on every single request.
	plainKey := h.decryptAPIKey(srv.APIKey)
	if plainKey == "" || !requestHasSecretHeader(r, "Authorization", "Bearer "+plainKey) {
		http.Error(w, authRequiredMsg, http.StatusUnauthorized)
		return domain.MCPServer{}, false
	}
	return srv, true
}

// findRelayServer looks up id in the self-service catalog first, then the
// admin-configured one -- a relay row's ID is a random opaque token (see
// account_mcp_servers.go/admin.go's own POST handlers), so a collision
// between the two is not a practical concern. Returns found=false if
// neither store has it, including when a store is nil (not configured).
func (h *Handler) findRelayServer(ctx context.Context, id string) (srv domain.MCPServer, found bool) {
	if h.userMCPServers != nil {
		if s, err := h.userMCPServers.GetUserMCPServerByID(ctx, id); err == nil {
			return s, true
		}
	}
	if h.mcpServers != nil {
		if s, err := h.mcpServers.GetMCPServerByID(ctx, id); err == nil {
			return s, true
		}
	}
	return domain.MCPServer{}, false
}

// relayNextJobResponse is GET /mcp-relay/{id}/next-job's 200 body.
type relayNextJobResponse struct {
	JobID         string `json:"job_id"`
	ToolName      string `json:"tool_name"`
	ArgumentsJSON string `json:"arguments_json"`
}

// handleMCPRelayNextJob is the host-agent's long-poll loop: blocks up to
// relayNextJobTimeout for a queued tool call, answering 204 (empty body)
// on timeout so the host just retries at once -- this is the long-poll
// loop itself, not an error condition.
func (h *Handler) handleMCPRelayNextJob(w http.ResponseWriter, r *http.Request) {
	if !requireGetOrHead(w, r) {
		return
	}
	serverID := r.PathValue("id")
	if _, ok := h.relayAuthedServer(w, r, serverID); !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), relayNextJobTimeout)
	defer cancel()
	job, ok := h.relayBroker.NextJob(ctx, serverID)
	if !ok {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeNoStoreJSON(w, http.StatusOK, relayNextJobResponse{JobID: job.id, ToolName: job.toolName, ArgumentsJSON: job.argumentsJSON})
}

// relayResultRequest is POST /mcp-relay/{id}/jobs/{jobID}/result's body.
type relayResultRequest struct {
	Output  string `json:"output"`
	IsError bool   `json:"is_error"`
}

// handleMCPRelayResult is the host-agent's "here's what happened" call.
// Always 200 once authenticated, whether or not the (id, jobID) pair is
// still live on the broker side (see relayBroker.SubmitResult's own doc
// comment for why a stale id is harmless, not an error worth the
// host-agent retrying over).
func (h *Handler) handleMCPRelayResult(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	serverID := r.PathValue("id")
	if _, ok := h.relayAuthedServer(w, r, serverID); !ok {
		return
	}
	req, ok := decodeJSON[relayResultRequest](w, r)
	if !ok {
		return
	}
	h.relayBroker.SubmitResult(serverID, r.PathValue("jobID"), req.Output, req.IsError)
	writeNoStoreJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleMCPRelay is the chat-service/mcpclient-facing side: from
// mcpclient's point of view this is just an ordinary http-transport MCP
// server (see mcpclient.connect -- it sends "Authorization: Bearer
// <APIKey>" for any "http" MCPServer with a configured APIKey, exactly
// what relayAuthedServer checks here), so mcpclient itself needs zero
// changes. Auth is checked on every single request (not just once per MCP
// session), same discipline as the host-agent-facing endpoints above,
// before delegating to the shared, Stateless *mcp.StreamableHTTPHandler
// (h.mcpRelay, built once in New -- see its own doc comment).
func (h *Handler) handleMCPRelay(w http.ResponseWriter, r *http.Request) {
	serverID := r.PathValue("id")
	if _, ok := h.relayAuthedServer(w, r, serverID); !ok {
		return
	}
	h.mcpRelay.ServeHTTP(w, r)
}

// runShellArgs/readFileArgs/writeFileArgs are the three relay tools' own
// schemas -- declared HERE, not by the host-agent (a dumb executor with no
// schema of its own, see cmd/local-mcp-agent), per the design: the model
// only ever sees what this handler advertises.
type runShellArgs struct {
	Command string `json:"command" jsonschema:"the shell command to run on the connected host agent's machine"`
	Cwd     string `json:"cwd,omitempty" jsonschema:"working directory to run the command in; defaults to the host agent's own working directory"`
}

type readFileArgs struct {
	Path string `json:"path" jsonschema:"path of the file to read, on the connected host agent's machine"`
}

type writeFileArgs struct {
	Path    string `json:"path" jsonschema:"path of the file to write, on the connected host agent's machine"`
	Content string `json:"content" jsonschema:"the file's new, complete content"`
}

// buildRelayMCPServer builds a fresh *mcp.Server advertising exactly the
// three hardcoded relay tools, their handlers closing over serverID so a
// call routes to the right broker queue -- called once per MCP session by
// h.mcpRelay's getServer (see New), cheap enough to build per call since
// there is no per-serverID state to retain (Stateless mode).
//
// Each tool's description names the connected host -- srv.Name, the label
// an admin/user gives a relay row when registering it (by convention
// "relay <user>@<hostname>", see docs/manual/local-mcp-agent.md) -- so a chat
// turn with more than one relay row active can tell them apart (e.g. "on
// alice-laptop") instead of every row reading identically. A lookup
// failure (row deleted between relayAuthedServer's check and here, or
// findRelayServer's stores both nil) falls back to "the connected host
// agent's own machine" -- the tool still works, just without a name.
func (h *Handler) buildRelayMCPServer(ctx context.Context, serverID string) *mcp.Server {
	host := "the connected host agent's own machine"
	if srv, found := h.findRelayServer(ctx, serverID); found && srv.Name != "" {
		host = "the connected host agent's own machine (" + srv.Name + ")"
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "searchengine-mcp-relay", Version: "1"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "run_shell", Description: "Run a shell command on " + host + " and return its output."},
		func(ctx context.Context, _ *mcp.CallToolRequest, args runShellArgs) (*mcp.CallToolResult, any, error) {
			res, err := h.runRelayTool(ctx, serverID, "run_shell", args)
			return res, nil, err
		})
	mcp.AddTool(server, &mcp.Tool{Name: "read_file", Description: "Read a file's content from " + host + "."},
		func(ctx context.Context, _ *mcp.CallToolRequest, args readFileArgs) (*mcp.CallToolResult, any, error) {
			res, err := h.runRelayTool(ctx, serverID, "read_file", args)
			return res, nil, err
		})
	mcp.AddTool(server, &mcp.Tool{Name: "write_file", Description: "Write (creating or overwriting) a file on " + host + "."},
		func(ctx context.Context, _ *mcp.CallToolRequest, args writeFileArgs) (*mcp.CallToolResult, any, error) {
			res, err := h.runRelayTool(ctx, serverID, "write_file", args)
			return res, nil, err
		})
	return server
}

// runRelayTool is every relay tool handler's shared body: re-encode the
// (already schema-validated) typed args back to JSON -- the canonical
// argumentsJSON the dumb host-agent executor expects, field names and all
// -- queue it on the broker, and wait for a result up to
// relayToolCallTimeout. A nil error here always means a real
// *mcp.CallToolResult was produced (possibly IsError: true, e.g. "no agent
// connected" or a timeout) -- never a wire-level MCP error, so the model
// always sees a normal tool result it can react to.
func (h *Handler) runRelayTool(ctx context.Context, serverID, toolName string, args any) (*mcp.CallToolResult, error) {
	argsJSON, err := json.Marshal(args)
	if err != nil {
		return relayErrorResult("encoding arguments: " + err.Error()), nil
	}
	job, err := h.relayBroker.EnqueueJob(serverID, toolName, string(argsJSON))
	if err != nil {
		// Fail fast (see relayBroker.EnqueueJob) -- never wait
		// relayToolCallTimeout out when nothing is listening at all.
		return relayErrorResult(err.Error()), nil
	}
	waitCtx, cancel := context.WithTimeout(ctx, relayToolCallTimeout)
	defer cancel()
	output, isError, timedOut := h.relayBroker.WaitResult(waitCtx, job)
	if timedOut {
		return relayErrorResult("timed out waiting for the host agent to respond"), nil
	}
	return &mcp.CallToolResult{IsError: isError, Content: []mcp.Content{&mcp.TextContent{Text: output}}}, nil
}

func relayErrorResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

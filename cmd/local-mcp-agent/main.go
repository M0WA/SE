// Command local-mcp-agent is a standalone binary a user runs on their OWN
// machine (never on se.mo-sys.de) so searchengine's chat backend can, with
// a separately-enforced, backend-side approval gate (not implemented in
// this binary -- see the package doc comment below), run shell commands
// and read/write files there.
//
// Unlike the earlier design this replaces (a standalone MCP-over-HTTPS
// server with a self-signed cert/Tailscale Funnel tunnel -- see git log
// for cmd/local-mcp-agent on this repo's history, now superseded), this
// binary never listens on any port and never terminates TLS itself: it is
// a dumb, purely OUTBOUND HTTPS CLIENT. It repeatedly long-polls a relay
// endpoint on se.mo-sys.de (already TLS-terminated, publicly reachable)
// for the next job, executes it locally, and posts the result back --
// exactly like any ordinary REST API client. This is the entire point of
// the redesign: zero inbound network exposure on the operator's machine,
// no public DNS name, no port-forwarding, nothing to terminate.
//
// No elicitation/confirmation logic lives in this binary. The backend's
// own generalized approval gate (a separate, backend-side concern) decides
// whether a job is allowed to run at all before it is ever handed to this
// agent -- this binary executes whatever job it receives and reports the
// result honestly, including a clear error result if execution fails.
//
// Deliberately self-contained: it does not import internal/bootstrap (that
// package's own doc comment scopes it to this repo's SQL-backed binaries,
// and pulls in three database/sql drivers this binary has no use for) or
// any other internal/ package -- every env var it reads is handled locally
// in config.go.
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	cfg, err := LoadConfig(os.Getenv)
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	audit, err := NewAuditLogger(cfg.AuditLogFile)
	if err != nil {
		log.Fatalf("audit log: %v", err)
	}
	defer audit.Close()

	client := NewRelayClient(RelayConfig{
		BaseURL:    cfg.RelayBaseURL,
		ServerID:   cfg.ServerID,
		Token:      cfg.Token,
		HTTPClient: &http.Client{Timeout: cfg.PollTimeout},
	})

	exec := &ToolExecutor{AllowlistRoot: cfg.AllowlistRoot, Audit: audit}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	log.Printf("local-mcp-agent starting: relay=%s server_id=%s allowlist_root=%s", cfg.RelayBaseURL, cfg.ServerID, cfg.AllowlistRoot)
	RunLoop(ctx, client, exec, NewBackoff(), log.Printf)
	log.Printf("local-mcp-agent stopped")
}

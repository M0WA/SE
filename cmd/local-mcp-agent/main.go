// Command local-mcp-agent is a standalone MCP server a user runs on their
// OWN machine (never on se.mo-sys.de) so searchengine's chat backend can,
// with that user's explicit per-command approval, run shell commands and
// read/write files there -- registered the same way as any other
// self-service MCP server (POST /account/api/mcp-servers, Transport:
// "http"), just pointed at this host's own address/port instead of a
// first-party cmd/mcp-* binary.
//
// Unlike every other MCP server in this repo (cmd/mcp-sandbox, cmd/mcp-web,
// ...), which are spawned as stdio subprocesses by internal/adapters/
// mcpclient under searchengine's own control, this one runs as an
// always-on systemd service on a machine searchengine never otherwise
// touches, reached over the network via Streamable HTTP -- see
// packaging/local-mcp-agent/README.md for the full picture (installation,
// registering it in the chat page, the trust model).
//
// How the chat backend actually reaches this binary's HTTPS endpoint is a
// config choice (LOCAL_MCP_AGENT_TUNNEL_MODE, see tunnel.go): "direct"
// binds cfg.ListenAddr and leaves reachability to the operator (port
// forwarding, a hostname they already control); "tailscale-funnel" joins
// the operator's own Tailscale tailnet in-process (tsnet, no separate
// daemon) and serves through Tailscale Funnel instead, so no network
// configuration is needed on the operator's own machine/router at all.
//
// Deliberately self-contained: it does not import internal/bootstrap (that
// package's own doc comment scopes it to this repo's SQL-backed binaries,
// and pulls in three database/sql drivers this binary has no use for) or
// any other internal/ package -- every env var it reads is handled locally
// in config.go.
package main

import (
	"log"
	"net/http"
	"os"
	"strings"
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

	token, generated, err := ResolveToken(cfg.Token, cfg.TokenFile)
	if err != nil {
		log.Fatalf("bearer token: %v", err)
	}
	if generated {
		// Printed to stdout, not via the log package, so it's never
		// prefixed/timestamped into looking like an ordinary log line --
		// and only now, the one time it's actually generated: a restart
		// that reuses the persisted token takes the silent branch above.
		os.Stdout.WriteString("generated a new bearer token -- paste this into the chat page's " +
			"\"Add MCP server\" API key field (this is shown only this once; it is reused, not " +
			"regenerated, on every later start):\n\n" + token + "\n\n")
	}

	server := BuildMCPServer(cfg, audit)
	mux := NewMux(token, newStreamableHandler(server))
	httpSrv := &http.Server{Handler: mux}

	switch cfg.TunnelMode {
	case TunnelModeTailscaleFunnel:
		tsSrv := NewTailscaleServer(cfg)
		defer tsSrv.Close()
		ln, err := TailscaleFunnelListener(tsSrv, cfg.TailscaleFunnelPort)
		if err != nil {
			log.Fatalf("tailscale funnel: %v", err)
		}
		log.Printf("local-mcp-agent listening via Tailscale Funnel on https://%s (allowlist root: %s)",
			strings.Join(tsSrv.CertDomains(), ","), cfg.AllowlistRoot)
		log.Fatal(httpSrv.Serve(ln))
	default:
		tlsConfig, err := ResolveTLSConfig(cfg)
		if err != nil {
			log.Fatalf("TLS: %v", err)
		}
		httpSrv.Addr = cfg.ListenAddr
		httpSrv.TLSConfig = tlsConfig
		log.Printf("local-mcp-agent listening on https://%s (allowlist root: %s)", cfg.ListenAddr, cfg.AllowlistRoot)
		log.Fatal(httpSrv.ListenAndServeTLS("", ""))
	}
}

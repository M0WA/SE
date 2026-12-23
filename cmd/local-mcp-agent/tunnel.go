package main

import (
	"fmt"
	"net"

	"tailscale.com/tsnet"
)

// TunnelMode selects how this binary's MCP endpoint becomes reachable from
// se.mo-sys.de's chat backend -- see packaging/local-mcp-agent/README.md's
// "Tunnel modes" section for the operator-facing picture.
type TunnelMode string

const (
	// TunnelModeDirect is the original, still-supported behavior: this
	// binary's own HTTPS server binds cfg.ListenAddr directly (self-signed
	// or operator-supplied cert, see ResolveTLSConfig), and the operator
	// makes that address reachable themselves -- their own router/firewall
	// port-forwarding, or a hostname they already control.
	TunnelModeDirect TunnelMode = "direct"

	// TunnelModeTailscaleFunnel joins the operator's own Tailscale tailnet
	// in-process (via tsnet, no separate tailscaled daemon) and exposes
	// this binary's MCP endpoint through Tailscale Funnel: a stable,
	// publicly reachable HTTPS address with a real CA-trusted certificate
	// that Tailscale provisions and renews automatically -- no
	// port-forwarding, no DNS record, and no cert for the operator to
	// manage.
	TunnelModeTailscaleFunnel TunnelMode = "tailscale-funnel"
)

// NewTailscaleServer builds the embedded tsnet node for cfg. Constructing
// the struct has no side effects and contacts no network -- tsnet.Server's
// own doc comment says its exported fields "may be changed until the first
// method call" -- so this alone is meaningful to unit test without a live
// Tailscale account; the actual tailnet join and Funnel request only
// happen inside TailscaleFunnelListener's call to ListenFunnel.
func NewTailscaleServer(cfg Config) *tsnet.Server {
	return &tsnet.Server{
		Hostname: cfg.TailscaleHostname,
		AuthKey:  cfg.TailscaleAuthKey,
		Dir:      cfg.TailscaleStateDir,
	}
}

// TailscaleFunnelListener joins the tailnet (starting srv if it hasn't been
// already) and requests a Tailscale Funnel listener on port. The returned
// net.Listener is already TLS-terminated with a Tailscale-provisioned,
// publicly CA-trusted certificate for srv's assigned tailnet hostname (see
// tsnet's own "Tailscale Funnel" doc section) -- reachable from the public
// internet with no port-forwarding or DNS record needed on the operator's
// side. This requires live Tailscale control-plane connectivity and a
// tailnet with Funnel enabled (a one-time admin-console or `tailscale
// funnel` step on the operator's own account), so it is exercised by the
// packaging docs' install walkthrough rather than by this package's own
// test suite, which has no such account to exercise it against.
func TailscaleFunnelListener(srv *tsnet.Server, port int) (net.Listener, error) {
	return srv.ListenFunnel("tcp", fmt.Sprintf(":%d", port))
}

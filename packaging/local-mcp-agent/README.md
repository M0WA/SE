# local-mcp-agent

A standalone MCP server you run on **your own machine** -- never on
`se.mo-sys.de` or any host this repository's own deployment controls --
so searchengine's chat backend can, with your explicit per-command
approval, run shell commands and read/write files there. It registers
with the chat page exactly like any other self-service MCP server
(`POST /account/api/mcp-servers`, `Transport: "http"`), just pointed at
this host's own address instead of a first-party `cmd/mcp-*` binary this
repo spawns itself.

**Installs only on your own machine, by you, for your own account.**
Packaged as its own `.deb`
(`searchengine-local-mcp-agent_<version>_amd64.deb`), separate from the
main `searchengine_<version>_amd64.deb` (search/admin/crawl/the
first-party `mcp-*` servers) and from `searchengine-gpu-control` --
neither of those binaries belongs on an arbitrary user's computer, and
this one has no business on `se.mo-sys.de` or `gpu.mo-sys.de`.

## Why a real Go binary, not a shell script

Same reasoning as `packaging/gpu-control/README.md`'s own section on
this: this repo's CI (`go build/vet/test -race`, near-100% coverage bar)
and `.deb` packaging pipeline come for free by being a normal Go binary
in this repo -- for something that executes arbitrary shell commands on
someone's own computer, "untestable and unreviewable" is not an
acceptable tradeoff for being smaller.

## What it exposes

Three MCP tools, over Streamable HTTP (TLS-terminated by this binary
itself -- see "TLS" below):

| Tool | What it does |
|---|---|
| `run_shell(command, cwd)` | Runs a shell command (`/bin/sh -c`) in the given working directory (relative to the allowlist root; defaults to the root itself). **Before executing**, sends an MCP elicitation request to the connected client (searchengine's chat backend) describing the exact command and working directory, and only runs it if explicitly approved -- see "Approval flow" below. Returns exit code and combined stdout/stderr (capped at 1 MiB). |
| `read_file(path)` | Reads a text file. `path` must resolve inside the configured allowlist root. |
| `write_file(path, content)` | Writes (overwrites) a text file, same allowlist-root restriction. |

There is no `run_python`/`run_go` here, unlike `cmd/mcp-sandbox` -- an
arbitrary user machine is not a disposable Docker sandbox, so
`run_shell("python3 -c ...")` covers the same need without a second,
redundant tool.

## Approval flow

`run_shell` never executes silently. Every call sends the connected
client an elicitation request -- "local-mcp-agent wants to run this
exact command in this directory, allow it?" -- and blocks (from the
calling chat turn's point of view) until it gets an answer:

- **Approved** (the form's `approve` field is `true`): the command runs,
  and its result is returned.
- **Declined**, **cancelled**, or **no answer within
  `LOCAL_MCP_AGENT_ELICIT_TIMEOUT_SECONDS`** (default 150s): the command
  is **not** run; the tool returns a clear "not approved" result, never
  something that looks like a tool-call error.

This is implemented via the MCP SDK's SEP-2322 "multi round-trip
request" pattern (`CallToolResult.InputRequests`/`RequestState`), not the
older, directly-blocking `ServerSession.Elicit` API -- the latter is
rejected outright once a session negotiates protocol version
`2026-07-28` or later (see `cmd/local-mcp-agent/tools.go`'s own comments
for exactly where/why). This agent's own approval timeout is enforced by
encoding a deadline into `RequestState` and checking it on the retry,
since the protocol itself does not bound how long a client takes to
answer.

There is **no terminal-based confirmation anywhere** -- this always runs
as an unattended systemd service (see "Install" below), so approval only
ever happens via this round trip to whatever MCP client is connected.

## Security model

- **No root.** This service runs as its own dedicated, unprivileged
  system user (`searchengine-local-mcp-agent`, created by `postinst`),
  never root -- unlike `gpu-control`, which genuinely needs root to drive
  `systemctl`. A command run via `run_shell` runs as this user, so
  ordinary Unix file permissions are a second layer of defense beyond the
  allowlist-root check and the approval round trip.
- **One directory, strictly enforced.** `read_file`/`write_file`
  (and `run_shell`'s own `cwd`) are confined to
  `LOCAL_MCP_AGENT_ALLOWLIST_ROOT`. Every path is resolved through
  symlinks (and any `..`) before being checked against that root -- a
  symlink inside the root pointing outside it is rejected, not just a
  naive string-prefix check (see this repo's own nginx-routing gotcha in
  the root `CLAUDE.md` for the general shape of that class of bug,
  applied here to a filesystem path instead of a URL path).
- **A single bearer token**, generated on first run (or operator-supplied)
  and constant-time compared on every request.
- **Every tool call is audited**, independent of the systemd journal --
  see `LOCAL_MCP_AGENT_AUDIT_LOG_FILE`.
- **No blanket systemd filesystem sandboxing.** The shipped unit does
  *not* set `ProtectSystem=`/`ProtectHome=`, deliberately: this service's
  entire job is reading/writing/executing inside an operator-chosen
  directory that could be anywhere on the filesystem, so sandboxing
  "everything but a few fixed paths" would fight the feature itself. The
  dedicated non-root user plus this binary's own allowlist/elicitation
  checks are the actual boundary, not systemd.

## Tunnel modes

`LOCAL_MCP_AGENT_TUNNEL_MODE` picks how se.mo-sys.de's chat backend
actually reaches this binary's MCP endpoint -- it controls only how the
underlying `net.Listener`/TLS is obtained; the MCP-serving logic itself
(the mux, the bearer-token check, the tool handlers) is identical either
way.

| Mode | Reachability | TLS |
|---|---|---|
| `direct` (default) | You make `LOCAL_MCP_AGENT_LISTEN_ADDR` reachable yourself -- port-forwarding on your own router, or a hostname you already control. | Self-signed (generated, see below) or an operator-supplied cert via `LOCAL_MCP_AGENT_TLS_CERT_FILE`/`LOCAL_MCP_AGENT_TLS_KEY_FILE`. |
| `tailscale-funnel` (**recommended**) | This agent joins your own Tailscale tailnet in-process (via the [`tsnet`](https://pkg.go.dev/tailscale.com/tsnet) library -- no separate `tailscaled` daemon to install or manage) and exposes itself through [Tailscale Funnel](https://tailscale.com/kb/1223/funnel): a stable, publicly reachable `https://<hostname>.<your-tailnet>.ts.net` address, with NAT traversal and reachability handled entirely by Tailscale -- nothing to port-forward, no DNS record to create. | Tailscale provisions and renews a real, publicly CA-trusted certificate for that hostname automatically -- see "TLS" below. |

`tailscale-funnel` is the recommended default specifically because it's
the only mode here with a certificate `internal/adapters/mcpclient`'s
ordinary TLS verification actually trusts out of the box (see "TLS"
below) -- `direct` mode still has no fingerprint-pinning option on the
chat page's "Your MCP servers" settings, so it remains workable only with
a real operator-supplied certificate for a hostname you already control.

Using `tailscale-funnel` requires a Tailscale account (a free/personal
one is enough -- Funnel itself has no paid-plan requirement) and an auth
key you generate yourself at
`https://login.tailscale.com/admin/settings/keys` -- an external
credential for an account you own, which this repository never issues,
stores, or sees beyond this agent passing it through to the `tsnet`
library for this one running process. Funnel itself needs enabling once
per tailnet (not per node, and not a recurring manual step): either run
`tailscale funnel` once from any device already on your tailnet, which
walks you through approving it in a browser, or tick it on from the
Funnel section of `https://login.tailscale.com/admin/acls`. See
`local-mcp-agent.env`'s own comments for every
`LOCAL_MCP_AGENT_TAILSCALE_*` var.

## TLS

This binary terminates TLS itself in both tunnel modes -- there is no
reverse proxy in front of it, since it runs on an arbitrary user machine,
not behind this repo's own nginx.

In `tailscale-funnel` mode, TLS is Tailscale's own: Funnel provisions and
automatically renews a real, publicly CA-trusted certificate for this
node's `<hostname>.<tailnet>.ts.net` address (the same mechanism
Tailscale uses for any Funnel-exposed service), so se.mo-sys.de's chat
backend verifies it with ordinary certificate validation, no pinning or
special trust needed on the chat-backend side at all. `LOCAL_MCP_AGENT_TLS_CERT_FILE`/`LOCAL_MCP_AGENT_TLS_KEY_FILE`/`LOCAL_MCP_AGENT_TLS_STATE_DIR`
are not used in this mode.

In `direct` mode (unchanged from before this feature existed): on first
run, if no cert/key is configured, it generates a self-signed certificate
and persists it under `LOCAL_MCP_AGENT_TLS_STATE_DIR` (default
`/var/lib/searchengine-local-mcp-agent/{cert,key}.pem`) so its
fingerprint stays stable across restarts. This self-signed cert is
**not** trusted by se.mo-sys.de's chat backend -- its HTTP client does
ordinary certificate verification, same as any browser would, and there
is still no fingerprint-pinning or "trust this cert" option on the "Your
MCP servers" page. For anything beyond a same-machine smoke test in
`direct` mode, supply a certificate the chat backend already trusts
instead (a real hostname's own ACME/Let's Encrypt cert) via
`LOCAL_MCP_AGENT_TLS_CERT_FILE`/`LOCAL_MCP_AGENT_TLS_KEY_FILE` -- or use
`tailscale-funnel` mode instead, which solves this gap entirely rather
than working around it.

## Install

1. Build/obtain `searchengine-local-mcp-agent_<version>_amd64.deb` (see
   the root `Makefile`'s `deb-local-mcp-agent` target, or a GitHub
   Release asset).
2. `dpkg -i searchengine-local-mcp-agent_<version>_amd64.deb` on **your
   own machine**.
3. Edit `/etc/searchengine/local-mcp-agent.env` (mode `0600`, root-owned)
   -- at minimum, set `LOCAL_MCP_AGENT_ALLOWLIST_ROOT` to the one
   directory you want this agent able to touch, and make sure the
   `searchengine-local-mcp-agent` system user can read/write it. The
   service will crash-loop under systemd until this is set; that's
   expected, same as `gpu-control`'s own zero-config-unsafe-default
   convention.
4. `systemctl restart searchengine-local-mcp-agent` once the allowlist
   root is set.
5. `journalctl -u searchengine-local-mcp-agent` to read the bearer token
   it printed on this first successful start (printed exactly once --
   never logged again on a later restart, since by then it's just
   reusing the persisted one).
6. On the chat page, open your account's MCP servers settings and add a
   new server: Transport `http`, API key = the token from step 5, and a
   Base URL that depends on `LOCAL_MCP_AGENT_TUNNEL_MODE` -- in `direct`
   mode (the default), `https://<this-host>:<port>` (default port
   `8443`), an address you've made reachable yourself; in
   `tailscale-funnel` mode, the `https://<hostname>.<tailnet>.ts.net`
   address this agent logs on first successful start (see "Tunnel modes"
   above).

postinst creates the system user, enables, and attempts to start the
service automatically, same as every other unit this repo ships -- step
3-4 above is only needed because, like `gpu-control`, this service has no
safe zero-config default (there is no sane default allowlist root to
assume).

## Env vars

See `local-mcp-agent.env`'s own inline comments for the full list
(`LOCAL_MCP_AGENT_ALLOWLIST_ROOT`, `LOCAL_MCP_AGENT_LISTEN_ADDR`,
`LOCAL_MCP_AGENT_TOKEN`, `LOCAL_MCP_AGENT_TOKEN_FILE`,
`LOCAL_MCP_AGENT_TLS_CERT_FILE`, `LOCAL_MCP_AGENT_TLS_KEY_FILE`,
`LOCAL_MCP_AGENT_TLS_STATE_DIR`, `LOCAL_MCP_AGENT_AUDIT_LOG_FILE`,
`LOCAL_MCP_AGENT_ELICIT_TIMEOUT_SECONDS`,
`LOCAL_MCP_AGENT_TUNNEL_MODE`, `LOCAL_MCP_AGENT_TAILSCALE_AUTHKEY`,
`LOCAL_MCP_AGENT_TAILSCALE_HOSTNAME`,
`LOCAL_MCP_AGENT_TAILSCALE_STATE_DIR`,
`LOCAL_MCP_AGENT_TAILSCALE_FUNNEL_PORT`).

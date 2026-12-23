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

## TLS

This binary terminates TLS itself -- there is no reverse proxy in front
of it, since it runs on an arbitrary user machine, not behind this repo's
own nginx. On first run, if no cert/key is configured, it generates a
self-signed certificate and persists it under
`LOCAL_MCP_AGENT_TLS_STATE_DIR` (default
`/var/lib/searchengine-local-mcp-agent/{cert,key}.pem`) so its
fingerprint stays stable across restarts -- pin that fingerprint on the
chat-backend side rather than relying on hostname validation, since this
agent can't know ahead of time which hostname/IP it will actually be
reached at. Anyone with a real certificate (a reachable hostname's own
ACME/Let's Encrypt cert, say) can supply it instead via
`LOCAL_MCP_AGENT_TLS_CERT_FILE`/`LOCAL_MCP_AGENT_TLS_KEY_FILE`.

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
   new server: Transport `http`, URL `https://<this-host>:<port>`
   (default port `8443`), API key = the token from step 5.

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
`LOCAL_MCP_AGENT_ELICIT_TIMEOUT_SECONDS`).

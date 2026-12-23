# local-mcp-agent

A standalone binary an operator runs on their **own** machine (never on
`se.mo-sys.de`) so searchengine's chat backend can run shell commands and
read/write files there, subject to a backend-side approval gate that is
entirely out of this binary's own hands -- see "Trust model" below.

**Installs only on an operator's own machine, never on `se.mo-sys.de`.**
It is packaged as its own `.deb`
(`searchengine-local-mcp-agent_<version>_amd64.deb`), separate from the
main `searchengine_<version>_amd64.deb` -- this agent runs under its own
dedicated unprivileged system user with its own secret
(`LOCAL_MCP_AGENT_TOKEN`), and the main search/admin/crawl host has no
business running it.

## Design: a dumb, purely outbound HTTPS client

This agent never listens on any port, never terminates TLS itself, and
needs no public DNS name or port-forwarding. It only makes ordinary
outbound HTTPS requests against a relay base URL (`https://se.mo-sys.de`
by default -- already TLS-terminated, publicly reachable), the same way
any REST API client would:

1. Long-poll the relay for the next job addressed to this agent's
   configured server id.
2. On an empty poll (no job currently queued), retry immediately -- that's
   an ordinary, expected long-poll outcome, not a failure.
3. On a real job, execute it locally (see "Tools" below) and post the
   result back to the relay.
4. On any network/relay error, back off exponentially (capped at 30s)
   before retrying, rather than hot-looping against a down/unreachable
   backend.

This is the entire point of the design: **zero inbound network exposure**
on the operator's machine. There is nothing to firewall, no certificate to
manage, and no tunnel (Tailscale or otherwise) to set up -- a much simpler
and more easily audited trust boundary than an earlier design this
replaces, which ran this binary as its own MCP-over-HTTPS server (a
self-signed cert and a Tailscale Funnel tunnel); see this repository's git
history for `cmd/local-mcp-agent` if curious, now entirely superseded.

### Relay HTTP contract

The relay endpoints this agent talks to (base URL + these paths, bearer
token in `Authorization: Bearer <token>`), matching
`internal/adapters/restapi/mcp_relay.go`'s real routes/shapes exactly:

| Route | Purpose |
|---|---|
| `GET {base}/mcp-relay/{serverID}/next-job` | Long-poll for the next job. `204 No Content` means none is currently queued; `200` with a JSON body `{"job_id":"...","tool_name":"run_shell"\|"read_file"\|"write_file","arguments_json":"...\"}` (the tool's arguments, JSON-encoded as a string) means one is. |
| `POST {base}/mcp-relay/{serverID}/jobs/{jobID}/result` | Reports the outcome: `{"output":"...","is_error":false}` on success or `{"output":"<error text>","is_error":true}` on failure -- the job id travels in the URL, not the body. |

Both the base URL and these paths are plain config/constants in
`cmd/local-mcp-agent/client.go`, not baked into the tool-execution or
main-loop logic (which still use this package's own `Job`/`JobResult`
types -- `client.go` translates to/from the wire shapes above), so they're
easy to adjust again if the backend's contract ever changes.

## Trust model

**No elicitation/confirmation logic lives in this binary at all.** Whether
any individual job is allowed to run is decided entirely upstream, by the
backend's own generalized per-server approval gate, before a job is ever
handed to this agent. By the time this binary receives a job, it executes
it unconditionally and reports the outcome -- success or failure --
honestly; it never silently drops a job. Registering a machine here is
itself the trust decision: an operator who registers a self-service MCP
server with `RequireApproval` left off has decided jobs addressed to it
run without a human in the loop, and `local-mcp-agent` has no way (and no
business) second-guessing that from the client side.

## Tools

Exactly three, run entirely locally:

- **`run_shell(command, cwd)`** -- runs `command` via `/bin/sh -c`, with an
  optional `cwd` (relative to `LOCAL_MCP_AGENT_ALLOWLIST_ROOT`; defaults to
  the allowlist root itself). Bounded by a 5-minute wall-clock timeout.
  Output (stdout+stderr combined) is capped at 1 MiB. **Not otherwise
  sandboxed**: the command itself can reach anywhere this unprivileged
  system user's real Unix permissions allow (e.g. an absolute path outside
  the allowlist root) -- only `cwd` is confined. The actual security
  boundary is running as a dedicated unprivileged user plus the backend's
  own approval gate, not a shell-level jail.
- **`read_file(path)`** / **`write_file(path, content)`** -- both reject,
  before touching the filesystem, any path that would resolve (with
  symlinks and `..` followed) outside `LOCAL_MCP_AGENT_ALLOWLIST_ROOT` --
  see `cmd/local-mcp-agent/allowlist.go`'s `ResolveInRoot`. Capped at 10 MiB
  per call.

Every execution -- success or failure, whatever the tool -- is appended to
`LOCAL_MCP_AGENT_AUDIT_LOG_FILE` as one JSON line (tool, args, outcome,
timestamp), independent of whatever `journalctl` retains.

## Install

1. Create a self-service MCP-server row for this machine in searchengine's
   own Account -> MCP servers page, and note its id and APIKey.
2. Build/obtain `searchengine-local-mcp-agent_<version>_amd64.deb` (see the
   root `Makefile`'s `deb-local-mcp-agent` target, or a GitHub Release
   asset).
3. `dpkg -i searchengine-local-mcp-agent_<version>_amd64.deb` on the
   operator's own machine.
4. Edit `/etc/searchengine/local-mcp-agent.env` (mode `0640`, owned by the
   dedicated `searchengine-local-mcp-agent` system user postinst creates)
   -- at minimum set `LOCAL_MCP_AGENT_SERVER_ID` (the row's id),
   `LOCAL_MCP_AGENT_TOKEN` (the row's APIKey) and
   `LOCAL_MCP_AGENT_ALLOWLIST_ROOT`. The service will crash-loop under
   systemd until these are set; that's expected, not a bug.
5. Make sure the `searchengine-local-mcp-agent` user can read/write the
   chosen allowlist root (`chown`/`chmod`/ACL as appropriate for that
   directory) -- postinst does not do this for you, since the directory is
   entirely the operator's own choice.
6. `systemctl restart searchengine-local-mcp-agent` once configured.

postinst enables and attempts to start the service automatically, same as
every other unit this repo ships -- steps 4-5 above are only needed
because, like `gpu-control`, this service has no safe zero-config default.

## Env vars

See `local-mcp-agent.env`'s own inline comments for the full list
(`LOCAL_MCP_AGENT_RELAY_BASE_URL`, `LOCAL_MCP_AGENT_SERVER_ID`,
`LOCAL_MCP_AGENT_TOKEN`, `LOCAL_MCP_AGENT_ALLOWLIST_ROOT`,
`LOCAL_MCP_AGENT_AUDIT_LOG_FILE`, `LOCAL_MCP_AGENT_POLL_TIMEOUT_SECONDS`).

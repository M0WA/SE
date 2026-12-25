# local-mcp-agent

[← Manual home](README.md)

A standalone binary you run on your **own** machine (never on the deployment host itself) so the chat model can run shell commands and read/write files there -- registered as a "relay" kind of server on [Your MCP servers](account-mcp-servers.md). It is a dumb, purely outbound HTTPS client: it makes no inbound connections, listens on no port, terminates no TLS, and needs no tunnel, public DNS name, or certificate of its own -- just an ordinary outbound HTTPS client against this deployment's own domain, the same way a browser reaches it. There is no self-signed certificate and no fingerprint to pin anywhere in this design.

## How it works

1. Create a "relay" MCP server -- self-service, in [Your MCP servers](account-mcp-servers.md) (reachable only by your own chat), or admin-configured, in [MCP Server detail](mcp-server-detail.md) (reachable by every user's chat) -- this mints a **Server ID** and requires you to set an **API key** (use the page's Generate button rather than typing one; it's a bearer secret for a machine, not a password for you). Copy both from the one-time panel shown right after you save; neither is ever shown again. For the row's **Name**, use `relay <your-username>@<hostname>` (e.g. `relay alice@alice-laptop`) rather than just the raw hostname -- the chat model's tool descriptions quote this name back verbatim, so this convention keeps multiple people's or machines' relay rows distinguishable in a shared admin view.
2. Install `searchengine-local-mcp-agent_<version>_amd64.deb` on your own machine and set `LOCAL_MCP_AGENT_SERVER_ID` and `LOCAL_MCP_AGENT_TOKEN` to those two values (see "Install" below).
3. Once started, the agent long-polls this deployment for the next job addressed to its server ID. With nothing queued it retries immediately -- that's a normal outcome, not a failure.
4. When the chat model calls one of this server's tools, the agent executes it locally and reports the outcome back. On any network error it backs off exponentially (capped at 30 seconds) rather than hammering a down connection.

## Tools

Exactly three, run entirely on your own machine:

- **`run_shell(command, cwd)`** -- runs `command` via `/bin/sh -c`, with an optional `cwd` (relative to the configured allowlist root; defaults to the root itself). Bounded by a 5-minute timeout, output capped at 1 MiB. **Not otherwise sandboxed**: the command itself can reach anywhere your Unix user's real permissions allow (an absolute path outside the allowlist root, for example) -- only `cwd` is confined. The real security boundary is running as a dedicated unprivileged system user plus the approval gate below, not a shell-level jail.
- **`read_file(path)`** / **`write_file(path, content)`** -- both refuse, before touching the filesystem, any path that would resolve (following symlinks and `..`) outside the configured allowlist root. Capped at 10 MiB per call.

Every execution -- success or failure -- is appended to an audit log as one JSON line (tool, arguments, outcome, timestamp), independent of whatever `journalctl` keeps.

## The approval gate lives entirely on the server side

This binary carries **no elicitation or confirmation logic of its own at all**. Whether a given tool call is even allowed to run is decided upstream, by this server's own "Require approval for every tool call" toggle (see [MCP Server detail](mcp-server-detail.md)/[Your MCP servers](account-mcp-servers.md) and [Search & Chat](search-chat.md)'s "Approving a tool call") -- the gate pauses the chat turn in your browser, before the job is ever queued for this agent at all. By the time `local-mcp-agent` receives a job, it has already been approved; it executes it unconditionally and reports the honest outcome, success or failure, never silently dropping one. Leaving "Require approval" off on a relay server is itself the trust decision -- you've decided jobs addressed to it run with no human in the loop, and this agent has no way (and no business) second-guessing that.

## Install

1. Create your "relay" server (see "How it works" above) and note its Server ID and API key.
2. Obtain `searchengine-local-mcp-agent_<version>_amd64.deb` (a GitHub Release asset, or built locally -- see the root `Makefile`'s `deb-local-mcp-agent` target).
3. `dpkg -i searchengine-local-mcp-agent_<version>_amd64.deb`.
4. Edit `/etc/searchengine/local-mcp-agent.env` (mode `0640`, owned by the dedicated `searchengine-local-mcp-agent` system user the package's postinst script creates) -- at minimum set `LOCAL_MCP_AGENT_SERVER_ID` (the row's Server ID), `LOCAL_MCP_AGENT_TOKEN` (the row's API key), and `LOCAL_MCP_AGENT_ALLOWLIST_ROOT` (a directory this machine's user can read/write, for `read_file`/`write_file`). The service crash-loops under systemd until these are set -- expected, not a bug.
5. Make sure the `searchengine-local-mcp-agent` system user can actually read/write your chosen allowlist root (`chown`/`chmod`/ACL as needed) -- postinst does not do this for you, since the directory is entirely your own choice.
6. `systemctl restart searchengine-local-mcp-agent`.

No TLS certificate, DNS record, or tunnel of any kind to set up -- this agent only ever makes outbound HTTPS requests against `LOCAL_MCP_AGENT_RELAY_BASE_URL` (`https://se.mo-sys.de` by default), the deployment's own already-TLS-terminated public address.

## Env vars

| Name | Default | Description |
|---|---|---|
| `LOCAL_MCP_AGENT_RELAY_BASE_URL` | `https://se.mo-sys.de` | The deployment's own public address this agent polls against. |
| `LOCAL_MCP_AGENT_SERVER_ID` | *(required)* | The relay server's Server ID, from [Your MCP servers](account-mcp-servers.md). |
| `LOCAL_MCP_AGENT_TOKEN` | *(required)* | The relay server's API key -- sent as `Authorization: Bearer`. |
| `LOCAL_MCP_AGENT_ALLOWLIST_ROOT` | *(required)* | Directory `read_file`/`write_file` (and `run_shell`'s default `cwd`) are confined to. |
| `LOCAL_MCP_AGENT_AUDIT_LOG_FILE` | `/var/log/searchengine-local-mcp-agent/audit.log` | Where every tool execution is logged, one JSON line each. |
| `LOCAL_MCP_AGENT_POLL_TIMEOUT_SECONDS` | `90` | How long one long-poll request waits for a job before retrying. |

---
← [Your MCP servers](account-mcp-servers.md) &nbsp;·&nbsp; [↑ Manual home](README.md) &nbsp;·&nbsp; [Your files](account-files.md) →

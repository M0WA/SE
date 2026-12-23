# Running commands on your own machine (local-mcp-agent)

[← Manual home](README.md)

*Not a page on this site -- a separate program you install yourself.*

`local-mcp-agent` is a small, standalone program you run on **your own
machine** -- never on this deployment's own server -- that lets your chat
model run shell commands there, always behind a live Approve/Deny prompt
you answer right here in the chat page. You register your own running
instance the same way you'd add any other personal MCP tool server (see
[Your MCP servers](account-mcp-servers.md)) -- there's nothing admin-only
about it, and nothing to configure on this deployment's side at all.

## 1. Install it on your own machine

Download `searchengine-local-mcp-agent_<version>_<debian|ubuntu>_amd64.deb`
from this project's GitHub Releases (same place every other binary ships)
and install it on whichever computer you want the model able to run
commands on -- your laptop, a home server, anywhere you control, **not**
this deployment's own host:

```sh
sudo dpkg -i searchengine-local-mcp-agent_<version>_amd64.deb
```

This creates a dedicated, unprivileged system user
(`searchengine-local-mcp-agent`) and starts the service right away over
HTTPS -- it refuses to do anything useful yet, though, until you set its
allowlist root (next step).

## 2. Set the one directory it's allowed to touch

Edit `/etc/searchengine/local-mcp-agent.env` (root-owned, mode `0600`) and
set `LOCAL_MCP_AGENT_ALLOWLIST_ROOT` to the one directory tree you want
this agent able to read, write, and run commands in -- a project checkout
or a scratch folder, not your whole home directory. Every path a command
or file call touches (including a command's own working directory) is
resolved through symlinks and checked against this root, so the model can
never walk a command outside it. Make sure the
`searchengine-local-mcp-agent` system user can actually read/write that
directory, then:

```sh
sudo systemctl restart searchengine-local-mcp-agent
```

The service keeps crash-looping under systemd until this is set -- that's
expected, not a bug.

## 3. Find the bearer token it printed

On its first successful start, the agent generates a random bearer token,
persists it to its own token file, and prints it to the system journal
exactly once -- it is never logged again on a later restart:

```sh
sudo journalctl -u searchengine-local-mcp-agent -n 50 | grep -i token
```

If you miss it, read it straight out of the token file instead of
reinstalling (see `LOCAL_MCP_AGENT_TOKEN_FILE` in the env file -- default
`/var/lib/searchengine-local-mcp-agent/token`). Keep this token secret:
anyone who has it, and network access to this agent's listen address, can
ask it to run a command on your machine (still subject to the same
Approve/Deny prompt, but able to spam you with requests).

## 4. Pick how this deployment reaches your machine

Set `LOCAL_MCP_AGENT_TUNNEL_MODE` in `/etc/searchengine/local-mcp-agent.env`
before registering the server -- it decides what Base URL you'll use in
step 5, and what TLS trust story you get:

- **`tailscale-funnel` (recommended).** This agent joins your own
  [Tailscale](https://tailscale.com) tailnet in-process (no separate
  software to install beyond the `.deb` you already installed) and
  exposes itself through Tailscale Funnel -- a stable, publicly reachable
  `https://<hostname>.<your-tailnet>.ts.net` address with a real,
  publicly CA-trusted certificate Tailscale provisions and renews for
  you. You don't open a port on your router, forward anything, or manage
  a certificate -- and this deployment's chat server trusts the
  certificate automatically, the same ordinary way it would trust any
  other HTTPS site. You need a Tailscale account (the free/personal plan
  is enough) and your own auth key from
  `https://login.tailscale.com/admin/settings/keys` -- an external
  credential for an account you own; this deployment never sees, stores,
  or manages it. See `packaging/local-mcp-agent/README.md`'s "Tunnel
  modes" section in the repository for the full setup (the env vars
  involved, and the one-time step of turning Funnel on for your tailnet).
- **`direct`** (the original behavior, still fully supported): you make
  `LOCAL_MCP_AGENT_LISTEN_ADDR` reachable yourself (your own
  router/firewall port-forwarding, or a hostname you already control).
  See the TLS callout below -- this mode's self-signed default
  certificate will not work for anything but a same-machine smoke test.

## 5. Register it as a personal MCP server

Sign in here and go to [Your MCP servers](account-mcp-servers.md)
(`/account/mcp-servers`), then add a new row:

| Field | Value |
|---|---|
| Name | Anything memorable, e.g. "My laptop". |
| Base URL | In `tailscale-funnel` mode: the `https://<hostname>.<tailnet>.ts.net` address this agent logs on its first successful start. In `direct` mode: `https://<your-host-or-IP>:<port>` -- wherever this deployment's chat server can reach your running agent (default port `8443`); this is a network address the *server* needs to reach, not your own browser, so open the port on your own router/firewall if needed. |
| API key | The bearer token from step 3. |
| Prompt | A short note telling the model when to use it, e.g. "Use this to run shell commands on my own laptop when I ask for it." |
| Enabled | Checked. |

Unlike `stdio`-transport servers (admin-only, since those run a process on
*this deployment's own* machine), a personal `http` row like this is the
normal, intended way to reach an agent you yourself are running elsewhere.

> **TLS trust, by tunnel mode:**
> - **`tailscale-funnel`:** the certificate Tailscale provisions is
>   publicly CA-trusted, so this deployment's chat server verifies it the
>   ordinary way -- nothing further to configure, and this is the real
>   fix for the gap described below, not a workaround for it.
> - **`direct`:** left unconfigured, local-mcp-agent generates its own
>   self-signed certificate -- which this deployment's chat server does
>   **not** automatically trust (its HTTP client does ordinary
>   certificate verification, same as any browser would, and there is
>   currently no fingerprint-pinning or "trust this cert" option on the
>   "Your MCP servers" page). A self-signed Base URL will fail to
>   connect. For anything beyond a same-machine smoke test in this mode,
>   give the agent a certificate this deployment's chat server already
>   trusts -- a real hostname's own ACME/Let's Encrypt certificate, via
>   `LOCAL_MCP_AGENT_TLS_CERT_FILE`/`LOCAL_MCP_AGENT_TLS_KEY_FILE` in its
>   env file (see `packaging/local-mcp-agent/README.md` in the repository
>   for the full list of env vars) -- rather than its own generated one,
>   or switch to `tailscale-funnel` mode instead.

## What happens in chat when the model wants to run a command

Ask the model something that leads it to reach for this tool (e.g. "list
the files in my project folder" or "run the test suite"), with your
personal server enabled. Before it actually runs anything, the running
turn's status area shows an inline prompt naming which server asked and
the exact command (and working directory) it wants to run:

> **"My laptop" wants to: run_shell: npm test (in /home/you/project)**
>
> **[ Approve ]** **[ Deny ]**

- **Approve** lets the command run; its result (exit code, combined
  output, capped at 1 MiB) comes back to the model like any other tool
  call, and the usual tool-result fold appears under the eventual answer
  (see [Search & Chat](search-chat.md)'s "Citations and tool results").
- **Deny** stops it before it ever runs -- the model is told plainly that
  you declined, never something that looks like a tool error.
- **Leaving it unanswered** auto-denies the command after a few minutes
  (the chat side gives up after 3 minutes; local-mcp-agent's own timeout,
  2.5 minutes by default, is always a little shorter, so your own answer
  is never the slow side of that race) -- the turn then continues as if
  you'd clicked Deny.

The prompt only ever shows up for the browser tab actually displaying
that running turn -- switching away and back, or reloading mid-turn, picks
it back up (or shows nothing further once it's already been resolved one
way or the other, same as any other part of a running turn's live
progress -- see "Long answers, reloads and Stop" on the Search & Chat
page). There is no way to approve or deny from anywhere other than this
chat page: local-mcp-agent itself runs unattended, with no terminal
prompt of its own.

> **Worth knowing:**
> - `read_file`/`write_file` (also exposed by this agent, restricted to
>   the same allowlist root) run without an approval prompt -- only
>   `run_shell` elicits one.
> - Every tool call -- approved, denied, or timed out -- is written to
>   this agent's own audit log on your machine
>   (`LOCAL_MCP_AGENT_AUDIT_LOG_FILE`), independent of anything this
>   deployment stores.
> - Uninstalling is the reverse of install: disable/stop and remove the
>   `.deb` on your own machine, then delete the row on
>   [Your MCP servers](account-mcp-servers.md) -- removing only one side
>   leaves the other as inert, harmless leftover config.

---
← [Your MCP servers](account-mcp-servers.md) &nbsp;·&nbsp; [↑ Manual home](README.md) &nbsp;·&nbsp; [Your files](account-files.md) →

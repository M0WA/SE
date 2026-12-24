# SE - AI chatbot

A self-hosted AI chatbot with search-engine features, written in Go: chat
with a model that cites live web results and this instance's own crawled
index side by side, backed by a hybrid BM25 + semantic search engine also
exposed as a plain public search UI.

Docs: **[User manual](docs/manual/README.md)** (install, configure, and use
it) · **[Architecture](docs/architecture/README.md)** (how it's built) --
also served as a site at https://m0wa.github.io/SE/.

## Binaries

| Binary | Role |
|---|---|
| `cmd/search` | Public. Search UI, chat UI, `/search` API. |
| `cmd/admin` | Internal. Every admin settings page and `/admin/api/*`. |
| `cmd/crawl` | Internal only. Runs crawls, tracks job state. |
| `cmd/mcp-{web,datetime,sandbox,files,vision,audio,agent,index}` | First-party MCP tool servers, spawned on demand as `stdio` subprocesses. |
| `cmd/gpu-control` | Internal only, installs on the dedicated GPU host, never alongside the others. Root-privileged; switches the shared GPU between chat and Vision (image/video generation). Packaged separately -- see [packaging/gpu-control/](packaging/gpu-control/README.md). |
| `cmd/local-mcp-agent` | Not part of this deployment -- installs on an operator's **own** machine. A dumb, purely outbound HTTPS client that long-polls a self-service "relay" MCP server for jobs (shell/file tool calls) and posts back their results, gated entirely by the backend's own `RequireApproval` approval flow. Packaged separately -- see [packaging/local-mcp-agent/](packaging/local-mcp-agent/README.md). |

## Packaging

| Directory | What it's for |
|---|---|
| [packaging/docker/](packaging/docker/README.md) | `docker compose up` -- an alternative to the `.deb` install below, same three binaries + Postgres in containers. Image published to `ghcr.io/m0wa/se` on every release. |
| [packaging/gpu-control/](packaging/gpu-control/README.md) | `cmd/gpu-control`'s own systemd unit/env file, packaged as a separate `.deb` for the dedicated GPU host. |
| [packaging/local-mcp-agent/](packaging/local-mcp-agent/README.md) | `cmd/local-mcp-agent`'s own systemd unit/env file, packaged as a separate `.deb` for an operator's own machine. |
| [packaging/nginx/](packaging/nginx/README.md) | Routes the binaries behind one public domain + TLS. |
| [packaging/prometheus/](packaging/prometheus/README.md) | Host/nginx/Postgres metrics → IONOS monitoring. |
| [packaging/prometheus-gpu/](packaging/prometheus-gpu/README.md) | Same, for the GPU inference host. |
| [packaging/grafana/](packaging/grafana/README.md) | Dashboards for both Prometheus pipelines. |
| [packaging/searxng/](packaging/searxng/README.md) | Self-hosted SearXNG for the chat feature's live web search. |
| [packaging/searxng-engine/](packaging/searxng-engine/README.md) | Custom SearXNG engine folding this instance's own index in. |
| [packaging/firewall/](packaging/firewall/README.md) | Optional host-level iptables hardening for both deployment hosts. |

## Development

See `CLAUDE.md` for build/test commands, the branch/PR/release workflow,
doc-sync rules, and how to run `cmd/e2e-check` against a real deployment.

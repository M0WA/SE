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

```sh
go build ./... && go vet ./... && go test ./... -race -count=1
npm install && npm test   # internal/adapters/restapi/*.js
```

See `CLAUDE.md` for the branch/PR/release workflow and doc-sync rules.

`cmd/e2e-check` is a manual, dev-host-only smoke test against a real deployed
instance (default `se.mo-sys.de`) -- never wired into CI, never packaged. Run
by hand after a release: `go run ./cmd/e2e-check -host <host> -creds <path>`
(see `cmd/e2e-check/credentials.example.json` for the credentials file shape;
never commit a real one). By default (`-all-models`, on) every
model-dependent check (chat, web/datetime/sandbox/files tools, agents,
`mcp-agent`, vision, audio) runs once for each configured chat model: the built-in
Default entry first, then every enabled admin allow-list row by position. An
admin activates each one as the instance's active chat model via
`PUT /admin/api/chat-active-model` (the GPU host reloads its chat backend,
30-60s each way, chat answers 503 for real users meanwhile); results are
reported per model (`[<model name>] <check>`), a model whose switch fails
counts as one failed check and the run continues, and the originally active
model is always restored and verified at the end, even after a failure.
Model-independent checks (auth, admin CRUD, search, account) run once. They include the
search index checks: the `/admin/api/search-index` status contract and 401/403 rules, Chinese/Japanese/Korean/Thai/Russian
documents uploaded, found by `/search` and deleted again, and a real "Rebuild search index" run
that is always waited for or cancelled so it never stays running.
`-all-models=false` runs everything once against whichever model is active and
never switches; so does a deployment without GPU mode (logged, not a failure).
`-include-slow` adds the slow sandbox checks (per model) and
`-include-vision-generate` an opt-in real Vision generation round trip. The `mcp-agent` sub-agent checks (`ask_agent`/`ask_agents`, task cap, depth limit) need the `searchengine-mcp-agent` binary on the host: the checks use the `agent` row `searchengine-admin` seeds at start (or any enabled row running mcp-agent) and skip when there is none. The `audio` checks (`transcribe` on an uploaded WAV, and its Web-off refusal) need the `searchengine-mcp-audio` binary and the seeded `audio` row, and skip when the Chat settings page has no transcription endpoint enabled. The run creates no MCP server rows of its own.

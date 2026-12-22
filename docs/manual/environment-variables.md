# Environment variables

[← Manual home](README.md)

All variables are read once at startup, typically from `/etc/searchengine/searchengine.env` via systemd's `EnvironmentFile=`. Changing any requires restarting the affected service(s).

There is no `ADMIN_USER`/`ADMIN_PASSWORD` (or any other account) here --
every account, admin included, is a DB-backed row managed from
[Users](users.md)/[User detail](user-detail.md), with an `is_admin` flag.
Seed the very first one with `packaging/create-admin.sh` (see
[Installation](installation.md) step 7); every one after that can be
created from `/admin/users` by an existing admin.

## The full list

| Name | Default | Used by | Description |
|---|---|---|---|
| `DB_DRIVER` | `"sqlite"` | search, admin, crawl | Selects the SQL backend driver (`sqlite`/`pgx`/`mysql`) used to open the shared database connection -- `pgx` for Postgres, the actual `database/sql` driver name `github.com/jackc/pgx/v5/stdlib` registers (not `postgres`, which fails with "unknown driver"). |
| `DB_DSN` | `"file:search.db?cache=shared"` | search, admin, crawl | The data-source-name/connection string for the SQL database. |
| `SETTINGS_ENCRYPTION_KEY` | none, empty (encryption disabled) | search, admin, crawl | Hex-encoded AES-256 key used to encrypt/decrypt sensitive stored settings (e.g. endpoint/MCP server API keys) at rest in the DB. |
| `SEARCH_INTERNAL_API_KEY` | none, empty (bypass disabled) | search | Optional pre-shared key letting a trusted local caller call the public `/search` endpoint via an `X-Internal-API-Key` header instead of a browser session cookie. |
| `CHAT_VISION_INTERNAL_API_KEY` | none, empty (bypass disabled) | search | Same mechanism as `SEARCH_INTERNAL_API_KEY`, but a deliberately separate key: lets `cmd/mcp-vision` (spawned per chat turn) call the internal `/search/api/vision-similarity` endpoint, and `cmd/mcp-index` call `/search/api/index`. Required for the Chat settings page's "Image understanding -> Similarity search" to actually work, not just be enabled in the DB, and for the Index server's `search` tool. |
| `SEARCH_LISTEN_ADDR` | `"127.0.0.1:8080"` | search | The host:port the public, internet-facing search HTTP server binds and listens on. |
| `CRAWL_INTERNAL_TOKEN` | none, empty (auth check disabled) | admin, crawl | Shared secret authenticating admin-server's network calls to crawl-server's internal API. |
| `CRAWL_SERVER_URL` | `"http://127.0.0.1:8082"` | admin | Base URL admin-server uses to reach the crawl-server binary over the network. |
| `ADMIN_LISTEN_ADDR` | `"127.0.0.1:8081"` | admin | The host:port the internal admin HTTP server binds and listens on. |
| `CRAWL_LISTEN_ADDR` | `"127.0.0.1:8082"` | crawl | The host:port the internal-only crawl HTTP server binds and listens on. |
| `SE_SANDBOX_NETWORK` | `"false"` | mcp-sandbox | Alternate way to set the `-network` flag -- see [MCP Server detail](mcp-server-detail.md). An explicit `-network` on the MCPServer row's Args still always wins. |
| `SE_SANDBOX_ALLOW_SYSTEM_PACKAGES` | `"false"` | mcp-sandbox | Alternate way to set the `-system-packages` flag. |
| `SE_SANDBOX_MEMORY` | `"512m"` | mcp-sandbox | Alternate way to set the `-memory` flag. |
| `SE_SANDBOX_CPUS` | `"1"` | mcp-sandbox | Alternate way to set the `-cpus` flag. |
| `SE_SANDBOX_PIDS_LIMIT` | `"128"` | mcp-sandbox | Alternate way to set the `-pids-limit` flag. |
| `SE_SANDBOX_TIMEOUT` | `"15s"` | mcp-sandbox | Alternate way to set the `-timeout` flag (a Go duration string, e.g. `"2m"`). |
| `SE_SANDBOX_DNS` | none, empty | mcp-sandbox | Alternate way to set the `-dns` flag (comma-separated). |
| `SE_SANDBOX_HOST_DNS` | `"false"` | mcp-sandbox | Alternate way to set the `-host-dns` flag. |
| `SE_SANDBOX_HOST_NETWORK` | `"false"` | mcp-sandbox | Alternate way to set the `-host-network` flag. |
| `SE_SANDBOX_BASE_URL` | `"http://127.0.0.1:8080"` | mcp-sandbox | Alternate way to set the `-base-url` flag. |
| `GPU_CONTROL_TOKEN` | none, empty (**refuses to start**) | gpu-control | Shared secret authenticating every `/gpu/api/*` request (`X-Internal-Token` header) to this root-privileged service -- unlike `CRAWL_INTERNAL_TOKEN`, there is no "disabled" fallback: a blank value is refused at startup. Read from `/etc/searchengine/gpu-control.env` on the separate GPU host only, never the main searchengine host's own env file. Enter the same value into the admin UI's GPU mode (Vision) -> Control endpoint token. |
| `GPU_CONTROL_LISTEN_ADDR` | `"10.7.226.30:8002"` | gpu-control | The private-LAN host:port this service binds and listens on -- deliberately never `0.0.0.0`; see `packaging/gpu-control/README.md`. |
| `GPU_CONTROL_SWITCH_TIMEOUT_SECONDS` | `300` | gpu-control | How long a single chat<->vision switch or chat-model reload may take before it's reported as failed (a failed reload rolls back, with its own budget of the same size). Raise it for heavy models: a cold bf16 load of `huihui-ai/Huihui-Qwen3.6-27B-abliterated` or `Youssofal/Qwen3.6-27B-Abliterated-Heretic-Uncensored-BF16` takes roughly 3-4 minutes (a GGUF 30-60 seconds), so use `600` when either bf16 model is registered. A new unit that crashes is detected about 15 seconds after the start (a 10 second grace period, then two consecutive 2 second polls finding it `failed`/`inactive`) and rolled back at once, without waiting out the timeout. |
| `GPU_CONTROL_COMFY_READY_URL` | `"http://127.0.0.1:8188/system_stats"` | gpu-control | Readiness-probe URL polled after starting ComfyUI. |
| `GPU_CONTROL_VLLM_READY_URL` | `"http://10.7.226.30:8001/v1/models"` | gpu-control | Readiness-probe URL polled after starting the chat model (any chat backend, including a llama.cpp unit; if llama.cpp rejects the authenticated `/v1/models` poll, point this at its `/health`). Its host must equal the address the chat units bind on `:8001` (`VLLM_BIND_ADDR` / `LLAMA_BIND_ADDR`, verify with `ip a`), otherwise a started unit is never seen as ready and the switch times out; the built-in default matches the shipped units' `10.7.226.30`. |
| `GPU_CONTROL_DEFAULT_CHAT_MODEL` | none, empty | gpu-control | Served model id of `vllm-chat.service` (e.g. `RedHatAI/Qwen2.5-72B-Instruct-FP8-dynamic`). Enables chat-model switching together with `GPU_CONTROL_CHAT_MODELS`; both empty keeps switching off (`/gpu/api/chat-model` answers 404). Setting models without a default is a startup error. |
| `GPU_CONTROL_CHAT_MODELS` | none, empty | gpu-control | Extra chat backends as `id=unit.service,id2=unit2.service` (e.g. `huihui-ai/Huihui-Qwen3.6-27B-abliterated=vllm-chat-huihui.service,Youssofal/Qwen3.6-27B-Abliterated-Heretic-Uncensored-BF16=vllm-chat-heretic.service`). Each id must equal the model name the backend serves (vLLM served name, llama.cpp `--alias`) and the admin Chat page's Model id; each unit must be a plain `*.service` name (no `/`, spaces or `..`). Malformed or duplicate entries make gpu-control exit at startup. Only one chat unit runs at a time. |
| `GPU_CONTROL_STATE_FILE` | `"/var/lib/searchengine-gpu-control/state.json"` | gpu-control | Persists the selected chat model id (`{"chat_model":"<id>"}`, mode `0600`, atomic write) so Vision->chat switches and restarts bring back the selected model. The unit's `StateDirectory=` makes the directory writable. |
| `GPU_CONTROL_VLLM_API_KEY` | none, empty | gpu-control | vllm-chat.service's own `--api-key`, sent as `Authorization: Bearer` on every `GPU_CONTROL_VLLM_READY_URL` poll -- required if vllm-chat is started with `--api-key`, since vLLM then rejects an unauthenticated `/v1/models` request and the readiness poll would otherwise never succeed. Not the same secret as `GPU_CONTROL_TOKEN`. |

---
← [Docker Compose installation](docker-installation.md) &nbsp;·&nbsp; [↑ Manual home](README.md) &nbsp;·&nbsp; [Config files](config-files.md) →

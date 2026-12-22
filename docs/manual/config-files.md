# Config files

[← Manual home](README.md)

Every file this project's packaging touches or ships, and how it gets installed.

## The full list

| Repo path | Deployed path | Install | Configures |
|---|---|---|---|
| `packaging/searchengine.env` | `/etc/searchengine/searchengine.env` | Auto (`.deb` conffile, edits preserved across upgrades) | Runtime config for all three binaries -- see [Environment variables](environment-variables.md). |
| `packaging/create-admin.sh` | n/a -- run directly from a repo checkout, never installed anywhere | Manual, not shipped in the `.deb` | Seeds the first `is_admin=true` account directly into the database. See [Installation](installation.md) step 7. |
| `packaging/searchengine-{search,admin,crawl}.service` | `/lib/systemd/system/searchengine-*.service` | Auto | systemd units for the three binaries. |
| `packaging/debian/{control,postinst,prerm}` | n/a -- become the `.deb`'s own metadata/maintainer scripts | Auto (build-time) | Package metadata, dependencies, install/removal behavior. |
| `packaging/nginx/searchengine.conf` | `/etc/nginx/sites-available/searchengine` | Manual | nginx reverse-proxy routing split between search-server and admin-server. See [packaging/nginx/README.md](https://github.com/M0WA/SE/blob/main/packaging/nginx/README.md). |
| `packaging/nginx/stub_status.conf` | `/etc/nginx/conf.d/stub_status.conf` | Manual | Loopback-only nginx `stub_status` page for `prometheus-nginx-exporter`. |
| `packaging/firewall/{se-mo-sys-de,gpu-mo-sys-de}.sh` | n/a -- run directly from a repo checkout, never installed anywhere | Manual, not shipped in the `.deb` | Optional host-level iptables hardening for each host. See [packaging/firewall/README.md](https://github.com/M0WA/SE/blob/main/packaging/firewall/README.md) and [Installation](installation.md) step 18. |
| `packaging/prometheus/prometheus.yml` | `/etc/prometheus/prometheus.yml` | Manual | Prometheus agent-mode scrape/`remote_write` config. See [packaging/prometheus/README.md](https://github.com/M0WA/SE/blob/main/packaging/prometheus/README.md). |
| `packaging/prometheus/prometheus.default` | `/etc/default/prometheus` | Manual | `prometheus.service` ARGS (agent mode). |
| `packaging/prometheus/prometheus-nginx-exporter.default` | `/etc/default/prometheus-nginx-exporter` | Manual | Exporter ARGS. |
| `packaging/prometheus/prometheus-node-exporter.default` | `/etc/default/prometheus-node-exporter` | Manual | Exporter ARGS. |
| `packaging/prometheus/prometheus-postgres-exporter.override.conf` | `/etc/systemd/system/prometheus-postgres-exporter.service.d/override.conf` | Manual | systemd drop-in wiring `DB_DSN` into the postgres exporter. |
| `packaging/prometheus/postgres-exporter-datasource.sh` | `/usr/local/bin/postgres-exporter-datasource.sh` | Manual | Wrapper re-exporting `DB_DSN` as `DATA_SOURCE_NAME`. |
| `packaging/searxng/docker-compose.yml` | `/opt/searxng/docker-compose.yml` | Manual | Docker Compose service definition for self-hosted SearXNG. See [packaging/searxng/README.md](https://github.com/M0WA/SE/blob/main/packaging/searxng/README.md). |
| `packaging/searxng/settings.yml` | `/opt/searxng/settings.yml` | Manual | SearXNG application config. |
| `packaging/searxng/searxng.service` | `/etc/systemd/system/searxng.service` | Manual | systemd unit wrapping `docker compose up`/`down`. |
| `packaging/prometheus-gpu/prometheus.yml` | `/etc/prometheus/prometheus.yml` (on the GPU host) | Manual | Prometheus agent-mode scrape/`remote_write` config for the GPU host. See [packaging/prometheus-gpu/README.md](https://github.com/M0WA/SE/blob/main/packaging/prometheus-gpu/README.md). |
| `packaging/grafana/dashboards/*.json` | Imported via Grafana's API | Manual | Tracked source of truth for every Grafana dashboard. See [packaging/grafana/README.md](https://github.com/M0WA/SE/blob/main/packaging/grafana/README.md). |
| `packaging/gpu-control/gpu-control.env` | `/etc/searchengine/gpu-control.env` (on the GPU host only) | Auto (separate `.deb` conffile, edits preserved across upgrades) | Runtime config for `cmd/gpu-control` -- see [Environment variables](environment-variables.md). |
| `packaging/gpu-control/searchengine-gpu-control.service` | `/lib/systemd/system/searchengine-gpu-control.service` | Auto (separate `.deb`) | systemd unit for `cmd/gpu-control`. |
| `packaging/gpu-control/llama-chat.service` | `/lib/systemd/system/llama-chat.service` (GPU host only) | Auto (installed with the gpu-control `.deb`, **never enabled**; started only by gpu-control) | Alternative chat backend: docker-run llama.cpp CUDA server for a GGUF on the same `:8001`, `Conflicts=vllm-chat.service vllm-chat-huihui.service vllm-chat-heretic.service`. Register it in `GPU_CONTROL_CHAT_MODELS`; copy under a new name for another GGUF. See [Chat Settings](chat-settings.md). |
| `packaging/gpu-control/vllm-chat-huihui.service` | `/lib/systemd/system/vllm-chat-huihui.service` (GPU host only) | Auto (installed with the gpu-control `.deb`, **never enabled**; started only by gpu-control) | Alternative chat backend: a second vLLM unit for `huihui-ai/Huihui-Qwen3.6-27B-abliterated` (safetensors, bf16) on the same `:8001`, binding `${VLLM_BIND_ADDR}` (default `10.7.226.30`; verify with `ip a`). Needs `--max-num-seqs 64` and the weights pre-downloaded (`hf download huihui-ai/Huihui-Qwen3.6-27B-abliterated`). Conflicts with `vllm-chat.service`, `llama-chat.service` and `vllm-chat-heretic.service`. See [Chat Settings](chat-settings.md). |
| `packaging/gpu-control/vllm-chat-heretic.service` | `/lib/systemd/system/vllm-chat-heretic.service` (GPU host only) | Auto (installed with the gpu-control `.deb`, **never enabled**; started only by gpu-control) | Alternative chat backend: a third vLLM unit for `Youssofal/Qwen3.6-27B-Abliterated-Heretic-Uncensored-BF16` (safetensors, bf16, about 55 GB) on the same `:8001`, same flags as the Huihui unit (`--max-num-seqs 64`, `--language-model-only`, `--max-model-len 32768`), binding `${VLLM_BIND_ADDR}` (default `10.7.226.30`; verify with `ip a`). Needs the weights pre-downloaded (`hf download Youssofal/Qwen3.6-27B-Abliterated-Heretic-Uncensored-BF16`). Conflicts with `vllm-chat.service`, `llama-chat.service` and `vllm-chat-huihui.service`. See [Chat Settings](chat-settings.md). |
| `packaging/gpu-control/vllm-chat.service.d/conflicts.conf` | `/lib/systemd/system/vllm-chat.service.d/conflicts.conf` (GPU host only) | Auto (installed with the gpu-control `.deb`) | Drop-in for the host-local `vllm-chat.service`: `Conflicts=llama-chat.service vllm-chat-huihui.service vllm-chat-heretic.service`, so systemd keeps a single chat backend from that side too. systemd merges drop-ins by unit name from every unit directory, so it applies wherever the base unit lives. |
| `/var/lib/searchengine-gpu-control/state.json` | created at runtime (GPU host only) | Auto | gpu-control's persisted selected chat model (`GPU_CONTROL_STATE_FILE`). Safe to delete: falls back to the default model. |
| `packaging/gpu-control/debian/{control,postinst,prerm}` | n/a -- become the separate `searchengine-gpu-control` `.deb`'s own metadata/maintainer scripts | Auto (build-time) | Package metadata, dependencies, install/removal behavior. Kept as its own package (`make deb-gpu-control`), never bundled into the main `.deb` -- see [packaging/gpu-control/README.md](https://github.com/M0WA/SE/blob/main/packaging/gpu-control/README.md). |
| `docker-compose.yml` | n/a -- read directly from repo root by `docker compose up` | Manual (Docker Compose install only) | Defines the four-container Postgres+search+admin+crawl stack. See [Docker Compose installation](docker-installation.md). |
| `Dockerfile` | n/a -- built into `ghcr.io/m0wa/se` images | Auto (build-time, `.github/workflows/release.yml`'s `package-docker` job) | Multi-stage build producing the distroless image all eight binaries ship in. |
| `.env.example` | `.env` (git-ignored, copied by hand) | Manual | Template for `docker compose up`'s required/optional variables (`SETTINGS_ENCRYPTION_KEY`, `CRAWL_INTERNAL_TOKEN`, `POSTGRES_PASSWORD`, etc.) -- see [Docker Compose installation](docker-installation.md). |

---
← [Environment variables](environment-variables.md) &nbsp;·&nbsp; [↑ Manual home](README.md) &nbsp;·&nbsp; [Signing In](login.md) →

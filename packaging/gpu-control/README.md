# gpu-control

A small, root-privileged HTTP control service that switches the shared
GPU on `gpu.mo-sys.de` between its normal chat role (`vllm-chat.service`)
and image/video generation (`comfyui.service`, running LTX-2.5), since
both can't fit in VRAM at once. It can also reload the chat backend
itself (vLLM or a llama.cpp GGUF server) when an administrator activates a
different chat model in searchengine's Chat Settings -- see "Chat model
switching" below. Backs the public chat page's "Vision"
mode -- see `internal/adapters/httpgpumode`/`ports.GPUModeController`
for the searchengine-side client (called by both `cmd/search`, for
Vision switching/generating and the chat path's self-heal, and `cmd/admin`,
for the direct ComfyUI-UI proxy below and the admin's active-chat-model
switch), and `docs/manual/chat-settings.md`'s "GPU mode (Vision)" section
for the admin-configured settings this service's own token/URL
correspond to.

**Installs only on `gpu.mo-sys.de`, never on the main searchengine host.**
It is packaged as its own `.deb`
(`searchengine-gpu-control_<version>_amd64.deb`), separate from the main
`searchengine_<version>_amd64.deb` that bundles `search`/`admin`/`crawl`/
the `mcp-*` servers -- bundling this into that package would install a
root-privileged, systemctl-capable service onto `se.mo-sys.de` too, which
has no business running it and shouldn't hold `GPU_CONTROL_TOKEN` at all.

## Why a real Go binary, not a shell/systemd-socket hack

This repo's own CI (`go build/vet/test -race`, 100% coverage bar) and
`.deb` packaging pipeline come for free by being a normal Go binary in
this repo -- a shell script triggered by a socket unit would be smaller
but untestable and unreviewable for something that runs as root and can
stop the shared chat model for everyone.

## What it does and doesn't touch

- `vllm-chat.service` (the chat completions model, `:8001`) -- stopped to
  enter Vision mode, started to return to chat.
- `comfyui.service` (ComfyUI + LTX-2.5, `:8188` internally) -- the mirror
  image: started to enter Vision mode, stopped to return to chat. Stays
  systemd-**disabled** throughout (never enabled), so a host reboot can
  never race it against `vllm-chat.service` coming up on its own.
- Any extra chat unit registered in `GPU_CONTROL_CHAT_MODELS` (e.g.
  `llama-chat.service`, a docker-run llama.cpp CUDA server on the same
  `:8001`) -- started/stopped exactly like `vllm-chat.service`. Only one
  chat unit ever runs at a time.
  A chat model whose template has a thinking switch (Qwen3-style) honours
  `chat_template_kwargs.enable_thinking` in the chat-completions body --
  searchengine sends it when the model has "Supports thinking switch" ticked
  in Chat settings (vLLM reads it natively; llama.cpp needs `--jinja`, which
  the unit must run with).
- `vllm-embed.service` (the embedding model backing search/indexing,
  `:8000`) is **never touched** -- it stays running in both modes, so
  search and indexing keep working regardless of chat/vision state.

Unit names come only from compile-time constants (`vllm-chat.service`,
`comfyui.service`) and the operator's own `GPU_CONTROL_CHAT_MODELS` env
config, never from a request body -- `POST /gpu/api/mode` selects one of
two known transitions and `POST /gpu/api/chat-model` selects a registry
key, both via a fixed `systemctl` argv with no shell involved.

## HTTP API

All routes except `/healthz` require a matching `X-Internal-Token`
header (constant-time compared, never optional -- the service refuses to
start with an empty `GPU_CONTROL_TOKEN`).

| Route | Purpose |
|---|---|
| `GET /gpu/api/mode` | Current `{mode, target, in_progress, since, expires_at, detail, chat_model}` (`chat_model` omitted without a registry). |
| `POST /gpu/api/mode` `{"mode":"chat"\|"vision"}` | Begins a switch (`202`), or reports `200` if already there, or `409` if a switch to a *different* target is already in flight. Runs on a detached background goroutine, so a client disconnect never leaves the GPU half-switched. |
| `GET /gpu/api/chat-model` | The `GET /gpu/api/mode` fields plus `chat_model` (selected id, or the target while switching) and `models` (registry ids). `404 {"error":"chat model switching not configured"}` when no registry is configured. |
| `POST /gpu/api/chat-model` `{"model":"<id>"}` | Reloads the chat backend to that registry id: `202` switch started, `200` already selected (or, in Vision mode, selection recorded only -- the unit starts on the next Vision->chat switch), `400` bad JSON/missing/unknown id, `404` not configured, `409` any other switch (mode or model) in flight. While reloading, `mode` stays `chat`, `in_progress` is `true` and `detail` says "switching chat model to X". |
| `POST /gpu/api/generate` `{"prompt":"...", "aspect_ratio":"...", "duration_seconds":N, "megapixels":N, "negative_prompt":"...", "enhance_prompt":bool}` | Submits a new text-to-video job to ComfyUI (`202` with `{"prompt_id":"..."}`), using the fixed, embedded workflow template below with the prompt, a fresh random seed, and every other given field substituted in (each optional field left unset/zero uses the template's own original default). `400` for an out-of-range `aspect_ratio`/`duration_seconds`/`megapixels`. `409` if the GPU isn't currently in Vision mode. |
| `GET /gpu/api/generate/{id}` | Polls that job: `{"status":"pending"\|"done"\|"failed", "view_url":"...", "error":"..."}` -- `view_url` (once `"done"`) is a `GET /gpu/api/view` URL. An id absent from ComfyUI's own `/history` is `"pending"` only if this process's own `Generate` submitted it (this ComfyUI process's history is still intact); otherwise `"failed"`, since ComfyUI's history for a job vanishes once its process restarts (every chat<->vision switch), so an unknown, absent id can never resolve on its own. |
| `GET /gpu/api/view?filename=...&subfolder=...&type=...` | Narrowly forwards exactly those three (plus `preview`) query params to ComfyUI's own read-only `GET /view`, streaming the resulting file's bytes back -- never a general-purpose proxy, unlike `/gpu/comfy/` below. |
| `GET /gpu/comfy/*` | Raw, unrestricted reverse proxy to ComfyUI's entire local web UI (including its own WebSocket for live queue/progress) -- reached only by `cmd/admin`'s own admin-gated `/admin/comfy/` (never directly by a browser, and never by `cmd/search`), for manually inspecting or debugging a workflow. |
| `GET /healthz` | Bare liveness check, unauthenticated. |

### The embedded text-to-video workflow template

`cmd/gpu-control/ltx_t2v_workflow.json` is ComfyUI's own bundled "Text to
Video (LTX-2.5)" template, already flattened into ComfyUI's executable
API prompt format (node id -> `{class_type, inputs}`) -- picked because
its baked-in model filenames (`ltx-2.5-22b-distilled-transformer-comfy-
int8-convrot.safetensors`, the matching text encoders/VAEs) exactly match
what's actually installed on `gpu.mo-sys.de`'s ComfyUI. The as-shipped
template is a deeply nested subgraph (40+ primitive nodes bundled behind
one custom node), which ComfyUI's own frontend alone knows how to expand
into that flat, executable shape (via its `app.graphToPrompt()`) --
hand-converting it risks a subtly wrong graph that silently produces
nothing, so it was extracted by driving a real, running ComfyUI instance
with a headless Chromium session over the Chrome DevTools Protocol
(`Page.navigate` to ComfyUI's own UI, `Runtime.evaluate` to call
`app.loadGraphData()` then `app.graphToPrompt()`, same raw-CDP-WebSocket
technique as this repo's own screenshot recipe -- see the root
`CLAUDE.md`) rather than reverse-engineered by hand.

`cmd/gpu-control/generate.go` overrides seven things in that fixed graph
per request: the positive-prompt node's text (node `405:376`), one
`RandomNoise` node's seed (node `405:339`, the one the template itself
marks `randomize`), the `ResolutionSelector` node's aspect ratio and
megapixels (node `409` -- aspect ratio is one of the exact 8 enum values
ComfyUI's own `GET /object_info/ResolutionSelector` reports; megapixels
is clamped to `minMegapixels`-`maxMegapixels`, that same node's own real
0.1-16.0 range -- an earlier, narrower range here was invented without
ever testing where video generation actually degrades, and got corrected
after being called out as such), the `Duration` `PrimitiveInt` node's
value in seconds (node `405:362`, only a lower bound of
`minDurationSeconds` -- no upper bound; a longer clip just costs more
time/VRAM, which is the caller's tradeoff to make, not a limit for this
file to guess at), the negative-prompt
`CLIPTextEncode` node's text (node `405:373`, left at the template's own
fixed text when not given), and the "Enable Prompt Enhance"
`PrimitiveBoolean` node (node `405:383`, gating a real switch node
already in the graph between the raw prompt and an LLM-rewritten version
of it) -- every other parameter (sampler, the upscale/refinement pass) is
whatever the template's own defaults are. If ComfyUI's installed models or this
template ever change, re-extract it the same way: tunnel to ComfyUI's UI
(`ssh -L 18188:127.0.0.1:8188 root@gpu.mo-sys.de`), drive a headless
Chromium against it to load the matching template file (found under
ComfyUI's own `comfyui_workflow_templates_json` package,
`video_ltx2_5_t2v.json` as of this writing) and call `app.graphToPrompt()`,
then update the node-id constants in `generate.go` if the resulting
graph's node ids happen to change. If the aspect-ratio enum itself ever
changes, re-confirm it live via
`curl http://127.0.0.1:8188/object_info/ResolutionSelector` (tunneled the
same way) and update `visionAspectRatios` in both `cmd/gpu-control/
generate.go` and `internal/adapters/restapi/vision_mode.go` (the latter
deliberately duplicates the whitelist rather than importing this binary's
own package -- see that file's own doc comment for why).

## Chat model switching

Optional. With `GPU_CONTROL_DEFAULT_CHAT_MODEL` (the id served by
`vllm-chat.service`) and `GPU_CONTROL_CHAT_MODELS` (`id=unit.service,...`)
set, an administrator can activate a different chat model on searchengine's
Chat Settings page (`PUT /admin/api/chat-active-model`, run by `cmd/admin`)
and the GPU host reloads the backend to match. Users never choose a model:
there is one active chat model for the whole instance. Both unset: nothing changes. The registry
is `[default -> vllm-chat.service] + GPU_CONTROL_CHAT_MODELS`; the first
entry is the fallback selection.

searchengine's admin server (`cmd/admin`) seeds a chat-model row for each
of the three units this package ships, once, on its first start against an
empty chat-model list: `Youssofal/Qwen3.6-27B-Abliterated-Heretic-Uncensored-GGUF`
(`llama-chat.service`), `huihui-ai/Huihui-Qwen3.6-27B-abliterated`
(`vllm-chat-huihui.service`) and
`Youssofal/Qwen3.6-27B-Abliterated-Heretic-Uncensored-BF16`
(`vllm-chat-heretic.service`). The ids in `GPU_CONTROL_CHAT_MODELS` must be
exactly those upstream ids (`internal/adapters/sqlrepo/default_chat_models.go`
holds the seed; a test pins it to this package's units and the
`gpu-control.env` example), and all three units, their registry entries and the
model weights must exist on this host before switching to a seeded model
works -- otherwise the switch fails and the previous model stays active. An
operator who does not run them disables the rows in Chat settings.

**One backend at a time**, enforced four ways: gpu-control stops the old
unit and waits for the stop before starting the new one; every switch into
chat (including vision->chat and recovery below) first stops *every other*
registered chat unit, so a leftover backend can never run beside the new
one; searchengine runs at most one admin-initiated switch at a time (and
gpu-control itself answers `409` to a second target while one is in flight); and
`llama-chat.service`, `vllm-chat-huihui.service` and
`vllm-chat-heretic.service` carry `Conflicts=` naming every other chat unit
(each of the three conflicts with the other two and with
`vllm-chat.service`), so systemd itself stops the others; two custom units
beyond the shipped ones have no such pairing and rely on the first two.
`vllm-chat.service` is host-local and not shipped by this repo, so the
mirror-image `Conflicts=` lives in a shipped drop-in, see "Single-instance
drop-in" below.

**Recovery from `unknown`:** after a failed rollback, or a gpu-control
restart between "old unit stopped" and "new unit up", the mode is
`unknown`. `POST /gpu/api/chat-model` then always starts a full chat mode
switch to the requested id -- even when it equals the current selection --
stopping ComfyUI and every other chat unit before starting that id's unit.
searchengine's chat path triggers this itself, non-blocking: the turn
that finds the host serving a different model than the active one starts
the reload and is answered 503 `gpu_mode_unavailable` straight away, so chat
heals without an operator. Vision stays with the mode switcher.

**Errors:** `POST /gpu/api/chat-model` answers an id outside the registry
with 400 and `"code":"unknown_chat_model"`; searchengine treats that as
"not a GPU-host model": the admin's activation completes without a reload
and chat turns send the model as is, so admin-listed external models keep
working. `GET /gpu/api/chat-model`
answers 404 when no registry is configured; searchengine treats that as
"switching unsupported" (no-op), not an error.

Switching: stop old unit, start new unit, wait for
`GPU_CONTROL_VLLM_READY_URL` (with the bearer key), record and persist
the new selection. A llama.cpp load takes about 30-60 s; a cold bf16 load
of a 27B bf16 vLLM model (Huihui, measured; the Heretic BF16 model is
about the same size) about 3-4 minutes. **Timeout:** the whole
switch (and, separately, a rollback) is bounded by
`GPU_CONTROL_SWITCH_TIMEOUT_SECONDS` (default 300). Set it to 600 or more
before switching to a heavy model, or the load is cut off just before it
would have finished. **Fail fast:** if the new unit is `failed` or `inactive`
on two consecutive readiness polls (2 s apart) after a 10 s grace
period (a crashed vLLM; `deactivating`/`activating` count as alive, so an
auto-restarting unit is never aborted), gpu-control stops waiting and rolls back at once
instead of burning the full timeout. **Rollback:** if
the stop, start or readiness fails (within the switch timeout), gpu-control
stops the new unit, restarts the old one and waits for it again; on
success `mode` is `chat`, the old model stays selected, nothing is
persisted and `detail` reads "switch to X failed: ...; restored Y". If
the rollback fails too, `mode` is `unknown` and `detail` carries both
errors.

**State file** (`GPU_CONTROL_STATE_FILE`, default
`/var/lib/searchengine-gpu-control/state.json`, `{"chat_model":"<id>"}`,
mode `0600`, written atomically; `StateDirectory=` in the unit makes that
directory writable despite `ProtectSystem=strict`). It makes Vision->chat
switches and restarts bring back the *selected* model's unit, not always
`vllm-chat.service`. At startup an already-running chat unit wins over the
file; an unreadable/invalid file or an id no longer in the registry falls
back to the default (logged, never fatal). A failed save is reported in
`detail` but does not fail the switch. Vision mode stops *every*
registered chat unit.

### Register a new chat model on the host

1. Put the GGUF in `/opt/models/`.
2. Install a llama.cpp unit: the packaged `llama-chat.service` (installed
   to `/lib/systemd/system/` but never enabled) is preconfigured for
   `Youssofal/Qwen3.6-27B-Abliterated-Heretic-Uncensored-GGUF`; for another
   GGUF copy it to a new name and adjust, or override `LLAMA_BIND_ADDR`,
   `LLAMA_MODEL_FILE`, `LLAMA_MODEL_ALIAS` by setting the variables in
   `/etc/vllm/chat.env` (its `EnvironmentFile=` settings win over the
   unit's `Environment=` defaults regardless of order). `LLAMA_BIND_ADDR` defaults to `10.7.226.30`;
   verify it equals the address `vllm-chat.service` listens on `:8001`
   (`ip a`). The key is shared: the unit copies `VLLM_API_KEY` from
   `/etc/vllm/chat.env` into `LLAMA_API_KEY` inside its own `sh -c`
   environment and hands it to docker with a value-less `-e LLAMA_API_KEY`,
   so the key never shows up in `ps`/`/proc/<pid>/cmdline` or `docker
   inspect`'s command line. The container also runs with
   `--security-opt no-new-privileges --cap-drop ALL --read-only --tmpfs
   /tmp` (not yet verified against the real host; if llama.cpp fails to
   start, relax those flags in the unit). Then `systemctl daemon-reload`.
3. In `/etc/searchengine/gpu-control.env` set
   `GPU_CONTROL_DEFAULT_CHAT_MODEL=<vllm served model name>` and add
   `<alias>=llama-chat.service` to `GPU_CONTROL_CHAT_MODELS`. Ids must equal
   the served name (vLLM) or `--alias` (llama.cpp).
4. `systemctl restart searchengine-gpu-control`.
5. In searchengine's admin Chat page add the model to the chat-model list
   with **Model == the alias**.

### Match the searchengine context budget to the unit's context length

Each chat model row in searchengine's admin Chat Settings carries its own
**Max context tokens** (the budget of conversation sent per turn). Keep it at
or below what the unit really serves with, less the 25% reply reserve the
admin page's auto-detect applies: `llama-chat.service` serves `-c 32768` and
`vllm-chat-huihui.service` and `vllm-chat-heretic.service` serve
`--max-model-len 32768`, so all three packaged models are seeded with 24576
(32768 x 0.75; a test pins the seeds to these numbers). If you change
`-c` / `--max-model-len` in a unit (or register another model), change that model's Max context tokens to match -- 0
("auto-detect on save") only works while the backend serves that exact model
at that moment, and otherwise stores 0, which means no trimming and lets an
over-long conversation reach the backend. The same per-model page also holds
the completion timeout, an extra system prompt and the sampling
defaults; none of those need a unit change or a reload.

### The Huihui vLLM unit (`vllm-chat-huihui.service`)

The package also ships `vllm-chat-huihui.service`, a second vLLM unit for
the safetensors model `huihui-ai/Huihui-Qwen3.6-27B-abliterated`
(Apache-2.0, bf16, ~55 GB, architecture `Qwen3_5ForConditionalGeneration`)
on the same `:8001`, never enabled. Verified live on `gpu.mo-sys.de`
through gpu-control's chat-model switch: completion, native `tool_calls`
and parsed reasoning all work. One-time setup:

1. Pre-download the weights as the user the unit's vLLM reads its cache
   from: `hf download huihui-ai/Huihui-Qwen3.6-27B-abliterated`. The unit
   does not download; with `TimeoutStartSec=1800` a missing model would
   otherwise sit fetching ~55 GB inside the switch window.
2. Check the bind address with `ip a`. The unit binds
   `${VLLM_BIND_ADDR}` (default `10.7.226.30`, this host's private-LAN
   address). It must equal the address `vllm-chat.service` listens on
   `:8001`, and `GPU_CONTROL_VLLM_READY_URL` (default
   `http://10.7.226.30:8001/v1/models`) must use the same host. Override
   with `VLLM_BIND_ADDR=...` in `/etc/vllm/chat.env`: that file is the
   unit's `EnvironmentFile=`, and systemd lets `EnvironmentFile=` settings
   override `Environment=` lines regardless of order, so a variable there
   always wins over the unit's default (and over an `Environment=` line in
   a drop-in); a stale `VLLM_BIND_ADDR` left in that shared file silently
   wins too.
3. Register it in `/etc/searchengine/gpu-control.env`:
   `GPU_CONTROL_CHAT_MODELS=huihui-ai/Huihui-Qwen3.6-27B-abliterated=vllm-chat-huihui.service`
   (comma-separate it from other entries; the full three-model list is in
   `gpu-control.env`), and raise
   `GPU_CONTROL_SWITCH_TIMEOUT_SECONDS` to `600`.
4. `systemctl daemon-reload && systemctl restart searchengine-gpu-control`.
5. In searchengine's admin Chat page add a model row with **Model ==
   `huihui-ai/Huihui-Qwen3.6-27B-abliterated`** (the unit's
   `--served-model-name`).

Why the flags: `--max-num-seqs 64` is **required**. This hybrid
Gated-DeltaNet architecture otherwise fails under vLLM 0.35 with
`max_num_seqs (1024) exceeds available Mamba cache blocks (884)`.
`--language-model-only` skips the vision tower; `--enable-auto-tool-choice
--tool-call-parser qwen3_coder` gives native `tool_calls`, and
`--reasoning-parser qwen3` splits reasoning out of the content.
`--gpu-memory-utilization 0.7` leaves room beside `vllm-embed.service`
(0.2). The key is shared: vLLM reads `VLLM_API_KEY` from
`/etc/vllm/chat.env` (the unit's `EnvironmentFile`).

### The Heretic BF16 vLLM unit (`vllm-chat-heretic.service`)

The package also ships `vllm-chat-heretic.service`, a third vLLM unit for
the safetensors model
`Youssofal/Qwen3.6-27B-Abliterated-Heretic-Uncensored-BF16` (bf16, ~54.7 GB,
architecture `Qwen3_5ForConditionalGeneration`, the same as the Huihui
model; its chat template takes `enable_thinking`) on the same `:8001`,
never enabled. It is a copy of the Huihui unit with only the model changed,
so every flag and the reasoning behind it are the same (see the Huihui
section above). It has not yet been verified live on the GPU host.
This is the vLLM counterpart of the GGUF Heretic model that
`llama-chat.service` serves through llama.cpp; both stay available. One-time
setup is the Huihui unit's, with these substitutions:

1. `hf download Youssofal/Qwen3.6-27B-Abliterated-Heretic-Uncensored-BF16`.
2. Bind address: unchanged (`${VLLM_BIND_ADDR}`, see the Huihui steps).
3. `GPU_CONTROL_CHAT_MODELS` entry:
   `Youssofal/Qwen3.6-27B-Abliterated-Heretic-Uncensored-BF16=vllm-chat-heretic.service`
   (the full three-model list is in `gpu-control.env`);
   `GPU_CONTROL_SWITCH_TIMEOUT_SECONDS` of `600`.
4. `systemctl daemon-reload && systemctl restart searchengine-gpu-control`.
5. Admin Chat page: a model row with **Model ==
   `Youssofal/Qwen3.6-27B-Abliterated-Heretic-Uncensored-BF16`**.

### Single-instance drop-in (`vllm-chat.service.d/conflicts.conf`)

`vllm-chat.service` is host-local, so this repo cannot edit it. The
package installs a drop-in to
`/lib/systemd/system/vllm-chat.service.d/conflicts.conf`
(`Conflicts=llama-chat.service vllm-chat-huihui.service vllm-chat-heretic.service`). That path is
right even though the base unit lives elsewhere (typically
`/etc/systemd/system/`): systemd merges `<unit>.d/*.conf` drop-ins from
every unit search directory by unit name, the vendor directory
`/lib/systemd/system` is where this package already puts its units, and
files there are package-owned (removed on upgrade/purge, never confused
with the operator's own `/etc` edits, which still take priority). After
install run `systemctl daemon-reload` (postinst does) and confirm with
`systemctl show vllm-chat.service -p Conflicts`. Without the drop-in the
shipped units still stop `vllm-chat.service` when they start, and
gpu-control stops every other registered unit itself; the drop-in only
makes a manual `systemctl start vllm-chat` stop the alternatives too.

Readiness reuses `GPU_CONTROL_VLLM_READY_URL` (`/v1/models`). llama.cpp
serves it, but only `/health` is confirmed unauthenticated; if readiness
never succeeds against llama.cpp, point the URL at `.../health`.

## Install

1. Build/obtain `searchengine-gpu-control_<version>_amd64.deb` (see the
   root `Makefile`'s `deb-gpu-control` target, or a GitHub Release asset).
2. `dpkg -i searchengine-gpu-control_<version>_amd64.deb` on
   `gpu.mo-sys.de`.
3. Edit `/etc/searchengine/gpu-control.env` (mode `0600`, root-owned) --
   at minimum, set `GPU_CONTROL_TOKEN` (`openssl rand -hex 32`). The
   service will crash-loop under systemd until this is set; that's
   expected, not a bug.
4. `systemctl restart searchengine-gpu-control` once the token is set.
5. Enter the **same** token value into searchengine's own admin UI
   (Chat -> Settings -> "GPU mode (Vision)" -> Control endpoint token),
   along with Control endpoint URL = `http://10.7.226.30:8002` (this
   host's private-LAN address).

postinst enables and attempts to start the service automatically, same as
every other unit this repo ships -- step 3-4 above is only needed because,
unlike the other services, this one has no safe zero-config default.

## Firewall

**No change needed to `packaging/firewall/gpu-mo-sys-de.sh`.** This
service binds `10.7.226.30:8002` explicitly (never `0.0.0.0`), and that
script's existing ruleset already accepts the whole `10.7.226.0/24`
private subnet unconditionally -- see `CLAUDE.md`'s "Keep firewall rules
in sync" section, whose own trigger is a *public*-interface bind-address
change, which this isn't.

## Env vars

See `gpu-control.env`'s own inline comments for the full list
(`GPU_CONTROL_TOKEN`, `GPU_CONTROL_LISTEN_ADDR`,
`GPU_CONTROL_SWITCH_TIMEOUT_SECONDS` (raise to ~600 for heavy models),
`GPU_CONTROL_COMFY_READY_URL`, `GPU_CONTROL_VLLM_READY_URL`,
`GPU_CONTROL_VLLM_API_KEY`, `GPU_CONTROL_DEFAULT_CHAT_MODEL`,
`GPU_CONTROL_CHAT_MODELS`, `GPU_CONTROL_STATE_FILE`) -- also documented in
`docs/manual/environment-variables.md`.

# Chat Settings

[← Manual home](README.md)

*`/admin/chat/settings`*

Configures every chat model an administrator can switch the instance to -- each one a fully independent row with its own connection (base URL/API key), web-search behavior, system prompt, default agent, context budget, completion timeout, thinking switch and sampling defaults. There is no separate "chat endpoint" singleton any more: every model, including the one used by default, is an ordinary row in the Models table below. This instance's own crawled index can still be blended into chat's web-search results, by adding it as a SearXNG engine (see packaging/searxng-engine/README.md) rather than via any separate setting on this page. The page is laid out top to bottom as: Active model (the one Model dropdown), Models (the table with each model's own full settings), Context budget (a chart only; the budget itself is set per model in Models), then Image understanding, Audio and GPU mode (Vision), each with its own Save button. Found under Chat -> Settings in the admin sidebar.

![Chat Settings](images/chat-settings.png)

## Active model

The one chat model every user talks to, chosen with the Model dropdown. There is no per-user or per-chat choice anywhere: the chat page has no model picker, and a model named in a chat request is ignored. Only an administrator changes it, here. Picking another entry does nothing until you press Apply next to it.

| Field | Meaning |
|---|---|
| Model | A dropdown listing every **enabled** row of the Models table below, in position order; the row currently flagged Default is labeled "<name> (default)". |
| Apply | Makes the chosen model the active one. Picking what is already active just answers "Already active". |
| Status line | What is active (and, with GPU mode on, which model the GPU host reports it serves), or "Switching to ..." with the GPU host's progress text while a switch runs. The page checks every 2 seconds while a switch is running; the dropdown and Apply are disabled until it ends. |
| Error line | "Last switch failed: ..." after a switch that did not complete, until the next switch starts. |

Apply acts at once; there is no separate page-level save button for it.

> **Worth knowing (Active model):**
> - **Apply starts the reload at once.** With GPU mode (Vision) enabled and gpu-control's chat-model registry configured, clicking Apply makes the GPU host stop the running chat backend and start the matching one (only ever one chat backend at a time). It runs in the background, so closing or reloading this page does not interrupt it; reopen the page to watch it.
> - **Chat is unavailable meanwhile.** For roughly 3-4 minutes for a 27B bf16 vLLM model, `/chat` answers 503 `gpu_mode_unavailable` for every user, and the chat page shows "The chat model is being switched by an administrator; this takes about a minute. Try again shortly." Turns are refused, not queued.
> - **The new model is stored only after the reload succeeded.** If gpu-control fails or rolls back (it restores the previous backend), the previous model stays active and the Error line shows why. Nothing is half-applied.
> - **A switch already running** (started from another tab, or by another admin) makes Apply fail with a 409 message; the page resyncs and shows the running switch. A switch marker left behind by a crash expires after 30 minutes.
> - **No reload needed.** With GPU mode disabled, gpu-control without a registry, a model gpu-control does not know (an external endpoint's model), or the GPU in Vision mode (the selection is recorded and loaded when it switches back to Chat), Apply completes immediately without a reload.
> - **Self-healing.** If the GPU host ends up serving a different model than the active one (for example after a manual change on the host), the next chat turn starts the reload itself and is answered with the same "being switched" 503 first.
> - The active row cannot be deleted, disabled or re-pointed to a different Model id while it is active (see Models below), so chat does not silently fall back; if its row is gone anyway (for example removed straight in the database), chat uses whichever row is flagged Default for that turn.
> - An id persisted from before this page's rows absorbed the old singleton chat endpoint (an empty active-model id) keeps resolving to whichever row is flagged Default -- it is never offered as a selectable choice here, but it still renders sensibly if somehow still stored.

## Models

Every chat model an administrator can activate with the Model dropdown above. Each row is a complete, independent configuration: its own connection, web search, system prompt, default agent, context budget, completion timeout, thinking switch and sampling -- nothing is shared between rows (there is no more shared singleton endpoint behind them). Exactly one row is always flagged **Default**: the model used whenever the active-model id is empty or no longer resolves to an enabled row. There is no separate "Default model id" field and no unlisted always-first entry -- the Default row is an ordinary row like any other, just marked.

The table has one line per model: name, model id, enabled, default, context, timeout, thinking, position, and an actions column. The context column shows the model's budget, or "0 = no trimming"; the timeout column shows the seconds, or "default" (the built-in 600s); the thinking column shows "No" or "Supported, on by default" (thinking defaults on for every user whenever a model supports it -- no separate per-model override). The Default column says "Default" for the row that is; every other row gets a "Make default" button, which atomically promotes that row and demotes whichever one previously held it -- there is never a moment with zero or two default rows. The edit icon at the end of a line expands that model's full detail form directly under its line (one open at a time; click the icon again or Cancel to close it); Save in the detail form persists every field shown there in one request.

Each row's fields:

| Field | Meaning |
|---|---|
| Display name | Label shown in the Model dropdown above. Required, up to 100 characters. Also used to mint the row's id. |
| Model id | Sent verbatim as the request's `model` field to this row's own endpoint while it is active. Required, up to 200 characters, and unique across the list (case-sensitive); a duplicate is rejected. Must be a name the backend actually serves. Can't be changed while the row is active. |
| Enabled | Only enabled rows appear in the Model dropdown, and only enabled rows can be activated. Disabling a row hides it without losing its settings. The checkbox in the table saves immediately (with every other field of the row unchanged). Disabling the active or the Default row is refused. |
| Default | "Default" for the one row currently flagged so; "Make default" for every other row (see above). The Default row can't be deleted or disabled until another row is made the default first. |
| Position | Ascending sort order in the Model dropdown; ties sort by display name. |
| Base URL | This row's own OpenAI-compatible chat-completions API root, e.g. `http://localhost:8000/v1`; the server posts to `<base_url>/chat/completions`, so paste the root, not the full path. Left blank is allowed -- a row can be created before its connection is configured. |
| API key | Sent as an `Authorization: Bearer` header, optional for a local unauthenticated server; the field is always blank on load even when a key is stored (never echoed back), so leaving it blank on save keeps the existing key. "Remove the stored API key" actually clears it -- disabled until a key is on file, and the only way back to "no key." |
| Search the web | This row's own default for whether its chat turns can search the web; a visitor can flip it per question with the chat page's own Web toggle while this row is active. It no longer decides which MCP servers are active -- every enabled, in-scope server's tools are always offered (a signed-in chat turns an individual tool on or off for itself instead, see [Search & Chat](search-chat.md)'s "Tools: per-tool enable and network access"). What it still does: it tells every active "stdio" MCP server's process whether the toggle is on this turn, and the model still decides whether to actually call `web_search` or `web_fetch`. When Web is off for a turn (this row's own default, or the visitor's own toggle), the server also appends a fixed, built-in system message as the last system message of that turn: the model must not access the internet in any way, with tools or with code, and must refuse a request to work around that (the one exception is installing the dependencies, pip or Go modules, that sandboxed code needs). This message is not editable, a user cannot lift it, sub-agent runs inherit it, and it counts toward the global prompt in the Context budget below. The instruction alone does not block anything, so the code sandbox also enforces it: with Web off, a sandbox started with `-network` runs the code with no network and uses the network only to install the packages the model lists (see [MCP servers](mcp-servers.md)). |
| SearXNG base URL | Your self-hosted instance's base URL, e.g. `http://127.0.0.1:8888`; passed to every active MCP server process while this row is active, so it must be reachable from wherever those run, not just your browser. |
| Web search result count | Caps how many results `web_search` returns per call while this row is active; 0 means no cap. Keep it generous (50 is the suggested starting point) -- too small a cap can leave the model with only a couple of same-domain results, and nothing to fall back to if that domain blocks fetching. |
| System prompt | Injected as a leading system-role message ahead of the conversation whenever this row serves a turn, before any MCP server's own Prompt so it takes precedence, and before System prompt addition below. Invisible in the chat UI. Always preserved when trimming for the context budget, never dropped. Up to 20000 characters. |
| Default agent | Selects an agent (Chat -> Agents) that specializes every conversation served by this row by default; a visitor can override the choice per question. "(none)" means no specialization -- only this row's own System prompt applies. The list includes every agent, even ones not yet enabled, so you can line one up ahead of turning it on. |
| Max context tokens | This row's context budget: how much conversation (leading prompts plus message history, estimated by character count) is sent per turn; older messages drop first, the most recent message is always kept. **0 = auto-detect on save**: the server asks this row's own backend's `/models` listing for its exact model id and stores 75% of its advertised max length (25% is reserved for the reply). Auto-detect only works while the backend is serving this model (a GPU host serves one model at a time) and while this row's own Base URL/API key are configured and reachable; otherwise the save still succeeds and stores 0, which means no trimming. Type an explicit number for a tighter cap, or to set the budget of a model that is not loaded right now. Must not be negative. |
| Completion timeout (s) | How long a single completion call to this model may take before it is given up on; one chat turn can make several calls in a row (the tool-calling follow-up loop, plus retries recovering from a model that emits a tool call as literal text instead of a real one), each bounded independently, not a shared budget for the turn. **0 = the built-in default (600s, 10 minutes)**; at most 1800. A whole chat turn is additionally capped at 10 minutes on the server, whatever this is set to, so with the default a single slow call can use the whole turn (a turn no longer holds a browser connection open, so nginx's `proxy_read_timeout` does not bound it). |
| Supports thinking switch | Tick when this model's chat template understands the `enable_thinking` switch (Qwen3-style reasoning models do). Then the chat page shows a per-chat **Thinking** toggle while this row is active, on by default for every user (no separate per-model setting for that), and every request to this model carries `chat_template_kwargs: {"enable_thinking": true/false}` at the top level of the chat-completions body (vLLM reads it natively). Leave it unticked for a model without such a switch: nothing is sent, the toggle stays hidden, and a thinking value in a chat request is ignored. When the backend returns the model's reasoning (`reasoning_content`, or `reasoning` on newer vLLM, in the response message), the chat page shows it as a folded, display-only **Thinking** block that is never sent back as context (see [Search & Chat](search-chat.md)). |
| System prompt addition | Optional text appended as a second system message right after this row's own System prompt above, whenever this model is active. Empty = none. Up to 20000 characters. Counted into the "Global prompt" share of the token usage and never trimmed. |
| Sampling (blank = backend default) | Four optional values, each sent with every completion request only when set: **Temperature** (0 to 2), **Top-p** (greater than 0, at most 1), **Top-k** (0 or more; sent as `top_k`), **Max output tokens** (1 or more; sent as `max_tokens` -- reasoning models spend thinking tokens against this limit, so too low a value can cut an answer off). These are the model's **defaults**: a chat may override each of them from the chat page's Sampling panel (see [Search & Chat](search-chat.md)), and Max output tokens, when set, is also the most a chat may ask for (a larger per-chat value is rejected on the page and clamped by the server). A blank field means "not set": it is left out of the request and the backend's own default applies. That is not the same as 0: a Temperature or Top-k of 0 is a real, explicit value and is sent as 0. |

Add a row with the "Add model" form below the table (Display name, Model id, Position as top-level fields); its collapsed **Advanced** section holds every other field above (connection, web search, system prompt, default agent, context, timeout, thinking, system prompt addition and sampling -- defaults blank/0/off). The edit icon and Delete icon in a table row act on that row. Saving a row sends all of its fields, so nothing the form does not show is reset. Errors (empty or oversize field, duplicate Model id, a value outside the ranges above) appear inline next to the form or in the detail form.

> **Worth knowing (Models):**
> - **Two models are seeded on a fresh install.** The first time `cmd/admin` starts against a database whose Models list is completely empty, it adds two enabled rows -- the two models the `searchengine-gpu-control` package ships units for: **Qwen3.6 27B Heretic (vLLM)** (Model id `Youssofal/Qwen3.6-27B-Abliterated-Heretic-Uncensored-BF16`, bf16 safetensors, served by `vllm-chat-heretic.service`, position 10, flagged **Default**) and **Huihui Qwen3.6 27B (vLLM)** (Model id `huihui-ai/Huihui-Qwen3.6-27B-abliterated`, served by `vllm-chat-huihui.service`, position 20). Both are seeded with Max context tokens **24576** (75% of the 32768 context their units serve with, `--max-model-len 32768`), timeout 0 (default) and no sampling or system prompt addition. Both support the thinking switch: Heretic starts with it off, Huihui with it on. The budget is explicit because seeding does not probe the backend (a 0 would persist as "no trimming"). A seeded row is an ordinary row: edit, disable, delete or re-point Default to any of them freely, and the change sticks across restarts because seeding only ever fires on a completely empty list. It runs again only if you delete every row and then restart `cmd/admin`. Seeding only creates the rows: activating one still needs the matching unit, `GPU_CONTROL_CHAT_MODELS` entry and model download on the GPU host (see "Registering a model on the GPU host" below), otherwise Apply fails with the gpu-control error and the previous model stays active. Disable the rows you do not run so they are not offered.
> - **An instance upgraded from before this page's rows absorbed the connection settings** had those settings on a separate singleton "chat endpoint" record; upgrading promotes it automatically into a new row (named "Default (<its model id>)"), flagged Default, with every one of its old settings carried over unchanged, and drops the old record. Any instance-wide active-model choice that pointed at "the endpoint's own default" keeps resolving to this new row.
> - **Match the budget to the model's real context length.** The context budget should be at most the context the backend actually serves with: the `--max-model-len` value in the GPU host's unit, less the 25% reply reserve that auto-detect applies. A budget larger than that makes requests fail upstream instead of being trimmed.
> - **Edits apply on the next chat turn.** The settings are read per turn from the database for the active model, so changing them needs no reload and no Apply; only a different Model id on the active row triggers a backend reload (and that is refused while the row is active).
> - Users never see this list or these values. It only feeds the Model dropdown in Active model above (the public chat reply carries just the token usage donut's numbers, including the active model's budget). The chat page's own options endpoint (`GET /chat/options`) exposes only what a chat may tune -- whether the active model has a thinking switch and its default, and the sampling defaults, ranges and Max output tokens ceiling -- never the model's name, upstream id or its connection.
> - **The active row is protected.** Deleting the active row (or the one a running switch is moving to), disabling it, or changing its Model id is refused with a 409 ("chat model is the active model; activate another first"). Activate another model first. Renaming it, changing its position and editing its connection, web search, system prompt, agent, context budget, timeout, system prompt addition and sampling stay allowed.
> - **The Default row is protected the same way.** Deleting it or disabling it is refused with a 409 ("chat model is the default model; make another model the default first"). Make another row the default first.
> - If the active id is no longer an enabled row (removed straight in the database), chat uses the Default row for that turn, with all of its own values (connection, budget, timeout, sampling).
> - Adding a model whose backend has not loaded it makes that activation fail when you apply it (the previous model stays active), not when you save the row.

### Registering a model on the GPU host (reloadable models)

Chat is served by vLLM only. Every reloadable model is a vLLM unit on the GPU host; the package ships two (below). For another model, copy one of them to a new unit name and adjust the model and flags, then:

1. Download the weights on the GPU host (`hf download <model id>`); the unit does not download.
2. Verify the bind address with `ip a`: the unit binds `${VLLM_BIND_ADDR}` and it must equal the address `vllm-chat.service` listens on. The unit reuses `VLLM_API_KEY` from `/etc/vllm/chat.env`, so the existing API key keeps working. Then `systemctl daemon-reload`.
3. In `/etc/searchengine/gpu-control.env` set `GPU_CONTROL_DEFAULT_CHAT_MODEL` to the vLLM served model name and add `<served model name>=<unit>.service` to `GPU_CONTROL_CHAT_MODELS`; then `systemctl restart searchengine-gpu-control`. See [Environment variables](environment-variables.md).
4. Add a row above with Model id equal to the served model name, then activate it with the Model dropdown.

#### Example: the Huihui 27B vLLM model

The package also ships `vllm-chat-huihui.service` (safetensors, bf16, ~55 GB, Apache-2.0), served by vLLM on the same `:8001`. One-time host setup, in this order:

1. `hf download huihui-ai/Huihui-Qwen3.6-27B-abliterated` on the GPU host (the unit does not download).
2. Verify the bind address with `ip a`: the unit binds `${VLLM_BIND_ADDR}`, default `10.7.226.30`, and it must equal the address `vllm-chat.service` listens on. Override with `VLLM_BIND_ADDR=...` in `/etc/vllm/chat.env` (a variable set there wins over the unit's own default), and make `GPU_CONTROL_VLLM_READY_URL` in `/etc/searchengine/gpu-control.env` use the same host (e.g. `http://10.7.226.30:8001/v1/models`) when it differs from the built-in default, or the switch times out.
3. In `/etc/searchengine/gpu-control.env` add `huihui-ai/Huihui-Qwen3.6-27B-abliterated=vllm-chat-huihui.service` to `GPU_CONTROL_CHAT_MODELS` and set `GPU_CONTROL_SWITCH_TIMEOUT_SECONDS=600` (a cold load takes roughly 3-4 minutes, over the 300 second default window); then `systemctl daemon-reload && systemctl restart searchengine-gpu-control`.
4. Add a model row above with **Model** = `huihui-ai/Huihui-Qwen3.6-27B-abliterated` (equal to the unit's `--served-model-name`) and a label such as `Huihui Qwen3.6 27B (abliterated)`, then activate it with the Model dropdown.

#### Example: the Heretic 27B bf16 vLLM model

The package also ships `vllm-chat-heretic.service` for `Youssofal/Qwen3.6-27B-Abliterated-Heretic-Uncensored-BF16` (safetensors, bf16, about 55 GB, same architecture and flags as the Huihui unit), served by vLLM on the same `:8001`. Setup is the Huihui procedure with the Heretic names:

1. `hf download Youssofal/Qwen3.6-27B-Abliterated-Heretic-Uncensored-BF16` on the GPU host (the unit does not download).
2. Verify the bind address as in the Huihui steps (`VLLM_BIND_ADDR`, `GPU_CONTROL_VLLM_READY_URL`).
3. Add `Youssofal/Qwen3.6-27B-Abliterated-Heretic-Uncensored-BF16=vllm-chat-heretic.service` to `GPU_CONTROL_CHAT_MODELS` and keep `GPU_CONTROL_SWITCH_TIMEOUT_SECONDS=600`; then `systemctl daemon-reload && systemctl restart searchengine-gpu-control`.
4. Activate the seeded **Qwen3.6 27B Heretic (vLLM)** row (or add one with **Model** = `Youssofal/Qwen3.6-27B-Abliterated-Heretic-Uncensored-BF16`, equal to the unit's `--served-model-name`).

The reload takes roughly 3-4 minutes, like Huihui. All three chat units (`vllm-chat.service`, `vllm-chat-huihui.service`, `vllm-chat-heretic.service`) carry `Conflicts=` against each other, so systemd itself keeps a single chat backend running.

For either bf16 vLLM model the Model status line shows "Switching to ..." for several minutes while the load finishes; the admin side waits for the reload for up to 25 minutes, and users' chat turns get the "being switched" 503 until it is up. If the unit crashes, gpu-control notices about 15 seconds after the start (a 10 second grace period, then two polls) and restores the previous backend instead of waiting out the timeout; the previous model then stays active and the Error line says why. The model reasons before answering (the server splits the reasoning out) and supports native tool calls.

The GPU-mode "Switch timeout" bounds a chat<->vision switch; a model reload is waited on by the admin side for at most 25 minutes (gpu-control itself keeps going for up to its own switch timeout, twice that if it has to roll back). Details: [packaging/gpu-control/README.md](https://github.com/M0WA/SE/blob/main/packaging/gpu-control/README.md).

## Context budget

This section has no field of its own: the budget is set per model, with Max context tokens in Models above (0 = auto-detect on save, a stored 0 = no trimming). The donut chart shows how the **active** model's budget currently splits: Global prompt (its own System prompt plus its System prompt addition), Active MCP server prompts, and the Remaining share left for the conversation history (left out when the active model's budget is 0). It is a live client-side preview, estimated by character count rather than exact tokenization, and follows an unsaved edit in an open detail form; it is not itself a saved value.

> **Worth knowing:**
> - Web search no longer gates whole MCP servers -- if a tool never shows up, check that chat's own Tools settings (see [Search & Chat](search-chat.md)) instead, not this page.
> - The API key field is always blank on load by design — don't mistake that for the key being lost.
> - Auto-detecting a budget (a 0 in Max context tokens) needs a row's own Base URL already filled in and reachable, and the model actually served by that backend; if the probe fails, it falls back to 0 (no trimming) rather than blocking the save.
> - Older scripts that PATCH `/admin/api/chat-models/{id}` without the newer fields reset them to 0, empty or unset: send the whole body.

## Image understanding

Configures what the mcp-vision MCP server's two tools can do with an image attached to a chat turn, or an image URL pasted into one — its own "Save vision settings" button, a separate request from Models above. Deliberately independent of every chat model row and of search's own embedding endpoints (Embeddings -> HTTP endpoints), even where Similarity search ends up pointed at the same underlying model search itself uses. Distinct from GPU mode (Vision) below, which is image/video generation, not understanding.

**Similarity search** lets the vision_similarity tool embed an image and vector-search this instance's own indexed documents with it — "reverse image search into your own index." Embedding provider picks which configured HTTP embedding endpoint (Embeddings -> HTTP endpoints) to reuse for this: its own base URL/model/API key, so there's nothing new to enter here, just a reference. Keep it pointed at the same model search itself uses (visible on the Embeddings page) — a mismatched model still runs without erroring, just produces meaningless results, since the two embedding spaces aren't comparable. Enabling a provider here never changes whether it contributes to search's own blended score, and vice versa.

**Captioning** lets the vision_caption tool describe an image (or answer a question about it) via a configured vision-language chat-completions endpoint — a different capability from Similarity (generation, not embedding/search), almost certainly a different model deployment (an embedding-only model, like the one commonly used for Similarity, cannot do this). Base URL/Model/API key work exactly like a chat model row's own connection fields above — root URL only (posted to `<base_url>/chat/completions`), API key blank-means-unchanged with its own "Remove the stored API key" checkbox. A vision-capable hosted model (e.g. [IONOS AI Model Hub](infrastructure.md#hosted-ai-instead-of-self-hosting)) is a common choice here when self-hosting a second, vision-capable model alongside the main chat models isn't worth the GPU capacity.

> **Worth knowing (Image understanding):**
> - Both tools independently report themselves unavailable to the model (not an error, just a plain "not configured" message) when their own Enabled toggle is off or unconfigured — enabling one doesn't require the other.
> - The vision MCP server has no server-wide web-search gating. With Web off, vision_similarity still works on an attached image (it only searches this instance's own index), while vision_caption (a hosted model) and any pasted image URL are refused with a message saying internet access is switched off.
> - The Image analyst agent (Chat -> Agents) is the suggested starting point for using either tool from the chat page.
> - Either tool accepts an already-attached file **or** a plain image URL the model was given (e.g. one the user pasted in chat), never both at once. A pasted URL is fetched directly by mcp-vision, guarded against SSRF the same way crawling/web_fetch are — an internal/private-network URL is always rejected.

## Audio

Configures what the mcp-audio MCP server's `transcribe` tool can do with an audio file attached to a chat turn: turn it into text with a speech-to-text model. It has its own "Save audio settings" button, a separate request from Models above (`PATCH /admin/api/chat-audio`). Deliberately independent of every chat model row, of Image understanding and of search's embedding endpoints.

**Transcription** points the transcribe tool at an OpenAI-compatible transcription endpoint. The tool posts the audio as `multipart/form-data` to `<base_url>/audio/transcriptions`.

| Field | Meaning |
|---|---|
| Enabled | Master switch for the tool. Off by default. While off, transcribe reports itself "not configured" to the model (a plain tool message, not a crash). |
| Base URL | Root URL of the endpoint, without `/audio/transcriptions`, e.g. `https://inference.de-txl.ionos.com/v1` for [IONOS AI Model Hub](infrastructure.md#hosted-ai-instead-of-self-hosting). Must be a valid http(s) URL; it is checked on save like the other endpoint URLs on this page. |
| Model | The transcription model id sent as the `model` form field, e.g. `openai/whisper-large-v3`. |
| API key | Sent as `Authorization: Bearer <key>`. Stored encrypted. Always blank on load; leaving it blank on save keeps the stored key. |
| Remove the stored API key | Tick it and save to delete the stored key (for an endpoint that needs none). A key typed in the same save wins over this checkbox. |

> **Worth knowing (Audio):**
> - Transcription needs internet access, because the model is a hosted service, so it needs Web switched on for a chat. There's no server-wide gating anymore (see [MCP servers](mcp-servers.md)): the `transcribe` tool is always offered, and it refuses the call itself with a message saying internet access is switched off whenever Web is off.
> - The audio file must be attached to the chat first (the model finds its id with list_files). Files over 25 MiB are rejected with a tool error: split or compress the recording.
> - The optional `language` argument the model passes (an ISO-639-1 code such as `de`) is a hint, not a setting on this page. Without it the model auto-detects the language.
> - The page's Save audio settings is separate from Save vision settings and from every chat model row's own save: saving one never changes the others.

## GPU mode (Vision)

A separate capability from Image understanding above: lets the public chat page's Chat/Vision/Search toggle switch the shared self-hosted GPU between its normal chat role and image/video generation (ComfyUI+LTX) — since both can't run at once on one GPU's worth of memory, switching to Vision stops the chat model until switched back. Its own "Save GPU mode settings" button, a separate request from the rest of this page.

Enabled is the master switch: while off, the Vision option is entirely absent from the public chat page's toggle and every `/vision/api/*` route returns 404, regardless of anything else here. Control endpoint URL is the GPU-side control service's (`cmd/gpu-control`) own base URL, reached over the private LAN only, e.g. `http://10.7.226.30:8002` — never a public address. Control endpoint token is sent as an `X-Internal-Token` header authenticating to that service; blank-means-unchanged with its own "Remove the stored token" checkbox, same convention as every other API key/token field on this page. Switch timeout (seconds) bounds how long a single chat↔vision switch may take before it's reported as failed — leave at 0 to use the built-in default.

An "Open ComfyUI &#8599;" link below the Save button opens ComfyUI's own full web UI directly (proxied through this same control endpoint) — useful for inspecting or debugging a workflow by hand. Available to any signed-in account, not admin-only — running a workflow there bypasses the switch-timeout/dwell/rate-limit safety the public toggle enforces, so treat it as a maintenance tool, not a regular way to generate something. The same link also appears under the public chat page's own Vision panel — see [Search & Chat](search-chat.md).

> **Worth knowing (GPU mode):**
> - This is intentionally separate from Image understanding above — that's a chat model *reading* an image; this is *generating* one/a video, and the two can be configured (and enabled) completely independently.
> - Enabling this has no effect until the GPU-side control service is deployed and reachable at Control endpoint URL — see `docs/architecture/README.md` for how `cmd/gpu-control` fits into the overall deployment.
> - Because the underlying GPU can only run one workload at a time, switching to Vision mode makes chat briefly unavailable for every user, not just the one who switched — the public chat page surfaces this plainly rather than showing a generic connection error.

---
← [Embedding endpoint detail](embedding-endpoint-detail.md) &nbsp;·&nbsp; [↑ Manual home](README.md) &nbsp;·&nbsp; [MCP Servers](mcp-servers.md) →

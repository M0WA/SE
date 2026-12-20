# Chat Settings

[← Manual home](README.md)

*`/admin/chat/settings`*

Configures the chat-completions backend powering Chat mode on the public search page, plus the system prompt, default agent, web-search behavior, and context-length budget every chat turn uses. This instance's own crawled index can also be blended into those web-search results, by adding it as a SearXNG engine (see packaging/searxng-engine/README.md) rather than via any separate setting on this page. Found under Chat -> Settings in the admin sidebar.

![Chat Settings](images/chat-settings.png)

## Chat endpoint

Enabled turns the Chat mode toggle on the public search page on or off — leave it off and visitors never see a chat option, regardless of anything else here. Base URL is the OpenAI-compatible chat-completions API root, e.g. http://localhost:8000/v1 for a self-hosted vLLM instance; the server posts to <base_url>/chat/completions, so paste the root, not the full path. Model is sent verbatim as the request's model field — it must match a name the backend actually serves. Completion timeout (seconds) bounds how long a single completion call may take before it's given up on; one chat turn can make several calls in a row (the tool-calling follow-up loop, plus retries recovering from a model that emits a tool call as literal text instead of a real one), each bounded independently by this value, not a shared budget for the whole turn — leave at 0 to use the built-in default (300s), and keep it at or below the deployment's own nginx `proxy_read_timeout`, since a call that runs longer than that gets disconnected by the proxy regardless of this setting. API key is sent as an Authorization: Bearer header, optional for a local unauthenticated server; the field is always blank on load even when a key is stored (never echoed back), so leaving it blank on save keeps the existing key. Check "Remove the stored API key" to actually clear it — disabled until a key is on file, and the only way back to "no key."

## System prompt

Injected as a system message ahead of every turn, regardless of which agent (if any) is selected. It never appears in the transcript, and it's the one piece of context never dropped when history gets trimmed to fit the token budget below. Use it for instance-wide instructions that should always apply (tone, scope, disclaimers); leave agent-specific instructions to the Agents page so they only apply when that agent is picked.

## Agent

Default agent picks one of the agents on Chat -> Agents to specialize every conversation by default; its prompt is injected after the instance-wide prompt above, and a visitor can override the choice per question. Leaving it at (none) means no specialization — only the global prompt applies. The list includes every agent, even ones not yet enabled, so you can line up a default ahead of turning one on.

## Selectable models

An allow-list of upstream model ids that users can switch between from the chat page, all served by the chat endpoint above (same Base URL and API key -- there is no per-model URL or key). The endpoint's own Model stays the default: it is what a chat uses when the user leaves the picker on its first entry, "Default (<model>)". Each row has:

| Field | Meaning |
|---|---|
| Display name | Label shown in the chat page's model picker. Required, up to 100 characters. Also used to mint the row's id. |
| Model id | Sent verbatim as the request's `model` field when a user picks this row. Required, up to 200 characters, and unique across the list (case-sensitive); a duplicate is rejected. Must be a name the backend actually serves. |
| Enabled | Only enabled rows appear in the picker, and only enabled rows are accepted by the server. Disabling a row hides it without losing its settings. |
| Position | Ascending sort order in the picker; ties sort by display name. |

Add a row with the "Add model" form below the table; Edit and Delete icons act on an existing row, and the Enabled checkbox in the table saves immediately. Errors (empty or oversize field, duplicate Model id) appear inline next to the form or table.

> **Worth knowing (Selectable models):**
> - The chat page shows the picker only when at least one row is enabled; with none, users cannot switch and the endpoint's Model is used for every chat.
> - A chat request naming a model that is unknown or disabled is rejected with HTTP 400 ("model not available") rather than silently falling back to the default. A pinned chat remembers the row id it used, so if an admin later disables that row, the chat page falls back to the default in the picker.
> - The context budget above is auto-detected for the endpoint's default Model only. It is not re-probed for a selected model, so with Max conversation length at 0 a different model's own limit is not applied -- set an explicit number if the models differ a lot in context size.
> - Models listed here must be served by the same backend as the endpoint. Adding a model the GPU host has not loaded makes that choice fail at chat time, not at save time.
> - **GPU-host model reload.** With GPU mode (Vision) enabled and gpu-control's chat-model registry configured, picking a model that is not the one currently loaded makes the GPU host stop the running chat backend and start the matching one (only ever one chat backend at a time); picking the default switches back. The reload takes roughly 30-60 seconds for a llama.cpp GGUF, longer for a large vLLM model; meanwhile `/chat` answers 503 `gpu_mode_unavailable` for every user (the chat page shows "The chat model is being switched or reloaded; this takes about a minute") and concurrent turns are refused rather than queued. The turn that triggers the reload waits up to about 280 seconds (below nginx's 300 second read timeout); a longer reload keeps running and the turn gets the same "being switched" 503. If the reload fails, gpu-control restores the previous backend and the turn gets a 503 with a `detail` text ("Switching the chat model failed: ..."). A model that is listed here but not registered in gpu-control (not a GPU-host model) is sent as is, with no reload. With GPU mode disabled, or gpu-control without a registry, no reload happens and the list is only a per-turn `model` override.

### Registering a model on the GPU host (reloadable models)

1. Put the GGUF into `/opt/models/` on the GPU host.
2. For a llama.cpp GGUF, install a unit (for a vLLM safetensors model see the Huihui example below): the `searchengine-gpu-control` package ships `llama-chat.service` (not enabled) preconfigured for `Youssofal/Qwen3.6-27B-Abliterated-Heretic-Uncensored-GGUF`. For another GGUF copy it under a new name or override `LLAMA_BIND_ADDR`, `LLAMA_MODEL_FILE`, `LLAMA_MODEL_ALIAS` in `/etc/vllm/chat.env`. It reuses `VLLM_API_KEY` as the llama.cpp key (handed to the container through its environment, not its command line), so the existing endpoint API key keeps working. Verify `LLAMA_BIND_ADDR` equals the address `vllm-chat.service` listens on (`ip a`), then `systemctl daemon-reload`.
3. In `/etc/searchengine/gpu-control.env` set `GPU_CONTROL_DEFAULT_CHAT_MODEL` to the vLLM served model name and add `<alias>=llama-chat.service` to `GPU_CONTROL_CHAT_MODELS`; then `systemctl restart searchengine-gpu-control`. See [Environment variables](environment-variables.md).
4. Add a row above with Model id equal to the alias.

#### Example: the Huihui 27B vLLM model

The package also ships `vllm-chat-huihui.service` (safetensors, bf16, ~55 GB, Apache-2.0), served by vLLM on the same `:8001`. One-time host setup, in this order:

1. `hf download huihui-ai/Huihui-Qwen3.6-27B-abliterated` on the GPU host (the unit does not download).
2. Verify the bind address with `ip a`: the unit binds `${VLLM_BIND_ADDR}`, default `10.7.226.30`, and it must equal the address `vllm-chat.service` listens on. Override with `VLLM_BIND_ADDR=...` in `/etc/vllm/chat.env` (a variable set there wins over the unit's own default), and make `GPU_CONTROL_VLLM_READY_URL` in `/etc/searchengine/gpu-control.env` use the same host (e.g. `http://10.7.226.30:8001/v1/models`) when it differs from the built-in default, or the switch times out.
3. In `/etc/searchengine/gpu-control.env` add `huihui-ai/Huihui-Qwen3.6-27B-abliterated=vllm-chat-huihui.service` to `GPU_CONTROL_CHAT_MODELS` and set `GPU_CONTROL_SWITCH_TIMEOUT_SECONDS=600` (a cold load takes roughly 3-4 minutes, over the 300 second default window); then `systemctl daemon-reload && systemctl restart searchengine-gpu-control`.
4. Add a model row above with **Model** = `huihui-ai/Huihui-Qwen3.6-27B-abliterated` (equal to the unit's `--served-model-name`) and a label such as `Huihui Qwen3.6 27B (abliterated)`.

The turn that triggers the reload waits up to about 280 seconds on the search side, so for this model it may get the "being switched" 503 while the load finishes; later turns succeed once it is up. If the unit crashes, gpu-control notices about 15 seconds after the start (a 10 second grace period, then two polls) and restores the previous backend instead of waiting out the timeout. The model reasons before answering (the server splits the reasoning out) and supports native tool calls.

The GPU-mode "Switch timeout" bounds a chat<->vision switch; a model reload is waited on for at most about 280 seconds per request on the search side (gpu-control itself keeps going for up to its own switch timeout, twice that if it has to roll back). Details: [packaging/gpu-control/README.md](https://github.com/M0WA/SE/blob/main/packaging/gpu-control/README.md).

## Web search

Search the web is the site-wide default for whether chat turns can search the web; a visitor can flip it per question with the chat page's own Web toggle. There's no separate feature toggle beyond this: turning it on makes every MCP server marked "gated by web search" (Chat -> MCP servers) available for that turn — the model still decides whether to actually call web_search or web_fetch. SearXNG base URL points at your self-hosted instance, e.g. http://127.0.0.1:8888; it's passed to every active MCP server process, so it must be reachable from wherever those run, not just your browser. Result count caps how many results web_search returns per call; 0 means no cap. Keep it generous (50 is the suggested starting point) — too small a cap can leave the model with only a couple of same-domain results, and nothing to fall back to if that domain blocks fetching; lower it only if you specifically need to keep context budget tight.

## Context budget

Max conversation length (tokens) bounds how much conversation — system prompt, active MCP servers' prompts, and message history combined — gets sent per turn, estimated by character count rather than exact tokenization. When exceeded, older messages drop first, oldest to newest; the most recent message is always kept. Leave at 0 to auto-detect: on save, the server asks the model for its advertised max context and sets the budget to 75% of that. Type an explicit number only for a tighter cap. The donut chart below is a live client-side preview of how the system prompt and MCP prompts currently split the budget — not itself a saved value.

## Saving

Save writes every field in one request — a full replace, not a per-field patch, except the API key placeholder handled specially above. After a successful save the page reloads its state, which is when a newly stored key's field goes back to blank-with-placeholder. A negative max conversation length or result count is rejected before saving; any other failure shows an error message in place of "Saved." rather than silently discarding your edits.

> **Worth knowing:**
> - Web search is a gate on MCP servers, not its own feature. If it does nothing, check that a server on Chat -> MCP servers is enabled and "gated by web search."
> - The API key field is always blank on load by design — don't mistake that for the key being lost.
> - Auto-detecting the budget needs Base URL and Model already filled in and reachable; if the probe fails, it falls back to 0 (no trimming) rather than blocking the save.

## Image understanding

Configures what the mcp-vision MCP server's two tools can do with an image attached to a chat turn, or an image URL pasted into one — its own "Save vision settings" button, a separate request from the rest of this page above. Deliberately independent of both the chat endpoint above and search's own embedding endpoints (Embeddings -> HTTP endpoints), even where Similarity search ends up pointed at the same underlying model search itself uses. Distinct from GPU mode (Vision) below, which is image/video generation, not understanding.

**Similarity search** lets the vision_similarity tool embed an image and vector-search this instance's own indexed documents with it — "reverse image search into your own index." Embedding provider picks which configured HTTP embedding endpoint (Embeddings -> HTTP endpoints) to reuse for this: its own base URL/model/API key, so there's nothing new to enter here, just a reference. Keep it pointed at the same model search itself uses (visible on the Embeddings page) — a mismatched model still runs without erroring, just produces meaningless results, since the two embedding spaces aren't comparable. Enabling a provider here never changes whether it contributes to search's own blended score, and vice versa.

**Captioning** lets the vision_caption tool describe an image (or answer a question about it) via a configured vision-language chat-completions endpoint — a different capability from Similarity (generation, not embedding/search), almost certainly a different model deployment (an embedding-only model, like the one commonly used for Similarity, cannot do this). Base URL/Model/API key work exactly like the chat endpoint's own fields above — root URL only (posted to `<base_url>/chat/completions`), API key blank-means-unchanged with its own "Remove the stored API key" checkbox. A vision-capable hosted model (e.g. [IONOS AI Model Hub](infrastructure.md#hosted-ai-instead-of-self-hosting)) is a common choice here when self-hosting a second, vision-capable model alongside the main chat endpoint isn't worth the GPU capacity.

> **Worth knowing (Image understanding):**
> - Both tools independently report themselves unavailable to the model (not an error, just a plain "not configured" message) when their own Enabled toggle is off or unconfigured — enabling one doesn't require the other.
> - The Image analyst agent (Chat -> Agents) is the suggested starting point for using either tool from the chat page.
> - Either tool accepts an already-attached file **or** a plain image URL the model was given (e.g. one the user pasted in chat), never both at once. A pasted URL is fetched directly by mcp-vision, guarded against SSRF the same way crawling/web_fetch are — an internal/private-network URL is always rejected.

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

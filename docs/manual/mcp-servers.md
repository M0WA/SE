# MCP Servers

[← Manual home](README.md)

*`/admin/mcp-servers`*

Lists every MCP server connection you've configured — the tools your chat model can reach beyond its own training, from web search to running code in a sandbox. Add a new server here, or open an existing one to edit or delete.

![MCP Servers](images/mcp-servers.png)

## What an MCP server is here

MCP (Model Context Protocol) is a standard way for a model to call external tools with structured arguments. Each row here is a CONNECTION to one MCP server, not a single tool — a server can expose several at once, and the model discovers and calls them natively, deciding on its own whether a call is warranted. This replaced an older mechanism (ChatHook) where each row was a single script-backed tool with an admin-typed description; now the name and description come live from the server itself, so they can never drift from what the tool actually does.

## Requirements for tool-calling to work at all

Configuring servers here does nothing unless the chat endpoint supports native tool-calling. For self-hosted vLLM that means launched with --enable-auto-tool-choice and a matching --tool-call-parser. Without it, the model never sees any tools regardless of how many servers are enabled — no error, the conversation just proceeds without them.

## The server list

Each row shows the server's name, transport (stdio or http), and enabled state, plus Edit (✎) and Delete (trash) actions. An empty list shows a prompt to click "Add server" rather than a bare table. Deleting asks for confirmation and warns its tools stop being offered immediately — no undo, so uncheck "Enabled" instead if you're not sure.

## The seven built-in servers

Seven first-party stdio servers, each a separate binary, you can point Command at directly: mcp-datetime exposes a single get_datetime tool, called only when the model actually needs the current time, replacing an older mechanism that stamped every prompt with a timestamp regardless. mcp-web exposes web_search (proxies to self-hosted SearXNG) and web_fetch (fetches a URL's text, guarded against SSRF) — see "Gated by web search" on the detail page for its interaction with the chat UI's Web toggle. mcp-files exposes list_files/read_file/write_file, letting the model read a user's uploaded text files and hand back new ones -- a binary file (a PDF, an image, an office document) is never returned into the chat: the model passes its id in `file_ids` to mcp-sandbox's run_python/run_go, which reads it inside the sandbox (a library such as pdfplumber then needs the sandbox's `-network`); it holds no database credential, only a short-lived per-turn token scoped to that user's files. mcp-sandbox exposes run_python and run_go in a locked-down, disposable Docker container (no network, resource limits) — every flag governing it is admin-configured on Arguments, never model-influenced; with `-network` set, the model can also request pip/Go module installs before its code runs. `-network` follows the Web toggle for each chat turn: the chat service tells every stdio server whether Web is on (`SE_WEB_ENABLED`, `1` or `0`). With Web on, nothing changes. With Web off, mcp-sandbox runs in install-only mode: the model's `packages` (pip names, Go modules) and `system_packages` are installed in a first container that has network access, and the code then runs in a second container with `--network none` that reads the installed packages from a private scratch volume (removed after the call). The code therefore cannot reach the internet. The install step still can: a package's own install step may contact any host (pip installs wheels only in this mode, so no build script runs, but `go get` follows any module path). A tool description tells the model about the restriction. Without `-network`, the sandbox never has a network, as before. Independent of `-network`, the model can pass `file_ids` (from list_files) to make any of the user's own files readable inside the sandbox under their real filenames — the same authenticated per-turn token mcp-files uses, not a network fetch, so this works whether or not `-network` is set. This is how a PDF, a .docx, an image, or any other file type actually gets processed: the model writes ordinary code against a real file on disk (pdfplumber, python-docx, Pillow, whatever the task calls for) rather than this server hand-building an extractor per format. mcp-vision exposes vision_similarity (embeds an image and vector-searches this instance's own index with it) and vision_caption (describes an image, or answers a question about it, via a configured vision-language endpoint) — both independently enabled/configured on [Chat Settings](chat-settings.md)'s Vision section, not here. With the chat's Web toggle off, vision_caption (a hosted model) and pasted image URLs are refused; vision_similarity on an attached image still works. Each tool takes either an attached file (via the same per-turn file token mcp-files uses, so still no database credential held) or a plain image URL the user pasted into chat — the latter is fetched directly by mcp-vision itself, guarded against SSRF the same way mcp-web's web_fetch is.

mcp-index exposes one tool, search: a hybrid keyword and semantic search over this deployment's own crawled index, with the same ranking as the public search page (arguments `query` and optional `top_k`, default 5, at most 20; the query syntax supports `+required`, `-excluded`, `"exact phrase"` and `site:host`). It calls search-server at `-base-url` (default http://127.0.0.1:8080) with the internal key every MCP process already receives, so it needs no further setup. A row named `index` is seeded for it on start (see below), and it does not depend on the Web toggle.

mcp-agent exposes ask_agent (`task`, optional `agent`) and ask_agents (`tasks`: a list of `{task, agent?}`), letting the model delegate self-contained sub-tasks to sub-agents. A sub-agent is a fresh chat turn with its own context that runs as the same signed-in user, with the same tools as the calling turn except mcp-agent itself, and returns only its final answer text. ask_agent runs one; ask_agents runs several concurrently and returns one block per task in input order (`=== [i/N] agent: <name> -- ok|error ===`), where one task failing never fails the batch. Behavior worth knowing:

- **Depth is limited to 1.** A sub-agent never receives mcp-agent's tools, so it cannot delegate further. This is enforced on the server, not just in the tool list: a sub-run is never handed the token it would need to call back.
- **Limits.** At most 5 tasks per ask_agents call (more is a clear tool error, "too many tasks"), 3 sub-agents running at once per chat turn (extra tasks queue), 20 sub-runs in total per chat turn, 90 seconds per sub-agent and 200 seconds per ask_agents call, and each answer is truncated (6000 bytes, less when a batch has many tasks). The first four are tunable through Arguments, see mcp-server-detail.
- **The model is fixed.** Every sub-agent uses the active model (the one an administrator chose in [Chat Settings](chat-settings.md)), never one chosen by the model through tool arguments. Sub-agents also never trigger a backend reload.
- **The agent argument.** `agent` picks an enabled agent from [Agents](agents.md) by id or by name (case-insensitive) for that sub-agent's system prompt; an unknown, disabled or ambiguous name is a tool error listing the available names. Omitted, it defaults to the agent the parent turn is using, if any.
- **Nothing is saved.** A sub-agent's run is never stored as a chat; only its answer text comes back to the parent.
- **Signed-in accounts only.** It needs a signed-in account with a user id (an anonymous visitor has none); without one both tools report "not available". It holds no database credential, only a short-lived per-turn token scoped to that user.
- **A row is seeded for you.** On start, `searchengine-admin` adds an enabled row named `agent` (Transport stdio, Command /usr/bin/searchengine-mcp-agent, no arguments) when that binary is installed and no row runs an mcp-agent command yet. The `index` row for mcp-index is seeded the same way. A row you added yourself, under any name and in any state, is left alone. Disable a row rather than deleting it: a deleted row is created again on the next start of `searchengine-admin`.
- **It must be in scope.** Include that row in the MCP-server scope of each [agent](agent-detail.md) that should be able to delegate. A chat without an agent gets every enabled server.
- **Time budget.** The parent turn including all its sub-agents must finish inside the server's 10-minute cap for one chat turn (a turn runs as a background job, so nginx's proxy timeout no longer applies); the defaults of 90 and 200 seconds leave room for the parent's own completions. Each sub-agent also runs its own tool rounds, so keep delegated tasks small.

## Adding a server you host yourself

Nothing restricts you to the six built-ins — any process speaking MCP over stdio, or any remote endpoint speaking Streamable HTTP, can be added the same way. Click "Add server" and fill in the detail form; see mcp-server-detail for what each field means.

## If the page says MCP servers aren't configured

This feature depends on an MCP-server store being wired into the admin server; if it isn't, every MCP-servers endpoint returns 503 and the list page shows "not configured" instead of a table — same degradation pattern as Agents and other optional admin features. It's a deployment/config state, not something clicking around this page fixes.

> **Worth knowing:**
> - If a server's tools never show up in a chat, check in order: is the chat endpoint launched with tool-calling enabled, is Enabled on, and — if gated — is the Web toggle on for that turn.

---
← [Chat Settings](chat-settings.md) &nbsp;·&nbsp; [↑ Manual home](README.md) &nbsp;·&nbsp; [MCP Server detail](mcp-server-detail.md) →

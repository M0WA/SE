# Search & Chat

[← Manual home](README.md)

*`/ (search + chat page)`*

The page every signed-in user lands on after logging in -- not an admin screen. Two or three modes, switched with one control top-right: Chat, for asking a model questions it answers using the index, the web, and your files; Search, for querying indexed pages directly; and, only on a deployment with GPU mode (Vision) enabled (see [Chat Settings](chat-settings.md)'s "GPU mode (Vision)" section), Vision, for image/video generation on the same shared GPU. Everything here works the same for a regular account or an admin (admins additionally get a gear icon linking to /admin).

![Search & Chat](images/search-chat.png)

## Chat / Vision / Search toggle

The pill-shaped control at the top switches the whole page between its modes -- independent views, not tabs of the same result: switching hides one set of controls and shows another. Chat sits on the left, selected by default, and is for a written answer synthesized from the index (and optionally the live web), with the model doing the reading; Search, always on the right, is the plain, fast option when you already know roughly what you're looking for. Vision, between them, only ever appears at all once an admin has enabled GPU mode -- most deployments never show it.

Because Chat and Vision share one physical GPU that can only run one workload at a time, picking either one asks the server to switch the GPU to it -- Search never does, since it only needs the (separately running) embedding model. Selecting Vision shows "Preparing the GPU -- this usually takes about a minute" while the chat model shuts down and image/video generation starts up; switching back to Chat is the slower direction ("this can take a few minutes"), since it's reloading a large model from disk. Because this state is shared across everyone on the deployment, not per-tab, chat can go briefly unavailable ("Chat is unavailable while the GPU is in vision mode") even for someone who never touched the toggle themselves -- if another signed-in user switched to Vision first.

Reloading the page never re-requests a GPU switch: the toggle reflects whichever mode the shared GPU is actually in at the moment (asking the server, not remembering a per-browser guess), so a reload while the GPU happens to be in Vision shows Vision, not Chat. Reloading out of Search always returns to Chat, since Search itself has no GPU state to reflect either way.

## Vision mode: generating a video

Once the toggle shows Vision mode is actually active (not still switching), the Generate button becomes clickable. Type a description into the prompt box, optionally a negative prompt (what to avoid) below it, pick an aspect ratio (16:9 widescreen, 9:16 portrait, 1:1 square, and five others), an output size in megapixels (0.1-16, ComfyUI's own real range), a duration in seconds (any positive number -- longer just costs more time/VRAM, no upper bound), and whether to auto-enhance the prompt (a built-in LLM rewrite pass), then click Generate -- every generation still runs the same fixed workflow underneath (LTX-2.5, a distilled text-to-video model) and picks a random seed each time; there's no seed control. Leaving every control at its default (16:9, 0.9 MP, 5 seconds, enhance off, no negative prompt) matches this feature's original fixed behavior exactly. A submitted job polls automatically every few seconds; once finished, the video appears inline with playback controls. A job that finishes without producing a video (a real generation failure, not a network hiccup) shows the reason in place of the video.

Only one job at a time per browser tab -- Generate stays disabled while a submission is in flight, and re-enables once it finishes (or fails). Switching back to Chat mid-generation doesn't cancel the underlying ComfyUI job. Reloading the page while a job is still running resumes watching it automatically (the same browser remembers which job it was waiting on) -- a job that can genuinely never resolve (ComfyUI's own record of it disappears once its process restarts, which happens on every chat<->vision mode switch) is reported as failed by the server itself rather than left showing "Generating" forever. The finished video is also saved into your account's files (the My files list), so it's still there afterward even if the tab gets closed or the browser loses track for any reason. If a pinned chat tab was active when Generate was clicked, the file is attached to that chat; otherwise (Vision mode has no pinned chat) it is saved unattached.

Any signed-in account (not just an admin) also sees a small "Open ComfyUI directly" link below the generate box -- opens ComfyUI's own full web UI (queue, node graph, manual workflow editing) in a new tab. This bypasses the Generate button's fixed workflow and the mode-switch safety limits entirely, so treat it as a maintenance/debugging tool, not the regular way to generate something.

## Search mode: the query box and syntax

Type a query and press Search (or Enter) to run it against indexed content -- results are ranked by a blend of keyword matching and semantic similarity, so a query sharing no exact words with a page can still surface it if the meaning is close. The "Search syntax" disclosure lists the operators: plain words match loosely, +word forces presence, -word excludes, "exact phrase" matches literally (and -"exact phrase" excludes it), and site:example.com (or -site:example.com) restricts to or excludes a domain and its subdomains. These combine freely, e.g. cats +shelter -kitten site:example.com. Appending &top_k=N to the page's URL (e.g. /?q=cats&top_k=50) requests more than the default number of results. Any script works: Latin, Cyrillic, Greek, Arabic, Hebrew, Devanagari, Chinese, Japanese, Korean, Thai and others. Words of space-separated scripts need at least 2 characters (so `go` works, a single letter does not), accents count (`uber` does not find `über`), and fullwidth letters and operators (＋ － ＂) are treated like their ASCII forms. Chinese, Japanese and Korean have no spaces between words, so they are matched by overlapping two-character groups (Thai by three-character groups): a query for `普通话` ranks pages containing both `普通` and `通话` first (a page with only one of them also matches, lower), `+普通话` requires both, and "普通话" in quotes requires exactly that text (case- and width-insensitive) in the page. A single Chinese, Japanese or Korean character is accepted but only matches where that character stands alone in the text. A query with nothing searchable in it (a single Latin letter, only stopwords, only -exclusions) is rejected with an explanation instead of returning nothing. Documents indexed before this release only match in these scripts after an admin has run [Search index](search-index.md) → Rebuild. Misspelling correction applies only to words of at least 3 characters and never to Chinese, Japanese, Korean or Thai terms. A misspelled query gets a quiet note above the results naming which term(s) were fuzzy-corrected for scoring -- your typed query is never silently rewritten, only substituted for ranking.

## Sort order

The dropdown next to the search box picks result order: "Best match" (default) ranks by combined relevance score; "Most recent" orders by crawl/update recency, useful when freshness matters more than topical fit. Switching this re-runs nothing by itself; re-submit the search to apply it.

## Reading a search result

Each result shows a clickable title (opens in a new tab), the full URL underneath, and a snippet with matched terms highlighted. A score next to the title -- higher is a better match. Expanding "Details" breaks the score into bm25 (keyword-match strength) and semantic (meaning-similarity), plus the final blended score -- useful if a ranking looks surprising and you want to see which signal drove it.

## Chat mode: asking a question

Switch to Chat, type a question, and press Enter to send (Shift+Enter inserts a newline for a multi-line question first). The model answers using whatever context it's given -- the index, optionally the live web, and attached files -- and its reply renders as formatted text (headings, lists, bold/italic, code blocks, links) rather than raw markdown. Each answer appears directly under your question in a running transcript, top to bottom like any chat app. While the model works, the status line under the transcript counts the time ("Thinking… 1m 23s") and a stop button (a filled square) appears next to Send; see "Long answers, reloads and Stop" below.

## Long answers, reloads and Stop

A chat turn does not hold one long connection open. Sending a message only hands it to the server, which starts the turn in the background and answers at once; the page then asks every second or two whether the answer is ready. Because the work happens on the server, a slow model, a phone that locks its screen, a flaky mobile connection or a page reload no longer loses the turn:

![A running chat turn with the Stop button](images/search-chat-running.png)

- **Short connection problems are retried quietly.** A failed check shows "Connection lost, retrying…" and tries again with growing pauses (up to 15 seconds apart); it never reports "could not reach the server" for a single hiccup. Coming back to the tab, or the network coming back, checks immediately. Only if contact stays lost for about two minutes does the page stop trying and say "Lost contact with the server. Your answer may still arrive: reload this page to check." -- the turn keeps running on the server, and a reload (or the connection returning) picks it up again. If sending the message itself fails (nothing could be reached at all), it is retried a few times before "Chat failed: could not reach the server." appears.
- **Reloading mid-turn resumes it.** After a reload the page asks the server which of your turns are still running and shows the answer when it finishes. A turn from an unpinned tab is rebuilt from a copy this browser kept in its local storage, as a new tab called "<title> (recovered)"; a pinned chat comes back through its own saved history.
- **Thinking and tool-result folds appear as the turn runs, not only once it finishes.** Each time the page checks on a still-running turn, it also shows that turn's Thinking and tool-result folds gathered so far, in a slightly muted "in progress" message below the status line -- a tool call's fold appears as soon as that call finishes, and a Thinking fold as soon as the model's reasoning for that step comes back, well before the final answer is ready. This in-progress message disappears once the real answer arrives (or the turn ends any other way), replaced by the finished answer and its own folds in the usual place.
- **Stop cancels the turn.** The stop button ends the turn on the server and aborts the model's work; your message stays in the transcript and the status reads "Stopped." Send is disabled while a turn is running in the tab, so Stop (or waiting) is the only way to ask something else in that tab; other tabs are unaffected.
- **A pinned chat is saved by the server.** When the tab is pinned, the server stores your message as soon as the turn starts and appends the answer when it finishes, so closing the tab or losing the connection loses nothing. If the turn fails or is stopped, only your message is saved (resend it if you want another try). The page also saves the pinned chat itself before sending and after the answer arrives; whichever write comes last wins, and the server never overwrites a saved history that changed in the meantime. Along with each answer the server saves the turn's **Thinking folds and tool-result folds**, so they are still there after a reload or when you open the chat on another device (see "Thinking and tool results survive a reload" below). The "older messages were dropped" note and the empty-answer notice are not saved: they appear when an answer arrives live, not when a pinned chat is reloaded later.
- **Limits.** Each account may have 3 turns running at once and the server 32 in total; past that, sending says so ("too many chat turns in progress") -- wait for one to finish or stop it. A turn that runs longer than 10 minutes is ended with "chat turn exceeded the maximum run time". Finished results are kept for 30 minutes (enough to reload and read them), and everything in progress is forgotten if the search server restarts -- the page then says "The server no longer has this request" and, for a pinned chat, your message is already saved.
- **One running turn per pinned chat.** Sending while another tab or device already has a turn running for the same pinned chat does not start a second one: your text goes back into the input box and the page follows the running turn instead.

## When the model returns no answer

Occasionally a model ends a turn with an empty reply. The server then asks the model once more (after the "answer now" retry it already makes when tools were in play); only if that second try is empty too does the transcript show the notice "The model did not return an answer. Try again or rephrase your question." in muted italics, below any Thinking or tool-result folds of that turn. Your own message stays, so you can simply send it again or reword it. The notice is display only: it is not stored in a pinned chat, not sent to the model with your next question, and not included in an exported chat file. It appears when the turn finishes live (or when a still-running turn is resumed after a reload), not when a pinned chat is reloaded later. (The Thinking and tool-result folds of such a turn are saved with the pinned chat like any other turn's; only the notice itself is not.)

## The Thinking switch

Some models can reason step by step before answering. When the active model supports it (an administrator ticks "Supports thinking switch" for it in [Chat Settings](chat-settings.md)), a **Thinking** checkbox appears next to Web; with an info bubble beside it. It starts at the model's default and each tab remembers its own choice -- thinking usually gives better answers to hard questions and takes noticeably longer. A model without the switch shows no checkbox at all, and a leftover choice from a different model is dropped silently. The choice is saved with a pinned chat, copied by fork, and included in an exported chat file.

When thinking is on and the model's backend returns its reasoning, the reply shows it as a closed-by-default **Thinking** fold above the answer, styled like a tool-result fold (one per reasoning step, labeled "Thinking (step N)" when there are several; very long text scrolls inside the fold). Expand it to read the model's step-by-step work. The fold is display only: it is never sent back to the model as context in later turns, never counts toward the token usage indicator or the context budget, and never reaches a sub-agent. Only models whose backend returns reasoning show it; with thinking off, or on a backend that returns none, no fold appears. Like the tool-result folds it is saved with a pinned chat and shown again after a reload (see below); an exported chat file carries it the same way it carries the tool results.

### Thinking and tool results survive a reload

A pinned chat keeps, for every answer, the Thinking folds and the tool-result folds of the turn that produced it. After a reload, when you open the chat again (also on another device) or when you switch tabs, each answer shows the same folded blocks as when it arrived live, in the same order: Thinking folds first, then the answer, then the tool-call folds. This is what the server stores per answer:

- **What is stored.** The answer's text, plus the turn's Thinking blocks (one `{round, text}` per reasoning step) and its tool results (each call's tool name, arguments, output and error). Chats saved before this feature hold the text only and load as before, without folds.
- **Where chats live.** A pinned chat is stored in the server's database and reloads automatically; so do its folds. An unpinned tab lives only in the browser's memory: reloading discards it, folds included (export it first to keep it -- the exported file carries the folds). The only thing the browser keeps for an unpinned tab is a copy of its message text for a turn still running during a reload, from which the "(recovered)" tab is rebuilt; that copy has no folds, so earlier answers in a recovered tab show only their text.
- **Never part of the model's context.** The folds are display only. They are not sent to the model with your next question (the page sends message text only, and the server drops them even if a request carries them), are not counted by the token usage indicator or the context budget, and are never handed to a sub-agent.
- **Size limits.** To keep a saved chat bounded the server shortens what it stores (the live answer still shows everything): each Thinking block to 64 KiB, and each tool result's arguments, output and error to 16 KiB, cut with a visible "... [truncated, N bytes total]" marker; at most 20 Thinking blocks and 50 tool results per answer (the newest are kept); at most 256 KiB of folds per answer and 4 MiB per chat (the oldest folds are dropped first -- Thinking before tool results -- never the answer). A chat save larger than 16 MiB in total is refused ("chat too large").

## Sampling panel

Below the message box a collapsed **Sampling** section lets a chat override how the model picks its words, for that chat only. It has four optional fields; each shows the model's own value as grey placeholder text ("model default" when the model sets none), and an empty field follows the model:

| Field | Allowed values |
|---|---|
| Temperature | 0 to 2. Lower is more focused, higher is more varied. 0 is a real value. |
| Top P | Above 0, up to 1. Only the most likely words adding up to this share are considered. |
| Top K | A whole number, 0 or more. Only this many likely words are considered; 0 means no limit. |
| Max tokens | A whole number, 1 or more. The longest answer the model may write. If the administrator set a maximum for the model, that value is also your ceiling: a larger number is rejected in the field ("must be at most ...") and the hint under it names the limit. |

A value outside its range shows a red message under the panel and blocks Send until fixed or cleared. **Reset to model defaults** empties all four fields. Overrides are kept per tab, saved with a pinned chat, copied by fork and written into exported chat files (and read back on import; unknown or out-of-range values in an imported file are dropped). When the administrator switches to another model, the placeholders update after the next answer, and a Max tokens above the new ceiling is lowered to it.

## The Web toggle

The "Web" checkbox controls whether the model can use live web search and page fetching on top of whatever else it knows -- checked by default. Leave it on for questions needing current or outside-the-index information; turn it off for an answer grounded only in what's already indexed (faster, and avoids the model wandering off-index). With the box unchecked, the model is also told, in a fixed system message, not to reach the internet at all, including from code it runs in the sandbox; the only exception is installing the packages that code needs. Asking the model to work around this does not change that. Read fresh on every message, so flipping it mid-conversation only affects the next question, not prior answers.

## Picking an agent

The "Default agent" dropdown lets you choose a specific agent to answer with, if any are configured -- an agent bundles its own system prompt and enabled MCP tool servers, so picking one changes both behavior and available tools. Leaving it on "Default agent" uses whatever the administrator set as fallback. Each tab remembers its own agent choice independently, so different tabs can talk to different agents at once, and forking a tab carries its choice over.

## Which model answers

Every user chats with the one model an administrator activated (Chat Settings -> Chat endpoint -> Model, see [Chat Settings](chat-settings.md)); there is no per-chat or per-user choice. While an administrator switches it on a shared GPU host, chat answers "being switched" (HTTP 503) for about a minute, then works again with the new model.

## Chat tabs: new, fork, export, import

The strip above the transcript holds one tab per open conversation -- the + button starts a brand-new chat, pinned immediately if you're signed in (see "Pinning" below); the fork icon (⎇) deep-copies the current tab's full history into a new, independent tab, so you can branch a conversation without disturbing the original (a fork always starts unpinned, even from a pinned chat, so branching never silently saves a copy you didn't ask for). The download icon (⬇) saves the active tab as JSON (title, history -- including each answer's Thinking and tool-result folds -- agent, plus its Thinking choice and Sampling overrides, `null` when unset); the upload icon (⬆) loads one back as a new tab, still the only way to bring a conversation in from outside this account.

## Pinning, renaming, and closing chats

Each tab has its own pin button. An unpinned tab is session-only: closing or reloading the page discards it, and it can't attach files (see "Attaching files" below). A pinned chat is also kept up to date by the server while a turn runs (see "Long answers, reloads and Stop"). A signed-in account's chats are pinned by default -- every new tab (though not a fork, see above) is saved to your account as soon as you create it, reloading automatically next time (most recently updated first) and able to attach files right away. Clicking the pin unpins a tab, deleting the saved chat and its attached files, though the tab stays open as a plain, session-only conversation; clicking it again re-pins it. Pinning additionally requires the files feature to be configured (see Settings > System); without it, every account's chats stay session-only the same way an unpinned tab does.

Click a tab's own name to rename it, but only while it's already active -- clicking a background tab's name switches to it instead. A pinned tab's rename saves immediately; an unpinned tab's title is session-only, same as its history.

The × on a tab closes it. For an unpinned tab this discards it with no confirmation -- export first if you might want it later. For a pinned tab, closing deletes the saved chat and its files, same as unpinning then removing the tab; the last remaining tab can't be closed either way.

## Attaching files

The paperclip button uploads a file for the model to read during this conversation -- it doesn't inject the contents into your message; the model discovers and reads it via its file-access tools the next time it looks. Attached files (and any the model produces via write_file) show up as small boxes below the transcript with a real download link, a view (eye) icon that opens an inline preview -- images render directly, text/JSON/YAML files show in a plain-text view, anything else shows a "no preview available" message with a note to use the download link instead -- and a × to delete immediately, no confirmation needed. Only a pinned tab can attach files -- the paperclip is disabled (with a tooltip explaining why) until you pin the tab. Requires a signed-in account with the files feature configured; a deployment without that feature shows no file boxes.

## Citations and tool results

When the model uses a tool mid-answer -- fetching a URL, running a search, writing a file -- that call shows up as a small closed-by-default fold under the answer, one per call. Expanding a fetch fold shows the retrieved URL (a real clickable link) with the raw response in a nested fold; a search fold shows the query and, where recognizable, the top links directly, with raw JSON available. This is how you check what the model actually looked at before trusting an answer, without cluttering the reply unless you ask for it. In a pinned chat these folds are saved with the answer and are still there after a reload (see "Thinking and tool results survive a reload" above).

## Approving a tool call

A server an admin or you (see [Your MCP servers](account-mcp-servers.md)) marked "Require approval for every tool call" pauses the turn, mid-answer, the first time it actually tries to call one of its tools: instead of just appearing as a result fold once it's done, the still-running turn's in-progress message shows an inline prompt -- the server's name and a short rendering of the tool call (e.g. `run_shell(command=ls, cwd=/tmp)`) -- with **Approve** and **Deny** buttons right there in the chat. Nothing runs until you click one. Approve lets the call through exactly as the model asked; Deny reports it as refused and lets the model continue the turn without it (it may try something else, or answer without that result). Leaving the prompt unanswered denies it automatically after a few minutes, so a forgotten tab can't leave a turn stuck forever. This is most often seen with a self-service "relay" server pointed at a [local-mcp-agent](local-mcp-agent.md) running on your own machine, since that's the one case where a tool call reaches out past this server's own process -- but the toggle works the same for any MCP server, admin-configured or your own.

## Token usage indicator

The small ring next to the Web checkbox tracks how much of the model's context window the conversation is using, broken into the global system prompt (which includes the fixed no-internet notice while Web is off), MCP-server prompts, the tool definitions (the name, description and parameters of every tool the model can call, sent with every question), your own prompt, the active agent's prompt, and prior history -- hover for the full breakdown and a percentage of the context limit. The tool definitions are reserved out of the budget before history is trimmed, so a turn with many tools drops old messages sooner. With no prompts configured and no tools active, only history is non-zero. It's a heads-up for when old messages start getting silently dropped: the affected answer then carries a visible note ("Older messages were dropped from context to fit the model's limit"). For a pinned chat, the last completed turn's breakdown is saved with it, so the ring still shows that turn's usage right after a reload -- a pinned chat with no completed turn yet (or saved before this existed) shows an empty ring until its next turn finishes; an unpinned tab's ring is always empty right after a reload, same as before.

## Signing out and account links

The header's top-right icons adapt to who's signed in: an admin sees a gear icon linking to /admin, a regular user sees a person icon linking to /account (file uploads, personal MCP servers). The sign-out button (both) ends the session and returns you here logged out; sign back in via /login to search or chat again, since the page requires an authenticated session to load.

> **Worth knowing:**
> - Combine search operators freely in one query, e.g. cats +shelter -kitten site:example.com -- there's no separate advanced-search form.
> - Signed in, a new chat tab is pinned (and attachable) automatically -- unpin it if you'd rather it stayed session-only; an unpinned tab is discarded on reload or close, so export it first if you might want it later.
> - If a search result's ranking looks off, open its Details fold to see whether keyword (bm25) or meaning-based (semantic) matching drove the score.

---
← [Overview](overview.md) &nbsp;·&nbsp; [↑ Manual home](README.md) &nbsp;·&nbsp; [Your account](account.md) →

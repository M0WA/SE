# Your MCP servers

[← Manual home](README.md)

*`/account/mcp-servers`*

Your own personal MCP tool servers, visible and usable only by you -- the same idea as the admin-configured catalog on the [MCP servers](mcp-servers.md) page, but scoped to your account instead of shared deployment-wide.

![Your MCP servers](images/account-mcp-servers.png)

## How this differs from the admin catalog

Every row is private to your account. Transport is always `http` -- no `stdio` option, since that runs a real local command on the server's own machine, a trust tier reserved for admin-configured rows. A personal server is merged into your chat turns unconditionally, unlike the shared catalog, which an Agent selection can narrow. The list view shows a name / base url / enabled table, matching what's actually configurable per row.

## Adding a "direct" server

The default Kind. Give it a name, a base URL (an HTTP MCP endpoint you control or trust), an optional API key, and a prompt telling the model when to use it. Enabled is checked by default -- uncheck it to turn the server off without deleting it, the same as the admin catalog's Enabled flag. There's no web-search gating checkbox here -- a signed-in chat turns any individual tool of this server on or off for itself instead, in the chat page's own Tools settings (see [Search & Chat](search-chat.md)).

## Adding a "relay" server (for local-mcp-agent)

Switch Kind to "relay" to register a [local-mcp-agent](local-mcp-agent.md) you run on your own machine instead of a third-party endpoint -- there's no Base URL to type here at all: Base URL hides, and an API key field with a **Generate** button appears instead (a relay server's key is a bearer secret for a machine to paste into a config file, not a password you type yourself, so generating a strong one beats making one up). Saving shows a one-time panel with this server's **Server ID**, **API key**, and the computed **Base URL** -- copy all three into `local-mcp-agent`'s own config now, since the API key is never shown again once you leave this page (the server itself only ever reports whether one is set, same as every other server's API key). Once created, Kind can't be changed back, and the key can only be replaced (via Generate again), never removed outright -- a relay row always needs one, since it's the only thing authenticating that machine.

## Require approval for every tool call

When checked, every call one of this server's tools makes pauses the chat turn until you approve or deny it right there in the chat (see [Search & Chat](search-chat.md)'s "Approving a tool call"). Off by default. Strongly recommended for a "relay" server, since its tools can run a real shell command or write a file on your own machine.

---
← [Your account](account.md) &nbsp;·&nbsp; [↑ Manual home](README.md) &nbsp;·&nbsp; [local-mcp-agent](local-mcp-agent.md) →

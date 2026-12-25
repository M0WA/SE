package domain

import (
	"encoding/json"
	"errors"
	"time"
)

// Chat roles, matching the OpenAI-compatible chat-completions message role
// values. ChatRoleTool is only ever set by ChatService itself; a
// client-submitted message claiming it is rejected, same as ChatRoleSystem.
const (
	ChatRoleUser      = "user"
	ChatRoleAssistant = "assistant"
	ChatRoleSystem    = "system"
	ChatRoleTool      = "tool"
)

// ChatMessage is one turn in a chat conversation. ToolCalls is set only on
// an assistant message that invoked tools (Content is then typically
// empty). ToolCallID is set only on a ChatRoleTool message answering one
// specific ToolCall.ID from the preceding assistant message.
type ChatMessage struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	// Thinking and ToolResults are the DISPLAY-ONLY extras of a persisted
	// assistant message: the folded Thinking blocks and tool-call blocks the
	// chat page shows above the answer, kept so they survive a reload. They
	// exist only in the persistence/display shape (the chats table, the
	// /account/api/chats JSON, the page's local state). They are never part
	// of a model prompt, token budget or sub-agent hand-off:
	// StripMessageExtras removes them before ChatService builds a prompt and
	// at the POST /chat boundary, and the httpchat wire message has no field
	// for them. See SanitizeMessageExtras for the size limits.
	Thinking    []ReasoningBlock   `json:"thinking,omitempty"`
	ToolResults []ToolResultRecord `json:"tool_results,omitempty"`
	// Reasoning is the model's own "thinking" text for this completion, as
	// the upstream server split it out of the answer (reasoning_content /
	// reasoning). It is display-only metadata: json:"-" keeps it out of
	// every persisted history and request body, and the httpchat wire
	// shape for outgoing messages has no field for it, so it can never be
	// sent back to a model as context. ChatService moves it onto
	// ChatResult.Thinking and clears it before the message is reused.
	Reasoning string `json:"-"`
}

// MaxReasoningBytes caps one completion's Reasoning text (see
// ChatMessage.Reasoning), so a runaway model cannot bloat a chat job's
// result. Longer text is cut at a rune boundary with a truncation note.
const MaxReasoningBytes = 64 << 10

// ReasoningBlock is one completion's thinking text, kept apart from the
// conversation: shown by the chat UI in a collapsed block (like a tool
// result) and never part of any model prompt or token budget.
type ReasoningBlock struct {
	// Round is the 1-based position of the upstream completion within this
	// turn that produced Text (every Complete call counts, whether or not it
	// produced reasoning: tool rounds, leaked-tool-call retries and the
	// forced final answer), so blocks are ordered and gaps are visible.
	Round int    `json:"round"`
	Text  string `json:"text"`
}

// ToolCall is one tool invocation the model requested via native
// tool-calling. ID is opaque, used only to correlate the answering
// ChatMessage{Role: ChatRoleTool}.
type ToolCall struct {
	ID        string
	Name      string
	Arguments string // raw JSON object text, exactly as the model emitted it
}

// ToolDef describes one callable tool, mirroring the OpenAI-compatible
// "tools" field's function shape. Parameters is a JSON-schema object.
type ToolDef struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

// ToolCallResult is the outcome of running one tool call this turn,
// surfaced on ChatResult so the caller can decide how to show it.
type ToolCallResult struct {
	ToolName   string // may repeat across servers, but unique among tools offered this turn
	ToolCallID string // correlates back to the ToolCall.ID it answers
	Arguments  string // model-supplied raw JSON arguments, verbatim
	Output     string // the tool's raw result content, as text
	Err        string // non-empty on failure/timeout/unresolved; Output is empty then
	// Round is the same 1-based completion-call number as the
	// ReasoningBlock.Round of the completion that requested this call (see
	// ReasoningBlock's own doc comment), so a UI can interleave thinking and
	// tool-call results in true chronological order instead of as two
	// separate groups.
	Round int
}

// ChatEndpoint is the single admin-configured chat-completions backend --
// unlike the embedding endpoints (a list of many blended providers), chat
// only ever has one active configuration at a time.
type ChatEndpoint struct {
	BaseURL string
	// APIKey is opaque at this layer -- encryption/decryption happens in
	// restapi, this struct just carries whatever string it's given.
	APIKey string
	Model  string
	// Enabled gates whether ChatService.Chat calls this endpoint at all.
	Enabled bool
	// MaxContextTokens bounds conversation size sent to the model,
	// approximated by character count (see trimToBudget). Oldest messages
	// are dropped first, always keeping the most recent user message. 0
	// disables trimming, same convention as ChunkSizeTokens.
	MaxContextTokens int
	// WebSearchEnabled is the "Web" toggle's default -- used today only to
	// seed WEB_SEARCH_BASE_URL/WEB_SEARCH_RESULT_COUNT into an active
	// stdio MCPServer process's environment; per-tool enable/network-access
	// choices for a given chat live on PersistedChat.ToolSettings
	// (domain.ChatToolSetting) instead of a per-server gate on this toggle.
	WebSearchEnabled bool
	// WebSearchBaseURL is the self-hosted SearXNG instance's base URL,
	// passed as WEB_SEARCH_BASE_URL to every active stdio MCPServer process
	// so mcp-web knows which instance to query.
	WebSearchBaseURL string
	// WebSearchResultCount, when positive, caps results per call from
	// mcp-web's "web_search" tool, passed as WEB_SEARCH_RESULT_COUNT the
	// same way WebSearchBaseURL is. Zero means no cap. Keep this generous
	// (50+): too small a cap can leave the model with only a couple of
	// same-domain results, and nothing to fall back to if that domain
	// blocks fetching (confirmed live: capped at 2, both AccuWeather, both
	// blocked -- the model never found a working source).
	WebSearchResultCount int
	// SystemPrompt, when non-empty, is injected as a leading system-role
	// message ahead of the conversation, before any MCP server's own
	// Prompt so it takes precedence. Invisible in the chat UI. Always
	// preserved by trimToBudget, never dropped.
	SystemPrompt string
	// DefaultAgentID names the Agent selected by default, overridable per
	// question by ChatOptions.AgentID. Empty means no agent specialization.
	DefaultAgentID string
	// CompletionTimeoutSeconds bounds how long a single completion call to
	// this endpoint is allowed to take (see httpchat.Client.Complete).
	// <= 0 falls back to httpchat's own default. One turn can chain
	// several completions (the tool-calling follow-up loop, plus the
	// leaked-tool-call recovery retries), so this bounds each individual
	// call, not the whole turn -- keep it comfortably under restapi's
	// whole-turn cap (chatJobMaxRuntime, 10 minutes) for the FIRST call at
	// least, since that one has no earlier partial response to fall back
	// on if it times out. A turn no longer holds one HTTP request open, so
	// nginx's proxy_read_timeout does not bound it.
	CompletionTimeoutSeconds int
	// Sampling holds the Default entry's own optional sampling parameters
	// (see ChatSampling). Like MaxContextTokens and CompletionTimeoutSeconds
	// above, this is a model-dependent property: it belongs to the built-in
	// "Default" model entry here, and to each ChatModel row for the others.
	// Use ResolveEffectiveChatModel/WithEffective to get the values that
	// apply to the model actually serving a turn.
	Sampling ChatSampling
	// ThinkingSupported is the Default entry's own per-chat "thinking"
	// switch configuration (see ChatThinking) -- thinking defaults on for
	// every user whenever it's supported, no separate admin toggle for
	// that (see DefaultModelSettings). ThinkingDefault is kept only
	// because the persisted column still exists (mirrors
	// ThinkingSupported on every write, never read back for its own
	// value).
	ThinkingSupported bool
	ThinkingDefault   bool
	// EnableThinking is RUNTIME-ONLY and never persisted (no column, no
	// REST field): ChatService sets it on its per-turn endpoint copy to the
	// effective thinking value, and only for a model that supports the
	// switch. httpchat sends chat_template_kwargs.enable_thinking only when
	// it is non-nil.
	EnableThinking *bool
	UpdatedAt      time.Time
}

// MaxChatCompletionTimeoutSeconds is the largest CompletionTimeoutSeconds an
// admin may configure (30 minutes, matching httpchat's own client ceiling).
const MaxChatCompletionTimeoutSeconds = 1800

// MaxChatSystemPromptAdditionRunes bounds ChatModel.SystemPromptAddition.
const MaxChatSystemPromptAdditionRunes = 20000

// Sampling parameter ranges, shared by ChatSampling.Validate and the
// chat page's GET /chat/options so the two never drift apart.
const (
	ChatTemperatureMin = 0.0
	ChatTemperatureMax = 2.0
	// ChatTopPMax is the inclusive upper bound; the lower bound 0 is exclusive.
	ChatTopPMax = 1.0
	ChatTopKMin = 0
	// ChatMaxTokensMin is the smallest allowed max_tokens.
	ChatMaxTokensMin = 1
)

// ChatSampling holds optional sampling parameters, either a model's defaults
// (ChatModel/ChatEndpoint) or one chat's own overrides (POST /chat, pinned
// chats). A nil field is "unset": it is omitted from the completion request
// so the backend applies its own default -- NOT zero, which is a valid
// explicit value for Temperature and TopK. The JSON tags are the wire shape
// of a per-chat override: pointer+omitempty omits only nil, so 0 survives.
type ChatSampling struct {
	Temperature     *float64 `json:"temperature,omitempty"` // 0..2
	TopP            *float64 `json:"top_p,omitempty"`       // (0, 1]
	TopK            *int     `json:"top_k,omitempty"`       // >= 0
	MaxOutputTokens *int     `json:"max_tokens,omitempty"`  // > 0, sent as max_tokens
}

// IsZero reports whether no field is set.
func (s ChatSampling) IsZero() bool {
	return s.Temperature == nil && s.TopP == nil && s.TopK == nil && s.MaxOutputTokens == nil
}

// Validate checks every set field's range. The returned messages are shown
// to admins verbatim (restapi uses them as the 400 body).
func (s ChatSampling) Validate() error {
	// Written as "not (in range)" so NaN, which fails every comparison, is
	// rejected too (JSON cannot carry NaN/Inf, but a non-REST caller can).
	if s.Temperature != nil && !(*s.Temperature >= ChatTemperatureMin && *s.Temperature <= ChatTemperatureMax) {
		return errors.New("temperature must be between 0 and 2")
	}
	if s.TopP != nil && !(*s.TopP > 0 && *s.TopP <= ChatTopPMax) {
		return errors.New("top_p must be greater than 0 and at most 1")
	}
	if s.TopK != nil && *s.TopK < ChatTopKMin {
		return errors.New("top_k must not be negative")
	}
	if s.MaxOutputTokens != nil && *s.MaxOutputTokens < ChatMaxTokensMin {
		return errors.New("max_output_tokens must be greater than 0")
	}
	return nil
}

// Override returns s (a model's defaults) with every non-nil field of o (one
// chat's request overrides) applied: per field, o wins, else s, else nil.
// o's MaxOutputTokens is then clamped to s's own MaxOutputTokens when s sets
// one -- the model's configured value is the user's ceiling. The clamp is
// silent by design (not an error). Pointers are copied, never shared.
func (s ChatSampling) Override(o ChatSampling) ChatSampling {
	out := ChatSampling{
		Temperature:     pickFloat(o.Temperature, s.Temperature),
		TopP:            pickFloat(o.TopP, s.TopP),
		TopK:            pickInt(o.TopK, s.TopK),
		MaxOutputTokens: pickInt(o.MaxOutputTokens, s.MaxOutputTokens),
	}
	if o.MaxOutputTokens != nil && s.MaxOutputTokens != nil && *o.MaxOutputTokens > *s.MaxOutputTokens {
		v := *s.MaxOutputTokens
		out.MaxOutputTokens = &v
	}
	return out
}

func pickFloat(first, second *float64) *float64 {
	src := first
	if src == nil {
		src = second
	}
	if src == nil {
		return nil
	}
	v := *src
	return &v
}

func pickInt(first, second *int) *int {
	src := first
	if src == nil {
		src = second
	}
	if src == nil {
		return nil
	}
	v := *src
	return &v
}

// ChatThinking is a model's per-chat "thinking" switch configuration. A
// model that does not support the switch never gets the template kwarg sent.
type ChatThinking struct {
	// Supported: the model's chat template honours enable_thinking, so the
	// chat page may offer a Thinking toggle.
	Supported bool
	// Default is the toggle's initial state -- always equal to Supported in
	// practice (see ChatModel.Settings/ChatEndpoint.DefaultModelSettings),
	// never independently settable.
	Default bool
}

// Effective resolves the value to send upstream for one turn: nil (omit the
// field) when the model does not support the switch -- a request value is
// then silently ignored -- else the request's value if set, else Default.
func (t ChatThinking) Effective(req *bool) *bool {
	if !t.Supported {
		return nil
	}
	v := t.Default
	if req != nil {
		v = *req
	}
	return &v
}

// ChatModelSettings is the set of properties that depend on which chat model
// serves a turn: the context budget, the per-call completion timeout, an
// optional extra system prompt, and the sampling parameters. Each ChatModel
// row carries its own; the built-in Default entry keeps them on ChatEndpoint
// (see DefaultModelSettings).
type ChatModelSettings struct {
	// MaxContextTokens: see ChatEndpoint.MaxContextTokens (0 = no trimming).
	MaxContextTokens int
	// CompletionTimeoutSeconds: see ChatEndpoint.CompletionTimeoutSeconds
	// (0 = httpchat's built-in default).
	CompletionTimeoutSeconds int
	// SystemPromptAddition, when non-blank, is injected as an extra leading
	// system message right after ChatEndpoint.SystemPrompt.
	SystemPromptAddition string
	Sampling             ChatSampling
	Thinking             ChatThinking
}

// DefaultModelSettings returns the settings of the built-in "Default" model
// entry, which live on the endpoint itself. The Default entry has no
// SystemPromptAddition: it just uses the global SystemPrompt.
// Thinking.Default always mirrors Supported: a model that supports thinking
// defaults it on for every user, with no separate per-model override.
func (e ChatEndpoint) DefaultModelSettings() ChatModelSettings {
	return ChatModelSettings{
		MaxContextTokens:         e.MaxContextTokens,
		CompletionTimeoutSeconds: e.CompletionTimeoutSeconds,
		Sampling:                 e.Sampling,
		Thinking:                 ChatThinking{Supported: e.ThinkingSupported, Default: e.ThinkingSupported},
	}
}

// WithEffective returns a copy of e that talks to eff's upstream model with
// eff's settings; every other field (BaseURL, APIKey, prompts, ...) is kept.
func (e ChatEndpoint) WithEffective(eff EffectiveChatModel) ChatEndpoint {
	e.Model = eff.Upstream
	e.MaxContextTokens = eff.Settings.MaxContextTokens
	e.CompletionTimeoutSeconds = eff.Settings.CompletionTimeoutSeconds
	e.Sampling = eff.Settings.Sampling
	e.ThinkingSupported = eff.Settings.Thinking.Supported
	e.ThinkingDefault = eff.Settings.Thinking.Default
	return e
}

// ChatCompletionReserveFraction is the fraction of a model's advertised max
// context length reserved for the completion when auto-detecting
// MaxContextTokens -- the advertised max is prompt+completion combined, so
// reserving part of it leaves the model room to actually answer.
const ChatCompletionReserveFraction = 0.25

// AutoMaxContextTokens computes the prompt-only budget to store as
// MaxContextTokens from a model's raw advertised max context length,
// reserving ChatCompletionReserveFraction for the completion. Returns 0
// (trimming stays disabled) when modelMaxContextTokens isn't positive.
func AutoMaxContextTokens(modelMaxContextTokens int) int {
	if modelMaxContextTokens <= 0 {
		return 0
	}
	return modelMaxContextTokens - int(float64(modelMaxContextTokens)*ChatCompletionReserveFraction)
}

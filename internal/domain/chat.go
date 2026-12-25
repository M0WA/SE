package domain

import (
	"encoding/json"
	"errors"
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
	// ToolName is the tool as the model called it -- normally the bare name
	// its MCP server declared, but disambiguated as "<name>__<serverID>"
	// when it collided with another active server's own tool of the same
	// bare name this turn (see mcpclient.Provider.Open and
	// application.modelFacingName); always unique among the tools actually
	// offered this turn either way, even though the same bare name may
	// occur on more than one configured server.
	ToolName   string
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

// ChatSampling holds optional sampling parameters, either a model's own
// defaults (ChatModel) or one chat's own overrides (POST /chat, pinned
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
	// practice (see ChatModel.Settings), never independently settable.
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
// optional extra system prompt, and the sampling parameters. Every
// ChatModel row carries its own (see ChatModel.Settings), including the
// IsDefault-flagged row -- there is no more separate built-in "Default"
// entry whose settings lived apart from every other row.
type ChatModelSettings struct {
	// MaxContextTokens: see ChatModel.MaxContextTokens (0 = no trimming).
	MaxContextTokens int
	// CompletionTimeoutSeconds: see ChatModel.CompletionTimeoutSeconds
	// (0 = httpchat's built-in default).
	CompletionTimeoutSeconds int
	// SystemPromptAddition, when non-blank, is injected as an extra leading
	// system message right after the serving ChatModel's own SystemPrompt.
	SystemPromptAddition string
	Sampling             ChatSampling
	Thinking             ChatThinking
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

package domain

import "time"

// ChatModel is one entry in the admin-configured allow-list of upstream chat
// model ids an administrator may activate for the whole instance (see
// ActiveChatModel). Every row is fully independent -- its own connection,
// web-search defaults, system prompt and default agent -- there is no more
// shared singleton "Default" configuration (see IsDefault). Formerly, every
// row shared one instance-wide ChatEndpoint's BaseURL/APIKey/WebSearch*/
// SystemPrompt/DefaultAgentID, with ChatEndpoint itself acting as an
// unlisted, always-first "Default" entry; that type is gone, its fields
// promoted onto this one (see this repo's own migration from chat_endpoint
// into chat_models for how a live deployment's old singleton row becomes a
// real, IsDefault=true row here).
type ChatModel struct {
	ID      string
	Name    string // display label, shown in the admin Chat models list
	Model   string // upstream model id sent to the chat backend; unique among rows
	Enabled bool
	// Position orders the list ascending (ties broken by Name).
	Position int
	// IsDefault flags the one row used when no explicit model id is chosen
	// (the former ActiveChatModel.ModelID "" sentinel's meaning -- see
	// ResolveActiveChatModel/ResolveEffectiveChatModel). Exactly one row
	// must have IsDefault=true at all times -- see HasExactlyOneDefault.
	// Enforcing that invariant on every write (refusing to delete or
	// unflag the only IsDefault row without another one being promoted
	// first) is the REST layer's job, the same "can't remove the last one"
	// shape as admin_users.go's refuseIfLastAdmin.
	IsDefault bool
	// BaseURL is this model's own chat-completions endpoint base URL --
	// promoted from the former singleton ChatEndpoint.BaseURL, now
	// independent per row.
	BaseURL string
	// APIKey is opaque here -- encryption/decryption happens in restapi,
	// this struct just carries whatever string it's given.
	APIKey string
	// WebSearchEnabled is the "Web" toggle's default for a turn served by
	// this model -- used today only to seed WEB_SEARCH_BASE_URL/
	// WEB_SEARCH_RESULT_COUNT into an active stdio MCPServer process's
	// environment; per-tool enable/network-access choices for a given chat
	// live on PersistedChat.ToolSettings (domain.ChatToolSetting) instead of
	// a per-server gate on this toggle.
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
	// message ahead of the conversation for a turn served by this model,
	// before any MCP server's own Prompt so it takes precedence, and
	// before SystemPromptAddition below. Invisible in the chat UI. Always
	// preserved by trimToBudget, never dropped.
	SystemPrompt string
	// DefaultAgentID names the Agent selected by default for a turn served
	// by this model, overridable per question by ChatOptions.AgentID. Empty
	// means no agent specialization.
	DefaultAgentID string
	// Model-dependent properties (see ChatModelSettings for the meaning of
	// each). Flat fields rather than an embedded struct, so keyed literals
	// stay short; Settings() groups them.
	MaxContextTokens         int
	CompletionTimeoutSeconds int
	SystemPromptAddition     string
	Sampling                 ChatSampling
	// ThinkingSupported: see ChatThinking. Thinking defaults on for every
	// user whenever a model supports it -- no separate admin toggle for
	// that (see Settings below); ThinkingDefault is kept only because the
	// persisted column still exists (mirrors ThinkingSupported on every
	// write, never read back for its own value).
	ThinkingSupported bool
	ThinkingDefault   bool
	// EnableThinking is RUNTIME-ONLY and never persisted (no column, no
	// REST field, no ChatModelStore read/write touches it): ChatService
	// sets it on its per-turn copy of the effective model to the turn's
	// actual thinking value, and only for a model that supports the
	// switch. httpchat sends chat_template_kwargs.enable_thinking only when
	// it is non-nil. Promoted from the former ChatEndpoint.EnableThinking.
	EnableThinking *bool
}

// HasExactlyOneDefault reports whether models has exactly one row with
// IsDefault=true -- the invariant every write to the chat models allow-list
// must preserve (see ChatModel.IsDefault's own doc comment). Used by the
// REST layer to validate a create/update/delete before it reaches the
// store, and by this package's own migration-correctness tests.
func HasExactlyOneDefault(models []ChatModel) bool {
	count := 0
	for _, m := range models {
		if m.IsDefault {
			count++
		}
	}
	return count == 1
}

// DefaultChatModel returns the row in models with IsDefault=true, and
// ok=false if none exists -- HasExactlyOneDefault's companion for actually
// finding the row, used by ResolveActiveChatModel/ResolveEffectiveChatModel.
func DefaultChatModel(models []ChatModel) (model ChatModel, ok bool) {
	for _, m := range models {
		if m.IsDefault {
			return m, true
		}
	}
	return ChatModel{}, false
}

// Settings returns m's model-dependent properties as a ChatModelSettings.
// Thinking.Default always mirrors Supported: a model that supports thinking
// defaults it on for every user, with no separate per-model override.
func (m ChatModel) Settings() ChatModelSettings {
	return ChatModelSettings{
		MaxContextTokens:         m.MaxContextTokens,
		CompletionTimeoutSeconds: m.CompletionTimeoutSeconds,
		SystemPromptAddition:     m.SystemPromptAddition,
		Sampling:                 m.Sampling,
		Thinking:                 ChatThinking{Supported: m.ThinkingSupported, Default: m.ThinkingSupported},
	}
}

// EffectiveChatModel is what actually serves a turn: the upstream model id
// to send plus that model's own settings. Resolved is false when the active
// id named a missing or disabled row and the Default entry was used instead.
type EffectiveChatModel struct {
	ModelID  string
	Upstream string
	Settings ChatModelSettings
	Resolved bool
}

// ResolveEffectiveChatModel is the one resolver mapping an active-model id to
// the model (and settings) used for a turn, resolved directly against
// models: "" (and, as a fallback, a missing or disabled id) resolves to the
// one row with IsDefault=true (the former "ChatEndpoint's Default entry"
// meaning -- see ChatModel.IsDefault). An enabled row resolves to itself,
// Resolved=true. A missing or disabled id falls back to ALL of the default
// row's values (including its context budget) with Resolved=false.
//
// models must contain exactly one IsDefault=true row (see
// HasExactlyOneDefault) -- a caller sitting on a chat_models table that
// might genuinely have none yet (a fresh, not-yet-configured instance) must
// check that itself first (e.g. via ChatModelStore.GetDefaultChatModel's
// own not-found error) and surface a normal "chat not configured" error
// before ever calling this function: an empty models or one with no default
// row is an invariant violation this function cannot recover from, not a
// normal runtime condition, so it panics, matching this package's own
// convention for a "can't happen without a bug elsewhere" state (see
// BM25TermScores).
func ResolveEffectiveChatModel(id string, models []ChatModel) EffectiveChatModel {
	def, ok := DefaultChatModel(models)
	if !ok {
		panic("domain: ResolveEffectiveChatModel: no ChatModel in models has IsDefault=true")
	}
	if id == "" {
		return EffectiveChatModel{ModelID: "", Upstream: def.Model, Settings: def.Settings(), Resolved: true}
	}
	for _, m := range models {
		if m.ID == id && m.Enabled {
			return EffectiveChatModel{ModelID: id, Upstream: m.Model, Settings: m.Settings(), Resolved: true}
		}
	}
	return EffectiveChatModel{ModelID: id, Upstream: def.Model, Settings: def.Settings(), Resolved: false}
}

// NewChatModelID derives an ID from a display name like NewAgentID does,
// appending the shortest numeric suffix that avoids colliding with existing.
func NewChatModelID(name string, existing map[string]bool) string {
	return mintSlugID(name, existing, "model")
}

// ActiveChatModelSwitchStale is how long a "switching" marker (see
// ActiveChatModel.SwitchingSince) is believed. It must exceed the admin
// service's own bound on a reload (25 minutes) so a marker is only ever
// ignored once its writer is certainly gone.
const ActiveChatModelSwitchStale = 30 * time.Minute

// ActiveChatModel is the single, instance-wide record of which chat model
// every user talks to -- chosen by an administrator, never per chat or per
// user. It lives in the shared SQL database so cmd/search reads it per turn.
type ActiveChatModel struct {
	// ModelID is the persisted ChatModel.ID; "" means the IsDefault-flagged
	// row (see ResolveActiveChatModel/ResolveEffectiveChatModel) -- the
	// former "the ChatEndpoint's own default model" meaning, kept
	// unchanged so an existing deployment's stored "" value keeps resolving
	// the same way across the chat_endpoint-into-chat_models migration.
	ModelID string
	// TargetID is the switch target while a switch is running. "" is a valid
	// target (the default), so it is only meaningful when Switching is true.
	TargetID string
	// SwitchingSince is when the running switch started; zero = no switch.
	// It is written before the GPU host is touched, so cmd/search answers
	// "being switched" and never self-heals against an admin-owned switch.
	SwitchingSince time.Time
	// LastError/LastErrorAt describe the most recent failed switch.
	LastError   string
	LastErrorAt time.Time
	UpdatedAt   time.Time
}

// Switching reports whether a switch marker is set and still fresh at now.
func (a ActiveChatModel) Switching(now time.Time) bool {
	return !a.SwitchingSince.IsZero() && now.Sub(a.SwitchingSince) < ActiveChatModelSwitchStale
}

// ResolveActiveChatModel maps an active-model id to the upstream model id to
// send, resolved directly against models: "" (and, as a fallback, a missing
// or disabled id) resolves to the one row with IsDefault=true. An enabled
// row resolves to its own Model. A missing or disabled id falls back to the
// default row's Model with ok=false. See ResolveEffectiveChatModel's own doc
// comment for the exactly-one-IsDefault-row precondition and why this
// panics rather than erroring when it's violated.
func ResolveActiveChatModel(id string, models []ChatModel) (upstream string, ok bool) {
	def, found := DefaultChatModel(models)
	if !found {
		panic("domain: ResolveActiveChatModel: no ChatModel in models has IsDefault=true")
	}
	if id == "" {
		return def.Model, true
	}
	for _, m := range models {
		if m.ID == id && m.Enabled {
			return m.Model, true
		}
	}
	return def.Model, false
}

// ActiveChatModelStatus is the admin-facing view of the active chat model
// and of a running or failed switch (see application.ActiveChatModelService).
type ActiveChatModelStatus struct {
	// ActiveModelID is the persisted active id ("" = endpoint default);
	// ActiveModel is the upstream model id it resolves to.
	ActiveModelID string
	ActiveModel   string
	// DefaultModel is the IsDefault-flagged row's own Model ("" when none
	// is configured yet).
	DefaultModel string
	// ServingModel is the model the GPU host reports it serves ("" when GPU
	// mode is off or the state is unknown).
	ServingModel string
	InProgress   bool
	// TargetModelID/TargetModel/Since/Detail are only meaningful while
	// InProgress. Detail is the GPU host's own live progress text.
	TargetModelID string
	TargetModel   string
	Since         time.Time
	Detail        string
	LastError     string
	LastErrorAt   time.Time
}

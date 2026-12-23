package domain

import "time"

// ChatModel is one entry in the admin-configured allow-list of upstream chat
// model ids an administrator may activate for the whole instance (see
// ActiveChatModel). All entries share the single ChatEndpoint's
// BaseURL/APIKey; only the model id sent upstream differs.
type ChatModel struct {
	ID      string
	Name    string // display label, shown in the admin Chat endpoint's Model dropdown
	Model   string // upstream model id sent to the chat backend; unique among rows
	Enabled bool
	// Position orders the list ascending (ties broken by Name).
	Position int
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
// the model (and settings) used for a turn. "" is the endpoint's Default
// entry. An enabled row resolves to itself. A missing or disabled id falls
// back to ALL of the Default entry's values (including its context budget)
// with Resolved=false.
func ResolveEffectiveChatModel(id string, models []ChatModel, endpoint ChatEndpoint) EffectiveChatModel {
	if id == "" {
		return EffectiveChatModel{ModelID: "", Upstream: endpoint.Model, Settings: endpoint.DefaultModelSettings(), Resolved: true}
	}
	for _, m := range models {
		if m.ID == id && m.Enabled {
			return EffectiveChatModel{ModelID: id, Upstream: m.Model, Settings: m.Settings(), Resolved: true}
		}
	}
	return EffectiveChatModel{ModelID: id, Upstream: endpoint.Model, Settings: endpoint.DefaultModelSettings(), Resolved: false}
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
	// ModelID is the persisted ChatModel.ID; "" means the ChatEndpoint's own
	// default model (ChatEndpoint.Model).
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
// send. "" resolves to endpointModel. An enabled row resolves to its Model.
// A missing or disabled id falls back to endpointModel with ok=false.
func ResolveActiveChatModel(id string, models []ChatModel, endpointModel string) (upstream string, ok bool) {
	if id == "" {
		return endpointModel, true
	}
	for _, m := range models {
		if m.ID == id && m.Enabled {
			return m.Model, true
		}
	}
	return endpointModel, false
}

// ActiveChatModelStatus is the admin-facing view of the active chat model
// and of a running or failed switch (see application.ActiveChatModelService).
type ActiveChatModelStatus struct {
	// ActiveModelID is the persisted active id ("" = endpoint default);
	// ActiveModel is the upstream model id it resolves to.
	ActiveModelID string
	ActiveModel   string
	// DefaultModel is the ChatEndpoint's own model ("" when no endpoint).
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

package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// ChatService runs one chat turn: loads the model that is to serve it (the
// admin-activated one, or the row flagged IsDefault -- see
// applyActiveModel), connects to MCP servers passing web-search gating,
// offers their tools to the model, and runs whichever it invokes.
type ChatService struct {
	completer ports.ChatCompleter
	// mcpServers, mcpTools, agents, userMCPServers are all nil-safe (see
	// Chat/resolveAgent): unwired ones just mean empty ToolResults, no
	// agent, no personal servers.
	mcpServers ports.MCPServerStore
	mcpTools   ports.MCPToolProvider
	agents     ports.AgentStore
	// userMCPServers backs each caller's own self-service servers (see
	// ChatOptions.UserID) -- kept separate from mcpServers since these
	// rows are never subject to an Agent's MCPServerIDs scope (see
	// domain.Agent.AllowsServer) and are merged in unconditionally.
	userMCPServers ports.UserMCPServerStore
	// chatModels is the sole source of a turn's model config -- every row
	// (including the one flagged IsDefault) is fully self-contained now
	// that ChatEndpoint has been promoted into ChatModel (see
	// domain.ChatModel's own doc comment), so this is REQUIRED, unlike the
	// other stores above: every call that resolves a model
	// (applyActiveModel/ListAvailableTools) reads it.
	chatModels ports.ChatModelStore
	// activeModel holds the instance-wide, admin-activated chat model (see
	// domain.ActiveChatModel) -- nil-safe: unwired means every turn uses
	// the IsDefault row.
	activeModel ports.ActiveChatModelStore
	// now is injectable for tests; defaults to time.Now.
	now func() time.Time
	// visionSettings backs cmd/mcp-vision's env-var configuration (see
	// Chat's env-building block) -- nil-safe, same as mcpServers/mcpTools:
	// unwired just means the vision tools stay unconfigured for this turn.
	visionSettings ports.ChatVisionStore
	// internalVisionAPIKey is handed to every spawned stdio server as
	// CHAT_VISION_INTERNAL_API_KEY, letting cmd/mcp-vision authenticate
	// its own call back into /search/api/vision-similarity -- see
	// restapi.Handler.internalVisionAPIKey, which must hold the identical
	// value for that call to succeed.
	internalVisionAPIKey string
	// audioSettings backs cmd/mcp-audio's env-var configuration (see
	// addAudioEnv) -- nil-safe: unwired means the transcribe tool stays
	// unconfigured. Set through SetChatAudioStore, not the constructor, so
	// the many NewChatService call sites stay unchanged.
	audioSettings ports.ChatAudioStore
	// ensurer self-heals the GPU host's chat backend when it serves a model
	// other than the active one -- nil-safe, unwired means no check.
	ensurer ports.ChatModelEnsurer
}

// SetActiveChatModelStore wires the store holding the admin-activated chat
// model (nil disables it: every turn then uses the IsDefault row).
func (s *ChatService) SetActiveChatModelStore(a ports.ActiveChatModelStore) { s.activeModel = a }

// SetChatAudioStore wires the store holding the audio transcription
// settings handed to cmd/mcp-audio per turn (nil leaves the tool
// unconfigured).
func (s *ChatService) SetChatAudioStore(a ports.ChatAudioStore) { s.audioSettings = a }

// SetChatModelEnsurer wires the optional GPU-host chat backend reloader
// (nil disables it); a setter rather than a constructor parameter.
func (s *ChatService) SetChatModelEnsurer(e ports.ChatModelEnsurer) { s.ensurer = e }

// NewChatService wires a ChatService from its collaborators: the
// completion client, the admin MCP server store/tool provider (see
// mcp_tools.go), the agent store (see resolveAgent), the per-user MCP
// server store, and the chat model store -- the sole source of a turn's
// model config now (see chatModels' own doc comment), required, not
// optional.
func NewChatService(completer ports.ChatCompleter, mcpServers ports.MCPServerStore, mcpTools ports.MCPToolProvider, agents ports.AgentStore, userMCPServers ports.UserMCPServerStore, chatModels ports.ChatModelStore, vision VisionConfig) *ChatService {
	return &ChatService{
		completer: completer, mcpServers: mcpServers, mcpTools: mcpTools,
		agents: agents, userMCPServers: userMCPServers, chatModels: chatModels,
		visionSettings: vision.Settings, internalVisionAPIKey: vision.InternalAPIKey,
		now: time.Now,
	}
}

// VisionConfig bundles NewChatService's two cmd/mcp-vision-related
// parameters into one -- keeps NewChatService's own parameter count under
// the linter's threshold, and groups what's conceptually one concern
// (everything cmd/mcp-vision needs) at the call site too.
type VisionConfig struct {
	Settings       ports.ChatVisionStore
	InternalAPIKey string
}

// ChatOptions carries this turn's per-question overrides for Chat -- a
// nil field falls back to the endpoint's admin-configured default; a
// non-nil one applies for this question only, without changing the
// global setting. See WebSearch's doc comment for the toggle itself.
type ChatOptions struct {
	// WebSearch, when non-nil, decides for this question only whether
	// WebGated MCP servers are active. It doesn't search or fetch
	// itself -- it only decides which servers' tools the model is offered.
	WebSearch *bool
	// UserCustomPrompt, when non-empty, is injected as its own leading
	// system message. Set by restapi.handleChat from the session's
	// domain.User.CustomPrompt for role=user sessions only -- always empty
	// for role=admin, which has no associated User row.
	UserCustomPrompt string
	// UserAgent, when non-empty, is passed as WEB_FETCH_USER_AGENT to every
	// active stdio-transport MCPServer, so mcp-web's "web_fetch" tool uses
	// the admin-configured UserAgent instead of its built-in default. Set
	// by restapi.handleChat from the same OperationalSettings crawls use.
	UserAgent string
	// AgentID, when non-empty, overrides
	// domain.ChatModel.DefaultAgentID for this question only -- same
	// empty-means-default convention as UserCustomPrompt, not WebSearch's
	// nil-pointer one.
	AgentID string
	// UserID, when non-empty, is whose self-service MCP servers (see
	// ports.UserMCPServerStore) get merged into this turn's server list,
	// unconditionally -- never narrowed by an Agent's MCPServerIDs scope.
	// Set by restapi.handleChat for role=user sessions, same as
	// UserCustomPrompt.
	UserID string
	// FileAccessToken, when non-empty, is passed as SE_FILES_API_TOKEN to
	// every active stdio-transport MCPServer, letting mcp-files' tools
	// call back into /account/api/files as this turn's signed-in user via
	// a short-lived per-turn bearer token (see restapi.fileTokenStore).
	// Set alongside UserID, empty whenever it is.
	FileAccessToken string
	// AgentAccessToken, when non-empty, is passed as SE_AGENT_API_TOKEN to
	// every active stdio-transport MCPServer, letting cmd/mcp-agent's
	// ask_agent/ask_agents tools call back into /account/api/agent/run as
	// this turn's signed-in user (see restapi.agentTokenStore). Ignored
	// when SubAgent is set: a sub-run never receives one, which is the
	// authoritative depth-1 limit.
	AgentAccessToken string
	// SubAgent marks this Chat call as a depth-1 sub-run started by
	// cmd/mcp-agent's callback. It (a) never exports SE_AGENT_API_TOKEN,
	// (b) drops any active mcp-agent server before the tools are opened,
	// (c) drops discovered tools named ask_agent/ask_agents, and (d)
	// prepends subAgentSystemPrompt as an extra leading system message.
	SubAgent bool
	// SkipModelEnsure skips the "switch in progress" marker check and
	// ports.ChatModelEnsurer.EnsureChatModel (the active model is still
	// resolved and used). Sub-runs set it: the parent turn already passed
	// both, and re-running them per sub-run would only add GPU-host reads.
	SkipModelEnsure bool
	// Thinking is this chat's own thinking-toggle request. It only matters
	// when the active model supports the switch (see domain.ChatThinking):
	// nil then follows the model's default, and for an unsupported model
	// the value is silently ignored.
	Thinking *bool
	// Sampling holds this chat's own sampling overrides; unset fields follow
	// the active model's values, and MaxOutputTokens is clamped to the
	// model's configured value when it sets one (see ChatSampling.Override).
	// Sub-agent runs leave it zero: they use the model's defaults.
	Sampling domain.ChatSampling
	// OnProgress, when non-nil, is called zero or more times DURING Chat --
	// as tool results and/or thinking blocks become available, not just once
	// at the end -- so a long-running turn's caller can show them as they
	// happen. nil by default: every existing caller (cmd/e2e-check, tests,
	// sub-agent runs) is unaffected. Each call's slices are a full snapshot
	// of everything gathered so far (not just the delta since the last
	// call), the same values ChatResult.ToolResults/Thinking/TokenUsage
	// would carry if the turn ended right now. Always called from the same
	// goroutine running Chat, so it's safe to do I/O or copy the slices, but
	// it must not block for long -- it runs inline in the turn's own
	// goroutine and delays the turn itself.
	OnProgress func(toolResults []domain.ToolCallResult, thinking []domain.ReasoningBlock, usage TokenUsage)
	// OnApprovalNeeded, when non-nil, gates every tool call whose owning
	// server has domain.MCPServer.RequireApproval set: Chat calls it (from
	// the same goroutine running Chat, like OnProgress) with this turn's
	// context, the owning server's name, the tool name, and the
	// model-supplied raw arguments JSON, and proceeds to actually run the
	// call only when it returns approved=true. nil (the default) means any
	// RequireApproval server's tools are denied outright rather than run
	// ungated -- see runToolCalls' own doc comment for why this fails
	// closed, not open. restapi's runChatJob is the real implementation:
	// it records a pending approval on the chat job and blocks on a
	// bounded timeout for POST /chat/jobs/{id}/approve to resolve it.
	OnApprovalNeeded func(ctx context.Context, serverName, toolName, argumentsJSON string) (approved bool, err error)
	// ToolSettings is the calling PersistedChat's own per-tool enable/
	// network-access choices (domain.PersistedChat.ToolSettings), keyed
	// "<serverID>/<toolName>" -- an absent key means that tool defaults to
	// fully enabled (see domain.ChatToolSetting's own doc comment). Chat
	// drops any discovered tool explicitly disabled here (see
	// filterToolSettings) and forwards each active "stdio" server's own
	// entries to it via SE_CHAT_TOOL_SETTINGS_JSON (see
	// addChatToolSettingsEnv). Empty for a non-persisted/unpinned chat or
	// any caller (cmd/e2e-check, tests, sub-agent runs) that never loaded
	// one -- every tool then stays at its default-on behavior, unchanged
	// from before this field existed. restapi populates it from the chat
	// it already loaded; ChatService never loads a PersistedChat itself.
	ToolSettings map[string]domain.ChatToolSetting
}

// ChatResult is one completed chat turn's answer.
type ChatResult struct {
	Answer string
	// EmptyAnswer is true when the model returned an empty answer even
	// after the force-final-answer fallback and one more retry (Answer is
	// then ""). Lets the caller show a notice instead of an empty reply.
	EmptyAnswer bool
	// ContextTrimmed reports whether trimToBudget dropped older messages to
	// fit MaxContextTokens -- without it, the stateless client has no way
	// to know the model didn't see the whole conversation.
	ContextTrimmed bool
	// ToolResults is one entry per tool call this turn, in call order --
	// empty when s.mcpTools is nil or none were invoked.
	ToolResults []domain.ToolCallResult
	// Thinking is the model's split-out reasoning text, one block per
	// upstream completion that returned any, in order -- empty when thinking
	// is off, the backend returns none, or this was a sub-agent run. Display
	// only: it is never fed back to the model (not into a follow-up round;
	// the copy a pinned chat stores on the assistant message is stripped
	// again when a later turn's history comes in, see Chat), never counted in
	// TokenUsage or by trimToBudget, and never passed to a parent agent.
	Thinking []domain.ReasoningBlock
	// TokenUsage breaks down the estimated size sent to the model this
	// turn, so the UI can show where the context budget went instead of
	// one opaque total.
	TokenUsage TokenUsage
}

// TokenUsage is one turn's leading-context token estimate, broken down by
// source (see estimateTokens for the approximate char-count method).
// GlobalPromptTokens/UserPromptTokens/ToolPromptTokens come directly from
// the pieces assembled into `leading`. HistoryTokens is measured after
// trimToBudget, so it reflects what was actually sent. MaxContextTokens
// echoes the active model's own budget (ChatModel.MaxContextTokens, or the
// endpoint's for the Default entry; 0 = unbounded). GlobalPromptTokens
// includes the active model's SystemPromptAddition.
type TokenUsage struct {
	GlobalPromptTokens int
	// UserPromptTokens is this turn's UserCustomPrompt contribution --
	// zero whenever it's empty.
	UserPromptTokens int
	// AgentPromptTokens is the active Agent's own SystemPrompt contribution
	// (see resolveAgent) -- zero whenever no agent is active for this turn.
	AgentPromptTokens int
	ToolPromptTokens  int
	// ToolDefinitionTokens is the estimated size of the tool definitions (name, description and
	// JSON schema of every tool the model can call this turn) that go out with every completion
	// request next to the messages -- zero when no tools are active. The context budget reserves
	// it before history is trimmed.
	ToolDefinitionTokens int
	HistoryTokens        int
	MaxContextTokens     int
}

// Chat answers history using the model resolved for this turn (see
// applyActiveModel). opts.WebSearch, when non-nil, overrides the turn's
// Web toggle for this question only (see effectiveWebSearch). This layer
// never searches or fetches itself: it only offers the model tools from
// active servers and leaves invocation to the model.
func (s *ChatService) Chat(ctx context.Context, history []domain.ChatMessage, opts ChatOptions) (ChatResult, error) {
	if len(history) == 0 {
		return ChatResult{}, errors.New("chat: message history must not be empty")
	}
	// A persisted assistant message may carry display-only thinking blocks and
	// tool results (domain.ChatMessage.Thinking/ToolResults); they must never
	// reach the model, the token budget or trimToBudget, whatever the caller
	// passed in.
	history = domain.StripMessageExtras(history)

	rec, model, err := s.applyActiveModel(ctx)
	if err != nil {
		return ChatResult{}, err
	}
	// Per-turn thinking/sampling are set on this turn's own copy of model,
	// so they apply to every Complete call of the turn: tool rounds, forced
	// final and the leaked-tool-call retry.
	settings := model.Settings()
	model.EnableThinking = settings.Thinking.Effective(opts.Thinking)
	model.Sampling = settings.Sampling.Override(opts.Sampling)
	// Self-heal: if the GPU host's backend serves something other than the
	// active model, EnsureChatModel starts a reload and reports it as
	// ErrChatModelSwitching. A fresh switch marker means an admin-owned
	// switch is running, so answer at once without touching the GPU host --
	// otherwise this turn could reload the backend back to the old model in
	// the window between gpu-control finishing and the admin persisting.
	// Errors are returned unwrapped so restapi's errors.Is mapping works.
	if s.ensurer != nil && !opts.SkipModelEnsure {
		if rec.Switching(s.clock()) {
			return ChatResult{}, ports.ErrChatModelSwitching
		}
		if err := s.ensurer.EnsureChatModel(ctx, model.Model); err != nil {
			return ChatResult{}, err
		}
	}

	useWebSearch := effectiveWebSearch(opts)

	// Best-effort, like selectActiveServers below: a lookup error or
	// unknown/disabled id just means no agent this turn, never a failed
	// one.
	agentID := model.DefaultAgentID
	if opts.AgentID != "" {
		agentID = opts.AgentID
	}
	agent := s.resolveAgent(ctx, agentID)
	// agentActive distinguishes "no agent selected" (zero domain.Agent{},
	// ID == "") from "an agent IS selected with an empty MCPServerIDs" --
	// the latter means NO global tools for that agent, which would be
	// wrong to apply with no agent at all. Only when active does
	// agent.AllowsServer narrow the servers below.
	agentActive := agent.ID != ""

	// activeServers must be known before the first completion call --
	// tools and prompts must reach the model before it can invoke
	// anything. See selectActiveServers, shared with ListAvailableTools.
	activeServers := s.selectActiveServers(ctx, agent, agentActive, opts)

	// One MCP session spans the whole turn (discovery through every
	// follow-up round) rather than reconnecting per call. Nil-safe: no
	// mcpTools wired means a nil session and no discoveredTools.
	var session ports.MCPSession
	var discoveredTools []domain.MCPTool
	if s.mcpTools != nil && len(activeServers) > 0 {
		env := s.buildMCPEnv(ctx, opts, useWebSearch, activeServers)
		session, discoveredTools = s.mcpTools.Open(ctx, activeServers, env)
		defer session.Close()
		// Drop any tool this chat explicitly disabled (an absent key
		// defaults to enabled -- see ChatOptions.ToolSettings) before the
		// sub-agent-depth filter below, so a sub-run never sees a tool its
		// own ToolSettings already turned off.
		discoveredTools = filterToolSettings(discoveredTools, opts.ToolSettings)
		if opts.SubAgent {
			discoveredTools = withoutAgentTools(discoveredTools)
		}
	}

	messages := history

	// model already carries the active model's own MaxContextTokens (see
	// applyActiveModel).
	tokenUsage := TokenUsage{MaxContextTokens: model.MaxContextTokens}
	leading := buildLeadingMessages(model, agent, activeServers, opts, useWebSearch, &tokenUsage)
	if len(leading) > 0 {
		withLeading := make([]domain.ChatMessage, 0, len(leading)+len(messages))
		withLeading = append(withLeading, leading...)
		withLeading = append(withLeading, messages...)
		messages = withLeading
	}

	// The tool definitions travel with every completion request but are not messages, so they
	// are counted here and taken out of the budget history is trimmed to.
	tools := toolDefsFrom(discoveredTools)
	tokenUsage.ToolDefinitionTokens = estimateToolTokens(tools)

	contextTrimmed := false
	if model.MaxContextTokens > 0 {
		before := len(messages)
		messages = trimToBudget(messages, max(1, model.MaxContextTokens-tokenUsage.ToolDefinitionTokens))
		contextTrimmed = len(messages) < before
	}
	// messages[len(leading):] is the post-trim history sent this turn --
	// trimToBudget only ever drops history, never the leading system
	// messages measured above.
	tokenUsage.HistoryTokens = estimateTokens(messages[len(leading):])

	// Every completion of the turn goes through recorder, which lifts the
	// model's reasoning text off each message (see reasoningRecorder).
	recorder := &reasoningRecorder{inner: s.completer, discard: opts.SubAgent}
	// toolResults accumulates every round's tool call results across the
	// loop below; declared here (rather than next to the loop) so
	// reportProgress can close over it from its very first call, before the
	// tool-calling loop even starts.
	var toolResults []domain.ToolCallResult
	// reportProgress is a no-op when opts.OnProgress is nil (the default for
	// every existing caller), so every call site below can fire it
	// unconditionally after it captures the current toolResults.
	reportProgress := func() {
		if opts.OnProgress != nil {
			opts.OnProgress(toolResults, recorder.blocks, tokenUsage)
		}
	}
	assistantMsg, messages, err := completeDetectingLeakedToolCalls(ctx, recorder, model, messages, tools)
	if err != nil {
		return ChatResult{}, fmt.Errorf("chat: %w", err)
	}
	reportProgress()

	// When the model invokes tools (ToolCalls non-empty), run them, feed
	// results back as ChatRoleTool messages, and ask again -- standard
	// multi-turn tool-calling. Repeats up to maxHookFollowUpRounds times,
	// since a retry (e.g. a blocked fetch) can trigger another tool call
	// in the follow-up. All rounds' toolResults accumulate into the final
	// ChatResult. Reuses the SAME session every round -- Open isn't
	// called again mid-turn.
	currentMessages := messages
	// completionErr is the last completion error this turn swallowed on purpose (a follow-up
	// round, the forced final, the empty-answer retry): the turn then answers with what it has.
	// If that leaves no real answer, it is reported instead of an empty or half-finished reply.
	var completionErr error
	// approvals is built once, before the first tool call of the turn --
	// activeServers/discoveredTools are both already fixed by this point
	// (session.Open already ran above) and never change again mid-turn.
	approvals := buildToolApprovals(discoveredTools, activeServers)
	for round := 0; round < maxHookFollowUpRounds && len(assistantMsg.ToolCalls) > 0; round++ {
		roundResults := runToolCalls(ctx, session, assistantMsg.ToolCalls, approvals, opts.OnApprovalNeeded)
		// recorder.calls is already the completion-call number of the
		// completion that just requested these calls (completeDetectingLeaked
		// ToolCalls above already ran it) -- the same number its own
		// ReasoningBlock.Round would carry, if it produced one. Stamping it
		// here, not inside runToolCalls, keeps that function free of any
		// reasoningRecorder dependency.
		for i := range roundResults {
			roundResults[i].Round = recorder.calls
		}
		toolResults = append(toolResults, roundResults...)
		// A tool result is visible the instant it's produced, before the
		// next completion call (which can itself take a while) even starts.
		reportProgress()

		followUp := make([]domain.ChatMessage, 0, len(currentMessages)+1+len(roundResults))
		followUp = append(followUp, currentMessages...)
		followUp = append(followUp, assistantMsg)
		followUp = append(followUp, toolResultMessages(roundResults)...)

		nextMsg, updatedFollowUp, err := completeDetectingLeakedToolCalls(ctx, recorder, model, followUp, tools)
		if err != nil {
			// Best-effort: keep the current assistantMsg (which may still
			// carry unresolved tool calls) rather than fail the turn.
			completionErr = err
			log.Printf("chat: follow-up completion failed, continuing with what the turn has: %v", err)
			break
		}
		assistantMsg = nextMsg
		currentMessages = updatedFollowUp
		reportProgress()
	}
	// A cancelled/expired turn must not return a partial "success": the
	// follow-up error above is best-effort (break), and would otherwise let
	// a cancel look like a finished answer.
	if err := ctx.Err(); err != nil {
		return ChatResult{}, err
	}

	answer := trimAnswer(assistantMsg.Content)

	// pendingToolCalls is true when the loop above exited with the model
	// STILL requesting another tool call -- either maxHookFollowUpRounds
	// was hit mid-tool-call, or a follow-up completion errored (the break
	// inside the loop, which leaves assistantMsg on its pre-follow-up
	// value, itself still carrying unresolved ToolCalls). In both cases
	// assistantMsg.Content, even when non-empty, is at best a narration of
	// an in-progress attempt ("I'll try a different search now") -- a real
	// model very often emits exactly that alongside its next tool-call
	// request, never a real final answer. Checking answer == "" alone
	// missed this: a real, reported incident had the model narrate several
	// failed attempts in a row, hit the round cap still mid-attempt, and
	// have that last "I'll try X" narration returned to the user verbatim
	// as if it were the answer, instead of the fallback below ever
	// running -- since assistantMsg.Content wasn't literally "".
	pendingToolCalls := len(assistantMsg.ToolCalls) > 0

	// Force one last completion with NO tools offered, telling the model
	// plainly to answer with what it has, whenever the answer so far is
	// either empty OR just that kind of unfinished narration
	// (pendingToolCalls). Best-effort: failure just leaves answer as-is.
	// retryMessages is what the empty-answer retry below resends: the
	// force-final request when that ran (so the retry keeps its "answer now"
	// instruction), otherwise the turn's own messages.
	retryMessages := currentMessages
	forceFinalOK := false
	if (answer == "" || pendingToolCalls) && len(tools) > 0 {
		forceFinal := make([]domain.ChatMessage, 0, len(currentMessages)+1)
		forceFinal = append(forceFinal, currentMessages...)
		forceFinal = append(forceFinal, domain.ChatMessage{
			Role:    domain.ChatRoleSystem,
			Content: "No more tool calls are available for this turn. Answer the user's question directly now, using only the information already gathered above.",
		})
		retryMessages = forceFinal
		if finalMsg, err := recorder.Complete(ctx, model, forceFinal, nil); err == nil {
			answer = trimAnswer(finalMsg.Content)
			forceFinalOK = true
			reportProgress()
		} else if ctxErr := ctx.Err(); ctxErr != nil {
			return ChatResult{}, ctxErr
		} else {
			completionErr = err
			log.Printf("chat: forced final completion failed: %v", err)
		}
	}

	// Models (observed: a self-hosted abliterated one, roughly 1 in 10-20
	// tool-heavy turns) sometimes return an empty message. When the answer
	// is STILL empty here -- after the force-final fallback, or on a turn
	// with no tools at all -- sample once more, tool-free, before giving up.
	// A second empty result is reported via EmptyAnswer so the page can say
	// so instead of rendering an empty reply box.
	emptyAnswer := false
	if answer == "" {
		if retryMsg, err := recorder.Complete(ctx, model, retryMessages, nil); err == nil {
			answer = trimAnswer(retryMsg.Content)
			reportProgress()
		} else if ctxErr := ctx.Err(); ctxErr != nil {
			return ChatResult{}, ctxErr
		} else {
			completionErr = err
			log.Printf("chat: empty-answer retry failed: %v", err)
		}
		emptyAnswer = answer == ""
	}

	// A completion failed along the way (typically the model timing out) and no real answer came
	// out of it: either nothing at all, or only the narration of an unfinished tool round that
	// the forced final could not replace. Report the failure rather than an empty reply the
	// user would read as "the model had nothing to say".
	if completionErr != nil && (answer == "" || (pendingToolCalls && !forceFinalOK)) {
		return ChatResult{}, fmt.Errorf("chat: %w", completionErr)
	}

	return ChatResult{Answer: answer, EmptyAnswer: emptyAnswer, ContextTrimmed: contextTrimmed, ToolResults: toolResults, Thinking: recorder.blocks, TokenUsage: tokenUsage}, nil
}

// buildMCPEnv assembles the environment handed to every stdio MCP server
// spawned for this turn (WEB_FETCH_USER_AGENT/SE_FILES_API_TOKEN/
// SE_AGENT_API_TOKEN/SE_WEB_ENABLED/SE_CHAT_TOOL_SETTINGS_JSON, plus
// vision/audio's own vars via addVisionEnv/addAudioEnv) -- mcp-web's own
// SearXNG base URL and result cap are NOT among them: those are static,
// single-server config, passed to it as its own command-line flags (its
// row's own Args field), the same way mcp-sandbox's -network or
// mcp-agent's -max-tasks are, not a per-turn value this layer computes
// (see cmd/mcp-web's own doc comment). Extracted out of Chat, which was
// growing too many inline concerns (see this repo's own Cognitive
// complexity guidance), as a self-contained chunk: it only reads from
// opts/useWebSearch/activeServers and writes a fresh map, nothing else in
// Chat's state.
func (s *ChatService) buildMCPEnv(ctx context.Context, opts ChatOptions, useWebSearch bool, activeServers []domain.MCPServer) map[string]string {
	env := map[string]string{}
	if opts.UserAgent != "" {
		env["WEB_FETCH_USER_AGENT"] = opts.UserAgent
	}
	if opts.FileAccessToken != "" {
		env["SE_FILES_API_TOKEN"] = opts.FileAccessToken
	}
	if opts.AgentAccessToken != "" && !opts.SubAgent {
		env["SE_AGENT_API_TOKEN"] = opts.AgentAccessToken
	}
	// SE_WEB_ENABLED tells every stdio server whether the Web toggle is on for this turn
	// (see noWebSystemPrompt). cmd/mcp-sandbox reads it to confine its network to package
	// installs when Web is off; a server that doesn't know it simply ignores it.
	env["SE_WEB_ENABLED"] = "0"
	if useWebSearch {
		env["SE_WEB_ENABLED"] = "1"
	}
	addChatToolSettingsEnv(env, activeServers, opts.ToolSettings)
	s.addVisionEnv(ctx, env)
	s.addAudioEnv(ctx, env)
	return env
}

// chatToolSettingEnvValue is one tool's entry in SE_CHAT_TOOL_SETTINGS_JSON
// -- its own JSON shape (snake_case, sandbox-process-facing), deliberately
// not domain.ChatToolSetting's own Go field names reused via json.Marshal,
// since that struct has no json tags of its own (its only other encoding,
// sqlrepo's chats.tool_settings column, is backend-internal and never
// read by a spawned process).
type chatToolSettingEnvValue struct {
	Enabled        bool `json:"enabled"`
	NetworkEnabled bool `json:"network_enabled"`
}

// addChatToolSettingsEnv adds SE_CHAT_TOOL_SETTINGS_JSON to env, in place,
// for the one real case this matters today: a "stdio" server whose single
// process exposes more than one tool and needs to tell them apart for
// network access (cmd/mcp-sandbox's run_python/run_go -- see
// domain.ChatToolSetting.NetworkEnabled's own doc comment). The JSON
// object's keys are bare tool names (stripped of the "<serverID>/" prefix
// settings is keyed by -- a spawned stdio process only knows its own tool
// names, never its admin-configured serverID).
//
// ports.MCPToolProvider.Open shares this ONE env map across every active
// "stdio" server (see mcpclient.connect's loop), so this can only
// disambiguate correctly when at most one active "stdio" server has its
// own entries here -- true of every configuration this repo actually
// supports today (mcp-sandbox is the only stdio server with per-tool
// network narrowing); a later entry here would silently overwrite an
// earlier one if that ever stopped being true, which would need a
// per-server env (a bigger change to ports.MCPToolProvider.Open) to fix
// properly.
func addChatToolSettingsEnv(env map[string]string, activeServers []domain.MCPServer, settings map[string]domain.ChatToolSetting) {
	for _, srv := range activeServers {
		if srv.Transport != "stdio" {
			continue
		}
		prefix := srv.ID + "/"
		perTool := make(map[string]chatToolSettingEnvValue)
		for key, setting := range settings {
			if name, ok := strings.CutPrefix(key, prefix); ok {
				perTool[name] = chatToolSettingEnvValue{Enabled: setting.Enabled, NetworkEnabled: setting.NetworkEnabled}
			}
		}
		if len(perTool) == 0 {
			// Every tool on this server defaults ON -- nothing to narrow,
			// so the var is left unset entirely rather than sent as "{}".
			continue
		}
		if b, err := json.Marshal(perTool); err == nil {
			env["SE_CHAT_TOOL_SETTINGS_JSON"] = string(b)
		}
	}
}

// filterToolSettings drops any discovered tool this chat has explicitly
// disabled -- opts.ToolSettings["<ServerID>/<Name>"].Enabled == false --
// leaving every other tool untouched, including one with no entry at all
// (the implicit default-on case, see domain.ChatToolSetting's own doc
// comment). A nil/empty settings map (every existing caller before this
// field existed, and any turn for an unpinned/non-persisted chat) is a
// no-op returning tools unchanged.
func filterToolSettings(tools []domain.MCPTool, settings map[string]domain.ChatToolSetting) []domain.MCPTool {
	if len(settings) == 0 {
		return tools
	}
	out := make([]domain.MCPTool, 0, len(tools))
	for _, t := range tools {
		if setting, ok := settings[t.ServerID+"/"+t.Name]; ok && !setting.Enabled {
			continue
		}
		out = append(out, t)
	}
	return out
}

// effectiveWebSearch resolves this turn's Web toggle: opts.WebSearch when
// set, else on by default -- matching index.html's own checkbox default
// ("absent means true"), the same convention PersistedChat.WebSearch
// already uses. There is no more per-model default to fall back to: the
// Web toggle is a turn-level choice, not a property of which model is
// active (see domain.MCPServer.BaseURL's own doc comment for why
// mcp-web's own config moved off domain.ChatModel entirely). Shared by
// Chat and ListAvailableTools.
func effectiveWebSearch(opts ChatOptions) bool {
	if opts.WebSearch != nil {
		return *opts.WebSearch
	}
	return true
}

// selectActiveServers builds this turn's active server list: every
// enabled, in-scope admin-configured server (narrowed by
// agent.AllowsServer when agentActive), plus the caller's own self-service
// "http" servers (opts.UserID), with a sub-run's agent servers dropped
// last. Both ListMCPServers/ListUserMCPServers lookups are best-effort --
// an error just leaves that half of the list empty, never fails the
// caller. Extracted out of Chat so ListAvailableTools (GET
// /chat/mcp-tools' backing method -- no completion call, just discovery)
// shares the exact same agent-scope/enabled filtering logic rather than
// duplicating it.
func (s *ChatService) selectActiveServers(ctx context.Context, agent domain.Agent, agentActive bool, opts ChatOptions) []domain.MCPServer {
	activeServers := s.globalActiveServers(ctx, agent, agentActive)
	activeServers = append(activeServers, s.selfServiceActiveServers(ctx, opts.UserID)...)

	// Depth limit (defense in depth): a sub-run never sees cmd/mcp-agent.
	if opts.SubAgent {
		activeServers = withoutAgentServers(activeServers)
	}
	return activeServers
}

// globalActiveServers lists every admin-configured MCP server enabled and
// in scope for agent (or every enabled one if agentActive is false) --
// split out of selectActiveServers to keep that function's own cognitive
// complexity down. Best-effort: a ListMCPServers error just means no
// global server this turn, never a failed one.
func (s *ChatService) globalActiveServers(ctx context.Context, agent domain.Agent, agentActive bool) []domain.MCPServer {
	if s.mcpServers == nil {
		return nil
	}
	all, err := s.mcpServers.ListMCPServers(ctx)
	if err != nil {
		return nil
	}
	var active []domain.MCPServer
	for _, srv := range all {
		if srv.Enabled && (!agentActive || agent.AllowsServer(srv.ID)) {
			active = append(active, srv)
		}
	}
	return active
}

// selfServiceActiveServers lists userID's own enabled "http"-transport MCP
// servers -- appended AFTER the global catalog, unconditionally, never
// filtered by agent.AllowsServer (personal servers aren't subject to an
// Agent's scope); global-first means a name collision favors the
// admin-configured server. Transport is force-checked to "http" here, not
// just trusted from storage -- "stdio" grants real command execution and
// must never reach a regular user's own config. srv.SelfService = true is
// a second, independent layer of that same defense, enforced by mcpclient
// itself. Best-effort, same as globalActiveServers. Split out of
// selectActiveServers for the same reason as globalActiveServers.
func (s *ChatService) selfServiceActiveServers(ctx context.Context, userID string) []domain.MCPServer {
	if userID == "" || s.userMCPServers == nil {
		return nil
	}
	own, err := s.userMCPServers.ListUserMCPServers(ctx, userID)
	if err != nil {
		return nil
	}
	var active []domain.MCPServer
	for _, srv := range own {
		if srv.Enabled && srv.Transport == "http" {
			srv.SelfService = true
			active = append(active, srv)
		}
	}
	return active
}

// ListAvailableTools discovers every MCP tool available to a turn with
// opts' agent scope, user and sub-agent depth -- the exact same
// activeServers selection Chat itself uses (see selectActiveServers) --
// but does ONLY that plus a bare discovery call: no completion, no
// history, no system prompt assembly, no ToolSettings filtering (the
// caller -- GET /chat/mcp-tools -- needs every tool, including one this
// chat has already turned off, so it can render that toggle's current
// state). Backs the new per-chat tool-settings panel's own data source.
func (s *ChatService) ListAvailableTools(ctx context.Context, opts ChatOptions) ([]domain.MCPTool, error) {
	// Deliberately the IsDefault row's own config, not the currently active
	// model's -- same as before this package's ChatEndpoint-into-ChatModel
	// merge, when this read a separate single-row ChatEndpoint store that
	// never varied with the active model either.
	model, err := s.chatModels.GetDefaultChatModel(ctx)
	if err != nil {
		return nil, err
	}
	if !model.Enabled {
		return nil, ports.ErrNoDefaultChatModel
	}
	if s.mcpTools == nil {
		return nil, nil
	}

	agentID := model.DefaultAgentID
	if opts.AgentID != "" {
		agentID = opts.AgentID
	}
	agent := s.resolveAgent(ctx, agentID)
	agentActive := agent.ID != ""
	activeServers := s.selectActiveServers(ctx, agent, agentActive, opts)
	if len(activeServers) == 0 {
		return nil, nil
	}

	env := s.buildMCPEnv(ctx, opts, effectiveWebSearch(opts), activeServers)
	session, tools := s.mcpTools.Open(ctx, activeServers, env)
	session.Close()
	if opts.SubAgent {
		tools = withoutAgentTools(tools)
	}
	return tools, nil
}

// buildLeadingMessages assembles the turn's leading system messages, in
// order: (1) the model's own persistent system prompt; (2) its
// SystemPromptAddition (when not blank); (3) the sub-agent prompt;
// (4) opts.UserCustomPrompt; (5) the active agent's own SystemPrompt (its
// Description is never sent); (6) each active server's own Prompt, as its
// own separate message, so it reaches the model before the first completion
// call; (7) when the Web toggle is off, the fixed noWebSystemPrompt, last.
// Built as one ordered slice so trimToBudget has a single well-defined
// leading run to keep intact. Extracted out of Chat as a self-contained
// chunk (see buildMCPEnv's doc comment for why): it only reads its
// parameters and accumulates into tokenUsage, which Chat still owns and
// passes in by pointer so the rest of the turn keeps seeing the running
// total.
func buildLeadingMessages(model domain.ChatModel, agent domain.Agent, activeServers []domain.MCPServer, opts ChatOptions, useWebSearch bool, tokenUsage *TokenUsage) []domain.ChatMessage {
	var leading []domain.ChatMessage
	if model.SystemPrompt != "" {
		msg := domain.ChatMessage{Role: domain.ChatRoleSystem, Content: model.SystemPrompt}
		leading = append(leading, msg)
		tokenUsage.GlobalPromptTokens = estimateTokens([]domain.ChatMessage{msg})
	}
	if strings.TrimSpace(model.SystemPromptAddition) != "" {
		msg := domain.ChatMessage{Role: domain.ChatRoleSystem, Content: model.SystemPromptAddition}
		leading = append(leading, msg)
		tokenUsage.GlobalPromptTokens += estimateTokens([]domain.ChatMessage{msg})
	}
	if opts.SubAgent {
		leading = append(leading, domain.ChatMessage{Role: domain.ChatRoleSystem, Content: subAgentSystemPrompt})
	}
	if opts.UserCustomPrompt != "" {
		msg := domain.ChatMessage{Role: domain.ChatRoleSystem, Content: opts.UserCustomPrompt}
		leading = append(leading, msg)
		tokenUsage.UserPromptTokens = estimateTokens([]domain.ChatMessage{msg})
	}
	if agent.SystemPrompt != "" {
		msg := domain.ChatMessage{Role: domain.ChatRoleSystem, Content: agent.SystemPrompt}
		leading = append(leading, msg)
		tokenUsage.AgentPromptTokens = estimateTokens([]domain.ChatMessage{msg})
	}
	for _, srv := range activeServers {
		if srv.Prompt != "" {
			msg := domain.ChatMessage{Role: domain.ChatRoleSystem, Content: srv.Prompt}
			leading = append(leading, msg)
			tokenUsage.ToolPromptTokens += estimateTokens([]domain.ChatMessage{msg})
		}
	}
	// Last on purpose: see noWebSystemPrompt. Counted as a global prompt, it is
	// built in and not admin- or user-editable.
	if !useWebSearch {
		msg := domain.ChatMessage{Role: domain.ChatRoleSystem, Content: noWebSystemPrompt}
		leading = append(leading, msg)
		tokenUsage.GlobalPromptTokens += estimateTokens([]domain.ChatMessage{msg})
	}
	return leading
}

// Preflight reports, without any network call to the GPU host or the chat
// backend, whether a turn could start right now: ErrNoDefaultChatModel
// when chat isn't configured (no IsDefault row, or that row is disabled),
// ErrChatModelSwitching while an admin-owned model switch is in progress.
// Same error identities as Chat, so restapi's mapping is shared. It
// deliberately does NOT call EnsureChatModel: that may reload the backend
// and belongs in the turn itself.
func (s *ChatService) Preflight(ctx context.Context) error {
	rec, _, err := s.applyActiveModel(ctx)
	if err != nil {
		return err
	}
	if s.ensurer != nil && rec.Switching(s.clock()) {
		return ports.ErrChatModelSwitching
	}
	return nil
}

// ModelSettings returns the settings of the model that would serve a turn
// right now (the IsDefault row or the active row, resolved exactly as Chat
// does) -- backs GET /chat/options. ErrNoDefaultChatModel when chat isn't
// configured (no IsDefault row, or that row is disabled).
func (s *ChatService) ModelSettings(ctx context.Context) (domain.ChatModelSettings, error) {
	_, model, err := s.applyActiveModel(ctx)
	if err != nil {
		return domain.ChatModelSettings{}, err
	}
	return model.Settings(), nil
}

// trimAnswer drops the blank lines reasoning-parsed models (vLLM
// --reasoning-parser) put around message.content: leading newlines only
// (leading spaces can be meaningful, e.g. an indented markdown code block
// or table on the first line) and all trailing whitespace. It runs where
// the answer is taken so a whitespace-only reply counts as empty for the
// force-final-answer fallback.
func trimAnswer(s string) string {
	return strings.TrimRight(strings.TrimLeft(s, "\r\n"), " \t\r\n")
}

// addVisionEnv adds cmd/mcp-vision's configuration to env, in place --
// nil-safe (s.visionSettings unwired just means neither var is added, so
// mcp-vision's own tools report themselves unconfigured, same convention
// as every other optional MCP integration here). A store error is
// logged and treated the same as "nothing configured," never fatal to
// the turn -- mirrors every other best-effort lookup in this method.
func (s *ChatService) addVisionEnv(ctx context.Context, env map[string]string) {
	if s.internalVisionAPIKey != "" {
		env["CHAT_VISION_INTERNAL_API_KEY"] = s.internalVisionAPIKey
	}
	if s.visionSettings == nil {
		return
	}
	vs, err := s.visionSettings.GetChatVisionSettings(ctx)
	if err != nil {
		return
	}
	if vs.SimilarityEnabled {
		env["VISION_SIMILARITY_ENABLED"] = "true"
		env["VISION_SIMILARITY_PROVIDER_ID"] = vs.SimilarityProviderID
	}
	if vs.CaptionEnabled {
		env["VISION_CAPTION_ENABLED"] = "true"
		env["VISION_CAPTION_BASE_URL"] = vs.CaptionBaseURL
		env["VISION_CAPTION_API_KEY"] = vs.CaptionAPIKey
		env["VISION_CAPTION_MODEL"] = vs.CaptionModel
	}
}

// addAudioEnv adds cmd/mcp-audio's configuration to env, in place --
// nil-safe, and a store error (including "never saved") leaves every var
// out so the transcribe tool reports itself not configured, never failing
// the turn. Same convention as addVisionEnv.
func (s *ChatService) addAudioEnv(ctx context.Context, env map[string]string) {
	if s.audioSettings == nil {
		return
	}
	as, err := s.audioSettings.GetChatAudioSettings(ctx)
	if err != nil || !as.TranscribeEnabled {
		return
	}
	env["AUDIO_TRANSCRIBE_ENABLED"] = "true"
	env["AUDIO_TRANSCRIBE_BASE_URL"] = as.TranscribeBaseURL
	env["AUDIO_TRANSCRIBE_MODEL"] = as.TranscribeModel
	env["AUDIO_TRANSCRIBE_API_KEY"] = as.TranscribeAPIKey
}

// resolveAgent looks up id (opts.AgentID or endpoint.DefaultAgentID) among
// configured agents, returning it only when found AND Enabled -- any
// other case (blank id, nil store, lookup error, unknown/disabled id)
// resolves to the zero domain.Agent, which Chat's agentActive treats as
// no agent active. Scans ListAgents since AgentStore has no single-row get.
func (s *ChatService) resolveAgent(ctx context.Context, id string) domain.Agent {
	if id == "" || s.agents == nil {
		return domain.Agent{}
	}
	agents, err := s.agents.ListAgents(ctx)
	if err != nil {
		return domain.Agent{}
	}
	for _, a := range agents {
		if a.ID == id && a.Enabled {
			return a
		}
	}
	return domain.Agent{}
}

// maxHookFollowUpRounds bounds how many tool-call rounds Chat runs -- a
// real cost bound, not just correctness. 4 covers web_search's suggested
// Prompt: one search plus 3 fetches to cross-verify. Keep in sync with
// that prompt text -- a smaller value silently drops the model's last
// permitted call (caught by the post-loop force-final-answer fallback).
const maxHookFollowUpRounds = 4

// maxHookOutputCharsForModel caps how much of each tool result's Output
// toolResultMessages feeds back into the follow-up call -- guards against
// a misbehaving MCP tool blowing up the prompt with unbounded text.
const maxHookOutputCharsForModel = 8000

func (s *ChatService) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// applyActiveModel reads the admin-activated chat model id and resolves the
// domain.ChatModel row that serves this turn -- unlike the former
// ChatEndpoint-era design, nothing is overlaid onto a separate singleton:
// every row (including the one flagged IsDefault) is already fully
// self-contained (its own BaseURL/APIKey/WebSearch*/SystemPrompt/
// DefaultAgentID alongside its model-dependent settings -- see
// domain.ChatModel's own doc comment), so the returned ChatModel IS what
// the turn uses, verbatim (Chat itself still sets the two runtime-only
// fields, EnableThinking and the per-turn Sampling override, on its own
// copy afterward).
//
// GetDefaultChatModel is always read first (cheap, single row) -- this is
// also where "chat not configured" (ErrNoDefaultChatModel, when no row is
// flagged IsDefault yet) or "the IsDefault row is disabled" surfaces. The
// full ListChatModels is only read when the active id names a specific,
// non-default row, matching domain.ResolveEffectiveChatModel's own
// "" == IsDefault row shortcut. A store error is returned, never swallowed
// into the default, so a DB blip can't make the self-heal reload the
// backend.
func (s *ChatService) applyActiveModel(ctx context.Context) (domain.ActiveChatModel, domain.ChatModel, error) {
	var rec domain.ActiveChatModel
	if s.activeModel != nil {
		var err error
		if rec, err = s.activeModel.GetActiveChatModel(ctx); err != nil {
			return domain.ActiveChatModel{}, domain.ChatModel{}, fmt.Errorf("reading active chat model: %w", err)
		}
	}
	def, err := s.chatModels.GetDefaultChatModel(ctx)
	if err != nil {
		return domain.ActiveChatModel{}, domain.ChatModel{}, err
	}
	if !def.Enabled {
		return domain.ActiveChatModel{}, domain.ChatModel{}, ports.ErrNoDefaultChatModel
	}
	if rec.ModelID == "" {
		return rec, def, nil
	}
	models, err := s.chatModels.ListChatModels(ctx)
	if err != nil {
		return domain.ActiveChatModel{}, domain.ChatModel{}, fmt.Errorf("listing chat models: %w", err)
	}
	eff := domain.ResolveEffectiveChatModel(rec.ModelID, models)
	if !eff.Resolved {
		log.Printf("chat: active chat model %q is unavailable, using the default %q", rec.ModelID, eff.Upstream)
		return rec, def, nil
	}
	for _, m := range models {
		if m.ID == eff.ModelID {
			return rec, m, nil
		}
	}
	// Can't happen: eff.Resolved means ResolveEffectiveChatModel itself just
	// found an enabled row with this exact ID in models.
	return rec, def, nil
}

// estimateTokens sums messages' char-count-based estimate (see
// domain.ApproxCharsPerToken) -- exact tokenization isn't worth it since
// trimToBudget drops whole messages at a time anyway.
func estimateTokens(messages []domain.ChatMessage) int {
	chars := 0
	for _, m := range messages {
		chars += len(m.Content)
	}
	return chars / domain.ApproxCharsPerToken
}

// toolDefinitionOverheadChars approximates the JSON wrapper a backend puts around each tool
// definition ({"type":"function","function":{"name":...,"description":...,"parameters":...}}).
const toolDefinitionOverheadChars = 60

// estimateToolTokens approximates the size of the tool definitions sent with a completion request,
// by the same char-count method as estimateTokens.
func estimateToolTokens(tools []domain.ToolDef) int {
	chars := 0
	for _, t := range tools {
		chars += len(t.Name) + len(t.Description) + len(t.Parameters) + toolDefinitionOverheadChars
	}
	return chars / domain.ApproxCharsPerToken
}

// trimToBudget drops the oldest messages, keeping every leading
// system-role message intact (see ChatService.Chat) and always keeping
// at least the most recent message even if it alone exceeds budget --
// otherwise nothing would be left to answer.
func trimToBudget(messages []domain.ChatMessage, maxTokens int) []domain.ChatMessage {
	if estimateTokens(messages) <= maxTokens {
		return messages
	}

	leadingSystem := 0
	for leadingSystem < len(messages) && messages[leadingSystem].Role == domain.ChatRoleSystem {
		leadingSystem++
	}
	system, rest := messages[:leadingSystem], messages[leadingSystem:]
	budget := maxTokens - estimateTokens(system)

	// Walk backward from the newest message, keeping as many as fit --
	// the newest is always kept (the `i != last` guard skips its check).
	start := len(rest)
	used := 0
	for i := len(rest) - 1; i >= 0; i-- {
		t := estimateTokens(rest[i : i+1])
		if i != len(rest)-1 && used+t > budget {
			break
		}
		used += t
		start = i
	}

	kept := make([]domain.ChatMessage, 0, len(system)+len(rest)-start)
	kept = append(kept, system...)
	kept = append(kept, rest[start:]...)
	return kept
}

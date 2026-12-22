// Package httpchat implements ports.ChatCompleter by calling an
// OpenAI-compatible chat-completions HTTP endpoint (a local inference server
// or a hosted API), mirroring httpembed's own house style for calling an
// OpenAI-compatible endpoint.
package httpchat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"searchengine/internal/adapters/netguard"
	"searchengine/internal/domain"
)

// requestTimeout is Complete's default per-call deadline, used whenever
// endpoint.CompletionTimeoutSeconds is <= 0 (unset) -- generous since chat
// completions (unlike a short embeddings call) can genuinely take a while,
// especially against a CPU-only local model or a self-hosted GPU host
// under concurrent load. Raised from an original 60s after a live report
// of "context deadline exceeded (Client.Timeout exceeded while awaiting
// headers)" against a self-hosted vLLM instance during a long, genuinely
// slow generation (not a stuck/hung request) -- 60s was too tight for a
// real answer, not just a degenerate one. See mcp-vision's own
// captionCallTimeout for the same class of fix on the separate
// vision-captioning HTTP call.
//
// One turn can chain multiple sequential completions (see
// completeDetectingLeakedToolCalls's own bounded retries plus the existing
// tool-calling follow-up loop), and this default bounds each individual
// call. The whole turn is bounded separately by restapi's chatJobMaxRuntime
// (10 minutes): a turn runs as a detached server-side job and no longer
// holds one HTTP request open, so nginx's proxy_read_timeout does not
// apply to it. Admin-configurable per endpoint/model
// (domain.ChatEndpoint.CompletionTimeoutSeconds).
const requestTimeout = 600 * time.Second

// maxHTTPClientTimeout is a generous safety ceiling on the shared
// *http.Client itself, well above any sane admin-configured
// CompletionTimeoutSeconds -- the actual, meaningful per-call deadline is
// always the context timeout Complete derives from the endpoint's own
// config (see completionTimeout), never this. This exists only so a
// context-wiring bug can't turn into a truly unbounded hang.
const maxHTTPClientTimeout = 30 * time.Minute

// maxResponseBytes caps how much of the HTTP response body is ever read --
// a safety bound against a misbehaving or malicious endpoint, not a real
// limit in practice for an ordinary chat completion.
const maxResponseBytes = 1 << 20

// Client calls an OpenAI-compatible POST {base_url}/chat/completions
// endpoint. Implements ports.ChatCompleter.
type Client struct {
	HTTPClient *http.Client
}

// New returns a Client with a sane default timeout when HTTPClient is left
// nil by the caller.
func New() *Client {
	return &Client{HTTPClient: defaultHTTPClient()}
}

// defaultHTTPClient is shared by New() and Complete/ModelMaxContextTokens'
// own nil-HTTPClient fallback -- its Transport routes every dial through
// netguard.ConfiguredEndpointDialContext, so even a redirect hop or a DNS
// answer that changes between check and connect can't land the connection
// on a blocked address (see the checkEndpointURL pre-request check below
// for why both layers exist).
func defaultHTTPClient() *http.Client {
	return &http.Client{Timeout: maxHTTPClientTimeout, Transport: netguard.ConfiguredEndpointTransport()}
}

// completionTimeout resolves endpoint's own configured per-call deadline,
// falling back to requestTimeout when unset (<= 0).
func completionTimeout(endpoint domain.ChatEndpoint) time.Duration {
	if endpoint.CompletionTimeoutSeconds > 0 {
		return time.Duration(endpoint.CompletionTimeoutSeconds) * time.Second
	}
	return requestTimeout
}

// checkEndpointURL rejects a BaseURL-derived URL that
// netguard.AllowedConfiguredEndpointIP blocks (link-local -- e.g. cloud
// metadata services -- multicast, or unspecified). BaseURL is
// admin-trusted, but this still guards against it ever pointing at a
// cloud metadata endpoint, by mistake or a compromised admin session.
func checkEndpointURL(rawURL string) error {
	if !netguard.ConfiguredEndpointURLAllowed(rawURL) {
		return fmt.Errorf("httpchat: endpoint URL is not allowed: %s", rawURL)
	}
	return nil
}

// wireChatMessage/wireToolCall/wireToolDef are this adapter's own wire
// shapes for the OpenAI-compatible tool-calling convention -- kept separate
// from domain.ChatMessage/ToolCall/ToolDef since the wire format nests a
// tool call's name/arguments under a "function" object the domain layer
// has no business knowing about. toWireMessages/fromWireMessage/toWireTools
// translate.
type wireToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type wireToolCall struct {
	ID       string               `json:"id"`
	Type     string               `json:"type"`
	Function wireToolCallFunction `json:"function"`
}

type wireChatMessage struct {
	Role       string         `json:"role"`
	Content    string         `json:"content"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
}

// mergeLeadingSystemMessages joins the run of system messages at the start of messages into
// one, separated by a blank line. ChatService sends the global prompt, the model's addition, the
// user's, the agent's and each server's prompt (and the no-web notice) as separate leading system
// messages, but some chat templates -- Qwen3.5/3.6's raises "System message must be at the
// beginning" -- accept exactly one system message, and a single one is valid for every backend.
// Empty system messages are dropped. A sequence with fewer than two leading system messages is
// returned unchanged.
func mergeLeadingSystemMessages(messages []domain.ChatMessage) []domain.ChatMessage {
	n := 0
	for n < len(messages) && messages[n].Role == domain.ChatRoleSystem {
		n++
	}
	if n < 2 {
		return messages
	}
	parts := make([]string, 0, n)
	for _, m := range messages[:n] {
		if m.Content != "" {
			parts = append(parts, m.Content)
		}
	}
	out := make([]domain.ChatMessage, 0, len(messages)-n+1)
	if len(parts) > 0 {
		out = append(out, domain.ChatMessage{Role: domain.ChatRoleSystem, Content: strings.Join(parts, "\n\n")})
	}
	return append(out, messages[n:]...)
}

// toWireMessages converts messages to the wire shape. The leading system messages become one
// (mergeLeadingSystemMessages). A system message anywhere after the conversation has started -- the
// "answer now" instruction of the forced final answer, the leaked-tool-call nudge -- is sent as a
// user message instead: chat templates such as Qwen3.5/3.6's raise "System message must be at the
// beginning" for it, and a user message carries the same instruction on every backend.
func toWireMessages(messages []domain.ChatMessage) []wireChatMessage {
	messages = mergeLeadingSystemMessages(messages)
	leading := 0
	for leading < len(messages) && messages[leading].Role == domain.ChatRoleSystem {
		leading++
	}
	out := make([]wireChatMessage, len(messages))
	for i, m := range messages {
		role := m.Role
		if i >= leading && role == domain.ChatRoleSystem {
			role = domain.ChatRoleUser
		}
		out[i] = wireChatMessage{Role: role, Content: m.Content, ToolCallID: m.ToolCallID}
		for _, tc := range m.ToolCalls {
			out[i].ToolCalls = append(out[i].ToolCalls, wireToolCall{
				ID:   tc.ID,
				Type: "function",
				Function: wireToolCallFunction{
					Name:      tc.Name,
					Arguments: tc.Arguments,
				},
			})
		}
	}
	return out
}

func fromWireMessage(w wireChatMessage) domain.ChatMessage {
	m := domain.ChatMessage{Role: w.Role, Content: w.Content, ToolCallID: w.ToolCallID}
	for _, tc := range w.ToolCalls {
		m.ToolCalls = append(m.ToolCalls, domain.ToolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: tc.Function.Arguments})
	}
	return m
}

type wireFunctionDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
}

type wireToolDef struct {
	Type     string          `json:"type"`
	Function wireFunctionDef `json:"function"`
}

// toWireTools returns nil, not an empty slice, for an empty tools list, so
// "tools,omitempty" actually omits the field -- some OpenAI-compatible
// servers reject an empty tools array or a tool_choice with no tools.
func toWireTools(tools []domain.ToolDef) []wireToolDef {
	if len(tools) == 0 {
		return nil
	}
	out := make([]wireToolDef, len(tools))
	for i, t := range tools {
		out[i] = wireToolDef{Type: "function", Function: wireFunctionDef{Name: t.Name, Description: t.Description, Parameters: t.Parameters}}
	}
	return out
}

type chatCompletionRequest struct {
	Model      string            `json:"model"`
	Messages   []wireChatMessage `json:"messages"`
	Tools      []wireToolDef     `json:"tools,omitempty"`
	ToolChoice string            `json:"tool_choice,omitempty"`
	// Optional sampling parameters (domain.ChatSampling). Pointer +
	// omitempty omits a field only when it is nil (unset, so the backend
	// applies its own default); an explicit 0 -- temperature 0, top_k 0 --
	// is still sent.
	Temperature *float64 `json:"temperature,omitempty"`
	TopP        *float64 `json:"top_p,omitempty"`
	TopK        *int     `json:"top_k,omitempty"`
	MaxTokens   *int     `json:"max_tokens,omitempty"`
	// ChatTemplateKwargs is the top-level chat_template_kwargs object both
	// vLLM accepts in the chat completions body. Sent only when the active
	// model supports the thinking switch (endpoint.EnableThinking non-nil).
	ChatTemplateKwargs map[string]any `json:"chat_template_kwargs,omitempty"`
}

// wireResponseMessage is an upstream assistant message including the
// reasoning fields. It is deliberately separate from wireChatMessage, which
// is also used for outgoing messages: reasoning is read from a response but
// never written into a request. vLLM names the field "reasoning" since the
// rename from "reasoning_content" (older vLLM versions); accept both, preferring reasoning_content when both are non-empty.
type wireResponseMessage struct {
	wireChatMessage
	// Typed any, not string: a server that sends a non-string value (an
	// object or array) must not fail the whole completion over a
	// display-only field; anything but a string is simply ignored.
	ReasoningContent any `json:"reasoning_content"`
	Reasoning        any `json:"reasoning"`
}

func (w wireResponseMessage) toDomain() domain.ChatMessage {
	m := fromWireMessage(w.wireChatMessage)
	reasoning, _ := w.ReasoningContent.(string)
	if reasoning == "" {
		reasoning, _ = w.Reasoning.(string)
	}
	m.Reasoning = domain.TruncateWithNote(reasoning, domain.MaxReasoningBytes)
	return m
}

type chatCompletionResponse struct {
	Choices []struct {
		Message wireResponseMessage `json:"message"`
	} `json:"choices"`
}

// Complete POSTs to {BaseURL}/chat/completions, parses an
// OpenAI-compatible response, and returns the first choice's message
// (content and/or tool_calls, plus the split-out reasoning text when the
// server returns one). A non-2xx status or empty choices is an error.
func (c *Client) Complete(ctx context.Context, endpoint domain.ChatEndpoint, messages []domain.ChatMessage, tools []domain.ToolDef) (domain.ChatMessage, error) {
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, completionTimeout(endpoint))
	defer cancel()

	reqPayload := chatCompletionRequest{
		Model: endpoint.Model, Messages: toWireMessages(messages), Tools: toWireTools(tools),
		Temperature: endpoint.Sampling.Temperature, TopP: endpoint.Sampling.TopP,
		TopK: endpoint.Sampling.TopK, MaxTokens: endpoint.Sampling.MaxOutputTokens,
	}
	if len(tools) > 0 {
		reqPayload.ToolChoice = "auto"
	}
	if endpoint.EnableThinking != nil {
		reqPayload.ChatTemplateKwargs = map[string]any{"enable_thinking": *endpoint.EnableThinking}
	}
	reqBody, err := json.Marshal(reqPayload)
	if err != nil {
		return domain.ChatMessage{}, fmt.Errorf("httpchat: encoding request: %w", err)
	}

	url := strings.TrimRight(endpoint.BaseURL, "/") + "/chat/completions"
	if err := checkEndpointURL(url); err != nil {
		return domain.ChatMessage{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(reqBody))
	if err != nil {
		return domain.ChatMessage{}, fmt.Errorf("httpchat: building request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if endpoint.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+endpoint.APIKey)
	}

	client := c.HTTPClient
	if client == nil {
		client = defaultHTTPClient()
	}

	resp, err := client.Do(req)
	if err != nil {
		return domain.ChatMessage{}, c.callError(parent, endpoint, "calling chat completions endpoint", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return domain.ChatMessage{}, c.callError(parent, endpoint, "reading response body", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return domain.ChatMessage{}, fmt.Errorf("httpchat: chat completions endpoint returned status %d: %s", resp.StatusCode, domain.TruncateWithEllipsis(domain.RedactSecret(string(body), endpoint.APIKey), 500))
	}

	var parsed chatCompletionResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return domain.ChatMessage{}, fmt.Errorf("httpchat: decoding response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return domain.ChatMessage{}, fmt.Errorf("httpchat: chat completions endpoint returned no choices")
	}
	return parsed.Choices[0].Message.toDomain(), nil
}

// callError wraps a failed call. When this call's own deadline expired while the caller's context
// is still alive, the model simply did not answer in time: say so, with the limit and where to
// raise it, instead of a bare "context deadline exceeded".
func (c *Client) callError(parent context.Context, endpoint domain.ChatEndpoint, doing string, err error) error {
	if errors.Is(err, context.DeadlineExceeded) && parent.Err() == nil {
		return fmt.Errorf("httpchat: the chat model did not answer within %s (raise this model's completion timeout in Chat settings): %w", completionTimeout(endpoint), err)
	}
	return fmt.Errorf("httpchat: %s: %w", doing, err)
}

type modelInfo struct {
	ID          string `json:"id"`
	MaxModelLen int    `json:"max_model_len"`
}

type modelsListResponse struct {
	Data []modelInfo `json:"data"`
}

// ModelMaxContextTokens GETs {BaseURL}/models and returns the entry
// matching endpoint.Model's max context length, as vLLM reports via
// "max_model_len" -- auto-fills
// MaxContextTokens instead of requiring an admin to hand-type it.
//
// ok is false, not an error, when the endpoint just doesn't report this
// (best-effort, never required for chat to work). Falls back to the
// response's first entry if none match by exact ID.
func (c *Client) ModelMaxContextTokens(ctx context.Context, endpoint domain.ChatEndpoint) (int, bool, error) {
	return c.modelMaxContextTokens(ctx, endpoint, true)
}

// ModelMaxContextTokensExact is ModelMaxContextTokens without the
// first-entry fallback: only an entry whose id equals endpoint.Model counts.
// A GPU host serves one model at a time, so for a model row that is not the
// served one the fallback would report another model's length.
func (c *Client) ModelMaxContextTokensExact(ctx context.Context, endpoint domain.ChatEndpoint) (int, bool, error) {
	return c.modelMaxContextTokens(ctx, endpoint, false)
}

func (c *Client) modelMaxContextTokens(ctx context.Context, endpoint domain.ChatEndpoint, fallbackToFirst bool) (int, bool, error) {
	url := strings.TrimRight(endpoint.BaseURL, "/") + "/models"
	if err := checkEndpointURL(url); err != nil {
		return 0, false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, false, fmt.Errorf("httpchat: building models request: %w", err)
	}
	if endpoint.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+endpoint.APIKey)
	}

	client := c.HTTPClient
	if client == nil {
		client = defaultHTTPClient()
	}

	resp, err := client.Do(req)
	if err != nil {
		return 0, false, fmt.Errorf("httpchat: calling models endpoint: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return 0, false, fmt.Errorf("httpchat: reading models response body: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, false, fmt.Errorf("httpchat: models endpoint returned status %d: %s", resp.StatusCode, domain.TruncateWithEllipsis(domain.RedactSecret(string(body), endpoint.APIKey), 500))
	}

	var parsed modelsListResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return 0, false, fmt.Errorf("httpchat: decoding models response: %w", err)
	}
	for _, m := range parsed.Data {
		if m.ID == endpoint.Model && m.MaxModelLen > 0 {
			return m.MaxModelLen, true, nil
		}
	}
	if fallbackToFirst && len(parsed.Data) > 0 && parsed.Data[0].MaxModelLen > 0 {
		return parsed.Data[0].MaxModelLen, true, nil
	}
	return 0, false, nil
}

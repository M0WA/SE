package domain

import (
	"fmt"
	"strings"
)

// Size limits for the display-only extras of a persisted assistant message
// (ChatMessage.Thinking / ChatMessage.ToolResults). They keep a stored chat
// bounded however much a model reasoned or a tool returned; every write path
// of a pinned chat enforces them (see SanitizeHistoryExtras).
const (
	// MaxThinkingBlockBytes bounds one thinking block's text: the source cap
	// (MaxReasoningBytes) plus room for the source's own truncation note, so a
	// block the source already capped passes unchanged.
	MaxThinkingBlockBytes = MaxReasoningBytes + 128
	// MaxThinkingBlocksPerMessage / MaxToolResultsPerMessage bound the count;
	// beyond them the oldest entries are dropped.
	MaxThinkingBlocksPerMessage = 20
	MaxToolResultsPerMessage    = 50
	// MaxToolResultFieldBytes bounds each of a tool result's arguments, output
	// and err; longer text is cut with a visible "... [truncated, N bytes
	// total]" marker.
	MaxToolResultFieldBytes = 16 << 10
	// MaxToolNameBytes bounds a tool result's tool_name.
	MaxToolNameBytes = 256
	// MaxMessageExtrasBytes is the total budget of one message's extras;
	// beyond it the oldest extras are dropped (thinking blocks first, then
	// tool results), never the answer.
	MaxMessageExtrasBytes = 256 << 10
	// MaxHistoryExtrasBytes is the same budget across a whole chat's history;
	// beyond it the extras of the oldest messages are dropped first.
	MaxHistoryExtrasBytes = 4 << 20
)

// ToolResultRecord is the persisted/display shape of one tool call's outcome
// on an assistant message -- the same JSON the chat job result's tool_results
// entries use.
type ToolResultRecord struct {
	ToolName  string `json:"tool_name"`
	Arguments string `json:"arguments,omitempty"`
	Output    string `json:"output,omitempty"`
	Err       string `json:"err,omitempty"`
	// Round mirrors ToolCallResult.Round -- see its own doc comment.
	Round int `json:"round"`
}

// ToolResultRecords converts a turn's tool outcomes to their persisted shape.
func ToolResultRecords(results []ToolCallResult) []ToolResultRecord {
	if len(results) == 0 {
		return nil
	}
	out := make([]ToolResultRecord, len(results))
	for i, r := range results {
		out[i] = ToolResultRecord{ToolName: r.ToolName, Arguments: r.Arguments, Output: r.Output, Err: r.Err, Round: r.Round}
	}
	return out
}

// HasExtras reports whether m carries thinking blocks or tool results.
func (m ChatMessage) HasExtras() bool {
	return len(m.Thinking) > 0 || len(m.ToolResults) > 0
}

// WithoutExtras returns m with the display-only extras removed.
func (m ChatMessage) WithoutExtras() ChatMessage {
	m.Thinking, m.ToolResults = nil, nil
	return m
}

// StripMessageExtras removes the display-only extras from every message, so
// what reaches a model prompt (and its token budgeting) can never contain
// them. It returns messages itself when none carries extras, else a copy.
func StripMessageExtras(messages []ChatMessage) []ChatMessage {
	found := false
	for _, m := range messages {
		if m.HasExtras() {
			found = true
			break
		}
	}
	if !found {
		return messages
	}
	out := make([]ChatMessage, len(messages))
	for i, m := range messages {
		out[i] = m.WithoutExtras()
	}
	return out
}

// TruncateWithin caps s at maxBytes INCLUDING its marker: longer text is cut
// on a character boundary and gets a visible "... [truncated, N bytes total]"
// marker. Unlike TruncateWithNote the result never exceeds maxBytes, which
// makes it idempotent -- text it already truncated passes through unchanged
// when a stored chat is saved again.
func TruncateWithin(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	note := fmt.Sprintf("... [truncated, %d bytes total]", len(s))
	keep := maxBytes - len(note)
	if keep < 0 {
		keep = 0
	}
	return cutAtRuneBoundary(s, keep) + note
}

// extrasSize is the byte count the budgets are measured in.
func (m ChatMessage) extrasSize() int {
	n := 0
	for _, b := range m.Thinking {
		n += len(b.Text)
	}
	for _, r := range m.ToolResults {
		n += len(r.ToolName) + len(r.Arguments) + len(r.Output) + len(r.Err)
	}
	return n
}

// SanitizeMessageExtras bounds m's extras: they are dropped entirely unless m
// is an assistant message; blank thinking blocks and nameless tool results are
// dropped; each text is cut to its limit; at most MaxThinkingBlocksPerMessage /
// MaxToolResultsPerMessage newest entries stay; and when the total still
// exceeds MaxMessageExtrasBytes the oldest extras go first (thinking blocks,
// then tool results). The answer (Content) is never touched. The operation is
// idempotent. The returned message shares no extras slices with m.
// sanitizeThinkingBlocks drops a blank-text block, assigns a round to one
// that didn't have one (1-indexed position), truncates its text, and caps
// the result to MaxThinkingBlocksPerMessage newest entries -- extracted out
// of SanitizeMessageExtras to keep that function's own cognitive complexity
// down.
func sanitizeThinkingBlocks(in []ReasoningBlock) []ReasoningBlock {
	var thinking []ReasoningBlock
	for i, b := range in {
		if strings.TrimSpace(b.Text) == "" {
			continue
		}
		round := b.Round
		if round < 1 {
			round = i + 1
		}
		thinking = append(thinking, ReasoningBlock{Round: round, Text: TruncateWithin(b.Text, MaxThinkingBlockBytes)})
	}
	if len(thinking) > MaxThinkingBlocksPerMessage {
		thinking = thinking[len(thinking)-MaxThinkingBlocksPerMessage:]
	}
	return thinking
}

// sanitizeToolResults drops a nameless result, assigns a round to one that
// didn't have one, truncates every field, and caps the result to
// MaxToolResultsPerMessage newest entries -- extracted out of
// SanitizeMessageExtras.
func sanitizeToolResults(in []ToolResultRecord) []ToolResultRecord {
	var results []ToolResultRecord
	for i, r := range in {
		if r.ToolName == "" {
			continue
		}
		round := r.Round
		if round < 1 {
			round = i + 1
		}
		results = append(results, ToolResultRecord{
			ToolName:  TruncateWithin(r.ToolName, MaxToolNameBytes),
			Arguments: TruncateWithin(r.Arguments, MaxToolResultFieldBytes),
			Output:    TruncateWithin(r.Output, MaxToolResultFieldBytes),
			Err:       TruncateWithin(r.Err, MaxToolResultFieldBytes),
			Round:     round,
		})
	}
	if len(results) > MaxToolResultsPerMessage {
		results = results[len(results)-MaxToolResultsPerMessage:]
	}
	return results
}

func SanitizeMessageExtras(m ChatMessage) ChatMessage {
	if m.Role != ChatRoleAssistant {
		return m.WithoutExtras()
	}
	m.Thinking = sanitizeThinkingBlocks(m.Thinking)
	m.ToolResults = sanitizeToolResults(m.ToolResults)
	for m.extrasSize() > MaxMessageExtrasBytes {
		if len(m.Thinking) > 0 {
			m.Thinking = m.Thinking[1:]
		} else {
			m.ToolResults = m.ToolResults[1:]
		}
	}
	if len(m.Thinking) == 0 {
		m.Thinking = nil
	}
	if len(m.ToolResults) == 0 {
		m.ToolResults = nil
	}
	return m
}

// SanitizeHistoryExtras applies SanitizeMessageExtras to every message and
// then keeps the whole chat's extras within MaxHistoryExtrasBytes by clearing
// the oldest messages' extras first. It returns a new slice (nil stays nil).
func SanitizeHistoryExtras(history []ChatMessage) []ChatMessage {
	if history == nil {
		return nil
	}
	out := make([]ChatMessage, len(history))
	total := 0
	for i, m := range history {
		out[i] = SanitizeMessageExtras(m)
		total += out[i].extrasSize()
	}
	for i := 0; total > MaxHistoryExtrasBytes && i < len(out); i++ {
		total -= out[i].extrasSize()
		out[i] = out[i].WithoutExtras()
	}
	return out
}

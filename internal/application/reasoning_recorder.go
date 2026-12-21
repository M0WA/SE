package application

import (
	"context"
	"strings"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// reasoningRecorder wraps one turn's ports.ChatCompleter: it moves each
// completion's ChatMessage.Reasoning into blocks and clears it from the
// message it returns, so the thinking text never rides along on a message
// that is later appended to a follow-up prompt, counted by estimateTokens or
// trimToBudget, or handed on in any other way. Every Complete call of the
// turn goes through it (tool rounds, leaked-tool-call retries, the forced
// final answer), numbering them in order. Used from one turn's goroutine
// only, so it needs no lock.
type reasoningRecorder struct {
	inner ports.ChatCompleter
	// discard drops the reasoning instead of recording it (sub-agent runs:
	// their output reaches the parent as answer text only).
	discard bool
	calls   int
	blocks  []domain.ReasoningBlock
}

func (r *reasoningRecorder) Complete(ctx context.Context, endpoint domain.ChatEndpoint, messages []domain.ChatMessage, tools []domain.ToolDef) (domain.ChatMessage, error) {
	msg, err := r.inner.Complete(ctx, endpoint, messages, tools)
	if err != nil {
		return msg, err
	}
	r.calls++
	if !r.discard && strings.TrimSpace(msg.Reasoning) != "" {
		r.blocks = append(r.blocks, domain.ReasoningBlock{Round: r.calls, Text: msg.Reasoning})
	}
	msg.Reasoning = ""
	return msg, nil
}

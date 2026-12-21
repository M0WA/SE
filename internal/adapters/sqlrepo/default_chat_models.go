package sqlrepo

import (
	"context"
	"fmt"

	"searchengine/internal/domain"
)

// defaultChatModels is the starter allow-list of switchable chat models: the
// two models this repo's .deb ships gpu-control units for (see
// packaging/gpu-control: llama-chat.service and vllm-chat-huihui.service).
// Model is the upstream model id, which MUST equal the id the matching unit
// serves (--alias / --served-model-name) and the id mapped to that unit in
// GPU_CONTROL_CHAT_MODELS -- default_chat_models_test.go pins all three
// together. IDs are fixed literals (valid domain.SlugIDPattern values), not
// domain.NewChatModelID-minted, since SeedDefaultChatModels only ever runs
// against an empty table (no existing-ID set to dedupe against).
//
// MaxContextTokens is seeded explicitly (24576) rather than left at 0
// ("no trimming"): both units serve a 32768-token context (llama.cpp:
// "-c 32768" in llama-chat.service; vLLM: "--max-model-len 32768" in
// vllm-chat-huihui.service), and domain.AutoMaxContextTokens(32768) reserves
// 25% of it for the completion, i.e. 24576. Seeding goes through
// CreateChatModel, which never runs the admin API's auto-detect probe, so 0
// would persist as "no trimming"; and llama.cpp's /v1/models does not report
// a max_model_len to probe anyway. default_chat_models_test.go pins the
// number to the two unit files. Sampling is left unset (nil) and the
// timeout at 0 (httpchat default): no vendor recommendation is recorded in
// this repo, so every backend keeps its own defaults.
//
// The built-in "Default" entry (the ChatEndpoint's own Model) is not a row
// and is never seeded.
//
// ThinkingSupported/ThinkingDefault: both shipped Qwen3.6 models are
// reasoning models whose chat template takes enable_thinking. Heretic
// (llama.cpp) defaults to off, Huihui (vLLM) to on. migrateChatModelColumns
// backfills these two rows once on an already-seeded database.
const (
	seedHereticID           = "qwen3_6_27b_heretic"
	seedHuihuiID            = "huihui_qwen3_6_27b_u"
	seedThinkingDefaultOnID = seedHuihuiID
)

var defaultChatModels = []domain.ChatModel{
	{
		ID:       seedHereticID,
		Name:     "Qwen3.6 27B Heretic (llama.cpp)",
		Model:    "Youssofal/Qwen3.6-27B-Abliterated-Heretic-Uncensored-GGUF",
		Enabled:  true,
		Position: 10,

		MaxContextTokens: 24576,

		ThinkingSupported: true, ThinkingDefault: false,
	},
	{
		ID:       seedHuihuiID,
		Name:     "Huihui Qwen3.6 27B (vLLM)",
		Model:    "huihui-ai/Huihui-Qwen3.6-27B-abliterated",
		Enabled:  true,
		Position: 20,

		MaxContextTokens: 24576,

		ThinkingSupported: true, ThinkingDefault: true,
	},
}

// SeedDefaultChatModels inserts defaultChatModels only when the chat_models
// table is completely empty -- the same count-based pattern as
// SeedDefaultAgents, so deleting (or disabling/editing) any one seeded row
// sticks across restarts as long as one row remains. Caveat: deleting every
// row back to zero re-seeds both on the next cmd/admin start.
//
// Deliberately NOT wired into migrate(): cmd/admin's main() calls this once;
// search/crawl never do, and test repositories stay empty unless they call
// it themselves.
func (r *Repository) SeedDefaultChatModels(ctx context.Context) error {
	var count int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_models`).Scan(&count); err != nil {
		return fmt.Errorf("counting chat models: %w", err)
	}
	if count > 0 {
		return nil
	}
	for _, m := range defaultChatModels {
		if err := r.CreateChatModel(ctx, m); err != nil {
			return fmt.Errorf("seeding default chat model %q: %w", m.ID, err)
		}
	}
	return nil
}

package sqlrepo

import (
	"context"
	"fmt"

	"searchengine/internal/domain"
)

// defaultChatModels is the starter allow-list of switchable chat models: the
// two models this repo's .deb ships gpu-control units for (see
// packaging/gpu-control: vllm-chat-heretic.service and
// vllm-chat-huihui.service; both build on the base vllm-chat.service).
// Model is the upstream model id, which MUST equal the id the matching unit
// serves (--served-model-name) and the id mapped to that unit in
// GPU_CONTROL_CHAT_MODELS -- default_chat_models_test.go pins both
// together. IDs are fixed literals (valid domain.SlugIDPattern values), not
// domain.NewChatModelID-minted, since SeedDefaultChatModels only ever runs
// against an empty table (no existing-ID set to dedupe against).
//
// MaxContextTokens is seeded explicitly (24576) rather than left at 0
// ("no trimming"): both units serve a 32768-token context ("--max-model-len
// 32768" in vllm-chat-heretic.service and vllm-chat-huihui.service), and
// domain.AutoMaxContextTokens(32768) reserves 25% of it for the completion,
// i.e. 24576. Seeding goes through CreateChatModel, which never runs the
// admin API's auto-detect probe, so 0 would persist as "no trimming".
// default_chat_models_test.go pins the number to the unit files. Sampling is
// left unset (nil) and the timeout at 0 (httpchat default): no vendor
// recommendation is recorded in this repo, so every backend keeps its own
// defaults.
//
// seedHereticID is flagged IsDefault=true: a brand-new instance has no
// chat_endpoint row to promote (see Repository.mergeChatEndpointIntoChatModels),
// so SeedDefaultChatModels is the only other place a fresh deployment's
// chat_models table ever gets its required IsDefault row from. Picking the
// first one (rather than inventing a third, unlisted "Default" entry the
// way the former singleton ChatEndpoint was) keeps every row fully
// equivalent from the start -- an admin can freely re-point IsDefault at
// huihui or a later row instead, the same as on any other instance.
//

// ThinkingSupported: both shipped Qwen3.6 models are reasoning models whose
// chat template takes enable_thinking -- thinking defaults on for every user
// on both (domain.ChatModel.Settings ignores ThinkingDefault entirely and
// always mirrors ThinkingSupported; the literal below is vestigial, kept
// only because the column still exists). migrateChatModelColumns backfills
// the Huihui row's ThinkingSupported once on an already-seeded database; the
// Heretic row needs no backfill, since it is only ever created by
// SeedDefaultChatModels on an empty table, i.e. after the thinking columns
// exist.
//
// seedHereticID is "heretic_qwen3_6_27b", not "qwen3_6_27b_heretic_vllm":
// domain.SlugIDPattern allows at most 20 characters and the longer form has 24.
const (
	seedHereticID           = "heretic_qwen3_6_27b"
	seedHuihuiID            = "huihui_qwen3_6_27b_u"
	seedThinkingDefaultOnID = seedHuihuiID
)

var defaultChatModels = []domain.ChatModel{
	{
		ID:       seedHereticID,
		Name:     "Qwen3.6 27B Heretic (vLLM)",
		Model:    "Youssofal/Qwen3.6-27B-Abliterated-Heretic-Uncensored-BF16",
		Enabled:  true,
		Position: 10,

		IsDefault: true,

		MaxContextTokens: 24576,

		ThinkingSupported: true,
	},
	{
		ID:       seedHuihuiID,
		Name:     "Huihui Qwen3.6 27B (vLLM)",
		Model:    "huihui-ai/Huihui-Qwen3.6-27B-abliterated",
		Enabled:  true,
		Position: 20,

		MaxContextTokens: 24576,

		ThinkingSupported: true,
	},
}

// SeedDefaultChatModels inserts defaultChatModels only when the chat_models
// table is completely empty -- the same count-based pattern as
// SeedDefaultAgents, so deleting (or disabling/editing) any one seeded row
// sticks across restarts as long as one row remains. Caveat: deleting every
// row back to zero re-seeds all of them on the next cmd/admin start.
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

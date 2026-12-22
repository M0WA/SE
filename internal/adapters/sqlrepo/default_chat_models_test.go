package sqlrepo_test

import (
	"context"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"searchengine/internal/domain"
)

func TestSeedDefaultChatModels_PopulatesAFreshEmptyDatabase(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()

	if err := repo.SeedDefaultChatModels(ctx); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got, err := repo.ListChatModels(ctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []domain.ChatModel{
		{ID: "qwen3_6_27b_heretic", Name: "Qwen3.6 27B Heretic (llama.cpp)", Model: "Youssofal/Qwen3.6-27B-Abliterated-Heretic-Uncensored-GGUF", Enabled: true, Position: 10, MaxContextTokens: 24576, ThinkingSupported: true, ThinkingDefault: false},
		{ID: "heretic_qwen3_6_27b", Name: "Qwen3.6 27B Heretic (vLLM)", Model: "Youssofal/Qwen3.6-27B-Abliterated-Heretic-Uncensored-BF16", Enabled: true, Position: 15, MaxContextTokens: 24576, ThinkingSupported: true, ThinkingDefault: false},
		{ID: "huihui_qwen3_6_27b_u", Name: "Huihui Qwen3.6 27B (vLLM)", Model: "huihui-ai/Huihui-Qwen3.6-27B-abliterated", Enabled: true, Position: 20, MaxContextTokens: 24576, ThinkingSupported: true, ThinkingDefault: true},
	}
	if len(got) != len(want) {
		t.Fatalf("expected %d seeded chat models, got %d: %+v", len(want), len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d: got %+v, want %+v", i, got[i], want[i])
		}
		if !domain.SlugIDPattern.MatchString(got[i].ID) {
			t.Errorf("seeded id %q does not match domain.SlugIDPattern", got[i].ID)
		}
	}
}

func TestSeedDefaultChatModels_NoOpWhenAnyRowExists(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	if err := repo.CreateChatModel(ctx, domain.ChatModel{ID: "mine", Name: "Mine", Model: "m", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := repo.SeedDefaultChatModels(ctx); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got, err := repo.ListChatModels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "mine" {
		t.Fatalf("expected seeding skipped with a pre-existing row, got %+v", got)
	}
}

// TestSeedDefaultChatModels_DeletingOneThenReseedingLeavesItDeleted proves an
// admin's delete sticks across a restart (a second seed call).
func TestSeedDefaultChatModels_DeletingOneThenReseedingLeavesItDeleted(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	if err := repo.SeedDefaultChatModels(ctx); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteChatModel(ctx, "huihui_qwen3_6_27b_u"); err != nil {
		t.Fatal(err)
	}
	if err := repo.SeedDefaultChatModels(ctx); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got, err := repo.ListChatModels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "qwen3_6_27b_heretic" || got[1].ID != "heretic_qwen3_6_27b" {
		t.Fatalf("expected the deleted row to stay deleted, got %+v", got)
	}
}

func TestSeedDefaultChatModels_CountErrorSurfaces(t *testing.T) {
	repo := newTestRepo(t)
	_ = repo.Close()
	if err := repo.SeedDefaultChatModels(context.Background()); err == nil {
		t.Fatal("expected an error from a closed database")
	}
}

// TestSeedDefaultChatModels_UpstreamIDsMatchGPUControlPackaging pins the seed
// to the units and example env this .deb ships: each seeded upstream model id
// must be served by its unit and appear mapped to that unit in the
// gpu-control.env GPU_CONTROL_CHAT_MODELS example.
func TestSeedDefaultChatModels_UpstreamIDsMatchGPUControlPackaging(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	if err := repo.SeedDefaultChatModels(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := repo.ListChatModels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	unitFor := map[string]string{
		"qwen3_6_27b_heretic":  "llama-chat.service",
		"heretic_qwen3_6_27b":  "vllm-chat-heretic.service",
		"huihui_qwen3_6_27b_u": "vllm-chat-huihui.service",
	}
	envBytes, err := os.ReadFile("../../../packaging/gpu-control/gpu-control.env")
	if err != nil {
		t.Fatal(err)
	}
	env := string(envBytes)
	for _, m := range got {
		unit, ok := unitFor[m.ID]
		if !ok {
			t.Fatalf("no unit expectation for seeded id %q", m.ID)
		}
		unitBytes, err := os.ReadFile("../../../packaging/gpu-control/" + unit)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(unitBytes), m.Model) {
			t.Errorf("%s does not serve upstream id %q", unit, m.Model)
		}
		pair := regexp.QuoteMeta(m.Model + "=" + unit)
		if !regexp.MustCompile(`(?m)^#\s+GPU_CONTROL_CHAT_MODELS=.*` + pair).MatchString(env) {
			t.Errorf("gpu-control.env example GPU_CONTROL_CHAT_MODELS lacks %q", m.Model+"="+unit)
		}
	}
}

// TestSeedDefaultChatModels_ContextBudgetMatchesServedContext pins each
// seeded MaxContextTokens to the context length its gpu-control unit serves
// (llama.cpp "-c N", vLLM "--max-model-len N") minus the completion reserve.
func TestSeedDefaultChatModels_ContextBudgetMatchesServedContext(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	if err := repo.SeedDefaultChatModels(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := repo.ListChatModels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	flag := map[string]*regexp.Regexp{
		"llama-chat.service":        regexp.MustCompile(`\s-c\s+(\d+)\b`),
		"vllm-chat-heretic.service": regexp.MustCompile(`--max-model-len\s+(\d+)\b`),
		"vllm-chat-huihui.service":  regexp.MustCompile(`--max-model-len\s+(\d+)\b`),
	}
	unitFor := map[string]string{
		"qwen3_6_27b_heretic":  "llama-chat.service",
		"heretic_qwen3_6_27b":  "vllm-chat-heretic.service",
		"huihui_qwen3_6_27b_u": "vllm-chat-huihui.service",
	}
	for _, m := range got {
		unit := unitFor[m.ID]
		unitBytes, err := os.ReadFile("../../../packaging/gpu-control/" + unit)
		if err != nil {
			t.Fatal(err)
		}
		match := flag[unit].FindSubmatch(unitBytes)
		if match == nil {
			t.Fatalf("%s: no context flag found", unit)
		}
		served, err := strconv.Atoi(string(match[1]))
		if err != nil {
			t.Fatal(err)
		}
		if want := domain.AutoMaxContextTokens(served); m.MaxContextTokens != want {
			t.Errorf("%s: seeded MaxContextTokens %d, want %d (served context %d minus reserve)", m.ID, m.MaxContextTokens, want, served)
		}
		if m.CompletionTimeoutSeconds != 0 || m.SystemPromptAddition != "" || m.Sampling != (domain.ChatSampling{}) {
			t.Errorf("%s: only the context budget is seeded, got %+v", m.ID, m)
		}
	}
}

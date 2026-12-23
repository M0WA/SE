package domain_test

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"searchengine/internal/domain"
)

func TestTruncateWithin(t *testing.T) {
	if got := domain.TruncateWithin("short", 100); got != "short" {
		t.Errorf("short text changed: %q", got)
	}
	long := strings.Repeat("é", 100) // 200 bytes, 2 per rune
	cut := domain.TruncateWithin(long, 81)
	if len(cut) > 81 || !utf8.ValidString(cut) {
		t.Errorf("len %d valid=%v: %q", len(cut), utf8.ValidString(cut), cut)
	}
	if !strings.HasSuffix(cut, "... [truncated, 200 bytes total]") {
		t.Errorf("no visible marker: %q", cut)
	}
	if again := domain.TruncateWithin(cut, 81); again != cut {
		t.Errorf("not idempotent: %q", again)
	}
	// A cap smaller than the marker keeps nothing but the marker.
	if got := domain.TruncateWithin(strings.Repeat("x", 100), 5); got != "... [truncated, 100 bytes total]" {
		t.Errorf("tiny cap: %q", got)
	}
}

func TestToolResultRecords(t *testing.T) {
	if got := domain.ToolResultRecords(nil); got != nil {
		t.Errorf("nil in -> %v", got)
	}
	got := domain.ToolResultRecords([]domain.ToolCallResult{{ToolName: "t", ToolCallID: "id-1", Arguments: "{}", Output: "o", Err: "e"}})
	if len(got) != 1 || got[0] != (domain.ToolResultRecord{ToolName: "t", Arguments: "{}", Output: "o", Err: "e"}) {
		t.Errorf("got %+v", got)
	}
}

func TestStripMessageExtras(t *testing.T) {
	plain := []domain.ChatMessage{{Role: "user", Content: "q"}, {Role: "assistant", Content: "a"}}
	if got := domain.StripMessageExtras(plain); &got[0] != &plain[0] {
		t.Error("extras-free input must be returned as is")
	}
	rich := []domain.ChatMessage{
		{Role: "user", Content: "q"},
		{Role: "assistant", Content: "a", Thinking: []domain.ReasoningBlock{{Round: 1, Text: "t"}}, ToolResults: []domain.ToolResultRecord{{ToolName: "x"}}},
	}
	got := domain.StripMessageExtras(rich)
	if got[1].HasExtras() || got[1].Content != "a" || got[0].Content != "q" {
		t.Errorf("got %+v", got)
	}
	if !rich[1].HasExtras() {
		t.Error("the input slice must not be modified")
	}
	if domain.StripMessageExtras(nil) != nil {
		t.Error("nil stays nil")
	}
}

func TestChatMessageJSONShape(t *testing.T) {
	m := domain.ChatMessage{
		Role: "assistant", Content: "a",
		Thinking:    []domain.ReasoningBlock{{Round: 2, Text: "think"}},
		ToolResults: []domain.ToolResultRecord{{ToolName: "web_search", Arguments: `{"q":1}`, Output: "out", Round: 1}},
		Reasoning:   "never serialized",
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"role":"assistant","content":"a","thinking":[{"round":2,"text":"think"}],"tool_results":[{"tool_name":"web_search","arguments":"{\"q\":1}","output":"out","round":1}]}`
	if string(b) != want {
		t.Errorf("got  %s\nwant %s", b, want)
	}
	plain, _ := json.Marshal(domain.ChatMessage{Role: "user", Content: "q"})
	if string(plain) != `{"role":"user","content":"q"}` {
		t.Errorf("plain message grew fields: %s", plain)
	}
}

func TestSanitizeMessageExtras_NonAssistantLosesExtras(t *testing.T) {
	m := domain.SanitizeMessageExtras(domain.ChatMessage{Role: "user", Content: "q", Thinking: []domain.ReasoningBlock{{Round: 1, Text: "t"}}})
	if m.HasExtras() || m.Content != "q" {
		t.Errorf("got %+v", m)
	}
}

func TestSanitizeMessageExtras_DropsBlankAndNamelessAndFixesRound(t *testing.T) {
	m := domain.SanitizeMessageExtras(domain.ChatMessage{
		Role: "assistant", Content: "a",
		Thinking:    []domain.ReasoningBlock{{Round: 1, Text: " \n"}, {Round: 0, Text: "kept"}, {Round: 7, Text: "kept 2"}},
		ToolResults: []domain.ToolResultRecord{{ToolName: ""}, {ToolName: "ok", Output: "o"}},
	})
	if len(m.Thinking) != 2 || m.Thinking[0].Round != 2 || m.Thinking[1].Round != 7 {
		t.Errorf("thinking = %+v", m.Thinking)
	}
	if len(m.ToolResults) != 1 || m.ToolResults[0].ToolName != "ok" {
		t.Errorf("tool results = %+v", m.ToolResults)
	}
	empty := domain.SanitizeMessageExtras(domain.ChatMessage{Role: "assistant", Content: "a", Thinking: []domain.ReasoningBlock{{Round: 1, Text: ""}}})
	if empty.Thinking != nil || empty.ToolResults != nil {
		t.Errorf("empty extras must be nil: %+v", empty)
	}
}

func TestSanitizeMessageExtras_FieldLimitsAndMarker(t *testing.T) {
	big := strings.Repeat("日", 10000) // 30000 bytes
	m := domain.SanitizeMessageExtras(domain.ChatMessage{
		Role: "assistant", Content: "answer",
		Thinking:    []domain.ReasoningBlock{{Round: 1, Text: strings.Repeat("t", domain.MaxThinkingBlockBytes+500)}},
		ToolResults: []domain.ToolResultRecord{{ToolName: strings.Repeat("n", 400), Arguments: big, Output: big, Err: big}},
	})
	if len(m.Thinking[0].Text) > domain.MaxThinkingBlockBytes || !strings.Contains(m.Thinking[0].Text, "[truncated, ") {
		t.Errorf("thinking not bounded: %d", len(m.Thinking[0].Text))
	}
	r := m.ToolResults[0]
	for name, v := range map[string]string{"arguments": r.Arguments, "output": r.Output, "err": r.Err} {
		if len(v) > domain.MaxToolResultFieldBytes || !utf8.ValidString(v) || !strings.HasSuffix(v, "... [truncated, 30000 bytes total]") {
			t.Errorf("%s: len %d valid %v", name, len(v), utf8.ValidString(v))
		}
	}
	if len(r.ToolName) > domain.MaxToolNameBytes {
		t.Errorf("tool name len %d", len(r.ToolName))
	}
	if m.Content != "answer" {
		t.Errorf("answer touched: %q", m.Content)
	}
	if again := domain.SanitizeMessageExtras(m); !equalJSON(again, m) {
		t.Error("sanitizing twice must change nothing")
	}
}

func TestSanitizeMessageExtras_CountCapsKeepNewest(t *testing.T) {
	var th []domain.ReasoningBlock
	for i := 1; i <= 25; i++ {
		th = append(th, domain.ReasoningBlock{Round: i, Text: "t"})
	}
	var tr []domain.ToolResultRecord
	for i := 0; i < 60; i++ {
		tr = append(tr, domain.ToolResultRecord{ToolName: strings.Repeat("n", 1) + string(rune('a'+i%26)), Output: string(rune('0' + i%10))})
	}
	m := domain.SanitizeMessageExtras(domain.ChatMessage{Role: "assistant", Content: "a", Thinking: th, ToolResults: tr})
	if len(m.Thinking) != domain.MaxThinkingBlocksPerMessage || m.Thinking[0].Round != 6 || m.Thinking[19].Round != 25 {
		t.Errorf("thinking = %+v", m.Thinking)
	}
	// The kept slice starts at tr[10] (the oldest 10 of 60 were dropped); round defaults to the
	// entry's position in the original (pre-truncation) slice, 1-based -- tr[10] is index 10, so
	// round 11.
	if len(m.ToolResults) != domain.MaxToolResultsPerMessage ||
		m.ToolResults[0].ToolName != tr[10].ToolName || m.ToolResults[0].Output != tr[10].Output || m.ToolResults[0].Round != 11 {
		t.Errorf("tool results kept = %+v", m.ToolResults[0])
	}
}

func TestSanitizeMessageExtras_ByteBudgetDropsOldestThinkingThenToolResults(t *testing.T) {
	var th []domain.ReasoningBlock
	for i := 1; i <= 8; i++ { // 8 x 40000 = 320000 > 262144
		th = append(th, domain.ReasoningBlock{Round: i, Text: strings.Repeat(string(rune('0'+i)), 40000)})
	}
	m := domain.SanitizeMessageExtras(domain.ChatMessage{Role: "assistant", Content: "a", Thinking: th, ToolResults: []domain.ToolResultRecord{{ToolName: "keep", Output: "o"}}})
	if len(m.Thinking) != 6 || m.Thinking[0].Round != 3 || m.Thinking[5].Round != 8 {
		t.Errorf("oldest blocks must go first: %d blocks, first round %d", len(m.Thinking), m.Thinking[0].Round)
	}
	if len(m.ToolResults) != 1 {
		t.Errorf("tool results dropped while thinking was left to drop")
	}
	// Tool results alone over budget: the oldest results go once no thinking is left.
	var tr []domain.ToolResultRecord
	for i := 0; i < 20; i++ { // 20 x (3 x 16384) ~ 983040
		f := strings.Repeat("x", domain.MaxToolResultFieldBytes)
		tr = append(tr, domain.ToolResultRecord{ToolName: "t" + string(rune('a'+i)), Arguments: f, Output: f, Err: f})
	}
	m = domain.SanitizeMessageExtras(domain.ChatMessage{Role: "assistant", Content: "a", ToolResults: tr})
	if len(m.ToolResults) == 0 || len(m.ToolResults) >= 20 || m.ToolResults[len(m.ToolResults)-1].ToolName != "tt" {
		t.Errorf("kept %d tool results", len(m.ToolResults))
	}
	if m.Thinking != nil {
		t.Errorf("thinking = %+v", m.Thinking)
	}
}

func TestSanitizeHistoryExtras(t *testing.T) {
	if domain.SanitizeHistoryExtras(nil) != nil {
		t.Error("nil stays nil")
	}
	in := []domain.ChatMessage{{Role: "user", Content: "q"}, {Role: "assistant", Content: "a", Thinking: []domain.ReasoningBlock{{Round: 1, Text: "t"}}}}
	out := domain.SanitizeHistoryExtras(in)
	if len(out) != 2 || len(out[1].Thinking) != 1 {
		t.Fatalf("got %+v", out)
	}
	out[1].Thinking[0].Text = "changed"
	if in[1].Thinking[0].Text != "t" {
		t.Error("the result must not alias the input's extras")
	}
}

func TestSanitizeHistoryExtras_WholeHistoryBudgetDropsOldestMessagesFirst(t *testing.T) {
	var history []domain.ChatMessage
	for i := 0; i < 30; i++ { // 30 x 200000 = 6 MB > 4 MiB
		history = append(history, domain.ChatMessage{
			Role: "assistant", Content: "answer " + string(rune('a'+i%26)),
			Thinking: []domain.ReasoningBlock{
				{Round: 1, Text: strings.Repeat("x", 50000)}, {Round: 2, Text: strings.Repeat("y", 50000)},
				{Round: 3, Text: strings.Repeat("z", 50000)}, {Round: 4, Text: strings.Repeat("w", 50000)},
			},
		})
	}
	out := domain.SanitizeHistoryExtras(history)
	total, firstKept := 0, -1
	for i, m := range out {
		if m.Content != history[i].Content {
			t.Fatalf("answer %d changed", i)
		}
		for _, b := range m.Thinking {
			total += len(b.Text)
		}
		if firstKept < 0 && m.HasExtras() {
			firstKept = i
		}
	}
	if total > domain.MaxHistoryExtrasBytes || firstKept <= 0 || !out[29].HasExtras() {
		t.Errorf("total %d, first message keeping extras %d", total, firstKept)
	}
	for _, m := range out[:firstKept] {
		if m.HasExtras() {
			t.Error("a message older than the first kept one still has extras")
		}
	}
}

func equalJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

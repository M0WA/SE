package application

import (
	"context"
	"errors"
	"testing"

	"searchengine/internal/domain"
)

var writeFileTool = domain.ToolDef{Name: "write_file"}

var errBoom = errors.New("boom")

func TestDetectLeakedToolCall_NoTagPresent(t *testing.T) {
	if detectLeakedToolCall("just a normal answer", []domain.ToolDef{writeFileTool}) {
		t.Error("expected no detection for plain content with no tag")
	}
}

func TestDetectLeakedToolCall_ValidBlockMatchingOfferedTool(t *testing.T) {
	content := `<tool_call>` + "\n" + `{"name": "write_file", "arguments": {"filename": "a.txt"}}` + "\n" + `</tool_call>`
	if !detectLeakedToolCall(content, []domain.ToolDef{writeFileTool}) {
		t.Error("expected detection for a valid block naming an offered tool")
	}
}

func TestDetectLeakedToolCall_NoToolsOffered(t *testing.T) {
	content := `<tool_call>` + "\n" + `{"name": "write_file", "arguments": {}}` + "\n" + `</tool_call>`
	if detectLeakedToolCall(content, nil) {
		t.Error("expected no detection when no tools were offered at all")
	}
}

func TestDetectLeakedToolCall_NameNotOffered(t *testing.T) {
	content := `<tool_call>` + "\n" + `{"name": "delete_everything", "arguments": {}}` + "\n" + `</tool_call>`
	if detectLeakedToolCall(content, []domain.ToolDef{writeFileTool}) {
		t.Error("expected no detection for a name that wasn't offered this turn")
	}
}

func TestDetectLeakedToolCall_MalformedJSON(t *testing.T) {
	content := "<tool_call>\nnot valid json\n</tool_call>"
	if detectLeakedToolCall(content, []domain.ToolDef{writeFileTool}) {
		t.Error("expected no detection for malformed JSON")
	}
}

func TestDetectLeakedToolCall_MissingName(t *testing.T) {
	content := `<tool_call>` + "\n" + `{"arguments": {"filename": "a.txt"}}` + "\n" + `</tool_call>`
	if detectLeakedToolCall(content, []domain.ToolDef{writeFileTool}) {
		t.Error("expected no detection for a block with no name")
	}
}

func TestDetectLeakedToolCall_UnclosedButValidJSON(t *testing.T) {
	content := `<tool_call>` + "\n" + `{"name": "write_file", "arguments": {}}`
	if !detectLeakedToolCall(content, []domain.ToolDef{writeFileTool}) {
		t.Error("expected detection for valid JSON even without a closing tag")
	}
}

// TestDetectLeakedToolCall_UnclosedButNameStillExtractable covers a block
// truncated by max_tokens before the "arguments" object ever completes
// (no closing tag at all) -- still detected, via the same regex fallback
// that recovers a malformed-but-real name from broken arguments
// elsewhere (see TestDetectLeakedToolCall_MalformedArgumentsButExtractableName):
// a truncated attempt is just as much evidence of genuine intent as a
// malformed one, and the nudge never depends on the arguments parsing
// either way.
func TestDetectLeakedToolCall_UnclosedButNameStillExtractable(t *testing.T) {
	content := `<tool_call>` + "\n" + `{"name": "write_file", "arguments": {"filename": "a`
	if !detectLeakedToolCall(content, []domain.ToolDef{writeFileTool}) {
		t.Error("expected detection via the regex fallback even for an unclosed, truncated block")
	}
}

// TestDetectLeakedToolCall_UnclosedWithNoExtractableNameEither covers a
// block truncated so early that not even the name field ever completed
// -- genuinely nothing to detect.
func TestDetectLeakedToolCall_UnclosedWithNoExtractableNameEither(t *testing.T) {
	content := `<tool_call>` + "\n" + `{"nam`
	if detectLeakedToolCall(content, []domain.ToolDef{writeFileTool}) {
		t.Error("expected no detection when not even the name field is extractable")
	}
}

func TestDetectLeakedToolCall_InsideCodeFence(t *testing.T) {
	content := "For example:\n```\n<tool_call>\n" + `{"name": "write_file", "arguments": {}}` + "\n</tool_call>\n```"
	if detectLeakedToolCall(content, []domain.ToolDef{writeFileTool}) {
		t.Error("expected no detection for a block inside a code fence")
	}
}

// TestDetectLeakedToolCall_LiteralNewlineInsideJSONStringValue reproduces
// the exact live failure this whole mitigation initially missed: the
// model's own leaked JSON embeds a real multi-line document as a string
// value using a literal newline BYTE, not the "\n" escape sequence --
// technically invalid JSON that a spec-compliant parser (encoding/json
// included) correctly rejects on its own. Without
// repairRawControlCharsInJSONStrings, this never gets detected at all
// (confirmed live: 0/6 real chat attempts triggered the nudge before this
// fix landed, each completing in ~1x a single completion's latency, not
// ~2x -- direct evidence no retry ever fired).
func TestDetectLeakedToolCall_LiteralNewlineInsideJSONStringValue(t *testing.T) {
	content := "<tool_call>\n" +
		`{"name": "write_file", "arguments": {"filename": "cv.docx", "content": "---` + "\n" +
		`title: Sample CV` + "\n" +
		`---` + "\n\n" +
		`## Summary` + "\n" +
		`Experienced engineer."}}` + "\n</tool_call>"
	if !detectLeakedToolCall(content, []domain.ToolDef{writeFileTool}) {
		t.Error("expected detection despite a literal newline embedded inside the JSON string value")
	}
}

var runPythonTool = domain.ToolDef{Name: "run_python"}

// TestDetectLeakedToolCall_MalformedArgumentsButExtractableName reproduces
// a second exact live failure the newline-repair fix alone didn't catch
// (confirmed live: 6 of 8 real attempts at the exact same sandbox
// file_ids scenario): the model relaying Python code containing an
// already-escaped quote (print(open(\"sample.txt\").read())) over-escapes
// the backslash again for the JSON layer, producing a genuinely
// unparseable "arguments" object -- Go's own encoding/json fails with
// "Expecting ',' delimiter" partway through it. The block's "name" field
// itself, appearing earlier and undamaged, must still be found via the
// regex fallback (leakedToolCallNamePattern) even though the block as a
// whole never parses as valid JSON.
func TestDetectLeakedToolCall_MalformedArgumentsButExtractableName(t *testing.T) {
	content := "<tool_call>\n" +
		`{"name": "run_python", "arguments": {"code": "print(open(\\"sample.txt\\").read())", "file_ids": ["abc123"]}}` +
		"\n</tool_call>"
	if !detectLeakedToolCall(content, []domain.ToolDef{runPythonTool}) {
		t.Error("expected detection via the regex name-extraction fallback despite genuinely malformed arguments JSON")
	}
}

func TestDetectLeakedToolCall_AfterAClosedCodeFence(t *testing.T) {
	content := "Some code:\n```\nfmt.Println(1)\n```\n<tool_call>\n" +
		`{"name": "write_file", "arguments": {}}` + "\n</tool_call>"
	if !detectLeakedToolCall(content, []domain.ToolDef{writeFileTool}) {
		t.Error("expected detection after an earlier, already-closed code fence")
	}
}

func TestRepairRawControlCharsInJSONStrings_EscapesLiteralNewlineInsideString(t *testing.T) {
	in := `{"a": "line one` + "\n" + `line two"}`
	want := `{"a": "line one\nline two"}`
	if got := repairRawControlCharsInJSONStrings(in); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRepairRawControlCharsInJSONStrings_EscapesCarriageReturnAndTabInsideString(t *testing.T) {
	in := "{\"a\": \"one\ttwo\rthree\"}"
	want := `{"a": "one\ttwo\rthree"}`
	if got := repairRawControlCharsInJSONStrings(in); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRepairRawControlCharsInJSONStrings_LeavesAlreadyEscapedSequencesAlone(t *testing.T) {
	in := `{"a": "already escaped\nnewline"}`
	if got := repairRawControlCharsInJSONStrings(in); got != in {
		t.Errorf("expected an already-valid escape sequence left untouched, got %q", got)
	}
}

func TestRepairRawControlCharsInJSONStrings_LeavesWhitespaceOutsideStringsAlone(t *testing.T) {
	in := "{\n  \"a\": \"b\"\n}"
	if got := repairRawControlCharsInJSONStrings(in); got != in {
		t.Errorf("expected structural whitespace outside strings left untouched, got %q", got)
	}
}

func TestRepairRawControlCharsInJSONStrings_HandlesEscapedQuoteWithoutEndingStringEarly(t *testing.T) {
	in := `{"a": "she said \"hi` + "\n" + `there\""}`
	want := `{"a": "she said \"hi\nthere\""}`
	if got := repairRawControlCharsInJSONStrings(in); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// fakeLeakDetectionCompleter is a minimal ports.ChatCompleter fake for
// unit-testing completeDetectingLeakedToolCalls directly, distinct from
// chat_service_test.go's fakeChatCompleter since it needs its own simple
// per-call response queue plus an error trigger keyed to a specific call
// index (the retry call, not the first).
type fakeLeakDetectionCompleter struct {
	responses []domain.ChatMessage
	errAt     int // -1 means never
	calls     [][]domain.ChatMessage
	callCount int
}

func (f *fakeLeakDetectionCompleter) Complete(ctx context.Context, endpoint domain.ChatEndpoint, messages []domain.ChatMessage, tools []domain.ToolDef) (domain.ChatMessage, error) {
	f.calls = append(f.calls, messages)
	idx := f.callCount
	f.callCount++
	if idx == f.errAt {
		return domain.ChatMessage{}, errBoom
	}
	if idx >= len(f.responses) {
		idx = len(f.responses) - 1
	}
	return f.responses[idx], nil
}

func TestCompleteDetectingLeakedToolCalls_NoLeakReturnsFirstResponseUnchanged(t *testing.T) {
	svc := &ChatService{completer: &fakeLeakDetectionCompleter{
		responses: []domain.ChatMessage{plainMessage("a normal answer")},
		errAt:     -1,
	}}
	messages := []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "hi"}}
	msg, gotMessages, err := completeDetectingLeakedToolCalls(context.Background(), svc.completer, domain.ChatEndpoint{}, messages, []domain.ToolDef{writeFileTool})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if msg.Content != "a normal answer" {
		t.Errorf("expected the plain answer unchanged, got %q", msg.Content)
	}
	if len(gotMessages) != len(messages) {
		t.Errorf("expected message history unchanged when no leak detected, got %d messages", len(gotMessages))
	}
}

func TestCompleteDetectingLeakedToolCalls_LeakDetectedRetriesWithNudge(t *testing.T) {
	leaked := plainMessage(`<tool_call>` + "\n" + `{"name": "write_file", "arguments": {"filename": "a.txt"}}` + "\n" + `</tool_call>`)
	realCall := toolCallMessage("call_1", "write_file", argsJSON("filename", "a.txt"))
	completer := &fakeLeakDetectionCompleter{responses: []domain.ChatMessage{leaked, realCall}, errAt: -1}
	svc := &ChatService{completer: completer}

	messages := []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "write a file"}}
	msg, gotMessages, err := completeDetectingLeakedToolCalls(context.Background(), svc.completer, domain.ChatEndpoint{}, messages, []domain.ToolDef{writeFileTool})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(msg.ToolCalls) != 1 || msg.ToolCalls[0].Name != "write_file" {
		t.Fatalf("expected the retry's real ToolCall returned, got %+v", msg)
	}
	if completer.callCount != 2 {
		t.Fatalf("expected exactly 2 completer calls (original + one retry), got %d", completer.callCount)
	}
	if len(gotMessages) != len(messages)+2 {
		t.Fatalf("expected history extended by the leaked message + nudge, got %d messages", len(gotMessages))
	}
	nudgeMsg := gotMessages[len(gotMessages)-1]
	if nudgeMsg.Role != domain.ChatRoleSystem || nudgeMsg.Content != leakedToolCallNudge {
		t.Fatalf("expected the last history message to be the nudge, got %+v", nudgeMsg)
	}
}

// TestCompleteDetectingLeakedToolCalls_SecondRetrySucceeds proves the
// budget is genuinely maxLeakedToolCallRetries attempts, not just one --
// confirmed live this is necessary: a single retry alone still left the
// model re-leaking on its own nudged retry in half of a 6-attempt live
// sample, so the loop must be able to try more than once.
func TestCompleteDetectingLeakedToolCalls_SecondRetrySucceeds(t *testing.T) {
	leaked := plainMessage(`<tool_call>` + "\n" + `{"name": "write_file", "arguments": {"filename": "a.txt"}}` + "\n" + `</tool_call>`)
	realCall := toolCallMessage("call_1", "write_file", argsJSON("filename", "a.txt"))
	completer := &fakeLeakDetectionCompleter{responses: []domain.ChatMessage{leaked, leaked, realCall}, errAt: -1}
	svc := &ChatService{completer: completer}

	messages := []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "write a file"}}
	msg, gotMessages, err := completeDetectingLeakedToolCalls(context.Background(), svc.completer, domain.ChatEndpoint{}, messages, []domain.ToolDef{writeFileTool})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(msg.ToolCalls) != 1 || msg.ToolCalls[0].Name != "write_file" {
		t.Fatalf("expected the second retry's real ToolCall returned, got %+v", msg)
	}
	if completer.callCount != 3 {
		t.Fatalf("expected exactly 3 completer calls (original + two retries), got %d", completer.callCount)
	}
	if len(gotMessages) != len(messages)+4 {
		t.Fatalf("expected history extended by both leaked messages + both nudges, got %d messages", len(gotMessages))
	}
}

// TestCompleteDetectingLeakedToolCalls_ExhaustsRetryBudgetStillLeaking
// proves a model that keeps leaking on every attempt doesn't loop forever
// -- the budget is exhausted and the last (still-leaking) message is
// returned as a best-effort result rather than retrying indefinitely.
func TestCompleteDetectingLeakedToolCalls_ExhaustsRetryBudgetStillLeaking(t *testing.T) {
	leaked := plainMessage(`<tool_call>` + "\n" + `{"name": "write_file", "arguments": {"filename": "a.txt"}}` + "\n" + `</tool_call>`)
	completer := &fakeLeakDetectionCompleter{responses: []domain.ChatMessage{leaked, leaked, leaked, leaked}, errAt: -1}
	svc := &ChatService{completer: completer}

	messages := []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "write a file"}}
	msg, _, err := completeDetectingLeakedToolCalls(context.Background(), svc.completer, domain.ChatEndpoint{}, messages, []domain.ToolDef{writeFileTool})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(msg.ToolCalls) != 0 || msg.Content != leaked.Content {
		t.Fatalf("expected the last still-leaking message returned as best-effort, got %+v", msg)
	}
	if completer.callCount != 1+maxLeakedToolCallRetries {
		t.Fatalf("expected exactly %d completer calls (original + %d retries), got %d",
			1+maxLeakedToolCallRetries, maxLeakedToolCallRetries, completer.callCount)
	}
}

func TestCompleteDetectingLeakedToolCalls_LeakDetectedButModelDeclinesOnRetry(t *testing.T) {
	leaked := plainMessage(`<tool_call>` + "\n" + `{"name": "write_file", "arguments": {}}` + "\n" + `</tool_call>`)
	declined := plainMessage("Never mind, I wasn't actually trying to call anything.")
	completer := &fakeLeakDetectionCompleter{responses: []domain.ChatMessage{leaked, declined}, errAt: -1}
	svc := &ChatService{completer: completer}

	messages := []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "hi"}}
	msg, _, err := completeDetectingLeakedToolCalls(context.Background(), svc.completer, domain.ChatEndpoint{}, messages, []domain.ToolDef{writeFileTool})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if msg.Content != "Never mind, I wasn't actually trying to call anything." || len(msg.ToolCalls) != 0 {
		t.Fatalf("expected the model's declined-normally answer, got %+v", msg)
	}
}

func TestCompleteDetectingLeakedToolCalls_FirstCallErrors(t *testing.T) {
	completer := &fakeLeakDetectionCompleter{responses: nil, errAt: 0}
	svc := &ChatService{completer: completer}
	messages := []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "hi"}}
	_, gotMessages, err := completeDetectingLeakedToolCalls(context.Background(), svc.completer, domain.ChatEndpoint{}, messages, []domain.ToolDef{writeFileTool})
	if err == nil {
		t.Fatal("expected the first call's error to propagate")
	}
	if len(gotMessages) != len(messages) {
		t.Errorf("expected original messages returned unchanged on error, got %d", len(gotMessages))
	}
}

func TestCompleteDetectingLeakedToolCalls_RetryCallErrorsIsBestEffort(t *testing.T) {
	leaked := plainMessage(`<tool_call>` + "\n" + `{"name": "write_file", "arguments": {}}` + "\n" + `</tool_call>`)
	completer := &fakeLeakDetectionCompleter{responses: []domain.ChatMessage{leaked}, errAt: 1}
	svc := &ChatService{completer: completer}
	messages := []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "hi"}}
	msg, gotMessages, err := completeDetectingLeakedToolCalls(context.Background(), svc.completer, domain.ChatEndpoint{}, messages, []domain.ToolDef{writeFileTool})
	if err != nil {
		t.Fatalf("expected a failed retry to be best-effort, not propagate an error, got %v", err)
	}
	if msg.Content != leaked.Content {
		t.Errorf("expected the original leaked-looking message kept when the retry itself errors, got %+v", msg)
	}
	if len(gotMessages) != len(messages) {
		t.Errorf("expected original messages kept when the retry errors, got %d", len(gotMessages))
	}
}

// TestChatService_LeakedToolCallOnFirstResponseNudgedIntoRealCall proves
// the full ChatService.Chat wiring: a first response shaped like a leaked
// tool call (the confirmed-live vLLM/hermes bug) gets nudged into a real
// tool_calls response, which then runs exactly like any other genuine
// tool call -- populating ToolResults and driving a normal follow-up.
func TestChatService_LeakedToolCallOnFirstResponseNudgedIntoRealCall(t *testing.T) {
	endpoints := &fakeChatEndpointStore{endpoint: domain.ChatEndpoint{Enabled: true}}
	leaked := plainMessage(`<tool_call>` + "\n" +
		`{"name": "web_search", "arguments": {"query": "golang release notes"}}` + "\n" + `</tool_call>`)
	completer := &fakeChatCompleter{responses: []domain.ChatMessage{
		leaked,
		toolCallMessage("call_1", "web_search", argsJSON("query", "golang release notes")),
		plainMessage("Go 1.26 was just released."),
	}}
	servers := &fakeMCPServerStore{servers: []domain.MCPServer{
		{ID: "1", Name: "web", Transport: "stdio", Command: "mcp-web", Enabled: true},
	}}
	provider := &fakeMCPToolProvider{
		tools:   []domain.MCPTool{mcpTool("web_search", "Search the web.")},
		session: &fakeMCPSession{outputs: map[string]string{"web_search": "top result"}},
	}
	svc := NewChatService(endpoints, completer, servers, provider, nil, nil, nil, VisionConfig{Settings: nil, InternalAPIKey: ""})

	history := []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "search for golang release notes"}}
	result, err := svc.Chat(context.Background(), history, ChatOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Answer != "Go 1.26 was just released." {
		t.Errorf("expected the real follow-up's answer, got %q", result.Answer)
	}
	if len(result.ToolResults) != 1 || result.ToolResults[0].ToolName != "web_search" {
		t.Fatalf("expected 1 real web_search tool result, got %v", result.ToolResults)
	}
	if completer.callCount != 3 {
		t.Fatalf("expected 3 completer calls (leaked attempt, nudged retry, post-tool follow-up), got %d", completer.callCount)
	}
}

// TestChatService_LeakedToolCallDeclinedByModelAnswersNormally proves a
// model that, once nudged, does NOT actually make a real call (e.g. it
// was only echoing/quoting text, never genuinely attempting one) simply
// answers normally -- no tool ever runs, and no error results.
func TestChatService_LeakedToolCallDeclinedByModelAnswersNormally(t *testing.T) {
	endpoints := &fakeChatEndpointStore{endpoint: domain.ChatEndpoint{Enabled: true}}
	leaked := plainMessage(`<tool_call>` + "\n" +
		`{"name": "web_search", "arguments": {"query": "x"}}` + "\n" + `</tool_call>`)
	completer := &fakeChatCompleter{responses: []domain.ChatMessage{
		leaked,
		plainMessage("Sorry, I wasn't actually trying to search for anything."),
	}}
	servers := &fakeMCPServerStore{servers: []domain.MCPServer{
		{ID: "1", Name: "web", Transport: "stdio", Command: "mcp-web", Enabled: true},
	}}
	provider := &fakeMCPToolProvider{
		tools:   []domain.MCPTool{mcpTool("web_search", "Search the web.")},
		session: &fakeMCPSession{outputs: map[string]string{}},
	}
	svc := NewChatService(endpoints, completer, servers, provider, nil, nil, nil, VisionConfig{Settings: nil, InternalAPIKey: ""})

	history := []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "hi"}}
	result, err := svc.Chat(context.Background(), history, ChatOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Answer != "Sorry, I wasn't actually trying to search for anything." {
		t.Errorf("expected the declined-normally answer, got %q", result.Answer)
	}
	if len(result.ToolResults) != 0 {
		t.Errorf("expected no tool results when the model declines on retry, got %v", result.ToolResults)
	}
	if completer.callCount != 2 {
		t.Fatalf("expected exactly 2 completer calls (leaked attempt + nudged retry, no tool round), got %d", completer.callCount)
	}
}

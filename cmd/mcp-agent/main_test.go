package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// connectedTestServer wires newServer's mcp.Server to a real mcp.Client over
// an in-memory transport, mirroring cmd/mcp-files' own test helper -- exercises
// each tool exactly as a real chat turn would, through CallTool.
func connectedTestServer(t *testing.T, c *client) *mcp.ClientSession {
	t.Helper()
	server := newServer(c)
	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1"}, nil)
	serverTransport, clientTransport := mcp.NewInMemoryTransports()

	ctx := context.Background()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("connecting server: %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })

	clientSession, err := mcpClient.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("connecting client: %v", err)
	}
	t.Cleanup(func() { _ = clientSession.Close() })
	return clientSession
}

func textContent(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	if len(result.Content) != 1 {
		t.Fatalf("expected 1 content block, got %d: %+v", len(result.Content), result.Content)
	}
	tc, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected text content, got %T", result.Content[0])
	}
	return tc.Text
}

func testClient(baseURL, token string, mod ...func(*limits)) *client {
	cfg := defaultLimits()
	for _, m := range mod {
		m(&cfg)
	}
	return newClient(baseURL, token, cfg)
}

func callTool(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	result, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("unexpected protocol error: %v", err)
	}
	return result
}

// answerServer replies to every run request with `answer for <task>`.
func answerServer(t *testing.T, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			hits.Add(1)
		}
		var body runRequest
		_ = json.NewDecoder(r.Body).Decode(&body)
		_ = json.NewEncoder(w).Encode(runResponse{Answer: "answer for " + body.Task})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestAskAgent_Success(t *testing.T) {
	var gotPath, gotMethod, gotAuth, gotCT string
	var gotBody runRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotMethod = r.URL.Path, r.Method
		gotAuth, gotCT = r.Header.Get("Authorization"), r.Header.Get("Content-Type")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_, _ = w.Write([]byte(`{"answer":"42","agent_id":"a1","tool_calls":2}`))
	}))
	defer srv.Close()

	cs := connectedTestServer(t, testClient(srv.URL, "tok-123"))
	result := callTool(t, cs, "ask_agent", map[string]any{"task": "what is 6*7?", "agent": "math"})
	if result.IsError {
		t.Fatalf("expected success, got error: %s", textContent(t, result))
	}
	if got := textContent(t, result); got != "42" {
		t.Errorf("answer = %q, want 42", got)
	}
	if gotPath != "/account/api/agent/run" || gotMethod != http.MethodPost {
		t.Errorf("unexpected request %s %s", gotMethod, gotPath)
	}
	if gotAuth != "Bearer tok-123" {
		t.Errorf("Authorization = %q", gotAuth)
	}
	if gotCT != "application/json" {
		t.Errorf("Content-Type = %q", gotCT)
	}
	if gotBody.Task != "what is 6*7?" || gotBody.Agent != "math" {
		t.Errorf("body = %+v", gotBody)
	}
}

func TestAskAgent_OmitsEmptyAgent(t *testing.T) {
	var raw map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&raw)
		_, _ = w.Write([]byte(`{"answer":"ok"}`))
	}))
	defer srv.Close()

	cs := connectedTestServer(t, testClient(srv.URL, "tok"))
	callTool(t, cs, "ask_agent", map[string]any{"task": "x"})
	if _, present := raw["agent"]; present {
		t.Errorf("empty agent must be omitted, body = %v", raw)
	}
}

func TestAskAgent_NoTokenIsToolError(t *testing.T) {
	var hits atomic.Int32
	srv := answerServer(t, &hits)
	cs := connectedTestServer(t, testClient(srv.URL, ""))
	for name, args := range map[string]map[string]any{
		"ask_agent":  {"task": "x"},
		"ask_agents": {"tasks": []any{map[string]any{"task": "x"}}},
	} {
		result := callTool(t, cs, name, args)
		if !result.IsError {
			t.Fatalf("%s: expected an error result without a token", name)
		}
		if got := textContent(t, result); !strings.Contains(got, "signed-in") {
			t.Errorf("%s: error %q should mention a signed-in user", name, got)
		}
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("no token must make zero HTTP calls, got %d", n)
	}
}

func TestAskAgent_ServerErrorsPassThrough(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
	}{
		{http.StatusUnauthorized, "invalid or expired token"},
		{http.StatusTooManyRequests, "too many concurrent sub-agents"},
		{http.StatusBadRequest, "unknown agent \"zed\" (enabled: alpha, beta)"},
		{http.StatusGatewayTimeout, "sub-agent timed out"},
	} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, tc.body, tc.status)
			}))
			defer srv.Close()
			cs := connectedTestServer(t, testClient(srv.URL, "tok"))
			result := callTool(t, cs, "ask_agent", map[string]any{"task": "x"})
			if !result.IsError {
				t.Fatal("expected an error result")
			}
			got := textContent(t, result)
			want := fmt.Sprintf("sub-agent failed: server returned %d: %s", tc.status, tc.body)
			if got != want {
				t.Errorf("error = %q, want %q", got, want)
			}
		})
	}
}

func TestAskAgent_ErrorBodyLimited(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, strings.Repeat("e", 3*maxErrorBodyBytes), http.StatusBadGateway)
	}))
	defer srv.Close()
	cs := connectedTestServer(t, testClient(srv.URL, "tok"))
	result := callTool(t, cs, "ask_agent", map[string]any{"task": "x"})
	if got := textContent(t, result); len(got) > maxErrorBodyBytes+100 {
		t.Errorf("error body not limited: %d bytes", len(got))
	}
}

func TestAskAgent_BlankTask(t *testing.T) {
	var hits atomic.Int32
	srv := answerServer(t, &hits)
	cs := connectedTestServer(t, testClient(srv.URL, "tok"))
	for _, task := range []string{"", "   \n\t"} {
		result := callTool(t, cs, "ask_agent", map[string]any{"task": task})
		if !result.IsError || !strings.Contains(textContent(t, result), "task must not be empty") {
			t.Errorf("task %q: expected empty-task error, got %+v", task, result)
		}
	}
	if hits.Load() != 0 {
		t.Error("blank task must not reach the server")
	}
}

func TestAskAgent_EmptyAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"answer":"  "}`))
	}))
	defer srv.Close()
	cs := connectedTestServer(t, testClient(srv.URL, "tok"))
	result := callTool(t, cs, "ask_agent", map[string]any{"task": "x"})
	if result.IsError || textContent(t, result) != noAnswerText {
		t.Errorf("got %+v / %q", result.IsError, textContent(t, result))
	}
}

func TestAskAgent_TruncatesWithNote(t *testing.T) {
	long := strings.Repeat("a", 100)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(runResponse{Answer: long})
	}))
	defer srv.Close()
	cs := connectedTestServer(t, testClient(srv.URL, "tok", func(l *limits) { l.maxAnswerChars = 40 }))
	result := callTool(t, cs, "ask_agent", map[string]any{"task": "x"})
	want := strings.Repeat("a", 40) + "... [truncated, 100 bytes total]"
	if got := textContent(t, result); result.IsError || got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestAskAgent_BadResponseBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not json"))
	}))
	defer srv.Close()
	cs := connectedTestServer(t, testClient(srv.URL, "tok"))
	result := callTool(t, cs, "ask_agent", map[string]any{"task": "x"})
	if !result.IsError || !strings.Contains(textContent(t, result), "reading response") {
		t.Errorf("got %q", textContent(t, result))
	}
}

func TestAskAgent_ConnectionRefused(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	cs := connectedTestServer(t, testClient(url, "tok"))
	result := callTool(t, cs, "ask_agent", map[string]any{"task": "x"})
	if !result.IsError || !strings.Contains(textContent(t, result), "calling search-server") {
		t.Errorf("got %q", textContent(t, result))
	}
}

func TestAskAgent_BadBaseURL(t *testing.T) {
	cs := connectedTestServer(t, testClient("://bad", "tok"))
	result := callTool(t, cs, "ask_agent", map[string]any{"task": "x"})
	if !result.IsError || !strings.Contains(textContent(t, result), "building request") {
		t.Errorf("got %q", textContent(t, result))
	}
}

// blockServer reads the request, then holds the
// request open until the client gives up (or 5s, whichever is first).
func blockServer(t *testing.T, started *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Drain the body first: net/http only notices a client disconnect
		// (and cancels r.Context()) once the request body is fully read.
		_, _ = io.Copy(io.Discard, r.Body)
		if started != nil {
			started.Add(1)
		}
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestAskAgent_TaskTimeout(t *testing.T) {
	srv := blockServer(t, nil)
	cs := connectedTestServer(t, testClient(srv.URL, "tok", func(l *limits) { l.taskTimeout = 50 * time.Millisecond }))
	result := callTool(t, cs, "ask_agent", map[string]any{"task": "x"})
	if !result.IsError || !strings.Contains(textContent(t, result), "timed out after 50ms") {
		t.Errorf("got %q", textContent(t, result))
	}
}

// TestAskAgent_TaskTimeoutWhileReadingBody covers the deadline passing after
// the response headers arrived, mid-body.
func TestAskAgent_TaskTimeoutWhileReadingBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = w.Write([]byte(`{"answer":`))
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer srv.Close()
	cs := connectedTestServer(t, testClient(srv.URL, "tok", func(l *limits) { l.taskTimeout = 50 * time.Millisecond }))
	result := callTool(t, cs, "ask_agent", map[string]any{"task": "x"})
	if !result.IsError || !strings.Contains(textContent(t, result), "timed out after 50ms") {
		t.Errorf("got %q", textContent(t, result))
	}
}

func TestAskAgent_ContextCancelledWhileRunning(t *testing.T) {
	var started atomic.Int32
	srv := blockServer(t, &started)
	c := testClient(srv.URL, "tok")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for started.Load() == 0 {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	_, err := c.askAgent(ctx, askAgentArgs{Task: "x"})
	if err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Errorf("err = %v", err)
	}
}

func TestAskAgent_ContextCancelledWhileQueued(t *testing.T) {
	c := testClient("http://127.0.0.1:0", "tok", func(l *limits) { l.maxParallel = 1 })
	c.sem <- struct{}{} // occupy the only slot
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.askAgent(ctx, askAgentArgs{Task: "x"})
	if err == nil || !strings.Contains(err.Error(), "cancelled while queued") {
		t.Errorf("err = %v", err)
	}
}

func TestAskAgents_OrderPreservedWithOutOfOrderLatency(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body runRequest
		_ = json.NewDecoder(r.Body).Decode(&body)
		// task "t1" is slowest, "t3" fastest, so completion order is reversed.
		delay := map[string]time.Duration{"t1": 90 * time.Millisecond, "t2": 45 * time.Millisecond, "t3": 0}[body.Task]
		time.Sleep(delay)
		_ = json.NewEncoder(w).Encode(runResponse{Answer: "answer for " + body.Task})
	}))
	defer srv.Close()

	cs := connectedTestServer(t, testClient(srv.URL, "tok"))
	result := callTool(t, cs, "ask_agents", map[string]any{"tasks": []any{
		map[string]any{"task": "t1"},
		map[string]any{"task": "t2", "agent": "writer"},
		map[string]any{"task": "t3"},
	}})
	if result.IsError {
		t.Fatalf("unexpected error: %s", textContent(t, result))
	}
	want := "=== [1/3] agent: default -- ok ===\nanswer for t1\n\n" +
		"=== [2/3] agent: writer -- ok ===\nanswer for t2\n\n" +
		"=== [3/3] agent: default -- ok ===\nanswer for t3"
	if got := textContent(t, result); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestAskAgents_PartialFailureKeepsBatchOK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body runRequest
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Task == "bad" {
			http.Error(w, "unknown agent", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(runResponse{Answer: "fine"})
	}))
	defer srv.Close()

	cs := connectedTestServer(t, testClient(srv.URL, "tok"))
	result := callTool(t, cs, "ask_agents", map[string]any{"tasks": []any{
		map[string]any{"task": "good"},
		map[string]any{"task": "bad", "agent": "zed"},
	}})
	if result.IsError {
		t.Fatalf("a per-task error must not set IsError: %s", textContent(t, result))
	}
	want := "=== [1/2] agent: default -- ok ===\nfine\n\n" +
		"=== [2/2] agent: zed -- error ===\nsub-agent failed: server returned 400: unknown agent"
	if got := textContent(t, result); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestAskAgents_TooManyTasksMakesNoHTTPCalls(t *testing.T) {
	var hits atomic.Int32
	srv := answerServer(t, &hits)
	cs := connectedTestServer(t, testClient(srv.URL, "tok"))
	tasks := make([]any, 6)
	for i := range tasks {
		tasks[i] = map[string]any{"task": fmt.Sprint("t", i)}
	}
	result := callTool(t, cs, "ask_agents", map[string]any{"tasks": tasks})
	if !result.IsError {
		t.Fatal("expected IsError for 6 tasks with a limit of 5")
	}
	want := "too many tasks: got 6, maximum is 5 -- split into several calls"
	if got := textContent(t, result); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if hits.Load() != 0 {
		t.Errorf("task cap must be enforced before any HTTP call, got %d calls", hits.Load())
	}
}

func TestAskAgents_InvalidTaskLists(t *testing.T) {
	var hits atomic.Int32
	srv := answerServer(t, &hits)
	cs := connectedTestServer(t, testClient(srv.URL, "tok"))
	for _, tc := range []struct {
		name    string
		tasks   []any
		wantMsg string
	}{
		{"empty list", []any{}, "at least one task"},
		{"blank task", []any{map[string]any{"task": "ok"}, map[string]any{"task": "  "}}, "task 2 must not be empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := callTool(t, cs, "ask_agents", map[string]any{"tasks": tc.tasks})
			if !result.IsError || !strings.Contains(textContent(t, result), tc.wantMsg) {
				t.Errorf("got IsError=%v %q, want message containing %q", result.IsError, textContent(t, result), tc.wantMsg)
			}
		})
	}
	if hits.Load() != 0 {
		t.Errorf("validation must happen before any HTTP call, got %d calls", hits.Load())
	}
}

func TestAskAgents_ConcurrencyNeverExceedsMaxParallel(t *testing.T) {
	var inFlight, maxSeen, total atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		for {
			old := maxSeen.Load()
			if cur <= old || maxSeen.CompareAndSwap(old, cur) {
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
		inFlight.Add(-1)
		total.Add(1)
		_, _ = w.Write([]byte(`{"answer":"done"}`))
	}))
	defer srv.Close()

	cs := connectedTestServer(t, testClient(srv.URL, "tok"))
	tasks := make([]any, 5)
	for i := range tasks {
		tasks[i] = map[string]any{"task": fmt.Sprint("t", i)}
	}
	result := callTool(t, cs, "ask_agents", map[string]any{"tasks": tasks})
	if result.IsError {
		t.Fatalf("unexpected error: %s", textContent(t, result))
	}
	if total.Load() != 5 {
		t.Errorf("all 5 tasks should run (queued, not rejected), ran %d", total.Load())
	}
	if m := maxSeen.Load(); m > 3 || m < 2 {
		t.Errorf("max in-flight = %d, want between 2 and 3", m)
	}
}

func TestAskAgents_BatchDeadlineFailsUnstartedTasks(t *testing.T) {
	var started atomic.Int32
	srv := blockServer(t, &started)
	cs := connectedTestServer(t, testClient(srv.URL, "tok", func(l *limits) {
		l.maxParallel = 1
		l.batchTimeout = 150 * time.Millisecond
	}))
	result := callTool(t, cs, "ask_agents", map[string]any{"tasks": []any{
		map[string]any{"task": "a"},
		map[string]any{"task": "b"},
	}})
	if result.IsError {
		t.Fatalf("batch deadline is per-task, not batch-level: %s", textContent(t, result))
	}
	got := textContent(t, result)
	if !strings.Contains(got, "batch deadline reached") {
		t.Errorf("expected a batch-deadline message, got:\n%s", got)
	}
	if strings.Count(got, "-- error ===") != 2 {
		t.Errorf("both tasks should be reported as errors, got:\n%s", got)
	}
	if started.Load() != 1 {
		t.Errorf("only the first task should have reached the server, got %d", started.Load())
	}
	if !strings.Contains(got, "not started: batch deadline reached while queued") {
		t.Errorf("queued task should say it never started, got:\n%s", got)
	}
}

func TestAskAgents_AnswersTruncatedToPerAnswerCap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(runResponse{Answer: strings.Repeat("z", 5000)})
	}))
	defer srv.Close()
	cs := connectedTestServer(t, testClient(srv.URL, "tok"))
	tasks := make([]any, 5)
	for i := range tasks {
		tasks[i] = map[string]any{"task": fmt.Sprint("t", i)}
	}
	result := callTool(t, cs, "ask_agents", map[string]any{"tasks": tasks})
	got := textContent(t, result)
	if n := strings.Count(got, strings.Repeat("z", 1400)+"... [truncated, 5000 bytes total]"); n != 5 {
		t.Errorf("expected 5 answers truncated to 1400 bytes, found %d in:\n%.300s", n, got)
	}
	if len(got) > 8000 {
		t.Errorf("whole result is %d bytes, must fit the model's 8000-byte tool result budget", len(got))
	}
}

func TestAskAgents_ContextCancelled(t *testing.T) {
	var started atomic.Int32
	srv := blockServer(t, &started)
	c := testClient(srv.URL, "tok")
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for started.Load() == 0 {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	out, err := c.askAgents(ctx, []askAgentArgs{{Task: "x"}})
	wg.Wait()
	if err != nil || !strings.Contains(out, "-- error ===") || !strings.Contains(out, "cancelled") {
		t.Errorf("out=%q err=%v", out, err)
	}
}

func TestCallError_TransportFailure(t *testing.T) {
	c := testClient("http://x", "tok")
	err := c.callError(context.Background(), context.Background(), fmt.Errorf("boom"))
	if err == nil || !strings.Contains(err.Error(), "calling search-server: boom") {
		t.Errorf("err = %v", err)
	}
}

func TestPerAnswerCap(t *testing.T) {
	for _, tc := range []struct{ n, maxChars, want int }{
		{1, 6000, 6000}, // bounded by -max-answer-chars
		{1, 9000, 7000},
		{5, 6000, 1400},
		{7, 6000, 1000},
		{10, 6000, 1000}, // 700 -> floored at 1000
		{0, 6000, 6000},  // defensive: never divides by zero
		{5, 500, 500},    // never above the configured maximum
	} {
		if got := perAnswerCap(tc.n, tc.maxChars); got != tc.want {
			t.Errorf("perAnswerCap(%d, %d) = %d, want %d", tc.n, tc.maxChars, got, tc.want)
		}
	}
}

func TestTruncateAnswer(t *testing.T) {
	if got := truncateAnswer("short", 10); got != "short" {
		t.Errorf("got %q", got)
	}
	if got := truncateAnswer("exactly10!", 10); got != "exactly10!" {
		t.Errorf("got %q", got)
	}
	// "é" is 2 bytes; cutting at byte 3 would split the second one.
	got := truncateAnswer("ééé", 3)
	if want := "é... [truncated, 6 bytes total]"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestParseFlags_Defaults(t *testing.T) {
	baseURL, cfg, err := parseFlags(nil)
	if err != nil {
		t.Fatal(err)
	}
	if baseURL != "http://127.0.0.1:8080" {
		t.Errorf("baseURL = %q", baseURL)
	}
	if cfg != defaultLimits() {
		t.Errorf("cfg = %+v", cfg)
	}
	want := limits{maxTasks: 5, maxParallel: 3, taskTimeout: 90 * time.Second, batchTimeout: 200 * time.Second, maxAnswerChars: 6000}
	if cfg != want {
		t.Errorf("defaults = %+v, want %+v", cfg, want)
	}
}

func TestParseFlags_Overrides(t *testing.T) {
	baseURL, cfg, err := parseFlags([]string{
		"-base-url", "http://10.0.0.5:9000/", "-max-tasks", "2", "-max-parallel", "1",
		"-task-timeout", "5s", "-batch-timeout", "10s", "-max-answer-chars", "100",
	})
	if err != nil {
		t.Fatal(err)
	}
	if baseURL != "http://10.0.0.5:9000" {
		t.Errorf("trailing slash should be trimmed, baseURL = %q", baseURL)
	}
	want := limits{maxTasks: 2, maxParallel: 1, taskTimeout: 5 * time.Second, batchTimeout: 10 * time.Second, maxAnswerChars: 100}
	if cfg != want {
		t.Errorf("cfg = %+v, want %+v", cfg, want)
	}
}

func TestParseFlags_Invalid(t *testing.T) {
	for _, args := range [][]string{
		{"-max-tasks", "0"},
		{"-max-parallel", "0"},
		{"-task-timeout", "0s"},
		{"-batch-timeout", "-1s"},
		{"-max-answer-chars", "0"},
		{"-nope"},
	} {
		if _, _, err := parseFlags(args); err == nil {
			t.Errorf("parseFlags(%v) should fail", args)
		}
	}
}

func TestBaseURLFlagReachesRequests(t *testing.T) {
	srv := answerServer(t, nil)
	baseURL, cfg, err := parseFlags([]string{"-base-url", srv.URL + "/"})
	if err != nil {
		t.Fatal(err)
	}
	cs := connectedTestServer(t, newClient(baseURL, "tok", cfg))
	result := callTool(t, cs, "ask_agent", map[string]any{"task": "hi"})
	if result.IsError || textContent(t, result) != "answer for hi" {
		t.Errorf("got %v %q", result.IsError, textContent(t, result))
	}
}

func TestToolDescriptionsMentionLimitsAndDepth(t *testing.T) {
	cs := connectedTestServer(t, testClient("http://127.0.0.1:0", "tok", func(l *limits) { l.maxTasks = 4 }))
	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	descs := map[string]string{}
	for _, tool := range tools.Tools {
		descs[tool.Name] = tool.Description
	}
	if len(descs) != 2 {
		t.Fatalf("expected exactly ask_agent and ask_agents, got %v", descs)
	}
	for name, d := range descs {
		for _, want := range []string{"fresh context", "self-contained", "cannot spawn further agents"} {
			if !strings.Contains(d, want) {
				t.Errorf("%s description missing %q", name, want)
			}
		}
	}
	if !strings.Contains(descs["ask_agents"], "At most 4 tasks per call") {
		t.Errorf("ask_agents description should state the configured cap: %s", descs["ask_agents"])
	}
}

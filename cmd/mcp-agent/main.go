// Command mcp-agent is a first-party MCP server exposing "ask_agent" and
// "ask_agents", letting the chat model delegate self-contained sub-tasks to
// sub-agents: fresh chat turns with their own context, running as the same
// signed-in user, with the same tools as the calling turn except this
// server's own. Sub-agents can therefore never spawn further agents (depth
// is limited to 1). Spawned as a stdio subprocess by
// internal/adapters/mcpclient, same model as cmd/mcp-files -- not a systemd
// service.
//
// Like cmd/mcp-files this server holds no DB connection or admin-level
// credential: every sub-agent run is one HTTP POST back to search-server's
// /account/api/agent/run, authenticated with a short-lived bearer token
// scoped to one user and one chat turn (SE_AGENT_API_TOKEN, minted per turn --
// see application.ChatOptions.AgentAccessToken). The sub-agent's model is
// fixed server-side to the parent turn's resolved model, never taken from
// tool arguments, and the server -- not this process -- is authoritative
// for every cap (depth, total runs, concurrency, wall clock). The limits
// below are the client-side half: fast, clear errors and queueing before a
// request ever reaches the server.
//
// This process is exec'd fresh for every parent chat turn and a parent runs
// one round's tool calls sequentially, so the per-process semaphore below is
// effectively a per-parent-turn concurrency limit.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"searchengine/internal/bootstrap"
)

// Default limits, overridable through flags (see parseFlags). Set via the
// MCPServer row's Args, same as cmd/mcp-files' -base-url.
const (
	defaultBaseURL     = "http://127.0.0.1:8080"
	defaultMaxTasks    = 5
	defaultMaxParallel = 3
	// Raised from 90s/200s: a sub-agent's own completion can legitimately run
	// several minutes now that thinking defaults on whenever the model
	// supports it (see domain.ChatThinking) -- 90s was cutting real,
	// in-progress sub-agent turns short (confirmed in production: "sub-agent
	// failed: timed out after 1m30s"), not just slow/stuck ones. Still
	// admin-overridable per server via -task-timeout/-batch-timeout in the
	// MCPServer row's Args, same as every other mcp-agent limit here.
	defaultTaskTimeout    = 5 * time.Minute
	defaultBatchTimeout   = 10 * time.Minute
	defaultMaxAnswerChars = 6000
)

const (
	// runPath is search-server's sub-agent callback endpoint.
	runPath = "/account/api/agent/run"

	// httpSlack is added on top of the per-task context timeout for the
	// http.Client's own timeout, so the context deadline (with its clearer
	// error) always fires first.
	httpSlack = 10 * time.Second

	// maxErrorBodyBytes bounds how much of a non-200 response body is
	// echoed into a tool error.
	maxErrorBodyBytes = 4 << 10

	// maxResponseBytes bounds the success response read. The server caps an
	// answer at 32000 bytes, but JSON escaping can inflate that several
	// times over.
	maxResponseBytes = 256 << 10

	// wholeResultBudget approximates the 8000-byte cap the chat service
	// applies to an entire tool result before it reaches the model
	// (maxHookOutputCharsForModel) -- the per-answer cap of an ask_agents
	// batch is this divided by the task count, so every answer stays visible.
	wholeResultBudget = 7000

	// minAnswerChars is the floor of that per-answer cap.
	minAnswerChars = 1000

	noAnswerText = "(the sub-agent returned no answer)"
)

// limits are the client-side caps, see the package doc.
type limits struct {
	maxTasks       int
	maxParallel    int
	taskTimeout    time.Duration
	batchTimeout   time.Duration
	maxAnswerChars int
}

func defaultLimits() limits {
	return limits{
		maxTasks:       defaultMaxTasks,
		maxParallel:    defaultMaxParallel,
		taskTimeout:    defaultTaskTimeout,
		batchTimeout:   defaultBatchTimeout,
		maxAnswerChars: defaultMaxAnswerChars,
	}
}

// parseFlags parses the command line into the callback base URL and limits,
// factored out of main so it can be tested.
func parseFlags(args []string) (string, limits, error) {
	cfg := defaultLimits()
	fs := flag.NewFlagSet("mcp-agent", flag.ContinueOnError)
	baseURL := fs.String("base-url", defaultBaseURL, "search-server's own base URL, for calling back into /account/api/agent/run")
	fs.IntVar(&cfg.maxTasks, "max-tasks", cfg.maxTasks, "maximum number of tasks in one ask_agents call")
	fs.IntVar(&cfg.maxParallel, "max-parallel", cfg.maxParallel, "maximum number of sub-agents running at once for this chat turn")
	fs.DurationVar(&cfg.taskTimeout, "task-timeout", cfg.taskTimeout, "wall-clock limit for one sub-agent")
	fs.DurationVar(&cfg.batchTimeout, "batch-timeout", cfg.batchTimeout, "wall-clock limit for a whole ask_agents call")
	fs.IntVar(&cfg.maxAnswerChars, "max-answer-chars", cfg.maxAnswerChars, "maximum bytes of one sub-agent answer returned to the model")
	if err := fs.Parse(args); err != nil {
		return "", limits{}, err
	}
	switch {
	case cfg.maxTasks < 1:
		return "", limits{}, fmt.Errorf("-max-tasks must be at least 1")
	case cfg.maxParallel < 1:
		return "", limits{}, fmt.Errorf("-max-parallel must be at least 1")
	case cfg.taskTimeout <= 0:
		return "", limits{}, fmt.Errorf("-task-timeout must be positive")
	case cfg.batchTimeout <= 0:
		return "", limits{}, fmt.Errorf("-batch-timeout must be positive")
	case cfg.maxAnswerChars < 1:
		return "", limits{}, fmt.Errorf("-max-answer-chars must be at least 1")
	}
	return strings.TrimRight(*baseURL, "/"), cfg, nil
}

func main() {
	baseURL, cfg, err := parseFlags(os.Args[1:])
	if err != nil {
		log.Fatal(err)
	}

	// SE_AGENT_API_TOKEN is set by mcpclient.Provider on every spawned stdio
	// server for a signed-in user turn that is not itself a sub-agent run.
	// Empty means no user is signed in (or this is a sub-agent), so every
	// tool call fails with a clear message rather than silently doing nothing.
	token := bootstrap.GetEnv("SE_AGENT_API_TOKEN", "")

	server := newServer(newClient(baseURL, token, cfg))
	if err := server.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		log.Fatal(err)
	}
}

type askAgentArgs struct {
	Task  string `json:"task" jsonschema:"complete, self-contained instructions for the sub-agent"`
	Agent string `json:"agent,omitempty" jsonschema:"optional: id or name of an admin-configured agent to run the task as"`
}

type askAgentsArgs struct {
	Tasks []askAgentArgs `json:"tasks" jsonschema:"the independent tasks to run concurrently, one sub-agent each"`
}

// newServer builds the mcp.Server exposing "ask_agent"/"ask_agents",
// factored out of main so a test can connect via an in-memory transport
// instead of a real stdio subprocess.
func newServer(c *client) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "mcp-agent", Version: "1"}, nil)

	mcp.AddTool(server, &mcp.Tool{
		Name: "ask_agent",
		Description: "Run ONE independent sub-agent on a task and return its final answer as text. The sub-agent " +
			"has its own fresh context -- it sees nothing of this conversation, so give it complete, self-contained " +
			"instructions -- and the same tools as you except ask_agent/ask_agents. Sub-agents cannot spawn further " +
			"agents. Optional \"agent\" selects an admin-configured agent by id or name.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, args askAgentArgs) (*mcp.CallToolResult, any, error) {
		return toolResult(c.askAgent(ctx, args))
	})

	mcp.AddTool(server, &mcp.Tool{
		Name: "ask_agents",
		Description: fmt.Sprintf("Run SEVERAL independent sub-agents concurrently, one per task, and return one result "+
			"per task in input order (a failed task is reported in its own block and does not fail the others). "+
			"Each sub-agent has its own fresh context -- it sees nothing of this conversation, so give each task "+
			"complete, self-contained instructions -- and the same tools as you except ask_agent/ask_agents. "+
			"Sub-agents cannot spawn further agents. Each task's optional \"agent\" selects an admin-configured "+
			"agent by id or name. At most %d tasks per call.", c.cfg.maxTasks),
	}, func(ctx context.Context, req *mcp.CallToolRequest, args askAgentsArgs) (*mcp.CallToolResult, any, error) {
		return toolResult(c.askAgents(ctx, args.Tasks))
	})

	return server
}

// toolResult wraps a (text, error) pair into an MCP tool result --
// IsError only for a genuine call failure, never ordinary content.
func toolResult(text string, err error) (*mcp.CallToolResult, any, error) {
	if err != nil {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil, nil
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
}

// errNoToken is returned when no token was configured (SE_AGENT_API_TOKEN
// unset) -- a clear, expected message rather than a confusing 401. It
// contains "signed-in" so the e2e check treats it as an auth-related skip.
var errNoToken = errors.New("no signed-in user for this chat turn -- agent tools are only available when a regular user account is signed in")

// client is a thin HTTP client for search-server's /account/api/agent/run,
// authenticated with a per-turn bearer token (see package doc).
type client struct {
	baseURL string
	token   string
	http    *http.Client
	cfg     limits
	// sem bounds concurrent sub-agent runs for this process (== this chat turn).
	sem chan struct{}
}

func newClient(baseURL, token string, cfg limits) *client {
	return &client{
		baseURL: baseURL,
		token:   token,
		http:    &http.Client{Timeout: cfg.taskTimeout + httpSlack},
		cfg:     cfg,
		sem:     make(chan struct{}, cfg.maxParallel),
	}
}

// acquire takes one concurrency slot, queueing until one frees up or ctx
// ends. The returned func releases the slot.
func (c *client) acquire(ctx context.Context) (func(), error) {
	select {
	case c.sem <- struct{}{}:
		return func() { <-c.sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type runRequest struct {
	Task  string `json:"task"`
	Agent string `json:"agent,omitempty"`
}

type runResponse struct {
	Answer string `json:"answer"`
}

// runTask performs one sub-agent run against the callback endpoint and
// returns the raw (untruncated) answer; the caller checks the token. The per-task timeout starts here, so
// time spent queued for a concurrency slot does not count against it.
func (c *client) runTask(ctx context.Context, task, agent string) (string, error) {
	taskCtx, cancel := context.WithTimeout(ctx, c.cfg.taskTimeout)
	defer cancel()

	payload, _ := json.Marshal(runRequest{Task: task, Agent: agent}) // two strings always marshal
	req, err := http.NewRequestWithContext(taskCtx, http.MethodPost, c.baseURL+runPath, bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("building request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return "", c.callError(ctx, taskCtx, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
		return "", fmt.Errorf("sub-agent failed: server returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out runResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&out); err != nil {
		if ctxErr := taskCtx.Err(); ctxErr != nil {
			return "", c.callError(ctx, taskCtx, ctxErr)
		}
		return "", fmt.Errorf("sub-agent failed: reading response: %w", err)
	}
	if strings.TrimSpace(out.Answer) == "" {
		return noAnswerText, nil
	}
	return out.Answer, nil
}

// callError turns a failed HTTP call into a clear message, distinguishing the
// outer (batch / turn) context ending from the task's own timeout.
func (c *client) callError(parent, task context.Context, err error) error {
	switch {
	case errors.Is(parent.Err(), context.DeadlineExceeded):
		return errors.New("sub-agent failed: batch deadline reached while the sub-agent was running")
	case parent.Err() != nil:
		return errors.New("sub-agent failed: cancelled")
	case errors.Is(task.Err(), context.DeadlineExceeded):
		return fmt.Errorf("sub-agent failed: timed out after %s", c.cfg.taskTimeout)
	}
	return fmt.Errorf("sub-agent failed: calling search-server: %w", err)
}

// runQueued waits for a concurrency slot, then runs the task.
func (c *client) runQueued(ctx context.Context, task, agent string) (string, error) {
	if c.token == "" {
		return "", errNoToken
	}
	release, err := c.acquire(ctx)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return "", errors.New("sub-agent not started: batch deadline reached while queued")
		}
		return "", errors.New("sub-agent not started: cancelled while queued")
	}
	defer release()
	return c.runTask(ctx, task, agent)
}

func (c *client) askAgent(ctx context.Context, args askAgentArgs) (string, error) {
	if strings.TrimSpace(args.Task) == "" {
		return "", errors.New("task must not be empty")
	}
	answer, err := c.runQueued(ctx, args.Task, args.Agent)
	if err != nil {
		return "", err
	}
	return truncateAnswer(answer, c.cfg.maxAnswerChars), nil
}

// taskResult is one ask_agents task's outcome, written by index.
type taskResult struct {
	answer string
	err    error
}

func (c *client) askAgents(ctx context.Context, tasks []askAgentArgs) (string, error) {
	if c.token == "" {
		return "", errNoToken
	}
	n := len(tasks)
	switch {
	case n == 0:
		return "", errors.New("tasks must contain at least one task")
	case n > c.cfg.maxTasks:
		return "", fmt.Errorf("too many tasks: got %d, maximum is %d -- split into several calls", n, c.cfg.maxTasks)
	}
	for i, t := range tasks {
		if strings.TrimSpace(t.Task) == "" {
			return "", fmt.Errorf("task %d must not be empty", i+1)
		}
	}

	batchCtx, cancel := context.WithTimeout(ctx, c.cfg.batchTimeout)
	defer cancel()

	// Each goroutine writes only its own index, so no mutex is needed.
	results := make([]taskResult, n)
	var wg sync.WaitGroup
	for i, t := range tasks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i].answer, results[i].err = c.runQueued(batchCtx, t.Task, t.Agent)
		}()
	}
	wg.Wait()

	answerCap := perAnswerCap(n, c.cfg.maxAnswerChars)
	var sb strings.Builder
	for i, t := range tasks {
		label := t.Agent
		if label == "" {
			label = "default"
		}
		if i > 0 {
			sb.WriteString("\n\n")
		}
		if results[i].err != nil {
			fmt.Fprintf(&sb, "=== [%d/%d] agent: %s -- error ===\n%s", i+1, n, label, results[i].err)
			continue
		}
		fmt.Fprintf(&sb, "=== [%d/%d] agent: %s -- ok ===\n%s", i+1, n, label, truncateAnswer(results[i].answer, answerCap))
	}
	return sb.String(), nil
}

// perAnswerCap is the byte cap for each answer of an n-task batch. The chat
// service truncates a whole tool result to about 8000 bytes before the model
// sees it, so the budget is split evenly (with a floor) and bounded by the
// configured per-answer maximum.
func perAnswerCap(n, maxAnswerChars int) int {
	perTask := max(minAnswerChars, wholeResultBudget/max(n, 1))
	return min(perTask, maxAnswerChars)
}

// truncateAnswer caps s at maxBytes (cut back to a UTF-8 boundary), appending
// a note naming the original length, so a truncated answer never looks
// complete.
func truncateAnswer(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + fmt.Sprintf("... [truncated, %d bytes total]", len(s))
}

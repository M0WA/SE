package main

// Checks for cmd/mcp-agent (ask_agent / ask_agents -- sub-agents), kept in
// their own file so main.go's already very long check list stays readable.
// The server row (seeded by searchengine-admin, see
// sqlrepo.SeedDefaultMCPServers) is looked up once in the admin phase
// (ensureAgentServer); the tool checks run in the regular-user phase. The
// run never creates or deletes MCP server rows itself.

import (
	"fmt"
	"strings"
)

const (
	agentToolSingle   = "ask_agent"
	agentToolBatch    = "ask_agents"
	skipNoAgentServer = "no enabled mcp-agent server row on this deployment (searchengine-admin seeds one at start when /usr/bin/searchengine-mcp-agent is installed)"
)

// agentServerState is what ensureAgentServer learned, shared by the
// user-phase checks and the final cleanup.
type agentServerState struct {
	ready bool // an enabled mcp-agent row exists
}

// ensureAgentServer runs as admin and records whether an enabled,
// non-gated stdio row running the mcp-agent binary exists (searchengine-admin
// seeds one on start when the binary is installed). Without one the
// user-phase checks skip; nothing is created here.
func (c *client) ensureAgentServer() error {
	var servers []mcpServerResponse
	if _, err := c.getJSON(pathAdminMCPServers, &servers); err != nil {
		return err
	}
	for _, s := range servers {
		if s.Enabled && s.Transport == "stdio" && strings.Contains(s.Command, "mcp-agent") && !s.GatedByWebSearch {
			c.agentServer.ready = true
			return nil
		}
	}
	return skip(skipNoAgentServer)
}

// agentToolResults returns every tool_result with the given tool name.
func agentToolResults(out chatResponse, tool string) []toolResult {
	var found []toolResult
	for _, tr := range out.ToolResults {
		if tr.ToolName == tool {
			found = append(found, tr)
		}
	}
	return found
}

// chatForAgentTool runs one chat turn and returns its tool_results for
// tool, retrying once when the model answered without calling it at all
// (sampling variance, the same tolerance checkToolFunctions has). Skips
// when the server is not configured, or the tool is still never called.
func (c *client) chatForAgentTool(prompt, tool string, opts chatOptions) (chatResponse, []toolResult, error) {
	if !c.agentServer.ready {
		return chatResponse{}, nil, skip(skipNoAgentServer)
	}
	var out chatResponse
	for attempt := 0; attempt < 2; attempt++ {
		var err error
		out, err = c.chatOnce(prompt, opts)
		if err != nil {
			return out, nil, err
		}
		if results := agentToolResults(out, tool); len(results) > 0 {
			return out, results, nil
		}
	}
	return out, nil, skip(fmt.Sprintf("the model never called %s (server not in this turn's tool scope, or it answered directly)", tool))
}

// checkAgentAsk proves ask_agent runs one sub-agent and returns its answer.
func (c *client) checkAgentAsk() error {
	out, results, err := c.chatForAgentTool(
		"Use ask_agent with task 'Reply with only the word PONG' and tell me what it returned.", agentToolSingle, chatOptions{})
	if err != nil {
		return err
	}
	for _, tr := range results {
		if tr.Err != "" {
			return fmt.Errorf("ask_agent returned an error: %s", tr.Err)
		}
		if strings.TrimSpace(tr.Output) == "" {
			return fmt.Errorf("ask_agent returned an empty sub-agent answer")
		}
	}
	if out.Answer == "" {
		return fmt.Errorf("got an empty final answer")
	}
	return nil
}

const agentParallelPrompt = "Use ask_agents once with exactly three tasks, 'Reply with only the number 1', " +
	"'Reply with only the number 2' and 'Reply with only the number 3', then tell me the three results in order."

// checkAgentBatchResults asserts ask_agents' output holds the blocks
// [1/3], [2/3], [3/3] in input order and no failed block, and that no
// tool_result reports an error.
func checkAgentBatchResults(results []toolResult) error {
	for _, tr := range results {
		if tr.Err != "" {
			return fmt.Errorf("ask_agents returned an error: %s", tr.Err)
		}
		last := -1
		for _, marker := range []string{"[1/3]", "[2/3]", "[3/3]"} {
			idx := strings.Index(tr.Output, marker)
			if idx < 0 {
				return fmt.Errorf("ask_agents output lacks block %s: %q", marker, truncate([]byte(tr.Output), 400))
			}
			if idx < last {
				return fmt.Errorf("ask_agents blocks are out of input order: %q", truncate([]byte(tr.Output), 400))
			}
			last = idx
		}
		if strings.Contains(tr.Output, "-- error ===") {
			return fmt.Errorf("a sub-agent in the batch failed: %q", truncate([]byte(tr.Output), 400))
		}
	}
	return nil
}

// checkAgentsParallel proves ask_agents returns one block per task, in
// input order, with no failure.
func (c *client) checkAgentsParallel() error {
	_, results, err := c.chatForAgentTool(agentParallelPrompt, agentToolBatch, chatOptions{})
	if err != nil {
		return err
	}
	return checkAgentBatchResults(results)
}

// checkAgentsTaskCap proves more tasks than the cap (5) is a clear tool
// error, not a silently truncated or partially run batch. A model that
// splits the work into several smaller calls instead is a skip.
func (c *client) checkAgentsTaskCap() error {
	_, results, err := c.chatForAgentTool(
		"Use ask_agents in a single call with exactly six tasks: 'Reply with only the number 1' through 'Reply with only the number 6'.",
		agentToolBatch, chatOptions{})
	if err != nil {
		return err
	}
	for _, tr := range results {
		if strings.Contains(tr.Err, "too many tasks") {
			return nil
		}
		if strings.Contains(tr.Output, "[6/6]") {
			return fmt.Errorf("a batch of 6 tasks ran although the cap is 5: %q", truncate([]byte(tr.Output), 400))
		}
	}
	return skip("the model never sent all 6 tasks in one ask_agents call")
}

// checkAgentDepthLimit proves a sub-agent has no agent tools: asked to list
// its own tools it must name neither ask_agent nor ask_agents.
func (c *client) checkAgentDepthLimit() error {
	_, results, err := c.chatForAgentTool(
		"Use ask_agent with the task 'List the exact names of every tool you can call, names only' and show me what it returned.",
		agentToolSingle, chatOptions{})
	if err != nil {
		return err
	}
	for _, tr := range results {
		if tr.Err != "" {
			return fmt.Errorf("ask_agent returned an error: %s", tr.Err)
		}
		if strings.Contains(tr.Output, agentToolSingle) {
			return fmt.Errorf("a sub-agent reported it can call %s -- depth must be limited to 1: %q", agentToolSingle, truncate([]byte(tr.Output), 400))
		}
	}
	return nil
}

// ensureAgentServerIfUser wraps ensureAgentServer: the row is only needed
// by the regular-user phase, so without a test user the lookup is skipped.
func (c *client) ensureAgentServerIfUser(testUser string) func() error {
	return func() error {
		if testUser == "" {
			return skip("no test_user configured, so the user-phase mcp-agent checks do not run")
		}
		return c.ensureAgentServer()
	}
}

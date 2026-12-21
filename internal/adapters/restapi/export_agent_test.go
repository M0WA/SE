package restapi

import "time"

// Test-only hooks into the agent-token store for the external
// restapi_test package (a _test.go file in package restapi is compiled
// only under `go test`).

// AgentTokenForTest mints a normal agent token with the given claims.
func AgentTokenForTest(h *Handler, userID, chatID, modelID, agentID string, webSearch *bool) string {
	return h.agentTokens.issue(agentTokenRecord{userID: userID, chatID: chatID, modelID: modelID, agentID: agentID, webSearch: webSearch})
}

// SubRunAgentTokenForTest mints a token marked as a sub-run's -- which
// nothing in production does -- to prove the callback refuses it.
func SubRunAgentTokenForTest(h *Handler, userID string) string {
	return h.agentTokens.issue(agentTokenRecord{userID: userID, subRun: true})
}

// ExpireAgentTokenForTest backdates token's expiry.
func ExpireAgentTokenForTest(h *Handler, token string) {
	h.agentTokens.mu.Lock()
	h.agentTokens.tokens[token].expiresAt = time.Now().Add(-time.Second)
	h.agentTokens.mu.Unlock()
}

// SetAgentRunTimeoutForTest shrinks the server-side per-run timeout and
// returns a restore func.
func SetAgentRunTimeoutForTest(d time.Duration) func() {
	old := agentRunTimeout
	agentRunTimeout = d
	return func() { agentRunTimeout = old }
}

// AgentRunLimitsForTest exposes the per-token caps.
func AgentRunLimitsForTest() (maxConcurrent, maxTotal, maxTaskBytes, maxAnswerBytes int) {
	return agentRunMaxConcurrent, agentRunMaxTotal, agentRunMaxTaskBytes, agentRunMaxAnswerBytes
}

// AgentTokenActiveForTest reports how many sub-runs currently hold a
// concurrency slot under token.
func AgentTokenActiveForTest(h *Handler, token string) int {
	h.agentTokens.mu.Lock()
	defer h.agentTokens.mu.Unlock()
	return h.agentTokens.tokens[token].active
}

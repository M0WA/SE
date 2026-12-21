package main

import (
	"fmt"
	"net/http"
	"strings"
)

// pathIndexSearch is search-server's internal route behind cmd/mcp-index's "search"
// tool; it is gated by the shared internal API key only, never by a session.
const pathIndexSearch = "/search/api/index"

// checkIndexRouteNeedsKey proves the internal index-search route cannot be
// used with a plain login: the shared client carries a valid session cookie,
// and the route must still answer 401 without X-Internal-API-Key.
func (c *client) checkIndexRouteNeedsKey() error {
	status, _, err := c.doJSONRaw(http.MethodGet, pathIndexSearch+"?q=test", nil)
	if err != nil {
		return err
	}
	if status != http.StatusUnauthorized {
		return fmt.Errorf("expected 401 for %s without the internal key (even with a session), got %d", pathIndexSearch, status)
	}
	return nil
}

// checkIndexTool forces mcp-index's "search" tool (a search of this
// deployment's own crawled index) and requires a tool result without an
// error. It does not assert on content: what is indexed depends on what the
// deployment has crawled.
func (c *client) checkIndexTool() error {
	out, err := c.chatOnce(
		"Use the search tool of the \"index\" server (this deployment's own crawled index, not the web) to search for \"search engine\" and tell me how many results it returned.",
		chatOptions{})
	if err != nil {
		return err
	}
	if out.Answer == "" {
		return fmt.Errorf("got an empty answer")
	}
	var called bool
	for _, tr := range out.ToolResults {
		if tr.ToolName != "search" {
			continue
		}
		called = true
		if strings.Contains(tr.Err, notConfiguredSubstring) {
			return skip("the \"index\" server's search tool is not configured on this deployment (no internal API key)")
		}
	}
	if !called {
		return fmt.Errorf("expected the index server's search tool to be called (got tool_results: %+v), the model may have answered without it", out.ToolResults)
	}
	return checkNoToolErrors(out)
}

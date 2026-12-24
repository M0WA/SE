package main

// /mcp-relay/* is the chat-service-side and host-agent-side of a
// self-service Kind="relay" MCP server (see internal/adapters/restapi/
// mcp_relay.go, internal/domain/mcp_server.go) -- the bridge an operator's
// own cmd/local-mcp-agent binary (packaging/local-mcp-agent) talks to.
// There is no live host-agent connected to this deployment during an
// e2e-check run, so the one real tool call round trip (a queued job
// actually answered by a connected agent) is NOT checked here -- that
// needs a real cmd/local-mcp-agent process pointed at this deployment,
// something no automated run of this tool can stand up. What IS checked,
// honestly and without any live agent: the auth/not-found contract every
// one of these endpoints enforces before it would ever touch the broker
// (relayAuthedServer in mcp_relay.go), which is real, deterministic
// behavior with no dependency on anything being connected.
//
// Every check below is deliberately fast: a correct bearer token against
// GET .../next-job would start a real ~45s long-poll (relayNextJobTimeout)
// waiting for a job that will never come with no agent connected -- these
// checks only ever exercise the auth-rejection path, which answers at
// once, never the long-poll itself.

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const (
	pathMCPRelay            = "/mcp-relay/"
	pathMCPRelayNextJob     = "/next-job"
	mcpRelayUnknownServerID = "e2e-check-nonexistent-relay-server-id"
	mcpRelayWrongBearer     = "e2e-check-wrong-bearer-token"
)

// mcpRelayRequest issues one request against a /mcp-relay/* path with an
// explicit (possibly empty, possibly wrong) bearer token -- these
// endpoints authenticate solely via "Authorization: Bearer <api_key>"
// (see relayAuthedServer), never the session cookie c.http's jar already
// carries, so this bypasses doJSON/getJSON entirely rather than adding a
// cookie-jar-shaped header to them.
func (c *client) mcpRelayRequest(method, path, bearer string, body []byte) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, c.base+path, reader)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set(headerContentType, "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	respBody, readErr := io.ReadAll(resp.Body)
	return resp.StatusCode, respBody, readErr
}

// checkMCPRelayUnknownIDRejected proves every /mcp-relay/* endpoint
// answers 404 for a server id that simply doesn't exist, on all three of
// its own routes, before ever touching the broker or checking a bearer
// token at all (relayAuthedServer resolves the id first).
func (c *client) checkMCPRelayUnknownIDRejected() error {
	base := pathMCPRelay + mcpRelayUnknownServerID
	cases := []struct {
		method, path string
		body         []byte
	}{
		{http.MethodGet, base + pathMCPRelayNextJob, nil},
		{http.MethodPost, base + "/jobs/e2e-check-job/result", []byte(`{"output":"x","is_error":false}`)},
		{http.MethodGet, base, nil},
	}
	for _, tc := range cases {
		status, respBody, err := c.mcpRelayRequest(tc.method, tc.path, mcpRelayWrongBearer, tc.body)
		if err != nil {
			return err
		}
		if status != http.StatusNotFound {
			return fmt.Errorf("%s %s: expected 404 for an unknown server id, got %d: %s", tc.method, tc.path, status, truncate(respBody, 200))
		}
	}
	return nil
}

// relayServerCreated is the subset of mcpServerResponse's self-service
// shape this file needs (id/kind/base_url) -- a local type rather than
// reusing mcpServerResponse so a relay-only field never silently drifts
// the admin-facing one.
type relayServerCreated struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	BaseURL string `json:"base_url"`
}

// checkAccountRelayMCPServerCRUD creates a scratch self-service
// Kind="relay" MCP server, confirms the validation rules
// validateUserMCPServerRequest enforces (api_key mandatory, base_url
// rejected) and that a created row mints its own id/base_url rather than
// taking either from the request, then deletes it -- leaves no trace
// behind either way. Must run as a regular (non-admin) user.
func (c *client) checkAccountRelayMCPServerCRUD() error {
	status, body, err := c.doJSONRaw(http.MethodPost, pathAccountMCPServers, map[string]any{
		"name": scratchName, "transport": "http", "kind": "relay", "enabled": false,
	})
	if err != nil {
		return err
	}
	if status != http.StatusBadRequest {
		return fmt.Errorf("POST %s kind=relay with no api_key: expected 400, got %d: %s", pathAccountMCPServers, status, truncate(body, 200))
	}

	status, body, err = c.doJSONRaw(http.MethodPost, pathAccountMCPServers, map[string]any{
		"name": scratchName, "transport": "http", "kind": "relay", "enabled": false,
		"api_key": "e2e-check-relay-key", "base_url": unreachableBaseURL,
	})
	if err != nil {
		return err
	}
	if status != http.StatusBadRequest {
		return fmt.Errorf("POST %s kind=relay with a client-supplied base_url: expected 400, got %d: %s", pathAccountMCPServers, status, truncate(body, 200))
	}

	var created relayServerCreated
	if _, err := c.postJSON(pathAccountMCPServers, map[string]any{
		"name": scratchName, "transport": "http", "kind": "relay", "enabled": false,
		"api_key": "e2e-check-relay-key",
	}, &created); err != nil {
		return err
	}
	defer c.deleteRequest(pathAccountMCPServers + "/" + created.ID)

	if created.Kind != "relay" {
		return fmt.Errorf("created server: expected kind %q, got %q", "relay", created.Kind)
	}
	wantSuffix := pathMCPRelay + created.ID
	if !strings.HasSuffix(created.BaseURL, wantSuffix) {
		return fmt.Errorf("created relay server's base_url %q does not end with the expected %q", created.BaseURL, wantSuffix)
	}

	// The server now really exists -- the wrong-bearer/no-bearer paths
	// below are real, deterministic rejections (never a real tool-call
	// long-poll; see this file's own top comment for why the correct-
	// bearer path isn't exercised here).
	relayBase := pathMCPRelay + created.ID
	authCases := []struct {
		name, method, path, bearer string
		body                       []byte
	}{
		{"next-job, wrong bearer", http.MethodGet, relayBase + pathMCPRelayNextJob, mcpRelayWrongBearer, nil},
		{"next-job, no bearer", http.MethodGet, relayBase + pathMCPRelayNextJob, "", nil},
		{"result, wrong bearer", http.MethodPost, relayBase + "/jobs/e2e-check-job/result", mcpRelayWrongBearer, []byte(`{"output":"x"}`)},
		{"MCP endpoint, wrong bearer", http.MethodGet, relayBase, mcpRelayWrongBearer, nil},
	}
	for _, tc := range authCases {
		status, respBody, err := c.mcpRelayRequest(tc.method, tc.path, tc.bearer, tc.body)
		if err != nil {
			return err
		}
		if status != http.StatusUnauthorized {
			return fmt.Errorf("%s (%s): expected 401, got %d: %s", tc.path, tc.name, status, truncate(respBody, 200))
		}
	}
	return nil
}

// checkAdminRelayMCPServerCRUD is checkAccountRelayMCPServerCRUD's
// admin-catalog counterpart: an admin-configured Kind="relay" row works
// identically (same validateMCPServerRequest rules, same minted id/
// computed base_url, same mcp-relay auth contract via
// relayAuthedServer -> findRelayServer), just created through
// /admin/api/mcp-servers instead -- proving the two catalogs genuinely
// share the relay code path, not just similar-looking validation. Must
// run as an admin session.
func (c *client) checkAdminRelayMCPServerCRUD() error {
	status, body, err := c.doJSONRaw(http.MethodPost, pathAdminMCPServers, map[string]any{
		"name": scratchName, "transport": "http", "kind": "relay", "enabled": false,
	})
	if err != nil {
		return err
	}
	if status != http.StatusBadRequest {
		return fmt.Errorf("POST %s kind=relay with no api_key: expected 400, got %d: %s", pathAdminMCPServers, status, truncate(body, 200))
	}

	status, body, err = c.doJSONRaw(http.MethodPost, pathAdminMCPServers, map[string]any{
		"name": scratchName, "transport": "http", "kind": "relay", "enabled": false,
		"api_key": "e2e-check-admin-relay-key", "base_url": unreachableBaseURL,
	})
	if err != nil {
		return err
	}
	if status != http.StatusBadRequest {
		return fmt.Errorf("POST %s kind=relay with a client-supplied base_url: expected 400, got %d: %s", pathAdminMCPServers, status, truncate(body, 200))
	}

	var created relayServerCreated
	if _, err := c.postJSON(pathAdminMCPServers, map[string]any{
		"name": scratchName, "transport": "http", "kind": "relay", "enabled": false,
		"api_key": "e2e-check-admin-relay-key",
	}, &created); err != nil {
		return err
	}
	defer c.deleteRequest(pathAdminMCPServers + "/" + created.ID)

	if created.Kind != "relay" {
		return fmt.Errorf("created server: expected kind %q, got %q", "relay", created.Kind)
	}
	wantSuffix := pathMCPRelay + created.ID
	if !strings.HasSuffix(created.BaseURL, wantSuffix) {
		return fmt.Errorf("created relay server's base_url %q does not end with the expected %q", created.BaseURL, wantSuffix)
	}

	// Real deterministic rejections only -- same reasoning as
	// checkAccountRelayMCPServerCRUD's own authCases.
	relayBase := pathMCPRelay + created.ID
	status, respBody, err := c.mcpRelayRequest(http.MethodGet, relayBase, mcpRelayWrongBearer, nil)
	if err != nil {
		return err
	}
	if status != http.StatusUnauthorized {
		return fmt.Errorf("%s (MCP endpoint, wrong bearer): expected 401, got %d: %s", relayBase, status, truncate(respBody, 200))
	}
	return nil
}

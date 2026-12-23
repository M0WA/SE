// This file implements the outbound-only HTTP client this agent uses to
// talk to the relay backend on se.mo-sys.de: a long-poll "next job"
// request and a "here's the result" request. Both the base URL and the
// exact paths are plain config/constants here, not baked into business
// logic (loop.go, tools.go), so they're easy to adjust if the backend side's
// contract ever changes again.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// relayNextJobPathFormat and relayResultPathFormat are the relay's real
// endpoint shapes (see internal/adapters/restapi/mcp_relay.go --
// handleMCPRelayNextJob/handleMCPRelayResult -- this agent's own previous
// assumption about these, "/next" + id-in-body, was reconciled against that
// real backend contract):
//
//	GET  {base}/mcp-relay/{serverID}/next-job             -- long-poll for
//	                                                          the next job.
//	                                                          204 No Content
//	                                                          means no job
//	                                                          is currently
//	                                                          queued; 200
//	                                                          with a JSON
//	                                                          body
//	                                                          ({job_id,
//	                                                          tool_name,
//	                                                          arguments_json})
//	                                                          means one is.
//	POST {base}/mcp-relay/{serverID}/jobs/{jobID}/result -- post a result
//	                                                          back
//	                                                          ({output,
//	                                                          is_error}).
//
// Both are authenticated via "Authorization: Bearer <token>". The wire
// shapes below (relayNextJobWire/relayResultWire) are translated to/from
// this package's own Job/JobResult types here, so loop.go/tools.go never
// need to know the wire's exact field names.
const (
	relayNextJobPathFormat = "%s/mcp-relay/%s/next-job"
	relayResultPathFormat  = "%s/mcp-relay/%s/jobs/%s/result"
)

// relayNextJobWire is GET .../next-job's 200 response body, matching
// restapi.relayNextJobResponse exactly.
type relayNextJobWire struct {
	JobID         string `json:"job_id"`
	ToolName      string `json:"tool_name"`
	ArgumentsJSON string `json:"arguments_json"`
}

// relayResultWire is POST .../result's request body, matching
// restapi.relayResultRequest exactly. The job id travels in the URL path,
// not this body.
type relayResultWire struct {
	Output  string `json:"output"`
	IsError bool   `json:"is_error"`
}

// HTTPDoer is the subset of *http.Client this package depends on, so tests
// can substitute a fake.
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// RelayConfig configures a RelayClient.
type RelayConfig struct {
	BaseURL    string
	ServerID   string
	Token      string
	HTTPClient HTTPDoer
}

// RelayClient talks to the relay backend. It never listens on any port --
// every method it has makes a single outbound HTTP request.
type RelayClient struct {
	cfg RelayConfig
}

// NewRelayClient returns a RelayClient configured per cfg. cfg.BaseURL's
// trailing slash, if any, is trimmed so path formatting never produces a
// doubled "//".
func NewRelayClient(cfg RelayConfig) *RelayClient {
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	return &RelayClient{cfg: cfg}
}

// NextJob long-polls the relay for the next job addressed to this agent's
// ServerID. It returns (nil, nil) when the relay reports no job is
// currently queued (204 No Content) -- the caller should retry immediately
// in that case, per the relay's own long-poll contract. Any transport
// error or unexpected status is returned as an error, for the caller to
// back off on.
func (c *RelayClient) NextJob(ctx context.Context) (*Job, error) {
	url := fmt.Sprintf(relayNextJobPathFormat, c.cfg.BaseURL, c.cfg.ServerID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("building next-job request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	req.Header.Set("Accept", "application/json")

	resp, err := c.cfg.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("polling for next job: %w", err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusNoContent:
		io.Copy(io.Discard, resp.Body) //nolint:errcheck // best-effort drain before close
		return nil, nil
	case http.StatusOK:
		var wire relayNextJobWire
		if err := json.NewDecoder(resp.Body).Decode(&wire); err != nil {
			return nil, fmt.Errorf("decoding job: %w", err)
		}
		args := json.RawMessage(wire.ArgumentsJSON)
		if len(args) == 0 {
			args = json.RawMessage("{}")
		}
		return &Job{ID: wire.JobID, Tool: wire.ToolName, Args: args}, nil
	default:
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("next-job request: unexpected status %d: %s", resp.StatusCode, string(body))
	}
}

// PostResult posts result back to the relay, using result.ID as the
// {jobID} URL path segment (the backend's own contract keeps the job id out
// of the body). Exactly one of result.Output/result.Error is expected to be
// set (see JobResult's own doc comment); whichever it is becomes the wire
// body's "output" string, with "is_error" true iff result.Error was set.
// Any non-2xx status or transport error is returned as an error, for the
// caller to back off and (depending on the caller's own policy) possibly
// retry.
func (c *RelayClient) PostResult(ctx context.Context, result JobResult) error {
	wire := relayResultWire{Output: string(result.Output), IsError: false}
	if result.Error != "" {
		wire = relayResultWire{Output: result.Error, IsError: true}
	}
	// relayResultWire is a plain string/bool struct -- marshaling it cannot
	// fail (no custom MarshalJSON involved, unlike JobResult.Output's
	// json.RawMessage), so no error path to handle here.
	body, _ := json.Marshal(wire)

	url := fmt.Sprintf(relayResultPathFormat, c.cfg.BaseURL, c.cfg.ServerID, result.ID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("building result request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.cfg.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("posting result: %w", err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body) //nolint:errcheck // best-effort drain before close

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("result request: unexpected status %d", resp.StatusCode)
	}
	return nil
}

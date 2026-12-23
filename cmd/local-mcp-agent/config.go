package main

import (
	"errors"
	"fmt"
	"strconv"
	"time"
)

// Defaults for every LOCAL_MCP_AGENT_* env var -- see
// packaging/local-mcp-agent/local-mcp-agent.env for the operator-facing
// documentation of each one.
const (
	defaultRelayBaseURL = "https://se.mo-sys.de"
	defaultAuditLogFile = "/var/log/searchengine-local-mcp-agent/audit.log"

	// defaultPollTimeoutSeconds bounds a single "next job" long-poll HTTP
	// request. ASSUMPTION (not yet reconciled with the backend's real
	// contract, see this package's own doc comment and the final report
	// that shipped this file): the backend's own long-poll window is
	// assumed to be around 60s, so this client-side timeout is set
	// comfortably longer than that -- long enough that an ordinary
	// server-side long-poll return is never mistaken for a network
	// failure, short enough that a genuinely wedged connection is
	// detected and retried in bounded time. Adjust
	// LOCAL_MCP_AGENT_POLL_TIMEOUT_SECONDS once the real backend window is
	// known, if it differs from this assumption.
	defaultPollTimeoutSeconds = 90
)

// Config is this binary's full runtime configuration, read once at startup
// from the environment (see LoadConfig) -- an .env file loaded by systemd's
// EnvironmentFile=, same convention as every other standalone binary in
// this repo (packaging/gpu-control/gpu-control.env), rather than a new
// config format: an operator already familiar with installing any other
// searchengine .deb has nothing new to learn.
type Config struct {
	// RelayBaseURL is the base URL of the relay backend this agent polls
	// for jobs and posts results to -- e.g. https://se.mo-sys.de. This
	// agent never listens on any port and never terminates TLS itself; it
	// only makes ordinary outbound HTTPS requests against this URL, the
	// same way any REST API client would.
	RelayBaseURL string

	// ServerID is the identifier this agent is registered as in
	// searchengine's own self-service MCP-server list (the row's id) --
	// it's embedded in every relay request path so the backend knows
	// which operator machine is polling.
	ServerID string

	// Token is the bearer token authenticating every relay request --
	// pasted in by the operator from their self-service MCP-server row's
	// APIKey field (the same secret the backend uses to authorize jobs
	// addressed to ServerID).
	Token string

	// AllowlistRoot is the single directory read_file/write_file (and
	// run_shell's cwd) are confined to -- required, since there is no safe
	// default filesystem root for an arbitrary command-execution agent to
	// assume.
	AllowlistRoot string

	// AuditLogFile is where every tool execution (tool, args,
	// result/error, timestamp) is appended as one JSON line, independent
	// of whatever the systemd journal captures.
	AuditLogFile string

	// PollTimeout bounds a single "next job" long-poll HTTP request -- see
	// defaultPollTimeoutSeconds's comment on the assumption behind its
	// default.
	PollTimeout time.Duration
}

// LoadConfig reads every LOCAL_MCP_AGENT_* variable via getenv (os.Getenv in
// production main(); a map lookup in tests) and validates the result.
// getenv is expected to return "" for an unset variable, matching
// os.Getenv's own behavior.
func LoadConfig(getenv func(string) string) (Config, error) {
	get := func(key, fallback string) string {
		if v := getenv(key); v != "" {
			return v
		}
		return fallback
	}

	cfg := Config{
		RelayBaseURL:  get("LOCAL_MCP_AGENT_RELAY_BASE_URL", defaultRelayBaseURL),
		ServerID:      get("LOCAL_MCP_AGENT_SERVER_ID", ""),
		Token:         get("LOCAL_MCP_AGENT_TOKEN", ""),
		AllowlistRoot: get("LOCAL_MCP_AGENT_ALLOWLIST_ROOT", ""),
		AuditLogFile:  get("LOCAL_MCP_AGENT_AUDIT_LOG_FILE", defaultAuditLogFile),
	}

	rawTimeout := get("LOCAL_MCP_AGENT_POLL_TIMEOUT_SECONDS", "")
	if rawTimeout == "" {
		cfg.PollTimeout = time.Duration(defaultPollTimeoutSeconds) * time.Second
	} else {
		n, err := strconv.Atoi(rawTimeout)
		if err != nil || n <= 0 {
			return Config{}, fmt.Errorf("LOCAL_MCP_AGENT_POLL_TIMEOUT_SECONDS: invalid value %q, must be a positive integer number of seconds", rawTimeout)
		}
		cfg.PollTimeout = time.Duration(n) * time.Second
	}

	if cfg.ServerID == "" {
		return Config{}, errors.New("LOCAL_MCP_AGENT_SERVER_ID must be set -- refusing to start with no identity to poll jobs under")
	}
	if cfg.Token == "" {
		return Config{}, errors.New("LOCAL_MCP_AGENT_TOKEN must be set -- paste in the APIKey from this machine's self-service MCP-server row")
	}
	if cfg.AllowlistRoot == "" {
		return Config{}, errors.New("LOCAL_MCP_AGENT_ALLOWLIST_ROOT must be set -- refusing to start a filesystem-and-shell agent with no configured allowlist root")
	}

	return cfg, nil
}

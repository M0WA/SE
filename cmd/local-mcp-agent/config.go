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
	defaultListenAddr    = "0.0.0.0:8443"
	defaultStateDir      = "/var/lib/searchengine-local-mcp-agent"
	defaultAuditLogFile  = "/var/log/searchengine-local-mcp-agent/audit.log"
	defaultElicitTimeout = 150 * time.Second // bounded wait for an approve/deny answer, well under the chat side's own ceiling

	defaultTailscaleHostname   = "local-mcp-agent"
	defaultTailscaleFunnelPort = 443
)

// Config is this binary's full runtime configuration, read once at startup
// from the environment (see LoadConfig) -- an .env file loaded by systemd's
// EnvironmentFile=, same convention as every other binary in this repo
// (packaging/*.env, packaging/gpu-control/gpu-control.env), rather than a
// new YAML format: it needs no nested structure, and sticking to the
// existing env-var convention means an operator already familiar with
// installing any other searchengine .deb has nothing new to learn.
type Config struct {
	// ListenAddr is the host:port this binary's own HTTPS server binds --
	// unlike every other service in this repo, there is no reverse proxy in
	// front of it (it runs standalone on an arbitrary user machine), so it
	// terminates TLS itself; see ResolveTLSConfig.
	ListenAddr string

	// Token is the bearer token required on every MCP request. Left blank,
	// one is generated on first run and persisted to TokenFile (see
	// ResolveToken) so it survives a restart; set explicitly here to use an
	// operator-supplied token instead.
	Token     string
	TokenFile string

	// TLSCertFile/TLSKeyFile are an operator-supplied cert/key pair. Both
	// must be set together, or both left blank to auto-generate and reuse a
	// self-signed cert under TLSStateDir instead (see ResolveTLSConfig).
	TLSCertFile string
	TLSKeyFile  string
	TLSStateDir string

	// AllowlistRoot is the single directory read_file/write_file are
	// confined to (see ResolveInRoot) -- required, since there is no safe
	// default filesystem root for an arbitrary command-execution agent to
	// assume.
	AllowlistRoot string

	// AuditLogFile is where every tool call is appended as one JSON line
	// (see AuditLogger) -- independent of whatever the systemd journal
	// captures.
	AuditLogFile string

	// ElicitTimeout bounds how long run_shell waits for the connected MCP
	// client to answer its approve/deny elicitation before treating it as a
	// denial.
	ElicitTimeout time.Duration

	// TunnelMode selects how this binary's MCP endpoint becomes reachable
	// from se.mo-sys.de's chat backend -- see tunnel.go.
	TunnelMode TunnelMode

	// TailscaleAuthKey/TailscaleHostname/TailscaleStateDir/
	// TailscaleFunnelPort configure the embedded tsnet node used when
	// TunnelMode is TunnelModeTailscaleFunnel; ignored otherwise. The auth
	// key is an operator-supplied Tailscale credential (generated in the
	// Tailscale admin console) -- this repo never issues, stores, or sees
	// it beyond passing it through to tsnet for this one process.
	TailscaleAuthKey    string
	TailscaleHostname   string
	TailscaleStateDir   string
	TailscaleFunnelPort int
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
		ListenAddr:        get("LOCAL_MCP_AGENT_LISTEN_ADDR", defaultListenAddr),
		Token:             get("LOCAL_MCP_AGENT_TOKEN", ""),
		TokenFile:         get("LOCAL_MCP_AGENT_TOKEN_FILE", defaultStateDir+"/token"),
		TLSCertFile:       get("LOCAL_MCP_AGENT_TLS_CERT_FILE", ""),
		TLSKeyFile:        get("LOCAL_MCP_AGENT_TLS_KEY_FILE", ""),
		TLSStateDir:       get("LOCAL_MCP_AGENT_TLS_STATE_DIR", defaultStateDir),
		AllowlistRoot:     get("LOCAL_MCP_AGENT_ALLOWLIST_ROOT", ""),
		AuditLogFile:      get("LOCAL_MCP_AGENT_AUDIT_LOG_FILE", defaultAuditLogFile),
		TunnelMode:        TunnelMode(get("LOCAL_MCP_AGENT_TUNNEL_MODE", string(TunnelModeDirect))),
		TailscaleAuthKey:  get("LOCAL_MCP_AGENT_TAILSCALE_AUTHKEY", ""),
		TailscaleHostname: get("LOCAL_MCP_AGENT_TAILSCALE_HOSTNAME", defaultTailscaleHostname),
		TailscaleStateDir: get("LOCAL_MCP_AGENT_TAILSCALE_STATE_DIR", defaultStateDir+"/tailscale"),
	}

	rawTimeout := get("LOCAL_MCP_AGENT_ELICIT_TIMEOUT_SECONDS", "")
	if rawTimeout == "" {
		cfg.ElicitTimeout = defaultElicitTimeout
	} else {
		n, err := strconv.Atoi(rawTimeout)
		if err != nil || n <= 0 {
			return Config{}, fmt.Errorf("LOCAL_MCP_AGENT_ELICIT_TIMEOUT_SECONDS: invalid value %q, must be a positive integer number of seconds", rawTimeout)
		}
		cfg.ElicitTimeout = time.Duration(n) * time.Second
	}

	rawFunnelPort := get("LOCAL_MCP_AGENT_TAILSCALE_FUNNEL_PORT", "")
	if rawFunnelPort == "" {
		cfg.TailscaleFunnelPort = defaultTailscaleFunnelPort
	} else {
		n, err := strconv.Atoi(rawFunnelPort)
		if err != nil {
			return Config{}, fmt.Errorf("LOCAL_MCP_AGENT_TAILSCALE_FUNNEL_PORT: invalid value %q, must be an integer", rawFunnelPort)
		}
		cfg.TailscaleFunnelPort = n
	}

	if cfg.AllowlistRoot == "" {
		return Config{}, errors.New("LOCAL_MCP_AGENT_ALLOWLIST_ROOT must be set -- refusing to start a filesystem-and-shell agent with no configured allowlist root")
	}
	if (cfg.TLSCertFile == "") != (cfg.TLSKeyFile == "") {
		return Config{}, errors.New("LOCAL_MCP_AGENT_TLS_CERT_FILE and LOCAL_MCP_AGENT_TLS_KEY_FILE must either both be set or both be left blank")
	}

	switch cfg.TunnelMode {
	case TunnelModeDirect:
		// Today's existing behavior -- nothing further to validate.
	case TunnelModeTailscaleFunnel:
		if cfg.TailscaleAuthKey == "" {
			return Config{}, errors.New("LOCAL_MCP_AGENT_TAILSCALE_AUTHKEY must be set when LOCAL_MCP_AGENT_TUNNEL_MODE=tailscale-funnel -- generate one in the Tailscale admin console (Settings > Keys)")
		}
		if cfg.TailscaleFunnelPort != 443 && cfg.TailscaleFunnelPort != 8443 && cfg.TailscaleFunnelPort != 10000 {
			return Config{}, fmt.Errorf("LOCAL_MCP_AGENT_TAILSCALE_FUNNEL_PORT: invalid value %d, Tailscale Funnel only supports 443, 8443, or 10000", cfg.TailscaleFunnelPort)
		}
		if cfg.TLSCertFile != "" || cfg.TLSKeyFile != "" {
			return Config{}, errors.New("LOCAL_MCP_AGENT_TLS_CERT_FILE/LOCAL_MCP_AGENT_TLS_KEY_FILE are not used in tailscale-funnel mode -- Tailscale Funnel provisions its own trusted certificate")
		}
	default:
		return Config{}, fmt.Errorf("LOCAL_MCP_AGENT_TUNNEL_MODE: invalid value %q, must be %q or %q", string(cfg.TunnelMode), string(TunnelModeDirect), string(TunnelModeTailscaleFunnel))
	}

	return cfg, nil
}

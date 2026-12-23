package main

import (
	"testing"
	"time"
)

func getenvFromMap(m map[string]string) func(string) string {
	return func(key string) string { return m[key] }
}

func TestLoadConfigDefaults(t *testing.T) {
	cfg, err := LoadConfig(getenvFromMap(map[string]string{
		"LOCAL_MCP_AGENT_ALLOWLIST_ROOT": "/srv/allowed",
	}))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.ListenAddr != defaultListenAddr {
		t.Errorf("ListenAddr = %q, want default %q", cfg.ListenAddr, defaultListenAddr)
	}
	if cfg.TokenFile != defaultStateDir+"/token" {
		t.Errorf("TokenFile = %q", cfg.TokenFile)
	}
	if cfg.TLSStateDir != defaultStateDir {
		t.Errorf("TLSStateDir = %q", cfg.TLSStateDir)
	}
	if cfg.AuditLogFile != defaultAuditLogFile {
		t.Errorf("AuditLogFile = %q", cfg.AuditLogFile)
	}
	if cfg.ElicitTimeout != defaultElicitTimeout {
		t.Errorf("ElicitTimeout = %v, want %v", cfg.ElicitTimeout, defaultElicitTimeout)
	}
	if cfg.Token != "" || cfg.TLSCertFile != "" || cfg.TLSKeyFile != "" {
		t.Errorf("expected blank optional fields, got %+v", cfg)
	}
	if cfg.TunnelMode != TunnelModeDirect {
		t.Errorf("TunnelMode = %q, want default %q", cfg.TunnelMode, TunnelModeDirect)
	}
	if cfg.TailscaleHostname != defaultTailscaleHostname {
		t.Errorf("TailscaleHostname = %q, want default %q", cfg.TailscaleHostname, defaultTailscaleHostname)
	}
	if cfg.TailscaleStateDir != defaultStateDir+"/tailscale" {
		t.Errorf("TailscaleStateDir = %q", cfg.TailscaleStateDir)
	}
	if cfg.TailscaleFunnelPort != defaultTailscaleFunnelPort {
		t.Errorf("TailscaleFunnelPort = %d, want default %d", cfg.TailscaleFunnelPort, defaultTailscaleFunnelPort)
	}
	if cfg.TailscaleAuthKey != "" {
		t.Errorf("expected blank TailscaleAuthKey, got %q", cfg.TailscaleAuthKey)
	}
}

func TestLoadConfigInvalidTunnelMode(t *testing.T) {
	_, err := LoadConfig(getenvFromMap(map[string]string{
		"LOCAL_MCP_AGENT_ALLOWLIST_ROOT": "/srv/allowed",
		"LOCAL_MCP_AGENT_TUNNEL_MODE":    "carrier-pigeon",
	}))
	if err == nil {
		t.Fatal("expected error for invalid tunnel mode, got nil")
	}
}

func TestLoadConfigInvalidTailscaleFunnelPortValue(t *testing.T) {
	_, err := LoadConfig(getenvFromMap(map[string]string{
		"LOCAL_MCP_AGENT_ALLOWLIST_ROOT":        "/srv/allowed",
		"LOCAL_MCP_AGENT_TAILSCALE_FUNNEL_PORT": "not-a-port",
	}))
	if err == nil {
		t.Fatal("expected error for non-numeric funnel port, got nil")
	}
}

func TestLoadConfigTailscaleFunnelMissingAuthKey(t *testing.T) {
	_, err := LoadConfig(getenvFromMap(map[string]string{
		"LOCAL_MCP_AGENT_ALLOWLIST_ROOT": "/srv/allowed",
		"LOCAL_MCP_AGENT_TUNNEL_MODE":    "tailscale-funnel",
	}))
	if err == nil {
		t.Fatal("expected error for missing LOCAL_MCP_AGENT_TAILSCALE_AUTHKEY, got nil")
	}
}

func TestLoadConfigTailscaleFunnelInvalidPort(t *testing.T) {
	_, err := LoadConfig(getenvFromMap(map[string]string{
		"LOCAL_MCP_AGENT_ALLOWLIST_ROOT":        "/srv/allowed",
		"LOCAL_MCP_AGENT_TUNNEL_MODE":           "tailscale-funnel",
		"LOCAL_MCP_AGENT_TAILSCALE_AUTHKEY":     "tskey-auth-xxx",
		"LOCAL_MCP_AGENT_TAILSCALE_FUNNEL_PORT": "9999",
	}))
	if err == nil {
		t.Fatal("expected error for unsupported funnel port, got nil")
	}
}

func TestLoadConfigTailscaleFunnelRejectsOperatorTLSCert(t *testing.T) {
	_, err := LoadConfig(getenvFromMap(map[string]string{
		"LOCAL_MCP_AGENT_ALLOWLIST_ROOT":    "/srv/allowed",
		"LOCAL_MCP_AGENT_TUNNEL_MODE":       "tailscale-funnel",
		"LOCAL_MCP_AGENT_TAILSCALE_AUTHKEY": "tskey-auth-xxx",
		"LOCAL_MCP_AGENT_TLS_CERT_FILE":     "/tmp/cert.pem",
		"LOCAL_MCP_AGENT_TLS_KEY_FILE":      "/tmp/key.pem",
	}))
	if err == nil {
		t.Fatal("expected error for operator TLS cert/key in tailscale-funnel mode, got nil")
	}
}

func TestLoadConfigTailscaleFunnelValid(t *testing.T) {
	cfg, err := LoadConfig(getenvFromMap(map[string]string{
		"LOCAL_MCP_AGENT_ALLOWLIST_ROOT":        "/srv/allowed",
		"LOCAL_MCP_AGENT_TUNNEL_MODE":           "tailscale-funnel",
		"LOCAL_MCP_AGENT_TAILSCALE_AUTHKEY":     "tskey-auth-xxx",
		"LOCAL_MCP_AGENT_TAILSCALE_HOSTNAME":    "my-laptop",
		"LOCAL_MCP_AGENT_TAILSCALE_STATE_DIR":   "/tmp/ts-state",
		"LOCAL_MCP_AGENT_TAILSCALE_FUNNEL_PORT": "8443",
	}))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.TunnelMode != TunnelModeTailscaleFunnel {
		t.Errorf("TunnelMode = %q", cfg.TunnelMode)
	}
	if cfg.TailscaleAuthKey != "tskey-auth-xxx" {
		t.Errorf("TailscaleAuthKey = %q", cfg.TailscaleAuthKey)
	}
	if cfg.TailscaleHostname != "my-laptop" {
		t.Errorf("TailscaleHostname = %q", cfg.TailscaleHostname)
	}
	if cfg.TailscaleStateDir != "/tmp/ts-state" {
		t.Errorf("TailscaleStateDir = %q", cfg.TailscaleStateDir)
	}
	if cfg.TailscaleFunnelPort != 8443 {
		t.Errorf("TailscaleFunnelPort = %d", cfg.TailscaleFunnelPort)
	}
}

func TestLoadConfigOverrides(t *testing.T) {
	cfg, err := LoadConfig(getenvFromMap(map[string]string{
		"LOCAL_MCP_AGENT_ALLOWLIST_ROOT":         "/srv/allowed",
		"LOCAL_MCP_AGENT_LISTEN_ADDR":            "127.0.0.1:9443",
		"LOCAL_MCP_AGENT_TOKEN":                  "mytoken",
		"LOCAL_MCP_AGENT_TOKEN_FILE":             "/tmp/token",
		"LOCAL_MCP_AGENT_TLS_CERT_FILE":          "/tmp/cert.pem",
		"LOCAL_MCP_AGENT_TLS_KEY_FILE":           "/tmp/key.pem",
		"LOCAL_MCP_AGENT_TLS_STATE_DIR":          "/tmp/state",
		"LOCAL_MCP_AGENT_AUDIT_LOG_FILE":         "/tmp/audit.log",
		"LOCAL_MCP_AGENT_ELICIT_TIMEOUT_SECONDS": "30",
	}))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.ListenAddr != "127.0.0.1:9443" {
		t.Errorf("ListenAddr = %q", cfg.ListenAddr)
	}
	if cfg.Token != "mytoken" {
		t.Errorf("Token = %q", cfg.Token)
	}
	if cfg.ElicitTimeout != 30*time.Second {
		t.Errorf("ElicitTimeout = %v", cfg.ElicitTimeout)
	}
}

func TestLoadConfigMissingAllowlistRoot(t *testing.T) {
	_, err := LoadConfig(getenvFromMap(nil))
	if err == nil {
		t.Fatal("expected error for missing allowlist root, got nil")
	}
}

func TestLoadConfigInvalidElicitTimeout(t *testing.T) {
	for _, v := range []string{"notanumber", "0", "-5"} {
		_, err := LoadConfig(getenvFromMap(map[string]string{
			"LOCAL_MCP_AGENT_ALLOWLIST_ROOT":         "/srv/allowed",
			"LOCAL_MCP_AGENT_ELICIT_TIMEOUT_SECONDS": v,
		}))
		if err == nil {
			t.Errorf("value %q: expected error, got nil", v)
		}
	}
}

func TestLoadConfigMismatchedTLSPair(t *testing.T) {
	_, err := LoadConfig(getenvFromMap(map[string]string{
		"LOCAL_MCP_AGENT_ALLOWLIST_ROOT": "/srv/allowed",
		"LOCAL_MCP_AGENT_TLS_CERT_FILE":  "/tmp/cert.pem",
	}))
	if err == nil {
		t.Fatal("expected error for cert set without key, got nil")
	}

	_, err = LoadConfig(getenvFromMap(map[string]string{
		"LOCAL_MCP_AGENT_ALLOWLIST_ROOT": "/srv/allowed",
		"LOCAL_MCP_AGENT_TLS_KEY_FILE":   "/tmp/key.pem",
	}))
	if err == nil {
		t.Fatal("expected error for key set without cert, got nil")
	}
}

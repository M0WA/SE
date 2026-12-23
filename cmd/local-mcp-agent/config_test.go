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

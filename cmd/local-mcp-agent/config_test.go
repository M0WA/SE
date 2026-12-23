package main

import (
	"testing"
	"time"
)

func mapGetenv(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadConfig_Defaults(t *testing.T) {
	cfg, err := LoadConfig(mapGetenv(map[string]string{
		"LOCAL_MCP_AGENT_SERVER_ID":      "server-1",
		"LOCAL_MCP_AGENT_TOKEN":          "tok",
		"LOCAL_MCP_AGENT_ALLOWLIST_ROOT": "/tmp",
	}))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.RelayBaseURL != defaultRelayBaseURL {
		t.Errorf("RelayBaseURL = %q, want %q", cfg.RelayBaseURL, defaultRelayBaseURL)
	}
	if cfg.AuditLogFile != defaultAuditLogFile {
		t.Errorf("AuditLogFile = %q, want %q", cfg.AuditLogFile, defaultAuditLogFile)
	}
	if cfg.PollTimeout != time.Duration(defaultPollTimeoutSeconds)*time.Second {
		t.Errorf("PollTimeout = %v, want %v", cfg.PollTimeout, time.Duration(defaultPollTimeoutSeconds)*time.Second)
	}
}

func TestLoadConfig_Overrides(t *testing.T) {
	cfg, err := LoadConfig(mapGetenv(map[string]string{
		"LOCAL_MCP_AGENT_RELAY_BASE_URL":       "https://example.test",
		"LOCAL_MCP_AGENT_SERVER_ID":            "server-1",
		"LOCAL_MCP_AGENT_TOKEN":                "tok",
		"LOCAL_MCP_AGENT_ALLOWLIST_ROOT":       "/tmp",
		"LOCAL_MCP_AGENT_AUDIT_LOG_FILE":       "/tmp/audit.log",
		"LOCAL_MCP_AGENT_POLL_TIMEOUT_SECONDS": "45",
	}))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.RelayBaseURL != "https://example.test" {
		t.Errorf("RelayBaseURL = %q", cfg.RelayBaseURL)
	}
	if cfg.AuditLogFile != "/tmp/audit.log" {
		t.Errorf("AuditLogFile = %q", cfg.AuditLogFile)
	}
	if cfg.PollTimeout != 45*time.Second {
		t.Errorf("PollTimeout = %v", cfg.PollTimeout)
	}
}

func TestLoadConfig_InvalidPollTimeout(t *testing.T) {
	for _, v := range []string{"abc", "0", "-5"} {
		_, err := LoadConfig(mapGetenv(map[string]string{
			"LOCAL_MCP_AGENT_SERVER_ID":            "server-1",
			"LOCAL_MCP_AGENT_TOKEN":                "tok",
			"LOCAL_MCP_AGENT_ALLOWLIST_ROOT":       "/tmp",
			"LOCAL_MCP_AGENT_POLL_TIMEOUT_SECONDS": v,
		}))
		if err == nil {
			t.Errorf("value %q: expected error, got nil", v)
		}
	}
}

func TestLoadConfig_MissingRequired(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
	}{
		{"missing server id", map[string]string{"LOCAL_MCP_AGENT_TOKEN": "tok", "LOCAL_MCP_AGENT_ALLOWLIST_ROOT": "/tmp"}},
		{"missing token", map[string]string{"LOCAL_MCP_AGENT_SERVER_ID": "s1", "LOCAL_MCP_AGENT_ALLOWLIST_ROOT": "/tmp"}},
		{"missing allowlist root", map[string]string{"LOCAL_MCP_AGENT_SERVER_ID": "s1", "LOCAL_MCP_AGENT_TOKEN": "tok"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := LoadConfig(mapGetenv(c.env))
			if err == nil {
				t.Fatal("expected error, got nil")
			}
		})
	}
}

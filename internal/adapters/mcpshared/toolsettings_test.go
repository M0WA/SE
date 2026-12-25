package mcpshared_test

import (
	"testing"

	"searchengine/internal/adapters/mcpshared"
)

func TestParseEnv(t *testing.T) {
	if got := mcpshared.ParseEnv(""); got != nil {
		t.Errorf("expected nil for an empty env var, got %+v", got)
	}
	if got := mcpshared.ParseEnv("not json"); got != nil {
		t.Errorf("expected nil for an unparseable env var, got %+v", got)
	}
	got := mcpshared.ParseEnv(`{"run_python":{"enabled":false,"network_enabled":true},"run_go":{"enabled":true,"network_enabled":false}}`)
	want := map[string]mcpshared.ToolSetting{
		"run_python": {Enabled: false, NetworkEnabled: true},
		"run_go":     {Enabled: true, NetworkEnabled: false},
	}
	if len(got) != len(want) || got["run_python"] != want["run_python"] || got["run_go"] != want["run_go"] {
		t.Errorf("ParseEnv(...) = %+v, want %+v", got, want)
	}
}

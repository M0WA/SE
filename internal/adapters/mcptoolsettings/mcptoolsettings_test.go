package mcptoolsettings_test

import (
	"testing"

	"searchengine/internal/adapters/mcptoolsettings"
)

func TestParseEnv(t *testing.T) {
	if got := mcptoolsettings.ParseEnv(""); got != nil {
		t.Errorf("expected nil for an empty env var, got %+v", got)
	}
	if got := mcptoolsettings.ParseEnv("not json"); got != nil {
		t.Errorf("expected nil for an unparseable env var, got %+v", got)
	}
	got := mcptoolsettings.ParseEnv(`{"run_python":{"enabled":false,"network_enabled":true},"run_go":{"enabled":true,"network_enabled":false}}`)
	want := map[string]mcptoolsettings.ToolSetting{
		"run_python": {Enabled: false, NetworkEnabled: true},
		"run_go":     {Enabled: true, NetworkEnabled: false},
	}
	if len(got) != len(want) || got["run_python"] != want["run_python"] || got["run_go"] != want["run_go"] {
		t.Errorf("ParseEnv(...) = %+v, want %+v", got, want)
	}
}

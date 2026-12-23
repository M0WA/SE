package main

import "testing"

// TestNewTailscaleServer exercises only struct construction -- no network
// call happens until a *tsnet.Server method is invoked (ListenFunnel,
// Start, ...), none of which this test calls -- see tunnel.go's own doc
// comment for why that makes this safe and meaningful to assert without a
// live Tailscale account.
func TestNewTailscaleServer(t *testing.T) {
	cfg := Config{
		TailscaleAuthKey:  "tskey-auth-xxx",
		TailscaleHostname: "my-laptop",
		TailscaleStateDir: "/tmp/ts-state",
	}
	srv := NewTailscaleServer(cfg)
	if srv.Hostname != cfg.TailscaleHostname {
		t.Errorf("Hostname = %q, want %q", srv.Hostname, cfg.TailscaleHostname)
	}
	if srv.AuthKey != cfg.TailscaleAuthKey {
		t.Errorf("AuthKey = %q, want %q", srv.AuthKey, cfg.TailscaleAuthKey)
	}
	if srv.Dir != cfg.TailscaleStateDir {
		t.Errorf("Dir = %q, want %q", srv.Dir, cfg.TailscaleStateDir)
	}
}

func TestTunnelModeConstants(t *testing.T) {
	if TunnelModeDirect != "direct" {
		t.Errorf("TunnelModeDirect = %q", TunnelModeDirect)
	}
	if TunnelModeTailscaleFunnel != "tailscale-funnel" {
		t.Errorf("TunnelModeTailscaleFunnel = %q", TunnelModeTailscaleFunnel)
	}
}

package application

import (
	"context"
	"testing"

	"searchengine/internal/domain"
)

func boolPtr(b bool) *bool { return &b }

// TestChatService_MCPEnv_CarriesWebEnabled proves every spawned stdio server learns whether Web is
// on for the turn: SE_WEB_ENABLED=1 when on (the default, or an explicit per-question override), 0
// when explicitly turned off per-question -- there is no more admin-configured default to vary.
func TestChatService_MCPEnv_CarriesWebEnabled(t *testing.T) {
	cases := []struct {
		name string
		opt  *bool
		want string
	}{
		{"default on (opts.WebSearch nil)", nil, "1"},
		{"per-question on explicit", boolPtr(true), "1"},
		{"per-question off explicit", boolPtr(false), "0"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			endpoints := &fakeChatEndpointStore{endpoint: domain.ChatModel{Enabled: true}}
			completer, servers, provider := mcpEnvTestFixtures()
			svc := NewChatService(completer, servers, provider, nil, nil, endpoints, VisionConfig{})
			if _, err := svc.Chat(context.Background(), []domain.ChatMessage{{Role: domain.ChatRoleUser, Content: "hi"}}, ChatOptions{WebSearch: c.opt}); err != nil {
				t.Fatal(err)
			}
			if got := provider.openedEnv["SE_WEB_ENABLED"]; got != c.want {
				t.Errorf("env[SE_WEB_ENABLED] = %q, want %q (env=%v)", got, c.want, provider.openedEnv)
			}
		})
	}
}

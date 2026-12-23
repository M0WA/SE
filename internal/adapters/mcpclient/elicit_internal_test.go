package mcpclient

import (
	"context"
	"errors"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestElicitationHandlerFor_FormModeAcceptAndDecline white-box tests the
// shape elicitationHandlerFor converts ports.ElicitFunc's approved bool
// into: the SDK's own "accept"/"decline" Action strings, for the default
// (empty, inferred as "form") mode.
func TestElicitationHandlerFor_FormModeAcceptAndDecline(t *testing.T) {
	for _, c := range []struct {
		approved bool
		want     string
	}{{true, "accept"}, {false, "decline"}} {
		var gotServer, gotMessage string
		h := elicitationHandlerFor("my-server", func(_ context.Context, serverName, message string) (bool, error) {
			gotServer, gotMessage = serverName, message
			return c.approved, nil
		})
		res, err := h(context.Background(), &mcp.ElicitRequest{Params: &mcp.ElicitParams{Message: "proceed?"}})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Action != c.want {
			t.Errorf("approved=%v: got action %q, want %q", c.approved, res.Action, c.want)
		}
		if gotServer != "my-server" || gotMessage != "proceed?" {
			t.Errorf("elicit func saw serverName=%q message=%q", gotServer, gotMessage)
		}
	}
}

// TestElicitationHandlerFor_ElicitFuncErrorPropagates proves an
// infrastructure error from ports.ElicitFunc (e.g. the chat job vanished)
// reaches the SDK as a plain error, not wrapped into a decline.
func TestElicitationHandlerFor_ElicitFuncErrorPropagates(t *testing.T) {
	wantErr := errors.New("job no longer running")
	h := elicitationHandlerFor("s", func(context.Context, string, string) (bool, error) { return false, wantErr })
	res, err := h(context.Background(), &mcp.ElicitRequest{Params: &mcp.ElicitParams{Message: "x"}})
	if res != nil || !errors.Is(err, wantErr) {
		t.Fatalf("got res=%+v err=%v, want nil result and the wrapped error", res, err)
	}
}

// TestElicitationHandlerFor_URLModeDeclinedWithoutCallingElicitFunc is the
// white-box counterpart of client_test.go's
// TestProvider_Open_Elicitation_URLModeRefusedByCapabilities: it proves
// elicitationHandlerFor ITSELF declines "url" mode without ever invoking
// ports.ElicitFunc, a branch a real server/client pair can never reach
// (the SDK's own capability check refuses "url" mode first -- see that
// test's own doc comment).
func TestElicitationHandlerFor_URLModeDeclinedWithoutCallingElicitFunc(t *testing.T) {
	called := false
	h := elicitationHandlerFor("s", func(context.Context, string, string) (bool, error) {
		called = true
		return true, nil
	})
	res, err := h(context.Background(), &mcp.ElicitRequest{Params: &mcp.ElicitParams{Mode: "url", URL: "https://example.invalid/confirm"}})
	if err != nil || res.Action != "decline" {
		t.Fatalf("got res=%+v err=%v, want a plain decline", res, err)
	}
	if called {
		t.Error("url mode must never reach ElicitFunc")
	}
}

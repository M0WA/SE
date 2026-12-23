package httpgpumode

import (
	"context"
	"math"
	"net/http"
	"testing"

	"searchengine/internal/domain"
)

// TestDo_EncodingRequestBodyFails exercises do()'s json.Marshal error
// branch directly: every exported caller (Switch/SetChatModel) only ever
// passes a plain string-only request struct, which can never fail to
// marshal, so this body is otherwise unreachable through any exported
// entry point. An internal test (package httpgpumode, not
// httpgpumode_test) is required since do is unexported.
func TestDo_EncodingRequestBodyFails(t *testing.T) {
	c := &Client{HTTPClient: http.DefaultClient}
	cfg := domain.GPUModeSettings{ControlBaseURL: "http://127.0.0.1", ControlAPIKey: "x"}
	_, _, err := c.do(context.Background(), cfg, http.MethodPost, "/gpu/api/mode",
		map[string]float64{"x": math.NaN()}, http.StatusOK)
	if err == nil {
		t.Fatal("expected an error encoding a body that json.Marshal cannot represent")
	}
}

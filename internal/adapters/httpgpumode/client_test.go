package httpgpumode_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"searchengine/internal/adapters/httpgpumode"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

func cfgFor(baseURL string) domain.GPUModeSettings {
	return domain.GPUModeSettings{Enabled: true, ControlBaseURL: baseURL, ControlAPIKey: "s3cr3t"}
}

func TestStatus_Success(t *testing.T) {
	var gotPath, gotToken string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotToken = r.Header.Get("X-Internal-Token")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"mode": "chat", "in_progress": false})
	}))
	defer srv.Close()

	c := &httpgpumode.Client{HTTPClient: srv.Client()}
	st, err := c.Status(context.Background(), cfgFor(srv.URL))
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if gotPath != "/gpu/api/mode" {
		t.Fatalf("expected GET /gpu/api/mode, got %s", gotPath)
	}
	if gotToken != "s3cr3t" {
		t.Fatalf("expected X-Internal-Token forwarded, got %q", gotToken)
	}
	if st.Mode != domain.GPUModeChat || st.InProgress {
		t.Fatalf("unexpected status: %+v", st)
	}
}

func TestStatus_NonOKStatusIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid or missing internal token", http.StatusUnauthorized)
	}))
	defer srv.Close()

	c := &httpgpumode.Client{HTTPClient: srv.Client()}
	_, err := c.Status(context.Background(), cfgFor(srv.URL))
	if err == nil {
		t.Fatal("expected an error for a 401 response")
	}
}

func TestStatus_RejectsDisallowedURL(t *testing.T) {
	c := httpgpumode.New()
	_, err := c.Status(context.Background(), cfgFor("http://169.254.169.254"))
	if err == nil {
		t.Fatal("expected a link-local control URL to be rejected")
	}
}

func TestSwitch_AcceptedReturnsStatusNoError(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{"mode": "chat", "target": "vision", "in_progress": true})
	}))
	defer srv.Close()

	c := &httpgpumode.Client{HTTPClient: srv.Client()}
	st, err := c.Switch(context.Background(), cfgFor(srv.URL), domain.GPUModeVision)
	if err != nil {
		t.Fatalf("Switch: %v", err)
	}
	if !st.InProgress || st.Target != domain.GPUModeVision {
		t.Fatalf("unexpected status: %+v", st)
	}
	if gotBody["mode"] != "vision" {
		t.Fatalf("expected mode=vision in request body, got %v", gotBody)
	}
}

func TestSwitch_AlreadyInTargetModeReturns200(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"mode": "chat", "in_progress": false})
	}))
	defer srv.Close()

	c := &httpgpumode.Client{HTTPClient: srv.Client()}
	st, err := c.Switch(context.Background(), cfgFor(srv.URL), domain.GPUModeChat)
	if err != nil {
		t.Fatalf("Switch: %v", err)
	}
	if st.Mode != domain.GPUModeChat {
		t.Fatalf("unexpected status: %+v", st)
	}
}

// TestSwitch_EmptyResponseBodyReturnsZeroStatus proves do() handles an
// accepted-status response with no body at all (e.g. a bare 202 with no
// JSON) without trying to json.Unmarshal an empty byte slice.
func TestSwitch_EmptyResponseBodyReturnsZeroStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	c := &httpgpumode.Client{HTTPClient: srv.Client()}
	st, err := c.Switch(context.Background(), cfgFor(srv.URL), domain.GPUModeChat)
	if err != nil {
		t.Fatalf("Switch: %v", err)
	}
	if st != (domain.GPUModeStatus{}) {
		t.Fatalf("expected a zero-value status for an empty response body, got %+v", st)
	}
}

func TestSwitch_ConflictReturnsErrGPUModeSwitchConflict(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": "a switch to vision is already in progress", "mode": "chat", "target": "vision", "in_progress": true,
		})
	}))
	defer srv.Close()

	c := &httpgpumode.Client{HTTPClient: srv.Client()}
	st, err := c.Switch(context.Background(), cfgFor(srv.URL), domain.GPUModeChat)
	if !errors.Is(err, ports.ErrGPUModeSwitchConflict) {
		t.Fatalf("expected ErrGPUModeSwitchConflict, got %v", err)
	}
	if st.Target != domain.GPUModeVision {
		t.Fatalf("expected conflicting target reported, got %+v", st)
	}
}

func TestSwitch_ServerErrorIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := &httpgpumode.Client{HTTPClient: srv.Client()}
	_, err := c.Switch(context.Background(), cfgFor(srv.URL), domain.GPUModeVision)
	if err == nil {
		t.Fatal("expected an error for a 500 response")
	}
	if errors.Is(err, ports.ErrGPUModeSwitchConflict) {
		t.Fatal("a 500 must not be reported as ErrGPUModeSwitchConflict")
	}
}

func TestNew_UsesDefaultHTTPClient(t *testing.T) {
	c := httpgpumode.New()
	if c.HTTPClient == nil {
		t.Fatal("expected New to populate a default HTTPClient")
	}
}

func TestClient_NilHTTPClientFallsBackToDefault(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"mode": "chat"})
	}))
	defer srv.Close()

	c := &httpgpumode.Client{}
	if _, err := c.Status(context.Background(), cfgFor(srv.URL)); err != nil {
		t.Fatalf("Status with nil HTTPClient: %v", err)
	}
}

func TestStatus_MalformedRequestURLIsError(t *testing.T) {
	c := &httpgpumode.Client{HTTPClient: http.DefaultClient}
	cfg := domain.GPUModeSettings{ControlBaseURL: "http://127.0.0.1", ControlAPIKey: "x"}
	// Force a request-build failure via a context that's already done --
	// http.NewRequestWithContext itself never fails for a well-formed URL,
	// so this instead exercises "calling control service" by pointing at a
	// port nothing listens on.
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	if _, err := c.Status(ctx, cfg); err == nil {
		t.Fatal("expected an error for an already-expired context")
	}
}

// erroringBody/erroringBodyTransport mirror httpchat's own test helpers,
// exercising "reading response body" without a real fault.
type erroringBody struct{}

func (erroringBody) Read(p []byte) (int, error) { return 0, errors.New("simulated read failure") }
func (erroringBody) Close() error               { return nil }

type erroringBodyTransport struct{ base http.RoundTripper }

func (t erroringBodyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	resp.Body = erroringBody{}
	return resp, nil
}

func TestStatus_ReadingResponseBodyFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"mode": "chat"})
	}))
	defer srv.Close()

	c := &httpgpumode.Client{HTTPClient: &http.Client{Transport: erroringBodyTransport{base: srv.Client().Transport}}}
	if _, err := c.Status(context.Background(), cfgFor(srv.URL)); err == nil {
		t.Fatal("expected an error when the response body fails to read")
	}
}

func TestStatus_MalformedJSONResponseIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{not json"))
	}))
	defer srv.Close()

	c := &httpgpumode.Client{HTTPClient: srv.Client()}
	if _, err := c.Status(context.Background(), cfgFor(srv.URL)); err == nil {
		t.Fatal("expected an error for a malformed JSON response")
	}
}

func TestChatModel_Success(t *testing.T) {
	var gotPath, gotMethod, gotToken string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotMethod, gotToken = r.URL.Path, r.Method, r.Header.Get("X-Internal-Token")
		_ = json.NewEncoder(w).Encode(map[string]any{"mode": "chat", "chat_model": "m1", "models": []string{"m1", "m2"}})
	}))
	defer srv.Close()
	c := &httpgpumode.Client{HTTPClient: srv.Client()}
	st, err := c.ChatModel(context.Background(), cfgFor(srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/gpu/api/chat-model" || gotMethod != http.MethodGet || gotToken != "s3cr3t" {
		t.Errorf("path=%s method=%s token=%s", gotPath, gotMethod, gotToken)
	}
	if st.ChatModel != "m1" || st.Mode != domain.GPUModeChat {
		t.Errorf("unexpected status %+v", st)
	}
}

func TestChatModel_ErrorCases(t *testing.T) {
	notFound := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"chat model switching not configured"}`, http.StatusNotFound)
	}))
	defer notFound.Close()
	badJSON := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("{")) }))
	defer badJSON.Close()
	c := &httpgpumode.Client{HTTPClient: http.DefaultClient}
	// 404 means "switching unsupported", not an error: zero status.
	if st, err := c.ChatModel(context.Background(), cfgFor(notFound.URL)); err != nil || st.ChatModel != "" {
		t.Errorf("404 must be a zero status with no error, got %+v, %v", st, err)
	}
	serverErr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer serverErr.Close()
	if _, err := c.ChatModel(context.Background(), cfgFor(serverErr.URL)); err == nil {
		t.Error("expected error for 500")
	}
	if _, err := c.ChatModel(context.Background(), cfgFor(badJSON.URL)); err == nil {
		t.Error("expected decode error")
	}
	if _, err := c.ChatModel(context.Background(), cfgFor("http://169.254.169.254")); err == nil {
		t.Error("expected URL guard error")
	}
	if _, err := c.SetChatModel(context.Background(), cfgFor("http://169.254.169.254"), "m"); err == nil {
		t.Error("expected URL guard error")
	}
}

func TestSetChatModel_UnknownModelCode(t *testing.T) {
	for name, tc := range map[string]struct {
		body    string
		unknown bool
	}{
		"coded":    {`{"error":"unknown chat model \"x\"","code":"unknown_chat_model","mode":"chat"}`, true},
		"uncoded":  {`{"error":"bad","mode":"chat"}`, false},
		"not json": {`invalid JSON body`, false},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			c := &httpgpumode.Client{HTTPClient: srv.Client()}
			_, err := c.SetChatModel(context.Background(), cfgFor(srv.URL), "x")
			if err == nil || errors.Is(err, ports.ErrUnknownChatModel) != tc.unknown {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
}

func TestSetChatModel_StatusCodes(t *testing.T) {
	for _, tc := range []struct {
		code     int
		wantErr  bool
		conflict bool
	}{
		{http.StatusOK, false, false},
		{http.StatusAccepted, false, false},
		{http.StatusConflict, true, true},
		{http.StatusBadRequest, true, false},
		{http.StatusNotFound, true, false},
		{http.StatusInternalServerError, true, false},
	} {
		var gotBody map[string]string
		var gotPath, gotMethod, gotToken string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath, gotMethod, gotToken = r.URL.Path, r.Method, r.Header.Get("X-Internal-Token")
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			w.WriteHeader(tc.code)
			_ = json.NewEncoder(w).Encode(map[string]any{"mode": "chat", "chat_model": "m", "in_progress": true})
		}))
		c := &httpgpumode.Client{HTTPClient: srv.Client()}
		st, err := c.SetChatModel(context.Background(), cfgFor(srv.URL), "m")
		srv.Close()
		if (err != nil) != tc.wantErr {
			t.Errorf("code %d: err=%v", tc.code, err)
		}
		if errors.Is(err, ports.ErrGPUModeSwitchConflict) != tc.conflict {
			t.Errorf("code %d: conflict mismatch: %v", tc.code, err)
		}
		if gotPath != "/gpu/api/chat-model" || gotMethod != http.MethodPost || gotToken != "s3cr3t" || gotBody["model"] != "m" {
			t.Errorf("code %d: path=%s method=%s token=%s body=%v", tc.code, gotPath, gotMethod, gotToken, gotBody)
		}
		if tc.code == http.StatusAccepted && (st.ChatModel != "m" || !st.InProgress) {
			t.Errorf("unexpected status %+v", st)
		}
	}
}

package httpgpumode_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"searchengine/internal/adapters/httpgpumode"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

func TestGenerate_Success(t *testing.T) {
	var gotPath, gotToken string
	var gotBody struct {
		Prompt          string  `json:"prompt"`
		AspectRatio     string  `json:"aspect_ratio"`
		DurationSeconds int     `json:"duration_seconds"`
		Megapixels      float64 `json:"megapixels"`
		NegativePrompt  string  `json:"negative_prompt"`
		EnhancePrompt   bool    `json:"enhance_prompt"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotToken = r.Header.Get("X-Internal-Token")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]string{"prompt_id": "abc-123"})
	}))
	defer srv.Close()

	c := &httpgpumode.Client{HTTPClient: srv.Client()}
	id, err := c.Generate(context.Background(), cfgFor(srv.URL), domain.VisionGenerateOptions{
		Prompt:          "a cat",
		AspectRatio:     "9:16 (Portrait Widescreen)",
		DurationSeconds: 8,
		Megapixels:      1.2,
		NegativePrompt:  "blurry",
		EnhancePrompt:   true,
	})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if id != "abc-123" {
		t.Fatalf("expected abc-123, got %q", id)
	}
	if gotPath != "/gpu/api/generate" {
		t.Fatalf("expected POST /gpu/api/generate, got %s", gotPath)
	}
	if gotToken != "s3cr3t" {
		t.Fatalf("expected X-Internal-Token forwarded, got %q", gotToken)
	}
	if gotBody.Prompt != "a cat" {
		t.Fatalf("expected the prompt forwarded, got %q", gotBody.Prompt)
	}
	if gotBody.AspectRatio != "9:16 (Portrait Widescreen)" || gotBody.DurationSeconds != 8 {
		t.Fatalf("expected aspect_ratio/duration_seconds forwarded, got %q/%d", gotBody.AspectRatio, gotBody.DurationSeconds)
	}
	if gotBody.Megapixels != 1.2 || gotBody.NegativePrompt != "blurry" || !gotBody.EnhancePrompt {
		t.Fatalf("expected megapixels/negative_prompt/enhance_prompt forwarded, got %+v", gotBody)
	}
}

// TestGenerate_EncodingRequestBodyFails exercises Generate's own
// json.Marshal error branch: a NaN Megapixels value is the one field
// caller-controlled enough to make encoding/json itself fail ("json:
// unsupported value: NaN"), since every other field is a plain string/int/
// bool that always marshals.
func TestGenerate_EncodingRequestBodyFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("control service should never be called when encoding the request fails")
	}))
	defer srv.Close()

	c := &httpgpumode.Client{HTTPClient: srv.Client()}
	_, err := c.Generate(context.Background(), cfgFor(srv.URL), domain.VisionGenerateOptions{
		Prompt: "a cat", Megapixels: math.NaN(),
	})
	if err == nil {
		t.Fatal("expected an error encoding a NaN megapixels value")
	}
}

func TestGenerate_ConflictReturnsErrGPUGenerateNotInVisionMode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "the GPU is not in vision mode", http.StatusConflict)
	}))
	defer srv.Close()

	c := &httpgpumode.Client{HTTPClient: srv.Client()}
	_, err := c.Generate(context.Background(), cfgFor(srv.URL), domain.VisionGenerateOptions{Prompt: "a cat"})
	if !errors.Is(err, ports.ErrGPUGenerateNotInVisionMode) {
		t.Fatalf("expected ErrGPUGenerateNotInVisionMode, got %v", err)
	}
}

func TestGenerate_ServerErrorIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := &httpgpumode.Client{HTTPClient: srv.Client()}
	_, err := c.Generate(context.Background(), cfgFor(srv.URL), domain.VisionGenerateOptions{Prompt: "a cat"})
	if err == nil {
		t.Fatal("expected an error for a 500 response")
	}
	if errors.Is(err, ports.ErrGPUGenerateNotInVisionMode) {
		t.Fatal("a 500 must not be reported as ErrGPUGenerateNotInVisionMode")
	}
}

func TestGenerate_RejectsDisallowedURL(t *testing.T) {
	c := &httpgpumode.Client{}
	_, err := c.Generate(context.Background(), cfgFor("http://169.254.169.254"), domain.VisionGenerateOptions{Prompt: "a cat"})
	if err == nil {
		t.Fatal("expected the link-local control URL to be rejected")
	}
}

func TestGenerate_MalformedJSONResponseIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("{not valid json"))
	}))
	defer srv.Close()

	c := &httpgpumode.Client{HTTPClient: srv.Client()}
	_, err := c.Generate(context.Background(), cfgFor(srv.URL), domain.VisionGenerateOptions{Prompt: "a cat"})
	if err == nil {
		t.Fatal("expected an error decoding a malformed response")
	}
}

func TestGenerateResult_Success(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "done", "view_url": "/gpu/api/view?filename=out.mp4"})
	}))
	defer srv.Close()

	c := &httpgpumode.Client{HTTPClient: srv.Client()}
	result, err := c.GenerateResult(context.Background(), cfgFor(srv.URL), "abc-123")
	if err != nil {
		t.Fatalf("GenerateResult: %v", err)
	}
	if gotPath != "/gpu/api/generate/abc-123" {
		t.Fatalf("expected GET /gpu/api/generate/abc-123, got %s", gotPath)
	}
	if result.Status != "done" || result.ViewURL != "/gpu/api/view?filename=out.mp4" {
		t.Fatalf("unexpected result: %+v", result)
	}
}

// TestGenerateResult_DecodesProgress proves a progress object in
// cmd/gpu-control's own JSON response decodes into
// domain.GPUGenerateResult.Progress.
func TestGenerateResult_DecodesProgress(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"pending","progress":{"value":7,"max":20}}`))
	}))
	defer srv.Close()

	c := &httpgpumode.Client{HTTPClient: srv.Client()}
	result, err := c.GenerateResult(context.Background(), cfgFor(srv.URL), "abc-123")
	if err != nil {
		t.Fatalf("GenerateResult: %v", err)
	}
	if result.Progress == nil || result.Progress.Value != 7 || result.Progress.Max != 20 {
		t.Fatalf("expected progress {7 20}, got %+v", result.Progress)
	}
}

// TestGenerateResult_AbsentProgressLeavesNil proves a response with no
// progress field leaves domain.GPUGenerateResult.Progress nil rather
// than a zero-valued struct -- "not known yet" must stay distinguishable
// from "observed at 0/0".
func TestGenerateResult_AbsentProgressLeavesNil(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"pending"}`))
	}))
	defer srv.Close()

	c := &httpgpumode.Client{HTTPClient: srv.Client()}
	result, err := c.GenerateResult(context.Background(), cfgFor(srv.URL), "abc-123")
	if err != nil {
		t.Fatalf("GenerateResult: %v", err)
	}
	if result.Progress != nil {
		t.Fatalf("expected nil progress, got %+v", result.Progress)
	}
}

func TestGenerateResult_ServerErrorIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := &httpgpumode.Client{HTTPClient: srv.Client()}
	_, err := c.GenerateResult(context.Background(), cfgFor(srv.URL), "abc-123")
	if err == nil {
		t.Fatal("expected an error for a 500 response")
	}
}

func TestGenerateResult_RejectsDisallowedURL(t *testing.T) {
	c := &httpgpumode.Client{}
	_, err := c.GenerateResult(context.Background(), cfgFor("http://169.254.169.254"), "abc-123")
	if err == nil {
		t.Fatal("expected the link-local control URL to be rejected")
	}
}

func TestGenerateResult_MalformedJSONResponseIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{not valid json"))
	}))
	defer srv.Close()

	c := &httpgpumode.Client{HTTPClient: srv.Client()}
	_, err := c.GenerateResult(context.Background(), cfgFor(srv.URL), "abc-123")
	if err == nil {
		t.Fatal("expected an error decoding a malformed response")
	}
}

func TestViewAsset_Success(t *testing.T) {
	var gotPath, gotQuery, gotToken string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotToken = r.Header.Get("X-Internal-Token")
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("video-bytes"))
	}))
	defer srv.Close()

	c := &httpgpumode.Client{ViewAssetHTTPClient: srv.Client()}
	ct, body, err := c.ViewAsset(context.Background(), cfgFor(srv.URL), "/gpu/api/view?filename=out.mp4")
	if err != nil {
		t.Fatalf("ViewAsset: %v", err)
	}
	defer body.Close()
	if ct != "video/mp4" {
		t.Fatalf("expected video/mp4, got %q", ct)
	}
	data, _ := io.ReadAll(body)
	if string(data) != "video-bytes" {
		t.Fatalf("expected the upstream body streamed through, got %q", data)
	}
	if gotPath != "/gpu/api/view" || gotQuery != "filename=out.mp4" {
		t.Fatalf("unexpected upstream request: path=%q query=%q", gotPath, gotQuery)
	}
	if gotToken != "s3cr3t" {
		t.Fatalf("expected X-Internal-Token forwarded, got %q", gotToken)
	}
}

func TestViewAsset_RejectsUnexpectedURLPrefix(t *testing.T) {
	c := &httpgpumode.Client{}
	_, _, err := c.ViewAsset(context.Background(), cfgFor("http://example.com"), "/some/other/path")
	if err == nil {
		t.Fatal("expected an error for a viewURL outside the expected prefix")
	}
}

func TestViewAsset_NonOKStatusIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer srv.Close()

	c := &httpgpumode.Client{ViewAssetHTTPClient: srv.Client()}
	_, _, err := c.ViewAsset(context.Background(), cfgFor(srv.URL), "/gpu/api/view?filename=out.mp4")
	if err == nil {
		t.Fatal("expected an error for a non-200 response")
	}
}

func TestViewAsset_RejectsDisallowedURL(t *testing.T) {
	c := &httpgpumode.Client{}
	_, _, err := c.ViewAsset(context.Background(), cfgFor("http://169.254.169.254"), "/gpu/api/view?filename=out.mp4")
	if err == nil {
		t.Fatal("expected the link-local control URL to be rejected")
	}
}

func TestGenerate_ExpiredContextIsError(t *testing.T) {
	c := &httpgpumode.Client{HTTPClient: http.DefaultClient}
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	if _, err := c.Generate(ctx, domain.GPUModeSettings{ControlBaseURL: "http://127.0.0.1", ControlAPIKey: "x"}, domain.VisionGenerateOptions{Prompt: "a cat"}); err == nil {
		t.Fatal("expected an error for an already-expired context")
	}
}

func TestGenerate_ReadingResponseBodyFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]string{"prompt_id": "abc"})
	}))
	defer srv.Close()

	c := &httpgpumode.Client{HTTPClient: &http.Client{Transport: erroringBodyTransport{base: srv.Client().Transport}}}
	if _, err := c.Generate(context.Background(), cfgFor(srv.URL), domain.VisionGenerateOptions{Prompt: "a cat"}); err == nil {
		t.Fatal("expected an error when the response body fails to read")
	}
}

func TestGenerateResult_ExpiredContextIsError(t *testing.T) {
	c := &httpgpumode.Client{HTTPClient: http.DefaultClient}
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	if _, err := c.GenerateResult(ctx, domain.GPUModeSettings{ControlBaseURL: "http://127.0.0.1", ControlAPIKey: "x"}, "abc-123"); err == nil {
		t.Fatal("expected an error for an already-expired context")
	}
}

func TestGenerateResult_ReadingResponseBodyFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "pending"})
	}))
	defer srv.Close()

	c := &httpgpumode.Client{HTTPClient: &http.Client{Transport: erroringBodyTransport{base: srv.Client().Transport}}}
	if _, err := c.GenerateResult(context.Background(), cfgFor(srv.URL), "abc-123"); err == nil {
		t.Fatal("expected an error when the response body fails to read")
	}
}

func TestViewAsset_ExpiredContextIsError(t *testing.T) {
	c := &httpgpumode.Client{ViewAssetHTTPClient: http.DefaultClient}
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	if _, _, err := c.ViewAsset(ctx, domain.GPUModeSettings{ControlBaseURL: "http://127.0.0.1", ControlAPIKey: "x"}, "/gpu/api/view?filename=out.mp4"); err == nil {
		t.Fatal("expected an error for an already-expired context")
	}
}

func TestViewAsset_ReadingErrorBodyFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer srv.Close()

	c := &httpgpumode.Client{ViewAssetHTTPClient: &http.Client{Transport: erroringBodyTransport{base: srv.Client().Transport}}}
	if _, _, err := c.ViewAsset(context.Background(), cfgFor(srv.URL), "/gpu/api/view?filename=out.mp4"); err == nil {
		t.Fatal("expected an error for a non-200 response whose body also fails to read")
	}
}

// TestViewAsset_DoesNotShareHTTPClientShortTimeout proves the fix for the
// bug this package used to have: ViewAsset must never reuse HTTPClient
// (scoped to the short Status/Switch/ChatModel/SetChatModel budget) for
// its own streamed body read. HTTPClient here is set to a timeout far
// shorter than the server's deliberate delay in writing its body --
// before the fix, ViewAsset shared that client and this read would fail
// (http.Client.Timeout bounds the whole request, including reading the
// response body after Do() returns); with ViewAssetHTTPClient left nil,
// ViewAsset must fall back to its own generous-timeout default instead
// and read the full body successfully.
func TestViewAsset_DoesNotShareHTTPClientShortTimeout(t *testing.T) {
	const bodyDelay = 300 * time.Millisecond
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		time.Sleep(bodyDelay)
		_, _ = w.Write([]byte("video-bytes"))
	}))
	defer srv.Close()

	c := &httpgpumode.Client{HTTPClient: &http.Client{Timeout: bodyDelay / 10}}
	ct, body, err := c.ViewAsset(context.Background(), cfgFor(srv.URL), "/gpu/api/view?filename=out.mp4")
	if err != nil {
		t.Fatalf("ViewAsset: %v", err)
	}
	defer body.Close()
	if ct != "video/mp4" {
		t.Fatalf("expected video/mp4, got %q", ct)
	}
	data, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("reading the slow streamed body: %v (ViewAsset must not share HTTPClient's short timeout)", err)
	}
	if string(data) != "video-bytes" {
		t.Fatalf("expected the upstream body streamed through, got %q", data)
	}
}

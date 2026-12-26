package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"strings"
	"testing"
	"time"
)

// withTemplate temporarily swaps the embedded workflow template for raw,
// so a test can force setNodeInput/json.Unmarshal failures inside
// Generate without a real ComfyUI ever seeing the malformed graph --
// restores the real template via t.Cleanup.
func withTemplate(t *testing.T, raw string) {
	t.Helper()
	original := ltxT2VWorkflowTemplate
	ltxT2VWorkflowTemplate = []byte(raw)
	t.Cleanup(func() { ltxT2VWorkflowTemplate = original })
}

func newTestControllerForGenerate(t *testing.T, comfyURL string) *Controller {
	t.Helper()
	c := newTestController(newFakeUnits(), newFakeReady())
	c.comfyReadyURL = comfyURL + "/system_stats"
	return c
}

func TestGenerate_EmptyPromptRejected(t *testing.T) {
	c := newTestControllerForGenerate(t, "http://comfy")
	c.mode = ModeVision
	if _, err := c.Generate(context.Background(), GenerateParams{Prompt: "   "}); err != errEmptyPrompt {
		t.Fatalf("expected errEmptyPrompt, got %v", err)
	}
}

func TestGenerate_NotInVisionModeRejected(t *testing.T) {
	c := newTestControllerForGenerate(t, "http://comfy")
	c.mode = ModeChat
	if _, err := c.Generate(context.Background(), GenerateParams{Prompt: "a cat"}); err != errNotInVisionMode {
		t.Fatalf("expected errNotInVisionMode, got %v", err)
	}
}

func TestGenerate_SubmitsPromptAndSeedToComfyUI(t *testing.T) {
	var gotBody comfyPromptRequest
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/prompt" {
			t.Errorf("expected POST /prompt, got %s", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Fatalf("decoding request body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(comfyPromptResponse{PromptID: "abc-123"})
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	c.mode = ModeVision

	id, err := c.Generate(context.Background(), GenerateParams{Prompt: "a cat riding a bicycle", AspectRatio: "9:16 (Portrait Widescreen)", DurationSeconds: 8})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if id != "abc-123" {
		t.Fatalf("expected prompt id abc-123, got %q", id)
	}

	node, ok := gotBody.Prompt[positivePromptNodeID].(map[string]any)
	if !ok {
		t.Fatalf("prompt node %q missing or malformed in submitted graph", positivePromptNodeID)
	}
	inputs, ok := node["inputs"].(map[string]any)
	if !ok || inputs[positivePromptInputKey] != "a cat riding a bicycle" {
		t.Fatalf("expected the prompt text to be substituted into node %q, got %+v", positivePromptNodeID, node)
	}

	seedNode, ok := gotBody.Prompt[seedNodeID].(map[string]any)
	if !ok {
		t.Fatalf("seed node %q missing or malformed in submitted graph", seedNodeID)
	}
	seedInputs, ok := seedNode["inputs"].(map[string]any)
	if !ok {
		t.Fatalf("seed node %q inputs malformed", seedNodeID)
	}
	if _, ok := seedInputs[seedInputKey].(float64); !ok {
		t.Fatalf("expected a numeric seed at node %q, got %+v", seedNodeID, seedInputs)
	}

	aspectNode, ok := gotBody.Prompt[aspectRatioNodeID].(map[string]any)
	if !ok {
		t.Fatalf("aspect ratio node %q missing or malformed in submitted graph", aspectRatioNodeID)
	}
	aspectInputs, ok := aspectNode["inputs"].(map[string]any)
	if !ok || aspectInputs[aspectRatioInputKey] != "9:16 (Portrait Widescreen)" {
		t.Fatalf("expected the aspect ratio substituted into node %q, got %+v", aspectRatioNodeID, aspectNode)
	}

	durationNode, ok := gotBody.Prompt[durationNodeID].(map[string]any)
	if !ok {
		t.Fatalf("duration node %q missing or malformed in submitted graph", durationNodeID)
	}
	durationInputs, ok := durationNode["inputs"].(map[string]any)
	if !ok || durationInputs[durationInputKey] != float64(8) {
		t.Fatalf("expected duration_seconds substituted into node %q, got %+v", durationNodeID, durationNode)
	}
}

func TestGenerate_DefaultsUsedWhenAspectRatioAndDurationOmitted(t *testing.T) {
	var gotBody comfyPromptRequest
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(comfyPromptResponse{PromptID: "abc-123"})
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	c.mode = ModeVision
	if _, err := c.Generate(context.Background(), GenerateParams{Prompt: "a cat"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	aspectNode := gotBody.Prompt[aspectRatioNodeID].(map[string]any)
	aspectInputs := aspectNode["inputs"].(map[string]any)
	if aspectInputs[aspectRatioInputKey] != defaultAspectRatio {
		t.Fatalf("expected default aspect ratio %q, got %+v", defaultAspectRatio, aspectInputs)
	}
	durationNode := gotBody.Prompt[durationNodeID].(map[string]any)
	durationInputs := durationNode["inputs"].(map[string]any)
	if durationInputs[durationInputKey] != float64(defaultDurationSeconds) {
		t.Fatalf("expected default duration %d, got %+v", defaultDurationSeconds, durationInputs)
	}
	megapixelsNode := gotBody.Prompt[megapixelsNodeID].(map[string]any)
	megapixelsInputs := megapixelsNode["inputs"].(map[string]any)
	if megapixelsInputs[megapixelsInputKey] != float64(defaultMegapixels) {
		t.Fatalf("expected default megapixels %g, got %+v", defaultMegapixels, megapixelsInputs)
	}
	negNode := gotBody.Prompt[negativePromptNodeID].(map[string]any)
	negInputs := negNode["inputs"].(map[string]any)
	if negInputs[negativePromptInputKey] == "" {
		t.Fatalf("expected the template's own negative prompt text left untouched when omitted, got %+v", negInputs)
	}
	enhanceNode := gotBody.Prompt[enhancePromptNodeID].(map[string]any)
	enhanceInputs := enhanceNode["inputs"].(map[string]any)
	if enhanceInputs[enhancePromptInputKey] != false {
		t.Fatalf("expected enhance_prompt to default to false, got %+v", enhanceInputs)
	}
}

func TestGenerate_NegativePromptAndEnhancePromptSubmittedWhenGiven(t *testing.T) {
	var gotBody comfyPromptRequest
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(comfyPromptResponse{PromptID: "abc-123"})
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	c.mode = ModeVision
	if _, err := c.Generate(context.Background(), GenerateParams{
		Prompt: "a cat", NegativePrompt: "blurry, low quality", EnhancePrompt: true, Megapixels: 1.2,
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	negNode := gotBody.Prompt[negativePromptNodeID].(map[string]any)
	negInputs := negNode["inputs"].(map[string]any)
	if negInputs[negativePromptInputKey] != "blurry, low quality" {
		t.Fatalf("expected the given negative prompt substituted, got %+v", negInputs)
	}
	enhanceNode := gotBody.Prompt[enhancePromptNodeID].(map[string]any)
	enhanceInputs := enhanceNode["inputs"].(map[string]any)
	if enhanceInputs[enhancePromptInputKey] != true {
		t.Fatalf("expected enhance_prompt true substituted, got %+v", enhanceInputs)
	}
	megapixelsNode := gotBody.Prompt[megapixelsNodeID].(map[string]any)
	megapixelsInputs := megapixelsNode["inputs"].(map[string]any)
	if megapixelsInputs[megapixelsInputKey] != 1.2 {
		t.Fatalf("expected the given megapixels substituted, got %+v", megapixelsInputs)
	}
}

func TestGenerate_InvalidAspectRatioRejected(t *testing.T) {
	c := newTestControllerForGenerate(t, "http://comfy")
	c.mode = ModeVision
	if _, err := c.Generate(context.Background(), GenerateParams{Prompt: "a cat", AspectRatio: "not-a-real-ratio"}); err != errInvalidAspectRatio {
		t.Fatalf("expected errInvalidAspectRatio, got %v", err)
	}
}

func TestGenerate_NegativeDurationRejected(t *testing.T) {
	c := newTestControllerForGenerate(t, "http://comfy")
	c.mode = ModeVision
	if _, err := c.Generate(context.Background(), GenerateParams{Prompt: "a cat", DurationSeconds: -1}); err != errInvalidDuration {
		t.Fatalf("expected errInvalidDuration for a negative duration, got %v", err)
	}
}

func TestGenerate_InvalidMegapixelsRejected(t *testing.T) {
	c := newTestControllerForGenerate(t, "http://comfy")
	c.mode = ModeVision
	if _, err := c.Generate(context.Background(), GenerateParams{Prompt: "a cat", Megapixels: minMegapixels - 0.05}); err != errInvalidMegapixels {
		t.Fatalf("expected errInvalidMegapixels for too-small megapixels, got %v", err)
	}
	if _, err := c.Generate(context.Background(), GenerateParams{Prompt: "a cat", Megapixels: maxMegapixels + 0.1}); err != errInvalidMegapixels {
		t.Fatalf("expected errInvalidMegapixels for too-large megapixels, got %v", err)
	}
}

func TestGenerate_ComfyUINodeErrorsRejected(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(comfyPromptResponse{
			PromptID:   "abc-123",
			NodeErrors: map[string]json.RawMessage{"75": json.RawMessage(`{"errors":["bad node"]}`)},
		})
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	c.mode = ModeVision

	if _, err := c.Generate(context.Background(), GenerateParams{Prompt: "a cat"}); err == nil {
		t.Fatal("expected an error when ComfyUI reports node_errors")
	}
}

func TestGenerate_ComfyUINonOKStatusRejected(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	c.mode = ModeVision

	if _, err := c.Generate(context.Background(), GenerateParams{Prompt: "a cat"}); err == nil {
		t.Fatal("expected an error on a non-200 ComfyUI response")
	}
}

func TestGenerateResult_PendingWhenAbsentFromHistoryButKnown(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	c.knownGenerateJobs = map[string]struct{}{"abc-123": {}}
	status, _, _, err := c.GenerateResult(context.Background(), "abc-123")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "pending" {
		t.Fatalf("expected pending, got %q", status)
	}
}

// TestGenerateResult_FailedWhenAbsentFromHistoryAndUnknown proves a job
// id GenerateResult has never heard Generate submit -- either because it
// belongs to a ComfyUI process that has since restarted (losing its own
// history), or was simply never real -- is reported as "failed" rather
// than "pending" forever. See GenerateResult's own doc comment.
func TestGenerateResult_FailedWhenAbsentFromHistoryAndUnknown(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	status, _, _, err := c.GenerateResult(context.Background(), "abc-123")
	if status != "failed" || err == nil {
		t.Fatalf("expected failed status with an error, got status=%q err=%v", status, err)
	}
}

// TestGenerate_RegistersJobAsKnown proves a successful Generate call
// makes GenerateResult treat that job id as known (see the previous two
// tests) -- the actual end-to-end wiring, not just the two halves in
// isolation.
func TestGenerate_RegistersJobAsKnown(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(comfyPromptResponse{PromptID: "abc-123"})
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	c.mode = ModeVision
	if _, err := c.Generate(context.Background(), GenerateParams{Prompt: "a cat"}); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if _, known := c.knownGenerateJobs["abc-123"]; !known {
		t.Fatal("expected Generate to record the returned prompt id as known")
	}
}

// TestRunSwitch_EnteringVisionResetsKnownGenerateJobs proves a fresh
// ComfyUI process (a completed switch into ModeVision) forgets any job
// ids from a previous one -- see knownGenerateJobs' own doc comment.
func TestRunSwitch_EnteringVisionResetsKnownGenerateJobs(t *testing.T) {
	units := newFakeUnits()
	ready := newFakeReady()
	ready.callsUntilReady["http://comfy/ready"] = 0
	c := newTestController(units, ready)
	c.pollInterval = time.Millisecond
	c.knownGenerateJobs = map[string]struct{}{"stale-job": {}}
	c.runSwitch(ModeVision)
	if c.mode != ModeVision {
		t.Fatalf("expected the switch to succeed, got mode=%v detail=%q", c.mode, c.detail)
	}
	if _, known := c.knownGenerateJobs["stale-job"]; known {
		t.Fatal("expected knownGenerateJobs to be reset once a switch into ModeVision completes")
	}
}

func TestGenerateResult_DoneWithFileOnce(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/history/abc-123" {
			t.Errorf("expected GET /history/abc-123, got %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"abc-123":{"outputs":{"75":{"videos":[{"filename":"out.mp4","subfolder":"video","type":"output"}]}},"status":{"completed":true,"status_str":"success"}}}`))
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	status, file, _, err := c.GenerateResult(context.Background(), "abc-123")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "done" {
		t.Fatalf("expected done, got %q", status)
	}
	if file.Filename != "out.mp4" || file.Subfolder != "video" || file.Type != "output" {
		t.Fatalf("unexpected file: %+v", file)
	}
}

// TestGenerateResult_RealSaveVideoOutputShape reproduces the exact
// history shape a real ComfyUI instance returned for SaveVideo (found
// live, against gpu.mo-sys.de): the file list is under "images" (not
// "videos"), with a sibling "animated" key holding a plain bool array,
// not a file list at all -- decoding that key generically must not
// error out or otherwise prevent finding the real file under "images".
func TestGenerateResult_RealSaveVideoOutputShape(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"abc-123":{"outputs":{"405:381":{"text":["a prompt echoed back, not a file"]},"75":{"images":[{"filename":"LTX_2.5_t2v_00004_.mp4","subfolder":"video","type":"output"}],"animated":[true]}},"status":{"completed":true,"status_str":"success"}}}`))
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	status, file, _, err := c.GenerateResult(context.Background(), "abc-123")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "done" {
		t.Fatalf("expected done, got %q", status)
	}
	if file.Filename != "LTX_2.5_t2v_00004_.mp4" || file.Subfolder != "video" || file.Type != "output" {
		t.Fatalf("unexpected file: %+v", file)
	}
}

func TestGenerateResult_FailedWhenCompletedWithNoOutput(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"abc-123":{"outputs":{},"status":{"completed":true,"status_str":"error"}}}`))
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	status, _, _, err := c.GenerateResult(context.Background(), "abc-123")
	if status != "failed" || err == nil {
		t.Fatalf("expected failed status with an error, got status=%q err=%v", status, err)
	}
}

func TestHandleGenerate_HTTPStatusCodes(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(comfyPromptResponse{PromptID: "abc-123"})
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	mux := newMux(c, testToken)

	rec := doRequest(t, mux, http.MethodPost, "/gpu/api/generate", testToken, []byte("{not json"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid JSON, got %d", rec.Code)
	}

	body, _ := json.Marshal(generateRequest{Prompt: ""})
	rec = doRequest(t, mux, http.MethodPost, "/gpu/api/generate", testToken, body)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty prompt, got %d: %s", rec.Code, rec.Body.String())
	}

	c.mode = ModeChat
	body, _ = json.Marshal(generateRequest{Prompt: "a cat"})
	rec = doRequest(t, mux, http.MethodPost, "/gpu/api/generate", testToken, body)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when not in vision mode, got %d: %s", rec.Code, rec.Body.String())
	}

	c.mode = ModeVision
	rec = doRequest(t, mux, http.MethodPost, "/gpu/api/generate", testToken, body)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp generateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if resp.PromptID != "abc-123" {
		t.Fatalf("expected prompt id abc-123, got %q", resp.PromptID)
	}
}

func TestHandleGenerate_InvalidAspectRatioReturnsBadRequest(t *testing.T) {
	c := newTestControllerForGenerate(t, "http://comfy")
	c.mode = ModeVision
	mux := newMux(c, testToken)

	body, _ := json.Marshal(generateRequest{Prompt: "a cat", AspectRatio: "not-a-real-ratio"})
	rec := doRequest(t, mux, http.MethodPost, "/gpu/api/generate", testToken, body)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid aspect_ratio, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleGenerate_InvalidDurationReturnsBadRequest(t *testing.T) {
	c := newTestControllerForGenerate(t, "http://comfy")
	c.mode = ModeVision
	mux := newMux(c, testToken)

	body, _ := json.Marshal(generateRequest{Prompt: "a cat", DurationSeconds: -1})
	rec := doRequest(t, mux, http.MethodPost, "/gpu/api/generate", testToken, body)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for a negative duration_seconds, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleGenerate_InvalidMegapixelsReturnsBadRequest(t *testing.T) {
	c := newTestControllerForGenerate(t, "http://comfy")
	c.mode = ModeVision
	mux := newMux(c, testToken)

	body, _ := json.Marshal(generateRequest{Prompt: "a cat", Megapixels: maxMegapixels + 1})
	rec := doRequest(t, mux, http.MethodPost, "/gpu/api/generate", testToken, body)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for out-of-bounds megapixels, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleGenerate_UpstreamFailureReturnsBadGateway(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	c.mode = ModeVision
	mux := newMux(c, testToken)

	body, _ := json.Marshal(generateRequest{Prompt: "a cat"})
	rec := doRequest(t, mux, http.MethodPost, "/gpu/api/generate", testToken, body)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleGenerateResult_MissingIDReturnsBadRequest(t *testing.T) {
	c := newTestControllerForGenerate(t, "http://comfy")
	mux := newMux(c, testToken)

	rec := doRequest(t, mux, http.MethodGet, "/gpu/api/generate/", testToken, nil)
	if rec.Code != http.StatusBadRequest && rec.Code != http.StatusNotFound {
		t.Fatalf("expected 400 or 404 for a missing id, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleGenerateResult_DoneIncludesViewURL(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"abc-123":{"outputs":{"75":{"videos":[{"filename":"out.mp4","subfolder":"video","type":"output"}]}},"status":{"completed":true}}}`))
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	mux := newMux(c, testToken)

	rec := doRequest(t, mux, http.MethodGet, "/gpu/api/generate/abc-123", testToken, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp generateResultResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if resp.Status != "done" || resp.ViewURL == "" {
		t.Fatalf("expected done with a view_url, got %+v", resp)
	}
}

func TestHandleGenerateResult_UpstreamFailureReturnsBadGateway(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	mux := newMux(c, testToken)

	rec := doRequest(t, mux, http.MethodGet, "/gpu/api/generate/abc-123", testToken, nil)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestComfyViewProxy_ForwardsWhitelistedParamsOnly(t *testing.T) {
	var gotQuery string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/view" {
			t.Errorf("expected GET /view, got %s", r.URL.Path)
		}
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("video-bytes"))
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	mux := newMux(c, testToken)

	rec := doRequest(t, mux, http.MethodGet, "/gpu/api/view?filename=out.mp4&subfolder=video&type=output&evil=drop-me", testToken, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "video-bytes" {
		t.Fatalf("expected the upstream body proxied through, got %q", rec.Body.String())
	}
	if rec.Header().Get("Content-Type") != "video/mp4" {
		t.Fatalf("expected the upstream Content-Type forwarded, got %q", rec.Header().Get("Content-Type"))
	}
	if strings.Contains(gotQuery, "evil") {
		t.Fatalf("expected non-whitelisted query params to be dropped, got %q", gotQuery)
	}
}

func TestGenerate_UsesInjectedHTTPClient(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(comfyPromptResponse{PromptID: "abc-123"})
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	c.mode = ModeVision
	c.genHTTP = upstream.Client()

	if _, err := c.Generate(context.Background(), GenerateParams{Prompt: "a cat"}); err != nil {
		t.Fatalf("unexpected error using the injected client: %v", err)
	}
}

func TestGenerate_MisconfiguredComfyReadyURLRejected(t *testing.T) {
	c := newTestControllerForGenerate(t, "http://comfy")
	c.comfyReadyURL = "://not-a-url"
	c.mode = ModeVision

	if _, err := c.Generate(context.Background(), GenerateParams{Prompt: "a cat"}); err == nil {
		t.Fatal("expected an error for a malformed comfyReadyURL")
	}
}

func TestGenerate_UnreachableComfyUIRejected(t *testing.T) {
	c := newTestControllerForGenerate(t, "http://127.0.0.1:1/nothing-listens-here")
	c.mode = ModeVision

	if _, err := c.Generate(context.Background(), GenerateParams{Prompt: "a cat"}); err == nil {
		t.Fatal("expected an error when ComfyUI is unreachable")
	}
}

func TestGenerate_MalformedTemplateJSONRejected(t *testing.T) {
	withTemplate(t, "{not valid json")
	c := newTestControllerForGenerate(t, "http://comfy")
	c.mode = ModeVision

	if _, err := c.Generate(context.Background(), GenerateParams{Prompt: "a cat"}); err == nil {
		t.Fatal("expected an error decoding a malformed workflow template")
	}
}

func TestGenerate_TemplateMissingPromptNodeRejected(t *testing.T) {
	withTemplate(t, `{"`+seedNodeID+`":{"inputs":{"`+seedInputKey+`":1}}}`)
	c := newTestControllerForGenerate(t, "http://comfy")
	c.mode = ModeVision

	if _, err := c.Generate(context.Background(), GenerateParams{Prompt: "a cat"}); err == nil {
		t.Fatal("expected an error when the template is missing the prompt node")
	}
}

func TestGenerate_TemplateMissingSeedNodeRejected(t *testing.T) {
	withTemplate(t, `{"`+positivePromptNodeID+`":{"inputs":{"`+positivePromptInputKey+`":""}}}`)
	c := newTestControllerForGenerate(t, "http://comfy")
	c.mode = ModeVision

	if _, err := c.Generate(context.Background(), GenerateParams{Prompt: "a cat"}); err == nil {
		t.Fatal("expected an error when the template is missing the seed node")
	}
}

func TestGenerate_TemplateMissingAspectRatioNodeRejected(t *testing.T) {
	withTemplate(t, `{"`+positivePromptNodeID+`":{"inputs":{"`+positivePromptInputKey+`":""}},`+
		`"`+seedNodeID+`":{"inputs":{"`+seedInputKey+`":1}}}`)
	c := newTestControllerForGenerate(t, "http://comfy")
	c.mode = ModeVision

	if _, err := c.Generate(context.Background(), GenerateParams{Prompt: "a cat"}); err == nil {
		t.Fatal("expected an error when the template is missing the aspect-ratio/megapixels node")
	}
}

func TestSetNodeInput_NodeHasUnexpectedShape(t *testing.T) {
	graph := map[string]any{"n1": "not-an-object"}
	if err := setNodeInput(graph, "n1", "value", "x"); err == nil {
		t.Fatal("expected an error for a non-object node")
	}
}

func TestSetNodeInput_NodeHasNoInputsKey(t *testing.T) {
	graph := map[string]any{"n1": map[string]any{"class_type": "Foo"}}
	if err := setNodeInput(graph, "n1", "value", "x"); err == nil {
		t.Fatal("expected an error for a node with no inputs key")
	}
}

func TestSetNodeInput_InputsHaveUnexpectedShape(t *testing.T) {
	graph := map[string]any{"n1": map[string]any{"inputs": "not-an-object"}}
	if err := setNodeInput(graph, "n1", "value", "x"); err == nil {
		t.Fatal("expected an error for non-object inputs")
	}
}

func TestGenerate_MalformedComfyUIResponseRejected(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{not valid json"))
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	c.mode = ModeVision

	if _, err := c.Generate(context.Background(), GenerateParams{Prompt: "a cat"}); err == nil {
		t.Fatal("expected an error decoding a malformed ComfyUI response")
	}
}

func TestGenerate_EmptyPromptIDFromComfyUIRejected(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(comfyPromptResponse{PromptID: ""})
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	c.mode = ModeVision

	if _, err := c.Generate(context.Background(), GenerateParams{Prompt: "a cat"}); err == nil {
		t.Fatal("expected an error when ComfyUI returns no prompt id")
	}
}

func TestMustMarshal_FallsBackOnMarshalError(t *testing.T) {
	got := mustMarshal(map[string]json.RawMessage{"x": json.RawMessage("not valid json")})
	if got == "" {
		t.Fatal("expected a non-empty fallback string")
	}
}

func TestGenerateResult_MisconfiguredComfyReadyURLRejected(t *testing.T) {
	c := newTestControllerForGenerate(t, "http://comfy")
	c.comfyReadyURL = "://not-a-url"

	if _, _, _, err := c.GenerateResult(context.Background(), "abc-123"); err == nil {
		t.Fatal("expected an error for a malformed comfyReadyURL")
	}
}

func TestGenerateResult_UnreachableComfyUIRejected(t *testing.T) {
	c := newTestControllerForGenerate(t, "http://127.0.0.1:1/nothing-listens-here")

	if _, _, _, err := c.GenerateResult(context.Background(), "abc-123"); err == nil {
		t.Fatal("expected an error when ComfyUI is unreachable")
	}
}

func TestGenerateResult_MalformedHistoryResponseRejected(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{not valid json"))
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)

	if _, _, _, err := c.GenerateResult(context.Background(), "abc-123"); err == nil {
		t.Fatal("expected an error decoding a malformed history response")
	}
}

func TestGenerateResult_StillPendingWhenPresentButNotCompleted(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"abc-123":{"outputs":{},"status":{"completed":false}}}`))
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	status, _, _, err := c.GenerateResult(context.Background(), "abc-123")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "pending" {
		t.Fatalf("expected pending, got %q", status)
	}
}

func TestComfyProxy_ExactPrefixPathDirectorForwardsAsSlash(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	proxy, ok := newComfyProxy(upstream.URL + "/system_stats").(*httputil.ReverseProxy)
	if !ok {
		t.Fatal("expected a *httputil.ReverseProxy")
	}
	req := httptest.NewRequest(http.MethodGet, "http://example/gpu/comfy", nil)
	proxy.Director(req)
	if req.URL.Path != "/" {
		t.Fatalf("expected the bare prefix to forward as /, got %q", req.URL.Path)
	}
}

func TestComfyViewProxy_MisconfiguredReadyURLReturnsBadGateway(t *testing.T) {
	c := newTestControllerForGenerate(t, "http://comfy")
	c.comfyReadyURL = "://not-a-url"
	mux := newMux(c, testToken)

	rec := doRequest(t, mux, http.MethodGet, "/gpu/api/view?filename=out.mp4", testToken, nil)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestComfyViewProxy_UnreachableComfyUIReturnsBadGateway(t *testing.T) {
	c := newTestControllerForGenerate(t, "http://127.0.0.1:1/nothing-listens-here")
	mux := newMux(c, testToken)

	rec := doRequest(t, mux, http.MethodGet, "/gpu/api/view?filename=out.mp4", testToken, nil)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleGenerateResult_EmptyPathValueReturnsBadRequest(t *testing.T) {
	c := newTestControllerForGenerate(t, "http://comfy")
	req := httptest.NewRequest(http.MethodGet, "/gpu/api/generate/x", nil)
	req.SetPathValue("id", "")
	rec := httptest.NewRecorder()
	c.handleGenerateResult(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleGenerateResult_FailedStatusIncludesError(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"abc-123":{"outputs":{},"status":{"completed":true,"status_str":"error"}}}`))
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	mux := newMux(c, testToken)

	rec := doRequest(t, mux, http.MethodGet, "/gpu/api/generate/abc-123", testToken, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp generateResultResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if resp.Status != "failed" || resp.Error == "" {
		t.Fatalf("expected a failed status with an error message, got %+v", resp)
	}
}

// TestGenerate_SendsClientIDToComfyUI proves every /prompt submission
// carries this process's own fixed comfyClientID -- the only thing that
// makes ComfyUI route a job's own "progress" websocket messages to this
// process's single persistent /ws connection rather than nowhere (see
// comfy_progress.go).
func TestGenerate_SendsClientIDToComfyUI(t *testing.T) {
	var gotClientID string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req comfyPromptRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		gotClientID = req.ClientID
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(comfyPromptResponse{PromptID: "abc-123"})
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	c.mode = ModeVision
	c.comfyClientID = "fixed-test-client-id"
	if _, err := c.Generate(context.Background(), GenerateParams{Prompt: "a cat"}); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if gotClientID != "fixed-test-client-id" {
		t.Fatalf("expected client_id %q, got %q", "fixed-test-client-id", gotClientID)
	}
}

// TestGenerateResult_ProgressReturnedWhilePending proves a job whose
// progress has already been observed by runComfyProgressWatcher (here,
// injected directly into generateProgressByJob rather than via a real
// websocket -- that wiring has its own dedicated test in
// comfy_progress_test.go) is surfaced on a "pending" poll.
func TestGenerateResult_ProgressReturnedWhilePending(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	c.knownGenerateJobs = map[string]struct{}{"abc-123": {}}
	c.generateProgressByJob = map[string]generateProgress{"abc-123": {Value: 3, Max: 20}}
	status, _, progress, err := c.GenerateResult(context.Background(), "abc-123")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != "pending" {
		t.Fatalf("expected pending, got %q", status)
	}
	if progress == nil || progress.Value != 3 || progress.Max != 20 {
		t.Fatalf("expected progress {3 20}, got %+v", progress)
	}
}

// TestGenerateResult_ProgressNilWhenNeverObserved proves a pending job
// GenerateResult knows about, but that the progress watcher has never
// reported anything for, comes back with a nil Progress rather than a
// zero-valued one -- "not known yet" must stay distinguishable from
// "observed at 0/0".
func TestGenerateResult_ProgressNilWhenNeverObserved(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	c.knownGenerateJobs = map[string]struct{}{"abc-123": {}}
	_, _, progress, err := c.GenerateResult(context.Background(), "abc-123")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if progress != nil {
		t.Fatalf("expected nil progress, got %+v", progress)
	}
}

// TestGenerateResult_ProgressClearedOnDone proves a job's cached
// progress is deleted from generateProgressByJob the moment
// GenerateResult reports it "done" -- see clearProgressForJob's own doc
// comment on why this matters for bounding the map's growth.
func TestGenerateResult_ProgressClearedOnDone(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"abc-123":{"outputs":{"75":{"videos":[{"filename":"out.mp4","subfolder":"video","type":"output"}]}},"status":{"completed":true}}}`))
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	c.generateProgressByJob = map[string]generateProgress{"abc-123": {Value: 20, Max: 20}}
	status, _, progress, err := c.GenerateResult(context.Background(), "abc-123")
	if err != nil || status != "done" {
		t.Fatalf("expected done with no error, got status=%q err=%v", status, err)
	}
	if progress != nil {
		t.Fatalf("expected nil progress on a done result, got %+v", progress)
	}
	if _, stillThere := c.generateProgressByJob["abc-123"]; stillThere {
		t.Fatal("expected generateProgressByJob entry to be cleared once the job is done")
	}
}

// TestGenerateResult_ProgressClearedOnFailed proves the same cleanup
// happens for the "job completed with no output" failed path.
func TestGenerateResult_ProgressClearedOnFailed(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"abc-123":{"outputs":{},"status":{"completed":true,"status_str":"error"}}}`))
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	c.generateProgressByJob = map[string]generateProgress{"abc-123": {Value: 5, Max: 20}}
	status, _, progress, err := c.GenerateResult(context.Background(), "abc-123")
	if status != "failed" || err == nil {
		t.Fatalf("expected failed with an error, got status=%q err=%v", status, err)
	}
	if progress != nil {
		t.Fatalf("expected nil progress on a failed result, got %+v", progress)
	}
	if _, stillThere := c.generateProgressByJob["abc-123"]; stillThere {
		t.Fatal("expected generateProgressByJob entry to be cleared once the job is failed")
	}
}

// TestHandleGenerateResult_IncludesProgressWhenPending proves
// handleGenerateResult plumbs GenerateResult's 4th return value through
// into the JSON response's progress field.
func TestHandleGenerateResult_IncludesProgressWhenPending(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	c.knownGenerateJobs = map[string]struct{}{"abc-123": {}}
	c.generateProgressByJob = map[string]generateProgress{"abc-123": {Value: 7, Max: 20}}
	mux := newMux(c, testToken)

	rec := doRequest(t, mux, http.MethodGet, "/gpu/api/generate/abc-123", testToken, nil)
	var resp generateResultResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if resp.Progress == nil || resp.Progress.Value != 7 || resp.Progress.Max != 20 {
		t.Fatalf("expected progress {7 20} in response, got %+v", resp.Progress)
	}
}

// TestHandleGenerateResult_OmitsProgressWhenNil proves the progress
// field is entirely absent from the JSON (not a null/zero-valued
// object) when GenerateResult returns no progress -- matters to the
// frontend, which treats its presence/absence, not a null check, as the
// "do we have anything to show" signal.
func TestHandleGenerateResult_OmitsProgressWhenNil(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer upstream.Close()

	c := newTestControllerForGenerate(t, upstream.URL)
	c.knownGenerateJobs = map[string]struct{}{"abc-123": {}}
	mux := newMux(c, testToken)

	rec := doRequest(t, mux, http.MethodGet, "/gpu/api/generate/abc-123", testToken, nil)
	if strings.Contains(rec.Body.String(), "progress") {
		t.Fatalf("expected no progress key in response, got %s", rec.Body.String())
	}
}

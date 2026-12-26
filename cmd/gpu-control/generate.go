package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ltxT2VWorkflowTemplate is ComfyUI's own "Text to Video (LTX-2.5)"
// workflow template, already flattened into ComfyUI's executable API
// prompt format (node id -> {class_type, inputs}) -- extracted from a
// running ComfyUI instance's own frontend (which alone knows how to
// expand the template's subgraph and resolve every widget/link into that
// shape) via a headless-browser session calling its exposed
// `app.graphToPrompt()`, not hand-converted. Matches the exact models
// installed on gpu.mo-sys.de's ComfyUI (see packaging/gpu-control/README.md
// for the model list and how to re-extract this file if the template or
// installed models ever change).
//
//go:embed ltx_t2v_workflow.json
var ltxT2VWorkflowTemplate []byte

// positivePromptNodeID/positivePromptInputKey, seedNodeID/seedInputKey,
// aspectRatioNodeID/aspectRatioInputKey, durationNodeID/durationInputKey,
// megapixelsNodeID/megapixelsInputKey, negativePromptNodeID/
// negativePromptInputKey, and enhancePromptNodeID/enhancePromptInputKey
// name exactly which node+input this file overrides per request -- every
// other parameter (model, sampler, sigmas schedule) comes from the
// template's own fixed defaults. aspectRatioNodeID/megapixelsNodeID are
// the same ResolutionSelector node ("Resolution Selector" in the ComfyUI
// UI) -- aspect_ratio picks the shape, megapixels the actual output size.
// durationNodeID is the PrimitiveInt node titled "Duration" feeding the
// frame-count math node (frames = duration_seconds * frame_rate + 1,
// frame_rate itself fixed at the template's own 24fps). negativePromptNodeID
// is the CLIPTextEncode node holding the "what to avoid" text.
// enhancePromptNodeID is a PrimitiveBoolean gating a real switch node in
// the graph between the raw prompt and an LLM-rewritten version of it
// (TextGenerateLTX2Prompt) -- a genuine template feature, not something
// this file implements itself. saveVideoNodeID is the template's
// terminal SaveVideo node, whose entry in ComfyUI's own /history response
// names the resulting file.
const (
	positivePromptNodeID   = "405:376"
	positivePromptInputKey = "value"
	seedNodeID             = "405:339"
	seedInputKey           = "noise_seed"
	aspectRatioNodeID      = "409"
	aspectRatioInputKey    = "aspect_ratio"
	megapixelsNodeID       = "409"
	megapixelsInputKey     = "megapixels"
	durationNodeID         = "405:362"
	durationInputKey       = "value"
	negativePromptNodeID   = "405:373"
	negativePromptInputKey = "text"
	enhancePromptNodeID    = "405:383"
	enhancePromptInputKey  = "value"
	saveVideoNodeID        = "75"
)

// defaultAspectRatio/defaultDurationSeconds/defaultMegapixels match the
// template's own original baked-in values -- used whenever a caller
// leaves the corresponding field unset, so an old/minimal request body
// keeps behaving exactly as before this file gained per-request
// overrides. minMegapixels/maxMegapixels are ComfyUI's own
// ResolutionSelector range, confirmed live via
// GET /object_info/ResolutionSelector -- not this file's own guess (an
// earlier, narrower range here was invented without ever testing where
// video generation actually degrades, and got called out as such).
// duration_seconds has no upper bound for the same reason: only a lower
// bound of 1 (a request must ask for a positive amount of video),
// nothing above it -- a longer clip just costs more time/VRAM, which is
// the caller's tradeoff to make, not a limit for this file to guess at.
const (
	defaultAspectRatio     = "16:9 (Widescreen)"
	defaultDurationSeconds = 5
	minDurationSeconds     = 1
	defaultMegapixels      = 0.9
	minMegapixels          = 0.1
	maxMegapixels          = 16.0
)

// visionAspectRatios lists exactly the enum values ComfyUI's own
// ResolutionSelector node accepts for its aspect_ratio widget --
// confirmed live against gpu.mo-sys.de's ComfyUI via
// GET /object_info/ResolutionSelector. Anything else is rejected here
// rather than forwarded, since ComfyUI's own error for an invalid combo
// value is far less clear than this package's own.
var visionAspectRatios = map[string]bool{
	"1:1 (Square)":               true,
	"2:3 (Portrait Photo)":       true,
	"3:2 (Photo)":                true,
	"3:4 (Portrait Standard)":    true,
	"4:3 (Standard)":             true,
	"9:16 (Portrait Widescreen)": true,
	"16:9 (Widescreen)":          true,
	"21:9 (Ultrawide)":           true,
}

var (
	errEmptyPrompt        = errors.New("prompt must not be empty")
	errNotInVisionMode    = errors.New("the GPU is not in vision mode -- switch to vision first")
	errInvalidAspectRatio = errors.New("aspect_ratio must be one of the supported values")
	errInvalidDuration    = fmt.Errorf("duration_seconds must be at least %d", minDurationSeconds)
	errInvalidMegapixels  = fmt.Errorf("megapixels must be between %g and %g", minMegapixels, maxMegapixels)
)

// generateHTTPTimeout bounds the two short calls Generate/GenerateResult
// make to ComfyUI's own API (submitting a job, polling its history) --
// neither waits on the generation itself finishing, only on ComfyUI
// accepting the request or answering a status poll.
const generateHTTPTimeout = 15 * time.Second

func (c *Controller) generateHTTPClient() *http.Client {
	if c.genHTTP != nil {
		return c.genHTTP
	}
	return &http.Client{Timeout: generateHTTPTimeout}
}

type comfyPromptRequest struct {
	Prompt map[string]any `json:"prompt"`
	// ClientID is Controller.comfyClientID, the fixed id this process
	// uses for every job it ever submits -- it's what makes ComfyUI
	// route every one of this job's "progress" websocket messages to
	// this process's own single persistent /ws connection (see
	// comfy_progress.go), rather than to a random server-minted id
	// nothing is listening on.
	ClientID string `json:"client_id"`
}

type comfyPromptResponse struct {
	PromptID   string                     `json:"prompt_id"`
	NodeErrors map[string]json.RawMessage `json:"node_errors"`
}

// GenerateParams is Controller.Generate's own request shape -- a local
// mirror of domain.VisionGenerateOptions' fields (this binary never
// imports internal/domain -- see requireToken's own doc comment on why),
// kept in sync by convention the same way generateRequest/generateResponse
// already are between this package and internal/adapters/httpgpumode.
type GenerateParams struct {
	Prompt          string
	AspectRatio     string
	DurationSeconds int
	Megapixels      float64
	NegativePrompt  string
	EnhancePrompt   bool
}

// Generate submits a new text-to-video generation job to ComfyUI, using
// ltxT2VWorkflowTemplate with params' fields (plus a fresh random seed)
// substituted in. Every zero-valued field falls back to this file's own
// default* constant (the template's own original fixed values), so an
// older caller that only ever sent Prompt keeps getting identical
// behavior. Only valid while the controller's own mode is already
// ModeVision -- ComfyUI isn't even running otherwise.
func (c *Controller) Generate(ctx context.Context, params GenerateParams) (string, error) {
	if strings.TrimSpace(params.Prompt) == "" {
		return "", errEmptyPrompt
	}
	aspectRatio := params.AspectRatio
	if aspectRatio == "" {
		aspectRatio = defaultAspectRatio
	}
	if !visionAspectRatios[aspectRatio] {
		return "", errInvalidAspectRatio
	}
	durationSeconds := params.DurationSeconds
	if durationSeconds == 0 {
		durationSeconds = defaultDurationSeconds
	}
	if durationSeconds < minDurationSeconds {
		return "", errInvalidDuration
	}
	megapixels := params.Megapixels
	if megapixels == 0 {
		megapixels = defaultMegapixels
	}
	if megapixels < minMegapixels || megapixels > maxMegapixels {
		return "", errInvalidMegapixels
	}
	c.mu.Lock()
	mode := c.mode
	c.mu.Unlock()
	if mode != ModeVision {
		return "", errNotInVisionMode
	}

	var graph map[string]any
	if err := json.Unmarshal(ltxT2VWorkflowTemplate, &graph); err != nil {
		return "", fmt.Errorf("decoding workflow template: %w", err)
	}
	if err := setNodeInput(graph, positivePromptNodeID, positivePromptInputKey, params.Prompt); err != nil {
		return "", err
	}
	if err := setNodeInput(graph, seedNodeID, seedInputKey, rand.Int64N(1<<62)); err != nil {
		return "", err
	}
	if err := setNodeInputs(graph, aspectRatioNodeID, map[string]any{
		aspectRatioInputKey: aspectRatio,
		megapixelsInputKey:  megapixels,
	}); err != nil {
		return "", err
	}
	if err := setNodeInput(graph, durationNodeID, durationInputKey, durationSeconds); err != nil {
		return "", err
	}
	if params.NegativePrompt != "" {
		if err := setNodeInput(graph, negativePromptNodeID, negativePromptInputKey, params.NegativePrompt); err != nil {
			return "", err
		}
	}
	if err := setNodeInput(graph, enhancePromptNodeID, enhancePromptInputKey, params.EnhancePrompt); err != nil {
		return "", err
	}

	origin, err := comfyOrigin(c.comfyReadyURL)
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(comfyPromptRequest{Prompt: graph, ClientID: c.comfyClientID})
	if err != nil {
		return "", fmt.Errorf("encoding prompt request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin.String()+"/prompt", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("building request: %w", err)
	}
	req.Header.Set(headerContentType, "application/json")
	resp, err := c.generateHTTPClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("calling ComfyUI: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("reading response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ComfyUI returned %d: %s", resp.StatusCode, respBody)
	}
	var parsed comfyPromptResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return "", fmt.Errorf("decoding ComfyUI response: %w", err)
	}
	if len(parsed.NodeErrors) > 0 {
		return "", fmt.Errorf("ComfyUI rejected the workflow: %s", mustMarshal(parsed.NodeErrors))
	}
	if parsed.PromptID == "" {
		return "", fmt.Errorf("ComfyUI did not return a prompt id")
	}
	c.mu.Lock()
	if c.knownGenerateJobs == nil {
		c.knownGenerateJobs = make(map[string]struct{})
	}
	c.knownGenerateJobs[parsed.PromptID] = struct{}{}
	c.mu.Unlock()
	return parsed.PromptID, nil
}

// setNodeInput overwrites graph[nodeID].inputs[inputKey] = value,
// erroring out rather than panicking if ltxT2VWorkflowTemplate's own
// shape ever doesn't match what this file expects (e.g. after
// re-extracting it from a changed ComfyUI template).
func setNodeInput(graph map[string]any, nodeID, inputKey string, value any) error {
	nodeRaw, ok := graph[nodeID]
	if !ok {
		return fmt.Errorf("workflow template missing node %q", nodeID)
	}
	node, ok := nodeRaw.(map[string]any)
	if !ok {
		return fmt.Errorf("workflow template node %q has an unexpected shape", nodeID)
	}
	inputsRaw, ok := node["inputs"]
	if !ok {
		return fmt.Errorf("workflow template node %q has no inputs", nodeID)
	}
	inputs, ok := inputsRaw.(map[string]any)
	if !ok {
		return fmt.Errorf("workflow template node %q inputs have an unexpected shape", nodeID)
	}
	inputs[inputKey] = value
	return nil
}

// setNodeInputs is setNodeInput's own multi-key sibling -- used for
// aspectRatioNodeID/megapixelsNodeID, which name the exact same
// underlying ResolutionSelector node ("409") under two different widget
// keys. Delegates to setNodeInput per key rather than duplicating its
// node/inputs-shape validation -- two separate setNodeInput calls would
// give the second one an error branch that can never actually differ
// from the first (both fail or succeed together, since the failure
// conditions only depend on graph[nodeID]'s own shape, never the key
// being set), so this at least shares one already-tested implementation
// instead of two copies of the same untestable-in-isolation branch.
func setNodeInputs(graph map[string]any, nodeID string, values map[string]any) error {
	for k, v := range values {
		if err := setNodeInput(graph, nodeID, k, v); err != nil {
			return err
		}
	}
	return nil
}

func mustMarshal(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(b)
}

// generateProgress mirrors ComfyUI's own "progress" websocket message's
// data payload 1:1 (see comfy_progress.go) -- Value/Max are whatever
// numeric type ComfyUI sent (usually a step count, but its own
// NodeProgressState types them float, so this decodes either safely).
// This is GenerateResult's own 3rd return value's element type, and
// handler.go's generateResultResponse.Progress's element type (reused
// directly there rather than a separate wire struct, since this package
// already IS the wire boundary for this field).
type generateProgress struct {
	Value float64 `json:"value"`
	Max   float64 `json:"max"`
}

// comfyOutputFile is one entry of ComfyUI's own /history response --
// whatever list key it appears under (images/gifs/videos/... varies by
// node type), the item shape is always this.
type comfyOutputFile struct {
	Filename  string `json:"filename"`
	Subfolder string `json:"subfolder"`
	Type      string `json:"type"`
}

// comfyNodeOutput is one node's entry in /history's own "outputs" map --
// keyed by output-list name (varies by node type: SaveVideo's own real
// shape, confirmed live, is "images" holding the actual file plus a
// sibling "animated" key holding a plain bool array, not a file list at
// all) -- so every value is decoded generically here and only
// individually re-decoded into comfyOutputFile where that succeeds (see
// GenerateResult below), rather than assuming every key under a node
// holds a uniform file-list shape.
type comfyNodeOutput map[string][]json.RawMessage

type comfyHistoryEntry struct {
	Outputs map[string]comfyNodeOutput `json:"outputs"`
	Status  struct {
		Completed bool   `json:"completed"`
		StatusStr string `json:"status_str"`
	} `json:"status"`
}

// GenerateResult polls ComfyUI's own GET /history/{promptID}. Returns
// "done" with file set once saveVideoNodeID's output names a real file,
// or "failed" (with a non-nil error) if ComfyUI reports the job
// completed without ever producing one. Otherwise (absent from
// history): "pending" if promptID is one Generate submitted to the
// CURRENT ComfyUI process (see knownGenerateJobs), meaning it's
// genuinely still queued and just hasn't appeared in /history yet; or
// "failed" if it isn't, since ComfyUI's own history for a job vanishes
// once its process restarts (which happens on every chat<->vision mode
// switch), so an absent, not-currently-known job can never resolve on
// its own no matter how long something kept polling it. This doesn't
// cover cmd/gpu-control's own process restarting independently of
// ComfyUI (e.g. mid-deploy) -- a genuinely in-flight job submitted just
// before that would be misreported as failed, since knownGenerateJobs is
// in-memory only; accepted as a rare, self-limited tradeoff against the
// alternative of guessing an arbitrary staleness cutoff.
func (c *Controller) GenerateResult(ctx context.Context, promptID string) (status string, file comfyOutputFile, progress *generateProgress, err error) {
	origin, err := comfyOrigin(c.comfyReadyURL)
	if err != nil {
		return "", comfyOutputFile{}, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin.String()+"/history/"+url.PathEscape(promptID), nil)
	if err != nil {
		return "", comfyOutputFile{}, nil, fmt.Errorf("building request: %w", err)
	}
	resp, err := c.generateHTTPClient().Do(req)
	if err != nil {
		return "", comfyOutputFile{}, nil, fmt.Errorf("calling ComfyUI: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", comfyOutputFile{}, nil, fmt.Errorf("reading response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", comfyOutputFile{}, nil, fmt.Errorf("ComfyUI returned %d: %s", resp.StatusCode, body)
	}
	var history map[string]comfyHistoryEntry
	if err := json.Unmarshal(body, &history); err != nil {
		return "", comfyOutputFile{}, nil, fmt.Errorf("decoding history response: %w", err)
	}
	entry, ok := history[promptID]
	if !ok {
		c.mu.Lock()
		_, known := c.knownGenerateJobs[promptID]
		c.mu.Unlock()
		if known {
			return "pending", comfyOutputFile{}, c.progressForJob(promptID), nil
		}
		return "failed", comfyOutputFile{}, nil, c.clearAndReturn(promptID, fmt.Errorf("job not found -- ComfyUI may have restarted since it was submitted"))
	}
	for _, items := range entry.Outputs[saveVideoNodeID] {
		for _, item := range items {
			var f comfyOutputFile
			if err := json.Unmarshal(item, &f); err == nil && f.Filename != "" {
				c.clearProgressForJob(promptID)
				return "done", f, nil, nil
			}
		}
	}
	if entry.Status.Completed {
		return "failed", comfyOutputFile{}, nil, c.clearAndReturn(promptID, fmt.Errorf("generation finished without producing a video (status: %s)", entry.Status.StatusStr))
	}
	return "pending", comfyOutputFile{}, c.progressForJob(promptID), nil
}

// progressForJob copies out promptID's cached progress under c.mu,
// returning a pointer to that copy rather than one into the map itself
// -- the map can be rewritten by runComfyProgressWatcher or cleared by
// clearProgressForJob at any time from another goroutine, so a caller
// holding a pointer into the map's own storage would be a data race.
// Returns nil when nothing has been observed for promptID yet (job
// still queued, or the websocket link has never delivered anything for
// it) -- a nil Progress is this feature's normal "not known yet" state,
// never an error.
func (c *Controller) progressForJob(promptID string) *generateProgress {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.generateProgressByJob[promptID]
	if !ok {
		return nil
	}
	return &p
}

// clearProgressForJob deletes promptID's cached progress under c.mu --
// called once GenerateResult determines a job has reached a terminal
// status (done/failed), so a finished job's entry doesn't linger in
// generateProgressByJob until the next ModeVision-switch reset (see
// that map's own doc comment on controller.go for the overall bounding
// argument this is one part of).
func (c *Controller) clearProgressForJob(promptID string) {
	c.mu.Lock()
	delete(c.generateProgressByJob, promptID)
	c.mu.Unlock()
}

// clearAndReturn is clearProgressForJob plus "return err unchanged" --
// a small helper so GenerateResult's two "failed" return sites (job
// vanished from history entirely, and job completed with no output) can
// each stay one line instead of a clearProgressForJob call followed by
// a return, which was pushing this function's own cognitive complexity
// (go:S3776) higher than necessary for what's a purely mechanical
// cleanup step.
func (c *Controller) clearAndReturn(promptID string, err error) error {
	c.clearProgressForJob(promptID)
	return err
}

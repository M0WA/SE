// Package httpgpumode implements ports.GPUModeController by calling
// cmd/gpu-control's own small HTTP API (GET/POST /gpu/api/mode) over the
// private LAN, mirroring httpchat's own house style for calling an
// admin-configured HTTP endpoint.
package httpgpumode

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"searchengine/internal/adapters/netguard"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// headerInternalToken carries cmd/gpu-control's shared secret on every request to it.
const headerInternalToken = "X-Internal-Token"

// requestTimeout bounds a plain status call -- short, since it never
// waits on the switch itself (POST /gpu/api/mode returns as soon as
// cmd/gpu-control accepts the request, not once the switch finishes --
// see that package's own Controller.Switch doc comment). This is the
// *http.Client HTTPClient defaults to, and it must never be reused for
// ViewAsset (see viewAssetTimeout below) -- http.Client.Timeout bounds
// the whole request including reading the response body, and ViewAsset
// streams a generated video/image's full body well after Do() returns
// (internal/adapters/restapi/vision_mode.go's handleVisionGenerateView
// does io.Copy(w, body) there), so a client built for this short budget
// would silently truncate any transfer slower than it. Mirrors
// httpchat's own requestTimeout/maxHTTPClientTimeout split, which fixed
// the identical class of bug there.
const requestTimeout = 10 * time.Second

// viewAssetTimeout bounds ViewAsset's own request-scoped client --
// generous (minutes, not seconds), since it streams a real generated
// video/image body through rather than a quick bounded JSON round trip.
const viewAssetTimeout = 10 * time.Minute

// maxResponseBytes caps how much of the HTTP response body is ever read
// -- a safety bound against a misbehaving endpoint, not a real limit in
// practice for these small JSON responses.
const maxResponseBytes = 1 << 16

// Client calls cmd/gpu-control's HTTP API. Implements ports.GPUModeController.
type Client struct {
	HTTPClient *http.Client
	// ViewAssetHTTPClient, when set, is used by ViewAsset instead of its
	// own generous-timeout default -- lets a test exercise ViewAsset's
	// own request (e.g. injecting a failing transport) without picking
	// up HTTPClient's short Status/Switch timeout. Left nil in normal use;
	// HTTPClient is never used as its fallback -- see requestTimeout's doc
	// comment for why that reuse is exactly the bug this field avoids.
	ViewAssetHTTPClient *http.Client
}

// New returns a Client with a sane default timeout/transport when
// HTTPClient is left nil by the caller.
func New() *Client {
	return &Client{HTTPClient: defaultHTTPClient()}
}

func defaultHTTPClient() *http.Client {
	return &http.Client{Timeout: requestTimeout, Transport: netguard.ConfiguredEndpointTransport()}
}

func (c *Client) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return defaultHTTPClient()
}

// viewAssetHTTPClient returns ViewAssetHTTPClient when set, else a fresh
// client of its own with viewAssetTimeout -- deliberately never falling
// back to HTTPClient/defaultHTTPClient, which are scoped to the short
// Status/Switch/ChatModel/SetChatModel budget.
func (c *Client) viewAssetHTTPClient() *http.Client {
	if c.ViewAssetHTTPClient != nil {
		return c.ViewAssetHTTPClient
	}
	return &http.Client{Timeout: viewAssetTimeout, Transport: netguard.ConfiguredEndpointTransport()}
}

// checkEndpointURL rejects a ControlBaseURL-derived URL that
// netguard.ConfiguredEndpointURLAllowed blocks (link-local, multicast, or
// unspecified) -- ControlBaseURL is admin-trusted, but this still guards
// against it ever pointing somewhere it shouldn't, by mistake or a
// compromised admin session.
func checkEndpointURL(rawURL string) error {
	if !netguard.ConfiguredEndpointURLAllowed(rawURL) {
		return fmt.Errorf("httpgpumode: endpoint URL is not allowed: %s", rawURL)
	}
	return nil
}

// wireStatus is cmd/gpu-control's own Status wire shape.
type wireStatus struct {
	Mode       domain.GPUMode `json:"mode"`
	Target     domain.GPUMode `json:"target,omitempty"`
	InProgress bool           `json:"in_progress"`
	Since      time.Time      `json:"since,omitempty"`
	ExpiresAt  time.Time      `json:"expires_at,omitempty"`
	Detail     string         `json:"detail,omitempty"`
	ChatModel  string         `json:"chat_model,omitempty"`
	// Code is cmd/gpu-control's machine-readable error code on a 400.
	Code string `json:"code,omitempty"`
}

// codeUnknownChatModel is cmd/gpu-control's error code for a chat model
// id outside its registry.
const codeUnknownChatModel = "unknown_chat_model"

func (w wireStatus) toDomain() domain.GPUModeStatus {
	return domain.GPUModeStatus{
		Mode: w.Mode, Target: w.Target, InProgress: w.InProgress,
		Since: w.Since, ExpiresAt: w.ExpiresAt, Detail: w.Detail, ChatModel: w.ChatModel,
	}
}

// do sends method/path against cfg.ControlBaseURL with the shared
// X-Internal-Token header and, for a non-nil body, a JSON payload --
// shared by every call below. acceptedCodes lists every status this
// particular call treats as success (POST /gpu/api/mode legitimately
// returns 200/202/409, each meaningful, not just 2xx) -- every caller
// passes at least one.
func (c *Client) do(ctx context.Context, cfg domain.GPUModeSettings, method, path string, body any, acceptedCodes ...int) (wireStatus, int, error) {
	url := strings.TrimRight(cfg.ControlBaseURL, "/") + path
	if err := checkEndpointURL(url); err != nil {
		return wireStatus{}, 0, err
	}

	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return wireStatus{}, 0, fmt.Errorf("httpgpumode: encoding request: %w", err)
		}
		reader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return wireStatus{}, 0, fmt.Errorf("httpgpumode: building request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(headerInternalToken, cfg.ControlAPIKey)

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return wireStatus{}, 0, fmt.Errorf("httpgpumode: calling control service: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return wireStatus{}, resp.StatusCode, fmt.Errorf("httpgpumode: reading response body: %w", err)
	}

	accepted := false
	for _, code := range acceptedCodes {
		if resp.StatusCode == code {
			accepted = true
			break
		}
	}
	if !accepted {
		return wireStatus{}, resp.StatusCode, fmt.Errorf("httpgpumode: control service returned status %d: %s",
			resp.StatusCode, domain.TruncateWithEllipsis(domain.RedactSecret(string(respBody), cfg.ControlAPIKey), 500))
	}
	if len(respBody) == 0 {
		return wireStatus{}, resp.StatusCode, nil
	}
	var parsed wireStatus
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return wireStatus{}, resp.StatusCode, fmt.Errorf("httpgpumode: decoding response: %w", err)
	}
	return parsed, resp.StatusCode, nil
}

// Status GETs /gpu/api/mode.
func (c *Client) Status(ctx context.Context, cfg domain.GPUModeSettings) (domain.GPUModeStatus, error) {
	st, _, err := c.do(ctx, cfg, http.MethodGet, "/gpu/api/mode", nil, http.StatusOK)
	if err != nil {
		return domain.GPUModeStatus{}, err
	}
	return st.toDomain(), nil
}

type modeRequest struct {
	Mode domain.GPUMode `json:"mode"`
}

// Switch POSTs /gpu/api/mode -- 200 (already there) and 202 (accepted,
// possibly already in flight toward the same target) both return the
// status with no error; 409 (busy with a different target) returns
// ports.ErrGPUModeSwitchConflict (wrapped) alongside the status
// describing what it's busy with.
func (c *Client) Switch(ctx context.Context, cfg domain.GPUModeSettings, target domain.GPUMode) (domain.GPUModeStatus, error) {
	st, code, err := c.do(ctx, cfg, http.MethodPost, "/gpu/api/mode", modeRequest{Mode: target},
		http.StatusOK, http.StatusAccepted, http.StatusConflict)
	if err != nil {
		return domain.GPUModeStatus{}, err
	}
	if code == http.StatusConflict {
		return st.toDomain(), fmt.Errorf("httpgpumode: a switch to %s is already in progress: %w", st.Target, ports.ErrGPUModeSwitchConflict)
	}
	return st.toDomain(), nil
}

// ChatModel GETs /gpu/api/chat-model (the server's extra models[] list is
// ignored). A 404 -- no chat-model registry configured, or an older
// gpu-control without the route -- is not an error: it returns a zero
// status whose empty ChatModel means "switching unsupported".
func (c *Client) ChatModel(ctx context.Context, cfg domain.GPUModeSettings) (domain.GPUModeStatus, error) {
	st, code, err := c.do(ctx, cfg, http.MethodGet, "/gpu/api/chat-model", nil, http.StatusOK, http.StatusNotFound)
	if err != nil {
		return domain.GPUModeStatus{}, err
	}
	if code == http.StatusNotFound {
		return domain.GPUModeStatus{}, nil
	}
	return st.toDomain(), nil
}

type chatModelRequest struct {
	Model string `json:"model"`
}

// SetChatModel POSTs /gpu/api/chat-model -- 200 (nothing to do/recorded) and
// 202 (reload started) return the status; 409 (busy) returns
// ports.ErrGPUModeSwitchConflict (wrapped); a 400 carrying code
// "unknown_chat_model" returns ports.ErrUnknownChatModel (wrapped); any
// other 400/404 is a plain error.
func (c *Client) SetChatModel(ctx context.Context, cfg domain.GPUModeSettings, id string) (domain.GPUModeStatus, error) {
	st, code, err := c.do(ctx, cfg, http.MethodPost, "/gpu/api/chat-model", chatModelRequest{Model: id},
		http.StatusOK, http.StatusAccepted, http.StatusConflict, http.StatusBadRequest)
	if err != nil {
		return domain.GPUModeStatus{}, err
	}
	if code == http.StatusBadRequest {
		if st.Code == codeUnknownChatModel {
			return st.toDomain(), fmt.Errorf("httpgpumode: %q: %w", id, ports.ErrUnknownChatModel)
		}
		return st.toDomain(), fmt.Errorf("httpgpumode: gpu-control rejected the request (status %d)", code)
	}
	if code == http.StatusConflict {
		return st.toDomain(), fmt.Errorf("httpgpumode: gpu-control is busy with another switch: %w", ports.ErrGPUModeSwitchConflict)
	}
	return st.toDomain(), nil
}

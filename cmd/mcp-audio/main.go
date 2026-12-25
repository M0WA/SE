// Command mcp-audio is a first-party MCP server exposing "transcribe",
// letting the chat model turn an attached audio file into text through a
// configured OpenAI-compatible transcription endpoint (for example IONOS AI
// Model Hub's openai/whisper-large-v3). It is configured entirely through
// domain.ChatAudioSettings, independent of the chat endpoint and of
// search's own embedding endpoints. Spawned as a stdio subprocess by
// internal/adapters/mcpclient, same model as cmd/mcp-vision and
// cmd/mcp-files -- not a systemd service.
//
// Like mcp-vision, this server holds no database connection or admin-level
// credential: the attached audio is read back over plain HTTP from
// search-server's /account/api/files, authenticated with the short-lived
// per-turn bearer token mcp-files uses (SE_FILES_API_TOKEN). The
// transcription endpoint is called directly, the same way mcp-vision calls
// its captioning endpoint.
//
// The transcription model is a hosted service, so the tool needs network
// access. The chat page's Tools panel has a per-tool Network access
// checkbox for transcribe, sent as this tool's own entry in
// SE_CHAT_TOOL_SETTINGS_JSON (same mechanism cmd/mcp-sandbox already uses
// for its own per-tool network gating); with it off, the tool refuses.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"searchengine/internal/bootstrap"
)

// callTimeout bounds a single HTTP round-trip back to search-server's own
// /account/api/files, a loopback call, so it stays well under mcpclient's
// own call timeout.
const callTimeout = 20 * time.Second

// transcribeCallTimeout bounds a call to the (remote, hosted) transcription
// endpoint. Transcribing a long recording takes real time, so the budget is
// generous.
const transcribeCallTimeout = 180 * time.Second

// maxAudioBytes caps how large an attached audio file this server will
// fetch and forward. 25 MiB is the upload limit of the OpenAI-compatible
// transcription API; a longer recording must be split or compressed first.
const maxAudioBytes = 25 << 20

// headerContentType names the header read (the attached file's own MIME
// type) and set (the multipart request) more than once in this file.
const headerContentType = "Content-Type"

type transcribeArgs struct {
	FileID   string `json:"file_id" jsonschema:"the id of an attached audio file to transcribe, from list_files"`
	Language string `json:"language,omitempty" jsonschema:"optional ISO-639-1 language code of the speech, e.g. de or en -- a hint that improves accuracy; omit to auto-detect"`
}

func main() {
	baseURL := flag.String("base-url", "http://127.0.0.1:8080", "search-server's own base URL, for reading attached files")
	flag.Parse()

	// SE_FILES_API_TOKEN is set by mcpclient.Provider on every spawned
	// stdio server for a signed-in role=user turn -- same as mcp-files.
	files := &filesClient{
		baseURL: strings.TrimRight(*baseURL, "/"),
		token:   bootstrap.GetEnv("SE_FILES_API_TOKEN", ""),
		http:    &http.Client{Timeout: callTimeout},
	}

	// The AUDIO_TRANSCRIBE_* env vars below are set by application.ChatService's
	// addAudioEnv, sourced from domain.ChatAudioSettings. A tool that is not
	// enabled reports itself unconfigured rather than failing the process.
	//
	// SE_CHAT_TOOL_SETTINGS_JSON is set per turn by the chat service (addChatToolSettingsEnv in
	// internal/application/chat_service.go), keyed by this server's own bare tool name
	// ("transcribe") -- same mechanism cmd/mcp-sandbox already uses for its own per-tool network
	// gating. Missing/empty/unparseable means no override at all: the tool behaves as fully
	// network-enabled.
	toolSettings := parseChatToolSettingsEnv(bootstrap.GetEnv("SE_CHAT_TOOL_SETTINGS_JSON", ""))
	transcribe := &transcribeTool{
		networkOff: networkOff("transcribe", toolSettings),
		files:      files,
		enabled:    bootstrap.GetEnv("AUDIO_TRANSCRIBE_ENABLED", "") == "true",
		baseURL:    strings.TrimRight(bootstrap.GetEnv("AUDIO_TRANSCRIBE_BASE_URL", ""), "/"),
		apiKey:     bootstrap.GetEnv("AUDIO_TRANSCRIBE_API_KEY", ""),
		model:      bootstrap.GetEnv("AUDIO_TRANSCRIBE_MODEL", ""),
		http:       &http.Client{Timeout: transcribeCallTimeout},
	}

	server := newServer(transcribe)
	if err := server.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		log.Fatal(err)
	}
}

// chatToolSetting is one tool's entry in SE_CHAT_TOOL_SETTINGS_JSON -- mirrors
// chatToolSettingEnvValue in internal/application/chat_service.go field for field (this package
// can't import that one: a separate binary with no domain/sqlrepo dependency of its own), keyed
// by bare tool name ("transcribe") since this process only ever sees its own tool, not the
// "<serverID>/<toolName>" composite key chat_service.go itself uses.
type chatToolSetting struct {
	Enabled        bool `json:"enabled"`
	NetworkEnabled bool `json:"network_enabled"`
}

// parseChatToolSettingsEnv parses SE_CHAT_TOOL_SETTINGS_JSON. A missing, empty, or unparseable
// value means "no override at all" -- nil map, so every caller falls back to fully network-enabled
// (same forgiving contract as cmd/mcp-sandbox's own parseChatToolSettingsEnv: a malformed env var
// is a safe fallback, never a crash, and a caller that doesn't know about this feature at all --
// e.g. cmd/e2e-check's own direct invocation -- is completely unaffected).
func parseChatToolSettingsEnv(raw string) map[string]chatToolSetting {
	if raw == "" {
		return nil
	}
	var m map[string]chatToolSetting
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil
	}
	return m
}

// networkOff reports whether toolName has an explicit network_enabled=false entry in
// toolSettings -- mirrors cmd/mcp-sandbox's own effectiveInstallOnly "ok && !NetworkEnabled"
// convention: a missing entry defaults to network enabled, matching domain.ChatToolSetting's own
// default-on contract.
func networkOff(toolName string, toolSettings map[string]chatToolSetting) bool {
	setting, ok := toolSettings[toolName]
	return ok && !setting.NetworkEnabled
}

const networkOffMessage = "transcribe needs network access (the transcription model is a hosted service), and network access is off for this tool -- tell the user to turn on transcribe's own Network access checkbox in the chat page's Tools panel to get audio transcribed"

// newServer builds the mcp.Server exposing "transcribe", factored out of
// main so a test can connect via an in-memory transport instead of a real
// stdio subprocess.
func newServer(transcribe *transcribeTool) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "mcp-audio", Version: "1"}, nil)

	mcp.AddTool(server, &mcp.Tool{
		Name: "transcribe",
		Description: "Turn an attached audio file (a voice memo, a recording, a meeting, a podcast excerpt) into " +
			"text with a speech-to-text model. Use this when the user attaches an audio file (pass its file_id " +
			"from list_files) and asks what is said in it, or wants it transcribed or summarized -- you cannot " +
			"hear the audio yourself, so this is the only way to know what it contains. Optionally pass " +
			"language (an ISO-639-1 code such as de or en) to improve accuracy. Returns the transcript text. " +
			"Needs this tool's own Network access switched on, because the transcription model is a hosted " +
			"service. Reports itself unavailable if the admin hasn't configured a transcription endpoint on " +
			"the Chat settings page.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, args transcribeArgs) (*mcp.CallToolResult, any, error) {
		return toolResult(transcribe.run(ctx, args))
	})

	return server
}

func toolResult(text string, err error) (*mcp.CallToolResult, any, error) {
	if err != nil {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil, nil
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
}

// errNoToken mirrors cmd/mcp-files' identical message.
var errNoToken = errors.New("no signed-in user for this chat turn -- audio tools are only available when a regular user account is signed in")

// filesClient reads an attached audio file's bytes back from
// search-server's /account/api/files/{id} -- the same call mcp-files'
// read_file makes, duplicated here rather than shared across binaries (each
// first-party MCP server is a fully independent, separately-built command,
// per this codebase's convention).
type filesClient struct {
	baseURL string
	token   string
	http    *http.Client
}

type fetchedAudio struct {
	data        []byte
	contentType string
	filename    string
}

func (c *filesClient) fetch(ctx context.Context, fileID string) (fetchedAudio, error) {
	if c.token == "" {
		return fetchedAudio{}, errNoToken
	}
	if fileID == "" {
		return fetchedAudio{}, errors.New("file_id must not be empty")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/account/api/files/"+fileID, nil)
	if err != nil {
		return fetchedAudio{}, fmt.Errorf("building request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return fetchedAudio{}, fmt.Errorf("calling search-server: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAudioBytes+1))
	if err != nil {
		return fetchedAudio{}, fmt.Errorf("reading response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fetchedAudio{}, fmt.Errorf("reading file: server returned %d: %s", resp.StatusCode, body)
	}
	if len(body) > maxAudioBytes {
		return fetchedAudio{}, fmt.Errorf("audio file is larger than %d bytes -- split or compress it first", maxAudioBytes)
	}
	filename := fileID
	if _, params, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition")); err == nil {
		if fn, ok := params["filename"]; ok {
			filename = fn
		}
	}
	return fetchedAudio{data: body, contentType: resp.Header.Get(headerContentType), filename: filename}, nil
}

// transcribeTool implements transcribe: fetch the attached audio, then post
// it as multipart/form-data to the configured endpoint's
// /audio/transcriptions, the OpenAI-compatible transcription API.
type transcribeTool struct {
	networkOff bool
	files      *filesClient
	enabled    bool
	baseURL    string
	apiKey     string
	model      string
	http       *http.Client
}

type transcribeResponse struct {
	Text string `json:"text"`
}

func (t *transcribeTool) run(ctx context.Context, args transcribeArgs) (string, error) {
	if !t.enabled {
		return "", errors.New("audio transcription is not configured -- an admin needs to set up a transcription endpoint on the Chat settings page")
	}
	if t.networkOff {
		return "", errors.New(networkOffMessage)
	}
	audio, err := t.files.fetch(ctx, args.FileID)
	if err != nil {
		return "", err
	}
	payload, contentType := buildTranscriptionForm(t.model, args.Language, audio)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.baseURL+"/audio/transcriptions", payload)
	if err != nil {
		return "", fmt.Errorf("building request: %w", err)
	}
	req.Header.Set(headerContentType, contentType)
	if t.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+t.apiKey)
	}
	resp, err := t.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("calling transcription endpoint: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", fmt.Errorf("reading response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("transcription endpoint returned status %d: %s", resp.StatusCode, body)
	}
	var parsed transcribeResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("decoding response: %w", err)
	}
	return parsed.Text, nil
}

// buildTranscriptionForm assembles the multipart body of a transcription
// request: model, response_format=json, an optional language hint, and the
// audio itself as the "file" part carrying the attached file's own filename
// and content type. It returns the body and the Content-Type header value
// (which carries the multipart boundary). Every write goes to an in-memory
// bytes.Buffer, which never returns an error, so none is checked.
func buildTranscriptionForm(model, language string, audio fetchedAudio) (*bytes.Buffer, string) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	_ = w.WriteField("model", model)
	_ = w.WriteField("response_format", "json")
	if language != "" {
		_ = w.WriteField("language", language)
	}
	partType := audio.contentType
	if partType == "" {
		partType = "application/octet-stream"
	}
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": "file", "filename": audio.filename}))
	header.Set(headerContentType, partType)
	part, _ := w.CreatePart(header)
	_, _ = part.Write(audio.data)
	_ = w.Close()
	return &buf, w.FormDataContentType()
}

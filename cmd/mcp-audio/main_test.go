package main

import (
	"context"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"searchengine/internal/adapters/mcptoolsettings"
)

// connectedTestServer wires newServer's mcp.Server to a real mcp.Client over
// an in-memory transport, mirroring cmd/mcp-vision's own test helper.
func connectedTestServer(t *testing.T, transcribe *transcribeTool) *mcp.ClientSession {
	t.Helper()
	server := newServer(transcribe)
	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1"}, nil)
	serverTransport, clientTransport := mcp.NewInMemoryTransports()

	ctx := context.Background()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("connecting server: %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })

	clientSession, err := mcpClient.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("connecting client: %v", err)
	}
	t.Cleanup(func() { _ = clientSession.Close() })
	return clientSession
}

func textContent(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	if len(result.Content) != 1 {
		t.Fatalf("expected 1 content block, got %d: %+v", len(result.Content), result.Content)
	}
	tc, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected text content, got %T", result.Content[0])
	}
	return tc.Text
}

func testFilesClient(baseURL, token string) *filesClient {
	return &filesClient{baseURL: baseURL, token: token, http: http.DefaultClient}
}

// callTranscribe calls the tool through the real MCP session and returns
// the result.
func callTranscribe(t *testing.T, tool *transcribeTool, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	cs := connectedTestServer(t, tool)
	result, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "transcribe", Arguments: args})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	return result
}

// audioFilesServer serves one audio file the way /account/api/files/{id} does.
func audioFilesServer(t *testing.T, contentType, disposition string, data []byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		if disposition != "" {
			w.Header().Set("Content-Disposition", disposition)
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestTranscribe_NotConfiguredIsToolError(t *testing.T) {
	tool := &transcribeTool{files: testFilesClient("http://unused.invalid", "tok-123"), enabled: false, http: http.DefaultClient}
	result := callTranscribe(t, tool, map[string]any{"file_id": "f1"})
	if !result.IsError || !strings.Contains(textContent(t, result), "not configured") {
		t.Fatalf("expected a not-configured tool error, got IsError=%v %q", result.IsError, textContent(t, result))
	}
}

func TestTranscribe_NoTokenIsToolError(t *testing.T) {
	tool := &transcribeTool{files: testFilesClient("http://unused.invalid", ""), enabled: true, http: http.DefaultClient}
	result := callTranscribe(t, tool, map[string]any{"file_id": "f1"})
	if !result.IsError || !strings.Contains(textContent(t, result), "no signed-in user") {
		t.Fatalf("expected the no-token tool error, got IsError=%v %q", result.IsError, textContent(t, result))
	}
}

func TestTranscribe_FileFetchErrorIsToolError(t *testing.T) {
	filesSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "file not found", http.StatusNotFound)
	}))
	defer filesSrv.Close()
	tool := &transcribeTool{files: testFilesClient(filesSrv.URL, "tok-123"), enabled: true, http: http.DefaultClient}
	result := callTranscribe(t, tool, map[string]any{"file_id": "f1"})
	if !result.IsError || !strings.Contains(textContent(t, result), "404") {
		t.Fatalf("expected a file-fetch tool error, got IsError=%v %q", result.IsError, textContent(t, result))
	}
}

// transcribeCapture holds what recordingTranscribeServer observed about one
// request, so the test can assert on it after the handler runs.
type transcribeCapture struct {
	path, auth, filename, fileType string
	file                           []byte
	fields                         map[string]string
}

// recordingTranscribeServer serves a fake /audio/transcriptions endpoint that
// parses the multipart upload into capture and replies with a fixed
// transcript, mirroring the real audio API's response shape. Extracted out of
// TestTranscribe_Success to keep that test's own cognitive complexity down.
func recordingTranscribeServer(t *testing.T, capture *transcribeCapture) *httptest.Server {
	t.Helper()
	capture.fields = map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capture.path = r.URL.Path
		capture.auth = r.Header.Get("Authorization")
		mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "multipart/form-data" {
			t.Errorf("expected a multipart/form-data request, got %q (%v)", r.Header.Get("Content-Type"), err)
			http.Error(w, "bad content type", http.StatusBadRequest)
			return
		}
		mr := multipart.NewReader(r.Body, params["boundary"])
		for {
			part, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Errorf("reading multipart: %v", err)
				break
			}
			data, _ := io.ReadAll(part)
			if part.FormName() == "file" {
				capture.filename = part.FileName()
				capture.fileType = part.Header.Get("Content-Type")
				capture.file = data
			} else {
				capture.fields[part.FormName()] = string(data)
			}
		}
		_, _ = w.Write([]byte(`{"text":"Hallo Welt.","usage":{"type":"duration","seconds":1}}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestTranscribe_Success(t *testing.T) {
	audio := []byte("RIFF....WAVEfmt fake audio bytes")
	filesSrv := audioFilesServer(t, "audio/wav", `attachment; filename="memo.wav"`, audio)

	var capture transcribeCapture
	trSrv := recordingTranscribeServer(t, &capture)

	tool := &transcribeTool{
		files: testFilesClient(filesSrv.URL, "tok-123"), enabled: true,
		baseURL: trSrv.URL, apiKey: "sk-audio", model: "openai/whisper-large-v3", http: http.DefaultClient,
	}
	result := callTranscribe(t, tool, map[string]any{"file_id": "f1", "language": "de"})
	if result.IsError {
		t.Fatalf("expected success, got error: %s", textContent(t, result))
	}
	if textContent(t, result) != "Hallo Welt." {
		t.Errorf("expected the transcript text returned verbatim, got %q", textContent(t, result))
	}
	if capture.path != "/audio/transcriptions" {
		t.Errorf("expected the transcriptions path, got %q", capture.path)
	}
	if capture.auth != "Bearer sk-audio" {
		t.Errorf("expected the configured API key sent, got %q", capture.auth)
	}
	if capture.fields["model"] != "openai/whisper-large-v3" || capture.fields["response_format"] != "json" || capture.fields["language"] != "de" {
		t.Errorf("unexpected form fields: %+v", capture.fields)
	}
	if capture.filename != "memo.wav" || capture.fileType != "audio/wav" {
		t.Errorf("expected the attached file's name and type on the file part, got %q %q", capture.filename, capture.fileType)
	}
	if string(capture.file) != string(audio) {
		t.Errorf("expected the audio bytes forwarded unchanged, got %d bytes", len(capture.file))
	}
}

func TestTranscribe_OmitsLanguageAndAuthorizationWhenNotGiven(t *testing.T) {
	filesSrv := audioFilesServer(t, "", "", []byte{1, 2, 3})
	var gotAuth, gotFileType string
	gotFields := map[string]string{}
	trSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		mr := multipart.NewReader(r.Body, params["boundary"])
		for {
			part, err := mr.NextPart()
			if err != nil {
				break
			}
			data, _ := io.ReadAll(part)
			if part.FormName() == "file" {
				gotFileType = part.Header.Get("Content-Type")
			} else {
				gotFields[part.FormName()] = string(data)
			}
		}
		_, _ = w.Write([]byte(`{"text":""}`))
	}))
	defer trSrv.Close()

	tool := &transcribeTool{files: testFilesClient(filesSrv.URL, "tok-123"), enabled: true, baseURL: trSrv.URL, model: "m", http: http.DefaultClient}
	result := callTranscribe(t, tool, map[string]any{"file_id": "f1"})
	if result.IsError {
		t.Fatalf("expected success (an empty transcript is fine), got error: %s", textContent(t, result))
	}
	if gotAuth != "" {
		t.Errorf("expected no Authorization header without a key, got %q", gotAuth)
	}
	if _, ok := gotFields["language"]; ok {
		t.Errorf("expected no language field when none was given, got %+v", gotFields)
	}
	if gotFileType == "" {
		t.Error("expected a content type on the file part")
	}
}

func TestTranscribe_NonOKStatusIsToolError(t *testing.T) {
	filesSrv := audioFilesServer(t, "audio/wav", "", []byte{1})
	trSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "model overloaded", http.StatusServiceUnavailable)
	}))
	defer trSrv.Close()
	tool := &transcribeTool{files: testFilesClient(filesSrv.URL, "tok-123"), enabled: true, baseURL: trSrv.URL, http: http.DefaultClient}
	result := callTranscribe(t, tool, map[string]any{"file_id": "f1"})
	if !result.IsError || !strings.Contains(textContent(t, result), "503") {
		t.Fatalf("expected a status tool error, got IsError=%v %q", result.IsError, textContent(t, result))
	}
}

func TestTranscribe_MalformedJSONIsToolError(t *testing.T) {
	filesSrv := audioFilesServer(t, "audio/wav", "", []byte{1})
	trSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not json"))
	}))
	defer trSrv.Close()
	tool := &transcribeTool{files: testFilesClient(filesSrv.URL, "tok-123"), enabled: true, baseURL: trSrv.URL, http: http.DefaultClient}
	result := callTranscribe(t, tool, map[string]any{"file_id": "f1"})
	if !result.IsError || !strings.Contains(textContent(t, result), "decoding response") {
		t.Fatalf("expected a decode tool error, got IsError=%v %q", result.IsError, textContent(t, result))
	}
}

func TestTranscribe_InvalidBaseURLIsToolError(t *testing.T) {
	filesSrv := audioFilesServer(t, "audio/wav", "", []byte{1})
	tool := &transcribeTool{files: testFilesClient(filesSrv.URL, "tok-123"), enabled: true, baseURL: "://bad-url", http: http.DefaultClient}
	result := callTranscribe(t, tool, map[string]any{"file_id": "f1"})
	if !result.IsError || !strings.Contains(textContent(t, result), "building request") {
		t.Fatalf("expected a request-building tool error, got IsError=%v %q", result.IsError, textContent(t, result))
	}
}

func TestTranscribe_NetworkErrorIsToolError(t *testing.T) {
	filesSrv := audioFilesServer(t, "audio/wav", "", []byte{1})
	tool := &transcribeTool{files: testFilesClient(filesSrv.URL, "tok-123"), enabled: true, baseURL: "http://127.0.0.1:1", http: http.DefaultClient}
	result := callTranscribe(t, tool, map[string]any{"file_id": "f1"})
	if !result.IsError || !strings.Contains(textContent(t, result), "calling transcription endpoint") {
		t.Fatalf("expected a network tool error, got IsError=%v %q", result.IsError, textContent(t, result))
	}
}

// hijackShortBody answers with a Content-Length larger than the body it sends,
// so reading the body fails.
func hijackShortBody(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("expected a hijackable response writer")
			return
		}
		conn, buf, err := hj.Hijack()
		if err != nil {
			t.Errorf("failed to hijack connection: %v", err)
			return
		}
		defer conn.Close()
		_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\nshort")
		_ = buf.Flush()
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestTranscribe_BodyReadErrorIsToolError(t *testing.T) {
	filesSrv := audioFilesServer(t, "audio/wav", "", []byte{1})
	trSrv := hijackShortBody(t)
	tool := &transcribeTool{files: testFilesClient(filesSrv.URL, "tok-123"), enabled: true, baseURL: trSrv.URL, http: http.DefaultClient}
	result := callTranscribe(t, tool, map[string]any{"file_id": "f1"})
	if !result.IsError || !strings.Contains(textContent(t, result), "reading response") {
		t.Fatalf("expected a body-read tool error, got IsError=%v %q", result.IsError, textContent(t, result))
	}
}

func TestTranscribe_EmptyFileIDIsToolError(t *testing.T) {
	tool := &transcribeTool{files: testFilesClient("http://unused.invalid", "tok-123"), enabled: true, http: http.DefaultClient}
	result := callTranscribe(t, tool, map[string]any{"file_id": ""})
	if !result.IsError || !strings.Contains(textContent(t, result), "file_id must not be empty") {
		t.Fatalf("expected an empty-file_id tool error, got IsError=%v %q", result.IsError, textContent(t, result))
	}
}

// With this tool's own Network access off, transcribe must not call the hosted model, nor even
// fetch the file.
func TestTranscribe_NetworkOffRefusesWithoutCallingTheModel(t *testing.T) {
	var calls int
	trSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = w.Write([]byte(`{"text":"x"}`))
	}))
	defer trSrv.Close()
	tool := &transcribeTool{
		networkOff: true, files: testFilesClient("http://unused.invalid", "tok-123"), enabled: true,
		baseURL: trSrv.URL, http: http.DefaultClient,
	}
	result := callTranscribe(t, tool, map[string]any{"file_id": "f1"})
	if !result.IsError || !strings.Contains(textContent(t, result), "network access is off") {
		t.Fatalf("expected the network-off error, got IsError=%v %q", result.IsError, textContent(t, result))
	}
	if calls != 0 {
		t.Errorf("the transcription model was called %d time(s) with Network access off", calls)
	}
}

// Not configured wins over network-off: the admin-facing hint is the more useful one.
func TestTranscribe_NotConfiguredWinsOverNetworkOff(t *testing.T) {
	tool := &transcribeTool{networkOff: true, files: testFilesClient("http://unused.invalid", "tok-123"), enabled: false, http: http.DefaultClient}
	result := callTranscribe(t, tool, map[string]any{"file_id": "f1"})
	if !result.IsError || !strings.Contains(textContent(t, result), "not configured") {
		t.Fatalf("expected the not-configured error, got IsError=%v %q", result.IsError, textContent(t, result))
	}
}

func TestFilesClient_TooLargeIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(make([]byte, maxAudioBytes+1))
	}))
	defer srv.Close()
	_, err := testFilesClient(srv.URL, "tok-123").fetch(context.Background(), "f1")
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("expected an oversized-audio error, got %v", err)
	}
}

func TestFilesClient_NetworkErrorIsError(t *testing.T) {
	if _, err := testFilesClient("http://127.0.0.1:1", "tok-123").fetch(context.Background(), "f1"); err == nil {
		t.Fatal("expected an error connecting to an unreachable address")
	}
}

func TestFilesClient_InvalidBaseURLIsError(t *testing.T) {
	if _, err := testFilesClient("://bad-url", "tok-123").fetch(context.Background(), "f1"); err == nil {
		t.Fatal("expected an error building a request against an invalid base URL")
	}
}

func TestFilesClient_BodyReadErrorIsError(t *testing.T) {
	srv := hijackShortBody(t)
	if _, err := testFilesClient(srv.URL, "tok-123").fetch(context.Background(), "f1"); err == nil {
		t.Fatal("expected an error when the response body can't be fully read")
	}
}

func TestFilesClient_FilenameFallsBackToFileIDWithoutContentDisposition(t *testing.T) {
	srv := audioFilesServer(t, "audio/mpeg", "", []byte{1, 2, 3})
	a, err := testFilesClient(srv.URL, "tok-123").fetch(context.Background(), "f1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if a.filename != "f1" || a.contentType != "audio/mpeg" {
		t.Errorf("expected the file id as filename and the served type, got %+v", a)
	}
}

func TestFilesClient_SendsBearerTokenToTheFilePath(t *testing.T) {
	var gotAuth, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		_, _ = w.Write([]byte{1})
	}))
	defer srv.Close()
	if _, err := testFilesClient(srv.URL, "tok-123").fetch(context.Background(), "f1"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotAuth != "Bearer tok-123" || gotPath != "/account/api/files/f1" {
		t.Errorf("unexpected files request: auth=%q path=%q", gotAuth, gotPath)
	}
}

func TestNewServer_ExposesTranscribe(t *testing.T) {
	cs := connectedTestServer(t, &transcribeTool{files: testFilesClient("http://unused.invalid", "tok-123"), http: http.DefaultClient})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(tools.Tools) != 1 || tools.Tools[0].Name != "transcribe" {
		t.Errorf("expected exactly the transcribe tool, got %+v", tools.Tools)
	}
}

func TestParseChatToolSettingsEnv(t *testing.T) {
	if got := mcptoolsettings.ParseEnv(""); got != nil {
		t.Errorf("expected nil for an empty env var, got %+v", got)
	}
	if got := mcptoolsettings.ParseEnv("not json"); got != nil {
		t.Errorf("expected nil for an unparseable env var, got %+v", got)
	}
	got := mcptoolsettings.ParseEnv(`{"transcribe":{"enabled":true,"network_enabled":false}}`)
	want := map[string]mcptoolsettings.ToolSetting{"transcribe": {Enabled: true, NetworkEnabled: false}}
	if len(got) != len(want) || got["transcribe"] != want["transcribe"] {
		t.Errorf("mcptoolsettings.ParseEnv(...) = %+v, want %+v", got, want)
	}
}

func TestNetworkOff(t *testing.T) {
	if networkOff("transcribe", nil) {
		t.Error("expected a nil settings map to leave the tool network-enabled")
	}
	settings := map[string]mcptoolsettings.ToolSetting{"transcribe": {NetworkEnabled: false}}
	if !networkOff("transcribe", settings) {
		t.Error("expected transcribe to be network-off")
	}
	if networkOff("transcribe_other", settings) {
		t.Error("expected a tool with no entry at all to default to network-enabled")
	}
}

func TestBuildTranscriptionForm_EmptyContentTypeFallsBackToOctetStream(t *testing.T) {
	body, contentType := buildTranscriptionForm("m", "", fetchedAudio{data: []byte{1}, filename: "a.bin"})
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		t.Fatalf("unexpected content type %q: %v", contentType, err)
	}
	mr := multipart.NewReader(body, params["boundary"])
	var sawFile bool
	for {
		part, err := mr.NextPart()
		if err != nil {
			break
		}
		if part.FormName() == "file" {
			sawFile = true
			if got := part.Header.Get("Content-Type"); got != "application/octet-stream" {
				t.Errorf("expected the generic content type, got %q", got)
			}
		}
	}
	if !sawFile {
		t.Error("expected a file part")
	}
}

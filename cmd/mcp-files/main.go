// Command mcp-files is a first-party MCP server exposing "list_files"/
// "read_file"/"write_file", letting the chat model inspect a signed-in
// user's uploaded text files and produce new ones. A binary file (a PDF, an
// image, an office document) is deliberately never returned to the model --
// its bytes would land in the chat context, far larger than the context
// window -- so it is processed with mcp-sandbox's run_python/run_go
// "file_ids" argument instead, which reads the file inside the sandbox. Spawned
// as a stdio subprocess by internal/adapters/mcpclient, same model as
// cmd/mcp-web/cmd/mcp-datetime/cmd/mcp-sandbox -- not a systemd service.
//
// Unlike those three, this server holds no direct DB connection or
// admin-level credential: every call is plain HTTP back to search-server's
// /account/api/files, authenticated with a short-lived bearer token scoped
// to one user (SE_FILES_API_TOKEN, minted per turn -- see
// application.ChatOptions.FileAccessToken). This keeps a compromised
// process's blast radius to that one user's own files.
package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"searchengine/internal/bootstrap"
)

// callTimeout bounds a single HTTP round-trip back to search-server's own
// /account/api/files -- a loopback call, so this stays well under
// mcpclient's own 60s callTimeout.
const callTimeout = 20 * time.Second

// maxReadableBytes caps how much of a file's content read_file returns as
// text -- a runaway file must never blow up the tool result handed back
// to the chat completion call.
const maxReadableBytes = 256 * 1024

type readFileArgs struct {
	FileID string `json:"file_id" jsonschema:"the id of the file to read, from list_files"`
}

type writeFileArgs struct {
	Filename string `json:"filename" jsonschema:"the filename to save the new file as"`
	Content  string `json:"content" jsonschema:"the file's full text content"`
}

func main() {
	baseURL := flag.String("base-url", "http://127.0.0.1:8080", "search-server's own base URL, for calling back into /account/api/files")
	flag.Parse()

	// SE_FILES_API_TOKEN is set by mcpclient.Provider on every spawned
	// stdio server for a signed-in role=user turn. Empty means no user is
	// signed in (e.g. role=admin), so every tool call below fails with a
	// clear message rather than silently doing nothing.
	token := bootstrap.GetEnv("SE_FILES_API_TOKEN", "")

	client := &client{baseURL: strings.TrimRight(*baseURL, "/"), token: token, http: &http.Client{Timeout: callTimeout}}
	server := newServer(client)

	if err := server.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		log.Fatal(err)
	}
}

// newServer builds the mcp.Server exposing "list_files"/"read_file"/
// "write_file", factored out of main so a test can connect via an
// in-memory transport instead of a real stdio subprocess.
func newServer(c *client) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "mcp-files", Version: "1"}, nil)

	mcp.AddTool(server, &mcp.Tool{
		Name: "list_files",
		Description: "List the files the current user has uploaded (or a previous write_file call created) " +
			"and made available for inspection -- returns each file's id, filename, content type, and size. " +
			"Use this to discover what's available before calling read_file.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, args struct{}) (*mcp.CallToolResult, any, error) {
		return toolResult(c.listFiles(ctx))
	})

	mcp.AddTool(server, &mcp.Tool{
		Name: "read_file",
		Description: "Read one of the current user's files (by id, from list_files) as text. Only works for " +
			"text-like content (source code, CSV, JSON, logs, plain text, etc.) -- a binary file (an image, a " +
			"PDF, an office document, a compiled binary) is reported as unreadable rather than returned as raw bytes -- " +
			"process a binary file with run_python/run_go, passing its id in file_ids (the file is then readable " +
			"inside the sandbox under its real filename).",
	}, func(ctx context.Context, req *mcp.CallToolRequest, args readFileArgs) (*mcp.CallToolResult, any, error) {
		return toolResult(c.readFile(ctx, args.FileID))
	})

	mcp.AddTool(server, &mcp.Tool{
		Name: "write_file",
		Description: "Create a new file with the given text content, owned by the current user, who can then " +
			"download it from their Your files page. Use this to hand the user a produced artifact (a report, " +
			"generated code, reformatted data) rather than only pasting it into the chat reply. Returns the " +
			"new file's id, filename, and size.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, args writeFileArgs) (*mcp.CallToolResult, any, error) {
		return toolResult(c.writeFile(ctx, args.Filename, args.Content))
	})

	return server
}

// toolResult wraps a (text, error) pair into an MCP tool result --
// IsError only for a genuine call failure, never ordinary content.
func toolResult(text string, err error) (*mcp.CallToolResult, any, error) {
	if err != nil {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil, nil
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
}

// client is a thin HTTP client for search-server's /account/api/files
// endpoints, authenticated with a per-turn bearer token (see package doc).
type client struct {
	baseURL string
	token   string
	http    *http.Client
}

// errNoToken is returned by every client method when no token was
// configured (SE_FILES_API_TOKEN unset) -- a clear, expected message
// rather than a confusing 401 from the HTTP call.
var errNoToken = fmt.Errorf("no signed-in user for this chat turn -- file tools are only available when a regular user account is signed in")

func (c *client) do(ctx context.Context, method, path string, body io.Reader, contentType string) (*http.Response, error) {
	if c.token == "" {
		return nil, errNoToken
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return nil, fmt.Errorf("building request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("calling search-server: %w", err)
	}
	return resp, nil
}

func (c *client) listFiles(ctx context.Context) (string, error) {
	resp, err := c.do(ctx, http.MethodGet, "/account/api/files", nil, "")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReadableBytes))
	if err != nil {
		return "", fmt.Errorf("reading response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("listing files: server returned %d: %s", resp.StatusCode, body)
	}
	return string(body), nil
}

func (c *client) readFile(ctx context.Context, fileID string) (string, error) {
	if fileID == "" {
		return "", fmt.Errorf("file_id must not be empty")
	}
	resp, err := c.do(ctx, http.MethodGet, "/account/api/files/"+fileID, nil, "")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReadableBytes+1))
	if err != nil {
		return "", fmt.Errorf("reading response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("reading file: server returned %d: %s", resp.StatusCode, body)
	}
	if len(body) > maxReadableBytes {
		body = body[:maxReadableBytes]
	}
	if !utf8.Valid(body) {
		return "", fmt.Errorf("this file is not text (binary content) -- read_file can only return text-like files. Never put a binary file's bytes into the chat: process it with run_python/run_go and pass this file's id in file_ids (it is then readable inside the sandbox under its real filename)")
	}
	return string(body), nil
}

func (c *client) writeFile(ctx context.Context, filename, content string) (string, error) {
	if filename == "" {
		return "", fmt.Errorf("filename must not be empty")
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		return "", fmt.Errorf("building upload: %w", err)
	}
	if _, err := part.Write([]byte(content)); err != nil {
		return "", fmt.Errorf("building upload: %w", err)
	}
	if err := mw.Close(); err != nil {
		return "", fmt.Errorf("building upload: %w", err)
	}
	resp, err := c.do(ctx, http.MethodPost, "/account/api/files", &buf, mw.FormDataContentType())
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxReadableBytes))
	if err != nil {
		return "", fmt.Errorf("reading response: %w", err)
	}
	if resp.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("writing file: server returned %d: %s", resp.StatusCode, respBody)
	}
	return string(respBody), nil
}

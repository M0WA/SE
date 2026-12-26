// Package mcpclient implements ports.MCPToolProvider, connecting to
// admin-configured domain.MCPServer rows via github.com/modelcontextprotocol/go-sdk.
package mcpclient

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"searchengine/internal/adapters/netguard"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// connectTimeout bounds how long connecting to (and initializing a session
// with, and listing tools from) one configured server may take -- so one
// misbehaving dependency can never hang a whole chat turn. A var, not a
// const, so a test can shrink it instead of actually waiting 10 real
// seconds.
var connectTimeout = 10 * time.Second

// callTimeout bounds a single CallTool round-trip -- the ceiling a server's
// own tool logic can never exceed, independent of whatever -timeout an
// admin sets on that server's own MCPServer row (that flag bounds the
// sandboxed PROCESS; this bounds mcpclient's own wait for mcp-sandbox's
// response, and used to cut the call off first regardless). 10s measured
// too tight for cmd/mcp-sandbox's run_go (a cold "go run" recompiling
// stdlib took ~12s on se.mo-sys.de); 60s was too tight in turn for the
// "Image analyst" default agent's easyocr call (a genuinely uncached,
// multi-minute model download every time, confirmed live: a real chat
// turn hit this ceiling and surfaced as an in-app tool error -- or a raw
// gateway timeout if nginx's own proxy_read_timeout, also too short by
// default, cut the whole request off first). 5 minutes leaves real room
// for that case; a still-broken/hung server just takes longer to report
// as broken, an acceptable trade against failing a legitimately slow one.
const callTimeout = 5 * time.Minute

// implementationName/Version identify this client to every server it
// connects to, per the MCP handshake.
const implementationName = "searchengine"

// Provider implements ports.MCPToolProvider.
type Provider struct{}

// New returns a ready-to-use Provider. Stateless -- every Open call
// connects fresh, no connections are pooled or reused across turns.
func New() *Provider { return &Provider{} }

// serverConn pairs one connected MCP session with the server config that
// produced it, so Session.CallTool can route a call back to the right
// connection.
type serverConn struct {
	serverName string
	session    *mcp.ClientSession
}

// toolRoute is where one model-facing tool name (Session.byTool's key)
// actually routes: which server connection owns it, and the BARE name to
// send over the wire to that server -- which, for a disambiguated name
// (see Provider.Open), differs from the map key itself.
type toolRoute struct {
	conn     *serverConn
	bareName string
}

// Session implements ports.MCPSession.
type Session struct {
	byTool map[string]toolRoute
	conns  []*serverConn
}

var _ ports.MCPToolProvider = (*Provider)(nil)
var _ ports.MCPSession = (*Session)(nil)

// Open implements ports.MCPToolProvider. Best-effort per server: one that
// fails to connect or list its tools is skipped (logged), never fails the
// whole turn.
//
// A tool name collision across two different active servers (confirmed
// real case: the built-in "files" server and an admin-configured relay
// server can both expose "read_file") no longer drops the second tool --
// every active server's declared bare name is still unique PER SERVER, so
// dropping one made it entirely unreachable and invisible (not listed to
// the model, not shown in GET /chat/mcp-tools) with no way for an admin to
// even see or toggle it. Instead, the first server to register a given
// bare name keeps it unchanged as the model-facing name
// (domain.MCPTool.ModelName); the second (and any further) server
// registering that same bare name gets a disambiguated model-facing name,
// "<bareName>__<serverID>" -- double underscore so it reads cleanly in a
// tool-call transcript (e.g. "read_file__mcp3" clearly answers "which
// server"), and serverID is already restricted to lowercase
// alphanumerics/underscores (see domain.mintSlugID), so the result is
// always a valid function-name token for every chat-completions backend
// this repo talks to (no slashes -- unlike the UNRELATED
// "<serverID>/<ToolName>" key chat_service.go/account_chats.go use for
// per-tool settings, which is never sent to a model). Session.byTool keys
// on this model-facing name but still dispatches the MCP wire call using
// the server's own bare name (toolRoute.bareName) -- only the
// application-layer/model-facing identity is disambiguated, never what
// reaches the server itself.
func (p *Provider) Open(ctx context.Context, servers []domain.MCPServer, env map[string]string) (ports.MCPSession, []domain.MCPTool) {
	session := &Session{byTool: map[string]toolRoute{}}
	seenBareNames := map[string]bool{}
	var tools []domain.MCPTool
	for _, s := range servers {
		if !s.Enabled {
			continue
		}
		conn, err := connect(ctx, s, env)
		if err != nil {
			log.Printf("mcpclient: connecting to server %q: %v", s.Name, err)
			continue
		}

		listCtx, cancel := context.WithTimeout(ctx, connectTimeout)
		result, err := conn.session.ListTools(listCtx, nil)
		cancel()
		if err != nil {
			log.Printf("mcpclient: listing tools for server %q: %v", s.Name, err)
			_ = conn.session.Close()
			continue
		}

		session.conns = append(session.conns, conn)
		for _, t := range result.Tools {
			modelName := t.Name
			if seenBareNames[t.Name] {
				modelName = t.Name + "__" + s.ID
				log.Printf("mcpclient: tool %q from server %q collides with an already-registered tool from another active server, exposing it to the model as %q instead", t.Name, s.Name, modelName)
			}
			seenBareNames[t.Name] = true
			session.byTool[modelName] = toolRoute{conn: conn, bareName: t.Name}
			schema, err := json.Marshal(t.InputSchema)
			if err != nil || len(schema) == 0 {
				schema = json.RawMessage(`{"type":"object","properties":{}}`)
			}
			tools = append(tools, domain.MCPTool{
				ServerID: s.ID, ServerName: s.Name,
				Name: t.Name, Description: t.Description, InputSchema: schema,
				ModelName: modelName,
			})
		}
	}
	return session, tools
}

// connect opens one MCP client session against s, per its configured
// Transport. env is set on the spawned process's environment for a
// "stdio" server, unconditionally -- see ports.MCPToolProvider's own doc
// comment on why this never reopens an injection surface. See
// minimalStdioEnv for why that process never inherits this parent
// process's own full environment.
func connect(ctx context.Context, s domain.MCPServer, env map[string]string) (*serverConn, error) {
	client := mcp.NewClient(&mcp.Implementation{Name: implementationName, Version: "1"}, nil)

	var transport mcp.Transport
	switch s.Transport {
	case "stdio":
		// Defense-in-depth: "stdio" spawns a real local process, an
		// admin-only trust tier (see domain.MCPServer.Command). Refuse it
		// here for a self-service row too, rather than trusting
		// ChatService.Chat's own filter alone to never regress.
		if s.SelfService {
			return nil, fmt.Errorf("mcpclient: refusing \"stdio\" transport for a self-service (non-admin) server (id=%q)", s.ID)
		}
		cmd := exec.CommandContext(ctx, s.Command, s.Args...)
		cmd.Env = minimalStdioEnv(env)
		transport = &mcp.CommandTransport{Command: cmd}
	case "http":
		// Same belt-and-suspenders SSRF guard as httpchat/httpembed: a
		// pre-flight check here plus routing every dial through
		// ConfiguredEndpointTransport below, which closes the
		// DNS-rebinding TOCTOU gap a pre-flight check alone can't.
		if !netguard.ConfiguredEndpointURLAllowed(s.BaseURL) {
			return nil, fmt.Errorf("mcpclient: endpoint URL is not allowed: %s", s.BaseURL)
		}
		// No http.Client.Timeout here, deliberately: this one client is
		// reused by the go-sdk for every request over the session's whole
		// lifetime, not just Connect -- ListTools and, above all, CallTool
		// (callTimeout, 5 minutes) run through it too. A real bug this
		// fixes: setting Timeout: connectTimeout here capped every single
		// tools/call at 10s as well, since http.Client.Timeout and a
		// request's own context deadline both apply and whichever is
		// shorter wins -- a real relay tool call (which can legitimately
		// wait minutes for a human's local host-agent to actually run a
		// command) always lost to it, failing with "Client.Timeout
		// exceeded while awaiting headers" well before relayToolCallTimeout
		// or callTimeout ever got a chance to fire. Every actual call
		// already carries its own explicit context deadline (connectCtx,
		// listCtx in Open, callCtx in CallTool below) -- no blanket
		// Client-wide ceiling is needed, or correct, on top of those.
		httpClient := &http.Client{Transport: netguard.ConfiguredEndpointTransport()}
		if s.APIKey != "" {
			httpClient.Transport = &bearerTransport{apiKey: s.APIKey, base: netguard.ConfiguredEndpointTransport()}
		}
		transport = &mcp.StreamableClientTransport{Endpoint: s.BaseURL, HTTPClient: httpClient}
	default:
		return nil, fmt.Errorf("unknown transport %q", s.Transport)
	}

	connectCtx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	sess, err := client.Connect(connectCtx, transport, nil)
	if err != nil {
		return nil, err
	}
	return &serverConn{serverName: s.Name, session: sess}, nil
}

// minimalStdioEnv builds the environment for a spawned "stdio" MCP server
// process from scratch, rather than inheriting this whole process's own
// environment (os.Environ()) -- a stdio server runs as a real local child
// process, and this backend's own environment carries secrets no spawned
// tool server needs or should ever see (DB_DSN's live connection string,
// SETTINGS_ENCRYPTION_KEY, the master key that decrypts every sealed
// secret in the DB -- both loaded from packaging/searchengine.env via the
// systemd units' EnvironmentFile=). ports.MCPToolProvider's own doc
// comment frames env as carrying only narrow admin-configured
// configuration for the spawned process; inheriting the full parent
// environment on top of that grants a far bigger blast radius than
// intended.
//
// The only inherited variable is PATH, since s.Command is very often a
// bare command name (e.g. "npx", "python3") that exec.LookPath resolves
// against it -- without PATH, nearly every admin-configured stdio server
// would fail to even start. Every other admin-configured command-line
// MCP server binary in this codebase (cmd/mcp-sandbox, cmd/mcp-audio,
// cmd/mcp-agent) reads no other environment variable directly via
// os.Getenv/os.LookupEnv, so nothing else needs to be carried over here;
// cmd/local-mcp-agent does read its own LOCAL_MCP_AGENT_* variables, but
// that binary is never spawned by this package -- it runs standalone on
// an operator's own machine, polling se.mo-sys.de over HTTPS, never as a
// child process of this backend.
func minimalStdioEnv(env map[string]string) []string {
	// No capacity hint: len(env)+2 previously triggered CodeQL's
	// allocation-size-overflow check on the addition, even though env (a
	// handful of per-chat tool settings) can never realistically approach
	// an overflow-relevant size -- append grows the slice fine on its own.
	var result []string
	if path, ok := os.LookupEnv("PATH"); ok {
		result = append(result, "PATH="+path)
	}
	// TMPDIR: forwarded for the same reason packaging/searchengine.env sets
	// it for crawl-server's Playwright driver -- ProtectSystem=strict makes
	// the real /tmp read-only, and a stdio MCP server (e.g. mcp-sandbox's
	// os.MkdirTemp-based workdir) needs the admin-configured writable
	// alternative, not Go's hardcoded "/tmp" default.
	if tmpdir, ok := os.LookupEnv("TMPDIR"); ok {
		result = append(result, "TMPDIR="+tmpdir)
	}
	for k, v := range env {
		result = append(result, k+"="+v)
	}
	return result
}

// bearerTransport injects an "Authorization: Bearer <apiKey>" header into
// every request -- used for an "http"-transport MCPServer with a
// configured APIKey.
type bearerTransport struct {
	apiKey string
	base   http.RoundTripper
}

func (t *bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+t.apiKey)
	return t.base.RoundTrip(req)
}

// CallTool implements ports.MCPSession. toolName is the model-facing name
// (domain.MCPTool.ModelName, as a tool_call.Name comes back from the
// model) -- route.bareName, never toolName itself, is what actually goes
// out over the MCP wire to the owning server.
func (s *Session) CallTool(ctx context.Context, toolName, argumentsJSON string) (string, error) {
	route, ok := s.byTool[toolName]
	if !ok {
		return "", fmt.Errorf("mcpclient: no active tool named %q", toolName)
	}
	conn := route.conn

	// SECURITY: argumentsJSON comes from the model's own output, which can be
	// influenced by untrusted web content (indirect prompt injection). It's
	// parsed as plain JSON and handed to the MCP session as structured
	// arguments, never interpolated into a shell command, path, or URL here;
	// the connected server's own handler is responsible for what it does
	// with each value.
	var args map[string]any
	if argumentsJSON != "" {
		if err := json.Unmarshal([]byte(argumentsJSON), &args); err != nil {
			return "", fmt.Errorf("mcpclient: arguments is not a valid JSON object: %w", err)
		}
	}

	// Every MCP tool call is logged the same way regardless of server/tool,
	// so usage stays visible in one place rather than just the built-ins.
	callCtx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	result, err := conn.session.CallTool(callCtx, &mcp.CallToolParams{Name: route.bareName, Arguments: args})
	if err != nil {
		log.Printf("mcpclient: tool %q (server %q) call failed: %v", toolName, conn.serverName, err)
		return "", err
	}
	text := flattenContent(result.Content)
	if result.IsError {
		log.Printf("mcpclient: tool %q (server %q) returned an error result: %s", toolName, conn.serverName, text)
		return "", fmt.Errorf("tool error: %s", text)
	}
	log.Printf("mcpclient: tool %q (server %q) call succeeded", toolName, conn.serverName)
	return text, nil
}

// flattenContent joins every TextContent block into one string -- the only
// content type this codebase's tools return; a non-text block is silently
// skipped rather than erroring, since a chat turn can only feed text back.
func flattenContent(content []mcp.Content) string {
	var b strings.Builder
	for _, c := range content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

// Close implements ports.MCPSession.
func (s *Session) Close() {
	for _, c := range s.conns {
		_ = c.session.Close()
	}
}

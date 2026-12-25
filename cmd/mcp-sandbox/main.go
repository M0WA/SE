// Command mcp-sandbox is a first-party MCP server exposing "run_python"
// and "run_go", executing code inside a fresh, locked-down Docker
// container (see internal/adapters/dockersandbox: resource limits,
// dropped capabilities, read-only root, no network unless -network).
// Spawned as a stdio subprocess by internal/adapters/mcpclient, same
// model as cmd/mcp-web/cmd/mcp-datetime -- not a systemd service.
//
// Every flag here is admin-configured via the MCPServer row's Args --
// never the model, and never per-call: the model only supplies the code
// that runs inside an already-built container.
//
// run_python/run_go additionally take an optional file_ids argument (a
// user's own uploaded/generated file ids, from list_files) -- fetched via
// the same authenticated, per-turn SE_FILES_API_TOKEN mcp-files already
// uses (mcpclient passes it to every spawned server this turn, not just
// mcp-files), then written into the sandbox's own working directory
// (dockersandbox.RunOptions.Files) under their real filenames. This is a
// filesystem mount, independent of -network: it lets a generated script
// read any file type (a PDF via pdfplumber, a .docx via python-docx, an
// image via Pillow, whatever the model reaches for) by writing ordinary
// code against a real file on disk, rather than this server hand-building
// a bespoke extractor per format.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"searchengine/internal/adapters/dockersandbox"
	"searchengine/internal/bootstrap"
)

// maxSandboxInputFileBytes bounds one fetched input file -- an uploaded
// file can never exceed maxUploadedFileBytes (5MB, account_files.go)
// server-side, so this is just that same ceiling restated here, not a new
// policy of its own.
const maxSandboxInputFileBytes = 5 * 1024 * 1024

func main() {
	// Every flag below also reads a SE_SANDBOX_* env var as its own default, so an admin can
	// configure this binary the same way as any other (bootstrap.GetEnv, e.g. via
	// /etc/searchengine/searchengine.env or a Docker Compose .env file) instead of only through
	// the MCPServer row's own Args -- an explicit flag on Args still always wins, same as any
	// CLI flag overriding its own default. Still never model- or per-call-configurable either
	// way -- see this package's own doc comment.
	baseURL := flag.String("base-url", bootstrap.GetEnv("SE_SANDBOX_BASE_URL", "http://127.0.0.1:8080"), "search-server's own base URL, for fetching file_ids' content")
	network := flag.Bool("network", envBool("SE_SANDBOX_NETWORK", false), "give sandboxed containers real outbound network access (default: none)")
	systemPackages := flag.Bool("system-packages", envBool("SE_SANDBOX_ALLOW_SYSTEM_PACKAGES", false), "let the model additionally request OS-level packages (apt/apk) installed before its code runs -- a bigger privilege step than -network's own \"packages\" (pip/go-get) alone, see dockersandbox.RunOptions.SystemPackages; only meaningful with -network")
	memory := flag.String("memory", bootstrap.GetEnv("SE_SANDBOX_MEMORY", dockersandbox.DefaultMemory), "Docker --memory value for each sandboxed container, e.g. 512m or 1g")
	cpus := flag.String("cpus", bootstrap.GetEnv("SE_SANDBOX_CPUS", dockersandbox.DefaultCPUs), "Docker --cpus value for each sandboxed container, e.g. 1 or 0.5")
	pidsLimit := flag.String("pids-limit", bootstrap.GetEnv("SE_SANDBOX_PIDS_LIMIT", dockersandbox.DefaultPidsLimit), "Docker --pids-limit value for each sandboxed container")
	timeout := flag.Duration("timeout", envDuration("SE_SANDBOX_TIMEOUT", dockersandbox.DefaultTimeout), "wall-clock time limit for a single run_python/run_go call")
	dns := flag.String("dns", bootstrap.GetEnv("SE_SANDBOX_DNS", ""), "comma-separated DNS server IP(s) for a network-enabled sandbox (Docker --dns); only meaningful with -network")
	hostDNS := flag.Bool("host-dns", envBool("SE_SANDBOX_HOST_DNS", false), "use this host's own real upstream DNS servers inside a network-enabled sandbox, instead of Docker's default embedded DNS -- merged with -dns if both are set; only meaningful with -network")
	hostNetwork := flag.Bool("host-network", envBool("SE_SANDBOX_HOST_NETWORK", false), "run network-enabled sandboxes with Docker's --network host instead of the default bridge network -- shares the host's own network namespace outright, so DNS resolution just works with no -dns/-host-dns needed, at the cost of a bigger privilege elevation (the container can see/bind the host's own network interfaces directly); only meaningful with -network")
	flag.Parse()

	dnsServers := splitNonEmpty(*dns)
	if *hostDNS {
		detected, err := dockersandbox.DetectHostDNS()
		if err != nil {
			log.Fatalf("-host-dns: %v", err)
		}
		dnsServers = append(dnsServers, detected...)
	}

	runner := dockersandbox.New(dockersandbox.Limits{
		Memory:      *memory,
		CPUs:        *cpus,
		PidsLimit:   *pidsLimit,
		Timeout:     *timeout,
		DNS:         dnsServers,
		HostNetwork: *hostNetwork,
	})
	// SE_FILES_API_TOKEN: set by mcpclient.Provider on every spawned stdio server for a
	// signed-in role=user turn (not mcp-files-specific -- see package doc comment above). Empty
	// means no user is signed in, so a file_ids request fails with a clear message rather than a
	// confusing 401.
	files := &filesClient{
		baseURL: strings.TrimRight(*baseURL, "/"),
		token:   bootstrap.GetEnv("SE_FILES_API_TOKEN", ""),
		http:    &http.Client{Timeout: 20 * time.Second},
	}
	// SE_CHAT_TOOL_SETTINGS_JSON is set per turn by the chat service (addChatToolSettingsEnv in
	// internal/application/chat_service.go) -- this server's own run_python/run_go split as a
	// per-tool enable + network-access override, keyed by bare tool name. Missing/empty/
	// unparseable means no override at all: every tool behaves exactly as before this feature.
	// This is the ONLY thing that can narrow a tool call to install-only network mode (see
	// effectiveInstallOnly) -- there is no longer a per-turn/global source for it.
	toolSettings := parseChatToolSettingsEnv(bootstrap.GetEnv("SE_CHAT_TOOL_SETTINGS_JSON", ""))
	server := newServer(runner, *network, *systemPackages, files, toolSettings)

	if err := server.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		log.Fatal(err)
	}
}

// chatToolSetting is one tool's entry in SE_CHAT_TOOL_SETTINGS_JSON -- mirrors
// chatToolSettingEnvValue in internal/application/chat_service.go field for field (this package
// can't import that one: a separate binary with no domain/sqlrepo dependency of its own), keyed
// by bare tool name ("run_python"/"run_go") since this process only ever sees its own tools, not
// the "<serverID>/<toolName>" composite key chat_service.go itself uses.
type chatToolSetting struct {
	Enabled        bool `json:"enabled"`
	NetworkEnabled bool `json:"network_enabled"`
}

// parseChatToolSettingsEnv parses SE_CHAT_TOOL_SETTINGS_JSON. A missing, empty, or unparseable
// value means "no override at all" -- nil map, so every caller falls back exactly to this
// server's pre-existing behavior (same forgiving contract as envBool/envDuration above: a
// malformed env var is a safe fallback, never a crash, and a caller that doesn't know about this
// feature at all -- e.g. cmd/e2e-check's own direct invocation -- is completely unaffected).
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

// toolDisabled reports whether toolName has an explicit enabled=false entry in toolSettings. A
// missing entry (nil map or no key) defaults to enabled, matching domain.ChatToolSetting's own
// default-on contract.
func toolDisabled(toolName string, toolSettings map[string]chatToolSetting) bool {
	setting, ok := toolSettings[toolName]
	return ok && !setting.Enabled
}

// toolDisabledResult is the tool-error result returned for a call this task.go in cmd/mcp-sandbox
// refuses to even start, checked again here as defense in depth rather than trusting the chat
// service's own discovery-time filtering alone -- SECURITY: the same "never trust a single
// filtering layer" reasoning this codebase already documents elsewhere; discovery-level hiding of
// a disabled tool is the REST/Application layers' job, this is the belt making sure a disabled
// tool can never actually execute even if that hiding is ever bypassed or out of sync.
func toolDisabledResult(toolName string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{
		Text: fmt.Sprintf("tool %q is disabled for this chat", toolName),
	}}}
}

// effectiveInstallOnly reports whether one specific tool call runs with the network confined to
// package installs: this chat has set that tool's own network_enabled=false in
// SE_CHAT_TOOL_SETTINGS_JSON. This is the sole source of install-only mode -- there is no
// per-turn/global baseline to OR in here. A per-tool "network on" can never grant MORE than the
// admin's own -network ceiling: with network itself off, this is always a no-op, never an error,
// since a tool call with no network has no network to narrow regardless.
func effectiveInstallOnly(toolName string, toolSettings map[string]chatToolSetting, network bool) bool {
	if !network {
		return false
	}
	setting, ok := toolSettings[toolName]
	return ok && !setting.NetworkEnabled
}

// envBool/envDuration mirror bootstrap.GetEnv's own "env var, falling back to a default"
// convention for the two flag types it doesn't already cover (GetEnv is string-only). An unset
// or unparseable value is silently treated as unset (falls back), same as flag.Bool/
// flag.Duration's own behavior for a malformed literal flag value would be a hard error at
// startup instead -- deliberately more forgiving here, since a typo'd env var shouldn't crash
// the whole server when the flag-level default is a perfectly safe fallback.
func envBool(key string, fallback bool) bool {
	v, err := strconv.ParseBool(bootstrap.GetEnv(key, ""))
	if err != nil {
		return fallback
	}
	return v
}

func envDuration(key string, fallback time.Duration) time.Duration {
	v, err := time.ParseDuration(bootstrap.GetEnv(key, ""))
	if err != nil {
		return fallback
	}
	return v
}

// splitNonEmpty splits a comma-separated flag value into its trimmed,
// non-empty parts -- unlike a bare strings.Split, "" produces no elements.
func splitNonEmpty(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// FileIDs is offered on both runArgs variants below, unconditionally --
// file access is a filesystem mount independent of -network, unlike
// Packages, which only works with real network access to fetch from.
type runArgs struct {
	Code    string   `json:"code" jsonschema:"the complete, runnable source code to execute"`
	FileIDs []string `json:"file_ids,omitempty" jsonschema:"optional ids (from list_files) of the current user's own files to make available to the code, written into its working directory under their real filenames"`
}

// runArgsWithPackages is runArgs plus an optional Packages field, used
// only when started with -network, so the model discovers the parameter
// exclusively when it's actually usable, never exposed-but-ignored.
type runArgsWithPackages struct {
	Code string `json:"code" jsonschema:"the complete, runnable source code to execute"`
	// Packages is model-supplied, like Code -- passed to pip/go as real
	// argv elements (see dockersandbox.RunOptions.Packages), never
	// through a shell string.
	Packages []string `json:"packages,omitempty" jsonschema:"optional package names to install before running the code -- pip package names for run_python, Go module import paths (optionally with an @version) for run_go"`
	FileIDs  []string `json:"file_ids,omitempty" jsonschema:"optional ids (from list_files) of the current user's own files to make available to the code, written into its working directory under their real filenames"`
}

// runArgsWithSystemPackages is runArgsWithPackages plus SystemPackages, used only when started
// with both -network and -system-packages -- same "only discoverable when actually usable"
// reasoning as runArgsWithPackages itself.
type runArgsWithSystemPackages struct {
	Code     string   `json:"code" jsonschema:"the complete, runnable source code to execute"`
	Packages []string `json:"packages,omitempty" jsonschema:"optional package names to install before running the code -- pip package names for run_python, Go module import paths (optionally with an @version) for run_go"`
	// SystemPackages is model-supplied, like Packages -- passed to apt/apk as real argv
	// elements (see dockersandbox.RunOptions.SystemPackages), never through a shell string.
	SystemPackages []string `json:"system_packages,omitempty" jsonschema:"optional OS-level package names to install before running the code -- apt package names for run_python's Debian-based image, apk package names for run_go's Alpine-based one. A bigger privilege step than packages alone (see that field): installing these also makes the container's filesystem writable during the install step. Independent of file_ids."`
	FileIDs        []string `json:"file_ids,omitempty" jsonschema:"optional ids (from list_files) of the current user's own files to make available to the code, written into its working directory under their real filenames"`
}

// runResult is the tool's wire shape -- a small, self-describing JSON
// object so the model can read exit_code/timed_out programmatically.
type runResult struct {
	ExitCode int    `json:"exit_code"`
	TimedOut bool   `json:"timed_out"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
}

// newServer builds the mcp.Server exposing "run_python"/"run_go", factored
// out of main so a test can connect via an in-memory transport instead of
// a real stdio subprocess. files is nil-safe -- see resolveFiles.
// systemPackages is only meaningful when network is also true (see main's own -system-packages
// flag doc and dockersandbox.RunOptions.SystemPackages). toolSettings is nil-safe (see
// parseChatToolSettingsEnv) -- a nil/empty map leaves both tools fully enabled with no per-tool
// network narrowing, exactly today's behavior. Whether a given tool call runs install-only is
// decided solely by toolSettings (see effectiveInstallOnly), so each tool's own description is
// built from its own effectiveInstallOnly result rather than one shared value.
func newServer(runner *dockersandbox.Runner, network, systemPackages bool, files *filesClient, toolSettings map[string]chatToolSetting) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "mcp-sandbox", Version: "1"}, nil)
	pythonDesc, goDesc := baseToolDescriptions(network,
		effectiveInstallOnly("run_python", toolSettings, network),
		effectiveInstallOnly("run_go", toolSettings, network))
	env := toolEnv{runner: runner, files: files, toolSettings: toolSettings, network: network}

	switch {
	case network && systemPackages:
		pythonDesc, goDesc = withSystemPackagesSuffix(pythonDesc, goDesc)
		registerToolsWithSystemPackages(server, env, pythonDesc, goDesc)
	case network:
		pythonDesc, goDesc = withPackagesSuffix(pythonDesc, goDesc)
		registerToolsWithPackages(server, env, pythonDesc, goDesc)
	default:
		registerToolsPlain(server, env, pythonDesc, goDesc)
	}
	return server
}

// baseToolDescriptions builds run_python/run_go's description text (network/file-attachment
// notes, before any packages/system_packages mention) -- split out of newServer to keep that
// function's own cognitive complexity down. pythonInstallOnly/goInstallOnly are each that tool's
// own effectiveInstallOnly result, since the two tools can be narrowed independently (each has its
// own entry in SE_CHAT_TOOL_SETTINGS_JSON).
func baseToolDescriptions(network, pythonInstallOnly, goInstallOnly bool) (pythonDesc, goDesc string) {
	fileIDsNote := " Pass \"file_ids\" (ids from list_files) to make any of the current user's own files " +
		"available in the working directory under their real filenames -- this works for any file type " +
		"(a PDF, a .docx, an image, whatever), independent of network access: read it like an ordinary " +
		"local file, using whatever library the task calls for."

	pythonDesc = "Execute a Python script in a fresh, isolated sandbox and return its exit code, stdout, " +
		"and stderr. Use this to actually run code -- to check that it works, to compute something " +
		"precisely, or to verify your own reasoning -- rather than simulating execution in your head. " +
		"Only the Python standard library is guaranteed available (no pip install). Nothing persists " +
		"between calls -- each call gets a brand new sandbox with no files or state from any previous " +
		"call. " + networkNoteFor(network, pythonInstallOnly) + fileIDsNote
	goDesc = "Execute a Go program in a fresh, isolated sandbox and return its exit code, stdout, " +
		"and stderr. Use this to actually run code -- to check that it works, to compute something " +
		"precisely, or to verify your own reasoning -- rather than simulating execution in your head. " +
		"The code must be a complete, runnable 'package main' file with a main() function. Only the " +
		"Go standard library is guaranteed available -- there is no go.mod, so an import beyond stdlib " +
		"will fail to resolve even if network access is enabled. Nothing persists between calls -- each " +
		"call gets a brand new sandbox with no files or state from any previous call. " + networkNoteFor(network, goInstallOnly) + fileIDsNote
	return pythonDesc, goDesc
}

// networkNoteFor builds one tool's own network-access sentence, reflecting that specific tool's
// effectiveInstallOnly result -- split out of baseToolDescriptions since it's computed once per
// tool now rather than once for both.
func networkNoteFor(network, installOnly bool) string {
	switch {
	case network && installOnly:
		return "Internet access has been switched off for this specific tool, so the code you run has NO " +
			"network access -- any attempt to reach the network will fail. The network is available only to " +
			"install the packages listed in \"packages\" before the code starts; do not try to work around this."
	case network:
		return "This sandbox DOES have network access."
	default:
		return "This sandbox has NO network access -- any attempt to reach the network will fail."
	}
}

// withSystemPackagesSuffix/withPackagesSuffix append the packages/
// system_packages mention to each description -- split out of newServer for
// the same reason as baseToolDescriptions.
func withSystemPackagesSuffix(pythonDesc, goDesc string) (string, string) {
	pythonDesc += " Pass \"packages\" to install extra pip packages before the script runs, if the standard " +
		"library alone isn't enough. Pass \"system_packages\" (apt package names) for anything pip can't " +
		"provide -- a real system tool/library the script shells out to or links against."
	goDesc += " Pass \"packages\" (Go module import paths, optionally \"@version\") to \"go get\" them into a " +
		"throwaway module before running, if the standard library alone isn't enough. Pass " +
		"\"system_packages\" (apk package names) for anything beyond a Go module -- a real system tool " +
		"the program shells out to."
	return pythonDesc, goDesc
}

func withPackagesSuffix(pythonDesc, goDesc string) (string, string) {
	pythonDesc += " Pass \"packages\" to install extra pip packages before the script runs, if the standard " +
		"library alone isn't enough."
	goDesc += " Pass \"packages\" (Go module import paths, optionally \"@version\") to \"go get\" them into a " +
		"throwaway module before running, if the standard library alone isn't enough."
	return pythonDesc, goDesc
}

// toolEnv bundles everything registerTools* needs besides the server and
// the two tool descriptions -- introduced so those functions stay within
// this repo's max-parameter-count convention (go:S107) rather than taking
// each of these as its own argument.
type toolEnv struct {
	runner       *dockersandbox.Runner
	files        *filesClient
	toolSettings map[string]chatToolSetting
	network      bool
}

// registerToolsWithSystemPackages/registerToolsWithPackages/registerToolsPlain
// each add run_python/run_go with the args type matching their own feature
// level -- split out of newServer for the same reason as
// baseToolDescriptions above.
func registerToolsWithSystemPackages(server *mcp.Server, env toolEnv, pythonDesc, goDesc string) {
	mcp.AddTool(server, &mcp.Tool{Name: "run_python", Description: pythonDesc},
		func(ctx context.Context, req *mcp.CallToolRequest, args runArgsWithSystemPackages) (*mcp.CallToolResult, any, error) {
			if toolDisabled("run_python", env.toolSettings) {
				return toolDisabledResult("run_python"), nil, nil
			}
			return runInSandbox(ctx, env.runner, env.files, sandboxRequest{lang: dockersandbox.Python, code: args.Code, packages: args.Packages, systemPackages: args.SystemPackages, fileIDs: args.FileIDs, network: env.network, installOnly: effectiveInstallOnly("run_python", env.toolSettings, env.network)})
		})
	mcp.AddTool(server, &mcp.Tool{Name: "run_go", Description: goDesc},
		func(ctx context.Context, req *mcp.CallToolRequest, args runArgsWithSystemPackages) (*mcp.CallToolResult, any, error) {
			if toolDisabled("run_go", env.toolSettings) {
				return toolDisabledResult("run_go"), nil, nil
			}
			return runInSandbox(ctx, env.runner, env.files, sandboxRequest{lang: dockersandbox.Go, code: args.Code, packages: args.Packages, systemPackages: args.SystemPackages, fileIDs: args.FileIDs, network: env.network, installOnly: effectiveInstallOnly("run_go", env.toolSettings, env.network)})
		})
}

func registerToolsWithPackages(server *mcp.Server, env toolEnv, pythonDesc, goDesc string) {
	mcp.AddTool(server, &mcp.Tool{Name: "run_python", Description: pythonDesc},
		func(ctx context.Context, req *mcp.CallToolRequest, args runArgsWithPackages) (*mcp.CallToolResult, any, error) {
			if toolDisabled("run_python", env.toolSettings) {
				return toolDisabledResult("run_python"), nil, nil
			}
			return runInSandbox(ctx, env.runner, env.files, sandboxRequest{lang: dockersandbox.Python, code: args.Code, packages: args.Packages, systemPackages: nil, fileIDs: args.FileIDs, network: env.network, installOnly: effectiveInstallOnly("run_python", env.toolSettings, env.network)})
		})
	mcp.AddTool(server, &mcp.Tool{Name: "run_go", Description: goDesc},
		func(ctx context.Context, req *mcp.CallToolRequest, args runArgsWithPackages) (*mcp.CallToolResult, any, error) {
			if toolDisabled("run_go", env.toolSettings) {
				return toolDisabledResult("run_go"), nil, nil
			}
			return runInSandbox(ctx, env.runner, env.files, sandboxRequest{lang: dockersandbox.Go, code: args.Code, packages: args.Packages, systemPackages: nil, fileIDs: args.FileIDs, network: env.network, installOnly: effectiveInstallOnly("run_go", env.toolSettings, env.network)})
		})
}

func registerToolsPlain(server *mcp.Server, env toolEnv, pythonDesc, goDesc string) {
	mcp.AddTool(server, &mcp.Tool{Name: "run_python", Description: pythonDesc},
		func(ctx context.Context, req *mcp.CallToolRequest, args runArgs) (*mcp.CallToolResult, any, error) {
			if toolDisabled("run_python", env.toolSettings) {
				return toolDisabledResult("run_python"), nil, nil
			}
			return runInSandbox(ctx, env.runner, env.files, sandboxRequest{lang: dockersandbox.Python, code: args.Code, packages: nil, systemPackages: nil, fileIDs: args.FileIDs, network: env.network, installOnly: effectiveInstallOnly("run_python", env.toolSettings, env.network)})
		})
	mcp.AddTool(server, &mcp.Tool{Name: "run_go", Description: goDesc},
		func(ctx context.Context, req *mcp.CallToolRequest, args runArgs) (*mcp.CallToolResult, any, error) {
			if toolDisabled("run_go", env.toolSettings) {
				return toolDisabledResult("run_go"), nil, nil
			}
			return runInSandbox(ctx, env.runner, env.files, sandboxRequest{lang: dockersandbox.Go, code: args.Code, packages: nil, systemPackages: nil, fileIDs: args.FileIDs, network: env.network, installOnly: effectiveInstallOnly("run_go", env.toolSettings, env.network)})
		})
}

// sandboxRequest bundles everything runInSandbox needs about one call, so
// the shared body takes one request value instead of a long parameter list.
type sandboxRequest struct {
	lang           dockersandbox.Language
	code           string
	packages       []string
	systemPackages []string
	fileIDs        []string
	network        bool
	// installOnly confines the network to package installs (see dockersandbox.RunOptions.InstallOnlyNetwork).
	installOnly bool
}

// runInSandbox is the shared body behind both tools -- only the language
// differs. IsError is reserved for a genuine infrastructure failure; the
// sandboxed code exiting non-zero or timing out is ordinary information
// the model should see, not a tool-call failure.
func runInSandbox(ctx context.Context, runner *dockersandbox.Runner, files *filesClient, req sandboxRequest) (*mcp.CallToolResult, any, error) {
	inputFiles, err := resolveFiles(ctx, files, req.fileIDs)
	if err != nil {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil, nil
	}
	res, err := runner.Run(ctx, dockersandbox.RunOptions{Language: req.lang, Code: req.code, Packages: req.packages, SystemPackages: req.systemPackages, Network: req.network, InstallOnlyNetwork: req.installOnly, Files: inputFiles})
	if err != nil {
		return &mcp.CallToolResult{
			IsError: true,
			Content: []mcp.Content{&mcp.TextContent{Text: "sandbox infrastructure error: " + err.Error()}},
		}, nil, nil
	}
	out, err := json.Marshal(runResult{
		ExitCode: res.ExitCode, TimedOut: res.TimedOut,
		Stdout: res.Stdout, Stderr: res.Stderr,
	})
	if err != nil {
		// json.Marshal on this plain struct cannot actually fail -- handled
		// anyway rather than silently swallowed.
		return &mcp.CallToolResult{
			IsError: true,
			Content: []mcp.Content{&mcp.TextContent{Text: "encoding sandbox result: " + err.Error()}},
		}, nil, nil
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(out)}}}, nil, nil
}

// resolveFiles fetches each requested file id and returns them keyed by
// their real filename, ready for dockersandbox.RunOptions.Files. Returns
// nil, nil for an empty fileIDs (the common case) without touching files
// at all -- files itself may also be nil (only main() constructs a real
// one), matching every other nil-safe optional dependency in this repo.
func resolveFiles(ctx context.Context, files *filesClient, fileIDs []string) (map[string][]byte, error) {
	if len(fileIDs) == 0 {
		return nil, nil
	}
	if files == nil || files.token == "" {
		return nil, errNoToken
	}
	out := make(map[string][]byte, len(fileIDs))
	for _, id := range fileIDs {
		name, data, err := files.fetch(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("fetching file_id %q: %w", id, err)
		}
		out[name] = data
	}
	return out, nil
}

// errNoToken mirrors cmd/mcp-files' own -- no signed-in role=user session
// this turn means file_ids can't be resolved, a clear message rather than
// a confusing 401 from the HTTP call.
var errNoToken = fmt.Errorf("no signed-in user for this chat turn -- file_ids is only available when a regular user account is signed in")

// filesClient is a thin, read-only HTTP client for search-server's GET
// /account/api/files/{id} -- the same authenticated call cmd/mcp-files'
// read_file makes (see this package's own doc comment for
// why this isn't a shared package with that one: a small, independently
// readable duplicate of a ~15-line helper, not worth the coupling).
type filesClient struct {
	baseURL string
	token   string
	http    *http.Client
}

// fetch returns one file's real filename (from its Content-Disposition
// header) and raw bytes, capped at maxSandboxInputFileBytes.
func (c *filesClient) fetch(ctx context.Context, fileID string) (filename string, data []byte, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/account/api/files/"+fileID, nil)
	if err != nil {
		return "", nil, fmt.Errorf("building request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return "", nil, fmt.Errorf("calling search-server: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSandboxInputFileBytes+1))
	if err != nil {
		return "", nil, fmt.Errorf("reading response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("server returned %d: %s", resp.StatusCode, body)
	}
	if len(body) > maxSandboxInputFileBytes {
		return "", nil, fmt.Errorf("file too large (over %d bytes)", maxSandboxInputFileBytes)
	}
	name := fileID
	if _, params, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition")); err == nil && params["filename"] != "" {
		name = params["filename"]
	}
	return name, body, nil
}

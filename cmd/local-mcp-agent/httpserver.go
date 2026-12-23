package main

import (
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// bearerPrefix is the required Authorization header scheme, RFC 6750.
const bearerPrefix = "Bearer "

// NewMux builds the HTTP handler for this binary: the MCP Streamable HTTP
// endpoint at "/" guarded by requireBearer(token), and an unauthenticated
// "/healthz" liveness check -- the same split as packaging/gpu-control's
// own HTTP API (every route but /healthz requires its token).
func NewMux(token string, mcpHandler http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.Handle("/", requireBearer(token, mcpHandler))
	return mux
}

// requireBearer wraps next, rejecting any request whose Authorization
// header doesn't carry a matching bearer token (constant-time compared via
// CheckToken) with 401 Unauthorized.
func requireBearer(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		candidate, ok := strings.CutPrefix(auth, bearerPrefix)
		if !ok || !CheckToken(token, candidate) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="local-mcp-agent"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// newStreamableHandler is a thin wrapper around mcp.NewStreamableHTTPHandler
// so main can pass a single, already-built *mcp.Server -- getServer always
// returns the same instance since this binary serves exactly one
// configuration for its whole lifetime (no per-request server lookup).
func newStreamableHandler(server *mcp.Server) http.Handler {
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
}

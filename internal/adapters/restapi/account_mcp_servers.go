package restapi

import (
	"net/http"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

const (
	accountMCPServersFeatureName = "mcp servers"
	accountMCPServerNotFound     = "mcp server not found"
)

// normalizedMCPServerKind defaults a blank request Kind to
// domain.MCPServerKindDirect -- shared by both handleAccountMCPServers and
// handleAdminMCPServers; validateUserMCPServerRequest/validateMCPServerRequest
// have already rejected anything else, so a caller past either check may
// rely on the result being exactly one of the two known values.
func normalizedMCPServerKind(req mcpServerRequest) string {
	if req.Kind == "" {
		return domain.MCPServerKindDirect
	}
	return req.Kind
}

// validateUserMCPServerRequest is validateMCPServerRequest's self-service
// counterpart -- a regular user may only configure "http" transport, never
// "stdio" (real local command execution, admin-only -- see
// ports.UserMCPServerStore). Reuses admin.go's request/response types as-is.
// Kind splits the base_url rule in two: a "direct" (default, blank Kind)
// row needs one, an owner-typed endpoint reached as-is; a "relay" row must
// NOT carry one from the client at all -- it's computed server-side from
// the row's own ID once created (see handleAccountMCPServers) and is
// never client-editable again (handleAccountUpdateMCPServer enforces that
// by simply never reading req.BaseURL for an existing relay row).
func validateUserMCPServerRequest(w http.ResponseWriter, req mcpServerRequest) bool {
	if req.Name == "" {
		http.Error(w, "name must not be empty", http.StatusBadRequest)
		return false
	}
	if req.Transport != "http" {
		http.Error(w, `transport must be "http"`, http.StatusBadRequest)
		return false
	}
	switch req.Kind {
	case "", domain.MCPServerKindDirect:
		if req.BaseURL == "" {
			http.Error(w, "base_url must not be empty", http.StatusBadRequest)
			return false
		}
	case domain.MCPServerKindRelay:
		if req.BaseURL != "" {
			http.Error(w, `base_url must not be set for a "relay" server -- it is computed automatically`, http.StatusBadRequest)
			return false
		}
	default:
		http.Error(w, `kind must be "direct" or "relay"`, http.StatusBadRequest)
		return false
	}
	return true
}

// relayBaseURLFor computes the BaseURL a newly-created Kind="relay" row
// gets automatically: https://<host>/mcp-relay/<id>, scheme/host taken
// from the very request that created it. nginx forwards both the
// original Host and X-Forwarded-Proto to search-server (see
// packaging/nginx/searchengine.conf), so this is the real public URL
// behind the actual deployed proxy, not just whatever a bare dev run
// happens to bind -- same reasoning as isHTTPS. The user never types this
// URL themselves; see validateUserMCPServerRequest.
func relayBaseURLFor(r *http.Request, id string) string {
	scheme := "http"
	if isHTTPS(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host + "/mcp-relay/" + id
}

// msgRelayAPIKeyRequired is returned when a Kind="relay" row would end up
// with no APIKey at all: mcpclient only attaches an Authorization header
// when APIKey is non-empty (see mcpclient.connect), and the mcp-relay HTTP
// handlers authenticate every request against this exact value -- an empty
// key would mean "no auth", which would break the relay entirely rather
// than just being a looser setting, so it's rejected instead of silently
// accepted.
const msgRelayAPIKeyRequired = `api_key must not be empty for a "relay" server`

// handleAccountMCPServers lists (GET) or creates (POST) the calling
// session's own MCP servers -- no ID in the URL, scoped to userID, same
// discipline as handleAccount. Mirrors handleAdminMCPServers' shape.
func (h *Handler) handleAccountMCPServers(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, h.userMCPServers != nil, accountMCPServersFeatureName) {
		return
	}
	_, userID, ok := h.sessionRoleFor(r)
	if !ok || userID == "" {
		http.Error(w, authRequiredMsg, http.StatusUnauthorized)
		return
	}
	switch r.Method {
	case http.MethodGet:
		servers, err := h.userMCPServers.ListUserMCPServers(r.Context(), userID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, mapSlice(servers, toMCPServerResponse))
	case http.MethodPost:
		h.handleAccountCreateMCPServer(w, r, userID)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleAccountCreateMCPServer is handleAccountMCPServers' POST branch,
// split out to keep that function's own cognitive complexity (go:S3776)
// down.
func (h *Handler) handleAccountCreateMCPServer(w http.ResponseWriter, r *http.Request, userID string) {
	req, ok := decodeJSON[mcpServerRequest](w, r)
	if !ok {
		return
	}
	if !validateUserMCPServerRequest(w, req) {
		return
	}
	kind := normalizedMCPServerKind(req)
	if kind == domain.MCPServerKindRelay && req.APIKey == "" {
		http.Error(w, msgRelayAPIKeyRequired, http.StatusBadRequest)
		return
	}
	existing, err := h.userMCPServers.ListUserMCPServers(r.Context(), userID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// A "relay" row's ID is a random opaque token, never the name-derived
	// slug every other row uses -- domain.NewMCPServerID only dedupes
	// within THIS owner's rows, but the ID also becomes a path segment
	// reachable with no userID at all (GetUserMCPServerByID, the
	// mcp-relay HTTP endpoints), so it must not collide across owners
	// either; see that port method's own doc comment.
	id := domain.NewMCPServerID(req.Name, existingIDSet(existing, func(s domain.MCPServer) string { return s.ID }))
	if kind == domain.MCPServerKindRelay {
		id = randomToken()
	}
	s := domain.MCPServer{
		ID: id, Name: req.Name,
		Transport: "http", BaseURL: req.BaseURL,
		APIKey: h.encryptAPIKey(req.APIKey), Enabled: req.Enabled,
		Prompt: req.Prompt, WebGated: req.WebGated,
		RequireApproval: req.RequireApproval, Kind: kind,
	}
	if kind == domain.MCPServerKindRelay {
		// BaseURL is computed, never taken from the client -- see
		// relayBaseURLFor and validateUserMCPServerRequest.
		s.BaseURL = relayBaseURLFor(r, s.ID)
	}
	if err := h.userMCPServers.CreateUserMCPServer(r.Context(), userID, s); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, toMCPServerResponse(s))
}

// handleAccountGetMCPServer returns one of the caller's own servers by ID.
// ports.UserMCPServerStore has no single-row get, so this scans
// ListUserMCPServers, same as handleAdminGetMCPServer.
func (h *Handler) handleAccountGetMCPServer(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, h.userMCPServers != nil, accountMCPServersFeatureName) {
		return
	}
	_, userID, ok := h.sessionRoleFor(r)
	if !ok || userID == "" {
		http.Error(w, authRequiredMsg, http.StatusUnauthorized)
		return
	}
	servers, err := h.userMCPServers.ListUserMCPServers(r.Context(), userID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	id := r.PathValue("id")
	for _, s := range servers {
		if s.ID == id {
			writeJSON(w, http.StatusOK, toMCPServerResponse(s))
			return
		}
	}
	http.Error(w, accountMCPServerNotFound, http.StatusNotFound)
}

// handleAccountUpdateMCPServer replaces the caller's own server's editable
// fields. APIKey is the one exception to "PATCH is a full replace" (see
// embeddingEndpointRequest.ClearAPIKey). ID and Transport are never editable.
func (h *Handler) handleAccountUpdateMCPServer(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, h.userMCPServers != nil, accountMCPServersFeatureName) {
		return
	}
	_, userID, ok := h.sessionRoleFor(r)
	if !ok || userID == "" {
		http.Error(w, authRequiredMsg, http.StatusUnauthorized)
		return
	}
	req, ok := decodeJSON[mcpServerRequest](w, r)
	if !ok {
		return
	}
	if !validateUserMCPServerRequest(w, req) {
		return
	}
	id := r.PathValue("id")
	servers, err := h.userMCPServers.ListUserMCPServers(r.Context(), userID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	var existing domain.MCPServer
	found := false
	for _, s := range servers {
		if s.ID == id {
			existing = s
			found = true
			break
		}
	}
	if !found {
		http.Error(w, accountMCPServerNotFound, http.StatusNotFound)
		return
	}
	apiKey := h.resolveUpdatedAPIKey(existing.APIKey, req.APIKey, req.ClearAPIKey)
	// Kind/BaseURL are never editable once set, same treatment as ID/
	// Transport above -- req.Kind/req.BaseURL are validated (so a client
	// can't smuggle a mismatched pair past validateUserMCPServerRequest)
	// but never actually applied here; a relay row keeps its own
	// server-computed BaseURL regardless of what the request sent.
	kind := existing.EffectiveKind()
	baseURL := req.BaseURL
	if kind == domain.MCPServerKindRelay {
		baseURL = existing.BaseURL
	}
	s := domain.MCPServer{
		ID: id, Name: req.Name, Transport: "http", BaseURL: baseURL,
		APIKey: apiKey, Enabled: req.Enabled,
		Prompt: req.Prompt, WebGated: req.WebGated,
		RequireApproval: req.RequireApproval, Kind: kind,
	}
	if kind == domain.MCPServerKindRelay && s.APIKey == "" {
		http.Error(w, msgRelayAPIKeyRequired, http.StatusBadRequest)
		return
	}
	err = h.userMCPServers.UpdateUserMCPServer(r.Context(), userID, s)
	respondOrNotFound(w, err, ports.ErrUserMCPServerNotFound, accountMCPServerNotFound, toMCPServerResponse(s))
}

func (h *Handler) handleAccountDeleteMCPServer(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, h.userMCPServers != nil, accountMCPServersFeatureName) {
		return
	}
	_, userID, ok := h.sessionRoleFor(r)
	if !ok || userID == "" {
		http.Error(w, authRequiredMsg, http.StatusUnauthorized)
		return
	}
	err := h.userMCPServers.DeleteUserMCPServer(r.Context(), userID, r.PathValue("id"))
	respondOrNotFound(w, err, ports.ErrUserMCPServerNotFound, accountMCPServerNotFound, map[string]bool{"ok": true})
}

func (h *Handler) handleAccountMCPServersPage(w http.ResponseWriter, r *http.Request) {
	serveStatic(w, r, "text/html; charset=utf-8", accountMCPServersHTML)
}

func (h *Handler) handleAccountMCPServersJS(w http.ResponseWriter, r *http.Request) {
	serveStatic(w, r, "text/javascript; charset=utf-8", accountMCPServersJS)
}

func (h *Handler) handleAccountMCPServerPage(w http.ResponseWriter, r *http.Request) {
	serveStatic(w, r, "text/html; charset=utf-8", accountMCPServerHTML)
}

func (h *Handler) handleAccountMCPServerJS(w http.ResponseWriter, r *http.Request) {
	serveStatic(w, r, "text/javascript; charset=utf-8", accountMCPServerJS)
}

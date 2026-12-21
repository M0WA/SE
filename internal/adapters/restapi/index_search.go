package restapi

import (
	"net/http"

	"searchengine/internal/ports"
)

// indexSearchMaxTopK caps top_k on the internal index-search route: the
// results go into a model's context, so a large page is never useful.
const indexSearchMaxTopK = 20

// handleIndexSearch backs cmd/mcp-index's "search" tool: the same hybrid search
// as GET /search over this instance's own crawled index, for a chat turn
// instead of a browser. Like /search/api/vision-similarity it is NOT wrapped
// in requireAuthAPI -- cmd/mcp-index calls it from the chat turn's spawned
// process with X-Internal-API-Key (CHAT_VISION_INTERNAL_API_KEY, which every
// spawned MCP process already receives), so it gates itself, and with no key
// configured every call is refused.
func (h *Handler) handleIndexSearch(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	if h.internalVisionAPIKey == "" || !requestHasSecretHeader(r, internalAPIKeyHeader, h.internalVisionAPIKey) {
		http.Error(w, authRequiredMsg, http.StatusUnauthorized)
		return
	}
	if !requireConfigured(w, h.search != nil, "index search") {
		return
	}
	query := r.URL.Query().Get("q")
	topK := intQueryParam(r, "top_k", h.opSettings.Get().DefaultTopK, true)
	if topK > indexSearchMaxTopK {
		topK = indexSearchMaxTopK
	}
	results, err := h.search.Search(r.Context(), query, ports.SearchQuery{TopK: topK, Sort: parseSortParam(r)})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, searchResponse{Query: query, Results: results})
}

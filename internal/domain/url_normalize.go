package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"strings"
)

// CanonicalizeURL normalizes rawURL into the string a document's identity
// is derived from: scheme/host lowercased, default port and fragment
// stripped, empty path. Query string untouched. stripWWW also strips a
// leading "www." (gated behind URLAliasWWWEnabled -- lossy, a judgment call).
func CanonicalizeURL(rawURL string, stripWWW bool) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return rawURL
	}

	u.Scheme = strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Host)
	if port := u.Port(); port != "" &&
		((u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443")) {
		host = host[:len(host)-len(port)-1]
	}
	if stripWWW {
		host = strings.TrimPrefix(host, "www.")
	}
	u.Host = host
	u.Fragment = ""
	if u.Path == "/" {
		u.Path = ""
	}
	return u.String()
}

// CanonicalizePath is CanonicalizeURL with the query string also dropped --
// the identity of a URL's path alone, regardless of which (or whether any)
// query parameters it carries. Used for PathKey, below.
func CanonicalizePath(rawURL string, stripWWW bool) string {
	u, err := url.Parse(CanonicalizeURL(rawURL, stripWWW))
	if err != nil {
		return rawURL
	}
	u.RawQuery = ""
	return u.String()
}

// PathKey derives a stable key for a URL's path alone (see
// CanonicalizePath), independent of query string -- used by
// PrioritizeUnindexed to tell a wholly new path from a new query string on
// an already-indexed path. "path-" prefix keeps it visibly distinct from a
// documentID's "doc-" one in logs/debugging, even though both are 8-byte
// sha256 hex digests and neither format is parsed back.
func PathKey(rawURL string, stripWWW bool) string {
	sum := sha256.Sum256([]byte(CanonicalizePath(rawURL, stripWWW)))
	return "path-" + hex.EncodeToString(sum[:8])
}

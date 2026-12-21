package domain

import (
	"regexp"
	"strings"
)

// The optional leading [+-] lets a sign attach to a quoted phrase as one
// token (`-"exact phrase"`), instead of splitting it in two.
var queryTokenRe = regexp.MustCompile(`[+-]?"[^"]*"|\S+`)

// quoteReplacer turns typographic quotes (iOS/macOS smart quotes, German
// and French quotation marks) into the ASCII quote the phrase syntax needs.
var quoteReplacer = strings.NewReplacer("\u201c", `"`, "\u201d", `"`, "\u201e", `"`, "\u201f", `"`, "\u00ab", `"`, "\u00bb", `"`)

// sitePrefix is the "site:" operator prefix, matched case-insensitively
// (e.g. "Site:Example.com" is equivalent to "site:example.com").
const sitePrefix = "site:"

// ParsedQuery is a search query broken into structural pieces: optional
// ranking terms, required (+word) and excluded (-word) terms, required/
// excluded quoted phrases, and site:/-site: host filters.
type ParsedQuery struct {
	Optional []string
	Required []string
	// ExcludedGroups holds one sub-word group per "-word" token that
	// tokenized into multiple words (e.g. "-well-known"). A document is
	// excluded only if ALL of a group's words are present (AND within the
	// group, OR across groups), so one hyphenated token can't veto a
	// document over just one sub-word. Plain single-word exclusions are
	// singleton groups.
	ExcludedGroups  [][]string
	Phrases         []string
	ExcludedPhrases []string
	Sites           []string
	ExcludedSites   []string
}

// ParseQuery splits a raw query string into its structural pieces. Must run
// before Tokenize, which would strip the +/-/"/site: syntax this depends on.
//
// The query is first run through NormalizeText (NFKC + lowercase), so
// fullwidth operators (＋ － ＂), the ideographic space and compatibility
// characters behave like their ASCII forms, and typographic quotes open and
// close phrases. Phrases are normalized the same way document text is in
// MatchesTokens, so a phrase matches literally -- which is also what makes
// a spaceless CJK phrase work.
func ParseQuery(raw string) ParsedQuery {
	var parsed ParsedQuery
	raw = quoteReplacer.Replace(NormalizeText(raw))
	for _, tok := range queryTokenRe.FindAllString(raw, -1) {
		var sign byte
		body := tok
		if len(tok) > 0 && (tok[0] == '+' || tok[0] == '-') {
			sign = tok[0]
			body = tok[1:]
		}
		switch {
		case len(body) >= 2 && strings.HasPrefix(body, `"`) && strings.HasSuffix(body, `"`):
			phrase := strings.TrimSpace(body[1 : len(body)-1])
			if phrase != "" {
				if sign == '-' {
					parsed.ExcludedPhrases = append(parsed.ExcludedPhrases, phrase)
				} else {
					parsed.Phrases = append(parsed.Phrases, phrase)
				}
			}
		case len(body) >= len(sitePrefix) && strings.EqualFold(body[:len(sitePrefix)], sitePrefix):
			site := strings.ToLower(strings.TrimSpace(body[len(sitePrefix):]))
			if site != "" {
				if sign == '-' {
					parsed.ExcludedSites = append(parsed.ExcludedSites, site)
				} else {
					parsed.Sites = append(parsed.Sites, site)
				}
			}
		case sign == '+' && len(body) > 0:
			parsed.Required = append(parsed.Required, Tokenize(body)...)
		case sign == '-' && len(body) > 0:
			if group := Tokenize(body); len(group) > 0 {
				parsed.ExcludedGroups = append(parsed.ExcludedGroups, group)
			}
		default:
			parsed.Optional = append(parsed.Optional, Tokenize(tok)...)
		}
	}
	return parsed
}

// AllTerms returns every word across optional, required, and phrase terms,
// deduplicated, for BM25 postings lookups and the semantic query embedding.
// Excluded terms are never included.
func (q ParsedQuery) AllTerms() []string {
	seen := make(map[string]bool)
	var out []string
	add := func(words []string) {
		for _, w := range words {
			if !seen[w] {
				seen[w] = true
				out = append(out, w)
			}
		}
	}
	add(q.Optional)
	add(q.Required)
	for _, phrase := range q.Phrases {
		add(Tokenize(phrase))
	}
	return out
}

// Empty reports whether the query has no usable terms at all.
func (q ParsedQuery) Empty() bool {
	return len(q.AllTerms()) == 0
}

// HasConstraints reports whether this query needs per-document filtering
// beyond ordinary relevance ranking.
func (q ParsedQuery) HasConstraints() bool {
	return len(q.Required) > 0 || len(q.ExcludedGroups) > 0 || len(q.Phrases) > 0 ||
		len(q.ExcludedPhrases) > 0 || len(q.Sites) > 0 || len(q.ExcludedSites) > 0
}

// SiteAllowed reports whether doc's host satisfies this query's site:
// filter(s). -site:host always wins over a positive filter. Matches an
// exact host or any subdomain. No filters allows every host.
func (q ParsedQuery) SiteAllowed(doc Document) bool {
	host := HostOf(doc.URL)
	for _, site := range q.ExcludedSites {
		if host == site || strings.HasSuffix(host, "."+site) {
			return false
		}
	}
	if len(q.Sites) == 0 {
		return true
	}
	for _, site := range q.Sites {
		if host == site || strings.HasSuffix(host, "."+site) {
			return true
		}
	}
	return false
}

// Matches reports whether title/text satisfy this query's required/excluded
// words and phrases -- a wrapper around MatchesTokens for callers without
// pre-tokenized text.
func (q ParsedQuery) Matches(title, text string) bool {
	if !q.HasConstraints() {
		return true
	}
	var tokens map[string]bool
	if len(q.Required) > 0 || len(q.ExcludedGroups) > 0 {
		tokens = TokenSet(title, text)
	}
	return q.MatchesTokens(tokens, title, text)
}

// MatchesTokens is Matches' counterpart for a caller that already
// tokenized title+text; pass nil tokens for a phrase-only query. Phrase
// checks are a literal substring match on NormalizeText'd text (so
// case-insensitive, and equal under NFKC).
func (q ParsedQuery) MatchesTokens(tokens map[string]bool, title, text string) bool {
	if !q.HasConstraints() {
		return true
	}

	if len(q.Required) > 0 {
		for _, req := range q.Required {
			if !tokens[req] {
				return false
			}
		}
	}
	for _, group := range q.ExcludedGroups {
		allPresent := true
		for _, w := range group {
			if !tokens[w] {
				allPresent = false
				break
			}
		}
		if allPresent {
			return false
		}
	}

	if len(q.Phrases) > 0 || len(q.ExcludedPhrases) > 0 {
		haystack := NormalizeText(title + " " + text)
		for _, phrase := range q.Phrases {
			if !strings.Contains(haystack, phrase) {
				return false
			}
		}
		for _, phrase := range q.ExcludedPhrases {
			if strings.Contains(haystack, phrase) {
				return false
			}
		}
	}
	return true
}

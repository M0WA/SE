package domain

import (
	"html"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// Snippet extracts a text window around the first match and highlights it.
// phrases take priority over terms for centering/highlighting so nothing
// double-wraps. The window is cut on character boundaries, so the result is
// valid UTF-8 for CJK, Cyrillic and umlaut text alike. text is untrusted, so
// every piece outside the <mark> tags is HTML-escaped (see highlightWindow).
// Overlapping or adjacent matches are merged into one <mark> span.
func Snippet(text string, phrases, terms []string, maxLen int) string {
	// Compiled once per call and reused across every use below, avoiding
	// recompiling the same pattern up to four times over.
	phraseFinders := compileFinders(phrases)
	termFinders := compileFinders(terms)

	pos := indexOfEarliest(text, phraseFinders)
	if pos == -1 {
		pos = indexOfEarliest(text, termFinders)
	}
	if pos == -1 {
		if len(text) <= maxLen {
			return html.EscapeString(text)
		}
		return html.EscapeString(text[:runeBoundaryBefore(text, maxLen)]) + "…"
	}

	start := pos - 60
	if start < 0 {
		start = 0
	}
	// Step the window start forward to the next character boundary; the
	// end is stepped backward below. pos itself is a boundary, so start
	// never passes it.
	for start < pos && !utf8.RuneStart(text[start]) {
		start++
	}
	end := start + maxLen
	if end >= len(text) {
		end = len(text)
	} else {
		end = runeBoundaryBefore(text, end)
	}
	snippet := highlightWindow(text[start:end], append(append([]*regexp.Regexp{}, phraseFinders...), termFinders...))
	if start > 0 {
		snippet = "… " + snippet
	}
	if end < len(text) {
		snippet += " …"
	}
	return snippet
}

// runeBoundaryBefore returns the largest index <= i at which s starts a
// character, so s[:result] never ends in the middle of a multibyte
// sequence. i must be < len(s).
func runeBoundaryBefore(s string, i int) int {
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return i
}

// caseInsensitiveFinder compiles word into a case-insensitive regexp whose
// match offsets are always valid within the original string -- unlike
// searching a separately lowercased copy, which breaks when
// strings.ToLower changes byte length (e.g. Turkish İ, German ẞ),
// misaligning offsets and causing out-of-range slicing. Root cause of a
// real "slice bounds out of range" crash on ordinary crawled content.
// Returns nil for an empty or uncompilable word.
func caseInsensitiveFinder(word string) *regexp.Regexp {
	if word == "" {
		return nil
	}
	re, err := regexp.Compile(`(?i)` + regexp.QuoteMeta(word))
	if err != nil {
		return nil
	}
	return re
}

// compileFinders compiles every word via caseInsensitiveFinder, dropping any
// that return nil (empty or uncompilable) so callers never need to nil-check
// individual entries.
func compileFinders(words []string) []*regexp.Regexp {
	finders := make([]*regexp.Regexp, 0, len(words))
	for _, w := range words {
		if re := caseInsensitiveFinder(w); re != nil {
			finders = append(finders, re)
		}
	}
	return finders
}

// indexOfEarliest returns the lowest byte offset at which any of finders
// matches text, or -1 if none of them match at all.
func indexOfEarliest(text string, finders []*regexp.Regexp) int {
	pos := -1
	for _, re := range finders {
		if loc := re.FindStringIndex(text); loc != nil && (pos == -1 || loc[0] < pos) {
			pos = loc[0]
		}
	}
	return pos
}

// highlightWindow HTML-escapes window and wraps every match of any finder in
// <mark>. Matching runs on the raw (unescaped) window and each piece is
// escaped on its own, so a term like "amp" can never split an entity such as
// "&amp;" and "AT&T" highlights; everything outside the mark tags is always
// escaped, which keeps the result safe to render as innerHTML.
//
// Overlapping or touching matches are merged into one <mark> span: a CJK or
// Thai query is searched as several overlapping bigrams, and marking them one
// by one left part of the matched run (e.g. the final character of 普通话,
// matched as 普通 and 通话) unmarked.
func highlightWindow(window string, finders []*regexp.Regexp) string {
	var spans [][2]int
	for _, re := range finders {
		for _, m := range re.FindAllStringIndex(window, -1) {
			spans = append(spans, [2]int{m[0], m[1]})
		}
	}
	if len(spans) == 0 {
		return html.EscapeString(window)
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i][0] < spans[j][0] })
	merged := spans[:1]
	for _, sp := range spans[1:] {
		if last := &merged[len(merged)-1]; sp[0] <= last[1] {
			if sp[1] > last[1] {
				last[1] = sp[1]
			}
			continue
		}
		merged = append(merged, sp)
	}
	var b strings.Builder
	prev := 0
	for _, sp := range merged {
		b.WriteString(html.EscapeString(window[prev:sp[0]]))
		b.WriteString("<mark>")
		b.WriteString(html.EscapeString(window[sp[0]:sp[1]]))
		b.WriteString("</mark>")
		prev = sp[1]
	}
	b.WriteString(html.EscapeString(window[prev:]))
	return b.String()
}

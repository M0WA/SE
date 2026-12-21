package domain

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// cutAtRuneBoundary returns s[:maxBytes], moved back to the start of a
// character so a multibyte character (CJK, umlauts, emoji) is never split
// into invalid UTF-8. The caller guarantees maxBytes < len(s).
func cutAtRuneBoundary(s string, maxBytes int) string {
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}

// TruncateWithNote caps s at max bytes, appending a note naming the
// original length (cut on a character boundary, so valid UTF-8 stays valid) -- so truncated, unbounded text (a hook's stdout, a
// tool result fed to a chat model) never looks complete when it isn't.
func TruncateWithNote(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	return cutAtRuneBoundary(s, maxBytes) + fmt.Sprintf("... [truncated, %d bytes total]", len(s))
}

// TruncateWithEllipsis caps s at max bytes, appending plain "..." -- used by
// HTTP-client adapters bounding a non-2xx response body in an error
// message. Kept distinct from TruncateWithNote to preserve their exact,
// pre-existing error text.
func TruncateWithEllipsis(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	return cutAtRuneBoundary(s, maxBytes) + "..."
}

// RedactSecret replaces every occurrence of secret in s with "[REDACTED]"
// (no-op if secret is empty) -- keeps an API key out of error text that
// could end up persisted or shown in an admin page.
func RedactSecret(s, secret string) string {
	if secret == "" {
		return s
	}
	return strings.ReplaceAll(s, secret, "[REDACTED]")
}

// ApproxCharsPerToken estimates token count from character count when no
// real tokenizer is available. Deliberately lower than English's ~4
// chars/token, so it errs toward overestimating rather than overflowing a
// token budget.
const ApproxCharsPerToken = 3

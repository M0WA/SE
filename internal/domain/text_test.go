package domain_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"searchengine/internal/domain"
)

func TestTruncateWithNote_ShortStringReturnedAsIs(t *testing.T) {
	if got := domain.TruncateWithNote("short", 10); got != "short" {
		t.Errorf("expected unchanged string, got %q", got)
	}
}

func TestTruncateWithNote_LongStringCappedWithByteCountNote(t *testing.T) {
	s := strings.Repeat("x", 20)
	got := domain.TruncateWithNote(s, 10)
	want := strings.Repeat("x", 10) + "... [truncated, 20 bytes total]"
	if got != want {
		t.Errorf("expected %q, got %q", want, got)
	}
}

func TestTruncateWithEllipsis_ShortStringReturnedAsIs(t *testing.T) {
	if got := domain.TruncateWithEllipsis("short", 10); got != "short" {
		t.Errorf("expected unchanged string, got %q", got)
	}
}

func TestTruncateWithEllipsis_LongStringCappedWithEllipsis(t *testing.T) {
	s := strings.Repeat("x", 20)
	got := domain.TruncateWithEllipsis(s, 10)
	want := strings.Repeat("x", 10) + "..."
	if got != want {
		t.Errorf("expected %q, got %q", want, got)
	}
}

func TestRedactSecret_ReplacesEveryOccurrence(t *testing.T) {
	got := domain.RedactSecret("key=sk-abc123 and again sk-abc123", "sk-abc123")
	want := "key=[REDACTED] and again [REDACTED]"
	if got != want {
		t.Errorf("expected %q, got %q", want, got)
	}
}

func TestRedactSecret_EmptySecretIsANoop(t *testing.T) {
	if got := domain.RedactSecret("nothing to redact here", ""); got != "nothing to redact here" {
		t.Errorf("expected unchanged string, got %q", got)
	}
}

func TestTruncate_NeverSplitsAMultibyteCharacter(t *testing.T) {
	s := "ab" + strings.Repeat("字", 10) // 2 + 30 bytes
	for n := 0; n < len(s); n++ {
		for name, got := range map[string]string{
			"note":     domain.TruncateWithNote(s, n),
			"ellipsis": domain.TruncateWithEllipsis(s, n),
		} {
			if !utf8.ValidString(got) {
				t.Fatalf("%s n=%d produced invalid UTF-8: %q", name, n, got)
			}
		}
	}
	if got := domain.TruncateWithEllipsis(s, 4); got != "ab..." {
		t.Errorf("cut inside the first CJK char must back up to its start, got %q", got)
	}
}

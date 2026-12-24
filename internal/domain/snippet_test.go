package domain_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"searchengine/internal/domain"
)

func TestSnippet_HighlightsAndTruncates(t *testing.T) {
	text := strings.Repeat("Lorem ipsum dolor sitzt amet. ", 20) + "Katzen sind toll." + strings.Repeat(" filler", 20)
	snippet := domain.Snippet(text, nil, []string{"katzen"}, 100)
	if !strings.Contains(snippet, "<mark>") {
		t.Errorf("expected highlighted term in snippet, got: %s", snippet)
	}
}

func TestSnippet_NoMatchLongTextTruncates(t *testing.T) {
	text := strings.Repeat("x", 500)
	snippet := domain.Snippet(text, nil, []string{"nichtvorhanden"}, 50)
	if !strings.HasSuffix(snippet, "…") {
		t.Errorf("expected truncated snippet with ellipsis, got: %s", snippet)
	}
}

func TestSnippet_ShortTextNoMatchReturnsAsIs(t *testing.T) {
	text := "kurz"
	if got := domain.Snippet(text, nil, []string{"nichtvorhanden"}, 50); got != text {
		t.Errorf("expected %q, got %q", text, got)
	}
}

func TestSnippet_MultipleTermsHighlighted(t *testing.T) {
	snippet := domain.Snippet("Katzen und Hunde spielen zusammen im Garten heute.", nil, []string{"katzen", "hunde"}, 200)
	if strings.Count(snippet, "<mark>") != 2 {
		t.Errorf("expected 2 highlights, got: %s", snippet)
	}
}

func TestSnippet_PhraseHighlightedAsOneSpan(t *testing.T) {
	text := "This document explains the raft consensus algorithm in detail for distributed systems."
	snippet := domain.Snippet(text, []string{"raft consensus algorithm"}, []string{"raft", "consensus", "algorithm"}, 200)
	if !strings.Contains(snippet, "<mark>raft consensus algorithm</mark>") {
		t.Errorf("expected phrase highlighted as one contiguous span, got: %s", snippet)
	}
	if strings.Contains(snippet, "<mark><mark>") {
		t.Errorf("expected no nested <mark> tags from the per-word pass, got: %s", snippet)
	}
}

func TestSnippet_PhraseTakesPriorityForWindowPlacement(t *testing.T) {
	text := "raft " + strings.Repeat("filler word here. ", 20) + "the raft consensus algorithm is described here."
	snippet := domain.Snippet(text, []string{"raft consensus algorithm"}, []string{"raft"}, 200)
	if !strings.Contains(snippet, "raft consensus algorithm") {
		t.Errorf("expected excerpt window centered on the phrase match, got: %s", snippet)
	}
}

func TestSnippet_TermOutsideAnyPhraseStillHighlighted(t *testing.T) {
	text := "The raft consensus algorithm is popular; so is the paxos algorithm."
	snippet := domain.Snippet(text, []string{"raft consensus algorithm"}, []string{"paxos"}, 200)
	if !strings.Contains(snippet, "<mark>paxos</mark>") {
		t.Errorf("expected term outside the phrase span to still be highlighted, got: %s", snippet)
	}
}

func TestSnippet_EscapesHTMLInMatchedWindow(t *testing.T) {
	text := `Great widgets <img src=x onerror=alert(1)> for sale, buy katzen today.`
	snippet := domain.Snippet(text, nil, []string{"katzen"}, 200)
	if strings.Contains(snippet, "<img") {
		t.Errorf("expected crawled markup to be escaped, got: %s", snippet)
	}
	if !strings.Contains(snippet, "&lt;img") {
		t.Errorf("expected escaped &lt;img in snippet, got: %s", snippet)
	}
	if !strings.Contains(snippet, "<mark>katzen</mark>") {
		t.Errorf("expected the real term still highlighted via a literal <mark> tag, got: %s", snippet)
	}
}

func TestSnippet_EscapesHTMLNoMatchShortText(t *testing.T) {
	text := `<script>alert(1)</script>`
	got := domain.Snippet(text, nil, []string{"nichtvorhanden"}, 200)
	if strings.Contains(got, "<script>") {
		t.Errorf("expected script tag escaped, got: %s", got)
	}
	if !strings.Contains(got, "&lt;script&gt;") {
		t.Errorf("expected &lt;script&gt; in output, got: %s", got)
	}
}

func TestSnippet_EscapesHTMLNoMatchLongTextTruncated(t *testing.T) {
	text := "<script>" + strings.Repeat("x", 500)
	got := domain.Snippet(text, nil, []string{"nichtvorhanden"}, 50)
	if strings.Contains(got, "<script>") {
		t.Errorf("expected script tag escaped in truncated output, got: %s", got)
	}
	if !strings.HasPrefix(got, "&lt;script&gt;") {
		t.Errorf("expected escaped prefix, got: %s", got)
	}
}

// TestSnippet_UnicodeCaseFoldingLengthChange_NoPanic is the regression test
// for a real crash on real crawled content: strings.ToLower can change a
// string's byte length for certain Unicode characters (the Turkish dotted
// capital İ, U+0130, lowercases to "i" + a combining dot above -- 2 bytes
// become 3), which used to break Snippet's byte-offset math (it searched a
// separately lowercased copy, then sliced the ORIGINAL string at the same
// offsets) with "slice bounds out of range". The fix matches
// case-insensitively directly against the original string instead, so no
// lowercased copy -- and no length mismatch -- ever exists. Repeats the
// length-changing character many times so the resulting byte-length drift
// would be large enough to run the original code past the end of the
// snippet window, the exact shape of the real crash.
func TestSnippet_UnicodeCaseFoldingLengthChange_NoPanic(t *testing.T) {
	text := strings.Repeat("İ", 100) + " Katzen sind toll." + strings.Repeat(" filler", 50)
	snippet := domain.Snippet(text, nil, []string{"katzen"}, 200)
	if !strings.Contains(snippet, "<mark>") {
		t.Errorf("expected the term still highlighted despite the preceding Unicode text, got: %s", snippet)
	}
}

func TestSnippet_WindowsAreValidUTF8(t *testing.T) {
	texts := map[string]string{
		"cjk":      strings.Repeat("东京大学是日本的大学。你好，世界", 30),
		"cyrillic": strings.Repeat("Привет мир, это длинный текст. ", 30),
		"german":   strings.Repeat("Größe Straße über Äpfel und Öl. ", 30),
		"emoji":    strings.Repeat("a😀b😀c ", 60),
	}
	terms := []string{"世界", "мир", "äpfel", "c", "nichtvorhanden"}
	for name, text := range texts {
		for _, maxLen := range []int{1, 2, 3, 5, 10, 61, 100, 200} {
			for _, term := range terms {
				got := domain.Snippet(text, nil, []string{term}, maxLen)
				if !utf8.ValidString(got) {
					t.Fatalf("%s maxLen=%d term=%q: invalid UTF-8 %q", name, maxLen, term, got)
				}
			}
		}
	}
}

func TestSnippet_AllStartOffsetsValidUTF8(t *testing.T) {
	// Put the match at every byte offset of a multibyte text so the
	// start-60 / start+maxLen cuts land inside every position of a
	// character at least once.
	for pad := 0; pad < 200; pad++ {
		text := strings.Repeat("字", pad/3) + strings.Repeat("a", pad%3) + "世界" + strings.Repeat("字", 80)
		got := domain.Snippet(text, nil, []string{"世界"}, 100)
		if !utf8.ValidString(got) {
			t.Fatalf("pad=%d invalid UTF-8 %q", pad, got)
		}
		if !strings.Contains(got, "<mark>世界</mark>") {
			t.Fatalf("pad=%d match not highlighted: %q", pad, got)
		}
	}
}

func TestSnippet_HighlightsCJKTermAndPhrase(t *testing.T) {
	text := "他每天都说普通话，而且说得很好。"
	got := domain.Snippet(text, []string{"普通话"}, []string{"普通", "通话"}, 200)
	if got != "他每天都说<mark>普通话</mark>，而且说得很好。" {
		t.Errorf("got %q", got)
	}
}

func TestSnippet_NoMatchLongCJKTextTruncatesOnBoundary(t *testing.T) {
	text := strings.Repeat("字", 100)
	got := domain.Snippet(text, nil, []string{"nope"}, 10)
	if got != strings.Repeat("字", 3)+"…" {
		t.Errorf("got %q", got)
	}
}

func TestSnippet_MergesOverlappingCJKBigrams(t *testing.T) {
	text := "他每天都说普通话，而且说得很好。"
	// Terms only (no phrase), as a bigram-tokenised query arrives.
	got := domain.Snippet(text, nil, []string{"普通", "通话"}, 200)
	if got != "他每天都说<mark>普通话</mark>，而且说得很好。" {
		t.Errorf("overlapping bigrams must form one mark, got %q", got)
	}
	// Three overlapping bigrams of a four-character word.
	got = domain.Snippet("学习语言很有趣", nil, []string{"学习", "习语", "语言"}, 200)
	if got != "<mark>学习语言</mark>很有趣" {
		t.Errorf("got %q", got)
	}
}

func TestSnippet_MergesAdjacentMatches(t *testing.T) {
	got := domain.Snippet("日本語のテキスト", nil, []string{"日本", "語の"}, 200)
	if got != "<mark>日本語の</mark>テキスト" {
		t.Errorf("touching matches must merge, got %q", got)
	}
	// Matches separated by one character stay separate.
	got = domain.Snippet("日本と語の", nil, []string{"日本", "語の"}, 200)
	if got != "<mark>日本</mark>と<mark>語の</mark>" {
		t.Errorf("got %q", got)
	}
}

func TestSnippet_MergesThaiOverlaps(t *testing.T) {
	got := domain.Snippet("ฉันชอบภาษาไทยมาก", nil, []string{"ภาษา", "าษาไ", "ษาไท"}, 200)
	if got != "ฉันชอบ<mark>ภาษาไท</mark>ยมาก" {
		t.Errorf("got %q", got)
	}
}

func TestSnippet_MergesMixedScriptsAndPhraseWithTerms(t *testing.T) {
	got := domain.Snippet("Go言語 is fun", nil, []string{"go", "言語", "fun"}, 200)
	if got != "<mark>Go言語</mark> is <mark>fun</mark>" {
		t.Errorf("got %q", got)
	}
	// A term overlapping the end of a phrase extends its mark instead of nesting.
	got = domain.Snippet("the raft consensus algorithm works", []string{"raft consensus"}, []string{"consensus algorithm"}, 200)
	if got != "the <mark>raft consensus algorithm</mark> works" {
		t.Errorf("got %q", got)
	}
	// A term fully inside a phrase adds no extra tags.
	got = domain.Snippet("the raft consensus algorithm", []string{"raft consensus algorithm"}, []string{"consensus", "raft"}, 200)
	if got != "the <mark>raft consensus algorithm</mark>" {
		t.Errorf("got %q", got)
	}
}

func TestSnippet_LatinHighlightingUnchanged(t *testing.T) {
	got := domain.Snippet("Cats and dogs and CATS again", nil, []string{"cats", "dogs"}, 200)
	if got != "<mark>Cats</mark> and <mark>dogs</mark> and <mark>CATS</mark> again" {
		t.Errorf("got %q", got)
	}
	got = domain.Snippet("a quick brown fox", []string{"quick brown"}, []string{"fox"}, 200)
	if got != "a <mark>quick brown</mark> <mark>fox</mark>" {
		t.Errorf("got %q", got)
	}
}

func TestSnippet_HighlightKeepsEverythingElseEscaped(t *testing.T) {
	// Markup around, inside and between matches stays escaped; only the
	// literal <mark> tags are real markup.
	got := domain.Snippet(`<b>普通</b>话 & <script>通话</script>`, nil, []string{"普通", "通话"}, 200)
	want := `&lt;b&gt;<mark>普通</mark>&lt;/b&gt;话 &amp; &lt;script&gt;<mark>通话</mark>&lt;/script&gt;`
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	// A match containing an HTML metacharacter is escaped inside the mark and
	// "AT&T" now highlights; a term that looks like part of an entity ("amp")
	// can no longer split "&amp;".
	got = domain.Snippet("AT&T and a&b", nil, []string{"at&t", "amp"}, 200)
	if got != "<mark>AT&amp;T</mark> and a&amp;b" {
		t.Errorf("got %q", got)
	}
	got = domain.Snippet(`x "<mark>" y 普通话`, nil, []string{"普通", "通话", "mark"}, 200)
	if strings.Contains(got, "<mark>\"") || !strings.Contains(got, `&lt;<mark>mark</mark>&gt;`) || !strings.HasSuffix(got, "<mark>普通话</mark>") {
		t.Errorf("got %q", got)
	}
}

func TestSnippet_MergedHighlightWindowsValidUTF8(t *testing.T) {
	text := strings.Repeat("字", 50) + "普通话" + strings.Repeat("字", 50)
	for maxLen := 70; maxLen < 120; maxLen++ {
		got := domain.Snippet(text, nil, []string{"普通", "通话"}, maxLen)
		if !utf8.ValidString(got) || !strings.Contains(got, "<mark>普通话</mark>") {
			t.Fatalf("max=%d: %q", maxLen, got)
		}
	}
}

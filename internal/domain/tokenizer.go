package domain

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// TokenizerVersion identifies the output of Tokenize. A document's postings
// and doc_length are only valid for the version that built them (stored per
// document as documents.tokenizer_version), so BUMP THIS whenever Tokenize
// can return a different result for any input -- the admin "Rebuild search
// index" job then finds every document still on an older version.
//
// Version 1 was the legacy regexp tokenizer (a-z, German umlauts, digits,
// words longer than 2 bytes); it no longer exists in code, only in rows
// written before this version.
const TokenizerVersion = 2

// MaxTokenRunes is the longest whole-word token Tokenize emits. Longer
// "words" (base64 blobs, hashes, minified code) are dropped: they are
// useless search terms, and a very long term can exceed the MySQL
// VARCHAR(128) postings.term column or Postgres' btree row-size limit.
// Counted in runes, combining marks included, for words and n-grams alike
// (an n-gram of 2-3 characters can still carry hundreds of marks).
const MaxTokenRunes = 128

var stopwords = map[string]struct{}{
	"der": {}, "die": {}, "das": {}, "und": {}, "oder": {}, "ein": {}, "eine": {},
	"ist": {}, "sind": {}, "von": {}, "zu": {}, "im": {}, "in": {}, "mit": {},
	"auf": {}, "für": {}, "als": {}, "auch": {}, "an": {}, "den": {}, "des": {},
	"dem": {}, "sich": {}, "wird": {}, "werden": {}, "wurde": {}, "nicht": {},
	"es": {}, "er": {}, "sie": {}, "the": {}, "and": {}, "of": {}, "to": {},
	"is": {}, "are": {}, "was": {}, "were": {}, "for": {}, "at": {}, "by": {},
}

// scriptClass groups runes that are tokenized the same way. A change of
// class inside a string ends the current run, so "abc普通话" splits into the
// word "abc" and the CJK run "普通话".
type scriptClass uint8

const (
	// classNone is a separator: punctuation, symbols, whitespace, emoji,
	// controls -- everything that is not a letter or a number.
	classNone scriptClass = iota
	// classWord is every space-separated script (Latin, Cyrillic, Greek,
	// Arabic, Hebrew, Devanagari, ... and digits of any script): a run is
	// one token.
	classWord
	// classCJK is Han, Hiragana, Katakana and Hangul as ONE class (like
	// Lucene's CJKAnalyzer), so a Japanese run of kanji+kana yields
	// overlapping bigrams across script boundaries instead of one-kana
	// particle tokens.
	classCJK
	// classThai, classLao, classKhmer and classMyanmar are scripts written
	// without spaces between words and without a usable dictionary here:
	// overlapping trigrams.
	classThai
	classLao
	classKhmer
	classMyanmar
)

// ngramSize is the n-gram length for the spaceless classes: bigrams for
// CJK, trigrams for the Southeast Asian scripts (their syllable clusters
// carry less information per character).
func ngramSize(c scriptClass) int {
	if c == classCJK {
		return 2
	}
	return 3
}

// classOf classifies one rune. Marks (\p{M}) are handled by the caller
// before this is consulted: they stay inside the current word.
func classOf(r rune) scriptClass {
	if r < utf8.RuneSelf {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || (r >= 'A' && r <= 'Z') {
			return classWord
		}
		return classNone
	}
	if !unicode.IsLetter(r) && !unicode.IsNumber(r) {
		return classNone
	}
	switch {
	case unicode.Is(unicode.Han, r), unicode.Is(unicode.Hiragana, r), unicode.Is(unicode.Katakana, r), unicode.Is(unicode.Hangul, r), isCJKExtra(r):
		return classCJK
	case unicode.Is(unicode.Thai, r):
		return classThai
	case unicode.Is(unicode.Lao, r):
		return classLao
	case unicode.Is(unicode.Khmer, r):
		return classKhmer
	case unicode.Is(unicode.Myanmar, r):
		return classMyanmar
	}
	return classWord
}

// isCJKExtra lists letters Go's script tables class as Common but that are
// inseparable from kana/kanji: the ideographic closing mark 〆, the
// prolonged sound mark ー (without it "コーヒー" shreds into single
// letters), the iteration/Suzhou numerals U+3031-3035 and U+303C.
func isCJKExtra(r rune) bool {
	switch {
	case r == 0x3006, r == 0x30FC, r == 0x303C:
		return true
	case r >= 0x3031 && r <= 0x3035:
		return true
	}
	return false
}

// ignorable runes neither break nor join a run: soft hyphen, ZWNJ, ZWJ,
// word joiner, BOM. (U+200B zero-width space is NOT ignorable: it
// separates.)
func ignorable(r rune) bool {
	switch r {
	case 0x00AD, 0x200C, 0x200D, 0x2060, 0xFEFF:
		return true
	}
	return false
}

// IsNGramRune reports whether r belongs to a script that Tokenize splits
// into character n-grams instead of whole words (CJK, Thai, Lao, Khmer,
// Myanmar).
func IsNGramRune(r rune) bool {
	switch classOf(r) {
	case classCJK, classThai, classLao, classKhmer, classMyanmar:
		return true
	}
	return false
}

// FuzzyEligible reports whether a query term may be spell-corrected to a
// near vocabulary term. Terms under 3 characters match nearly every other
// short term within edit distance 2, and n-gram tokens (CJK, Thai, ...)
// would be replaced by arbitrary other n-grams -- both are noise, so those
// terms are looked up exactly or not at all.
func FuzzyEligible(term string) bool {
	if utf8.RuneCountInString(term) < 3 {
		return false
	}
	for _, r := range term {
		if IsNGramRune(r) {
			return false
		}
	}
	return true
}

// NormalizeText is the first step of Tokenize, exported so query-side code
// (phrases, vocabulary search) compares text exactly the way the index
// holds it: invalid UTF-8 bytes become spaces, NFKC normalization (fullwidth
// Latin/digits become ASCII, ligatures expand, combining sequences are
// composed, halfwidth katakana become fullwidth) and Unicode lowercasing.
// Accents/diacritics are deliberately NOT folded: "über" and "uber" stay
// distinct words. The result is itself NFKC-normal, so NormalizeText is
// idempotent.
func NormalizeText(s string) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, " ")
	}
	// Ignorable runes (soft hyphen, ZWJ, ...) are removed BEFORE composing,
	// so a combining mark that follows one still composes with its base
	// letter; dropping them later would leave a decomposed token that
	// re-normalizes to different bytes.
	s = strings.Map(func(r rune) rune {
		if ignorable(r) {
			return -1
		}
		return r
	}, s)
	s = norm.NFKC.String(s)
	lower := strings.ToLower(s)
	// Lowercasing can in rare cases produce a non-NFKC sequence; renormalize
	// so the output is a fixed point.
	if !norm.NFKC.IsNormalString(lower) {
		lower = norm.NFKC.String(lower)
	}
	return lower
}

// Tokenize normalizes text (see NormalizeText) and splits it into index
// terms with a single pass over its runes:
//
//   - A word is a run of letters (\p{L}) and numbers (\p{N}) of one script
//     class; marks (\p{M}) stay inside the word, everything else separates.
//   - Space-separated scripts (Latin, Cyrillic, Greek, Arabic, Hebrew,
//     Devanagari, ...): the whole word, if it has 2..MaxTokenRunes
//     characters and is not a stopword.
//   - Han, Hiragana, Katakana, Hangul (one merged class): overlapping
//     character bigrams; a run of one or two characters is kept whole (so a
//     single CJK character is searchable).
//   - Thai, Lao, Khmer, Myanmar: overlapping trigrams; runs shorter than
//     three characters are kept whole.
//   - A change of script class splits: "abc普通话" -> abc, 普通, 通话.
//
// Indexing and query parsing both call this, which is what keeps them
// consistent. Every returned token is non-empty valid UTF-8 and is a fixed
// point (Tokenize(tok) == [tok]).
func Tokenize(text string) []string {
	s := NormalizeText(text)
	var out []string
	var cur []rune
	var starts []int // index into cur where each character cluster starts
	cls := classNone
	flush := func() {
		if len(starts) > 0 {
			out = emitRun(out, cls, cur, starts)
		}
		cur, starts, cls = cur[:0], starts[:0], classNone
	}
	for _, r := range s {
		if unicode.IsMark(r) {
			// A mark extends the previous character; one with no current
			// run (leading, or after a separator) is dropped.
			if len(cur) > 0 {
				cur = append(cur, r)
			}
			continue
		}
		c := classOf(r)
		if c == classNone {
			flush()
			continue
		}
		if c != cls {
			flush()
			cls = c
		}
		starts = append(starts, len(cur))
		cur = append(cur, r)
	}
	flush()
	return out
}

// emitRun turns one finished run (cur, with the start offset of each
// character cluster in starts) into tokens appended to out.
func emitRun(out []string, c scriptClass, cur []rune, starts []int) []string {
	n := len(starts)
	if c == classWord {
		if n < 2 || len(cur) > MaxTokenRunes {
			return out
		}
		w := string(cur)
		if _, stop := stopwords[w]; stop {
			return out
		}
		return append(out, w)
	}
	g := ngramSize(c)
	if n <= g {
		return appendCapped(out, cur)
	}
	for i := 0; i+g <= n; i++ {
		end := len(cur)
		if i+g < n {
			end = starts[i+g]
		}
		out = appendCapped(out, cur[starts[i]:end])
	}
	return out
}

// appendCapped appends tok unless it has more than MaxTokenRunes runes. A
// character cluster can carry any number of combining marks ("zalgo" text),
// so a 2- or 3-character n-gram -- or a whole word -- may still be far
// longer than MaxTokenRunes runes and would overflow the postings.term
// column (or a btree row) and fail the whole document save.
func appendCapped(out []string, tok []rune) []string {
	if len(tok) > MaxTokenRunes {
		return out
	}
	return append(out, string(tok))
}

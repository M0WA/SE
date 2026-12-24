package domain_test

import (
	"reflect"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"searchengine/internal/domain"
)

func TestTokenize(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{"leerer String", "", nil},
		{"nur Trenner", " \t\n.,;!?-- ()[]", nil},
		{"Stoppwörter gefiltert", "Der Hund und die Katze", []string{"hund", "katze"}},
		{"Satzzeichen entfernt", "Web-Suche, Version 2.0!", []string{"web", "suche", "version"}},
		{"zwei Zeichen bleiben erhalten", "KI ist gut", []string{"ki", "gut"}},
		{"einzelne Zeichen verworfen", "a b c d", nil},
		{"Umlaute bleiben erhalten", "Größe Straße", []string{"größe", "straße"}},
		{"Umlaute bleiben unterscheidbar", "über uber", []string{"über", "uber"}},
		{"nur Stoppwörter", "der die das", nil},
		{"Apostroph, Bindestrich, c++", "don't e-mail c++ go", []string{"don", "mail", "go"}},
		{"URL", "https://example.com/a-b?x=1", []string{"https", "example", "com"}},
		{"E-Mail", "john.doe@x.org", []string{"john", "doe", "org"}},
		{"Elision", "l'été", []string{"été"}},
		{"it's a go-to", "it's a go-to", []string{"it", "go"}},
		{"Zahlen und Mischwörter", "h2o abc123 10 12 7", []string{"h2o", "abc123", "10", "12"}},
		{"Emoji und Symbole", "😀 abc ©", []string{"abc"}},
		{"Nullbreitenleerzeichen trennt", "a\u200bb cd", []string{"cd"}},

		// Chinese
		{"Chinesisch Bigramme", "普通话", []string{"普通", "通话"}},
		{"Chinesisch ein Zeichen", "我", []string{"我"}},
		{"Chinesisch zwei Zeichen", "你好", []string{"你好"}},
		{"Chinesisch getrennte Einzelzeichen", "普 通", []string{"普", "通"}},
		{"Latein und Chinesisch", "abc普通话", []string{"abc", "普通", "通话"}},
		{"Chinesisch Satzzeichen", "东京大学是日本的大学。你好，世界", []string{"东京", "京大", "大学", "学是", "是日", "日本", "本的", "的大", "大学", "你好", "世界"}},
		{"Chinesisch Ziffern trennen", "普通话123", []string{"普通", "通话", "123"}},

		// Japanese
		{"Japanisch Kanji und Kana", "東京に行く", []string{"東京", "京に", "に行", "行く"}},
		{"Japanisch Katakana mit Dehnstrich", "コーヒー", []string{"コー", "ーヒ", "ヒー"}},
		{"Japanisch Satz", "日本語のテスト", []string{"日本", "本語", "語の", "のテ", "テス", "スト"}},
		{"Japanisch halbbreite Katakana", "ｶﾀｶﾅ", []string{"カタ", "タカ", "カナ"}},

		// Korean
		{"Koreanisch", "서울특별시 대한민국", []string{"서울", "울특", "특별", "별시", "대한", "한민", "민국"}},
		{"Koreanisch kurz", "한국어", []string{"한국", "국어"}},
		{"Koreanisch zerlegte Jamo", "\u1112\u1161\u11ab\u1100\u116e\u11a8\u1109\u1165", []string{"한국", "국서"}},

		// Southeast Asian scripts: trigrams
		{"Thai", "ภาษาไทย", []string{"ภาษ", "าษา", "ษาไ", "าไท", "ไทย"}},
		{"Thai kurz", "ผม", []string{"ผม"}},
		{"Thai drei", "ไทย", []string{"ไทย"}},
		{"Lao", "ກິນເຂົ້າ", []string{"ກິນເ", "ນເຂົ້", "ເຂົ້າ"}},
		{"Myanmar kurz", "ကျွန်ုပ်", []string{"ကျွန်ုပ်"}},
		// Coeng subscripts form their own clusters, so the grams are not
		// linguistically clean -- but index and query agree, which is what
		// retrieval needs.
		{"Khmer", "ខ្ញុំស្រលាញ់", []string{"ខ្ញុំស្", "ញុំស្រ", "ស្រលា", "រលាញ់"}},

		// space separated scripts
		{"Kyrillisch", "Москва столица", []string{"москва", "столица"}},
		{"Kyrillisch Großbuchstaben", "Привет, Мир", []string{"привет", "мир"}},
		{"Griechisch", "Ελληνικά", []string{"ελληνικά"}},
		{"Arabisch", "العربية الفصحى", []string{"العربية", "الفصحى"}},
		{"Arabisch mit Harakat bleibt unterscheidbar", "العربيّة", []string{"العربيّة"}},
		{"Hebräisch", "שלום עולם", []string{"שלום", "עולם"}},
		{"Devanagari", "हिन्दी भाषा", []string{"हिन्दी", "भाषा"}},

		// Normalization
		{"Akzente bleiben", "café naïve", []string{"café", "naïve"}},
		{"kombinierender Akut wird zusammengesetzt", "cafe\u0301", []string{"café"}},
		{"Vollbreite Zeichen", "ＡＢＣ　ＤＥＦ １２３", []string{"abc", "def", "123"}},
		{"Ligatur", "ﬁle", []string{"file"}},
		{"Punkt-I", "İstanbul", []string{"istanbul"}},
		{"weicher Bindestrich", "co\u00ADoperate", []string{"cooperate"}},
		{"verwaiste Marke am Anfang", "\u0301abc", []string{"abc"}},
		{"verwaiste Marke nach Trenner", "ab \u0301cd", []string{"ab", "cd"}},
		{"ungültiges UTF-8 trennt", "a\xffbc", []string{"bc"}},
		{"hochgestellte Zwei", "x²", []string{"x2"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := domain.Tokenize(c.in)
			if len(got) == 0 && len(c.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("Tokenize(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestTokenize_MaxTokenRunes(t *testing.T) {
	if got := domain.Tokenize(strings.Repeat("a", domain.MaxTokenRunes)); len(got) != 1 {
		t.Errorf("a word of exactly MaxTokenRunes must be kept, got %d tokens", len(got))
	}
	if got := domain.Tokenize(strings.Repeat("a", domain.MaxTokenRunes+1)); len(got) != 0 {
		t.Errorf("a word over MaxTokenRunes must be dropped, got %d tokens", len(got))
	}
	// Multibyte characters count as characters, not bytes.
	if got := domain.Tokenize(strings.Repeat("ä", domain.MaxTokenRunes)); len(got) != 1 {
		t.Errorf("128 umlauts (256 bytes) must be kept, got %d tokens", len(got))
	}
}

// A character cluster can carry any number of combining marks; the rune cap
// must hold for words and n-grams alike, or a "zalgo" page would overflow
// postings.term and fail the whole document save.
func TestTokenize_MarkHeavyClustersAreCapped(t *testing.T) {
	marks := strings.Repeat("\u0316", domain.MaxTokenRunes+1)
	for name, in := range map[string]string{
		"latin word":           "a" + marks + "bc",
		"cjk bigram":           "中" + marks + "文字",
		"cjk short run":        "中" + marks,
		"thai trigram":         "ก" + strings.Repeat("\u0e49", 200) + "ขค",
		"many 3-mark clusters": strings.Repeat("a\u0316\u0317\u0318", domain.MaxTokenRunes),
	} {
		for _, tok := range domain.Tokenize(in) {
			if n := utf8.RuneCountInString(tok); n > domain.MaxTokenRunes {
				t.Errorf("%s: token of %d runes", name, n)
			}
		}
	}
	// Under the cap a mark-carrying cluster is kept.
	if got := domain.Tokenize("中\u0316文字"); len(got) != 2 {
		t.Errorf("small marked cluster: %q", got)
	}
}

// Ignorable runes (ZWJ, soft hyphen) are dropped before composing, so a mark
// after one still composes and the token is a fixed point of Tokenize.
func TestTokenize_IgnorableBeforeMarkComposes(t *testing.T) {
	got := domain.Tokenize("avi\u200d\u0301a")
	want := []string{"avía"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q want %q", got, want)
	}
	if again := domain.Tokenize(got[0]); !reflect.DeepEqual(again, got) {
		t.Errorf("not a fixed point: %q", again)
	}
}

func TestTokenize_NGramRunLengths(t *testing.T) {
	// CJK: 1 -> whole, 2 -> whole, n -> n-1 bigrams.
	for n := 1; n <= 6; n++ {
		want := n - 1
		if n <= 2 {
			want = 1
		}
		if got := domain.Tokenize(strings.Repeat("字", n)); len(got) != want {
			t.Errorf("%d Han chars: %d tokens, want %d", n, len(got), want)
		}
	}
	// Thai: 1..3 -> whole, n -> n-2 trigrams (use consonants only so each
	// rune is its own cluster).
	for n := 1; n <= 6; n++ {
		want := n - 2
		if n <= 3 {
			want = 1
		}
		if got := domain.Tokenize(strings.Repeat("ก", n)); len(got) != want {
			t.Errorf("%d Thai chars: %d tokens, want %d", n, len(got), want)
		}
	}
}

func TestTokenize_Marks(t *testing.T) {
	// A combining mark that does not compose with its base stays in the
	// word and does not count as a character of its own: "a\u0345b" is one
	// two-character word.
	got := domain.Tokenize("a\u0345b")
	if len(got) != 1 {
		t.Fatalf("got %q", got)
	}
	// A lone letter with a mark is still one character and is dropped.
	if got := domain.Tokenize("x\u0345"); len(got) != 0 {
		t.Errorf("single character with mark must be dropped, got %q", got)
	}
}

func TestStopwordsAreNormalized(t *testing.T) {
	// Every stopword must itself be a fixed point of NormalizeText, or it
	// could never match a normalized word and silently stop filtering.
	for _, w := range []string{"der", "die", "das", "und", "oder", "ein", "eine", "ist", "sind", "von", "zu", "im", "in", "mit", "auf", "für", "als", "auch", "an", "den", "des", "dem", "sich", "wird", "werden", "wurde", "nicht", "es", "er", "sie", "the", "and", "of", "to", "is", "are", "was", "were", "at", "by"} {
		if domain.NormalizeText(w) != w {
			t.Errorf("stopword %q is not normalized", w)
		}
		if got := domain.Tokenize(w); len(got) != 0 {
			t.Errorf("stopword %q was indexed: %q", w, got)
		}
	}
}

func TestNormalizeText(t *testing.T) {
	cases := map[string]string{
		"":           "",
		"ABC":        "abc",
		"ＡＢＣ　１２３":    "abc 123",
		"ﬁle":        "file",
		"cafe\u0301": "café",
		"Über":       "über",
		"a\xffb":     "a b",
		"İ":          "i",
		// Lowercasing "H"+macron-below yields a decomposed sequence that
		// must be recomposed again to stay a fixed point.
		"H\u0331":            "\u1e96",
		"＋ｇｏ \u201C普通\u201D": "+go \u201c普通\u201d",
	}
	for in, want := range cases {
		got := domain.NormalizeText(in)
		if got != want {
			t.Errorf("NormalizeText(%q) = %q, want %q", in, got, want)
		}
		if again := domain.NormalizeText(got); again != got {
			t.Errorf("NormalizeText not idempotent for %q: %q -> %q", in, got, again)
		}
	}
}

func TestIsNGramRune(t *testing.T) {
	yes := []rune{'普', 'の', 'テ', '한', 'ー', '〆', 0x3031, 0x3035, 0x303C, 'ก', 'ກ', 'ក', 'က'}
	no := []rune{'a', 'Z', '0', 'ä', 'я', 'α', 'ع', 'ש', 'ह', ' ', '.', '😀', 0x0301}
	for _, r := range yes {
		if !domain.IsNGramRune(r) {
			t.Errorf("IsNGramRune(%q) = false", r)
		}
	}
	for _, r := range no {
		if domain.IsNGramRune(r) {
			t.Errorf("IsNGramRune(%q) = true", r)
		}
	}
}

func TestFuzzyEligible(t *testing.T) {
	cases := map[string]bool{
		"":        false,
		"go":      false,
		"привет":  true,
		"abc":     true,
		"suche":   true,
		"普通":      false,
		"ภาษ":     false,
		"abc普通话":  false,
		"приве":   true,
		"de":      false,
		"é":       false,
		"日本語のテスト": false,
	}
	for term, want := range cases {
		if got := domain.FuzzyEligible(term); got != want {
			t.Errorf("FuzzyEligible(%q) = %v, want %v", term, got, want)
		}
	}
}

// assertTokenInvariants checks the per-token properties every emitted token
// must hold (non-empty, valid UTF-8, within the rune cap, no separator runes,
// and a fixed point under re-tokenization). Extracted from tokenizeInvariants
// to keep that function's cognitive complexity under the Sonar S3776 limit.
func assertTokenInvariants(t *testing.T, tok, s string) {
	t.Helper()
	if tok == "" || !utf8.ValidString(tok) {
		t.Fatalf("bad token %q from %q", tok, s)
	}
	if utf8.RuneCountInString(tok) > domain.MaxTokenRunes {
		t.Fatalf("token %q over MaxTokenRunes (input %q)", tok, s)
	}
	for _, r := range tok {
		if unicode.IsSpace(r) || unicode.IsPunct(r) {
			t.Fatalf("token %q contains separator %q (input %q)", tok, r, s)
		}
	}
	if again := domain.Tokenize(tok); len(again) != 1 || again[0] != tok {
		t.Fatalf("token %q is not a fixed point: %q (input %q)", tok, again, s)
	}
}

// assertJoinRoundTrip checks that re-tokenizing the joined tokens reproduces
// them: the property that keeps a query copied out of an index term
// searchable. Extracted from tokenizeInvariants for the same reason as
// assertTokenInvariants above.
func assertJoinRoundTrip(t *testing.T, toks []string, s string) {
	t.Helper()
	if again := domain.Tokenize(strings.Join(toks, " ")); !reflect.DeepEqual(again, toks) && (len(again) != 0 || len(toks) != 0) {
		t.Fatalf("join round trip changed tokens: %q -> %q (input %q)", toks, again, s)
	}
}

func tokenizeInvariants(t *testing.T, s string) {
	t.Helper()
	toks := domain.Tokenize(s)
	for _, tok := range toks {
		assertTokenInvariants(t, tok, s)
	}
	assertJoinRoundTrip(t, toks, s)
}

func FuzzTokenize(f *testing.F) {
	seeds := []string{
		"abc", "普通话", "ภาษาไทย", "\xff\xfe", "a\u0301\u200d", strings.Repeat("a", 300),
		"abc普通话 ภาษาไทยมาก ສະບາຍດີ ကျွန်ုပ် ខ្ញុំស្រលាញ់ Привет İSTANBUL ﬁle ＡＢＣ", "東京に行く コーヒー 서울특별시",
		"العربيّة שלום हिन्दी", "x\u0345", "\u0301", "co\u00ADop", "😀😀 a", "Der Hund und die Katze",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) { tokenizeInvariants(t, s) })
}

// TestTokenize_EveryRune sweeps every code point alone and in a few
// contexts: never panics, always upholds the token invariants.
func TestTokenize_EveryRune(t *testing.T) {
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if r >= 0xD800 && r <= 0xDFFF {
			continue
		}
		s := string(r)
		tokenizeInvariants(t, s)
		tokenizeInvariants(t, "ab"+s+"cd")
		tokenizeInvariants(t, s+s+s)
	}
}

func BenchmarkTokenize(b *testing.B) {
	latin := strings.Repeat("Die Suchmaschine indexiert Webseiten und berechnet BM25 Scores für jedes Dokument. ", 50)
	cjk := strings.Repeat("东京大学是日本的大学。你好，世界", 200)
	b.Run("latin", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			domain.Tokenize(latin)
		}
	})
	b.Run("cjk", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			domain.Tokenize(cjk)
		}
	})
}

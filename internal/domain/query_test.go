package domain_test

import (
	"reflect"
	"sort"
	"testing"

	"searchengine/internal/domain"
)

func TestParseQuery_PlainWords(t *testing.T) {
	q := domain.ParseQuery("katzen hunde")
	if !reflect.DeepEqual(q.Optional, []string{"katzen", "hunde"}) {
		t.Errorf("expected two optional terms, got %+v", q)
	}
	if len(q.Required) != 0 || len(q.ExcludedGroups) != 0 || len(q.Phrases) != 0 {
		t.Errorf("expected no operators, got %+v", q)
	}
}

func TestParseQuery_RequiredWord(t *testing.T) {
	q := domain.ParseQuery("+katzen")
	if !reflect.DeepEqual(q.Required, []string{"katzen"}) {
		t.Errorf("expected 'katzen' required, got %+v", q.Required)
	}
}

func TestParseQuery_ExcludedWord(t *testing.T) {
	q := domain.ParseQuery("-hunde")
	if !reflect.DeepEqual(q.ExcludedGroups, [][]string{{"hunde"}}) {
		t.Errorf("expected 'hunde' excluded, got %+v", q.ExcludedGroups)
	}
}

// TestParseQuery_ExcludedCompoundWordIsAndedNotOred is the regression test
// for a query like "uber driver -Xuber" (a stray non-word character inside
// an otherwise-single exclusion token, e.g. from a mangled autocomplete/
// typing glitch, tokenizes to ["x", "uber"]): if both sub-words were added
// to a flat OR'd exclusion list, "uber" alone would veto every document --
// including ones the user is also searching for via an unrelated positive
// term, silently returning nothing. Grouped-AND semantics mean the
// exclusion only fires when a document contains BOTH sub-words together.
func TestParseQuery_ExcludedCompoundWordIsAndedNotOred(t *testing.T) {
	q := domain.ParseQuery("uber driver -well-known")
	if !reflect.DeepEqual(q.ExcludedGroups, [][]string{{"well", "known"}}) {
		t.Errorf("expected one exclusion group of ['well','known'], got %+v", q.ExcludedGroups)
	}
	// A document about "uber driver" (containing "uber" but neither "well"
	// nor "known") must still match -- only one shared sub-word must never
	// veto an otherwise-unrelated document.
	if !q.Matches("Uber driver jobs", "Become an Uber driver today.") {
		t.Error("expected a document containing none of the exclusion group's sub-words to still match")
	}
	if !q.Matches("Title", "A widely known fact.") {
		t.Error("expected a document containing only one sub-word of the exclusion group to still match")
	}
	if q.Matches("Title", "A well-known fact.") {
		t.Error("expected a document containing every sub-word of the exclusion group to be excluded")
	}
}

func TestParseQuery_Phrase(t *testing.T) {
	q := domain.ParseQuery(`"katzen sind toll"`)
	if !reflect.DeepEqual(q.Phrases, []string{"katzen sind toll"}) {
		t.Errorf("expected one phrase, got %+v", q.Phrases)
	}
}

func TestParseQuery_Combination(t *testing.T) {
	q := domain.ParseQuery(`katzen +haustier -hund "sehr treu"`)
	if !reflect.DeepEqual(q.Optional, []string{"katzen"}) {
		t.Errorf("expected 'katzen' optional, got %+v", q.Optional)
	}
	if !reflect.DeepEqual(q.Required, []string{"haustier"}) {
		t.Errorf("expected 'haustier' required, got %+v", q.Required)
	}
	if !reflect.DeepEqual(q.ExcludedGroups, [][]string{{"hund"}}) {
		t.Errorf("expected 'hund' excluded, got %+v", q.ExcludedGroups)
	}
	if !reflect.DeepEqual(q.Phrases, []string{"sehr treu"}) {
		t.Errorf("expected one phrase, got %+v", q.Phrases)
	}
}

func TestParseQuery_MultiWordPlusIsTokenized(t *testing.T) {
	// "+word" only strips the leading '+'; Tokenize still applies (lowercasing etc).
	q := domain.ParseQuery("+Katzen")
	if !reflect.DeepEqual(q.Required, []string{"katzen"}) {
		t.Errorf("expected lowercased required term, got %+v", q.Required)
	}
}

func TestParsedQuery_AllTerms_DedupesAndExcludesExcluded(t *testing.T) {
	// "sind" is a German stopword, so it's tokenized out of the phrase's
	// contribution to AllTerms -- it still matters for the literal phrase
	// substring check in Matches, which doesn't tokenize.
	q := domain.ParseQuery(`katzen +katzen -hund "katzen sind toll"`)
	terms := q.AllTerms()
	sort.Strings(terms)
	want := []string{"katzen", "toll"}
	sort.Strings(want)
	if !reflect.DeepEqual(terms, want) {
		t.Errorf("expected %v, got %v", want, terms)
	}
}

func TestParseQuery_SiteFilter(t *testing.T) {
	q := domain.ParseQuery("cats site:example.com")
	if !reflect.DeepEqual(q.Optional, []string{"cats"}) {
		t.Errorf("expected 'cats' optional (site: stripped out), got %+v", q.Optional)
	}
	if !reflect.DeepEqual(q.Sites, []string{"example.com"}) {
		t.Errorf("expected 'example.com' as a site filter, got %+v", q.Sites)
	}
}

func TestParseQuery_SiteFilterBeforeTerm(t *testing.T) {
	q := domain.ParseQuery("site:example.com cats")
	if !reflect.DeepEqual(q.Optional, []string{"cats"}) {
		t.Errorf("expected 'cats' optional, got %+v", q.Optional)
	}
	if !reflect.DeepEqual(q.Sites, []string{"example.com"}) {
		t.Errorf("expected 'example.com' as a site filter, got %+v", q.Sites)
	}
}

func TestParseQuery_SiteFilterIsLowercased(t *testing.T) {
	q := domain.ParseQuery("Site:Example.COM")
	if !reflect.DeepEqual(q.Sites, []string{"example.com"}) {
		t.Errorf("expected lowercased site filter, got %+v", q.Sites)
	}
}

func TestParseQuery_MultipleSiteFilters(t *testing.T) {
	q := domain.ParseQuery("cats site:example.com site:example.org")
	want := []string{"example.com", "example.org"}
	if !reflect.DeepEqual(q.Sites, want) {
		t.Errorf("expected both site filters captured, got %+v", q.Sites)
	}
}

func TestParseQuery_SiteFilterCombinedWithOtherOperators(t *testing.T) {
	q := domain.ParseQuery(`katzen +haustier -hund "sehr treu" site:example.com`)
	if !reflect.DeepEqual(q.Optional, []string{"katzen"}) {
		t.Errorf("expected 'katzen' optional, got %+v", q.Optional)
	}
	if !reflect.DeepEqual(q.Required, []string{"haustier"}) {
		t.Errorf("expected 'haustier' required, got %+v", q.Required)
	}
	if !reflect.DeepEqual(q.ExcludedGroups, [][]string{{"hund"}}) {
		t.Errorf("expected 'hund' excluded, got %+v", q.ExcludedGroups)
	}
	if !reflect.DeepEqual(q.Phrases, []string{"sehr treu"}) {
		t.Errorf("expected one phrase, got %+v", q.Phrases)
	}
	if !reflect.DeepEqual(q.Sites, []string{"example.com"}) {
		t.Errorf("expected 'example.com' as a site filter, got %+v", q.Sites)
	}
}

func TestParseQuery_SiteFilterWithoutHostIsDropped(t *testing.T) {
	q := domain.ParseQuery("cats site:")
	if len(q.Sites) != 0 {
		t.Errorf("expected a bare 'site:' with no host to be dropped, got %+v", q.Sites)
	}
	if !reflect.DeepEqual(q.Optional, []string{"cats"}) {
		t.Errorf("expected 'cats' optional, got %+v", q.Optional)
	}
}

func TestParsedQuery_HasConstraints_SiteFilterAlone(t *testing.T) {
	q := domain.ParseQuery("cats site:example.com")
	if !q.HasConstraints() {
		t.Error("expected a site: filter alone to count as a constraint")
	}
}

func TestParsedQuery_SiteAllowed(t *testing.T) {
	q := domain.ParseQuery("cats site:example.com")
	if !q.SiteAllowed(domain.Document{URL: "https://example.com/page"}) {
		t.Error("expected an exact host match to be allowed")
	}
	if !q.SiteAllowed(domain.Document{URL: "https://www.example.com/page"}) {
		t.Error("expected a subdomain of the filtered site to be allowed")
	}
	if q.SiteAllowed(domain.Document{URL: "https://other.example/page"}) {
		t.Error("expected a non-matching host to be disallowed")
	}
}

func TestParsedQuery_SiteAllowed_MultipleSitesIsAnyOf(t *testing.T) {
	q := domain.ParseQuery("cats site:example.com site:example.org")
	if !q.SiteAllowed(domain.Document{URL: "https://example.org/page"}) {
		t.Error("expected a match on the second site filter to be allowed")
	}
	if q.SiteAllowed(domain.Document{URL: "https://example.net/page"}) {
		t.Error("expected a host matching neither filter to be disallowed")
	}
}

func TestParsedQuery_SiteAllowed_NoFilterAllowsEverything(t *testing.T) {
	q := domain.ParseQuery("cats")
	if !q.SiteAllowed(domain.Document{URL: "https://anything.example/page"}) {
		t.Error("expected no site: filter to allow any host")
	}
}

func TestParsedQuery_Empty(t *testing.T) {
	if !domain.ParseQuery("   ").Empty() {
		t.Error("expected blank query to be empty")
	}
	if !domain.ParseQuery("-hund").Empty() {
		t.Error("expected a query with only an excluded term to be empty (nothing to rank on)")
	}
	if domain.ParseQuery("+katzen").Empty() {
		t.Error("expected a query with a required term to not be empty")
	}
}

func TestParsedQuery_Matches_RequiredWord(t *testing.T) {
	q := domain.ParseQuery("+katzen")
	if !q.Matches("Titel", "Hier geht es um Katzen und Hunde.") {
		t.Error("expected required word present to match")
	}
	if q.Matches("Titel", "Hier geht es nur um Hunde.") {
		t.Error("expected required word absent to not match")
	}
}

func TestParsedQuery_Matches_ExcludedWord(t *testing.T) {
	q := domain.ParseQuery("-hunde")
	if q.Matches("Titel", "Hier geht es um Katzen und Hunde.") {
		t.Error("expected excluded word present to not match")
	}
	if !q.Matches("Titel", "Hier geht es nur um Katzen.") {
		t.Error("expected excluded word absent to match")
	}
}

func TestParsedQuery_Matches_Phrase(t *testing.T) {
	q := domain.ParseQuery(`"katzen sind toll"`)
	if !q.Matches("Titel", "Manche sagen: Katzen sind toll, andere nicht.") {
		t.Error("expected exact phrase present to match")
	}
	if q.Matches("Titel", "Katzen sind wirklich toll.") {
		t.Error("expected words out of order (not an exact phrase) to not match")
	}
}

func TestParsedQuery_Matches_Combination(t *testing.T) {
	q := domain.ParseQuery(`+katzen -bellen "sehr verspielt"`)
	if !q.Matches("Titel", "Katzen sind sehr verspielt und schnurren gerne.") {
		t.Error("expected all constraints satisfied to match")
	}
	if q.Matches("Titel", "Katzen bellen und sind sehr verspielt.") {
		t.Error("expected excluded word to veto an otherwise-matching document")
	}
}

func TestParsedQuery_Matches_NoConstraintsAlwaysTrue(t *testing.T) {
	q := domain.ParseQuery("katzen")
	if !q.Matches("anything", "anything at all") {
		t.Error("expected a plain query with no operators to match unconditionally")
	}
}

// TestParsedQuery_MatchesTokens_NoConstraintsAlwaysTrue exercises
// MatchesTokens directly (not through the Matches wrapper, which never
// even calls it when the query has no constraints) -- a caller like
// hybrid_search_service.go, which calls MatchesTokens unconditionally
// whenever ranking overrides are configured, must still get "always
// matches" for a plain query with no operators, regardless of tokens.
func TestParsedQuery_MatchesTokens_NoConstraintsAlwaysTrue(t *testing.T) {
	q := domain.ParseQuery("katzen")
	if !q.MatchesTokens(nil, "anything", "anything at all") {
		t.Error("expected a plain query with no operators to match unconditionally")
	}
}

// TestParseQuery_ExcludedPhrase is the regression test for the bug where
// `-"exact phrase"` was never recognized as one token: the tokenizer regex
// split it into `-"exact` and `phrase"`, which then parsed as an excluded
// word "exact" plus an unrelated optional word "phrase" -- nothing to do
// with excluding the phrase the user actually typed.
func TestParseQuery_ExcludedPhrase(t *testing.T) {
	q := domain.ParseQuery(`katzen -"sehr laut"`)
	if !reflect.DeepEqual(q.Optional, []string{"katzen"}) {
		t.Errorf("expected 'katzen' optional, got %+v", q.Optional)
	}
	if len(q.ExcludedGroups) != 0 {
		t.Errorf("expected no plain excluded words (the old buggy split), got %+v", q.ExcludedGroups)
	}
	if !reflect.DeepEqual(q.ExcludedPhrases, []string{"sehr laut"}) {
		t.Errorf("expected 'sehr laut' as an excluded phrase, got %+v", q.ExcludedPhrases)
	}
}

// TestParseQuery_RequiredPhraseSignIsHarmless proves a leading + on a
// phrase parses as an ordinary (already-required-by-default) phrase,
// rather than also splitting like the excluded case used to.
func TestParseQuery_RequiredPhraseSignIsHarmless(t *testing.T) {
	q := domain.ParseQuery(`+"sehr laut"`)
	if !reflect.DeepEqual(q.Phrases, []string{"sehr laut"}) {
		t.Errorf("expected 'sehr laut' as a phrase, got %+v", q.Phrases)
	}
	if len(q.Required) != 0 || len(q.ExcludedPhrases) != 0 {
		t.Errorf("expected no other fields populated, got %+v", q)
	}
}

func TestParsedQuery_MatchesTokens_ExcludedPhrase(t *testing.T) {
	q := domain.ParseQuery(`-"sehr laut"`)
	if q.MatchesTokens(nil, "Titel", "Der Hund ist sehr laut heute.") {
		t.Error("expected a document containing the excluded phrase to not match")
	}
	if !q.MatchesTokens(nil, "Titel", "Der Hund ist sehr ruhig heute.") {
		t.Error("expected a document without the excluded phrase to match")
	}
}

func TestParsedQuery_HasConstraints_ExcludedPhraseAlone(t *testing.T) {
	q := domain.ParseQuery(`-"sehr laut"`)
	if !q.HasConstraints() {
		t.Error("expected an excluded phrase alone to count as a constraint")
	}
}

// TestParseQuery_ExcludedSite is the regression test for the bug where
// `-site:example.com` was never recognized as the site: operator (the
// sign check happened before the site: check, on the raw token which
// starts with '-' not "site:") -- it fell through to the plain
// excluded-word case instead, tokenizing "site:example.com" into three
// unrelated excluded words ("site","example","com") and excluding any
// document containing the literal word "site" anywhere, not a host at all.
func TestParseQuery_ExcludedSite(t *testing.T) {
	q := domain.ParseQuery("katzen -site:example.com")
	if !reflect.DeepEqual(q.Optional, []string{"katzen"}) {
		t.Errorf("expected 'katzen' optional, got %+v", q.Optional)
	}
	if len(q.ExcludedGroups) != 0 {
		t.Errorf("expected no plain excluded words (the old buggy split), got %+v", q.ExcludedGroups)
	}
	if !reflect.DeepEqual(q.ExcludedSites, []string{"example.com"}) {
		t.Errorf("expected 'example.com' as an excluded site, got %+v", q.ExcludedSites)
	}
}

func TestParsedQuery_SiteAllowed_ExcludedSite(t *testing.T) {
	q := domain.ParseQuery("katzen -site:example.com")
	if q.SiteAllowed(domain.Document{URL: "https://example.com/page"}) {
		t.Error("expected an exact host match on an excluded site to be disallowed")
	}
	if q.SiteAllowed(domain.Document{URL: "https://www.example.com/page"}) {
		t.Error("expected a subdomain of an excluded site to be disallowed")
	}
	if !q.SiteAllowed(domain.Document{URL: "https://other.example/page"}) {
		t.Error("expected a non-matching host to still be allowed")
	}
}

// TestParsedQuery_SiteAllowed_ExcludedSiteWinsOverIncludedSite proves
// -site: always wins, the same precedence a required/excluded word pair
// would have -- excluding a site is never overridden by also including it.
func TestParsedQuery_SiteAllowed_ExcludedSiteWinsOverIncludedSite(t *testing.T) {
	q := domain.ParseQuery("katzen site:example.com -site:example.com")
	if q.SiteAllowed(domain.Document{URL: "https://example.com/page"}) {
		t.Error("expected the excluded site: filter to win over the included one")
	}
}

func TestParseQuery_CJKTermsBecomeBigrams(t *testing.T) {
	if got := domain.ParseQuery("普通话").Optional; !reflect.DeepEqual(got, []string{"普通", "通话"}) {
		t.Errorf("Optional = %q", got)
	}
	if got := domain.ParseQuery("+普通话").Required; !reflect.DeepEqual(got, []string{"普通", "通话"}) {
		t.Errorf("Required = %q", got)
	}
	// A CJK exclusion is one group: ALL bigrams must be present to veto.
	if got := domain.ParseQuery("-普通话").ExcludedGroups; !reflect.DeepEqual(got, [][]string{{"普通", "通话"}}) {
		t.Errorf("ExcludedGroups = %q", got)
	}
	if got := domain.ParseQuery("我").Optional; !reflect.DeepEqual(got, []string{"我"}) {
		t.Errorf("single CJK character must be searchable, got %q", got)
	}
	if got := domain.ParseQuery("go").Optional; !reflect.DeepEqual(got, []string{"go"}) {
		t.Errorf("two-letter word must be searchable, got %q", got)
	}
}

func TestParseQuery_FullwidthOperatorsAndSpace(t *testing.T) {
	q := domain.ParseQuery("＋普通话\u3000－广告 ＂你好 世界＂")
	if !reflect.DeepEqual(q.Required, []string{"普通", "通话"}) {
		t.Errorf("Required = %q", q.Required)
	}
	if !reflect.DeepEqual(q.ExcludedGroups, [][]string{{"广告"}}) {
		t.Errorf("ExcludedGroups = %q", q.ExcludedGroups)
	}
	if !reflect.DeepEqual(q.Phrases, []string{"你好 世界"}) {
		t.Errorf("Phrases = %q", q.Phrases)
	}
}

func TestParseQuery_TypographicQuotesOpenPhrases(t *testing.T) {
	for _, raw := range []string{"\u201cexakte phrase\u201d", "\u201eexakte phrase\u201c", "\u00abexakte phrase\u00bb"} {
		q := domain.ParseQuery(raw)
		if !reflect.DeepEqual(q.Phrases, []string{"exakte phrase"}) {
			t.Errorf("ParseQuery(%q).Phrases = %q", raw, q.Phrases)
		}
	}
	q := domain.ParseQuery("-\u201cexakte phrase\u201d")
	if !reflect.DeepEqual(q.ExcludedPhrases, []string{"exakte phrase"}) {
		t.Errorf("ExcludedPhrases = %q", q.ExcludedPhrases)
	}
}

func TestParseQuery_CJKPhraseFeedsAllTermsAsBigrams(t *testing.T) {
	q := domain.ParseQuery(`"普通话" 普通话`)
	if !reflect.DeepEqual(q.Phrases, []string{"普通话"}) {
		t.Errorf("Phrases = %q", q.Phrases)
	}
	// Optional bigrams and the phrase's bigrams are the same set.
	if got := q.AllTerms(); !reflect.DeepEqual(got, []string{"普通", "通话"}) {
		t.Errorf("AllTerms = %q", got)
	}
}

func TestParsedQuery_Matches_CJKPhraseOverSpacelessText(t *testing.T) {
	q := domain.ParseQuery(`"普通话"`)
	if !q.Matches("标题", "他说普通话很好") {
		t.Error("CJK phrase must match as a literal substring of spaceless text")
	}
	if q.Matches("标题", "他说通话普很好") {
		t.Error("bigrams in the wrong order must not satisfy a phrase")
	}
	if ex := domain.ParseQuery(`-"普通话"`); ex.Matches("标题", "他说普通话") {
		t.Error("an excluded CJK phrase must veto")
	}
}

func TestParsedQuery_Matches_PhraseIsNFKCEqual(t *testing.T) {
	q := domain.ParseQuery(`"ＡＢＣ definition"`)
	if !q.Matches("t", "the abc definition here") {
		t.Error("fullwidth phrase must match its ASCII form in the document")
	}
	q = domain.ParseQuery(`"café au lait"`)
	if !q.Matches("t", "A cafe\u0301 au lait please") {
		t.Error("composed phrase must match the combining-sequence form in the document")
	}
}

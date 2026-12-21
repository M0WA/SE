package integration_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"

	"searchengine/internal/adapters/hashembed"
	"searchengine/internal/adapters/restapi"
	"searchengine/internal/adapters/sqlrepo"
	"searchengine/internal/application"
	"searchengine/internal/bootstrap"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// legacyNonWordRe and legacyStopwords are the pre-v2 tokenizer, kept here
// only to put a corpus into the state every existing deployment is in: ASCII
// plus German umlauts, words longer than 2 BYTES, nothing else.
var legacyNonWordRe = regexp.MustCompile(`[^a-zA-ZäöüßÄÖÜ0-9\s]+`)

var legacyStopwords = map[string]bool{
	"der": true, "die": true, "das": true, "und": true, "oder": true, "ein": true, "eine": true,
	"ist": true, "sind": true, "von": true, "zu": true, "im": true, "in": true, "mit": true,
	"auf": true, "für": true, "als": true, "auch": true, "an": true, "den": true, "des": true,
	"dem": true, "sich": true, "wird": true, "werden": true, "wurde": true, "nicht": true,
	"es": true, "er": true, "sie": true, "the": true, "and": true, "of": true, "to": true,
	"is": true, "are": true, "was": true, "were": true, "for": true, "at": true, "by": true,
}

func legacyTokenize(text string) []string {
	var out []string
	for _, f := range strings.Fields(legacyNonWordRe.ReplaceAllString(strings.ToLower(text), " ")) {
		if len(f) <= 2 || legacyStopwords[f] {
			continue
		}
		out = append(out, f)
	}
	return out
}

// downgradeToLegacyIndex rewrites a document's postings and doc_length the
// way the old tokenizer would have built them, and marks it version 1.
func downgradeToLegacyIndex(t *testing.T, raw *sql.DB, id, title, text string) {
	t.Helper()
	tokens := legacyTokenize(strings.Repeat(title+" ", 2) + text)
	counts := map[string]int{}
	for _, tok := range tokens {
		counts[tok]++
	}
	if _, err := raw.Exec(`DELETE FROM postings WHERE doc_id = ?`, id); err != nil {
		t.Fatal(err)
	}
	for term, n := range counts {
		if _, err := raw.Exec(`INSERT INTO postings (term, doc_id, term_freq) VALUES (?, ?, ?)`, term, id, n); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := raw.Exec(`UPDATE documents SET doc_length = ?, tokenizer_version = 1 WHERE id = ?`, len(tokens), id); err != nil {
		t.Fatal(err)
	}
}

type reindexE2EDoc struct {
	id, title, text string
}

var reindexE2EDocs = []reindexE2EDoc{
	{"zh", "中文页面", "他每天都说普通话，也喜欢吃苹果、梨、香蕉。"},
	{"ja", "日本語のページ", "東京に行く前にコーヒーを飲みます。"},
	{"ko", "한국어 페이지", "서울특별시는 대한민국의 수도입니다."},
	{"th", "หน้าภาษาไทย", "ภาษาไทยเป็นภาษาราชการของประเทศไทย"},
	{"ru", "Русская страница", "Москва столица России и крупнейший город страны."},
	{"ar", "صفحة عربية", "العربية لغة رسمية في كثير من الدول."},
	{"de", "Deutsche Seite", "Die Größe der Straße über die Brücke ist beachtlich und schön."},
	{"en", "English page", "Let us go home and eat fresh apples tonight."},
}

// TestEndToEnd_RebuildSearchIndexMakesEveryScriptSearchable drives the whole
// feature through real components: an index built by the legacy tokenizer
// (simulated), the admin "Rebuild search index" endpoints, and the public
// search API.
func TestEndToEnd_RebuildSearchIndexMakesEveryScriptSearchable(t *testing.T) {
	ctx := context.Background()
	n := atomic.AddInt64(&dsnCounter, 1)
	dsn := fmt.Sprintf("file:reindexe2e%d?mode=memory&cache=shared", n)
	raw, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	repo, err := sqlrepo.New(ctx, "sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	embedder := hashembed.New(32)
	embedders := map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}
	opSettings := domain.DefaultOperationalSettings()
	settings := domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B)
	corpusStats := domain.NewCorpusStatsCache(0, 1)
	vocabulary := domain.NewVocabularyCache(nil)
	searchSvc := application.NewHybridAsSearchService(repo, embedders, settings, opSettings, domain.DefaultRankingOverrides(), corpusStats, vocabulary)

	// Index every document, then rewind it to what the old tokenizer left:
	// legacy postings, legacy doc_length, a zero (stale) hash vector.
	zero := make([]float32, embedder.Dimensions())
	for _, d := range reindexE2EDocs {
		doc := domain.Document{ID: d.id, URL: "https://example.com/" + d.id, Title: d.title, Text: d.text}
		if err := repo.SaveDocument(ctx, doc, map[string][]float32{domain.EmbeddingProviderHash: zero}, 3, 2); err != nil {
			t.Fatal(err)
		}
		downgradeToLegacyIndex(t, raw, d.id, d.title, d.text)
	}
	bootstrap.SyncCorpusStats(ctx, repo, corpusStats)
	bootstrap.SyncVocabulary(ctx, repo, vocabulary)

	hash, _ := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	now := time.Now().UTC()
	if err := repo.CreateUser(ctx, domain.User{ID: "admin1", Username: "admin", PasswordHash: string(hash), IsAdmin: true, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	handler := restapi.New(restapi.Config{
		Search: searchSvc, Admin: repo, SearchIndexRepo: repo, SettingsStore: repo, Embedders: embedders,
		OpSettings: opSettings, Users: repo,
	})
	searchAPI := httptest.NewServer(handler.RoutesSearch())
	defer searchAPI.Close()
	adminAPI := httptest.NewServer(handler.RoutesAdmin())
	defer adminAPI.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	body, _ := json.Marshal(map[string]string{"username": "admin", "password": "pw"})
	resp, err := client.Post(adminAPI.URL+"/login", "application/json", bytes.NewReader(body))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("login: %v %v", resp, err)
	}
	resp.Body.Close()

	type searchResp struct {
		Results []domain.SearchResult `json:"results"`
	}
	search := func(q string) []domain.SearchResult {
		t.Helper()
		resp, err := client.Get(searchAPI.URL + "/search?q=" + url.QueryEscape(q))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("search %q: status %d", q, resp.StatusCode)
		}
		var out searchResp
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return out.Results
	}
	status := func() map[string]any {
		t.Helper()
		resp, err := client.Get(adminAPI.URL + "/admin/api/search-index")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// Before: the index is flagged outdated and non-Latin text has no
	// keyword (BM25) hits -- a result can still surface through the
	// semantic side, but never with a keyword score.
	st := status()
	if st["outdated"] != true || st["outdated_documents"] != float64(len(reindexE2EDocs)) {
		t.Fatalf("status before rebuild = %v", st)
	}
	for _, q := range []string{"普通话", "대한민국"} {
		for _, r := range search(q) {
			if r.BM25Score != 0 {
				t.Errorf("%q has a keyword match before the rebuild: %+v", q, r)
			}
		}
	}

	// Rebuild through the admin API.
	resp, err = client.Post(adminAPI.URL+"/admin/api/search-index/rebuild", "application/json", nil)
	if err != nil || resp.StatusCode != http.StatusAccepted {
		t.Fatalf("rebuild: %v %v", resp, err)
	}
	resp.Body.Close()
	deadline := time.Now().Add(15 * time.Second)
	for status()["in_progress"] == true {
		if time.Now().After(deadline) {
			t.Fatal("rebuild did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
	st = status()
	if st["outdated"] != false || st["documents"] != float64(len(reindexE2EDocs)) || st["failed"] != float64(0) ||
		st["hash_embeddings"] != float64(len(reindexE2EDocs)) || st["completed_version"] != float64(domain.TokenizerVersion) {
		t.Fatalf("status after rebuild = %v", st)
	}
	// The caches catch up on their own timers in production; sync here.
	bootstrap.SyncCorpusStats(ctx, repo, corpusStats)
	bootstrap.SyncVocabulary(ctx, repo, vocabulary)

	// Every script is found, and the right document is first.
	cases := []struct{ query, wantURL string }{
		{"普通话", "https://example.com/zh"},
		{"梨", "https://example.com/zh"}, // a lone CJK character that stands alone in the text
		{"苹果", "https://example.com/zh"},
		{"東京に行く", "https://example.com/ja"},
		{"コーヒー", "https://example.com/ja"},
		{"서울특별시", "https://example.com/ko"},
		{"대한민국", "https://example.com/ko"},
		{"ภาษาไทย", "https://example.com/th"},
		{"ไทย", "https://example.com/th"},
		{"Москва", "https://example.com/ru"},
		{"столица России", "https://example.com/ru"},
		{"العربية", "https://example.com/ar"},
		{"Größe", "https://example.com/de"},
		{"STRASSE Straße", "https://example.com/de"},
		{"Brücke", "https://example.com/de"},
		{"go", "https://example.com/en"}, // two-letter word: dropped by the old byte rule
		{"+apples -home", ""},            // required+excluded on the same doc: nothing
		{"\"普通话\"", "https://example.com/zh"},
		{"＋普通话", "https://example.com/zh"}, // fullwidth operator
	}
	for _, c := range cases {
		results := search(c.query)
		if c.wantURL == "" {
			for _, r := range results {
				if r.BM25Score != 0 {
					t.Errorf("%q: unexpected keyword match %+v", c.query, r)
				}
			}
			continue
		}
		if len(results) == 0 || results[0].URL != c.wantURL {
			t.Errorf("%q: first result = %+v, want %s", c.query, results, c.wantURL)
			continue
		}
		if results[0].BM25Score <= 0 {
			t.Errorf("%q: first result has no keyword score: %+v", c.query, results[0])
		}
		if !strings.Contains(results[0].Snippet, "<mark>") {
			t.Errorf("%q: snippet has no highlight: %q", c.query, results[0].Snippet)
		}
	}

	// Snippets built from CJK text must be valid UTF-8 (byte-window bug).
	for _, r := range search("普通话") {
		if !utf8.ValidString(r.Snippet) || strings.ContainsRune(r.Snippet, '\uFFFD') {
			t.Errorf("snippet contains replacement characters: %q", r.Snippet)
		}
	}

	// German behaves as before: umlauts and the sharp s stay distinct
	// letters, stopwords stay out, accents are not folded.
	postings, err := repo.PostingsForTerms(ctx, []string{"größe", "straße", "über", "uber", "brücke", "die", "und"})
	if err != nil {
		t.Fatal(err)
	}
	for _, term := range []string{"größe", "straße", "brücke"} {
		if len(postings[term]) != 1 {
			t.Errorf("term %q: %d postings, want 1", term, len(postings[term]))
		}
	}
	for _, term := range []string{"uber", "die", "und"} {
		if len(postings[term]) != 0 {
			t.Errorf("term %q must have no postings, got %+v", term, postings[term])
		}
	}
	if len(postings["über"]) != 1 {
		t.Errorf("term \"über\": %d postings, want 1 (accents stay distinct: \"uber\" is a different word)", len(postings["über"]))
	}

	// The hash vectors were refreshed: the Chinese document no longer
	// embeds to the stale zero vector.
	vecs, err := repo.EmbeddingsForDocs(ctx, []string{"zh"}, domain.EmbeddingProviderHash)
	if err != nil {
		t.Fatal(err)
	}
	var norm float64
	for _, v := range vecs["zh"].Vector {
		norm += float64(v) * float64(v)
	}
	if norm == 0 {
		t.Error("hash embedding of the Chinese document is still the stale zero vector")
	}

	// An unsearchable query still gets the honest 400 text.
	resp, err = client.Get(searchAPI.URL + "/search?q=" + url.QueryEscape("a"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("single-letter query: status %d, want 400", resp.StatusCode)
	}
}

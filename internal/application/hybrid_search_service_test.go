package application_test

import (
	"context"
	"errors"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"searchengine/internal/application"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

type fakeSQLRepo struct {
	postings   map[string][]domain.PostingStats
	embeddings map[string][]float32
	// embeddingNorms overrides the norm reported alongside an embedding
	// (which otherwise defaults to domain.VectorNorm of the vector itself,
	// as a real repository's precomputed norm_embedding column would), so
	// a test can inject a norm that doesn't match its vector to prove the
	// service actually consumes the repo-supplied norm rather than quietly
	// recomputing it.
	embeddingNorms map[string]float64
	// pageranks backs EmbeddedVector.PageRank on every embedding fetch (an
	// ID absent here simply reports 0, matching a document that predates
	// any pagerank column value beyond the schema's own bare-0 default).
	pageranks map[string]float64
	docs      map[string]domain.Document
	// vocabulary backs AllTerms, standing in for the full corpus vocabulary
	// a real repository's postings table would report -- used by fuzzy
	// query-term correction tests.
	vocabulary []domain.TermStat
	// postingsDelay, when set, is slept inside PostingsForTerms -- used
	// alongside fakeEmbedder.delay to prove Search runs the BM25 postings
	// fetch and the query embedding call concurrently rather than one
	// after the other.
	postingsDelay time.Duration
	// embeddingsForDocsDelay, when set, is slept inside EmbeddingsForDocs --
	// used alongside a second active provider to prove Search fetches every
	// provider's embeddings concurrently rather than one after the other.
	embeddingsForDocsDelay time.Duration
	// embeddingsForDocsErr, when set, is returned by every EmbeddingsForDocs
	// call -- lets a test prove a real per-provider fetch failure still
	// propagates as a Search error now that the per-provider fetch loop
	// runs concurrently via goroutines/a channel rather than a plain loop.
	embeddingsForDocsErr error
	// sampleEmbeddingsErr mirrors embeddingsForDocsErr for the brute-force
	// sample fallback's own error path inside that same goroutine.
	sampleEmbeddingsErr error

	// documentsByIDsCalls lets tests assert the N+1 fix actually took:
	// DocumentsByIDs must be called at most once per Search() phase
	// (constraint filtering, then hydration) rather than once per
	// candidate/result.
	documentsByIDsCalls int
	// documentsByIDsSortedCalls counts DocumentsByIDsSortedByCrawledAt calls
	// separately from documentsByIDsCalls, so a recency-sort test can assert
	// it went through the ordered fetch (and never plain DocumentsByIDs, nor
	// a second fetch during hydration) rather than sorting in Go.
	documentsByIDsSortedCalls int
	// postingsForTermsCalls lets tests assert PostingsForTerms is called at
	// most once per Search() (one batched query across every unique query
	// term) rather than once per term.
	postingsForTermsCalls int
	// postingsForTermsArgs records the terms slice passed on each call, so
	// a multi-term query test can assert every term was actually requested
	// in that single batched call.
	postingsForTermsArgs [][]string
	// documentIDsByHostCalls lets a test assert a site: query actually
	// consulted the host lookup (rather than relying solely on the bounded
	// BM25/semantic candidate set, which -- pre-fix -- could silently miss a
	// site: match that wasn't a strong BM25/semantic hit).
	documentIDsByHostCalls int
	// existingIDs, existingIDsErr, existingIDsCalls and existingIDsArgs back
	// ExistingDocumentIDs: the IDs reported as indexed (besides docs), a
	// forced error, and a record of each call's ID batch.
	existingIDs      map[string]bool
	existingIDsErr   error
	existingIDsCalls int
	existingIDsArgs  [][]string
	// resolveAliasHostsResult maps a requested site host to the actual host
	// of its canonical document, standing in for a document_aliases join --
	// a host absent here simply resolves to nothing, mirroring a host with
	// no matching alias row. resolveAliasHostsArgs records each call's hosts
	// argument, so a test can assert both parsed.Sites and
	// parsed.ExcludedSites were actually resolved.
	resolveAliasHostsResult map[string]string
	resolveAliasHostsCalls  int
	resolveAliasHostsArgs   [][]string
	// hostsIndexedResult backs HostsIndexed's return value; hostsIndexedErr
	// lets a test drive its error path; hostsIndexedCalls counts how many
	// times it was actually called (and, cumulatively, with how many hosts)
	// so a test can assert FollowIndexedDomains only looks up what it
	// hasn't already cached.
	hostsIndexedResult map[string]bool
	hostsIndexedErr    error
	hostsIndexedCalls  int
	hostsIndexedArgs   [][]string

	// annOK/annMatches/annErr let a test drive TopSemanticMatches' three
	// possible outcomes -- ANN unavailable (annOK false, the zero value),
	// ANN available with a given result set (annOK true, annMatches), or
	// the ANN query itself failing (annErr) -- without a real Postgres
	// connection. topSemanticMatchesCalls/sampleEmbeddingsCalls let a test
	// assert which path the service actually took.
	annOK                   bool
	annMatches              map[string]domain.EmbeddedVector
	annErr                  error
	topSemanticMatchesCalls int
	sampleEmbeddingsCalls   int

	// embeddingsForDocsProviders/sampleEmbeddingsProviders/
	// topSemanticMatchesProviders record, in call order, the provider
	// argument each method was called with -- a multi-provider search calls
	// each of these once per active provider, so a test can assert Search
	// queried every provider EmbeddingSearchWeights actually names, in
	// addition to a single-provider test asserting the one active provider
	// (rather than a hardcoded value).
	embeddingsForDocsProviders []string
	// embeddingsForDocsIDs records, in call order, the ids slice each
	// EmbeddingsForDocs call was made with -- lets a test assert the
	// SemanticRescoreCap fix actually bounds this list rather than passing
	// every BM25 hit through uncapped.
	embeddingsForDocsIDs        [][]string
	sampleEmbeddingsProviders   []string
	topSemanticMatchesProviders []string

	// embeddingsByProvider, when non-nil, backs EmbeddingsForDocs/
	// SampleEmbeddings with per-provider vectors (embeddingsByProvider[provider][docID])
	// instead of the single flat embeddings map every other test uses --
	// needed to prove a weighted multi-provider blend actually combines
	// independent per-provider similarity scores rather than reading the
	// same vectors for every provider.
	embeddingsByProvider map[string]map[string][]float32

	// providerFetchMu guards every field EmbeddingsForDocs/SampleEmbeddings/
	// TopSemanticMatches touch -- Search now runs one goroutine per active
	// provider for these three, so a multi-provider test hits this fake
	// concurrently, unlike every other method here.
	providerFetchMu sync.Mutex
}

// TopSemanticMatches mimics ports.SQLRepository's ANN entry point: reports
// unavailable (ok=false, nil error) unless the test explicitly configured
// annOK, exactly like a repository whose EnableANN never succeeded.
func (r *fakeSQLRepo) TopSemanticMatches(_ context.Context, _ []float32, _ int, provider string) (map[string]domain.EmbeddedVector, bool, error) {
	r.providerFetchMu.Lock()
	r.topSemanticMatchesCalls++
	r.topSemanticMatchesProviders = append(r.topSemanticMatchesProviders, provider)
	r.providerFetchMu.Unlock()
	if r.annErr != nil {
		return nil, false, r.annErr
	}
	if !r.annOK {
		return nil, false, nil
	}
	return r.annMatches, true, nil
}

func (r *fakeSQLRepo) SaveDocument(context.Context, domain.Document, map[string][]float32, int, int) error {
	return nil
}

// PostingsForTerms mimics a batched "WHERE term IN (...)" fetch: only
// requested terms come back, and only those actually present.
func (r *fakeSQLRepo) PostingsForTerms(_ context.Context, terms []string) (map[string][]domain.PostingStats, error) {
	if r.postingsDelay > 0 {
		time.Sleep(r.postingsDelay)
	}
	r.postingsForTermsCalls++
	r.postingsForTermsArgs = append(r.postingsForTermsArgs, terms)
	out := make(map[string][]domain.PostingStats, len(terms))
	for _, term := range terms {
		if p, ok := r.postings[term]; ok {
			out[term] = p
		}
	}
	return out, nil
}
func (r *fakeSQLRepo) CorpusStats(context.Context) (int, float64, error) { return 2, 10, nil }
func (r *fakeSQLRepo) VocabularyStats(context.Context, int, int, string, string, string) (int, int, []domain.TermStat, error) {
	return 0, 0, nil, nil
}
func (r *fakeSQLRepo) AllTerms(context.Context) ([]domain.TermStat, error) {
	return r.vocabulary, nil
}

// EmbeddingsForDocs mimics a batched "WHERE id IN (...)" fetch: only the
// requested IDs come back, and only those actually present. Each vector's
// norm is computed on the way out, standing in for a real repository's
// precomputed norm_embedding column.
func (r *fakeSQLRepo) EmbeddingsForDocs(_ context.Context, ids []string, provider string) (map[string]domain.EmbeddedVector, error) {
	if r.embeddingsForDocsDelay > 0 {
		time.Sleep(r.embeddingsForDocsDelay)
	}
	r.providerFetchMu.Lock()
	r.embeddingsForDocsProviders = append(r.embeddingsForDocsProviders, provider)
	r.embeddingsForDocsIDs = append(r.embeddingsForDocsIDs, append([]string(nil), ids...))
	r.providerFetchMu.Unlock()
	if r.embeddingsForDocsErr != nil {
		return nil, r.embeddingsForDocsErr
	}
	src := r.embeddingsSource(provider)
	out := make(map[string]domain.EmbeddedVector)
	for _, id := range ids {
		if v, ok := src[id]; ok {
			out[id] = domain.EmbeddedVector{Vector: v, Norm: r.normFor(id, v), PageRank: r.pageranks[id]}
		}
	}
	return out, nil
}

// embeddingsSource returns provider's own vector set when embeddingsByProvider
// is in use, otherwise the single flat embeddings map every other test uses.
func (r *fakeSQLRepo) embeddingsSource(provider string) map[string][]float32 {
	if r.embeddingsByProvider != nil {
		return r.embeddingsByProvider[provider]
	}
	return r.embeddings
}

// normFor returns the injected override norm for id if embeddingNorms sets
// one, otherwise domain.VectorNorm(v) -- standing in for a real
// repository's precomputed norm_embedding column.
func (r *fakeSQLRepo) normFor(id string, v []float32) float64 {
	if r.embeddingNorms != nil {
		if n, ok := r.embeddingNorms[id]; ok {
			return n
		}
	}
	return domain.VectorNorm(v)
}

// SampleEmbeddings mimics a bounded "ORDER BY id LIMIT limit" query, so
// tests exercising a small pool size can rely on a deterministic subset.
func (r *fakeSQLRepo) SampleEmbeddings(_ context.Context, limit int, provider string) (map[string]domain.EmbeddedVector, error) {
	r.providerFetchMu.Lock()
	r.sampleEmbeddingsCalls++
	r.sampleEmbeddingsProviders = append(r.sampleEmbeddingsProviders, provider)
	r.providerFetchMu.Unlock()
	if r.sampleEmbeddingsErr != nil {
		return nil, r.sampleEmbeddingsErr
	}
	if limit <= 0 {
		return map[string]domain.EmbeddedVector{}, nil
	}
	src := r.embeddingsSource(provider)
	ids := make([]string, 0, len(src))
	for id := range src {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	if limit < len(ids) {
		ids = ids[:limit]
	}
	out := make(map[string]domain.EmbeddedVector, len(ids))
	for _, id := range ids {
		out[id] = domain.EmbeddedVector{Vector: src[id], Norm: r.normFor(id, src[id]), PageRank: r.pageranks[id]}
	}
	return out, nil
}

// DocumentsByIDs mimics a batched "WHERE id IN (...)" fetch: an ID with no
// matching document is simply absent from the result, never an error.
func (r *fakeSQLRepo) DocumentsByIDs(_ context.Context, ids []string) (map[string]domain.Document, error) {
	r.documentsByIDsCalls++
	out := make(map[string]domain.Document)
	for _, id := range ids {
		if doc, ok := r.docs[id]; ok {
			out[id] = doc
		}
	}
	return out, nil
}

// DocumentsByIDsSortedByCrawledAt mimics the real repository's
// idx_documents_crawled_at-backed "ORDER BY crawled_at DESC, id ASC" query:
// same missing-ID-is-omitted contract as DocumentsByIDs, but returned as a
// slice already in that order, so the service under test never needs to
// sort it itself.
func (r *fakeSQLRepo) DocumentsByIDsSortedByCrawledAt(_ context.Context, ids []string) ([]domain.Document, error) {
	r.documentsByIDsSortedCalls++
	docs := make([]domain.Document, 0, len(ids))
	for _, id := range ids {
		if doc, ok := r.docs[id]; ok {
			docs = append(docs, doc)
		}
	}
	sort.Slice(docs, func(i, j int) bool {
		if docs[i].CrawledAt.Equal(docs[j].CrawledAt) {
			return docs[i].ID < docs[j].ID
		}
		return docs[i].CrawledAt.After(docs[j].CrawledAt)
	})
	return docs, nil
}

// DocumentIDsByHost mimics the real repository's idx_documents_host-backed
// lookup: an exact host match or a subdomain of one of hosts, mirroring
// domain.ParsedQuery.SiteAllowed's own matching rule.
func (r *fakeSQLRepo) DocumentIDsByHost(_ context.Context, hosts []string) ([]string, error) {
	r.documentIDsByHostCalls++
	var ids []string
	for id, doc := range r.docs {
		u, err := url.Parse(doc.URL)
		if err != nil {
			continue
		}
		host := u.Hostname()
		for _, h := range hosts {
			if host == h || strings.HasSuffix(host, "."+h) {
				ids = append(ids, id)
				break
			}
		}
	}
	return ids, nil
}

// ResolveAliasHosts mimics the real repository's document_aliases join:
// each requested host resolves to its configured canonical host (or nothing,
// if resolveAliasHostsResult has no entry for it).
func (r *fakeSQLRepo) ResolveAliasHosts(_ context.Context, hosts []string) ([]string, error) {
	r.resolveAliasHostsCalls++
	r.resolveAliasHostsArgs = append(r.resolveAliasHostsArgs, hosts)
	var out []string
	for _, h := range hosts {
		if canon, ok := r.resolveAliasHostsResult[h]; ok {
			out = append(out, canon)
		}
	}
	return out, nil
}

// HostsIndexed mimics the real repository's exact-or-subdomain host match
// (same rule as DocumentIDsByHost above), backed by hostsIndexedResult
// rather than r.docs, so a test can drive a specific result independent of
// whatever documents it also set up.
func (r *fakeSQLRepo) HostsIndexed(_ context.Context, hosts []string) (map[string]bool, error) {
	r.hostsIndexedCalls++
	r.hostsIndexedArgs = append(r.hostsIndexedArgs, hosts)
	if r.hostsIndexedErr != nil {
		return nil, r.hostsIndexedErr
	}
	result := make(map[string]bool, len(hosts))
	for _, h := range hosts {
		result[h] = r.hostsIndexedResult[h]
	}
	return result, nil
}

// ExistingDocumentIDs reports the IDs in existingIDs (or in docs) as
// indexed, recording each call's argument; existingIDsErr drives the error
// path.
func (r *fakeSQLRepo) ExistingDocumentIDs(_ context.Context, ids []string) (map[string]bool, error) {
	r.existingIDsCalls++
	r.existingIDsArgs = append(r.existingIDsArgs, ids)
	if r.existingIDsErr != nil {
		return nil, r.existingIDsErr
	}
	result := make(map[string]bool, len(ids))
	for _, id := range ids {
		if _, ok := r.docs[id]; ok || r.existingIDs[id] {
			result[id] = true
		}
	}
	return result, nil
}

// ExistingDocumentPaths is a no-op stub -- no test here exercises
// PrioritizeUnindexed's path tier, only sql_crawler_service_test.go does
// (via recordingSQLRepo, which overrides this).
func (r *fakeSQLRepo) ExistingDocumentPaths(context.Context, []string) (map[string]bool, error) {
	return nil, nil
}

func (r *fakeSQLRepo) ListDocuments(context.Context, int, string) ([]domain.IndexedDocument, error) {
	return nil, nil
}
func (r *fakeSQLRepo) DeleteDocument(context.Context, string) error { return nil }
func (r *fakeSQLRepo) RecordDocumentAlias(context.Context, string, string, string) error {
	return nil
}

type fakeEmbedder struct {
	vec []float32
	// delay, when set, is slept inside Embed -- see
	// fakeSQLRepo.postingsDelay's identical doc comment.
	delay time.Duration
}

func (e *fakeEmbedder) Embed(context.Context, string) ([]float32, error) {
	if e.delay > 0 {
		time.Sleep(e.delay)
	}
	return e.vec, nil
}
func (e *fakeEmbedder) Dimensions() int { return len(e.vec) }

func TestHybridSearch_CombinesBM25AndSemantic(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {{DocID: "1", TermFreq: 5, DocLength: 10, DocFreq: 1, TotalDocs: 2, AvgDocLen: 10}},
		},
		embeddings: map[string][]float32{
			"1": {1, 0}, "2": {0, 1},
		},
		docs: map[string]domain.Document{
			"1": {ID: "1", URL: "http://a", Title: "Katzen", Text: "Katzen sind toll"},
			"2": {ID: "2", URL: "http://b", Title: "Hunde", Text: "Hunde sind toll"},
		},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}

	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(2, 10), nil)
	results, err := svc.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) == 0 || results[0].DocID != "1" {
		t.Errorf("expected doc 1 first (BM25+semantic), got %+v", results)
	}
}

// TestHybridSearch_ResultsCarryTuningParamsAndBM25Breakdown verifies the
// admin score-breakdown diagnostics (Alpha/K1/B, NormBM25, and the per-term
// BM25Terms) actually reach the returned HybridResult, not just FinalScore.
func TestHybridSearch_ResultsCarryTuningParamsAndBM25Breakdown(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {{DocID: "1", TermFreq: 5, DocLength: 10, DocFreq: 1, TotalDocs: 2, AvgDocLen: 10}},
		},
		embeddings: map[string][]float32{"1": {1, 0}, "2": {0, 1}},
		docs: map[string]domain.Document{
			"1": {ID: "1", URL: "http://a", Title: "Katzen", Text: "Katzen sind toll"},
			"2": {ID: "2", URL: "http://b", Title: "Hunde", Text: "Hunde sind toll"},
		},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	settings := domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B)
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, settings, nil, nil, domain.NewCorpusStatsCache(2, 10), nil)

	results, err := svc.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) == 0 || results[0].DocID != "1" {
		t.Fatalf("expected doc 1 first, got %+v", results)
	}
	got := results[0]
	if got.Alpha != 0.5 || got.K1 != domain.DefaultBM25K1 || got.B != domain.DefaultBM25B {
		t.Errorf("expected the tuning params in effect carried onto the result, got %+v", got)
	}
	if got.NormBM25 != 1.0 {
		t.Errorf("expected NormBM25=1.0 for the batch's only BM25 hit, got %v", got.NormBM25)
	}
	if len(got.BM25Terms) != 1 || got.BM25Terms[0].Term != "katzen" || got.BM25Terms[0].TermFreq != 5 {
		t.Errorf("expected a 1-term BM25 breakdown for 'katzen', got %+v", got.BM25Terms)
	}
	// doc 2 never matched any query term via BM25 -- a purely semantic
	// candidate, so its breakdown must be empty rather than fabricated.
	for _, r := range results {
		if r.DocID == "2" && len(r.BM25Terms) != 0 {
			t.Errorf("expected doc 2 (no BM25 hits) to have an empty breakdown, got %+v", r.BM25Terms)
		}
	}
}

// TestHybridSearch_PageRankWeightSetsNormalizedPageRankOnResults verifies
// NormalizedPageRank (surfaced to the admin debug view) reflects the actual
// per-batch normalization the blend itself uses, not just PageRank's raw
// value carried through untouched.
func TestHybridSearch_PageRankWeightSetsNormalizedPageRankOnResults(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {
				{DocID: "1", TermFreq: 5, DocLength: 10, DocFreq: 1, TotalDocs: 2, AvgDocLen: 10},
				{DocID: "2", TermFreq: 5, DocLength: 10, DocFreq: 1, TotalDocs: 2, AvgDocLen: 10},
			},
		},
		embeddings: map[string][]float32{"1": {1, 0}, "2": {1, 0}},
		pageranks:  map[string]float64{"1": 0.8, "2": 0.4},
		docs: map[string]domain.Document{
			"1": {ID: "1", URL: "http://a", Title: "Katzen", Text: "Katzen sind toll"},
			"2": {ID: "2", URL: "http://b", Title: "Katzen 2", Text: "Katzen sind toll"},
		},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	settings := domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B)
	settings.SetPageRankWeight(0.3)
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, settings, nil, nil, domain.NewCorpusStatsCache(2, 10), nil)

	results, err := svc.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	byID := make(map[string]domain.HybridResult, len(results))
	for _, r := range results {
		byID[r.DocID] = r
	}
	if byID["1"].NormalizedPageRank != 1.0 {
		t.Errorf("expected doc 1 (this batch's max PageRank) normalized to 1.0, got %v", byID["1"].NormalizedPageRank)
	}
	if byID["2"].NormalizedPageRank != 0.5 {
		t.Errorf("expected doc 2 (half the batch's max) normalized to 0.5, got %v", byID["2"].NormalizedPageRank)
	}
	if byID["1"].PageRankWeight != 0.3 || byID["2"].PageRankWeight != 0.3 {
		t.Errorf("expected the configured PageRankWeight carried onto every result, got %+v", results)
	}
}

// TestHybridSearch_NonPositiveTopKDefaultsToTen proves Search's own
// internal fallback (independent of the HTTP layer's intQueryParam
// default): a caller passing TopK<=0 directly still gets a sane result
// count rather than zero results or an error.
func TestHybridSearch_NonPositiveTopKDefaultsToTen(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {{DocID: "1", TermFreq: 5, DocLength: 10, DocFreq: 1, TotalDocs: 1, AvgDocLen: 10}},
		},
		embeddings: map[string][]float32{"1": {1, 0}},
		docs:       map[string]domain.Document{"1": {ID: "1", URL: "http://a", Title: "Katzen", Text: "Katzen sind toll"}},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(1, 10), nil)

	results, err := svc.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 0})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 {
		t.Errorf("expected the single matching doc back with a non-positive TopK, got %+v", results)
	}
}

// TestHybridSearch_DuplicateQueryTermsCountedOnce proves the query-term
// dedup loop: a query repeating the same term must not fetch or score
// its postings more than once.
func TestHybridSearch_DuplicateQueryTermsCountedOnce(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {{DocID: "1", TermFreq: 5, DocLength: 10, DocFreq: 1, TotalDocs: 1, AvgDocLen: 10}},
		},
		embeddings: map[string][]float32{"1": {1, 0}},
		docs:       map[string]domain.Document{"1": {ID: "1", URL: "http://a", Title: "Katzen", Text: "Katzen sind toll"}},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(1, 10), nil)

	if _, err := svc.Search(context.Background(), "katzen katzen katzen", ports.SearchQuery{TopK: 10}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(repo.postingsForTermsArgs) != 1 || len(repo.postingsForTermsArgs[0]) != 1 {
		t.Errorf("expected the repeated term deduped to a single-term batched call, got %+v", repo.postingsForTermsArgs)
	}
}

func TestHybridSearch_FindsSemanticOnlyMatch(t *testing.T) {
	repo := &fakeSQLRepo{
		postings:   map[string][]domain.PostingStats{"quantenphysik": {}},
		embeddings: map[string][]float32{"2": {1, 0}},
		docs:       map[string]domain.Document{"2": {ID: "2", URL: "http://b", Title: "Physik", Text: "Physik-Artikel"}},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}

	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.3, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, nil, nil)
	results, err := svc.Search(context.Background(), "quantenphysik", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 || results[0].DocID != "2" {
		t.Errorf("expected purely semantic match found, got %+v", results)
	}
}

func TestHybridSearch_EmptyQueryRejected(t *testing.T) {
	svc := application.NewHybridSearchService(&fakeSQLRepo{}, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: &fakeEmbedder{}}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, nil, nil)
	_, err := svc.Search(context.Background(), "   ", ports.SearchQuery{TopK: 10})
	if err == nil || err.Error() != "query must not be empty" {
		t.Errorf("expected the blank-query error, got %v", err)
	}
}

// A non-blank query the tokenizer reduces to nothing (single letters,
// stopwords, symbols, exclusions only) gets an honest message instead of
// claiming the query was empty.
func TestHybridSearch_UnsearchableQueryExplainsWhy(t *testing.T) {
	svc := application.NewHybridSearchService(&fakeSQLRepo{}, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: &fakeEmbedder{}}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, nil, nil)
	for _, q := range []string{"a", "я", "ü", "the", "-hund", "😀", "..."} {
		_, err := svc.Search(context.Background(), q, ports.SearchQuery{TopK: 10})
		if err == nil || !strings.Contains(err.Error(), "no searchable terms") || !strings.Contains(err.Error(), "at least 2 characters") {
			t.Errorf("query %q: expected the no-searchable-terms error, got %v", q, err)
		}
	}
}

func TestHybridSearch_RequiredWordFiltersOutNonMatching(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {
				{DocID: "1", TermFreq: 1, DocLength: 10, DocFreq: 2, TotalDocs: 2, AvgDocLen: 10},
				{DocID: "2", TermFreq: 1, DocLength: 10, DocFreq: 2, TotalDocs: 2, AvgDocLen: 10},
			},
		},
		embeddings: map[string][]float32{"1": {1, 0}, "2": {1, 0}},
		docs: map[string]domain.Document{
			"1": {ID: "1", URL: "http://a", Title: "Katzen", Text: "Katzen sind haustiere"},
			"2": {ID: "2", URL: "http://b", Title: "Katzen", Text: "Katzen im Zoo"},
		},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(2, 10), nil)

	results, err := svc.Search(context.Background(), "katzen +haustiere", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 || results[0].DocID != "1" {
		t.Errorf("expected only doc 1 (has 'haustiere'), got %+v", results)
	}
}

func TestHybridSearch_ExcludedWordFiltersOutMatching(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {
				{DocID: "1", TermFreq: 1, DocLength: 10, DocFreq: 2, TotalDocs: 2, AvgDocLen: 10},
				{DocID: "2", TermFreq: 1, DocLength: 10, DocFreq: 2, TotalDocs: 2, AvgDocLen: 10},
			},
		},
		embeddings: map[string][]float32{"1": {1, 0}, "2": {1, 0}},
		docs: map[string]domain.Document{
			"1": {ID: "1", URL: "http://a", Title: "Katzen", Text: "Katzen sind haustiere"},
			"2": {ID: "2", URL: "http://b", Title: "Katzen", Text: "Katzen im Zoo"},
		},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(2, 10), nil)

	results, err := svc.Search(context.Background(), "katzen -zoo", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 || results[0].DocID != "1" {
		t.Errorf("expected only doc 1 (excludes 'zoo'), got %+v", results)
	}
}

func TestHybridSearch_PhraseFiltersOutNonMatching(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {
				{DocID: "1", TermFreq: 1, DocLength: 10, DocFreq: 2, TotalDocs: 2, AvgDocLen: 10},
				{DocID: "2", TermFreq: 1, DocLength: 10, DocFreq: 2, TotalDocs: 2, AvgDocLen: 10},
			},
		},
		embeddings: map[string][]float32{"1": {1, 0}, "2": {1, 0}},
		docs: map[string]domain.Document{
			"1": {ID: "1", URL: "http://a", Title: "Katzen", Text: "Katzen sind sehr verspielt"},
			"2": {ID: "2", URL: "http://b", Title: "Katzen", Text: "Katzen sind manchmal verspielt"},
		},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(2, 10), nil)

	results, err := svc.Search(context.Background(), `katzen "sehr verspielt"`, ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 || results[0].DocID != "1" {
		t.Errorf("expected only doc 1 (exact phrase), got %+v", results)
	}
}

func TestHybridSearch_ConstraintDocumentFetchErrorSkipsCandidate(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {{DocID: "1", TermFreq: 1, DocLength: 10, DocFreq: 1, TotalDocs: 1, AvgDocLen: 10}},
		},
		embeddings: map[string][]float32{"1": {1, 0}},
		// No docs["1"] entry: the batched DocumentsByIDs fetch below
		// simply won't return it, exactly as if the document had been
		// deleted concurrently -- the candidate should be dropped rather
		// than failing the whole search.
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(1, 10), nil)

	results, err := svc.Search(context.Background(), "katzen +erforderlich", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 0 {
		t.Errorf("expected the candidate to be dropped when its document can't be fetched, got %+v", results)
	}
}

func TestHybridSearch_BlockedDomainExcludesDocument(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {
				{DocID: "1", TermFreq: 1, DocLength: 10, DocFreq: 2, TotalDocs: 2, AvgDocLen: 10},
				{DocID: "2", TermFreq: 1, DocLength: 10, DocFreq: 2, TotalDocs: 2, AvgDocLen: 10},
			},
		},
		embeddings: map[string][]float32{"1": {1, 0}, "2": {1, 0}},
		docs: map[string]domain.Document{
			"1": {ID: "1", URL: "https://spammy.example/a", Title: "Katzen", Text: "Katzen sind toll"},
			"2": {ID: "2", URL: "https://ok.example/b", Title: "Katzen", Text: "Katzen sind toll"},
		},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	overrides := domain.NewRankingOverrides(domain.RankingOverridesValues{BlockedDomains: []string{"spammy.example"}})
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, overrides, domain.NewCorpusStatsCache(2, 10), nil)

	results, err := svc.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 || results[0].DocID != "2" {
		t.Errorf("expected only doc 2 (doc 1 on a blocked domain), got %+v", results)
	}
}

func TestHybridSearch_BlockedTermExcludesDocument(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {
				{DocID: "1", TermFreq: 1, DocLength: 10, DocFreq: 2, TotalDocs: 2, AvgDocLen: 10},
				{DocID: "2", TermFreq: 1, DocLength: 10, DocFreq: 2, TotalDocs: 2, AvgDocLen: 10},
			},
		},
		embeddings: map[string][]float32{"1": {1, 0}, "2": {1, 0}},
		docs: map[string]domain.Document{
			"1": {ID: "1", URL: "http://a", Title: "Katzen", Text: "Katzen und Casino"},
			"2": {ID: "2", URL: "http://b", Title: "Katzen", Text: "Katzen im Zoo"},
		},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	overrides := domain.NewRankingOverrides(domain.RankingOverridesValues{BlockedTerms: []string{"casino"}})
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, overrides, domain.NewCorpusStatsCache(2, 10), nil)

	results, err := svc.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 || results[0].DocID != "2" {
		t.Errorf("expected only doc 2 (doc 1 contains a blocked term), got %+v", results)
	}
}

func TestHybridSearch_BoostedDomainReordersResults(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {
				{DocID: "1", TermFreq: 3, DocLength: 10, DocFreq: 2, TotalDocs: 2, AvgDocLen: 10},
				{DocID: "2", TermFreq: 1, DocLength: 10, DocFreq: 2, TotalDocs: 2, AvgDocLen: 10},
			},
		},
		embeddings: map[string][]float32{"1": {1, 0}, "2": {1, 0}},
		docs: map[string]domain.Document{
			"1": {ID: "1", URL: "https://ok.example/a", Title: "Katzen", Text: "Katzen Katzen Katzen"},
			"2": {ID: "2", URL: "https://trusted.example/b", Title: "Katzen", Text: "Katzen sind toll"},
		},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}

	// Without any boost, doc 1's higher term frequency ranks it first.
	plainSvc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(1.0, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(2, 10), nil)
	plainResults, err := plainSvc.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(plainResults) != 2 || plainResults[0].DocID != "1" {
		t.Fatalf("expected doc 1 first without boosting, got %+v", plainResults)
	}

	overrides := domain.NewRankingOverrides(domain.RankingOverridesValues{BoostedDomains: map[string]float64{"trusted.example": 10.0}})
	boostedSvc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(1.0, domain.DefaultBM25K1, domain.DefaultBM25B), nil, overrides, domain.NewCorpusStatsCache(2, 10), nil)
	boostedResults, err := boostedSvc.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(boostedResults) != 2 || boostedResults[0].DocID != "2" {
		t.Errorf("expected doc 2 boosted to first place, got %+v", boostedResults)
	}
}

func TestHybridSearch_NilOverridesBehavesUnrestricted(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {{DocID: "1", TermFreq: 1, DocLength: 10, DocFreq: 1, TotalDocs: 1, AvgDocLen: 10}},
		},
		embeddings: map[string][]float32{"1": {1, 0}},
		docs:       map[string]domain.Document{"1": {ID: "1", URL: "http://a", Title: "Katzen", Text: "Katzen sind toll"}},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(1, 10), nil)

	results, err := svc.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 || results[0].DocID != "1" {
		t.Errorf("expected doc 1 unaffected by a nil overrides pointer, got %+v", results)
	}
}

func TestHybridSearch_SiteFilterExcludesNonMatchingHost(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {
				{DocID: "1", TermFreq: 1, DocLength: 10, DocFreq: 2, TotalDocs: 2, AvgDocLen: 10},
				{DocID: "2", TermFreq: 1, DocLength: 10, DocFreq: 2, TotalDocs: 2, AvgDocLen: 10},
			},
		},
		embeddings: map[string][]float32{"1": {1, 0}, "2": {1, 0}},
		docs: map[string]domain.Document{
			"1": {ID: "1", URL: "https://example.com/a", Title: "Katzen", Text: "Katzen sind toll"},
			"2": {ID: "2", URL: "https://other.example/b", Title: "Katzen", Text: "Katzen sind toll"},
		},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(2, 10), nil)

	results, err := svc.Search(context.Background(), "katzen site:example.com", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 || results[0].DocID != "1" {
		t.Errorf("expected only doc 1 (matches site:example.com), got %+v", results)
	}
}

func TestHybridSearch_SiteFilterAllowsSubdomain(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {{DocID: "1", TermFreq: 1, DocLength: 10, DocFreq: 1, TotalDocs: 1, AvgDocLen: 10}},
		},
		embeddings: map[string][]float32{"1": {1, 0}},
		docs: map[string]domain.Document{
			"1": {ID: "1", URL: "https://www.example.com/a", Title: "Katzen", Text: "Katzen sind toll"},
		},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(1, 10), nil)

	results, err := svc.Search(context.Background(), "katzen site:example.com", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 || results[0].DocID != "1" {
		t.Errorf("expected doc 1 (www.example.com is a subdomain of example.com), got %+v", results)
	}
}

// TestHybridSearch_SiteFilterFindsMatchOutsideBoundedCandidatePool guards
// against a real regression: bounding the semantic candidate pool (see
// TestHybridSearch_SemanticCandidatePoolSizeBoundsSampledCandidates) means a
// site: match that is neither a BM25 hit for the query's other terms nor
// within the small sampled pool would otherwise vanish from the results
// entirely -- exactly what happened in production for "site:example.com
// test" once the pool bound shipped. Doc "site-match" matches neither
// query term ("widgets") nor is in the size-1 sample pool (SampleEmbeddings
// sorts by ID and "other-a"/"other-b" both sort before "site-match"), so it
// must be found via the DocumentIDsByHost lookup instead.
func TestHybridSearch_SiteFilterFindsMatchOutsideBoundedCandidatePool(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"widgets": {
				{DocID: "other-a", TermFreq: 1, DocLength: 10, DocFreq: 2, TotalDocs: 3, AvgDocLen: 10},
				{DocID: "other-b", TermFreq: 1, DocLength: 10, DocFreq: 2, TotalDocs: 3, AvgDocLen: 10},
			},
		},
		embeddings: map[string][]float32{
			"other-a":    {1, 0},
			"other-b":    {1, 0},
			"site-match": {0, 1},
		},
		docs: map[string]domain.Document{
			"other-a":    {ID: "other-a", URL: "https://elsewhere.example/a", Title: "Widgets", Text: "Widgets galore"},
			"other-b":    {ID: "other-b", URL: "https://elsewhere.example/b", Title: "Widgets", Text: "Widgets galore"},
			"site-match": {ID: "site-match", URL: "https://example.com/about", Title: "About", Text: "No relevant terms here"},
		},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	opSettings := domain.NewOperationalSettings(domain.OperationalSettingsValues{SemanticCandidatePoolSize: 1, EmbeddingSearchWeights: map[string]float64{domain.EmbeddingProviderHash: 1}})
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), opSettings, nil, domain.NewCorpusStatsCache(3, 10), nil)

	results, err := svc.Search(context.Background(), "widgets site:example.com", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repo.documentIDsByHostCalls != 1 {
		t.Errorf("expected exactly one DocumentIDsByHost call, got %d", repo.documentIDsByHostCalls)
	}
	if len(results) != 1 || results[0].DocID != "site-match" {
		t.Errorf("expected only doc site-match (site:example.com), got %+v", results)
	}
}

// TestHybridSearch_SiteFilterMatchesAliasedHost guards against a real
// regression: after a content-dedup merge (or a www fold), a document's own
// host can differ entirely from an alias host a user still types in a site:
// filter. domain.ParsedQuery.SiteAllowed compares the candidate's own host,
// so without resolving site: through document_aliases first, this document
// would be silently dropped even though it's an exact BM25 hit.
func TestHybridSearch_SiteFilterMatchesAliasedHost(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"widgets": {{DocID: "site-match", TermFreq: 1, DocLength: 10, DocFreq: 1, TotalDocs: 1, AvgDocLen: 10}},
		},
		embeddings: map[string][]float32{"site-match": {1, 0}},
		docs: map[string]domain.Document{
			"site-match": {ID: "site-match", URL: "https://canonical.example/about", Title: "Widgets", Text: "Widgets galore"},
		},
		resolveAliasHostsResult: map[string]string{"old.example": "canonical.example"},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(1, 10), nil)

	results, err := svc.Search(context.Background(), "widgets site:old.example", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repo.resolveAliasHostsCalls != 1 {
		t.Errorf("expected exactly one ResolveAliasHosts call, got %d", repo.resolveAliasHostsCalls)
	}
	if len(results) != 1 || results[0].DocID != "site-match" {
		t.Errorf("expected doc site-match (old.example aliases to its real host canonical.example), got %+v", results)
	}
}

// TestHybridSearch_ExcludedSiteFilterExcludesAliasedHost is the -site:
// counterpart of TestHybridSearch_SiteFilterMatchesAliasedHost: a document
// whose real host is only reachable from the excluded value via an alias
// must still be excluded.
func TestHybridSearch_ExcludedSiteFilterExcludesAliasedHost(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"widgets": {{DocID: "site-match", TermFreq: 1, DocLength: 10, DocFreq: 1, TotalDocs: 1, AvgDocLen: 10}},
		},
		embeddings: map[string][]float32{"site-match": {1, 0}},
		docs: map[string]domain.Document{
			"site-match": {ID: "site-match", URL: "https://canonical.example/about", Title: "Widgets", Text: "Widgets galore"},
		},
		resolveAliasHostsResult: map[string]string{"old.example": "canonical.example"},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(1, 10), nil)

	results, err := svc.Search(context.Background(), "widgets -site:old.example", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repo.resolveAliasHostsCalls != 1 {
		t.Errorf("expected exactly one ResolveAliasHosts call, got %d", repo.resolveAliasHostsCalls)
	}
	if len(results) != 0 {
		t.Errorf("expected doc site-match to be excluded (old.example aliases to its real host canonical.example), got %+v", results)
	}
}

func TestHybridSearch_RecencySortOrdersByCrawledAtDescending(t *testing.T) {
	oldest := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	middle := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	newest := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {
				{DocID: "1", TermFreq: 5, DocLength: 10, DocFreq: 3, TotalDocs: 3, AvgDocLen: 10},
				{DocID: "2", TermFreq: 1, DocLength: 10, DocFreq: 3, TotalDocs: 3, AvgDocLen: 10},
				{DocID: "3", TermFreq: 1, DocLength: 10, DocFreq: 3, TotalDocs: 3, AvgDocLen: 10},
			},
		},
		embeddings: map[string][]float32{"1": {1, 0}, "2": {1, 0}, "3": {1, 0}},
		docs: map[string]domain.Document{
			// Doc 1 has by far the strongest BM25 score (highest term
			// frequency) but is the oldest -- relevance order would put it
			// first; recency order must put it last.
			"1": {ID: "1", URL: "http://a", Title: "Katzen", Text: "Katzen Katzen Katzen Katzen Katzen", CrawledAt: oldest},
			"2": {ID: "2", URL: "http://b", Title: "Katzen", Text: "Katzen sind toll", CrawledAt: newest},
			"3": {ID: "3", URL: "http://c", Title: "Katzen", Text: "Katzen sind toll", CrawledAt: middle},
		},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}

	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(1.0, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(3, 10), nil)

	relevance, err := svc.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 10, Sort: ports.SortRelevance})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(relevance) != 3 || relevance[0].DocID != "1" {
		t.Fatalf("expected doc 1 first by relevance (highest BM25), got %+v", relevance)
	}
	// Reset call counters: the relevance-sort Search above already exercised
	// the unconstrained fast path's own DocumentsByIDs hydration call, which
	// would otherwise be mistaken for one made by the recency-sort Search
	// below.
	repo.documentsByIDsCalls = 0
	repo.documentsByIDsSortedCalls = 0

	recency, err := svc.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 10, Sort: ports.SortRecency})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(recency) != 3 {
		t.Fatalf("expected 3 results, got %d", len(recency))
	}
	gotOrder := []string{recency[0].DocID, recency[1].DocID, recency[2].DocID}
	wantOrder := []string{"2", "3", "1"}
	if !reflect.DeepEqual(gotOrder, wantOrder) {
		t.Errorf("expected recency order (newest first) %v, got %v", wantOrder, gotOrder)
	}

	// The recency-sort path must fetch through the ordered
	// DocumentsByIDsSortedByCrawledAt query (one call, covering both the
	// constraint-filter/CrawledAt fetch and result hydration -- docCache
	// already holds every candidate, so hydration needs no second fetch)
	// rather than the plain, unordered DocumentsByIDs -- ordering by
	// crawled_at must come from SQL, not an in-app sort.Slice.
	if repo.documentsByIDsSortedCalls != 1 {
		t.Errorf("expected exactly one DocumentsByIDsSortedByCrawledAt call, got %d", repo.documentsByIDsSortedCalls)
	}
	if repo.documentsByIDsCalls != 0 {
		t.Errorf("expected zero plain DocumentsByIDs calls on the recency-sort path, got %d", repo.documentsByIDsCalls)
	}
}

// TestHybridSearch_ResultHydrationUsesBatchedFetchNotPerResult verifies the
// fix for the result-hydration N+1: on the common, unconstrained-query fast
// path (docCache never gets populated by the constraint-filter step, since
// there are no constraints/overrides/recency sort here), the final
// URL/Title/Snippet hydration for topK results must go through a single
// DocumentsByIDs batch call rather than one DocumentByID round trip per
// result.
func TestHybridSearch_ResultHydrationUsesBatchedFetchNotPerResult(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {
				{DocID: "1", TermFreq: 3, DocLength: 10, DocFreq: 4, TotalDocs: 4, AvgDocLen: 10},
				{DocID: "2", TermFreq: 2, DocLength: 10, DocFreq: 4, TotalDocs: 4, AvgDocLen: 10},
				{DocID: "3", TermFreq: 1, DocLength: 10, DocFreq: 4, TotalDocs: 4, AvgDocLen: 10},
			},
		},
		embeddings: map[string][]float32{"1": {1, 0}, "2": {1, 0}, "3": {1, 0}},
		docs: map[string]domain.Document{
			"1": {ID: "1", URL: "http://a", Title: "Katzen A", Text: "Katzen sind toll"},
			"2": {ID: "2", URL: "http://b", Title: "Katzen B", Text: "Katzen sind toll"},
			"3": {ID: "3", URL: "http://c", Title: "Katzen C", Text: "Katzen sind toll"},
		},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(4, 10), nil)

	results, err := svc.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("expected all 3 candidates, got %d: %+v", len(results), results)
	}
	for _, r := range results {
		if r.URL == "" || r.Title == "" {
			t.Errorf("expected doc %s to be hydrated with URL/Title, got %+v", r.DocID, r)
		}
	}
	if repo.documentsByIDsCalls != 1 {
		t.Errorf("expected exactly one batched DocumentsByIDs call to hydrate all topK results, got %d", repo.documentsByIDsCalls)
	}
}

// TestHybridSearch_ConstrainedQueryReusesDocCacheForHydration verifies that
// when the constraint-filter step already ran (populating docCache), the
// result-hydration step makes no further document fetch at all -- it must
// not issue a second DocumentsByIDs call for documents it already has
// cached.
func TestHybridSearch_ConstrainedQueryReusesDocCacheForHydration(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {
				{DocID: "1", TermFreq: 3, DocLength: 10, DocFreq: 2, TotalDocs: 2, AvgDocLen: 10},
				{DocID: "2", TermFreq: 2, DocLength: 10, DocFreq: 2, TotalDocs: 2, AvgDocLen: 10},
			},
		},
		embeddings: map[string][]float32{"1": {1, 0}, "2": {1, 0}},
		docs: map[string]domain.Document{
			"1": {ID: "1", URL: "http://a", Title: "Katzen A", Text: "Katzen sind haustiere"},
			"2": {ID: "2", URL: "http://b", Title: "Katzen B", Text: "Katzen im Zoo"},
		},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(2, 10), nil)

	results, err := svc.Search(context.Background(), "katzen +haustiere", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 || results[0].DocID != "1" || results[0].URL == "" {
		t.Fatalf("expected hydrated doc 1, got %+v", results)
	}
	if repo.documentsByIDsCalls != 1 {
		t.Errorf("expected exactly one DocumentsByIDs call (constraint filtering), reused for hydration with no second call, got %d", repo.documentsByIDsCalls)
	}
}

func TestHybridSearch_UnrecognizedSortFallsBackToRelevance(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {{DocID: "1", TermFreq: 1, DocLength: 10, DocFreq: 1, TotalDocs: 1, AvgDocLen: 10}},
		},
		embeddings: map[string][]float32{"1": {1, 0}},
		docs:       map[string]domain.Document{"1": {ID: "1", URL: "http://a", Title: "Katzen", Text: "Katzen sind toll"}},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(1, 10), nil)

	results, err := svc.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 10, Sort: "bogus"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 || results[0].DocID != "1" {
		t.Errorf("expected an unrecognized sort value to behave like relevance, got %+v", results)
	}
}

func TestHybridSearch_TopKLimitsResults(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{},
		embeddings: map[string][]float32{
			"1": {1, 0}, "2": {1, 0}, "3": {1, 0},
		},
		docs: map[string]domain.Document{
			"1": {ID: "1"}, "2": {ID: "2"}, "3": {ID: "3"},
		},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, nil, nil)
	results, _ := svc.Search(context.Background(), "test", ports.SearchQuery{TopK: 2})
	if len(results) != 2 {
		t.Errorf("expected topK=2, got %d", len(results))
	}
}

// TestHybridSearch_SemanticCandidatePoolSizeBoundsSampledCandidates verifies
// the fix for the "every search scores the entire corpus" problem: with no
// BM25 hits at all, the number of documents that ever get a semantic score
// is capped at the configured pool size rather than growing with corpus
// size -- a query that could semantically match everything only surfaces
// results from within that bounded sample.
func TestHybridSearch_SemanticCandidatePoolSizeBoundsSampledCandidates(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{"quantenphysik": {}},
		embeddings: map[string][]float32{
			"1": {1, 0}, "2": {1, 0}, "3": {1, 0}, "4": {1, 0}, "5": {1, 0},
		},
		docs: map[string]domain.Document{
			"1": {ID: "1", URL: "http://a"}, "2": {ID: "2", URL: "http://b"},
			"3": {ID: "3", URL: "http://c"}, "4": {ID: "4", URL: "http://d"},
			"5": {ID: "5", URL: "http://e"},
		},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	opSettings := domain.NewOperationalSettings(domain.OperationalSettingsValues{SemanticCandidatePoolSize: 2, EmbeddingSearchWeights: map[string]float64{domain.EmbeddingProviderHash: 1}})
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), opSettings, nil, nil, nil)

	results, err := svc.Search(context.Background(), "quantenphysik", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// The fake's SampleEmbeddings returns the lowest 2 IDs in sorted order
	// ("1", "2") when asked for a pool of 2 -- never all 5.
	if len(results) != 2 {
		t.Fatalf("expected the semantic candidate pool to bound results to 2, got %d: %+v", len(results), results)
	}
	for _, r := range results {
		if r.DocID != "1" && r.DocID != "2" {
			t.Errorf("expected only the sampled pool (docs 1, 2), got doc %s", r.DocID)
		}
	}
}

// TestHybridSearch_BM25HitsAlwaysScoredRegardlessOfPoolSize verifies that
// even a tiny semantic candidate pool never drops an actual BM25 match --
// EmbeddingsForDocs fetches the query's own postings hits directly, so
// they're scored regardless of whether they'd have landed in the bounded
// sample.
func TestHybridSearch_BM25HitsAlwaysScoredRegardlessOfPoolSize(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			// "9" sorts after "1".."8", so a pool size of 1 (which samples
			// only the lowest sorted ID) would never include it by chance.
			"katzen": {{DocID: "9", TermFreq: 1, DocLength: 10, DocFreq: 1, TotalDocs: 1, AvgDocLen: 10}},
		},
		embeddings: map[string][]float32{
			"1": {1, 0}, "9": {1, 0},
		},
		docs: map[string]domain.Document{
			"1": {ID: "1", URL: "http://a"},
			"9": {ID: "9", URL: "http://z", Title: "Katzen", Text: "Katzen sind toll"},
		},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	opSettings := domain.NewOperationalSettings(domain.OperationalSettingsValues{SemanticCandidatePoolSize: 1, EmbeddingSearchWeights: map[string]float64{domain.EmbeddingProviderHash: 1}})
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), opSettings, nil, domain.NewCorpusStatsCache(1, 10), nil)

	results, err := svc.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	found := false
	for _, r := range results {
		if r.DocID == "9" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected the BM25 hit (doc 9) to be scored despite a pool size of 1, got %+v", results)
	}
}

// TestHybridSearch_SemanticRescoreCapBoundsEmbeddingsForDocsIDs verifies the
// fix for a query term matching a large fraction of the corpus (e.g. a
// common word across many crawled pages) forcing every single hit's
// embedding to be fetched: EmbeddingsForDocs must be called with at most
// SemanticRescoreCap ids, kept in order of BM25 score, even when far more
// documents match the term.
func TestHybridSearch_SemanticRescoreCapBoundsEmbeddingsForDocsIDs(t *testing.T) {
	postingStat := func(docID string, termFreq int) domain.PostingStats {
		return domain.PostingStats{DocID: docID, TermFreq: termFreq, DocLength: 10, DocFreq: 6, TotalDocs: 6, AvgDocLen: 10}
	}
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			// Term frequency strictly decreases from "a" to "f", so BM25
			// score does too -- "a","b","c" are the true top 3 by score.
			"berlin": {
				postingStat("a", 10), postingStat("b", 9), postingStat("c", 8),
				postingStat("d", 3), postingStat("e", 2), postingStat("f", 1),
			},
		},
		embeddings: map[string][]float32{
			"a": {1, 0}, "b": {1, 0}, "c": {1, 0}, "d": {1, 0}, "e": {1, 0}, "f": {1, 0},
		},
		docs: map[string]domain.Document{
			"a": {ID: "a", URL: "http://a"}, "b": {ID: "b", URL: "http://b"},
			"c": {ID: "c", URL: "http://c"}, "d": {ID: "d", URL: "http://d"},
			"e": {ID: "e", URL: "http://e"}, "f": {ID: "f", URL: "http://f"},
		},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	opSettings := domain.NewOperationalSettings(domain.OperationalSettingsValues{
		SemanticRescoreCap: 3, EmbeddingSearchWeights: map[string]float64{domain.EmbeddingProviderHash: 1},
	})
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), opSettings, nil, domain.NewCorpusStatsCache(6, 10), nil)

	results, err := svc.Search(context.Background(), "berlin", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(repo.embeddingsForDocsIDs) != 1 || len(repo.embeddingsForDocsIDs[0]) != 3 {
		t.Fatalf("expected EmbeddingsForDocs called with exactly 3 (capped) ids, got %v", repo.embeddingsForDocsIDs)
	}
	gotIDs := make(map[string]bool, 3)
	for _, id := range repo.embeddingsForDocsIDs[0] {
		gotIDs[id] = true
	}
	for _, want := range []string{"a", "b", "c"} {
		if !gotIDs[want] {
			t.Errorf("expected the top-3-by-BM25-score ids (a,b,c) sent to EmbeddingsForDocs, got %v", repo.embeddingsForDocsIDs[0])
		}
	}
	// BM25-only ranking is unaffected by the cap -- every hit, including
	// those cut from the semantic-rescore set, is still scored and ranked
	// on keyword relevance, and appears in results.
	if len(results) != 6 {
		t.Fatalf("expected all 6 BM25 hits to still be scored/ranked despite the semantic-rescore cap, got %d: %+v", len(results), results)
	}
}

// TestHybridSearch_PostingsForTermsCalledOnceForMultiTermQuery verifies the
// fix for the "one PostingsForTerm call per query term, per request"
// problem: a multi-term query must issue exactly one batched
// PostingsForTerms call carrying every unique term, not one call per term.
func TestHybridSearch_PostingsForTermsCalledOnceForMultiTermQuery(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {{DocID: "1", TermFreq: 1, DocLength: 10, DocFreq: 1}},
			"hunde":  {{DocID: "1", TermFreq: 1, DocLength: 10, DocFreq: 1}},
			"vogel":  {{DocID: "1", TermFreq: 1, DocLength: 10, DocFreq: 1}},
		},
		embeddings: map[string][]float32{"1": {1, 0}},
		docs:       map[string]domain.Document{"1": {ID: "1", URL: "http://a", Title: "Tiere", Text: "Katzen Hunde Vogel"}},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(1, 10), nil)

	_, err := svc.Search(context.Background(), "katzen hunde vogel", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repo.postingsForTermsCalls != 1 {
		t.Fatalf("expected exactly one batched PostingsForTerms call for a 3-term query, got %d", repo.postingsForTermsCalls)
	}
	gotTerms := append([]string{}, repo.postingsForTermsArgs[0]...)
	sort.Strings(gotTerms)
	wantTerms := []string{"hunde", "katzen", "vogel"}
	if !reflect.DeepEqual(gotTerms, wantTerms) {
		t.Errorf("expected all 3 terms requested in that single call, got %v", gotTerms)
	}
}

// TestHybridSearch_PostingsAndEmbeddingFetchedConcurrently proves the BM25
// postings fetch and the query's own embedding call actually run
// concurrently rather than one after the other -- each fake is given an
// artificial delay, and the whole Search call must take roughly one
// delay's worth of time, not the sum of both. This matters most for the
// HTTP embedding provider, where Embed is a real network round-trip.
func TestHybridSearch_PostingsAndEmbeddingFetchedConcurrently(t *testing.T) {
	const delay = 50 * time.Millisecond
	repo := &fakeSQLRepo{
		postings:      map[string][]domain.PostingStats{"katzen": {{DocID: "1", TermFreq: 1, DocLength: 10, DocFreq: 1}}},
		embeddings:    map[string][]float32{"1": {1, 0}},
		docs:          map[string]domain.Document{"1": {ID: "1", URL: "http://a", Title: "Katzen", Text: "Katzen"}},
		postingsDelay: delay,
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}, delay: delay}
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(1, 10), nil)

	start := time.Now()
	if _, err := svc.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 10}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if elapsed := time.Since(start); elapsed > delay+delay/2 {
		t.Errorf("expected the postings fetch and embedding call to run concurrently (~%v total), took %v -- looks sequential", delay, elapsed)
	}
}

// TestHybridSearch_MultiProviderEmbeddingsForDocsFetchedConcurrently proves
// each active provider's EmbeddingsForDocs (plus its ANN/sample fill) round
// trip runs concurrently rather than one after the other: with 3 active
// providers each artificially delayed, the whole Search call must take
// roughly one delay's worth of time, not the sum of all three -- this
// matters most once SemanticRescoreCap trims each fetch down to a fast
// query, since paying that latency N times sequentially would otherwise
// still dominate a search with many active providers.
func TestHybridSearch_MultiProviderEmbeddingsForDocsFetchedConcurrently(t *testing.T) {
	const delay = 50 * time.Millisecond
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{"widgets": {}},
		docs: map[string]domain.Document{
			"1": {ID: "1", URL: "http://a"},
		},
		embeddingsByProvider: map[string]map[string][]float32{
			"p1": {"1": {1, 0}},
			"p2": {"1": {1, 0}},
			"p3": {"1": {1, 0}},
		},
		embeddingsForDocsDelay: delay,
	}
	embedders := map[string]ports.EmbeddingProvider{
		"p1": &fakeEmbedder{vec: []float32{1, 0}},
		"p2": &fakeEmbedder{vec: []float32{1, 0}},
		"p3": &fakeEmbedder{vec: []float32{1, 0}},
	}
	opSettings := domain.NewOperationalSettings(domain.OperationalSettingsValues{
		EmbeddingSearchWeights: map[string]float64{"p1": 1, "p2": 1, "p3": 1},
	})
	svc := application.NewHybridSearchService(repo, embedders, domain.NewTuningSettings(0, domain.DefaultBM25K1, domain.DefaultBM25B), opSettings, nil, domain.NewCorpusStatsCache(1, 10), nil)

	start := time.Now()
	if _, err := svc.Search(context.Background(), "widgets", ports.SearchQuery{TopK: 10}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if elapsed := time.Since(start); elapsed > delay+delay/2 {
		t.Errorf("expected all 3 providers' EmbeddingsForDocs calls to run concurrently (~%v total), took %v -- looks sequential", delay, elapsed)
	}
}

// TestHybridSearch_PropagatesEmbeddingsForDocsError proves a genuine
// per-provider EmbeddingsForDocs failure still surfaces as a Search error
// now that every active provider's fetch runs in its own goroutine --
// collected off a channel after every goroutine finishes, rather than a
// plain loop returning on the first error immediately.
func TestHybridSearch_PropagatesEmbeddingsForDocsError(t *testing.T) {
	repo := &fakeSQLRepo{
		postings:             map[string][]domain.PostingStats{"widgets": {}},
		embeddingsForDocsErr: errors.New("embeddings fetch failed"),
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, nil, nil)

	if _, err := svc.Search(context.Background(), "widgets", ports.SearchQuery{TopK: 10}); err == nil {
		t.Fatal("expected the EmbeddingsForDocs failure to propagate as a search error")
	}
}

// TestHybridSearch_PropagatesSampleEmbeddingsError mirrors
// TestHybridSearch_PropagatesEmbeddingsForDocsError for the brute-force
// sample fallback's own error path inside the same per-provider goroutine
// (ANN disabled here so SampleEmbeddings is actually reached).
func TestHybridSearch_PropagatesSampleEmbeddingsError(t *testing.T) {
	repo := &fakeSQLRepo{
		postings:            map[string][]domain.PostingStats{"widgets": {}},
		sampleEmbeddingsErr: errors.New("sample fetch failed"),
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	opSettings := domain.NewOperationalSettings(domain.OperationalSettingsValues{
		ANNSearchEnabled: false, EmbeddingSearchWeights: map[string]float64{domain.EmbeddingProviderHash: 1},
	})
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), opSettings, nil, nil, nil)

	if _, err := svc.Search(context.Background(), "widgets", ports.SearchQuery{TopK: 10}); err == nil {
		t.Fatal("expected the SampleEmbeddings failure to propagate as a search error")
	}
}

// TestHybridSearch_PropagatesEmbedError proves an error from the query's
// own embedding call is surfaced -- the postings side succeeding doesn't
// mask it now that the two run concurrently.
func TestHybridSearch_PropagatesEmbedError(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{"katzen": {{DocID: "1", TermFreq: 1, DocLength: 10, DocFreq: 1}}},
		docs:     map[string]domain.Document{"1": {ID: "1", URL: "http://a", Title: "Katzen", Text: "Katzen"}},
	}
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: erroringEmbedder{}}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(1, 10), nil)

	if _, err := svc.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 10}); err == nil {
		t.Fatal("expected the embedding error to propagate")
	}
}

// TestHybridSearch_BM25ScoringUsesCorpusStatsCacheValues verifies BM25
// scoring reads totalDocs/avgDocLen from the injected *domain.CorpusStatsCache
// rather than from anywhere else: the fake's CorpusStats method always
// returns a fixed (2, 10) regardless of what's injected here, so a BM25
// score that changes between two different cache values proves the cache
// -- not some other, unbounded per-request corpus query -- drove idf.
func TestHybridSearch_BM25ScoringUsesCorpusStatsCacheValues(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {{DocID: "1", TermFreq: 3, DocLength: 10, DocFreq: 1}},
		},
		embeddings: map[string][]float32{"1": {1, 0}},
		docs:       map[string]domain.Document{"1": {ID: "1", URL: "http://a", Title: "Katzen", Text: "Katzen sind toll"}},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}

	smallCorpus := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(10, 10), nil)
	smallResults, err := smallCorpus.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	largeCorpus := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(100000, 10), nil)
	largeResults, err := largeCorpus.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(smallResults) != 1 || len(largeResults) != 1 {
		t.Fatalf("expected one result from each search, got %d and %d", len(smallResults), len(largeResults))
	}
	if smallResults[0].BM25Score == largeResults[0].BM25Score {
		t.Errorf("expected BM25 score to depend on the injected corpus stats cache (idf grows with totalDocs), got equal scores %v", smallResults[0].BM25Score)
	}
}

// newFuzzyTestRepo builds a fakeSQLRepo with a single document indexed under
// "katzen" (never the misspelled "katzn"), for the fuzzy-correction tests
// below -- a fresh instance per svc, since fakeSQLRepo's call counters must
// start at zero for each Search() under test.
func newFuzzyTestRepo() *fakeSQLRepo {
	return &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {{DocID: "1", TermFreq: 5, DocLength: 10, DocFreq: 1, TotalDocs: 1, AvgDocLen: 10}},
		},
		embeddings: map[string][]float32{"1": {1, 0}},
		docs:       map[string]domain.Document{"1": {ID: "1", URL: "http://a", Title: "Katzen", Text: "Katzen sind toll"}},
	}
}

// TestHybridSearch_FuzzyMatch_CorrectsTypoAndFindsMatch verifies the core
// fuzzy-correction path: a query term ("katzn") with zero postings hits is
// substituted, for BM25 scoring only, with the one vocabulary term within
// edit distance ("katzen"), finding the same document a correctly-spelled
// query would -- and the substitution is reported back via CorrectedTerms
// rather than silently rewriting the query.
func TestHybridSearch_FuzzyMatch_CorrectsTypoAndFindsMatch(t *testing.T) {
	vocabulary := domain.NewVocabularyCache([]domain.TermStat{{Term: "katzen", DocFreq: 1, TotalFreq: 5}})
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(newFuzzyTestRepo(), map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(1, 10), vocabulary)

	results, err := svc.Search(context.Background(), "katzn", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 || results[0].DocID != "1" {
		t.Fatalf("expected the fuzzy-corrected query to find doc 1, got %+v", results)
	}
	if results[0].BM25Score == 0 {
		t.Errorf("expected a nonzero BM25 score once 'katzn' is corrected to 'katzen', got %v", results[0].BM25Score)
	}
	want := []domain.CorrectedTerm{{Original: "katzn", Corrected: "katzen"}}
	if !reflect.DeepEqual(results[0].CorrectedTerms, want) {
		t.Errorf("expected CorrectedTerms %+v, got %+v", want, results[0].CorrectedTerms)
	}
}

// TestHybridSearch_FuzzyMatch_HighlightsTheCorrectedSpellingNotTheTypo
// proves the returned Snippet highlights "katzen" (what's actually in the
// document's text), not "katzn" (the query's own misspelling, which
// scoringTerm guarantees appears in zero documents corpus-wide) -- a
// fuzzy-matched result whose excerpt highlighted nothing at all was the
// bug this covers.
func TestHybridSearch_FuzzyMatch_HighlightsTheCorrectedSpellingNotTheTypo(t *testing.T) {
	vocabulary := domain.NewVocabularyCache([]domain.TermStat{{Term: "katzen", DocFreq: 1, TotalFreq: 5}})
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(newFuzzyTestRepo(), map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(1, 10), vocabulary)

	results, err := svc.Search(context.Background(), "katzn", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %+v", results)
	}
	if !strings.Contains(results[0].Snippet, "<mark>Katzen</mark>") {
		t.Errorf("expected the snippet to highlight the corrected spelling actually present in the text, got %q", results[0].Snippet)
	}
	if strings.Contains(results[0].Snippet, "<mark>katzn</mark>") {
		t.Errorf("expected the original typo (present in zero documents) to never be what gets highlighted, got %q", results[0].Snippet)
	}
}

// TestHybridSearch_FuzzyMatch_ScoreMatchesCorrectlySpelledQuery proves the
// corrected term's BM25 contribution is exactly what searching for the
// correctly-spelled term directly would have produced, not an
// approximation.
func TestHybridSearch_FuzzyMatch_ScoreMatchesCorrectlySpelledQuery(t *testing.T) {
	vocabulary := domain.NewVocabularyCache([]domain.TermStat{{Term: "katzen", DocFreq: 1, TotalFreq: 5}})
	embedder := &fakeEmbedder{vec: []float32{1, 0}}

	typoSvc := application.NewHybridSearchService(newFuzzyTestRepo(), map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(1, 10), vocabulary)
	typoResults, err := typoSvc.Search(context.Background(), "katzn", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	correctSvc := application.NewHybridSearchService(newFuzzyTestRepo(), map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(1, 10), vocabulary)
	correctResults, err := correctSvc.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(typoResults) != 1 || len(correctResults) != 1 {
		t.Fatalf("expected 1 result from each search, got %d and %d", len(typoResults), len(correctResults))
	}
	if typoResults[0].BM25Score != correctResults[0].BM25Score {
		t.Errorf("expected the corrected typo query's BM25 score (%v) to exactly match the correctly-spelled query's score (%v)",
			typoResults[0].BM25Score, correctResults[0].BM25Score)
	}
}

// TestHybridSearch_FuzzyMatch_NoCloseVocabularyTermLeftUncorrected verifies
// that a term with nothing within the bounded edit distance is left alone
// -- the query still runs (other terms keep working normally) and simply
// finds nothing extra for that term, with no correction reported.
func TestHybridSearch_FuzzyMatch_NoCloseVocabularyTermLeftUncorrected(t *testing.T) {
	vocabulary := domain.NewVocabularyCache([]domain.TermStat{{Term: "katzen", DocFreq: 1, TotalFreq: 5}})
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(newFuzzyTestRepo(), map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(1, 10), vocabulary)

	results, err := svc.Search(context.Background(), "katzen quixoticnonsense", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 || results[0].DocID != "1" {
		t.Fatalf("expected the query to still run and find doc 1 via 'katzen', got %+v", results)
	}
	if len(results[0].CorrectedTerms) != 0 {
		t.Errorf("expected no correction for a term with nothing close in vocabulary, got %+v", results[0].CorrectedTerms)
	}
}

// TestHybridSearch_FuzzyMatch_SkipsShortAndNGramTerms: a two-character word
// or a CJK bigram with zero hits must not be "corrected" to some unrelated
// near term -- at edit distance 2 everything that short would match.
func TestHybridSearch_FuzzyMatch_SkipsShortAndNGramTerms(t *testing.T) {
	vocabulary := domain.NewVocabularyCache([]domain.TermStat{
		{Term: "katzen", DocFreq: 1, TotalFreq: 5}, {Term: "so", DocFreq: 9, TotalFreq: 99}, {Term: "东京", DocFreq: 9, TotalFreq: 99},
	})
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	for _, q := range []string{"katzen go", "katzen 北京"} {
		svc := application.NewHybridSearchService(newFuzzyTestRepo(), map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(1, 10), vocabulary)
		results, err := svc.Search(context.Background(), q, ports.SearchQuery{TopK: 10})
		if err != nil {
			t.Fatalf("%q: %v", q, err)
		}
		if len(results) != 1 || len(results[0].CorrectedTerms) != 0 {
			t.Errorf("%q: expected no corrections for short/n-gram terms, got %+v", q, results)
		}
	}
}

// TestHybridSearch_FuzzyMatch_NeverTouchesATermThatAlreadyMatched verifies a
// term that already has postings hits is never looked up or substituted,
// even when a closer vocabulary term happens to exist.
func TestHybridSearch_FuzzyMatch_NeverTouchesATermThatAlreadyMatched(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {{DocID: "1", TermFreq: 1, DocLength: 10, DocFreq: 1, TotalDocs: 2, AvgDocLen: 10}},
		},
		embeddings: map[string][]float32{"1": {1, 0}},
		docs:       map[string]domain.Document{"1": {ID: "1", URL: "http://a", Title: "Katzen", Text: "Katzen sind toll"}},
	}
	// A near-miss vocabulary term (distance 1 from "katzen") that would
	// otherwise win any lookup by far outweighing it in frequency --
	// included to prove the vocabulary is never even consulted for a term
	// that already has postings hits.
	vocabulary := domain.NewVocabularyCache([]domain.TermStat{{Term: "katzem", DocFreq: 100, TotalFreq: 500}})
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(2, 10), vocabulary)

	results, err := svc.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 || len(results[0].CorrectedTerms) != 0 {
		t.Errorf("expected a term with an existing postings hit to never be corrected, got %+v", results)
	}
	if repo.postingsForTermsCalls != 1 {
		t.Errorf("expected exactly one PostingsForTerms call (no correction re-fetch needed) when every term already matched, got %d", repo.postingsForTermsCalls)
	}
}

// TestHybridSearch_FuzzyMatch_DisabledSkipsCorrectionEntirely verifies
// FuzzyMatchEnabled=false disables the whole feature: no vocabulary lookup,
// no second PostingsForTerms call, no CorrectedTerms reported, and BM25
// scoring for the misspelled term stays at zero -- exactly the behavior
// before this feature existed.
func TestHybridSearch_FuzzyMatch_DisabledSkipsCorrectionEntirely(t *testing.T) {
	vocabulary := domain.NewVocabularyCache([]domain.TermStat{{Term: "katzen", DocFreq: 1, TotalFreq: 5}})
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	opSettings := domain.NewOperationalSettings(domain.OperationalSettingsValues{FuzzyMatchEnabled: false, EmbeddingSearchWeights: map[string]float64{domain.EmbeddingProviderHash: 1}})
	repo := newFuzzyTestRepo()
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), opSettings, nil, domain.NewCorpusStatsCache(1, 10), vocabulary)

	// Doc 1 is still found -- via the unbounded semantic candidate pool,
	// not BM25 -- since disabling fuzzy correction doesn't disable search
	// itself, only the typo-correction feature.
	results, err := svc.Search(context.Background(), "katzn", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 semantic-only result even with fuzzy matching disabled, got %+v", results)
	}
	if results[0].BM25Score != 0 {
		t.Errorf("expected zero BM25 score with fuzzy matching disabled (no correction applied), got %v", results[0].BM25Score)
	}
	if len(results[0].CorrectedTerms) != 0 {
		t.Errorf("expected no corrected terms reported when fuzzy matching is disabled, got %+v", results[0].CorrectedTerms)
	}
	if repo.postingsForTermsCalls != 1 {
		t.Errorf("expected exactly one PostingsForTerms call (no correction re-fetch) when fuzzy matching is disabled, got %d", repo.postingsForTermsCalls)
	}
}

// TestHybridSearch_SemanticScoringUsesRepoSuppliedNorm verifies the fix for
// the "document/query norms recomputed from scratch on every comparison"
// bottleneck: Search must score cosine similarity using the norm the repo
// hands back alongside each embedding (domain.EmbeddedVector.Norm --
// standing in for a real repository's precomputed norm_embedding column)
// rather than silently recomputing it from the vector. Doc 1's embedding is
// parallel to the query vector, so with its true norm the similarity would
// be 1.0; injecting a wrong norm must change the resulting semantic score.
func TestHybridSearch_SemanticScoringUsesRepoSuppliedNorm(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {{DocID: "1", TermFreq: 1, DocLength: 10, DocFreq: 1}},
		},
		embeddings:     map[string][]float32{"1": {2, 0}},
		embeddingNorms: map[string]float64{"1": 10}, // true norm of {2,0} is 2, not 10
		docs:           map[string]domain.Document{"1": {ID: "1", URL: "http://a", Title: "Katzen", Text: "Katzen sind toll"}},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, domain.NewCorpusStatsCache(1, 10), nil)

	results, err := svc.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	// queryVec={1,0} (norm 1), docVec={2,0}: dot=2. With the true norm (2),
	// similarity = 2/(1*2) = 1.0. With the injected norm (10), similarity =
	// 2/(1*10) = 0.2.
	const wantWithInjectedNorm = 0.2
	if got := results[0].SemanticSim; got < wantWithInjectedNorm-1e-9 || got > wantWithInjectedNorm+1e-9 {
		t.Errorf("expected semantic similarity computed from the repo-supplied norm (%v), got %v (true-norm value would be 1.0)", wantWithInjectedNorm, got)
	}
}

func TestHybridSearch_PageRankWeightZeroLeavesRankingUnchanged(t *testing.T) {
	newRepo := func() *fakeSQLRepo {
		return &fakeSQLRepo{
			postings: map[string][]domain.PostingStats{
				"katzen": {{DocID: "1", TermFreq: 1, DocLength: 10, DocFreq: 1, TotalDocs: 2, AvgDocLen: 10}},
			},
			embeddings: map[string][]float32{"1": {1, 0}, "2": {0, 1}},
			// doc 2's pagerank vastly outweighs doc 1's -- with the default
			// PageRankWeight=0 this must have zero effect on ranking.
			pageranks: map[string]float64{"1": 0.01, "2": 0.9},
			docs: map[string]domain.Document{
				"1": {ID: "1", URL: "http://a", Title: "Katzen", Text: "Katzen sind toll"},
				"2": {ID: "2", URL: "http://b", Title: "Hunde", Text: "Hunde sind toll"},
			},
		}
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	settings := domain.NewTuningSettings(1.0, domain.DefaultBM25K1, domain.DefaultBM25B)
	// PageRankWeight defaults to 0 -- left untouched here on purpose.
	svc := application.NewHybridSearchService(newRepo(), map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, settings, nil, nil, domain.NewCorpusStatsCache(2, 10), nil)
	results, err := svc.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 2 || results[0].DocID != "1" {
		t.Fatalf("expected doc 1 first by BM25 alone -- PageRankWeight=0 must not influence ranking, got %+v", results)
	}
}

func TestHybridSearch_PageRankWeightBlendsIntoFinalScore(t *testing.T) {
	newRepo := func() *fakeSQLRepo {
		return &fakeSQLRepo{
			postings: map[string][]domain.PostingStats{
				"katzen": {{DocID: "1", TermFreq: 1, DocLength: 10, DocFreq: 1, TotalDocs: 2, AvgDocLen: 10}},
			},
			embeddings: map[string][]float32{"1": {1, 0}, "2": {0, 1}},
			pageranks:  map[string]float64{"1": 0.01, "2": 0.9},
			docs: map[string]domain.Document{
				"1": {ID: "1", URL: "http://a", Title: "Katzen", Text: "Katzen sind toll"},
				"2": {ID: "2", URL: "http://b", Title: "Hunde", Text: "Hunde sind toll"},
			},
		}
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}

	// doc 1 wins on BM25 alone (alpha=1.0, doc 2 has no postings hit at
	// all), but a heavy PageRankWeight should let doc 2's much larger
	// normalized pagerank overtake it.
	settings := domain.NewTuningSettings(1.0, domain.DefaultBM25K1, domain.DefaultBM25B)
	settings.SetPageRankWeight(0.9)
	svc := application.NewHybridSearchService(newRepo(), map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, settings, nil, nil, domain.NewCorpusStatsCache(2, 10), nil)
	results, err := svc.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 2 || results[0].DocID != "2" {
		t.Fatalf("expected doc 2's overwhelming pagerank (weight 0.9) to overtake doc 1's BM25 lead, got %+v", results)
	}
}

func TestHybridSearch_PageRankWeightIgnoredWhenNoCandidateHasAPositivePageRank(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {{DocID: "1", TermFreq: 1, DocLength: 10, DocFreq: 1, TotalDocs: 2, AvgDocLen: 10}},
		},
		embeddings: map[string][]float32{"1": {1, 0}, "2": {0, 1}},
		// No pageranks map at all -- every candidate reports PageRank 0
		// (as an un-migrated/never-scored document would), so the blend
		// must be a no-op rather than dividing by zero.
		docs: map[string]domain.Document{
			"1": {ID: "1", URL: "http://a", Title: "Katzen", Text: "Katzen sind toll"},
			"2": {ID: "2", URL: "http://b", Title: "Hunde", Text: "Hunde sind toll"},
		},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	settings := domain.NewTuningSettings(1.0, domain.DefaultBM25K1, domain.DefaultBM25B)
	settings.SetPageRankWeight(0.9)
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, settings, nil, nil, domain.NewCorpusStatsCache(2, 10), nil)
	results, err := svc.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 2 || results[0].DocID != "1" {
		t.Fatalf("expected doc 1 still first (no pagerank data to blend), got %+v", results)
	}
}

// TestHybridSearch_ANNUsedWhenAvailableAndEnabled verifies the core wiring:
// when the repository reports ANN available (ok=true) and
// ANNSearchEnabled is at its default (true, since opSettings is nil here),
// TopSemanticMatches -- not SampleEmbeddings -- fills the semantic
// candidate pool.
func TestHybridSearch_ANNUsedWhenAvailableAndEnabled(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{"quantenphysik": {}},
		annOK:    true,
		annMatches: map[string]domain.EmbeddedVector{
			"2": {Vector: []float32{1, 0}, Norm: 1},
		},
		docs: map[string]domain.Document{"2": {ID: "2", URL: "http://b", Title: "Physik", Text: "Physik-Artikel"}},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.3, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, nil, nil)

	results, err := svc.Search(context.Background(), "quantenphysik", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 || results[0].DocID != "2" {
		t.Fatalf("expected the ANN-supplied match found, got %+v", results)
	}
	if repo.topSemanticMatchesCalls != 1 {
		t.Errorf("expected exactly one TopSemanticMatches call, got %d", repo.topSemanticMatchesCalls)
	}
	if repo.sampleEmbeddingsCalls != 0 {
		t.Errorf("expected SampleEmbeddings never called when ANN is available and enabled, got %d calls", repo.sampleEmbeddingsCalls)
	}
}

// TestHybridSearch_ANNSearchDisabledForcesBruteForceFallback verifies the
// admin troubleshooting knob: even though the repository reports ANN
// available (annOK true), ANNSearchEnabled=false must force the existing
// brute-force SampleEmbeddings path instead -- TopSemanticMatches must not
// even be called, and the result must come from the brute-force sample
// (doc 9), not the ANN-only match (doc 2), proving the fallback was
// actually taken rather than merely uncounted.
func TestHybridSearch_ANNSearchDisabledForcesBruteForceFallback(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{"quantenphysik": {}},
		annOK:    true,
		annMatches: map[string]domain.EmbeddedVector{
			"2": {Vector: []float32{1, 0}, Norm: 1},
		},
		embeddings: map[string][]float32{"9": {1, 0}},
		docs: map[string]domain.Document{
			"2": {ID: "2", URL: "http://b", Title: "Physik", Text: "Physik-Artikel"},
			"9": {ID: "9", URL: "http://z", Title: "Brute", Text: "Brute-force sample doc"},
		},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	opSettings := domain.NewOperationalSettings(domain.OperationalSettingsValues{ANNSearchEnabled: false, SemanticCandidatePoolSize: 200, EmbeddingSearchWeights: map[string]float64{domain.EmbeddingProviderHash: 1}})
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.3, domain.DefaultBM25K1, domain.DefaultBM25B), opSettings, nil, nil, nil)

	results, err := svc.Search(context.Background(), "quantenphysik", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repo.topSemanticMatchesCalls != 0 {
		t.Errorf("expected TopSemanticMatches never called when ANNSearchEnabled=false, got %d calls", repo.topSemanticMatchesCalls)
	}
	if repo.sampleEmbeddingsCalls != 1 {
		t.Errorf("expected exactly one SampleEmbeddings call (the forced brute-force path), got %d", repo.sampleEmbeddingsCalls)
	}
	if len(results) != 1 || results[0].DocID != "9" {
		t.Errorf("expected doc 9 (from the forced brute-force sample), got %+v", results)
	}
}

// TestHybridSearch_ANNUnavailableFallsBackToSampleEmbeddings verifies the
// default-path contract on SQLite/dev/CI (or a Postgres server without
// pgvector): when the repository reports ANN unavailable (annOK false,
// the zero value -- exactly what sqlrepo.Repository.TopSemanticMatches
// reports whenever EnableANN never succeeded), the service must fall back
// to SampleEmbeddings and behave exactly as it did before ANN existed.
func TestHybridSearch_ANNUnavailableFallsBackToSampleEmbeddings(t *testing.T) {
	repo := &fakeSQLRepo{
		postings:   map[string][]domain.PostingStats{"quantenphysik": {}},
		embeddings: map[string][]float32{"9": {1, 0}},
		docs:       map[string]domain.Document{"9": {ID: "9", URL: "http://z", Title: "Brute", Text: "doc"}},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.3, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, nil, nil)

	results, err := svc.Search(context.Background(), "quantenphysik", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repo.topSemanticMatchesCalls != 1 {
		t.Errorf("expected TopSemanticMatches to be tried once (ANNSearchEnabled defaults true), got %d", repo.topSemanticMatchesCalls)
	}
	if repo.sampleEmbeddingsCalls != 1 {
		t.Errorf("expected exactly one SampleEmbeddings fallback call, got %d", repo.sampleEmbeddingsCalls)
	}
	if len(results) != 1 || results[0].DocID != "9" {
		t.Errorf("expected doc 9 found via the brute-force fallback, got %+v", results)
	}
}

// TestHybridSearch_ANNQueryErrorPropagates verifies a genuine ANN query
// failure (as opposed to mere unavailability, which is ok=false with a nil
// error) is surfaced as a real search error rather than silently falling
// back -- an actual fault deserves the same treatment any other repository
// error already gets, not a quiet, possibly-stale substitution.
func TestHybridSearch_ANNQueryErrorPropagates(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{"quantenphysik": {}},
		annErr:   errors.New("ann query failed"),
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, domain.NewTuningSettings(0.3, domain.DefaultBM25K1, domain.DefaultBM25B), nil, nil, nil, nil)

	if _, err := svc.Search(context.Background(), "quantenphysik", ports.SearchQuery{TopK: 10}); err == nil {
		t.Fatal("expected the ANN query failure to propagate as a search error")
	}
}

// TestHybridSearch_PassesActiveProviderToRepoEmbeddingMethods proves
// EmbeddingsForDocs/SampleEmbeddings/TopSemanticMatches are all called
// with whichever provider opValues.EmbeddingSearchWeights currently names as
// active -- not a hardcoded value -- so a search reads the right stored
// vectors even when hash and a configured HTTP endpoint are both enabled
// simultaneously and the endpoint happens to be the active one.
func TestHybridSearch_PassesActiveProviderToRepoEmbeddingMethods(t *testing.T) {
	const activeProvider = "ionos"
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{
			"katzen": {{DocID: "1", TermFreq: 5, DocLength: 10, DocFreq: 1, TotalDocs: 2, AvgDocLen: 10}},
		},
		embeddings: map[string][]float32{"1": {1, 0}},
		docs:       map[string]domain.Document{"1": {ID: "1", URL: "http://a", Title: "Katzen", Text: "Katzen sind toll"}},
		annOK:      true,
		annMatches: map[string]domain.EmbeddedVector{},
	}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	opSettings := domain.NewOperationalSettings(domain.OperationalSettingsValues{
		EmbeddingSearchWeights: map[string]float64{activeProvider: 1},
		ANNSearchEnabled:       true,
	})

	svc := application.NewHybridSearchService(repo, map[string]ports.EmbeddingProvider{activeProvider: embedder}, domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B), opSettings, nil, domain.NewCorpusStatsCache(2, 10), nil)
	if _, err := svc.Search(context.Background(), "katzen", ports.SearchQuery{TopK: 10}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if want := []string{activeProvider}; !reflect.DeepEqual(repo.embeddingsForDocsProviders, want) {
		t.Errorf("expected EmbeddingsForDocs called with the active provider %q, got %v", activeProvider, repo.embeddingsForDocsProviders)
	}
	if want := []string{activeProvider}; !reflect.DeepEqual(repo.topSemanticMatchesProviders, want) {
		t.Errorf("expected TopSemanticMatches called with the active provider %q, got %v", activeProvider, repo.topSemanticMatchesProviders)
	}
}

// TestHybridSearch_WeightedBlendAcrossMultipleProviders proves the
// weighted-sum-of-per-provider-similarity-scores blend actually combines
// two independently-queried providers, rather than reading one provider's
// vectors for every active provider: p1 and p2 use different vector
// dimensions (2 and 3) -- proving different embedding models' incompatible
// vector spaces are never blended directly, only their scores are -- and
// are weighted equally. Doc "both" matches both providers' query vector
// (cosine similarity 1 in each), so its blended semantic score is 1; docs
// "p1-only"/"p2-only" each match only one provider (similarity 1 there, 0
// -- a missing embedding for the other active provider -- in the other),
// so their blended score is 0.5. "both" must outrank both ties.
func TestHybridSearch_WeightedBlendAcrossMultipleProviders(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{"widgets": {}},
		docs: map[string]domain.Document{
			"both":    {ID: "both", URL: "http://a"},
			"p1-only": {ID: "p1-only", URL: "http://b"},
			"p2-only": {ID: "p2-only", URL: "http://c"},
		},
		embeddingsByProvider: map[string]map[string][]float32{
			"p1": {
				"both":    {1, 0},
				"p1-only": {1, 0},
				"p2-only": {0, 1},
			},
			"p2": {
				"both":    {1, 0, 0},
				"p2-only": {1, 0, 0},
				"p1-only": {0, 1, 0},
			},
		},
	}
	embedders := map[string]ports.EmbeddingProvider{
		"p1": &fakeEmbedder{vec: []float32{1, 0}},
		"p2": &fakeEmbedder{vec: []float32{1, 0, 0}},
	}
	opSettings := domain.NewOperationalSettings(domain.OperationalSettingsValues{
		EmbeddingSearchWeights: map[string]float64{"p1": 1, "p2": 1},
	})
	svc := application.NewHybridSearchService(repo, embedders, domain.NewTuningSettings(0, domain.DefaultBM25K1, domain.DefaultBM25B), opSettings, nil, domain.NewCorpusStatsCache(3, 10), nil)

	results, err := svc.Search(context.Background(), "widgets", ports.SearchQuery{TopK: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("expected all 3 candidates scored, got %d: %+v", len(results), results)
	}
	if results[0].DocID != "both" || results[0].SemanticSim != 1 {
		t.Errorf("expected doc \"both\" to rank first with a blended semantic score of 1, got %+v", results[0])
	}
	for _, r := range results[1:] {
		if r.SemanticSim != 0.5 {
			t.Errorf("expected %q's blended semantic score to be 0.5 (matches only one of two equally-weighted providers), got %v", r.DocID, r.SemanticSim)
		}
	}
	for _, want := range []string{"p1", "p2"} {
		if !containsString(repo.embeddingsForDocsProviders, want) {
			t.Errorf("expected EmbeddingsForDocs called for provider %q, got %v", want, repo.embeddingsForDocsProviders)
		}
	}
}

func containsString(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}

// TestHybridSearch_PerRequestProviderWeightsOverrideAdminDefault proves
// ports.SearchQuery.ProviderWeights fully replaces the admin-configured
// default for that one request, rather than blending with it -- the same
// "the param replaces, it doesn't blend" convention TopK's query param
// already follows. The admin default weights only "p1"; the request
// overrides to weight only "p2" instead, so a doc that only matches p2
// must be found even though it's absent from the admin default entirely.
func TestHybridSearch_PerRequestProviderWeightsOverrideAdminDefault(t *testing.T) {
	repo := &fakeSQLRepo{
		postings: map[string][]domain.PostingStats{"widgets": {}},
		docs: map[string]domain.Document{
			"p2-match": {ID: "p2-match", URL: "http://a"},
		},
		embeddingsByProvider: map[string]map[string][]float32{
			"p1": {},
			"p2": {"p2-match": {1, 0}},
		},
	}
	embedders := map[string]ports.EmbeddingProvider{
		"p1": &fakeEmbedder{vec: []float32{1, 0}},
		"p2": &fakeEmbedder{vec: []float32{1, 0}},
	}
	opSettings := domain.NewOperationalSettings(domain.OperationalSettingsValues{
		EmbeddingSearchWeights: map[string]float64{"p1": 1},
	})
	svc := application.NewHybridSearchService(repo, embedders, domain.NewTuningSettings(0, domain.DefaultBM25K1, domain.DefaultBM25B), opSettings, nil, domain.NewCorpusStatsCache(1, 10), nil)

	results, err := svc.Search(context.Background(), "widgets", ports.SearchQuery{TopK: 10, ProviderWeights: map[string]float64{"p2": 1}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 || results[0].DocID != "p2-match" || results[0].SemanticSim != 1 {
		t.Errorf("expected the request's ProviderWeights override to search p2 instead of the admin default's p1, got %+v", results)
	}
	if containsString(repo.embeddingsForDocsProviders, "p1") {
		t.Errorf("expected the admin default provider p1 to never be queried once the request overrides ProviderWeights, got %v", repo.embeddingsForDocsProviders)
	}
}

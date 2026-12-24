package application_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"
	"testing"

	"searchengine/internal/application"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

type fakeFetcher struct {
	pages map[string]string
	err   map[string]error
}

func (f *fakeFetcher) FetchWithOptions(_ context.Context, url string, _ ports.FetchOptions) (string, error) {
	if err, ok := f.err[url]; ok {
		return "", err
	}
	return f.pages[url], nil
}

type fakeRobots struct{ disallowed map[string]bool }

func (r *fakeRobots) Allowed(_ context.Context, url string) bool { return !r.disallowed[url] }

type recordingSQLRepo struct {
	fakeSQLRepo
	// mu guards saved/embeddings against any future test that calls
	// SaveDocument from more than one goroutine at once; every test here
	// today uses this repo from a single goroutine.
	mu         sync.Mutex
	saved      []domain.Document
	embeddings [][]float32
	// savedEmbeddings records the full per-provider map passed to each
	// SaveDocument call, for tests that configure more than one enabled
	// provider and need to assert on more than just the hash provider's
	// vector (embeddings above only ever records that one, for every
	// existing single-provider test's convenience).
	savedEmbeddings []map[string][]float32
	saveErr         error
	// existingPaths overrides fakeSQLRepo's ExistingDocumentPaths no-op
	// stub for tests exercising PrioritizeUnindexed's path tier.
	existingPaths map[string]bool
}

// ExistingDocumentPaths reports the path keys in existingPaths as having an
// indexed document under that path -- see existingPaths' own doc comment.
func (r *recordingSQLRepo) ExistingDocumentPaths(_ context.Context, pathKeys []string) (map[string]bool, error) {
	result := make(map[string]bool, len(pathKeys))
	for _, key := range pathKeys {
		if r.existingPaths[key] {
			result[key] = true
		}
	}
	return result, nil
}

func (r *recordingSQLRepo) SaveDocument(_ context.Context, doc domain.Document, embeddings map[string][]float32, _, _ int) error {
	if r.saveErr != nil {
		return r.saveErr
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.saved = append(r.saved, doc)
	r.savedEmbeddings = append(r.savedEmbeddings, embeddings)
	// Every test in this file configures exactly one enabled provider
	// (hash) unless it says otherwise, so recording that one provider's
	// vector preserves every existing single-vector assertion unchanged.
	r.embeddings = append(r.embeddings, embeddings[domain.EmbeddingProviderHash])
	return nil
}

type erroringEmbedder struct{}

func (erroringEmbedder) Embed(context.Context, string) ([]float32, error) {
	return nil, errors.New("embed failed")
}
func (erroringEmbedder) Dimensions() int { return 0 }

func TestSQLCrawlerService_Crawl_HappyPath(t *testing.T) {
	fetcher := &fakeFetcher{pages: map[string]string{
		"http://a/":  "<html>a</html>",
		"http://a/b": "<html>b</html>",
	}}
	robots := &fakeRobots{}
	repo := &recordingSQLRepo{}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}

	parse := func(html, pageURL string) (string, string, []string, string) {
		if pageURL == "http://a/" {
			return "A", "genuegend inhalt text fuer die seite a hier bitte danke", []string{"http://a/b"}, ""
		}
		return "B", "genuegend inhalt text fuer die seite b hier auch danke", nil, ""
	}

	svc := application.NewSQLCrawlerService(fetcher, robots, repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, parse, nil)
	count, err := svc.Crawl(context.Background(), ports.CrawlOptions{SeedURLs: []string{"http://a/"}, MaxPages: 5}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 2 {
		t.Errorf("expected 2 crawled pages, got %d", count)
	}
	if len(repo.saved) != 2 {
		t.Errorf("expected 2 saved docs, got %d", len(repo.saved))
	}
	for _, emb := range repo.embeddings {
		if len(emb) != 2 || emb[0] != 1 {
			t.Errorf("expected embedding to be passed through, got %v", emb)
		}
	}
}

// testDocID mirrors the crawler's document ID derivation (hash of the
// canonical URL) so a test can mark a URL as already indexed.
func testDocID(rawURL string) string {
	sum := sha256.Sum256([]byte(domain.CanonicalizeURL(rawURL, false)))
	return "doc-" + hex.EncodeToString(sum[:8])
}

func prioritizeFixture() (*fakeFetcher, *fakeRobots, func(string, string) (string, string, []string, string), map[string]ports.EmbeddingProvider) {
	fetcher := &fakeFetcher{pages: map[string]string{
		"http://a/known": "<html>known</html>",
		"http://a/fresh": "<html>fresh</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "T", "genuegend inhalt text fuer die seite hier bitte danke", nil, ""
	}
	return fetcher, &fakeRobots{}, parse, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: &fakeEmbedder{vec: []float32{1, 0}}}
}

// TestSQLCrawlerService_Crawl_PrioritizeUnindexedConsultsExistingDocumentIDs
// proves the wiring between CrawlOptions.PrioritizeUnindexed and the
// repository: Crawl asks which discovered URLs are already indexed through
// an exact ID lookup, and fetches the not-yet-indexed one first. The seeds
// sit on a host with no other indexed documents, so only the exact lookup
// (not a per-host list, which used to be capped) can tell them apart.
func TestSQLCrawlerService_Crawl_PrioritizeUnindexedConsultsExistingDocumentIDs(t *testing.T) {
	fetcher, robots, parse, embedders := prioritizeFixture()
	repo := &recordingSQLRepo{}
	repo.existingIDs = map[string]bool{testDocID("http://a/known"): true}

	svc := application.NewSQLCrawlerService(fetcher, robots, repo, embedders, parse, nil)
	_, err := svc.Crawl(context.Background(), ports.CrawlOptions{
		SeedURLs: []string{"http://a/known", "http://a/fresh"}, MaxPages: 1, PrioritizeUnindexed: true,
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repo.existingIDsCalls != 1 || len(repo.existingIDsArgs[0]) != 2 {
		t.Errorf("expected one batched lookup of both seeds, got %d calls %v", repo.existingIDsCalls, repo.existingIDsArgs)
	}
	if repo.documentIDsByHostCalls != 0 {
		t.Errorf("the capped per-host list must not be used, got %d calls", repo.documentIDsByHostCalls)
	}
	if len(repo.saved) != 1 || repo.saved[0].URL != "http://a/fresh" {
		t.Errorf("expected the not-yet-indexed URL fetched first, saved %v", repo.saved)
	}
}

// TestSQLCrawlerService_Crawl_PrioritizeUnindexedLookupFailureKeepsDiscoveryOrder
// proves a failed lookup never fails the crawl: the batch is treated as
// unknown, so seeds are fetched in the order given.
func TestSQLCrawlerService_Crawl_PrioritizeUnindexedLookupFailureKeepsDiscoveryOrder(t *testing.T) {
	fetcher, robots, parse, embedders := prioritizeFixture()
	repo := &recordingSQLRepo{}
	repo.existingIDsErr = errors.New("db down")

	svc := application.NewSQLCrawlerService(fetcher, robots, repo, embedders, parse, nil)
	_, err := svc.Crawl(context.Background(), ports.CrawlOptions{
		SeedURLs: []string{"http://a/known", "http://a/fresh"}, MaxPages: 1, PrioritizeUnindexed: true,
	}, nil)
	if err != nil {
		t.Fatalf("a failed lookup must not fail the crawl: %v", err)
	}
	if len(repo.saved) != 1 || repo.saved[0].URL != "http://a/known" {
		t.Errorf("expected plain discovery order after a failed lookup, saved %v", repo.saved)
	}
}

// TestSQLCrawlerService_Crawl_PrioritizeUnindexedFalseSkipsTheLookup
// proves the lookup is only ever done when actually asked for -- no wasted
// query on the common (non-recrawl) path.
func TestSQLCrawlerService_Crawl_PrioritizeUnindexedFalseSkipsTheLookup(t *testing.T) {
	fetcher := &fakeFetcher{pages: map[string]string{"http://a/": "<html>a</html>"}}
	robots := &fakeRobots{}
	repo := &recordingSQLRepo{}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "A", "genuegend inhalt text fuer die seite a hier bitte danke", nil, ""
	}

	svc := application.NewSQLCrawlerService(fetcher, robots, repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, parse, nil)
	_, err := svc.Crawl(context.Background(), ports.CrawlOptions{SeedURLs: []string{"http://a/"}, MaxPages: 5}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repo.existingIDsCalls != 0 {
		t.Errorf("expected no lookup when PrioritizeUnindexed is false, got %d calls", repo.existingIDsCalls)
	}
}

// TestSQLCrawlerService_Crawl_FollowIndexedDomainsConsultsHostsIndexed
// proves the wiring between CrawlOptions.FollowIndexedDomains and the
// repository: when set, Crawl follows an out-of-scope link whose host
// HostsIndexed reports as already indexed (crawlLoop's own tests cover the
// resulting allow/reject decision in detail; this proves sqlCrawlerService
// actually builds and passes that lookup through).
func TestSQLCrawlerService_Crawl_FollowIndexedDomainsConsultsHostsIndexed(t *testing.T) {
	fetcher := &fakeFetcher{pages: map[string]string{
		"http://a/":            "<html>a</html>",
		"http://indexed.test/": "<html>b</html>",
	}}
	robots := &fakeRobots{}
	repo := &recordingSQLRepo{fakeSQLRepo: fakeSQLRepo{hostsIndexedResult: map[string]bool{"indexed.test": true}}}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		if pageURL == "http://a/" {
			return "A", "genuegend inhalt text fuer die seite a hier bitte danke", []string{"http://indexed.test/"}, ""
		}
		return "B", "genuegend inhalt text fuer die seite b hier auch danke", nil, ""
	}

	svc := application.NewSQLCrawlerService(fetcher, robots, repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, parse, nil)
	count, err := svc.Crawl(context.Background(), ports.CrawlOptions{
		SeedURLs: []string{"http://a/"}, MaxPages: 5, LinkScope: domain.LinkScopeHost, FollowIndexedDomains: true,
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 2 {
		t.Errorf("expected the already-indexed out-of-scope domain followed, got count=%d", count)
	}
	if repo.hostsIndexedCalls != 1 {
		t.Errorf("expected exactly one HostsIndexed lookup, got %d", repo.hostsIndexedCalls)
	}
}

// TestSQLCrawlerService_Crawl_FollowIndexedDomainsFalseSkipsTheLookup
// proves the lookup is only ever done when actually asked for -- no wasted
// query on the common (FollowIndexedDomains off) path.
func TestSQLCrawlerService_Crawl_FollowIndexedDomainsFalseSkipsTheLookup(t *testing.T) {
	fetcher := &fakeFetcher{pages: map[string]string{"http://a/": "<html>a</html>"}}
	robots := &fakeRobots{}
	repo := &recordingSQLRepo{}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "A", "genuegend inhalt text fuer die seite a hier bitte danke", nil, ""
	}

	svc := application.NewSQLCrawlerService(fetcher, robots, repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, parse, nil)
	_, err := svc.Crawl(context.Background(), ports.CrawlOptions{SeedURLs: []string{"http://a/"}, MaxPages: 5}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repo.hostsIndexedCalls != 0 {
		t.Errorf("expected no HostsIndexed lookup when FollowIndexedDomains is false, got %d calls", repo.hostsIndexedCalls)
	}
}

func TestSQLCrawlerService_Crawl_RespectsRobots(t *testing.T) {
	fetcher := &fakeFetcher{pages: map[string]string{"http://a": "<html>a</html>"}}
	robots := &fakeRobots{disallowed: map[string]bool{"http://a": true}}
	repo := &recordingSQLRepo{}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "A", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}

	svc := application.NewSQLCrawlerService(fetcher, robots, repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, parse, nil)
	count, _ := svc.Crawl(context.Background(), ports.CrawlOptions{SeedURLs: []string{"http://a"}, MaxPages: 5, RespectRobots: true}, nil)
	if count != 0 {
		t.Errorf("expected 0 crawled (robots disallow), got %d", count)
	}
}

func TestSQLCrawlerService_Crawl_IgnoresRobotsByDefault(t *testing.T) {
	fetcher := &fakeFetcher{pages: map[string]string{"http://a": "<html>a</html>"}}
	robots := &fakeRobots{disallowed: map[string]bool{"http://a": true}}
	repo := &recordingSQLRepo{}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "A", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}

	svc := application.NewSQLCrawlerService(fetcher, robots, repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, parse, nil)
	count, _ := svc.Crawl(context.Background(), ports.CrawlOptions{SeedURLs: []string{"http://a"}, MaxPages: 5}, nil)
	if count != 1 {
		t.Errorf("expected robots.txt to be ignored by default, got count=%d", count)
	}
}

func TestSQLCrawlerService_Crawl_SkipsThinContent(t *testing.T) {
	fetcher := &fakeFetcher{pages: map[string]string{"http://a": "<html>a</html>"}}
	robots := &fakeRobots{}
	repo := &recordingSQLRepo{}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	parse := func(html, pageURL string) (string, string, []string, string) { return "A", "zu kurz", nil, "" }

	svc := application.NewSQLCrawlerService(fetcher, robots, repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, parse, nil)
	count, _ := svc.Crawl(context.Background(), ports.CrawlOptions{SeedURLs: []string{"http://a"}, MaxPages: 5}, nil)
	if count != 0 {
		t.Errorf("expected thin content skipped, got %d", count)
	}
}

func TestSQLCrawlerService_Crawl_SaveErrorPropagates(t *testing.T) {
	fetcher := &fakeFetcher{pages: map[string]string{"http://a": "<html>a</html>"}}
	robots := &fakeRobots{}
	repo := &recordingSQLRepo{saveErr: errors.New("disk full")}
	embedder := &fakeEmbedder{vec: []float32{1, 0}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "A", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}

	svc := application.NewSQLCrawlerService(fetcher, robots, repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, parse, nil)
	_, err := svc.Crawl(context.Background(), ports.CrawlOptions{SeedURLs: []string{"http://a"}, MaxPages: 5}, nil)
	if err == nil {
		t.Error("expected repo error to propagate")
	}
}

func TestSQLCrawlerService_Crawl_EmbedErrorPropagates(t *testing.T) {
	fetcher := &fakeFetcher{pages: map[string]string{"http://a": "<html>a</html>"}}
	robots := &fakeRobots{}
	repo := &recordingSQLRepo{}
	embedder := &erroringEmbedder{}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "A", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}

	svc := application.NewSQLCrawlerService(fetcher, robots, repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, parse, nil)
	_, err := svc.Crawl(context.Background(), ports.CrawlOptions{SeedURLs: []string{"http://a"}, MaxPages: 5}, nil)
	if err == nil {
		t.Error("expected embed error to propagate")
	}
}

// textAwareEmbedder returns a distinct vector per exact input text, via a
// caller-supplied map -- unlike fakeEmbedder's single fixed vector, this
// lets a test tell a title Embed call apart from a body one, to verify a
// weighted title/body combination actually reaches SaveDocument rather
// than just checking a pass-through value both calls would return
// identically.
type textAwareEmbedder struct {
	vecByText map[string][]float32
}

func (e *textAwareEmbedder) Embed(_ context.Context, text string) ([]float32, error) {
	return e.vecByText[text], nil
}
func (e *textAwareEmbedder) Dimensions() int { return 2 }

// TestSQLCrawlerService_Crawl_BlendsTitleAndBodyEmbeddingsWhenWeightConfigured
// proves EmbeddingTitleWeight actually reaches EmbedTitleWeighted at crawl
// time: with a title and body that embed to orthogonal vectors, the saved
// embedding must be their weighted combination, not either one alone.
func TestSQLCrawlerService_Crawl_BlendsTitleAndBodyEmbeddingsWhenWeightConfigured(t *testing.T) {
	fetcher := &fakeFetcher{pages: map[string]string{"http://a/": "<html>a</html>"}}
	robots := &fakeRobots{}
	repo := &recordingSQLRepo{}
	embedder := &textAwareEmbedder{vecByText: map[string][]float32{
		"Title text": {1, 0},
		"Body text":  {0, 1},
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "Title text", "Body text", nil, ""
	}
	settings := domain.NewOperationalSettings(domain.OperationalSettingsValues{EmbeddingTitleWeight: 0.25})

	svc := application.NewSQLCrawlerService(fetcher, robots, repo, map[string]ports.EmbeddingProvider{domain.EmbeddingProviderHash: embedder}, parse, settings)
	if _, err := svc.Crawl(context.Background(), ports.CrawlOptions{SeedURLs: []string{"http://a/"}, MaxPages: 5}, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(repo.embeddings) != 1 {
		t.Fatalf("expected 1 saved document, got %d", len(repo.embeddings))
	}
	// 0.25*{1,0} + 0.75*{0,1} = {0.25, 0.75}
	got := repo.embeddings[0]
	if got[0] < 0.24 || got[0] > 0.26 || got[1] < 0.74 || got[1] > 0.76 {
		t.Errorf("expected the weighted title/body combination ~{0.25, 0.75}, got %v", got)
	}
}

// TestSQLCrawlerService_Crawl_ComputesEveryEnabledProviderNotJustOne
// proves the crawler embeds a page with EVERY currently-enabled provider,
// not just whichever is active for search -- the whole point of storing
// every enabled provider's embedding simultaneously (see
// domain.OperationalSettingsValues.EmbeddingHashEnabled and
// domain.EmbeddingHTTPEndpoint.Enabled) is that switching which one is
// active never needs a recompute, because all of them were already kept
// warm on every crawl.
func TestSQLCrawlerService_Crawl_ComputesEveryEnabledProviderNotJustOne(t *testing.T) {
	fetcher := &fakeFetcher{pages: map[string]string{"http://a/": "<html>a</html>"}}
	robots := &fakeRobots{}
	repo := &recordingSQLRepo{}
	hashEmbedder := &fakeEmbedder{vec: []float32{1, 0}}
	httpEmbedder := &fakeEmbedder{vec: []float32{0, 1, 0, 0}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "A", "genuegend inhalt text fuer die seite a hier bitte danke", nil, ""
	}
	embedders := map[string]ports.EmbeddingProvider{
		domain.EmbeddingProviderHash: hashEmbedder,
		"http":                       httpEmbedder,
	}

	svc := application.NewSQLCrawlerService(fetcher, robots, repo, embedders, parse, nil)
	if _, err := svc.Crawl(context.Background(), ports.CrawlOptions{SeedURLs: []string{"http://a/"}, MaxPages: 5}, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(repo.savedEmbeddings) != 1 {
		t.Fatalf("expected 1 saved document, got %d", len(repo.savedEmbeddings))
	}
	saved := repo.savedEmbeddings[0]
	if got := saved[domain.EmbeddingProviderHash]; len(got) != 2 || got[0] != 1 {
		t.Errorf("expected the hash provider's own vector saved, got %v", got)
	}
	if got := saved["http"]; len(got) != 4 || got[1] != 1 {
		t.Errorf("expected the http provider's own (differently-shaped) vector saved too, got %v", got)
	}
}

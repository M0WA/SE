package application

import (
	"context"
	"log"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

type sqlCrawlerService struct {
	fetcher ports.AuthFetcher
	robots  ports.RobotsChecker
	repo    ports.SQLRepository
	// embedders holds one ports.EmbeddingProvider per enabled provider --
	// every one gets its own embedding stored per document, not just the
	// one active for search.
	embedders map[string]ports.EmbeddingProvider
	parseHTML func(html, pageURL string) (title, text string, links []string, canonicalURL string)
	settings  *domain.OperationalSettings
}

// NewSQLCrawlerService is a CrawlerService that persists crawled documents
// (with embeddings) to a SQL-backed ports.SQLRepository. Each provider's
// rate limit is enforced inside its own httpembed.Embedder, not here.
func NewSQLCrawlerService(
	fetcher ports.AuthFetcher,
	robots ports.RobotsChecker,
	repo ports.SQLRepository,
	embedders map[string]ports.EmbeddingProvider,
	parseHTML func(string, string) (string, string, []string, string),
	settings *domain.OperationalSettings,
) ports.CrawlerService {
	return &sqlCrawlerService{
		fetcher: fetcher, robots: robots, repo: repo,
		embedders: embedders,
		parseHTML: parseHTML, settings: settings,
	}
}

func (c *sqlCrawlerService) Crawl(ctx context.Context, opts ports.CrawlOptions, onPage func(domain.CrawlPageEvent)) (int, error) {
	var isIndexed, isPathIndexed func([]string) map[string]bool
	if opts.PrioritizeUnindexed {
		isIndexed = c.buildIsIndexed(ctx)
		isPathIndexed = c.buildIsPathIndexed(ctx)
	}
	var isDomainIndexed func([]string) map[string]bool
	if opts.FollowIndexedDomains {
		isDomainIndexed = c.buildDomainIndexed(ctx)
	}
	return crawlLoop(ctx, c.fetcher, c.robots, c.parseHTML, c.settings, opts, isIndexed, isPathIndexed, isDomainIndexed, func(ctx context.Context, doc domain.Document) error {
		v := c.settings.Get()
		embeddings := make(map[string][]float32, len(c.embedders))
		for provider, embedder := range c.embedders {
			vec, err := EmbedTitleWeighted(ctx, embedder.Embed, doc.Title, doc.Text, v.EmbeddingTitleWeight)
			if err != nil {
				return err
			}
			embeddings[provider] = vec
		}
		return c.repo.SaveDocument(ctx, doc, embeddings, v.MaxDocumentVersions, v.TitleWeight)
	}, func(ctx context.Context, aliasURL, canonicalID string) error {
		return c.repo.RecordDocumentAlias(ctx, aliasURL, canonicalID, domain.DocumentAliasReasonCanonicalTag)
	}, onPage)
}

// buildDomainIndexed returns a closure crawlLoop calls to check whether a
// discovered link's host already has an indexed document (backing
// opts.FollowIndexedDomains), memoized per host. A failed lookup is
// cached as "not indexed" rather than retried.
func (c *sqlCrawlerService) buildDomainIndexed(ctx context.Context) func([]string) map[string]bool {
	cache := make(map[string]bool)
	return func(hosts []string) map[string]bool {
		var missing []string
		for _, h := range hosts {
			if _, ok := cache[h]; !ok {
				missing = append(missing, h)
			}
		}
		if len(missing) > 0 {
			indexed, err := c.repo.HostsIndexed(ctx, missing)
			for _, h := range missing {
				cache[h] = err == nil && indexed[h]
			}
		}
		result := make(map[string]bool, len(hosts))
		for _, h := range hosts {
			result[h] = cache[h]
		}
		return result
	}
}

// buildIsIndexed returns a batch predicate crawlLoop calls once per set of
// newly discovered links: one exact primary-key lookup per batch, so the
// answer holds for any host (including hosts beyond the seeds) and for
// sites of any size. A failed lookup reports nothing as indexed, so that
// batch is crawled in plain discovery order rather than failing the crawl.
func (c *sqlCrawlerService) buildIsIndexed(ctx context.Context) func(urls []string) map[string]bool {
	stripWWW := c.settings.Get().URLAliasWWWEnabled
	return func(urls []string) map[string]bool {
		idToURLs := make(map[string][]string, len(urls))
		ids := make([]string, 0, len(urls))
		for _, u := range urls {
			id := documentID(u, stripWWW)
			if _, seen := idToURLs[id]; !seen {
				ids = append(ids, id)
			}
			idToURLs[id] = append(idToURLs[id], u)
		}
		existing, err := c.repo.ExistingDocumentIDs(ctx, ids)
		if err != nil {
			log.Printf("crawl: prioritize-unindexed lookup failed, crawling this batch in discovery order: %v", err)
			return nil
		}
		known := make(map[string]bool, len(urls))
		for id := range existing {
			for _, u := range idToURLs[id] {
				known[u] = true
			}
		}
		return known
	}
}

// buildIsPathIndexed is buildIsIndexed's path-only sibling: reports whether
// a URL's path (any query string) already has an indexed document, so
// crawlLoop can rank a wholly new path over a new query string on an
// already-indexed path. Same batched-lookup/failure-handling shape as
// buildIsIndexed, over ExistingDocumentPaths/PathKey instead of
// ExistingDocumentIDs/documentID.
func (c *sqlCrawlerService) buildIsPathIndexed(ctx context.Context) func(urls []string) map[string]bool {
	stripWWW := c.settings.Get().URLAliasWWWEnabled
	return func(urls []string) map[string]bool {
		keyToURLs := make(map[string][]string, len(urls))
		keys := make([]string, 0, len(urls))
		for _, u := range urls {
			key := domain.PathKey(u, stripWWW)
			if _, seen := keyToURLs[key]; !seen {
				keys = append(keys, key)
			}
			keyToURLs[key] = append(keyToURLs[key], u)
		}
		existing, err := c.repo.ExistingDocumentPaths(ctx, keys)
		if err != nil {
			log.Printf("crawl: prioritize-unindexed path lookup failed, crawling this batch in discovery order: %v", err)
			return nil
		}
		known := make(map[string]bool, len(urls))
		for key := range existing {
			for _, u := range keyToURLs[key] {
				known[u] = true
			}
		}
		return known
	}
}

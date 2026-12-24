package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

type recordingFetcher struct {
	gotOptions []ports.FetchOptions
	html       string
	err        error
}

func (f *recordingFetcher) FetchWithOptions(_ context.Context, _ string, opts ports.FetchOptions) (string, error) {
	f.gotOptions = append(f.gotOptions, opts)
	if f.err != nil {
		return "", f.err
	}
	return f.html, nil
}

type crawlLoopFakeRobots struct{ disallowed map[string]bool }

func (r *crawlLoopFakeRobots) Allowed(_ context.Context, url string) bool { return !r.disallowed[url] }

// scopedFetcher is a fetcher fake for tests that need per-URL
// responses/errors and to record which URLs were fetched and when --
// domain-scoping, politeness-delay, and sitemap-discovery tests all need
// more than the single-html recordingFetcher above provides.
type scopedFetcher struct {
	pages map[string]string
	errs  map[string]error
	urls  []string
	times []time.Time
	opts  map[string]ports.FetchOptions
}

func (f *scopedFetcher) FetchWithOptions(_ context.Context, url string, opts ports.FetchOptions) (string, error) {
	f.urls = append(f.urls, url)
	f.times = append(f.times, time.Now())
	if f.opts == nil {
		f.opts = make(map[string]ports.FetchOptions)
	}
	f.opts[url] = opts
	if err, ok := f.errs[url]; ok {
		return "", err
	}
	return f.pages[url], nil
}

func TestCrawlLoop_PassesAuthOptionsToFetcher(t *testing.T) {
	fetcher := &recordingFetcher{html: "<html>ok</html>"}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "T", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	opts := ports.CrawlOptions{
		SeedURLs:      []string{"http://a"},
		MaxPages:      5,
		Cookie:        "session=xyz",
		BasicAuthUser: "bob",
		BasicAuthPass: "secret",
	}

	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected 1 crawled page, got %d", count)
	}
	if len(fetcher.gotOptions) != 1 {
		t.Fatalf("expected 1 fetch call, got %d", len(fetcher.gotOptions))
	}
	got := fetcher.gotOptions[0]
	if got.Cookie != "session=xyz" || got.BasicAuthUser != "bob" || got.BasicAuthPass != "secret" {
		t.Errorf("expected auth options to pass through, got %+v", got)
	}
}

func TestCrawlLoop_NoAuthOptionsMeansEmptyFetchOptions(t *testing.T) {
	fetcher := &recordingFetcher{html: "<html>ok</html>"}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "T", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a"}, MaxPages: 5}
	if _, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got := fetcher.gotOptions[0]
	if got.Cookie != "" || got.BasicAuthUser != "" || got.BasicAuthPass != "" {
		t.Errorf("expected empty fetch options, got %+v", got)
	}
}

func TestCrawlLoop_PassesUserAgentToFetcher(t *testing.T) {
	fetcher := &recordingFetcher{html: "<html>ok</html>"}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "T", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a"}, MaxPages: 5, UserAgent: "custom-bot/1.0"}
	if _, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fetcher.gotOptions[0].UserAgent != "custom-bot/1.0" {
		t.Errorf("expected UserAgent to pass through, got %+v", fetcher.gotOptions[0])
	}
}

func TestCrawlLoop_RobotsDisallowedOnlyWhenRespectRobotsSet(t *testing.T) {
	fetcher := &recordingFetcher{html: "<html>ok</html>"}
	robots := &crawlLoopFakeRobots{disallowed: map[string]bool{"http://a": true}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "T", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	var events []domain.CrawlPageEvent
	onPage := func(ev domain.CrawlPageEvent) { events = append(events, ev) }

	// Default: robots.txt ignored, so the disallowed page still gets crawled.
	opts := ports.CrawlOptions{SeedURLs: []string{"http://a"}, MaxPages: 5}
	count, err := crawlLoop(context.Background(), fetcher, robots, parse, nil, opts, nil, nil, nil, save, nil, onPage)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 1 {
		t.Errorf("expected robots.txt to be ignored by default, got count=%d", count)
	}
	if len(events) != 1 || events[0].Status != domain.CrawlPageIndexed {
		t.Errorf("expected the page to be indexed, got %+v", events)
	}
}

func TestCrawlLoop_RobotsDisallowedWhenRespectRobotsIsSet(t *testing.T) {
	fetcher := &recordingFetcher{html: "<html>ok</html>"}
	robots := &crawlLoopFakeRobots{disallowed: map[string]bool{"http://a": true}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "T", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	var events []domain.CrawlPageEvent
	onPage := func(ev domain.CrawlPageEvent) { events = append(events, ev) }

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a"}, MaxPages: 5, RespectRobots: true}
	count, err := crawlLoop(context.Background(), fetcher, robots, parse, nil, opts, nil, nil, nil, save, nil, onPage)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 0 {
		t.Errorf("expected robots.txt to be respected, got count=%d", count)
	}
	if len(events) != 1 || events[0].Status != domain.CrawlPageRobotsDisallowed {
		t.Errorf("expected a robots_disallowed event, got %+v", events)
	}
}

func TestCrawlLoop_FetchFailureIncludesErrorDetail(t *testing.T) {
	fetcher := &recordingFetcher{err: errors.New("dial tcp: connection refused")}
	parse := func(html, pageURL string) (string, string, []string, string) { return "", "", nil, "" }
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	var events []domain.CrawlPageEvent
	onPage := func(ev domain.CrawlPageEvent) { events = append(events, ev) }

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a"}, MaxPages: 5}
	if _, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, onPage); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(events) != 1 || events[0].Status != domain.CrawlPageFetchFailed {
		t.Fatalf("expected a fetch_failed event, got %+v", events)
	}
	if events[0].Error != "dial tcp: connection refused" {
		t.Errorf("expected the underlying error message, got %q", events[0].Error)
	}
}

// TestCrawlLoop_PerCrawlMinTextLengthOverridesGlobalDefault proves
// opts.MinTextLength (positive) wins over the global operational default --
// a page too short for this crawl's own tighter threshold is rejected even
// though it would have passed the global one.
func TestCrawlLoop_PerCrawlMinTextLengthOverridesGlobalDefault(t *testing.T) {
	fetcher := &recordingFetcher{html: "<html>ok</html>"}
	parse := func(html, pageURL string) (string, string, []string, string) { return "T", "twelve chars", nil, "" }
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	var events []domain.CrawlPageEvent
	onPage := func(ev domain.CrawlPageEvent) { events = append(events, ev) }

	// Global default (5) would happily accept "twelve chars" (12 chars);
	// the per-crawl override (50) must not.
	settings := domain.NewOperationalSettings(domain.OperationalSettingsValues{MinTextLength: 5})
	opts := ports.CrawlOptions{SeedURLs: []string{"http://a"}, MaxPages: 5, MinTextLength: 50}
	if _, err := crawlLoop(context.Background(), fetcher, nil, parse, settings, opts, nil, nil, nil, save, nil, onPage); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(events) != 1 || events[0].Status != domain.CrawlPageThinContent {
		t.Fatalf("expected the per-crawl MinTextLength override to reject this page, got %+v", events)
	}
}

// TestCrawlLoop_PerCrawlCrawlDelayOverridesGlobalDefault proves
// opts.CrawlDelayMs (positive) wins over the global operational default.
func TestCrawlLoop_PerCrawlCrawlDelayOverridesGlobalDefault(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a/1": "<html>a</html>",
		"http://a/2": "<html>b</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		if pageURL == "http://a/1" {
			return "T", "genuegend inhalt text fuer diese seite bitte danke", []string{"http://a/2"}, ""
		}
		return "T2", "genuegend inhalt text fuer diese andere seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }
	settings := domain.NewOperationalSettings(domain.OperationalSettingsValues{CrawlDelayMs: 0})

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a/1"}, MaxPages: 5, CrawlDelayMs: 30}
	if _, err := crawlLoop(context.Background(), fetcher, nil, parse, settings, opts, nil, nil, nil, save, nil, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gap := fetcher.times[1].Sub(fetcher.times[0]); gap < 25*time.Millisecond {
		t.Errorf("expected the per-crawl CrawlDelayMs override to apply (~30ms), got %v", gap)
	}
}

// TestCrawlLoop_PerCrawlFetchOptionsOverridesReachFetcher proves
// FetchTimeoutSeconds and MaxResponseKB reach the fetcher's FetchOptions,
// converted appropriately (KB to bytes).
func TestCrawlLoop_PerCrawlFetchOptionsOverridesReachFetcher(t *testing.T) {
	fetcher := &recordingFetcher{html: "<html>ok</html>"}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "T", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	opts := ports.CrawlOptions{
		SeedURLs: []string{"http://a"}, MaxPages: 5,
		FetchTimeoutSeconds: 45, MaxResponseKB: 10,
	}
	if _, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got := fetcher.gotOptions[0]
	if got.FetchTimeoutSeconds != 45 {
		t.Errorf("expected FetchTimeoutSeconds=45 to reach the fetcher, got %d", got.FetchTimeoutSeconds)
	}
	if got.MaxResponseBytes != 10*1024 {
		t.Errorf("expected MaxResponseKB=10 converted to 10240 bytes, got %d", got.MaxResponseBytes)
	}
}

// TestCrawlLoop_PrioritizeUnindexedFetchesFreshURLsFirst proves the
// two-tier queue: with PrioritizeUnindexed set and an isIndexed predicate
// reporting one of two seeds as already indexed, the not-yet-indexed seed
// is fetched first regardless of queue order, and a budget of 1 page
// spends itself on the fresh one.
func TestCrawlLoop_PrioritizeUnindexedFetchesFreshURLsFirst(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a/known": "<html>known</html>",
		"http://a/fresh": "<html>fresh</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "T", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }
	isIndexed := func(urls []string) map[string]bool {
		known := map[string]bool{}
		for _, u := range urls {
			known[u] = u == "http://a/known"
		}
		return known
	}

	// "known" listed first in SeedURLs, but with prioritization on and a
	// budget of only 1 page, "fresh" (not yet indexed) must be the one
	// actually fetched.
	opts := ports.CrawlOptions{
		SeedURLs: []string{"http://a/known", "http://a/fresh"}, MaxPages: 1,
		PrioritizeUnindexed: true,
	}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, isIndexed, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected exactly 1 page crawled, got %d", count)
	}
	if len(fetcher.urls) != 1 || fetcher.urls[0] != "http://a/fresh" {
		t.Errorf("expected the not-yet-indexed URL fetched first, got %v", fetcher.urls)
	}
}

// TestCrawlLoop_PrioritizeUnindexedClassifiesDiscoveredLinks proves the
// check also applies to links found while crawling, not just the seeds: a
// known link discovered before a fresh one is fetched after it.
func TestCrawlLoop_PrioritizeUnindexedClassifiesDiscoveredLinks(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a/":      "<html>seed</html>",
		"http://a/known": "<html>known</html>",
		"http://a/fresh": "<html>fresh</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		if pageURL == "http://a/" {
			return "T", "genuegend inhalt text fuer diese seite bitte danke", []string{"http://a/known", "http://a/fresh"}, ""
		}
		return "T", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }
	var batches [][]string
	isIndexed := func(urls []string) map[string]bool {
		batches = append(batches, urls)
		return map[string]bool{"http://a/known": true}
	}

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a/"}, MaxPages: 3, PrioritizeUnindexed: true}
	if _, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, isIndexed, nil, nil, save, nil, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"http://a/", "http://a/fresh", "http://a/known"}
	if len(fetcher.urls) != 3 || fetcher.urls[0] != want[0] || fetcher.urls[1] != want[1] || fetcher.urls[2] != want[2] {
		t.Errorf("expected %v, got %v", want, fetcher.urls)
	}
}

// TestCrawlLoop_PrioritizeUnindexedStillCoversKnownURLsWhenBudgetAllows
// proves prioritization only reorders, never drops, coverage: with enough
// budget for both, the already-indexed URL still gets crawled after the
// fresh one.
func TestCrawlLoop_PrioritizeUnindexedStillCoversKnownURLsWhenBudgetAllows(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a/known": "<html>known</html>",
		"http://a/fresh": "<html>fresh</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "T", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }
	isIndexed := func(urls []string) map[string]bool {
		known := map[string]bool{}
		for _, u := range urls {
			known[u] = u == "http://a/known"
		}
		return known
	}

	opts := ports.CrawlOptions{
		SeedURLs: []string{"http://a/known", "http://a/fresh"}, MaxPages: 5,
		PrioritizeUnindexed: true,
	}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, isIndexed, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 2 {
		t.Fatalf("expected both pages eventually crawled, got %d", count)
	}
	if len(fetcher.urls) != 2 || fetcher.urls[0] != "http://a/fresh" || fetcher.urls[1] != "http://a/known" {
		t.Errorf("expected fresh URL fetched before the known one, got %v", fetcher.urls)
	}
}

// TestCrawlLoop_PrioritizeUnindexedRanksWhollyNewPathOverNewQueryString
// proves the three-way split: a wholly new path ("fresh") dequeues before
// a new query string on an already-indexed path ("newparam"), which in
// turn dequeues before a URL already indexed exactly as given ("known").
func TestCrawlLoop_PrioritizeUnindexedRanksWhollyNewPathOverNewQueryString(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a/known":               "<html>known</html>",
		"http://a/indexed?unindexed=1": "<html>newparam</html>",
		"http://a/fresh":               "<html>fresh</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "T", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }
	isIndexed := func(urls []string) map[string]bool {
		known := map[string]bool{}
		for _, u := range urls {
			known[u] = u == "http://a/known"
		}
		return known
	}
	isPathIndexed := func(urls []string) map[string]bool {
		pathKnown := map[string]bool{}
		for _, u := range urls {
			pathKnown[u] = u == "http://a/known" || u == "http://a/indexed?unindexed=1"
		}
		return pathKnown
	}

	opts := ports.CrawlOptions{
		SeedURLs:            []string{"http://a/known", "http://a/indexed?unindexed=1", "http://a/fresh"},
		MaxPages:            1,
		PrioritizeUnindexed: true,
	}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, isIndexed, isPathIndexed, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected exactly 1 page crawled, got %d", count)
	}
	if len(fetcher.urls) != 1 || fetcher.urls[0] != "http://a/fresh" {
		t.Errorf("expected the wholly new path fetched first, got %v", fetcher.urls)
	}

	// With enough budget for all three, the new-query-string URL must still
	// come before the exactly-known one.
	fetcher2 := &scopedFetcher{pages: fetcher.pages}
	opts.MaxPages = 5
	if _, err := crawlLoop(context.Background(), fetcher2, nil, parse, nil, opts, isIndexed, isPathIndexed, nil, save, nil, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"http://a/fresh", "http://a/indexed?unindexed=1", "http://a/known"}
	if len(fetcher2.urls) != 3 || fetcher2.urls[0] != want[0] || fetcher2.urls[1] != want[1] || fetcher2.urls[2] != want[2] {
		t.Errorf("expected %v, got %v", want, fetcher2.urls)
	}
}

// TestCrawlLoop_PrioritizeUnindexedWithNilIsIndexedBehavesAsPlainFIFO
// proves the "asked for it but can't tell fresh from known" fallback (e.g.
// the already-indexed lookup failed): with isIndexed nil, order stays
// exactly the plain FIFO queue order, matching PrioritizeUnindexed=false.
func TestCrawlLoop_PrioritizeUnindexedWithNilIsIndexedBehavesAsPlainFIFO(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a/1": "<html>a</html>",
		"http://a/2": "<html>b</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "T", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	opts := ports.CrawlOptions{
		SeedURLs: []string{"http://a/1", "http://a/2"}, MaxPages: 1,
		PrioritizeUnindexed: true,
	}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 1 || len(fetcher.urls) != 1 || fetcher.urls[0] != "http://a/1" {
		t.Errorf("expected plain FIFO order (http://a/1 first) when isIndexed is nil, got %v", fetcher.urls)
	}
}

func TestCrawlLoop_ThinContentIncludesLengthDetail(t *testing.T) {
	fetcher := &recordingFetcher{html: "<html>ok</html>"}
	parse := func(html, pageURL string) (string, string, []string, string) { return "T", "too short", nil, "" }
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	var events []domain.CrawlPageEvent
	onPage := func(ev domain.CrawlPageEvent) { events = append(events, ev) }

	settings := domain.NewOperationalSettings(domain.OperationalSettingsValues{MinTextLength: 50})
	opts := ports.CrawlOptions{SeedURLs: []string{"http://a"}, MaxPages: 5}
	if _, err := crawlLoop(context.Background(), fetcher, nil, parse, settings, opts, nil, nil, nil, save, nil, onPage); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(events) != 1 || events[0].Status != domain.CrawlPageThinContent {
		t.Fatalf("expected a thin_content event, got %+v", events)
	}
	if events[0].Error != "9 characters, need at least 50" {
		t.Errorf("expected a length detail message, got %q", events[0].Error)
	}
}

func TestCrawlLoop_IndexedEventIncludesDiagnosticDetail(t *testing.T) {
	fetcher := &recordingFetcher{html: "<html>ok</html>"}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "T", "genuegend inhalt text fuer diese seite bitte danke", []string{"http://a/b", "http://a/c"}, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	var events []domain.CrawlPageEvent
	onPage := func(ev domain.CrawlPageEvent) { events = append(events, ev) }

	before := time.Now()
	opts := ports.CrawlOptions{SeedURLs: []string{"http://a/"}, MaxPages: 1}
	if _, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, onPage); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	after := time.Now()

	if len(events) != 1 || events[0].Status != domain.CrawlPageIndexed {
		t.Fatalf("expected 1 indexed event, got %+v", events)
	}
	ev := events[0]
	if ev.DocLength != len("genuegend inhalt text fuer diese seite bitte danke") {
		t.Errorf("expected DocLength to reflect the extracted text, got %d", ev.DocLength)
	}
	if ev.LinksFound != 2 {
		t.Errorf("expected LinksFound=2, got %d", ev.LinksFound)
	}
	if ev.FetchedAt.Before(before) || ev.FetchedAt.After(after) {
		t.Errorf("expected FetchedAt within the test's time window, got %v (window %v..%v)", ev.FetchedAt, before, after)
	}
	if ev.DurationMs < 0 {
		t.Errorf("expected a non-negative DurationMs, got %d", ev.DurationMs)
	}
}

func TestCrawlLoop_RobotsDisallowedEventHasNoDuration(t *testing.T) {
	fetcher := &recordingFetcher{html: "<html>ok</html>"}
	robots := &crawlLoopFakeRobots{disallowed: map[string]bool{"http://a/": true}}
	parse := func(html, pageURL string) (string, string, []string, string) { return "", "", nil, "" }
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	var events []domain.CrawlPageEvent
	onPage := func(ev domain.CrawlPageEvent) { events = append(events, ev) }

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a/"}, MaxPages: 1, RespectRobots: true}
	if _, err := crawlLoop(context.Background(), fetcher, robots, parse, nil, opts, nil, nil, nil, save, nil, onPage); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(events) != 1 || events[0].DurationMs != 0 {
		t.Errorf("expected a robots_disallowed event with DurationMs=0 (no fetch attempted), got %+v", events)
	}
	if events[0].FetchedAt.IsZero() {
		t.Error("expected FetchedAt to still be set even though no fetch happened")
	}
}

func TestDocumentID_DeterministicForSameURL(t *testing.T) {
	a := documentID("https://example.com/page", true)
	b := documentID("https://example.com/page", true)
	if a != b {
		t.Errorf("expected the same URL to always produce the same ID, got %q and %q", a, b)
	}
}

func TestDocumentID_DiffersForDifferentURLs(t *testing.T) {
	a := documentID("https://example.com/page1", true)
	b := documentID("https://example.com/page2", true)
	if a == b {
		t.Errorf("expected different URLs to produce different IDs, both got %q", a)
	}
}

func TestCrawlLoop_RecrawlingSameURLReusesSameDocumentID(t *testing.T) {
	fetcher := &recordingFetcher{html: "<html>ok</html>"}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "T", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}
	var savedIDs []string
	save := func(ctx context.Context, doc domain.Document) error {
		savedIDs = append(savedIDs, doc.ID)
		return nil
	}

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a"}, MaxPages: 1}
	if _, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil); err != nil {
		t.Fatalf("unexpected error on first crawl: %v", err)
	}
	if _, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil); err != nil {
		t.Fatalf("unexpected error on second crawl: %v", err)
	}

	if len(savedIDs) != 2 || savedIDs[0] != savedIDs[1] {
		t.Errorf("expected re-crawling the same URL to reuse the same document ID, got %v", savedIDs)
	}
}

func TestCrawlLoop_StaysOnSeedDomainByDefault(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a.example/start": "<html>start</html>",
		"http://a.example/other": "<html>other</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		if pageURL == "http://a.example/start" {
			return "T", "genuegend inhalt text fuer diese seite bitte danke", []string{"http://a.example/other", "http://b.example/x"}, ""
		}
		return "T2", "genuegend inhalt text fuer diese andere seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a.example/start"}, MaxPages: 10}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 2 {
		t.Errorf("expected 2 pages crawled (seed + same-domain link), got %d", count)
	}
	for _, u := range fetcher.urls {
		if u == "http://b.example/x" {
			t.Error("expected the off-domain link not to be fetched by default")
		}
	}
}

func TestCrawlLoop_LinkScopeAnyFollowsOtherDomains(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a.example/start": "<html>start</html>",
		"http://a.example/other": "<html>other</html>",
		"http://b.example/x":     "<html>x</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		if pageURL == "http://a.example/start" {
			return "T", "genuegend inhalt text fuer diese seite bitte danke", []string{"http://a.example/other", "http://b.example/x"}, ""
		}
		return "T2", "genuegend inhalt text fuer diese andere seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a.example/start"}, MaxPages: 10, LinkScope: domain.LinkScopeAny}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 3 {
		t.Errorf("expected all 3 pages crawled when link_scope is any, got %d", count)
	}
}

// TestCrawlLoop_LinkScopeHostRejectsSameDomainSubdomain proves
// domain.LinkScopeHost is stricter than the default LinkScopeDomain --
// even a subdomain of the seed's own registrable domain is off scope.
func TestCrawlLoop_LinkScopeHostRejectsSameDomainSubdomain(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://www.example.com/start": "<html>start</html>",
		"http://blog.example.com/x":    "<html>x</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		if pageURL == "http://www.example.com/start" {
			return "T", "genuegend inhalt text fuer diese seite bitte danke", []string{"http://blog.example.com/x"}, ""
		}
		return "T2", "genuegend inhalt text fuer diese andere seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	opts := ports.CrawlOptions{SeedURLs: []string{"http://www.example.com/start"}, MaxPages: 10, LinkScope: domain.LinkScopeHost}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 1 {
		t.Errorf("expected the subdomain link rejected under link_scope=host, got count=%d", count)
	}
}

// TestCrawlLoop_LinkScopeDomainAllowsSameRegistrableDomainSubdomain proves
// the default LinkScopeDomain follows a link to a different subdomain of
// the seed's own registrable domain, but still rejects a genuinely
// different domain.
func TestCrawlLoop_LinkScopeDomainAllowsSameRegistrableDomainSubdomain(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://www.example.com/start": "<html>start</html>",
		"http://blog.example.com/x":    "<html>x</html>",
		"http://other.org/y":           "<html>y</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		if pageURL == "http://www.example.com/start" {
			return "T", "genuegend inhalt text fuer diese seite bitte danke", []string{"http://blog.example.com/x", "http://other.org/y"}, ""
		}
		return "T2", "genuegend inhalt text fuer diese andere seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	opts := ports.CrawlOptions{SeedURLs: []string{"http://www.example.com/start"}, MaxPages: 10, LinkScope: domain.LinkScopeDomain}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 2 {
		t.Errorf("expected the same-registrable-domain subdomain crawled but the different domain rejected, got count=%d", count)
	}
	for _, u := range fetcher.urls {
		if u == "http://other.org/y" {
			t.Error("expected the genuinely different domain not to be fetched under link_scope=domain")
		}
	}
}

// TestCrawlLoop_LinkScopeTLDAllowsSameNameDifferentTLD proves LinkScopeTLD
// is broader than LinkScopeDomain -- it follows a link to the same domain
// name under a completely different TLD (and a subdomain of it), but still
// rejects a different domain name that happens to share the seed's TLD.
func TestCrawlLoop_LinkScopeTLDAllowsSameNameDifferentTLD(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://www.example.com/start": "<html>start</html>",
		"http://example.org/x":         "<html>x</html>",
		"http://blog.example.de/y":     "<html>y</html>",
		"http://other.com/z":           "<html>z</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		if pageURL == "http://www.example.com/start" {
			return "T", "genuegend inhalt text fuer diese seite bitte danke", []string{"http://example.org/x", "http://blog.example.de/y", "http://other.com/z"}, ""
		}
		return "T2", "genuegend inhalt text fuer diese andere seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	opts := ports.CrawlOptions{SeedURLs: []string{"http://www.example.com/start"}, MaxPages: 10, LinkScope: domain.LinkScopeTLD}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 3 {
		t.Errorf("expected both same-name TLD variants crawled but the different-name domain rejected, got count=%d", count)
	}
	for _, u := range fetcher.urls {
		if u == "http://other.com/z" {
			t.Error("expected a different domain name to not be fetched under link_scope=tld, even sharing the seed's TLD")
		}
	}
}

// TestCrawlLoop_LinkScopeDomainRejectsSameNameDifferentTLD proves
// LinkScopeDomain (the stricter, default tier) rejects exactly the
// different-TLD-same-name link that LinkScopeTLD allows -- the two tiers
// genuinely differ, not just in name.
func TestCrawlLoop_LinkScopeDomainRejectsSameNameDifferentTLD(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://www.example.com/start": "<html>start</html>",
		"http://example.org/x":         "<html>x</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		if pageURL == "http://www.example.com/start" {
			return "T", "genuegend inhalt text fuer diese seite bitte danke", []string{"http://example.org/x"}, ""
		}
		return "T2", "genuegend inhalt text fuer diese andere seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	opts := ports.CrawlOptions{SeedURLs: []string{"http://www.example.com/start"}, MaxPages: 10, LinkScope: domain.LinkScopeDomain}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 1 {
		t.Errorf("expected the different-TLD domain rejected under link_scope=domain, got count=%d", count)
	}
}

// TestCrawlLoop_LinkScopeDefaultInheritsGlobalSetting proves opts.LinkScope
// left blank falls back to the Tuning page's global default (via
// settings.Get().LinkScope), not to the old strict host-only behavior.
func TestCrawlLoop_LinkScopeDefaultInheritsGlobalSetting(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://www.example.com/start": "<html>start</html>",
		"http://blog.example.com/x":    "<html>x</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		if pageURL == "http://www.example.com/start" {
			return "T", "genuegend inhalt text fuer diese seite bitte danke", []string{"http://blog.example.com/x"}, ""
		}
		return "T2", "genuegend inhalt text fuer diese andere seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	settings := domain.NewOperationalSettings(domain.OperationalSettingsValues{LinkScope: domain.LinkScopeHost})
	opts := ports.CrawlOptions{SeedURLs: []string{"http://www.example.com/start"}, MaxPages: 10}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, settings, opts, nil, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 1 {
		t.Errorf("expected opts.LinkScope=='' to inherit the global default (host), got count=%d", count)
	}
}

func TestCrawlLoop_MultipleSeedsAllCountAsOnDomain(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a.example/start": "<html>a</html>",
		"http://b.example/start": "<html>b</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "T", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a.example/start", "http://b.example/start"}, MaxPages: 10}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 2 {
		t.Errorf("expected both seeds' own hosts treated as on-domain, got %d", count)
	}
}

func TestCrawlLoop_WaitsCrawlDelayBetweenFetches(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a/1": "<html>a</html>",
		"http://a/2": "<html>b</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		if pageURL == "http://a/1" {
			return "T", "genuegend inhalt text fuer diese seite bitte danke", []string{"http://a/2"}, ""
		}
		return "T2", "genuegend inhalt text fuer diese andere seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }
	settings := domain.NewOperationalSettings(domain.OperationalSettingsValues{CrawlDelayMs: 30})

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a/1"}, MaxPages: 5}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, settings, opts, nil, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 2 {
		t.Fatalf("expected 2 pages crawled, got %d", count)
	}
	if len(fetcher.times) != 2 {
		t.Fatalf("expected 2 fetch calls, got %d", len(fetcher.times))
	}
	if gap := fetcher.times[1].Sub(fetcher.times[0]); gap < 25*time.Millisecond {
		t.Errorf("expected at least ~30ms between fetches, got %v", gap)
	}
}

func TestCrawlLoop_ZeroCrawlDelayMeansNoWait(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a/1": "<html>a</html>",
		"http://a/2": "<html>b</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		if pageURL == "http://a/1" {
			return "T", "genuegend inhalt text fuer diese seite bitte danke", []string{"http://a/2"}, ""
		}
		return "T2", "genuegend inhalt text fuer diese andere seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }
	settings := domain.NewOperationalSettings(domain.OperationalSettingsValues{CrawlDelayMs: 0})

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a/1"}, MaxPages: 5}
	start := time.Now()
	if _, err := crawlLoop(context.Background(), fetcher, nil, parse, settings, opts, nil, nil, nil, save, nil, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 20*time.Millisecond {
		t.Errorf("expected no delay with CrawlDelayMs=0, took %v", elapsed)
	}
}

func TestCrawlLoop_CancelledContextDuringDelayStopsTheCrawl(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a/1": "<html>a</html>",
		"http://a/2": "<html>b</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		if pageURL == "http://a/1" {
			return "T", "genuegend inhalt text fuer diese seite bitte danke", []string{"http://a/2"}, ""
		}
		return "T2", "genuegend inhalt text fuer diese andere seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }
	settings := domain.NewOperationalSettings(domain.OperationalSettingsValues{CrawlDelayMs: 200})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a/1"}, MaxPages: 5}
	count, err := crawlLoop(ctx, fetcher, nil, parse, settings, opts, nil, nil, nil, save, nil, nil)
	if err == nil {
		t.Fatal("expected the cancelled context to surface as an error")
	}
	if count != 1 {
		t.Errorf("expected the first page still counted before cancellation, got %d", count)
	}
	if len(fetcher.times) != 1 {
		t.Errorf("expected only the first fetch to happen before cancellation, got %d calls", len(fetcher.times))
	}
}

// TestCrawlLoop_AlreadyCancelledContextStopsBeforeAnyFetch proves the loop
// checks ctx itself on every iteration (not only inside the crawl-delay
// wait, which only ever runs between fetches when CrawlDelayMs > 0) -- a
// context cancelled before crawlLoop is even called (or with no delay
// configured at all) must still stop it from fetching, since this is what
// Handler.CancelCrawlJob relies on to stop a running crawl promptly.
func TestCrawlLoop_AlreadyCancelledContextStopsBeforeAnyFetch(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{"http://a/1": "<html>a</html>"}}
	parse := func(html, pageURL string) (string, string, []string, string) { return "T", "irrelevant", nil, "" }
	save := func(ctx context.Context, doc domain.Document) error { return nil }
	settings := domain.NewOperationalSettings(domain.OperationalSettingsValues{})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a/1"}, MaxPages: 5}
	count, err := crawlLoop(ctx, fetcher, nil, parse, settings, opts, nil, nil, nil, save, nil, nil)
	if err == nil {
		t.Fatal("expected the already-cancelled context to surface as an error")
	}
	if count != 0 {
		t.Errorf("expected no pages counted, got %d", count)
	}
	if len(fetcher.times) != 0 {
		t.Errorf("expected no fetch to happen at all, got %d calls", len(fetcher.times))
	}
}

func TestCrawlLoop_UseSitemapEnqueuesDiscoveredURLs(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a.example/start":        "<html>start</html>",
		"http://a.example/sitemap.xml":  `<?xml version="1.0"?><urlset><url><loc>http://a.example/from-sitemap</loc></url></urlset>`,
		"http://a.example/from-sitemap": "<html>from sitemap</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "T", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a.example/start"}, MaxPages: 10, UseSitemap: true}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 2 {
		t.Errorf("expected the seed plus the sitemap-discovered URL crawled, got %d", count)
	}
}

// TestCrawlLoop_SitemapFetchForcesNoRender proves the sitemap.xml fetch
// always sets NoRender, regardless of this crawl's own Renderer -- a
// render-aware fetcher (see application.RenderAwareFetcher) must never
// hand XML to a real browser, which would corrupt it before
// parseSitemap ever sees it.
func TestCrawlLoop_SitemapFetchForcesNoRender(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a.example/start":       "<html>start</html>",
		"http://a.example/sitemap.xml": `<?xml version="1.0"?><urlset></urlset>`,
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "T", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	opts := ports.CrawlOptions{
		SeedURLs: []string{"http://a.example/start"}, MaxPages: 10, UseSitemap: true,
		Renderer: domain.RendererChromium,
	}
	if _, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	sitemapOpts, ok := fetcher.opts["http://a.example/sitemap.xml"]
	if !ok {
		t.Fatal("expected the sitemap URL to have been fetched")
	}
	if !sitemapOpts.NoRender {
		t.Error("expected the sitemap fetch to set NoRender, regardless of the crawl's own Renderer")
	}

	pageOpts, ok := fetcher.opts["http://a.example/start"]
	if !ok {
		t.Fatal("expected the seed page to have been fetched")
	}
	if pageOpts.NoRender {
		t.Error("expected the ordinary page fetch to NOT set NoRender")
	}
	if pageOpts.Renderer != domain.RendererChromium {
		t.Errorf("expected the ordinary page fetch to carry the crawl's Renderer, got %q", pageOpts.Renderer)
	}
}

func TestCrawlLoop_SitemapURLsRespectOffDomainRule(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a.example/start":       "<html>start</html>",
		"http://a.example/sitemap.xml": `<?xml version="1.0"?><urlset><url><loc>http://other.example/x</loc></url></urlset>`,
		"http://other.example/x":       "<html>x</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "T", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a.example/start"}, MaxPages: 10, UseSitemap: true}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 1 {
		t.Errorf("expected the off-domain sitemap URL to be skipped, got count=%d", count)
	}
}

func TestCrawlLoop_SitemapNotFetchedWhenUseSitemapIsFalse(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a.example/start":       "<html>start</html>",
		"http://a.example/sitemap.xml": `<?xml version="1.0"?><urlset><url><loc>http://a.example/from-sitemap</loc></url></urlset>`,
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "T", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a.example/start"}, MaxPages: 10}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 1 {
		t.Errorf("expected only the seed crawled without use_sitemap, got %d", count)
	}
	for _, u := range fetcher.urls {
		if u == "http://a.example/sitemap.xml" {
			t.Error("expected sitemap.xml not to be fetched when use_sitemap is false")
		}
	}
}

func TestCrawlLoop_MissingSitemapIsSkippedSilently(t *testing.T) {
	fetcher := &scopedFetcher{
		pages: map[string]string{"http://a.example/start": "<html>start</html>"},
		errs:  map[string]error{"http://a.example/sitemap.xml": errors.New("404 not found")},
	}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "T", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a.example/start"}, MaxPages: 10, UseSitemap: true}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 1 {
		t.Errorf("expected only the seed crawled when sitemap.xml can't be fetched, got %d", count)
	}
}

func TestCrawlLoop_UnparseableSitemapIsSkippedSilently(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a.example/start":       "<html>start</html>",
		"http://a.example/sitemap.xml": "not xml at all",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		return "T", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a.example/start"}, MaxPages: 10, UseSitemap: true}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 1 {
		t.Errorf("expected only the seed crawled when sitemap.xml is unparseable, got %d", count)
	}
}

// TestNewLinkScopeMatcher_SkipsSeedsWithNoHost proves a seed URL that
// carries no host (a relative/opaque reference, not a real error from
// url.Parse -- it accepts almost anything) is simply skipped rather than
// causing a panic or an entry with an empty-string host.
func TestNewLinkScopeMatcher_SkipsSeedsWithNoHost(t *testing.T) {
	m := newLinkScopeMatcher([]string{"not a url with no host", "http://a.example"})
	if len(m.hosts) != 1 || !m.hosts["a.example"] {
		t.Errorf("expected only the well-formed seed's host recorded, got %+v", m.hosts)
	}
}

// TestLinkScopeMatcher_Allows_RejectsLinksWithNoHost proves a discovered
// link with no host is rejected under every scope except LinkScopeAny
// (which never even parses the URL).
func TestLinkScopeMatcher_Allows_RejectsLinksWithNoHost(t *testing.T) {
	m := newLinkScopeMatcher([]string{"http://a.example"})
	if m.allows("not a url with no host", domain.LinkScopeDomain) {
		t.Error("expected a hostless link rejected under link_scope=domain")
	}
	if m.allows("not a url with no host", domain.LinkScopeHost) {
		t.Error("expected a hostless link rejected under link_scope=host")
	}
	if m.allows("not a url with no host", domain.LinkScopeTLD) {
		t.Error("expected a hostless link rejected under link_scope=tld")
	}
	if !m.allows("not a url with no host", domain.LinkScopeAny) {
		t.Error("expected link_scope=any to allow anything, even a hostless string")
	}
}

func TestDomainListMatcher_MatchesRegistrableDomainAndSubdomains(t *testing.T) {
	m := newDomainListMatcher([]string{"Example.com", " other.example ", ""})
	for _, host := range []string{"example.com", "www.example.com", "EXAMPLE.COM", "other.example"} {
		if !m.matches(host) {
			t.Errorf("expected %q to match, got false", host)
		}
	}
	if m.matches("unrelated.example") {
		t.Error("expected an unrelated domain not to match")
	}
	if m.matches("") {
		t.Error("expected an empty host not to match")
	}
}

func TestDomainListMatcher_EmptyListMatchesNothing(t *testing.T) {
	m := newDomainListMatcher(nil)
	if m.matches("example.com") {
		t.Error("expected an empty domain list to match nothing")
	}
}

// TestCrawlLoop_BlockedDomainsRejectsLinkEvenWithinScope proves
// BlockedDomains overrides LinkScope: a link that link_scope=any would
// otherwise allow is still rejected once its domain is blocklisted.
func TestCrawlLoop_BlockedDomainsRejectsLinkEvenWithinScope(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a.example/start":   "<html>start</html>",
		"http://blocked.example/x": "<html>x</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		if pageURL == "http://a.example/start" {
			return "T", "genuegend inhalt text fuer diese seite bitte danke", []string{"http://blocked.example/x"}, ""
		}
		return "T2", "genuegend inhalt text fuer diese andere seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	opts := ports.CrawlOptions{
		SeedURLs: []string{"http://a.example/start"}, MaxPages: 10,
		LinkScope: domain.LinkScopeAny, BlockedDomains: []string{"blocked.example"},
	}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 1 {
		t.Errorf("expected the blocklisted domain rejected even under link_scope=any, got count=%d", count)
	}
}

// TestCrawlLoop_AllowedDomainsAllowsLinkOutsideScope proves AllowedDomains
// widens LinkScope: a link that link_scope=host would otherwise reject is
// followed once its domain is explicitly allowlisted.
func TestCrawlLoop_AllowedDomainsAllowsLinkOutsideScope(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a.example/start":   "<html>start</html>",
		"http://allowed.example/x": "<html>x</html>",
		"http://other.example/y":   "<html>y</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		if pageURL == "http://a.example/start" {
			return "T", "genuegend inhalt text fuer diese seite bitte danke", []string{"http://allowed.example/x", "http://other.example/y"}, ""
		}
		return "T2", "genuegend inhalt text fuer diese andere seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	opts := ports.CrawlOptions{
		SeedURLs: []string{"http://a.example/start"}, MaxPages: 10,
		LinkScope: domain.LinkScopeHost, AllowedDomains: []string{"allowed.example"},
	}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 2 {
		t.Errorf("expected the allowlisted domain followed despite link_scope=host, got count=%d", count)
	}
	for _, u := range fetcher.urls {
		if u == "http://other.example/y" {
			t.Error("expected the non-allowlisted, out-of-scope domain still rejected")
		}
	}
}

// TestCrawlLoop_BlockedDomainsTakesPrecedenceOverAllowedDomains proves
// BlockedDomains wins even when the same domain is also allowlisted --
// blocking is the stronger, always-wins signal.
func TestCrawlLoop_BlockedDomainsTakesPrecedenceOverAllowedDomains(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a.example/start": "<html>start</html>",
		"http://both.example/x":  "<html>x</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		if pageURL == "http://a.example/start" {
			return "T", "genuegend inhalt text fuer diese seite bitte danke", []string{"http://both.example/x"}, ""
		}
		return "T2", "genuegend inhalt text fuer diese andere seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	opts := ports.CrawlOptions{
		SeedURLs: []string{"http://a.example/start"}, MaxPages: 10,
		AllowedDomains: []string{"both.example"}, BlockedDomains: []string{"both.example"},
	}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 1 {
		t.Errorf("expected BlockedDomains to win over AllowedDomains for the same domain, got count=%d", count)
	}
}

// TestCrawlLoop_BlockingASubdomainDoesNotBlockItsApexOrSiblings proves
// BlockedDomains/AllowedDomains match a configured subdomain exactly (plus
// its own subdomains), never the apex domain it belongs to or an
// unrelated sibling subdomain -- a real reported bug: blocking only
// "dl.example.com" used to collapse (via registrable-domain matching) to
// blocking all of "example.com", silently also rejecting an allowlisted
// "example.com" link.
func TestCrawlLoop_BlockingASubdomainDoesNotBlockItsApexOrSiblings(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a.example/start":     "<html>start</html>",
		"http://example.com/a":       "<html>a</html>",
		"http://dl.example.com/file": "<html>file</html>",
		"http://cdn.example.com/x":   "<html>x</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		if pageURL == "http://a.example/start" {
			return "T", "genuegend inhalt text fuer diese seite bitte danke",
				[]string{"http://example.com/a", "http://dl.example.com/file", "http://cdn.example.com/x"}, ""
		}
		return "T2", "genuegend inhalt text fuer diese andere seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	opts := ports.CrawlOptions{
		SeedURLs: []string{"http://a.example/start"}, MaxPages: 10,
		AllowedDomains: []string{"example.com"}, BlockedDomains: []string{"dl.example.com"},
	}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 3 {
		t.Fatalf("expected the seed plus example.com and its unrelated subdomain cdn.example.com crawled, got count=%d, urls=%v", count, fetcher.urls)
	}
	for _, u := range fetcher.urls {
		if u == "http://dl.example.com/file" {
			t.Error("expected the explicitly blocked subdomain rejected")
		}
	}
}

// TestCrawlLoop_FollowIndexedDomainsAllowsAlreadyIndexedHostOutsideScope
// proves opts.FollowIndexedDomains (backed by a non-nil isDomainIndexed)
// widens scope to any out-of-scope link whose host is already indexed,
// while a not-yet-indexed out-of-scope link is still rejected.
func TestCrawlLoop_FollowIndexedDomainsAllowsAlreadyIndexedHostOutsideScope(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a.example/start":   "<html>start</html>",
		"http://indexed.example/x": "<html>x</html>",
		"http://unknown.example/y": "<html>y</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		if pageURL == "http://a.example/start" {
			return "T", "genuegend inhalt text fuer diese seite bitte danke", []string{"http://indexed.example/x", "http://unknown.example/y"}, ""
		}
		return "T2", "genuegend inhalt text fuer diese andere seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }
	var gotHosts [][]string
	isDomainIndexed := func(hosts []string) map[string]bool {
		gotHosts = append(gotHosts, hosts)
		return map[string]bool{"indexed.example": true}
	}

	opts := ports.CrawlOptions{
		SeedURLs: []string{"http://a.example/start"}, MaxPages: 10,
		LinkScope: domain.LinkScopeHost, FollowIndexedDomains: true,
	}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, isDomainIndexed, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 2 {
		t.Errorf("expected the already-indexed domain followed, got count=%d", count)
	}
	for _, u := range fetcher.urls {
		if u == "http://unknown.example/y" {
			t.Error("expected the not-yet-indexed, out-of-scope domain still rejected")
		}
	}
	if len(gotHosts) != 1 {
		t.Fatalf("expected isDomainIndexed called exactly once per enqueue batch, got %d calls", len(gotHosts))
	}
}

// TestCrawlLoop_FollowIndexedDomainsBlockedDomainStillWins proves
// BlockedDomains overrides even an already-indexed domain -- blocking is
// the strongest signal, ahead of both LinkScope/AllowedDomains and
// FollowIndexedDomains.
func TestCrawlLoop_FollowIndexedDomainsBlockedDomainStillWins(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a.example/start":   "<html>start</html>",
		"http://blocked.example/x": "<html>x</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		if pageURL == "http://a.example/start" {
			return "T", "genuegend inhalt text fuer diese seite bitte danke", []string{"http://blocked.example/x"}, ""
		}
		return "T2", "genuegend inhalt text fuer diese andere seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }
	isDomainIndexed := func(hosts []string) map[string]bool {
		return map[string]bool{"blocked.example": true}
	}

	opts := ports.CrawlOptions{
		SeedURLs: []string{"http://a.example/start"}, MaxPages: 10,
		LinkScope: domain.LinkScopeHost, FollowIndexedDomains: true,
		BlockedDomains: []string{"blocked.example"},
	}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, isDomainIndexed, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 1 {
		t.Errorf("expected the blocklisted domain rejected even though already indexed, got count=%d", count)
	}
}

// TestCrawlLoop_NilIsDomainIndexedNeverConsultedWithoutFollowIndexedDomains
// proves crawlLoop itself is nil-safe when isDomainIndexed is nil (the
// FollowIndexedDomains-off case sql_crawler_service.go builds) -- an
// out-of-scope link is simply rejected, never a panic.
func TestCrawlLoop_NilIsDomainIndexedNeverConsultedWithoutFollowIndexedDomains(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a.example/start": "<html>start</html>",
		"http://other.example/x": "<html>x</html>",
	}}
	parse := func(html, pageURL string) (string, string, []string, string) {
		if pageURL == "http://a.example/start" {
			return "T", "genuegend inhalt text fuer diese seite bitte danke", []string{"http://other.example/x"}, ""
		}
		return "T2", "genuegend inhalt text fuer diese andere seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a.example/start"}, MaxPages: 10, LinkScope: domain.LinkScopeHost}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 1 {
		t.Errorf("expected the out-of-scope domain rejected with isDomainIndexed nil, got count=%d", count)
	}
}

func TestRegistrableDomain_FallsBackToHostForIPsAndLocalhost(t *testing.T) {
	for _, host := range []string{"localhost", "127.0.0.1"} {
		if got := registrableDomain(host); got != host {
			t.Errorf("registrableDomain(%q) = %q, want %q (fallback to the host itself)", host, got, host)
		}
	}
}

func TestDomainName_FallsBackToHostForIPsAndLocalhost(t *testing.T) {
	for _, host := range []string{"localhost", "127.0.0.1"} {
		if got := domainName(host); got != host {
			t.Errorf("domainName(%q) = %q, want %q (fallback to the host itself)", host, got, host)
		}
	}
}

func TestDomainName_HandlesMultiPartSuffix(t *testing.T) {
	if got := domainName("www.example.co.uk"); got != "example" {
		t.Errorf(`domainName("www.example.co.uk") = %q, want "example"`, got)
	}
}

func TestDomainName_IgnoresSubdomainAndTLD(t *testing.T) {
	for _, host := range []string{"example.com", "www.example.com", "example.org", "blog.example.de"} {
		if got := domainName(host); got != "example" {
			t.Errorf("domainName(%q) = %q, want %q", host, got, "example")
		}
	}
}

func TestSitemapURL_BuildsOriginPath(t *testing.T) {
	got, ok := sitemapURL("https://example.com/some/path?x=1#frag")
	if !ok || got != "https://example.com/sitemap.xml" {
		t.Errorf("expected https://example.com/sitemap.xml, got %q (ok=%v)", got, ok)
	}
}

func TestSitemapURL_RejectsNonHTTPScheme(t *testing.T) {
	if _, ok := sitemapURL("ftp://example.com"); ok {
		t.Error("expected a non-HTTP(S) scheme to be rejected")
	}
}

func TestParseSitemap_ExtractsLocs(t *testing.T) {
	body := `<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
  <url><loc>http://example.com/a</loc></url>
  <url><loc>http://example.com/b</loc></url>
</urlset>`
	urls := parseSitemap(body)
	if len(urls) != 2 || urls[0] != "http://example.com/a" || urls[1] != "http://example.com/b" {
		t.Errorf("unexpected URLs: %v", urls)
	}
}

func TestParseSitemap_InvalidXMLReturnsNil(t *testing.T) {
	if urls := parseSitemap("not xml"); urls != nil {
		t.Errorf("expected nil for invalid XML, got %v", urls)
	}
}

// TestCrawlLoop_NonPositiveMaxPagesUsesOperationalDefault proves
// crawlLoop's own fallback: opts.MaxPages<=0 defers to
// settings.Get().DefaultMaxPages (20, the nil-safe built-in default here)
// rather than crawling nothing at all.
func TestCrawlLoop_NonPositiveMaxPagesUsesOperationalDefault(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a/1": `<html><head><title>T</title></head><body>genuegend inhalt text fuer diese seite<a href="http://a/2">n</a></body></html>`,
		"http://a/2": `<html><head><title>T</title></head><body>genuegend inhalt text fuer diese seite<a href="http://a/3">n</a></body></html>`,
		"http://a/3": `<html><head><title>T</title></head><body>genuegend inhalt text fuer diese seite</body></html>`,
	}}
	parse := fakeHTMLParser(fetcher.pages)
	save := func(context.Context, domain.Document) error { return nil }

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a/1"}, MaxPages: 0}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// All 3 linked pages must be crawlable -- if MaxPages<=0 fell back to 0
	// instead of the operational default, the loop's own "crawled < maxPages"
	// condition would never let a single page through.
	if count != 3 {
		t.Errorf("expected all 3 linked pages crawled under the default max-pages budget, got %d", count)
	}
}

// TestCrawlLoop_NonHTTPSeedIsSkippedEntirely proves the dequeue loop's
// "!isHTTP(u)" branch: a malformed/non-HTTP seed URL is neither fetched
// nor (with UseSitemap on) used to build a sitemap.xml URL -- it's simply
// skipped, not an error.
func TestCrawlLoop_NonHTTPSeedIsSkippedEntirely(t *testing.T) {
	fetcher := &scopedFetcher{}
	parse := func(string, string) (string, string, []string, string) { return "", "", nil, "" }
	save := func(context.Context, domain.Document) error { return nil }

	opts := ports.CrawlOptions{SeedURLs: []string{"ftp://example.com/"}, MaxPages: 5, UseSitemap: true}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 0 {
		t.Errorf("expected nothing crawled for a non-HTTP seed, got %d", count)
	}
	if len(fetcher.urls) != 0 {
		t.Errorf("expected zero fetch attempts (no sitemap fetch, no page fetch) for a non-HTTP seed, got %v", fetcher.urls)
	}
}

// TestCrawlLoop_CanonicalTagSkipsSavingItsOwnDocument proves a page whose
// <link rel="canonical"> resolves to a different URL never gets saved as
// its own document -- only the canonical target does -- while its own
// outbound links are still discovered and enqueued.
func TestCrawlLoop_CanonicalTagSkipsSavingItsOwnDocument(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a.example/alias":     "<html>alias</html>",
		"http://a.example/canonical": "<html>canonical</html>",
	}}
	parse := func(_, pageURL string) (string, string, []string, string) {
		if pageURL == "http://a.example/alias" {
			return "Alias", "genuegend inhalt text fuer diese seite bitte danke", []string{"http://a.example/canonical"}, "http://a.example/canonical"
		}
		return "Canonical", "genuegend inhalt text fuer diese andere seite bitte danke", nil, ""
	}
	var savedURLs []string
	save := func(ctx context.Context, doc domain.Document) error {
		savedURLs = append(savedURLs, doc.URL)
		return nil
	}
	var aliases []string
	recordAlias := func(ctx context.Context, aliasURL, canonicalID string) error {
		aliases = append(aliases, aliasURL+" -> "+canonicalID)
		return nil
	}
	var events []domain.CrawlPageEvent
	onPage := func(ev domain.CrawlPageEvent) { events = append(events, ev) }

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a.example/alias"}, MaxPages: 10, CrawlDelayMs: 0}
	settings := domain.NewOperationalSettings(domain.OperationalSettingsValues{CrawlDelayMs: 0})
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, settings, opts, nil, nil, nil, save, recordAlias, onPage)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected only the canonical page counted as crawled, got %d", count)
	}
	if len(savedURLs) != 1 || savedURLs[0] != "http://a.example/canonical" {
		t.Errorf("expected only the canonical URL ever saved as a document, got %v", savedURLs)
	}
	if len(aliases) != 1 || aliases[0] != "http://a.example/alias -> "+documentID("http://a.example/canonical", true) {
		t.Errorf("expected the alias recorded against the canonical document's ID, got %v", aliases)
	}
	foundAliased := false
	for _, ev := range events {
		if ev.URL == "http://a.example/alias" {
			if ev.Status != domain.CrawlPageAliased {
				t.Errorf("expected the alias page's own event to be CrawlPageAliased, got %q", ev.Status)
			}
			foundAliased = true
		}
	}
	if !foundAliased {
		t.Error("expected an event reported for the alias page itself")
	}
}

// TestCrawlLoop_CanonicalTagTargetEnqueuedEvenWhenNotAnOutboundLink is the
// regression test for a real-world gap: a page's declared canonical target
// is very often NOT among its own outbound links (e.g. the canonical is the
// same URL stripped of tracking params, never linked verbatim anywhere) --
// if the canonical target is only ever discovered by chance via ordinary
// link-following, most aliases end up permanently dangling (recorded, but
// never resolving to an actual indexed document). The canonical target
// itself must be enqueued directly.
func TestCrawlLoop_CanonicalTagTargetEnqueuedEvenWhenNotAnOutboundLink(t *testing.T) {
	fetcher := &scopedFetcher{pages: map[string]string{
		"http://a.example/alias?utm=x": "<html>alias</html>",
		"http://a.example/canonical":   "<html>canonical</html>",
	}}
	parse := func(_, pageURL string) (string, string, []string, string) {
		if pageURL == "http://a.example/alias?utm=x" {
			// No outbound links at all -- the canonical target is reachable
			// only if crawlLoop enqueues it directly.
			return "Alias", "genuegend inhalt text fuer diese seite bitte danke", nil, "http://a.example/canonical"
		}
		return "Canonical", "genuegend inhalt text fuer diese andere seite bitte danke", nil, ""
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }
	recordAlias := func(ctx context.Context, aliasURL, canonicalID string) error { return nil }

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a.example/alias?utm=x"}, MaxPages: 10}
	settings := domain.NewOperationalSettings(domain.OperationalSettingsValues{})
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, settings, opts, nil, nil, nil, save, recordAlias, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected the canonical target to be crawled and indexed even though it was never linked, got count=%d", count)
	}
}

// TestCrawlLoop_CanonicalTagPointingAtSelfIsNotAnAlias proves a page whose
// canonical tag simply names itself (the common, correct case for a page
// that IS its own canonical) is saved normally, not treated as an alias of
// nothing.
func TestCrawlLoop_CanonicalTagPointingAtSelfIsNotAnAlias(t *testing.T) {
	fetcher := &recordingFetcher{html: "<html>ok</html>"}
	parse := func(_, pageURL string) (string, string, []string, string) {
		return "T", "genuegend inhalt text fuer diese seite bitte danke", nil, pageURL
	}
	save := func(ctx context.Context, doc domain.Document) error { return nil }
	recordAlias := func(ctx context.Context, aliasURL, canonicalID string) error {
		t.Errorf("expected recordAlias never called for a self-canonical page")
		return nil
	}

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a.example/page"}, MaxPages: 5}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, recordAlias, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 1 {
		t.Errorf("expected the self-canonical page saved normally, got count=%d", count)
	}
}

// TestCrawlLoop_NilRecordAliasFallsBackToSavingNormally proves the
// nil-safety convention shared with isIndexed/isDomainIndexed: a caller
// with no alias store just never gets the canonical-tag skip behavior, and
// every page (even one with a canonical tag naming another URL) is saved
// as its own document, exactly as it was before this feature existed.
func TestCrawlLoop_NilRecordAliasFallsBackToSavingNormally(t *testing.T) {
	fetcher := &recordingFetcher{html: "<html>ok</html>"}
	parse := func(_, pageURL string) (string, string, []string, string) {
		return "T", "genuegend inhalt text fuer diese seite bitte danke", nil, "http://a.example/somewhere-else"
	}
	var savedURLs []string
	save := func(ctx context.Context, doc domain.Document) error {
		savedURLs = append(savedURLs, doc.URL)
		return nil
	}

	opts := ports.CrawlOptions{SeedURLs: []string{"http://a.example/page"}, MaxPages: 5}
	count, err := crawlLoop(context.Background(), fetcher, nil, parse, nil, opts, nil, nil, nil, save, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 1 || len(savedURLs) != 1 {
		t.Errorf("expected the page saved normally when recordAlias is nil, got count=%d, saved=%v", count, savedURLs)
	}
}

// TestCrawlLoop_WWWAndBareHostCollapseToOneDocument proves
// URLAliasWWWEnabled folds a www. crawl into the same document as its bare
// host, with the bare-host form as the stored URL -- regardless of which
// variant happened to be crawled (here, the seed itself is the www form).
func TestCrawlLoop_WWWAndBareHostCollapseToOneDocument(t *testing.T) {
	fetcher := &recordingFetcher{html: "<html>ok</html>"}
	parse := func(_, pageURL string) (string, string, []string, string) {
		return "T", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}
	var savedDocs []domain.Document
	save := func(ctx context.Context, doc domain.Document) error {
		savedDocs = append(savedDocs, doc)
		return nil
	}

	settings := domain.NewOperationalSettings(domain.OperationalSettingsValues{URLAliasWWWEnabled: true})
	opts := ports.CrawlOptions{SeedURLs: []string{"http://www.example.com/page"}, MaxPages: 5}
	if _, err := crawlLoop(context.Background(), fetcher, nil, parse, settings, opts, nil, nil, nil, save, nil, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(savedDocs) != 1 {
		t.Fatalf("expected exactly one document saved, got %d", len(savedDocs))
	}
	if savedDocs[0].URL != "http://example.com/page" {
		t.Errorf("expected the stored URL to be the bare-host form, got %q", savedDocs[0].URL)
	}
	if savedDocs[0].ID != documentID("http://example.com/page", true) {
		t.Errorf("expected the document ID derived from the canonicalized (bare-host) URL, got %q", savedDocs[0].ID)
	}
}

// TestCrawlLoop_WWWFoldingDisabledKeepsHostsSeparate is the regression
// check: with URLAliasWWWEnabled off, a www.-prefixed URL is stored
// exactly as crawled, not folded into the bare host.
func TestCrawlLoop_WWWFoldingDisabledKeepsHostsSeparate(t *testing.T) {
	fetcher := &recordingFetcher{html: "<html>ok</html>"}
	parse := func(_, pageURL string) (string, string, []string, string) {
		return "T", "genuegend inhalt text fuer diese seite bitte danke", nil, ""
	}
	var savedDocs []domain.Document
	save := func(ctx context.Context, doc domain.Document) error {
		savedDocs = append(savedDocs, doc)
		return nil
	}

	settings := domain.NewOperationalSettings(domain.OperationalSettingsValues{URLAliasWWWEnabled: false})
	opts := ports.CrawlOptions{SeedURLs: []string{"http://www.example.com/page"}, MaxPages: 5}
	if _, err := crawlLoop(context.Background(), fetcher, nil, parse, settings, opts, nil, nil, nil, save, nil, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(savedDocs) != 1 || savedDocs[0].URL != "http://www.example.com/page" {
		t.Errorf("expected the www host kept as-is when URLAliasWWWEnabled is false, got %+v", savedDocs)
	}
}

// fakeHTMLParser builds a parseHTML func backed by a map of page URL to
// its raw HTML, extracting <a href> links via a tiny ad-hoc scan --
// enough for crawlLoop tests that need real link discovery without
// pulling in the full htmlparser package.
func fakeHTMLParser(pages map[string]string) func(string, string) (string, string, []string, string) {
	return func(html, pageURL string) (string, string, []string, string) {
		var links []string
		rest := html
		for {
			i := indexOf(rest, `href="`)
			if i == -1 {
				break
			}
			rest = rest[i+len(`href="`):]
			j := indexOf(rest, `"`)
			if j == -1 {
				break
			}
			links = append(links, rest[:j])
			rest = rest[j:]
		}
		return "T", "genuegend inhalt text fuer diese seite bitte danke", links, ""
	}
}

func indexOf(s, substr string) int {
	for i := 0; i+len(substr) <= len(s); i++ {
		if s[i:i+len(substr)] == substr {
			return i
		}
	}
	return -1
}

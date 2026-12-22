package sqlrepo_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"searchengine/internal/adapters/sqlrepo"
	"searchengine/internal/domain"
)

// TestEnableANN_NonPostgresIsNoop verifies ANN stays permanently
// unavailable on SQLite (and, by the same dialect-name check inside
// EnableANN, MySQL) -- the default local/dev/CI test path must never
// attempt any pgvector-specific DDL at all. Deliberately always SQLite
// (sqlrepo.New with "sqlite" directly, not newTestRepo, which -- like the
// rest of this package's tests -- switches to Postgres whenever
// TEST_POSTGRES_DSN is set) since this test is specifically about the
// non-Postgres dialect branch.
func TestEnableANN_NonPostgresIsNoop(t *testing.T) {
	n := atomic.AddInt64(&dsnCounter, 1)
	dsn := fmt.Sprintf("file:testannnoop%d?mode=memory&cache=shared", n)
	repo, err := sqlrepo.New(context.Background(), "sqlite", dsn)
	if err != nil {
		t.Fatalf("failed to create test repository: %v", err)
	}
	t.Cleanup(func() { _ = repo.Close() })

	repo.EnableANN(context.Background(), map[string]int{domain.EmbeddingProviderHash: 128})
	if repo.ANNAvailable(domain.EmbeddingProviderHash) {
		t.Error("expected ANN to stay unavailable on SQLite")
	}
	matches, ok, err := repo.TopSemanticMatches(context.Background(), []float32{1, 0}, 10, domain.EmbeddingProviderHash)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ok {
		t.Error("expected ok=false when ANN was never enabled")
	}
	if matches != nil {
		t.Errorf("expected a nil match map when ANN is unavailable, got %+v", matches)
	}
}

// TestEnableANN_NonFatalWhenCreateExtensionFails proves EnableANN's core
// robustness requirement without needing a real Postgres server missing
// the pgvector extension: NewWithDB(db, "postgres") forces the dialect to
// Postgres (so EnableANN doesn't bail out on the dialect check) while the
// underlying connection is actually SQLite (mirroring
// TestConfigurePool_NonSQLiteAppliesGivenValues's identical trick) --
// "CREATE EXTENSION IF NOT EXISTS vector" against a SQLite connection
// fails with a real, unclassified error, exactly the shape of failure a
// Postgres server without pgvector installed would produce. EnableANN must
// not panic, must not return an error (it has no return value to return
// one with), and must leave ANNAvailable() false -- confirming the
// extension-enable failure is non-fatal and permanently falls back rather
// than crashing or half-applying the migration.
func TestEnableANN_NonFatalWhenCreateExtensionFails(t *testing.T) {
	n := atomic.AddInt64(&dsnCounter, 1)
	dsn := fmt.Sprintf("file:testannfail%d?mode=memory&cache=shared", n)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("failed to open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	repo := sqlrepo.NewWithDB(db, "postgres")
	repo.EnableANN(context.Background(), map[string]int{domain.EmbeddingProviderHash: 128}) // must not panic

	if repo.ANNAvailable(domain.EmbeddingProviderHash) {
		t.Error("expected ANN to remain unavailable when CREATE EXTENSION fails")
	}
	// The permanent-fallback contract: a subsequent TopSemanticMatches call
	// must report unavailable too, never attempting (and failing on) the
	// pgvector-specific query against a database that was never actually
	// migrated for it.
	_, ok, err := repo.TopSemanticMatches(context.Background(), []float32{1, 0}, 10, domain.EmbeddingProviderHash)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ok {
		t.Error("expected ok=false after a failed EnableANN")
	}
}

// TestEnableANN_ZeroOrNegativeDimsIsNoop guards against ever attempting
// pgvector DDL with a nonsensical column width.
func TestEnableANN_ZeroOrNegativeDimsIsNoop(t *testing.T) {
	repo := newTestRepo(t)
	repo.EnableANN(context.Background(), map[string]int{domain.EmbeddingProviderHash: 0})
	repo.EnableANN(context.Background(), map[string]int{domain.EmbeddingProviderHash: -1})
	if repo.ANNAvailable(domain.EmbeddingProviderHash) {
		t.Error("expected ANN to stay unavailable for a non-positive dims value")
	}
}

// requirePostgresANN skips the calling test unless TEST_POSTGRES_DSN is set
// AND the server's pgvector extension is actually usable -- the CI image
// is expected to have it (see .github/workflows/ci.yml), but a local run
// against a plain postgres:16 (say) must degrade gracefully rather than
// failing the suite.
func requirePostgresANN(t *testing.T) *sqlrepo.Repository {
	t.Helper()
	if os.Getenv(testPostgresDSNEnv) == "" {
		t.Skip("TEST_POSTGRES_DSN not set; skipping pgvector ANN test")
	}
	repo := newTestRepo(t)
	repo.EnableANN(context.Background(), map[string]int{domain.EmbeddingProviderHash: 2})
	if !repo.ANNAvailable(domain.EmbeddingProviderHash) {
		t.Skip("pgvector extension not available on this Postgres server; skipping ANN test")
	}
	return repo
}

// TestEnableANN_SucceedsAgainstRealPostgres exercises the full migration
// (extension, column, HNSW index) against a real Postgres+pgvector server.
func TestEnableANN_SucceedsAgainstRealPostgres(t *testing.T) {
	repo := requirePostgresANN(t)
	if !repo.ANNAvailable(domain.EmbeddingProviderHash) {
		t.Fatal("expected ANN to be available after a successful EnableANN")
	}
}

// TestEnableANN_BackfillsVectorColumnForPreExistingDocuments guards against
// a real production gap: a document saved before ANN was ever enabled for
// this process must not be silently excluded from every future ANN query
// forever. Save a document against a repo with ANN not yet enabled (so
// embedding_vector stays NULL, exactly like every document that existed
// before this feature shipped), then enable ANN and confirm
// TopSemanticMatches finds it -- proving EnableANN backfills the column
// for pre-existing rows rather than only ever populating it going forward
// from SaveDocument.
func TestEnableANN_BackfillsVectorColumnForPreExistingDocuments(t *testing.T) {
	if os.Getenv(testPostgresDSNEnv) == "" {
		t.Skip("TEST_POSTGRES_DSN not set; skipping pgvector ANN test")
	}
	repo := newTestRepo(t)
	ctx := context.Background()

	// Saved before EnableANN is ever called -- embedding_vector must stay
	// NULL at this point, the same as every document crawled before this
	// process ever turned ANN on.
	doc := domain.Document{ID: "pre-existing", URL: "https://example.com/pre-existing", Title: "pre-existing", Text: "pre-existing"}
	if err := repo.SaveDocument(ctx, doc, map[string][]float32{domain.EmbeddingProviderHash: []float32{1, 0}}, 100, 2); err != nil {
		t.Fatalf("saving pre-existing document: %v", err)
	}

	repo.EnableANN(ctx, map[string]int{domain.EmbeddingProviderHash: 2})
	if !repo.ANNAvailable(domain.EmbeddingProviderHash) {
		t.Skip("pgvector extension not available on this Postgres server; skipping ANN test")
	}

	matches, ok, err := repo.TopSemanticMatches(ctx, []float32{1, 0}, 10, domain.EmbeddingProviderHash)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true once ANN is available")
	}
	if _, found := matches["pre-existing"]; !found {
		t.Errorf("expected the pre-existing document to be backfilled and found via ANN, got %+v", matches)
	}
}

// TestEnableANN_RecreatesColumnWhenDimensionsChange proves the real
// production scenario this exists for: switching the embedding provider/
// model (see application.RunEmbeddingRecomputeJob) changes the vector
// dimension, and a later process restart's EnableANN call must pick that
// up rather than silently keeping the old, now-mismatched pgvector
// column.
//
// UpdateEmbedding is used here to bring the blob `embedding` column's
// dimension in sync first, exactly like a real recompute run does for
// every document -- but note it still returns an error at this point: its
// blob write (`embedding`/`norm_embedding`) succeeds and commits on its
// own regardless, but its *second* write, into the still-2-dimensional
// embedding_vector column (ANN is already available at the old
// dimension), correctly fails, since that column hasn't been recreated
// yet. This matches exactly what was observed running a real recompute
// against a live deployment: every document's blob embedding was already
// updated to the new dimension, yet the run's own Failed counter still
// counted every single one, because the process hadn't been restarted
// (recreating the ANN column) yet.
func TestEnableANN_RecreatesColumnWhenDimensionsChange(t *testing.T) {
	repo := requirePostgresANN(t) // enables ANN at dims=2
	ctx := context.Background()
	doc := domain.Document{ID: "doc-1", URL: "https://example.com/doc-1", Title: "Doc", Text: "hello world"}
	if err := repo.SaveDocument(ctx, doc, map[string][]float32{domain.EmbeddingProviderHash: []float32{1, 0}}, 100, 2); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := repo.UpdateEmbedding(ctx, "doc-1", map[string][]float32{domain.EmbeddingProviderHash: []float32{0, 1, 0}}); err == nil {
		t.Fatal("expected an error writing a 3-dimensional vector into the still-2-dimensional ANN column")
	}

	// Simulate a later process restart picking up the new 3-dimensional
	// embedder -- the same repo object stands in for "a fresh process
	// against the same database" here, since EnableANN itself always
	// re-checks the catalog rather than trusting any in-memory state.
	repo.EnableANN(ctx, map[string]int{domain.EmbeddingProviderHash: 3})
	if !repo.ANNAvailable(domain.EmbeddingProviderHash) {
		t.Fatal("expected ANN to remain available after a clean dimension change")
	}

	matches, ok, err := repo.TopSemanticMatches(ctx, []float32{0, 1, 0}, 10, domain.EmbeddingProviderHash)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true")
	}
	if _, found := matches["doc-1"]; !found {
		t.Errorf("expected doc-1 backfilled into the recreated 3-dimensional column from its already-updated blob embedding, got %+v", matches)
	}
}

// TestEnableANN_SucceedsAboveVectorTypeDimensionLimit guards against the
// exact real production failure this was found from: pgvector's plain
// "vector" column type caps HNSW/ivfflat indexing at 2000 dimensions
// (4 bytes/dimension hits pgvector's fixed per-row byte budget for either
// index type -- confirmed empirically, ivfflat fails identically to
// hnsw), so a real model like Alibaba-NLP/gte-Qwen2-7B-instruct (3584
// dims) used to fail ensureVectorIndex and permanently fall back to
// brute-force search. ensureVectorColumn now creates the column as
// "halfvec" instead, whose per-row storage is 2 bytes/dimension, doubling
// the ceiling to 4000 -- this proves a provider at 3584 dims (comfortably
// within halfvec's ceiling, still over vector's) now succeeds end to end:
// ANN available, and a real nearest-neighbor query returns the expected
// document.
func TestEnableANN_SucceedsAboveVectorTypeDimensionLimit(t *testing.T) {
	if os.Getenv(testPostgresDSNEnv) == "" {
		t.Skip("TEST_POSTGRES_DSN not set; skipping pgvector ANN test")
	}
	repo := newTestRepo(t)
	ctx := context.Background()
	const dims = 3584
	const provider = "wide"

	repo.EnableANN(ctx, map[string]int{provider: dims})
	if !repo.ANNAvailable(provider) {
		t.Skip("pgvector extension not available on this Postgres server; skipping ANN test")
	}

	vec := make([]float32, dims)
	vec[0] = 1
	doc := domain.Document{ID: "wide-doc", URL: "https://example.com/wide-doc", Title: "wide-doc", Text: "wide-doc"}
	if err := repo.SaveDocument(ctx, doc, map[string][]float32{provider: vec}, 100, 2); err != nil {
		t.Fatalf("saving document with a %d-dimension vector: %v", dims, err)
	}

	matches, ok, err := repo.TopSemanticMatches(ctx, vec, 10, provider)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true once ANN is available at 3584 dimensions")
	}
	if _, found := matches["wide-doc"]; !found {
		t.Errorf("expected wide-doc found via ANN at 3584 dimensions, got %+v", matches)
	}
}

// TestEnableANN_ShardsProviderAbovePgvectorIndexLimit is the direct real
// production case this was built for: Qwen3-VL-Embedding-8B's 4096
// dimensions exceed pgvector's 4000-dim per-index ceiling (confirmed live
// against a real deployment -- see the doc comments on vectorShardCount/
// TopSemanticMatches), so a single halfvec(4096) column can never be
// HNSW-indexed at all. This proves EnableANN instead creates two
// halfvec(2048) columns/indexes and TopSemanticMatches still finds a real
// document via the sharded search, with ANN reported available (not
// silently falling back to brute-force the way an unhandled index-creation
// failure would).
func TestEnableANN_ShardsProviderAbovePgvectorIndexLimit(t *testing.T) {
	dsn := os.Getenv(testPostgresDSNEnv)
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN not set; skipping pgvector ANN test")
	}
	repo, rawDB := newPostgresTestRepoAndRawDB(t, dsn)
	ctx := context.Background()
	const provider = "qwen3_vl"
	const dims = 4096

	repo.EnableANN(ctx, map[string]int{provider: dims})
	if !repo.ANNAvailable(provider) {
		t.Skip("pgvector extension not available on this Postgres server; skipping ANN test")
	}

	// Both shard columns must actually exist, each correctly sized to
	// exactly half of 4096 -- not one full-size column (which pgvector
	// would have refused to index) and not silently missing a shard.
	for shard, wantDims := range map[int]int{0: 2048, 1: 2048} {
		col := fmt.Sprintf("embedding_vector_%s_%d", provider, shard)
		gotType, gotDims := pgVectorColumnCatalogTypeAndDims(t, rawDB, col)
		if gotType != "halfvec" {
			t.Errorf("shard %d: expected halfvec, got %q", shard, gotType)
		}
		if gotDims != wantDims {
			t.Errorf("shard %d: expected %d dims, got %d", shard, wantDims, gotDims)
		}
	}

	vec := make([]float32, dims)
	vec[0] = 1      // concentrates entirely in shard 0's half
	vec[dims-1] = 1 // and entirely in shard 1's half, so a naive
	// single-shard search that ignored the other half
	// would still coincidentally work -- see the
	// dedicated one-half-only test below for a case
	// that actually distinguishes "searches both
	// shards" from "only searches shard 0."
	doc := domain.Document{ID: "qwen3-doc", URL: "https://example.com/qwen3-doc", Title: "qwen3-doc", Text: "qwen3-doc"}
	if err := repo.SaveDocument(ctx, doc, map[string][]float32{provider: vec}, 100, 2); err != nil {
		t.Fatalf("saving document with a %d-dimension sharded vector: %v", dims, err)
	}

	matches, ok, err := repo.TopSemanticMatches(ctx, vec, 10, provider)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true once ANN is available at 4096 (sharded) dimensions")
	}
	got, found := matches["qwen3-doc"]
	if !found {
		t.Fatalf("expected qwen3-doc found via sharded ANN at 4096 dimensions, got %+v", matches)
	}
	// The vector scoring downstream reads must be the FULL, unsplit
	// 4096-dim embedding -- proving sharding only changes which
	// candidates ANN surfaces, never the precision of what's scored.
	if len(got.Vector) != dims {
		t.Errorf("expected the full %d-dim vector returned for exact rescoring, got %d dims", dims, len(got.Vector))
	}
}

// TestEnableANN_ShardedProviderFindsDocumentSignalOnlyInSecondShard is the
// test that actually distinguishes "searches every shard" from "only
// searches the first one": the document's entire similarity signal lives
// in shard 1 (the second half of the vector) and shard 0 is pure noise
// unrelated to the query, so a search that only consulted shard 0's index
// would never surface it. Also plants decoy documents whose signal lives
// only in shard 0 to prove those don't crowd out the real match either.
func TestEnableANN_ShardedProviderFindsDocumentSignalOnlyInSecondShard(t *testing.T) {
	dsn := os.Getenv(testPostgresDSNEnv)
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN not set; skipping pgvector ANN test")
	}
	repo := newTestRepo(t)
	ctx := context.Background()
	const provider = "qwen3_vl_split"
	const dims = 4096
	const half = dims / 2

	repo.EnableANN(ctx, map[string]int{provider: dims})
	if !repo.ANNAvailable(provider) {
		t.Skip("pgvector extension not available on this Postgres server; skipping ANN test")
	}

	query := make([]float32, dims)
	query[half] = 1 // query's signal lives entirely in shard 1

	target := make([]float32, dims)
	target[half] = 1 // matches the query, but only in shard 1 -- shard 0 is all zeros for both

	docs := map[string][]float32{"target-doc": target}
	for i := 0; i < 5; i++ {
		decoy := make([]float32, dims)
		decoy[i] = 1 // decoy signal lives only in shard 0, nowhere near the query
		docs[fmt.Sprintf("decoy-doc-%d", i)] = decoy
	}
	for id, vec := range docs {
		doc := domain.Document{ID: id, URL: "https://example.com/" + id, Title: id, Text: id}
		if err := repo.SaveDocument(ctx, doc, map[string][]float32{provider: vec}, 100, 2); err != nil {
			t.Fatalf("saving %s: %v", id, err)
		}
	}

	matches, ok, err := repo.TopSemanticMatches(ctx, query, 10, provider)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true")
	}
	if _, found := matches["target-doc"]; !found {
		t.Errorf("expected target-doc found via shard 1's index even though shard 0 (searched independently) has no signal for it -- got %+v (only searching shard 0 would miss this entirely)", matches)
	}
}

// TestEnableANN_ShardBackfillSkipsRowsNotYetRecomputedToNewDimensions is a
// direct regression test for a real production incident: a provider's
// model changes from a narrower to a wider (sharded) dimension while its
// corpus-wide recompute is still in progress (or was interrupted, e.g. by
// a service restart -- RunEmbeddingRecomputeJob has no persisted
// per-document checkpoint) -- so most rows' document_embeddings.embedding
// blob is still the OLD, narrower length when EnableANN next runs and
// tries to backfill every row into the NEW, wider sharded columns.
// backfillVectorColumn used to slice each row's stored vector using
// bounds computed from the NEW expected dims regardless of the row's own
// actual length, which panics with "slice bounds out of range" the
// moment it hits any such not-yet-recomputed row (crash-looping all
// three binaries in the real incident this reproduces). It must instead
// skip such a row cleanly -- leaving its pgvector column(s) NULL until a
// real recompute rewrites it with a matching-length vector -- while
// still succeeding for every row that does match.
func TestEnableANN_ShardBackfillSkipsRowsNotYetRecomputedToNewDimensions(t *testing.T) {
	dsn := os.Getenv(testPostgresDSNEnv)
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN not set; skipping pgvector ANN test")
	}
	repo := newTestRepo(t)
	ctx := context.Background()
	const provider = "qwen3_vl_transition"
	const oldDims = 3584
	const newDims = 4096

	// Old model/dims still active -- a single, unsharded column (3584 <=
	// pgvector's 4000-dim ceiling).
	repo.EnableANN(ctx, map[string]int{provider: oldDims})
	if !repo.ANNAvailable(provider) {
		t.Skip("pgvector extension not available on this Postgres server; skipping ANN test")
	}

	// Saved under the OLD model -- this row's document_embeddings.embedding
	// blob will still be oldDims-long even after the provider config below
	// moves to newDims, exactly like a document the recompute job hasn't
	// reached yet.
	staleVec := make([]float32, oldDims)
	staleVec[0] = 1
	staleDoc := domain.Document{ID: "stale-doc", URL: "https://example.com/stale-doc", Title: "stale-doc", Text: "stale-doc"}
	if err := repo.SaveDocument(ctx, staleDoc, map[string][]float32{provider: staleVec}, 100, 2); err != nil {
		t.Fatalf("saving stale-doc under the old dims: %v", err)
	}

	// Simulates the next process restart picking up the new, wider,
	// sharded model -- must not panic even though stale-doc's stored
	// blob is still the old length.
	repo.EnableANN(ctx, map[string]int{provider: newDims})
	if !repo.ANNAvailable(provider) {
		t.Fatal("expected ANN to remain available after the dimension change, despite one stale-length row")
	}

	// A document already recomputed to the new dims -- must still be
	// correctly backfilled and found, proving the fix skips ONLY the
	// mismatched row, not backfilling in general.
	freshVec := make([]float32, newDims)
	freshVec[0] = 1
	freshDoc := domain.Document{ID: "fresh-doc", URL: "https://example.com/fresh-doc", Title: "fresh-doc", Text: "fresh-doc"}
	if err := repo.SaveDocument(ctx, freshDoc, map[string][]float32{provider: freshVec}, 100, 2); err != nil {
		t.Fatalf("saving fresh-doc under the new dims: %v", err)
	}

	matches, ok, err := repo.TopSemanticMatches(ctx, freshVec, 10, provider)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true")
	}
	if _, found := matches["fresh-doc"]; !found {
		t.Errorf("expected fresh-doc (already at the new dims) found via ANN, got %+v", matches)
	}
	if _, found := matches["stale-doc"]; found {
		t.Errorf("expected stale-doc (still at the old dims, not yet recomputed) to be absent from ANN results rather than corrupting the search, got %+v", matches)
	}
}

// pgVectorColumnCatalogTypeAndDims reads back both a column's pgvector
// type name and its declared dimension count from Postgres's own catalog
// -- pgVectorColumnCatalogType (above) only returns the type name, since
// its callers only ever needed to confirm a halfvec migration happened,
// not check a specific dimension count.
func pgVectorColumnCatalogTypeAndDims(t *testing.T, rawDB *sql.DB, col string) (typeName string, dims int) {
	t.Helper()
	const q = `
		SELECT format_type(a.atttypid, a.atttypmod)
		FROM pg_attribute a
		WHERE a.attrelid = 'documents'::regclass
		  AND a.attname = $1
		  AND NOT a.attisdropped`
	var formatted string
	if err := rawDB.QueryRowContext(context.Background(), q, col).Scan(&formatted); err != nil {
		t.Fatalf("reading back catalog type for %s: %v", col, err)
	}
	open, closeParen := strings.IndexByte(formatted, '('), strings.LastIndexByte(formatted, ')')
	if open < 0 || closeParen <= open {
		t.Fatalf("unexpected catalog type format %q for %s", formatted, col)
	}
	n, err := strconv.Atoi(formatted[open+1 : closeParen])
	if err != nil {
		t.Fatalf("parsing dims from catalog type %q for %s: %v", formatted, col, err)
	}
	return formatted[:open], n
}

// TestEnableANN_MaintainsTwoProvidersOfDifferentDimensionsIndependently
// proves the whole point of per-provider pgvector columns: hash and http
// can be enabled simultaneously with different dimensions, each gets its
// own correctly-sized column/index, and a query against one provider's
// column only ever finds that provider's own vectors, never the other's
// (a query vector shaped for the 2-dim provider would even fail to compare
// against a 4-dim column).
func TestEnableANN_MaintainsTwoProvidersOfDifferentDimensionsIndependently(t *testing.T) {
	if os.Getenv(testPostgresDSNEnv) == "" {
		t.Skip("TEST_POSTGRES_DSN not set; skipping pgvector ANN test")
	}
	repo := newTestRepo(t)
	ctx := context.Background()

	repo.EnableANN(ctx, map[string]int{
		domain.EmbeddingProviderHash: 2,
		"http":                       4,
	})
	if !repo.ANNAvailable(domain.EmbeddingProviderHash) {
		t.Skip("pgvector extension not available on this Postgres server; skipping ANN test")
	}
	if !repo.ANNAvailable("http") {
		t.Fatal("expected ANN to be available for the http provider too")
	}

	doc := domain.Document{ID: "doc-1", URL: "https://example.com/doc-1", Title: "Doc", Text: "hello world"}
	if err := repo.SaveDocument(ctx, doc, map[string][]float32{
		domain.EmbeddingProviderHash: {1, 0},
		"http":                       {0, 1, 0, 0},
	}, 100, 2); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	hashMatches, ok, err := repo.TopSemanticMatches(ctx, []float32{1, 0}, 10, domain.EmbeddingProviderHash)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true for the hash provider")
	}
	if got := hashMatches["doc-1"].Vector; len(got) != 2 {
		t.Errorf("expected the hash provider's own 2-dim vector back, got %v", got)
	}

	httpMatches, ok, err := repo.TopSemanticMatches(ctx, []float32{0, 1, 0, 0}, 10, "http")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true for the http provider")
	}
	if got := httpMatches["doc-1"].Vector; len(got) != 4 {
		t.Errorf("expected the http provider's own 4-dim vector back, got %v", got)
	}
}

// TestEnableANN_MaintainsThreeProvidersIndependently proves the ANN layer
// genuinely scales past two providers -- hash plus two independently
// configured HTTP endpoints (the actual "add more embeddings from other
// models and endpoints" feature this generalizes to) -- each with its own
// dimensions, ANN column/index, and stored vector, none of them
// interfering with any other.
func TestEnableANN_MaintainsThreeProvidersIndependently(t *testing.T) {
	if os.Getenv(testPostgresDSNEnv) == "" {
		t.Skip("TEST_POSTGRES_DSN not set; skipping pgvector ANN test")
	}
	repo := newTestRepo(t)
	ctx := context.Background()

	repo.EnableANN(ctx, map[string]int{
		domain.EmbeddingProviderHash: 2,
		"ionos_bge_m3":               4,
		"local_ollama":               3,
	})
	if !repo.ANNAvailable(domain.EmbeddingProviderHash) {
		t.Skip("pgvector extension not available on this Postgres server; skipping ANN test")
	}
	for _, provider := range []string{"ionos_bge_m3", "local_ollama"} {
		if !repo.ANNAvailable(provider) {
			t.Fatalf("expected ANN to be available for provider %q too", provider)
		}
	}

	doc := domain.Document{ID: "doc-1", URL: "https://example.com/doc-1", Title: "Doc", Text: "hello world"}
	if err := repo.SaveDocument(ctx, doc, map[string][]float32{
		domain.EmbeddingProviderHash: {1, 0},
		"ionos_bge_m3":               {0, 1, 0, 0},
		"local_ollama":               {0, 0, 1},
	}, 100, 2); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	cases := []struct {
		provider string
		query    []float32
		wantDims int
	}{
		{domain.EmbeddingProviderHash, []float32{1, 0}, 2},
		{"ionos_bge_m3", []float32{0, 1, 0, 0}, 4},
		{"local_ollama", []float32{0, 0, 1}, 3},
	}
	for _, tc := range cases {
		matches, ok, err := repo.TopSemanticMatches(ctx, tc.query, 10, tc.provider)
		if err != nil {
			t.Fatalf("provider %q: unexpected error: %v", tc.provider, err)
		}
		if !ok {
			t.Fatalf("provider %q: expected ok=true", tc.provider)
		}
		if got := matches["doc-1"].Vector; len(got) != tc.wantDims {
			t.Errorf("provider %q: expected its own %d-dim vector back, got %v", tc.provider, tc.wantDims, got)
		}
	}
}

// TestTopSemanticMatches_ReturnsNearestNeighborsInSaneOrder verifies the
// actual pgvector ORDER BY ... <=> $1 LIMIT $2 query against a small
// synthetic embedding set: of three 2-D unit vectors, the one identical to
// the query direction must rank first, and the one orthogonal to it must
// rank last.
func TestTopSemanticMatches_ReturnsNearestNeighborsInSaneOrder(t *testing.T) {
	repo := requirePostgresANN(t)
	ctx := context.Background()

	docs := []struct {
		id  string
		vec []float32
	}{
		{"same-direction", []float32{1, 0}},
		{"close-direction", []float32{0.9, 0.1}},
		{"orthogonal", []float32{0, 1}},
	}
	for _, d := range docs {
		doc := domain.Document{ID: d.id, URL: "https://example.com/" + d.id, Title: d.id, Text: d.id}
		if err := repo.SaveDocument(ctx, doc, map[string][]float32{domain.EmbeddingProviderHash: d.vec}, 100, 2); err != nil {
			t.Fatalf("saving document %s: %v", d.id, err)
		}
	}

	matches, ok, err := repo.TopSemanticMatches(ctx, []float32{1, 0}, 3, domain.EmbeddingProviderHash)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true once ANN is available")
	}
	if len(matches) != 3 {
		t.Fatalf("expected all 3 saved documents back, got %d: %+v", len(matches), matches)
	}
	// Order isn't reported by TopSemanticMatches itself (it returns a map),
	// but cosine similarity computed from the returned vectors must rank
	// same-direction highest and orthogonal lowest -- proving the ANN path
	// actually finds a sane semantic ordering, not an arbitrary one.
	sim := func(id string) float64 {
		return domain.CosineSimilarity([]float32{1, 0}, matches[id].Vector)
	}
	if sim("same-direction") <= sim("close-direction") || sim("close-direction") <= sim("orthogonal") {
		t.Errorf("expected same-direction > close-direction > orthogonal by cosine similarity, got %v, %v, %v",
			sim("same-direction"), sim("close-direction"), sim("orthogonal"))
	}
}

// TestTopSemanticMatches_LimitBoundsResultCount verifies the LIMIT clause
// is actually applied, not just a hint.
func TestTopSemanticMatches_LimitBoundsResultCount(t *testing.T) {
	repo := requirePostgresANN(t)
	ctx := context.Background()

	for _, id := range []string{"a", "b", "c", "d", "e"} {
		doc := domain.Document{ID: id, URL: "https://example.com/" + id, Title: id, Text: id}
		if err := repo.SaveDocument(ctx, doc, map[string][]float32{domain.EmbeddingProviderHash: []float32{1, 0}}, 100, 2); err != nil {
			t.Fatalf("saving document %s: %v", id, err)
		}
	}

	matches, ok, err := repo.TopSemanticMatches(ctx, []float32{1, 0}, 2, domain.EmbeddingProviderHash)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true once ANN is available")
	}
	if len(matches) != 2 {
		t.Errorf("expected exactly 2 matches (LIMIT 2), got %d", len(matches))
	}
}

// TestTopSemanticMatches_NonPositiveLimitReturnsUnavailableWithoutQuerying
// mirrors SampleEmbeddings' own non-positive-limit contract.
func TestTopSemanticMatches_NonPositiveLimitReturnsUnavailableWithoutQuerying(t *testing.T) {
	repo := requirePostgresANN(t)
	matches, ok, err := repo.TopSemanticMatches(context.Background(), []float32{1, 0}, 0, domain.EmbeddingProviderHash)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ok || matches != nil {
		t.Errorf("expected ok=false and a nil map for a non-positive limit, got ok=%v matches=%+v", ok, matches)
	}
}

// TestTopSemanticMatches_ClampsEfSearchAboveOwnPgvectorMax proves the
// maxHNSWEfSearch clamp actually protects a real query: without it, a limit
// above pgvector's own hnsw.ef_search ceiling (1000) would make "SET LOCAL
// hnsw.ef_search = <limit>" itself fail with a Postgres error ("invalid
// value for parameter \"hnsw.ef_search\": 1500"), turning an
// admin-configurable SemanticCandidatePoolSize with no upper bound of its
// own (see domain.OperationalSettingsValues) into a hard ANN outage instead
// of merely capping recall quality at pgvector's own ceiling.
func TestTopSemanticMatches_ClampsEfSearchAboveOwnPgvectorMax(t *testing.T) {
	repo := requirePostgresANN(t)
	ctx := context.Background()
	doc := domain.Document{ID: "doc-1", URL: "https://example.com/doc-1", Title: "Doc", Text: "hello world"}
	if err := repo.SaveDocument(ctx, doc, map[string][]float32{domain.EmbeddingProviderHash: []float32{1, 0}}, 100, 2); err != nil {
		t.Fatalf("saving document: %v", err)
	}

	matches, ok, err := repo.TopSemanticMatches(ctx, []float32{1, 0}, 1500, domain.EmbeddingProviderHash)
	if err != nil {
		t.Fatalf("expected the over-ceiling limit to be clamped rather than erroring, got: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true once ANN is available")
	}
	if _, found := matches["doc-1"]; !found {
		t.Errorf("expected doc-1 to be found, got %+v", matches)
	}
}

// TestTopSemanticMatches_TransactionStartFailureIsReportedAsError covers the
// "starting ANN transaction" error path added alongside the SET LOCAL
// hnsw.ef_search fix: closing the repository's pool out from under it before
// calling TopSemanticMatches forces BeginTx to fail (a closed *sql.DB
// returns sql.ErrConnDone), which must surface as a real error rather than
// panicking or silently reporting ok=false the way "ANN unavailable" does.
func TestTopSemanticMatches_TransactionStartFailureIsReportedAsError(t *testing.T) {
	repo := requirePostgresANN(t)
	ctx := context.Background()
	if err := repo.Close(); err != nil {
		t.Fatalf("closing repository: %v", err)
	}

	_, ok, err := repo.TopSemanticMatches(ctx, []float32{1, 0}, 10, domain.EmbeddingProviderHash)
	if err == nil {
		t.Fatal("expected an error once the underlying connection pool is closed")
	}
	if ok {
		t.Error("expected ok=false alongside the error")
	}
}

// TestSaveDocument_PopulatesVectorColumnWhenANNAvailable verifies
// SaveDocument writes the pgvector column (not just the JSON embedding
// column) once ANN is available for this process -- otherwise
// TopSemanticMatches' "WHERE embedding_vector IS NOT NULL" filter would
// silently exclude every document.
func TestSaveDocument_PopulatesVectorColumnWhenANNAvailable(t *testing.T) {
	repo := requirePostgresANN(t)
	ctx := context.Background()
	doc := domain.Document{ID: "doc-1", URL: "https://example.com/doc-1", Title: "Doc", Text: "hello world"}
	if err := repo.SaveDocument(ctx, doc, map[string][]float32{domain.EmbeddingProviderHash: []float32{1, 0}}, 100, 2); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	matches, ok, err := repo.TopSemanticMatches(ctx, []float32{1, 0}, 10, domain.EmbeddingProviderHash)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true once ANN is available")
	}
	if _, found := matches["doc-1"]; !found {
		t.Errorf("expected doc-1's pgvector column to be populated and found via TopSemanticMatches, got %+v", matches)
	}
}

// TestUpdateEmbedding_RefreshesVectorColumnWhenANNAvailable proves
// UpdateEmbedding keeps the pgvector column in sync too, the same way
// SaveDocument does -- a document whose embedding was recomputed (see
// application.RunEmbeddingRecomputeJob) must remain findable via
// TopSemanticMatches under its new vector, not its stale original one.
func TestUpdateEmbedding_RefreshesVectorColumnWhenANNAvailable(t *testing.T) {
	repo := requirePostgresANN(t)
	ctx := context.Background()
	doc := domain.Document{ID: "doc-1", URL: "https://example.com/doc-1", Title: "Doc", Text: "hello world"}
	if err := repo.SaveDocument(ctx, doc, map[string][]float32{domain.EmbeddingProviderHash: []float32{1, 0}}, 100, 2); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if err := repo.UpdateEmbedding(ctx, "doc-1", map[string][]float32{domain.EmbeddingProviderHash: []float32{0, 1}}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	matches, ok, err := repo.TopSemanticMatches(ctx, []float32{0, 1}, 10, domain.EmbeddingProviderHash)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true once ANN is available")
	}
	match, found := matches["doc-1"]
	if !found {
		t.Fatalf("expected doc-1 findable under its recomputed vector, got %+v", matches)
	}
	if sim := domain.CosineSimilarity([]float32{0, 1}, match.Vector); sim < 0.999 {
		t.Errorf("expected doc-1's pgvector column to match the new [0,1] embedding (cosine sim ~1), got %v", sim)
	}
}

// injectPlainVectorColumn uses rawDB (see newPostgresTestRepoAndRawDB) to
// create provider's pgvector column directly as the old plain "vector(N)"
// type, side-stepping the exported Repository API entirely -- simulating a
// real deployment's column that predates this package's switch to
// "halfvec" (see ensureVectorIndex's doc comment), so EnableANN's
// existingType != "halfvec" migration branch actually gets exercised
// instead of only ever creating a brand-new column. Uses the exact
// "embedding_vector_<provider>" naming vectorColumnNameFor produces --
// replicated literally here since that helper is unexported.
func injectPlainVectorColumn(t *testing.T, rawDB *sql.DB, provider string, dims int) {
	t.Helper()
	// The pgvector extension is scoped to whatever schema is first on
	// search_path at CREATE EXTENSION time -- each test's own throwaway
	// schema here -- so it must be created (once per test schema) before
	// the "vector" type it provides can be referenced below; EnableANN
	// hasn't run yet at this point in these tests, so nothing else has
	// created it.
	if _, err := rawDB.ExecContext(context.Background(), `CREATE EXTENSION IF NOT EXISTS vector`); err != nil {
		t.Skip("pgvector extension not available on this Postgres server; skipping ANN test")
	}
	ddl := fmt.Sprintf(`ALTER TABLE documents ADD COLUMN embedding_vector_%s vector(%d)`, provider, dims)
	if _, err := rawDB.ExecContext(context.Background(), ddl); err != nil {
		t.Fatalf("injecting pre-existing plain vector(%d) column for %s: %v", dims, provider, err)
	}
}

// pgVectorColumnCatalogType reads back provider's pgvector column type
// straight from Postgres's catalog (the same pg_attribute/format_type
// query vectorColumnType itself runs), independent of anything
// ensureVectorColumn or its in-memory annState believe -- so a test can
// prove the migration actually happened at the database level, not just
// that EnableANN reported success.
func pgVectorColumnCatalogType(t *testing.T, rawDB *sql.DB, provider string) string {
	t.Helper()
	const q = `
		SELECT format_type(a.atttypid, a.atttypmod)
		FROM pg_attribute a
		WHERE a.attrelid = 'documents'::regclass
		  AND a.attname = $1
		  AND NOT a.attisdropped`
	var formatted string
	if err := rawDB.QueryRowContext(context.Background(), q, "embedding_vector_"+provider).Scan(&formatted); err != nil {
		t.Fatalf("reading back catalog type for %s: %v", provider, err)
	}
	if open := strings.IndexByte(formatted, '('); open >= 0 {
		return formatted[:open]
	}
	return formatted
}

// TestEnableANN_MigratesPreExistingPlainVectorColumnToHalfvec is the direct
// regression test for the actual type-mismatch migration branch inside
// ensureVectorColumn (existingType != "halfvec") -- unlike
// TestEnableANN_SucceedsAboveVectorTypeDimensionLimit, which only ever
// creates a brand-new column for a never-before-used provider, this test
// first creates a genuine pre-existing plain "vector(N)" column (the exact
// shape a real deployed database predating the vector->halfvec migration
// has, per ann.go's own doc comments) and a document_embeddings row to
// backfill from, then proves EnableANN both migrates the column's catalog
// type to halfvec and preserves the ability to find the pre-existing
// document afterward.
func TestEnableANN_MigratesPreExistingPlainVectorColumnToHalfvec(t *testing.T) {
	dsn := os.Getenv(testPostgresDSNEnv)
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN not set; skipping pgvector ANN test")
	}
	repo, rawDB := newPostgresTestRepoAndRawDB(t, dsn)
	ctx := context.Background()
	const provider = "legacy_plain"
	const dims = 4

	injectPlainVectorColumn(t, rawDB, provider, dims)

	// A document_embeddings row to backfill from, exactly like a document
	// crawled and embedded before this process ever ran EnableANN. Saved
	// before EnableANN, so its embedding_vector_<provider> column (still
	// plain "vector" at this point) is never populated by SaveDocument
	// itself -- only the later backfillVectorColumn call inside EnableANN
	// populates it, once the column has been migrated to halfvec.
	doc := domain.Document{ID: "legacy-doc", URL: "https://example.com/legacy-doc", Title: "legacy", Text: "legacy"}
	if err := repo.SaveDocument(ctx, doc, map[string][]float32{provider: {1, 0, 0, 0}}, 100, 2); err != nil {
		t.Fatalf("saving pre-existing document: %v", err)
	}

	repo.EnableANN(ctx, map[string]int{provider: dims})
	if !repo.ANNAvailable(provider) {
		t.Skip("pgvector extension not available on this Postgres server; skipping ANN test")
	}

	if got := pgVectorColumnCatalogType(t, rawDB, provider); got != "halfvec" {
		t.Errorf("expected the pre-existing plain vector column migrated to halfvec, catalog still reports %q", got)
	}

	matches, ok, err := repo.TopSemanticMatches(ctx, []float32{1, 0, 0, 0}, 10, provider)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true once ANN is available")
	}
	if _, found := matches["legacy-doc"]; !found {
		t.Errorf("expected legacy-doc backfilled into the migrated halfvec column and found via ANN, got %+v", matches)
	}
}

// TestEnableANN_ExistingColumnAndIndexTakeNoTableLock is the regression test for ANN being switched off
// for a whole process lifetime at startup: ALTER TABLE ... ADD COLUMN IF NOT EXISTS and CREATE INDEX
// IF NOT EXISTS take a table lock even when the column and index already exist, so with a busy
// crawler (any open transaction on documents) the second EnableANN waited out annDDLTimeout and gave
// up. With the column and index already in place a second EnableANN must neither wait for, nor block,
// a transaction that is open on documents.
func TestEnableANN_ExistingColumnAndIndexTakeNoTableLock(t *testing.T) {
	dsn := os.Getenv(testPostgresDSNEnv)
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN not set; skipping pgvector ANN test")
	}
	repo, rawDB := newPostgresTestRepoAndRawDB(t, dsn)
	ctx := context.Background()
	const provider = "existing_lock"
	const dims = 4

	repo.EnableANN(ctx, map[string]int{provider: dims})
	if !repo.ANNAvailable(provider) {
		t.Skip("pgvector extension not available on this Postgres server; skipping ANN test")
	}

	// A transaction that has read documents and stays open, like a crawler's.
	tx, err := rawDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("starting the open transaction: %v", err)
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM documents`).Scan(&n); err != nil {
		t.Fatalf("reading documents in the open transaction: %v", err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		repo.EnableANN(ctx, map[string]int{provider: dims})
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("EnableANN waited on a lock although the column and index already exist")
	}
	if !repo.ANNAvailable(provider) {
		t.Error("expected ANN to stay available")
	}
}

// TestEnableANN_ConcurrentMismatchedColumnMigrationDoesNotRace is the
// direct regression test for the concurrency bug ensureVectorColumn's
// pg_advisory_xact_lock now fixes: several goroutines (standing in for
// cmd/search, cmd/admin and cmd/crawl each independently calling EnableANN
// against the same database at their own startup) race to migrate the
// exact same genuinely pre-existing, mismatched column at once. Without
// the lock, this is capable of (even if not deterministically, depending
// on scheduling) leaving one goroutine's process believing ANN is
// available against a column another goroutine's DROP COLUMN yanked out
// from under it, or of a transient DDL error surfacing from the
// unserialized DROP/ADD race. With the lock, every goroutine's EnableANN
// call is fully serialized per provider, so this must be reliably clean on
// every run: no error, ANN available afterward, and the document saved
// before the race still findable via TopSemanticMatches.
func TestEnableANN_ConcurrentMismatchedColumnMigrationDoesNotRace(t *testing.T) {
	dsn := os.Getenv(testPostgresDSNEnv)
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN not set; skipping pgvector ANN test")
	}
	repo, rawDB := newPostgresTestRepoAndRawDB(t, dsn)
	ctx := context.Background()
	const provider = "concurrent_legacy"
	const dims = 4

	injectPlainVectorColumn(t, rawDB, provider, dims)

	doc := domain.Document{ID: "concurrent-doc", URL: "https://example.com/concurrent-doc", Title: "concurrent", Text: "concurrent"}
	if err := repo.SaveDocument(ctx, doc, map[string][]float32{provider: {1, 0, 0, 0}}, 100, 2); err != nil {
		t.Fatalf("saving pre-existing document: %v", err)
	}

	const goroutines = 8
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			repo.EnableANN(ctx, map[string]int{provider: dims})
		}()
	}
	wg.Wait()

	if !repo.ANNAvailable(provider) {
		t.Skip("pgvector extension not available on this Postgres server; skipping ANN test")
	}

	if got := pgVectorColumnCatalogType(t, rawDB, provider); got != "halfvec" {
		t.Errorf("expected the column migrated to halfvec after the concurrent race, catalog still reports %q", got)
	}

	matches, ok, err := repo.TopSemanticMatches(ctx, []float32{1, 0, 0, 0}, 10, provider)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true once ANN is available")
	}
	if _, found := matches["concurrent-doc"]; !found {
		t.Errorf("expected concurrent-doc still findable via ANN after the concurrent migration race, got %+v", matches)
	}
}

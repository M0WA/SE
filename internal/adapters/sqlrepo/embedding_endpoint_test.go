package sqlrepo_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"searchengine/internal/adapters/sqlrepo"
	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// uniqueSQLiteDSN returns a fresh in-memory SQLite DSN (cache=shared, so
// every connection opened against the same returned string shares the one
// underlying database for as long as any of them stays open) -- reusing
// the package's shared dsnCounter so it can never collide with a DSN
// newTestRepo mints elsewhere in this package's test run.
func uniqueSQLiteDSN(t *testing.T) string {
	t.Helper()
	n := atomic.AddInt64(&dsnCounter, 1)
	return fmt.Sprintf("file:testembeddingendpointmigration%d?mode=memory&cache=shared", n)
}

func newEmbeddingEndpoint(id string) domain.EmbeddingHTTPEndpoint {
	return domain.EmbeddingHTTPEndpoint{
		ID: id, Name: "IONOS bge-m3", BaseURL: "https://openai.inference.de-txl.ionos.com/v1",
		APIKey: "sk-test", Model: "BAAI/bge-m3", Dimensions: 1024,
		RateLimitPerSecond: 5, Enabled: true,
		ChunkSizeTokens: 6000, TokenizeURL: "http://localhost:8000/tokenize",
		CreatedAt: time.Now().UTC(),
	}
}

func TestCreateEmbeddingEndpoint_ThenListRoundTrips(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	e := newEmbeddingEndpoint("ionos")

	if err := repo.CreateEmbeddingEndpoint(ctx, e); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got, err := repo.ListEmbeddingEndpoints(ctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 endpoint, got %d", len(got))
	}
	g := got[0]
	if g.ID != "ionos" || g.Name != "IONOS bge-m3" || g.BaseURL != e.BaseURL || g.APIKey != "sk-test" {
		t.Errorf("unexpected round trip: %+v", g)
	}
	if g.Model != "BAAI/bge-m3" || g.Dimensions != 1024 || g.RateLimitPerSecond != 5 || !g.Enabled {
		t.Errorf("unexpected option round trip: %+v", g)
	}
	if g.ChunkSizeTokens != 6000 || g.TokenizeURL != "http://localhost:8000/tokenize" {
		t.Errorf("expected chunk_size_tokens/tokenize_url to round trip, got %+v", g)
	}
	if g.CreatedAt.IsZero() {
		t.Errorf("expected CreatedAt to round trip, got %+v", g)
	}
}

func TestGetEmbeddingEndpoint_ReturnsMatchingEndpoint(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	if err := repo.CreateEmbeddingEndpoint(ctx, newEmbeddingEndpoint("ionos")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got, err := repo.GetEmbeddingEndpoint(ctx, "ionos")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.ID != "ionos" || got.Dimensions != 1024 {
		t.Errorf("unexpected endpoint: %+v", got)
	}
}

func TestGetEmbeddingEndpoint_NotFound(t *testing.T) {
	repo := newTestRepo(t)
	_, err := repo.GetEmbeddingEndpoint(context.Background(), "missing")
	if !errors.Is(err, ports.ErrEmbeddingEndpointNotFound) {
		t.Errorf("expected ErrEmbeddingEndpointNotFound, got %v", err)
	}
}

func TestListEmbeddingEndpoints_MultipleRoundTripIndependently(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	a := newEmbeddingEndpoint("a")
	a.Name, a.Dimensions = "Endpoint A", 768
	b := newEmbeddingEndpoint("b")
	b.Name, b.Dimensions, b.Enabled = "Endpoint B", 384, false
	if err := repo.CreateEmbeddingEndpoint(ctx, a); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := repo.CreateEmbeddingEndpoint(ctx, b); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got, err := repo.ListEmbeddingEndpoints(ctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 endpoints, got %d", len(got))
	}
	byID := map[string]domain.EmbeddingHTTPEndpoint{}
	for _, e := range got {
		byID[e.ID] = e
	}
	if byID["a"].Dimensions != 768 || !byID["a"].Enabled {
		t.Errorf("unexpected endpoint a: %+v", byID["a"])
	}
	if byID["b"].Dimensions != 384 || byID["b"].Enabled {
		t.Errorf("unexpected endpoint b: %+v", byID["b"])
	}
}

func TestUpdateEmbeddingEndpoint_ReplacesEditableFields(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	e := newEmbeddingEndpoint("ionos")
	if err := repo.CreateEmbeddingEndpoint(ctx, e); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	e.Name = "Renamed"
	e.BaseURL = "https://new.example/v1"
	e.APIKey = "sk-rotated"
	e.Model = "new-model"
	e.Dimensions = 512
	e.RateLimitPerSecond = 10
	e.Enabled = false
	e.ChunkSizeTokens = 8192
	e.TokenizeURL = "http://localhost:9000/tokenize"
	if err := repo.UpdateEmbeddingEndpoint(ctx, e); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got, err := repo.GetEmbeddingEndpoint(ctx, "ionos")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Name != "Renamed" || got.BaseURL != "https://new.example/v1" || got.APIKey != "sk-rotated" ||
		got.Model != "new-model" || got.Dimensions != 512 || got.RateLimitPerSecond != 10 || got.Enabled ||
		got.ChunkSizeTokens != 8192 || got.TokenizeURL != "http://localhost:9000/tokenize" {
		t.Errorf("expected every editable field replaced, got %+v", got)
	}
}

func TestUpdateEmbeddingEndpoint_NotFound(t *testing.T) {
	repo := newTestRepo(t)
	err := repo.UpdateEmbeddingEndpoint(context.Background(), newEmbeddingEndpoint("missing"))
	if !errors.Is(err, ports.ErrEmbeddingEndpointNotFound) {
		t.Errorf("expected ErrEmbeddingEndpointNotFound, got %v", err)
	}
}

func TestDeleteEmbeddingEndpoint_Success(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	if err := repo.CreateEmbeddingEndpoint(ctx, newEmbeddingEndpoint("ionos")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if err := repo.DeleteEmbeddingEndpoint(ctx, "ionos"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got, err := repo.ListEmbeddingEndpoints(ctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("expected no endpoints after delete, got %+v", got)
	}
}

func TestDeleteEmbeddingEndpoint_NotFound(t *testing.T) {
	repo := newTestRepo(t)
	err := repo.DeleteEmbeddingEndpoint(context.Background(), "missing")
	if !errors.Is(err, ports.ErrEmbeddingEndpointNotFound) {
		t.Errorf("expected ErrEmbeddingEndpointNotFound, got %v", err)
	}
}

// reopenSQLiteTestRepo opens a second, independent *sqlrepo.Repository
// against the exact same in-memory SQLite database dsn already points at
// (relying on SQLite's cache=shared mode, kept alive by the first
// connection newTestRepo opened and t.Cleanup will eventually close) --
// simulating a process restart against the same on-disk database, which
// migrate() runs again on every call to sqlrepo.New. Dialect-agnostic logic
// doesn't need the package's Postgres-schema-isolating newTestRepo for this
// -- each call there deliberately gets its own throwaway schema, so it
// can't simulate a second open against the same database the way this needs
// to.
func reopenSQLiteTestRepo(t *testing.T, dsn string) *sqlrepo.Repository {
	t.Helper()
	repo, err := sqlrepo.New(context.Background(), "sqlite", dsn)
	if err != nil {
		t.Fatalf("failed to reopen test repository: %v", err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	return repo
}

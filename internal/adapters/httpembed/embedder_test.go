package httpembed_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"searchengine/internal/adapters/httpembed"
)

func TestEmbedder_Dimensions(t *testing.T) {
	e := httpembed.New(httpembed.Config{Dimensions: 64})
	if e.Dimensions() != 64 {
		t.Errorf("expected 64, got %d", e.Dimensions())
	}
}

func TestEmbedder_DefaultDimensions(t *testing.T) {
	e := httpembed.New(httpembed.Config{Dimensions: 0})
	if e.Dimensions() != 128 {
		t.Errorf("expected default 128, got %d", e.Dimensions())
	}
	e = httpembed.New(httpembed.Config{Dimensions: -1})
	if e.Dimensions() != 128 {
		t.Errorf("expected default 128 for negative input, got %d", e.Dimensions())
	}
}

func TestEmbedder_SuccessReturnsVector(t *testing.T) {
	var gotBody map[string]interface{}
	var gotAuth, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{0.1, 0.2, 0.3}}},
		})
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, APIKey: "secret-key", Model: "test-model", Dimensions: 3})
	vec, err := e.Embed(context.Background(), "hello world")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(vec) != 3 || vec[0] != 0.1 || vec[1] != 0.2 || vec[2] != 0.3 {
		t.Errorf("unexpected vector: %v", vec)
	}
	if gotPath != "/embeddings" {
		t.Errorf("expected POST to /embeddings, got %q", gotPath)
	}
	if gotAuth != "Bearer secret-key" {
		t.Errorf("expected Authorization header 'Bearer secret-key', got %q", gotAuth)
	}
	if gotBody["input"] != "hello world" || gotBody["model"] != "test-model" {
		t.Errorf("unexpected request body: %+v", gotBody)
	}
}

func TestEmbedder_BaseURLTrailingSlashTolerated(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1}}},
		})
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL + "/", Dimensions: 1})
	if _, err := e.Embed(context.Background(), "x"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotPath != "/embeddings" {
		t.Errorf("expected /embeddings, got %q", gotPath)
	}
}

func TestEmbedder_NoAPIKeyOmitsAuthorizationHeader(t *testing.T) {
	var sawHeader bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, sawHeader = r.Header["Authorization"]
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1}}},
		})
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 1})
	if _, err := e.Embed(context.Background(), "x"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if sawHeader {
		t.Error("expected no Authorization header when APIKey is unset")
	}
}

func TestEmbedder_NonOKStatusReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("model not found"))
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 8})
	_, err := e.Embed(context.Background(), "x")
	if err == nil {
		t.Fatal("expected an error for a 500 response")
	}
	if !containsAll(err.Error(), "500", "model not found") {
		t.Errorf("expected error to mention status and body, got: %v", err)
	}
}

func TestEmbedder_NonOKStatusBodyIsTruncated(t *testing.T) {
	huge := make([]byte, 10000)
	for i := range huge {
		huge[i] = 'x'
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write(huge)
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 8})
	_, err := e.Embed(context.Background(), "x")
	if err == nil {
		t.Fatal("expected an error for a 502 response")
	}
	if len(err.Error()) > 700 {
		t.Errorf("expected the huge response body to be truncated in the error, got %d chars", len(err.Error()))
	}
}

// TestEmbedder_NonOKStatusBodyRedactsAPIKey proves the API key never
// appears verbatim in Embed's error -- persisted to a crawl job and shown
// in the admin UI, so an endpoint echoing the Authorization header back in
// its error body (some gateways do) must not leak the real key.
func TestEmbedder_NonOKStatusBodyRedactsAPIKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`invalid request, got Authorization: Bearer sk-super-secret-key`))
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, APIKey: "sk-super-secret-key", Dimensions: 8})
	_, err := e.Embed(context.Background(), "x")
	if err == nil {
		t.Fatal("expected an error for a 401 response")
	}
	if strings.Contains(err.Error(), "sk-super-secret-key") {
		t.Errorf("expected the API key to be redacted from the error, got: %v", err)
	}
	if !strings.Contains(err.Error(), "[REDACTED]") {
		t.Errorf("expected a [REDACTED] marker in place of the API key, got: %v", err)
	}
}

// TestEmbedder_NonOKStatusBodyUnaffectedWithNoAPIKey proves redact is a
// no-op with no API key configured -- the body passes through unchanged.
func TestEmbedder_NonOKStatusBodyUnaffectedWithNoAPIKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`upstream unavailable`))
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 8})
	_, err := e.Embed(context.Background(), "x")
	if err == nil {
		t.Fatal("expected an error for a 502 response")
	}
	if !strings.Contains(err.Error(), "upstream unavailable") {
		t.Errorf("expected the response body preserved when no API key is configured, got: %v", err)
	}
}

func TestEmbedder_MalformedJSONReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not json"))
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 8})
	_, err := e.Embed(context.Background(), "x")
	if err == nil {
		t.Fatal("expected an error for malformed JSON")
	}
}

func TestEmbedder_EmptyDataReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"data": []interface{}{}})
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 8})
	_, err := e.Embed(context.Background(), "x")
	if err == nil {
		t.Fatal("expected an error when the response carries no embedding data")
	}
}

func TestEmbedder_DimensionMismatchReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1, 2, 3}}},
		})
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 128})
	_, err := e.Embed(context.Background(), "x")
	if err == nil {
		t.Fatal("expected a dimension-mismatch error")
	}
	if !containsAll(err.Error(), "128", "3") {
		t.Errorf("expected error to mention both dimension counts, got: %v", err)
	}
}

func TestEmbedder_InvalidBaseURLReturnsError(t *testing.T) {
	e := httpembed.New(httpembed.Config{BaseURL: "://invalid", Dimensions: 8})
	_, err := e.Embed(context.Background(), "x")
	if err == nil {
		t.Fatal("expected an error building a request against an invalid base URL")
	}
}

// TestEmbedder_BlocksCloudMetadataEndpoint proves checkEndpointURL
// rejects a BaseURL pointing at cloud metadata before making the request
// -- mirrors httpchat's identically-named test. Ordinary private/loopback
// addresses, as every other test here uses, stay allowed.
func TestEmbedder_BlocksCloudMetadataEndpoint(t *testing.T) {
	e := httpembed.New(httpembed.Config{BaseURL: "http://169.254.169.254", Dimensions: 8})
	_, err := e.Embed(context.Background(), "x")
	if err == nil {
		t.Fatal("expected the cloud metadata endpoint to be rejected")
	}
	if !strings.Contains(err.Error(), "not allowed") {
		t.Errorf("error = %v, want it to mention the URL is not allowed", err)
	}
}

func TestEmbedder_BodyReadErrorReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Fatal("expected a hijackable response writer")
		}
		conn, buf, err := hj.Hijack()
		if err != nil {
			t.Fatalf("failed to hijack connection: %v", err)
		}
		defer conn.Close()
		// Promise more body than is actually sent, then close the
		// connection early -- io.ReadAll sees an unexpected EOF.
		buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\nshort")
		buf.Flush()
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 8})
	_, err := e.Embed(context.Background(), "x")
	if err == nil {
		t.Fatal("expected an error when the response body can't be fully read")
	}
}

func TestEmbedder_NetworkErrorReturnsError(t *testing.T) {
	e := httpembed.New(httpembed.Config{BaseURL: "http://127.0.0.1:1", Dimensions: 8})
	_, err := e.Embed(context.Background(), "x")
	if err == nil {
		t.Fatal("expected an error connecting to an unreachable address")
	}
}

func TestEmbedder_ContextDeadlineExceededReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1}}},
		})
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 1})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	_, err := e.Embed(ctx, "x")
	if err == nil {
		t.Fatal("expected a timeout error")
	}
}

func TestEmbedder_ListModelsSuccess(t *testing.T) {
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"object": "list",
			"data": []map[string]interface{}{
				{"id": "intfloat/e5-large-v2", "object": "model"},
				{"id": "Qwen/Qwen3-VL-Embedding-8B", "object": "model"},
			},
		})
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, APIKey: "secret-key"})
	ids, err := e.ListModels(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotPath != "/models" {
		t.Errorf("expected GET /models, got %q", gotPath)
	}
	if gotAuth != "Bearer secret-key" {
		t.Errorf("expected Authorization header 'Bearer secret-key', got %q", gotAuth)
	}
	if len(ids) != 2 || ids[0] != "intfloat/e5-large-v2" || ids[1] != "Qwen/Qwen3-VL-Embedding-8B" {
		t.Errorf("unexpected model list: %v", ids)
	}
}

func TestEmbedder_ListModelsNoAPIKeyOmitsAuthorizationHeader(t *testing.T) {
	var sawHeader bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, sawHeader = r.Header["Authorization"]
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"data": []map[string]interface{}{}})
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL})
	if _, err := e.ListModels(context.Background()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if sawHeader {
		t.Error("expected no Authorization header when APIKey is unset")
	}
}

func TestEmbedder_ListModelsEmptyDataReturnsEmptySlice(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"object": "list", "data": []map[string]interface{}{}})
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL})
	ids, err := e.ListModels(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(ids) != 0 {
		t.Errorf("expected an empty (not nil-panicking) slice, got %v", ids)
	}
}

func TestEmbedder_ListModelsNonOKStatusReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid token"}`))
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, APIKey: "secret-key"})
	_, err := e.ListModels(context.Background())
	if err == nil {
		t.Fatal("expected an error for a non-2xx response")
	}
	if strings.Contains(err.Error(), "secret-key") {
		t.Errorf("expected the API key redacted from the error, got: %v", err)
	}
}

func TestEmbedder_ListModelsMalformedJSONReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not json"))
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL})
	if _, err := e.ListModels(context.Background()); err == nil {
		t.Fatal("expected an error for malformed JSON")
	}
}

func TestEmbedder_ListModelsNetworkErrorReturnsError(t *testing.T) {
	e := httpembed.New(httpembed.Config{BaseURL: "http://127.0.0.1:1"})
	if _, err := e.ListModels(context.Background()); err == nil {
		t.Fatal("expected an error connecting to an unreachable address")
	}
}

// TestEmbedder_ListModelsBlocksCloudMetadataEndpoint proves the same
// netguard check applies to GET {base_url}/models too, not just POST
// {base_url}/embeddings.
func TestEmbedder_ListModelsBlocksCloudMetadataEndpoint(t *testing.T) {
	e := httpembed.New(httpembed.Config{BaseURL: "http://169.254.169.254"})
	_, err := e.ListModels(context.Background())
	if err == nil {
		t.Fatal("expected the cloud metadata endpoint to be rejected")
	}
	if !strings.Contains(err.Error(), "not allowed") {
		t.Errorf("error = %v, want it to mention the URL is not allowed", err)
	}
}

// TestEmbedder_ListModelsBodyReadErrorReturnsError mirrors
// TestEmbedder_BodyReadErrorReturnsError for ListModels.
func TestEmbedder_ListModelsBodyReadErrorReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Fatal("expected a hijackable response writer")
		}
		conn, buf, err := hj.Hijack()
		if err != nil {
			t.Fatalf("failed to hijack connection: %v", err)
		}
		defer conn.Close()
		buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\nshort")
		buf.Flush()
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL})
	_, err := e.ListModels(context.Background())
	if err == nil {
		t.Fatal("expected an error when the response body can't be fully read")
	}
}

// TestEmbedder_RetriesOn429ThenSucceeds proves the core rate-limit retry
// behavior IONOS's docs call for: a 429 is retried, not terminal, and a
// subsequent success is returned as if it succeeded first try.
func TestEmbedder_RetriesOn429ThenSucceeds(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"rate limited"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1, 2, 3}}},
		})
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 3, RateLimitInitialBackoff: time.Millisecond})
	vec, err := e.Embed(context.Background(), "x")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(vec) != 3 {
		t.Errorf("unexpected vector: %v", vec)
	}
	if calls != 2 {
		t.Errorf("expected exactly 2 calls (1 rate-limited, 1 success), got %d", calls)
	}
}

// TestEmbedder_RetriesExhaustedReturnsRateLimitError proves Embed gives up
// after RateLimitMaxRetries and surfaces the 429, rather than retrying
// forever and stalling a caller.
func TestEmbedder_RetriesExhaustedReturnsRateLimitError(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte("rate limited"))
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 3, RateLimitMaxRetries: 2, RateLimitInitialBackoff: time.Millisecond})
	_, err := e.Embed(context.Background(), "x")
	if err == nil {
		t.Fatal("expected an error once retries are exhausted")
	}
	if !containsAll(err.Error(), "429") {
		t.Errorf("expected the final error to mention the 429 status, got: %v", err)
	}
	if calls != 3 { // the initial attempt plus 2 retries
		t.Errorf("expected exactly 3 calls (1 initial + 2 retries), got %d", calls)
	}
}

// TestEmbedder_Retries529HonorsRetryAfter proves a 529's Retry-After
// header is honored exactly, not overridden by 429's backoff sequence.
func TestEmbedder_Retries529HonorsRetryAfter(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(529)
			_, _ = w.Write([]byte("overloaded"))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1}}},
		})
	}))
	defer srv.Close()

	// A large initial backoff proves the wait actually came from
	// Retry-After (0s) rather than this exponential schedule -- if the
	// call took anywhere near this long, the fallback path was used
	// instead.
	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 1, RateLimitInitialBackoff: 5 * time.Second})
	start := time.Now()
	if _, err := e.Embed(context.Background(), "x"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	gotWait := time.Since(start)
	if calls != 2 {
		t.Fatalf("expected exactly 2 calls, got %d", calls)
	}
	if gotWait > time.Second {
		t.Errorf("expected Retry-After: 0 to be honored (a near-instant retry), took %v", gotWait)
	}
}

// TestEmbedder_NonRateLimitStatusIsNeverRetried proves an ordinary
// non-2xx failure returns immediately, no retry.
func TestEmbedder_NonRateLimitStatusIsNeverRetried(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 1, RateLimitInitialBackoff: time.Millisecond})
	if _, err := e.Embed(context.Background(), "x"); err == nil {
		t.Fatal("expected an error")
	}
	if calls != 1 {
		t.Errorf("expected exactly 1 call for a non-retryable status, got %d", calls)
	}
}

// TestEmbedder_RetryAbortsOnContextCancellation proves a long backoff
// wait doesn't outlive the caller's own context.
func TestEmbedder_RetryAbortsOnContextCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 1, RateLimitInitialBackoff: time.Hour})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := e.Embed(ctx, "x"); err == nil {
		t.Fatal("expected an error")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("expected the context's own timeout to cut the backoff short, took %v", elapsed)
	}
}

// TestListModels_RetryAbortsOnContextCancellation mirrors
// TestEmbedder_RetryAbortsOnContextCancellation for ListModels' own retry
// loop -- its waitForRetry call is a separate code path from Embed's.
func TestListModels_RetryAbortsOnContextCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, RateLimitInitialBackoff: time.Hour})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := e.ListModels(ctx); err == nil {
		t.Fatal("expected an error")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("expected the context's own timeout to cut the backoff short, took %v", elapsed)
	}
}

// capCrossingBackoff is just over half of rateLimitMaxBackoff (30s, an
// internal const): doubled once, it exceeds the cap in a single hop, so a
// single real wait proves the clamp without a tiny initial backoff forcing
// ~35 doublings (and, worse, several further retries each then waiting the
// newly-capped 30s -- a real, previously-hit multi-minute test hang).
const capCrossingBackoff = 16 * time.Second

// TestListModels_RetryBackoffCapsAtMax proves ListModels' own backoff
// doubling is capped at rateLimitMaxBackoff, mirroring
// TestEmbedder_RetryBackoffCapsAtMax for Embed's identical logic. Exactly
// one retry: the single real wait (capCrossingBackoff) completes, backoff
// doubles past the cap and gets clamped, then the final attempt exhausts
// retries and returns without ever waiting the clamped value.
func TestListModels_RetryBackoffCapsAtMax(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{
		BaseURL: srv.URL, RateLimitMaxRetries: 1, RateLimitInitialBackoff: capCrossingBackoff,
	})
	_, err := e.ListModels(context.Background())
	if err == nil {
		t.Fatal("expected an error once retries are exhausted")
	}
	if calls != 2 {
		t.Errorf("expected 2 calls (1 initial + 1 retry), got %d", calls)
	}
}

// TestEmbedder_RetryBackoffCapsAtMax proves embedWithRetry's backoff
// doubling is capped at rateLimitMaxBackoff rather than growing unbounded.
// See TestListModels_RetryBackoffCapsAtMax's comment for why exactly one
// retry at capCrossingBackoff, not many retries from a tiny backoff.
func TestEmbedder_RetryBackoffCapsAtMax(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{
		BaseURL: srv.URL, Dimensions: 1, RateLimitMaxRetries: 1, RateLimitInitialBackoff: capCrossingBackoff,
	})
	_, err := e.Embed(context.Background(), "x")
	if err == nil {
		t.Fatal("expected an error once retries are exhausted")
	}
	if calls != 2 {
		t.Errorf("expected 2 calls (1 initial + 1 retry), got %d", calls)
	}
}

// TestEmbedder_RateLimiterWaitAbortsOnContextCancellation proves the
// rateLimiter's own wait select statement returns promptly on context
// cancellation rather than only ever firing its timer branch.
func TestEmbedder_RateLimiterWaitAbortsOnContextCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1, 0}}},
		})
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 2, RateLimitPerSecond: 10})
	// Warm-up call reserves the next pacing slot immediately.
	if _, err := e.Embed(context.Background(), "x"); err != nil {
		t.Fatalf("unexpected error on warm-up call: %v", err)
	}
	// The second call must wait ~100ms for its slot -- cancel its context
	// well before that, so rateLimiter.wait's ctx.Done() branch fires
	// instead of its timer.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := e.Embed(ctx, "y"); err == nil {
		t.Fatal("expected an error once the context is cancelled mid-wait")
	}
	if elapsed := time.Since(start); elapsed > 80*time.Millisecond {
		t.Errorf("expected rateLimiter.wait to abort promptly on context cancellation, took %v", elapsed)
	}
}

func TestListModels_RetriesOn429ThenSucceeds(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"id": "model-a"}},
		})
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, RateLimitInitialBackoff: time.Millisecond})
	ids, err := e.ListModels(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(ids) != 1 || ids[0] != "model-a" {
		t.Errorf("unexpected models: %v", ids)
	}
	if calls != 2 {
		t.Errorf("expected exactly 2 calls, got %d", calls)
	}
}

// TestEmbedder_RateLimitPacesChunkRequests proves pacing lives inside
// httpembed itself, applying to every real request one Embed call makes
// internally, not just once per call. A small ChunkSizeTokens forces
// multiple chunks; with RateLimitPerSecond set, consecutive arrivals at
// the fake server must be spaced at least the configured interval apart.
func TestEmbedder_RateLimitPacesChunkRequests(t *testing.T) {
	var mu sync.Mutex
	var arrivals []time.Time
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		arrivals = append(arrivals, time.Now())
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1, 0}}},
		})
	}))
	defer srv.Close()

	// Same one-word-per-chunk shape as TestEmbedder_ChunksLongTextAndMeanPoolsVectors:
	// ChunkSizeTokens=2 -> 6-character budget, each 5-char word using
	// exactly the whole budget on its own (so two never pack together) --
	// 3 chunks, 3 real embeddings requests. RateLimitPerSecond=20 -> 50ms
	// minimum spacing between them.
	e := httpembed.New(httpembed.Config{
		BaseURL: srv.URL, Dimensions: 2, ChunkSizeTokens: 2, RateLimitPerSecond: 20,
	})
	if _, err := e.Embed(context.Background(), "aaaaa bbbbb ccccc"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(arrivals) != 3 {
		t.Fatalf("expected 3 chunked embeddings requests, got %d", len(arrivals))
	}
	const wantMinGap = 40 * time.Millisecond // 50ms configured, with slack for scheduling jitter
	for i := 1; i < len(arrivals); i++ {
		if gap := arrivals[i].Sub(arrivals[i-1]); gap < wantMinGap {
			t.Errorf("expected requests %d and %d spaced at least %v apart, got %v", i-1, i, wantMinGap, gap)
		}
	}
}

// TestEmbedder_RateLimitZeroDisablesPacing proves RateLimitPerSecond's
// zero value (a local provider with no rate limit) never adds pacing: the
// same 3-chunk burst must complete near-instantly.
func TestEmbedder_RateLimitZeroDisablesPacing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1, 0}}},
		})
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 2, ChunkSizeTokens: 2})
	start := time.Now()
	if _, err := e.Embed(context.Background(), "aaaaa bbbbb ccccc"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Errorf("expected no pacing at all with RateLimitPerSecond unset, took %v across 3 chunks", elapsed)
	}
}

// TestEmbedder_RateLimitPacesTokenizeRequests proves the pacer also
// covers countTokens -- a real HTTP request too, paced like embeddings.
func TestEmbedder_RateLimitPacesTokenizeRequests(t *testing.T) {
	embedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1, 0}}},
		})
	}))
	defer embedSrv.Close()

	var mu sync.Mutex
	var arrivals []time.Time
	tokenizeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		arrivals = append(arrivals, time.Now())
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"count": 1})
	}))
	defer tokenizeSrv.Close()

	// Same char-chunk shape as TestEmbedder_ChunkingPacksMultipleShortWordsPerChunk:
	// "aa bb cc dd ee ff" -> 2 char-chunks -> 2 tokenize verification
	// calls, one per chunk.
	e := httpembed.New(httpembed.Config{
		BaseURL: embedSrv.URL, Dimensions: 2, ChunkSizeTokens: 4, TokenizeURL: tokenizeSrv.URL, RateLimitPerSecond: 20,
	})
	if _, err := e.Embed(context.Background(), "aa bb cc dd ee ff"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(arrivals) != 2 {
		t.Fatalf("expected 2 tokenize requests, got %d", len(arrivals))
	}
	if gap := arrivals[1].Sub(arrivals[0]); gap < 40*time.Millisecond {
		t.Errorf("expected the 2 tokenize requests spaced at least ~50ms apart, got %v", gap)
	}
}

func containsAll(s string, substrs ...string) bool {
	for _, sub := range substrs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}

// embedInput is the one field these chunking tests need from a real
// {"input": "...", "model": "..."} embeddings request body.
type embedInput struct {
	Input string `json:"input"`
}

func TestEmbedder_ChunkSizeZeroSendsTextWholeRegardlessOfLength(t *testing.T) {
	var calls int
	var gotInput string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body embedInput
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotInput = body.Input
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1, 2}}},
		})
	}))
	defer srv.Close()

	longText := strings.Repeat("word ", 500) // far more than any small ChunkSizeTokens budget would allow in one chunk
	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 2, ChunkSizeTokens: 0})
	vec, err := e.Embed(context.Background(), longText)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected exactly 1 embeddings call with chunking disabled, got %d", calls)
	}
	if gotInput != longText {
		t.Errorf("expected the full, unmodified text sent whole, got %q", gotInput)
	}
	if vec[0] != 1 || vec[1] != 2 {
		t.Errorf("expected the single call's own vector returned unchanged, got %v", vec)
	}
}

// TestEmbedder_AutoSplitsOnContextLengthErrorAndMeanPoolsVectors is the
// regression test for embedChunkAutoSplit: a real deployment hit this live
// (ChunkSizeTokens left at 0, no splitting at all, so a crawled page sent
// as one oversized prompt failed outright with an OpenAI/vLLM-style
// "maximum context length" 400). Chunking stays disabled here on purpose,
// to prove the auto-split backstop fires even without any chunking
// configured at all -- a word-count-over-1 prompt always 400s, forcing a
// real recursive binary split down to one word per call.
func TestEmbedder_AutoSplitsOnContextLengthErrorAndMeanPoolsVectors(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body embedInput
		_ = json.NewDecoder(r.Body).Decode(&body)
		if len(strings.Fields(body.Input)) > 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"This model's maximum context length is 4 tokens. However, your prompt contains at least 5 input tokens, which exceeds this limit even without any output tokens. Please reduce the length of the input prompt. (parameter=input_tokens, value=5)","type":"BadRequestError","param":"input_tokens","code":400}}`))
			return
		}
		calls++
		n := float32(calls)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{n, 2 * n}}},
		})
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 2, ChunkSizeTokens: 0})
	vec, err := e.Embed(context.Background(), "aaaa bbbb cccc dddd")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if calls != 4 {
		t.Fatalf("expected one successful call per word (4), got %d", calls)
	}
	// Mean of (1,2), (2,4), (3,6), (4,8) is (2.5, 5).
	if vec[0] != 2.5 || vec[1] != 5 {
		t.Errorf("expected the mean-pooled vector (2.5, 5), got %v", vec)
	}
}

// TestEmbedder_NonContextLengthErrorNotAutoSplit proves embedChunkAutoSplit
// only recovers from the specific "maximum context length" pattern -- any
// other 400 (or any other error) propagates immediately, with no retry/
// split attempt at all.
func TestEmbedder_NonContextLengthErrorNotAutoSplit(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid API key","type":"AuthenticationError","code":400}}`))
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 2, ChunkSizeTokens: 0})
	_, err := e.Embed(context.Background(), "aaaa bbbb cccc dddd")
	if err == nil || !strings.Contains(err.Error(), "invalid API key") {
		t.Fatalf("expected the original error surfaced unchanged, got %v", err)
	}
	if calls != 1 {
		t.Errorf("expected exactly 1 call (no auto-split attempted), got %d", calls)
	}
}

// TestEmbedder_AutoSplitGivesUpAtMaxDepth proves a pathological endpoint
// that ALWAYS returns the context-length error (even for a single word)
// still terminates -- bounded by maxTokenizeSplitDepth, same backstop
// fitChunkToTokenBudget uses -- rather than recursing forever.
func TestEmbedder_AutoSplitGivesUpAtMaxDepth(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"maximum context length exceeded","code":400}}`))
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 2, ChunkSizeTokens: 0})
	_, err := e.Embed(context.Background(), "aaaa bbbb cccc dddd")
	if err == nil || !strings.Contains(err.Error(), "maximum context length") {
		t.Fatalf("expected the context-length error surfaced after giving up, got %v", err)
	}
	if calls == 0 {
		t.Error("expected at least one call")
	}
}

// TestEmbedder_AutoSplitGivesUpOnUnsplittableSingleRune covers the other
// give-up branch in embedChunkAutoSplit: splitting can run out of material
// (down to one rune) before maxTokenizeSplitDepth is even reached, not
// just by hitting that depth cap -- either way, it must return the error
// rather than recurse on an empty/invalid split.
func TestEmbedder_AutoSplitGivesUpOnUnsplittableSingleRune(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"maximum context length exceeded","code":400}}`))
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 2, ChunkSizeTokens: 0})
	_, err := e.Embed(context.Background(), "a b")
	if err == nil || !strings.Contains(err.Error(), "maximum context length") {
		t.Fatalf("expected the context-length error surfaced after giving up, got %v", err)
	}
	if calls == 0 || calls > 3 {
		t.Errorf("expected a small, bounded number of calls ('a b', 'a', 'b'), got %d", calls)
	}
}

// TestEmbedder_AutoSplitPropagatesRightHalfErrorAfterLeftHalfSucceeds
// covers embedChunkAutoSplit's other recursive-propagation branch: the
// left half can succeed while the right half keeps failing (e.g. one half
// of a document is fine, the other half is still somehow pathological) --
// the whole call must still fail, not silently return a vector pooled
// from only the successful half.
func TestEmbedder_AutoSplitPropagatesRightHalfErrorAfterLeftHalfSucceeds(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body embedInput
		_ = json.NewDecoder(r.Body).Decode(&body)
		// Fails for any input still containing a 'b' rune anywhere, at any
		// split depth -- not a fixed substring, which a short enough split
		// would eventually stop matching, letting the "bad" side recover
		// too and defeating this test's whole point.
		if strings.ContainsRune(body.Input, 'b') {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"maximum context length exceeded","code":400}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1, 1}}},
		})
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 2, ChunkSizeTokens: 0})
	_, err := e.Embed(context.Background(), "good bad")
	if err == nil || !strings.Contains(err.Error(), "maximum context length") {
		t.Fatalf("expected the right half's error surfaced even though the left half succeeded, got %v", err)
	}
}

func TestEmbedder_ChunksLongTextAndMeanPoolsVectors(t *testing.T) {
	var inputs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body embedInput
		_ = json.NewDecoder(r.Body).Decode(&body)
		inputs = append(inputs, body.Input)
		// A distinct, checkable vector per call: (n, 2n) for the nth call.
		n := float32(len(inputs))
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{n, 2 * n}}},
		})
	}))
	defer srv.Close()

	// ChunkSizeTokens=2, approxCharsPerToken=3 -> a 6-character budget per
	// chunk. Each word below is exactly 5 characters -- under budget on
	// its own (so it's never itself split), but two together (5+1+5=11)
	// don't fit, giving exactly one word per chunk here -- three words,
	// three chunks.
	text := "aaaaa bbbbb ccccc"
	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 2, ChunkSizeTokens: 2})
	vec, err := e.Embed(context.Background(), text)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(inputs) != 3 {
		t.Fatalf("expected 3 chunked embeddings calls, got %d: %v", len(inputs), inputs)
	}
	if inputs[0] != "aaaaa" || inputs[1] != "bbbbb" || inputs[2] != "ccccc" {
		t.Errorf("expected one word per chunk, in order, got %v", inputs)
	}
	// Mean of (1,2), (2,4), (3,6) is (2,4).
	if vec[0] != 2 || vec[1] != 4 {
		t.Errorf("expected the mean-pooled vector (2,4), got %v", vec)
	}
}

func TestEmbedder_ChunkingPacksMultipleShortWordsPerChunk(t *testing.T) {
	var inputs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body embedInput
		_ = json.NewDecoder(r.Body).Decode(&body)
		inputs = append(inputs, body.Input)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1, 0}}},
		})
	}))
	defer srv.Close()

	// ChunkSizeTokens=4 -> 12-character budget. Six 2-character words ("aa
	// bb cc dd ee ff", each contributing 3 chars incl. its joining space)
	// pack four per chunk (4*3=12, exactly the budget) before overflowing.
	text := "aa bb cc dd ee ff"
	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 2, ChunkSizeTokens: 4})
	if _, err := e.Embed(context.Background(), text); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(inputs) != 2 {
		t.Fatalf("expected 2 chunks (4 words + 2 words), got %d: %v", len(inputs), inputs)
	}
	if inputs[0] != "aa bb cc dd" || inputs[1] != "ee ff" {
		t.Errorf("expected chunks [%q, %q], got %v", "aa bb cc dd", "ee ff", inputs)
	}
}

func TestEmbedder_TokenizeURLSplitsChunkThatMeasuresOverBudget(t *testing.T) {
	var embedInputs []string
	embedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body embedInput
		_ = json.NewDecoder(r.Body).Decode(&body)
		embedInputs = append(embedInputs, body.Input)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1, 0}}},
		})
	}))
	defer embedSrv.Close()

	var tokenizeCalls int
	tokenizeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Prompt string `json:"prompt"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		tokenizeCalls++
		// Pretend every word costs 2 real tokens -- double the character
		// estimate's assumption for these 2-character words -- so the
		// initial character-based chunk (4 words, "costed" at ~4 tokens by
		// the estimate) actually measures 8 tokens, over the 4-token
		// budget, forcing a split.
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"count": 2 * len(strings.Fields(body.Prompt))})
	}))
	defer tokenizeSrv.Close()

	// Same word/character shape as the packing test above: "aa bb cc dd ee
	// ff" char-chunks into ["aa bb cc dd", "ee ff"] first.
	text := "aa bb cc dd ee ff"
	e := httpembed.New(httpembed.Config{
		BaseURL: embedSrv.URL, Dimensions: 2, ChunkSizeTokens: 4, TokenizeURL: tokenizeSrv.URL,
	})
	if _, err := e.Embed(context.Background(), text); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// "aa bb cc dd" (measures 8 > 4) splits into "aa bb" (4) and "cc dd"
	// (4), both within budget; "ee ff" (measures 4 <= 4) stays whole.
	want := []string{"aa bb", "cc dd", "ee ff"}
	if len(embedInputs) != len(want) {
		t.Fatalf("expected %d embed calls after tokenize-verified splitting, got %d: %v", len(want), len(embedInputs), embedInputs)
	}
	for i, w := range want {
		if embedInputs[i] != w {
			t.Errorf("chunk %d: expected %q, got %q (all: %v)", i, w, embedInputs[i], embedInputs)
		}
	}
	if tokenizeCalls == 0 {
		t.Error("expected at least one call to the configured TokenizeURL")
	}
}

func TestEmbedder_TokenizeURLErrorPropagatesFromEmbed(t *testing.T) {
	embedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("embeddings endpoint should never be called when tokenize verification fails first")
	}))
	defer embedSrv.Close()

	tokenizeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer tokenizeSrv.Close()

	e := httpembed.New(httpembed.Config{
		BaseURL: embedSrv.URL, Dimensions: 2, ChunkSizeTokens: 4, TokenizeURL: tokenizeSrv.URL,
	})
	_, err := e.Embed(context.Background(), "aa bb cc dd ee ff")
	if err == nil {
		t.Fatal("expected an error when the configured TokenizeURL fails")
	}
	if !strings.Contains(err.Error(), "tokenize") {
		t.Errorf("expected the error to mention the tokenize endpoint, got %v", err)
	}
}

// TestEmbedder_TokenizeURLUnsplittableChunkFallsBackToRuneSplit proves
// fitChunkToTokenBudget's rune-based fallback (fixing "CJK/one giant token
// never splits") kicks in for a single word a tokenizer reports as always
// over budget: it halves by rune count instead of shipping it unsplit,
// terminating at maxTokenizeSplitDepth.
func TestEmbedder_TokenizeURLUnsplittableChunkFallsBackToRuneSplit(t *testing.T) {
	var embedCalls, tokenizeCalls int
	embedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		embedCalls++
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1, 0}}},
		})
	}))
	defer embedSrv.Close()

	tokenizeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenizeCalls++
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"count": 999999})
	}))
	defer tokenizeSrv.Close()

	e := httpembed.New(httpembed.Config{
		BaseURL: embedSrv.URL, Dimensions: 2, ChunkSizeTokens: 4, TokenizeURL: tokenizeSrv.URL,
	})
	if _, err := e.Embed(context.Background(), "oneunsplittablewordthatiswaytoolong"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// A tokenizer that never reports "within budget" forces recursion all
	// the way to maxTokenizeSplitDepth -- proving the rune fallback
	// actually split this into multiple pieces (the old behavior gave up
	// immediately: exactly 1 embed call, exactly 1 tokenize call).
	if embedCalls <= 1 {
		t.Errorf("expected the rune-based fallback to split this unsplittable word into multiple chunks, got %d embed calls", embedCalls)
	}
	if tokenizeCalls <= 1 {
		t.Errorf("expected more than one tokenize call once the rune-fallback recursion kicks in, got %d", tokenizeCalls)
	}
}

// TestEmbedder_ChunkTextSplitsCJKTextWithNoWhitespace proves CJK text (no
// whitespace, so strings.Fields sees one "word") over a small
// ChunkSizeTokens budget actually splits -- the context-length failure
// chunking exists to prevent.
func TestEmbedder_ChunkTextSplitsCJKTextWithNoWhitespace(t *testing.T) {
	var inputs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body embedInput
		_ = json.NewDecoder(r.Body).Decode(&body)
		inputs = append(inputs, body.Input)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1, 0}}},
		})
	}))
	defer srv.Close()

	// 30 CJK chars, no whitespace -- ChunkSizeTokens=4 gives a 12-char
	// budget (approxCharsPerToken=3), so this must split via splitByRuneBudget.
	text := strings.Repeat("日本語", 10) // 30 runes, 90 bytes (3 bytes/rune in UTF-8)
	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 2, ChunkSizeTokens: 4})
	if _, err := e.Embed(context.Background(), text); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(inputs) <= 1 {
		t.Fatalf("expected CJK text with no whitespace to be split into multiple chunks, got %d: %v", len(inputs), inputs)
	}
	// Every chunk must stay within the 12-rune budget, and rejoining must
	// reproduce the original text exactly.
	var rejoined strings.Builder
	for _, c := range inputs {
		if n := utf8.RuneCountInString(c); n > 12 {
			t.Errorf("expected every chunk within the 12-rune budget, got %d runes in %q", n, c)
		}
		rejoined.WriteString(c)
	}
	if rejoined.String() != text {
		t.Errorf("expected the rune-split chunks to rejoin into the original text exactly, got %q", rejoined.String())
	}
}

// TestEmbedder_ChunkTextRuneCountNotByteCountForMultiByteText proves the
// per-word budget counts runes, not UTF-8 bytes. Accented Latin text (2
// bytes/rune) must pack by rune count, not be mis-budgeted from bytes.
func TestEmbedder_ChunkTextRuneCountNotByteCountForMultiByteText(t *testing.T) {
	var inputs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body embedInput
		_ = json.NewDecoder(r.Body).Decode(&body)
		inputs = append(inputs, body.Input)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1, 0}}},
		})
	}))
	defer srv.Close()

	// Every Cyrillic letter here is a 2-byte UTF-8 codepoint, so each
	// word's byte length is double its rune length -- "привет"
	// (6 runes/12 bytes), "мир" (3/6), "один" (4/8), "два" (3/6).
	// ChunkSizeTokens=6 -> an 18-character budget. Counted by RUNE (the
	// fix): "привет"+"мир"+"один" accumulates 6+1 + 3+1 + 4+1 = 16 <= 18,
	// so all three pack into one chunk, and "два" (+4 = 20 > 18) starts a
	// new one -- 2 chunks: ["привет мир один", "два"]. Counted by BYTE
	// (the bug), the same budget number compared against byte lengths
	// would flush much earlier (12+1=13, then +3+1=17, already close, and
	// the 4th word pushes it over at a different point) -- producing 3
	// chunks instead of 2. Asserting the exact 2-chunk rune-based split
	// below fails if this ever regresses back to counting bytes.
	words := []string{"привет", "мир", "один", "два"}
	text := strings.Join(words, " ")
	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 2, ChunkSizeTokens: 6})
	if _, err := e.Embed(context.Background(), text); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"привет мир один", "два"}
	if len(inputs) != len(want) {
		t.Fatalf("expected rune-based counting to produce %d chunks %v, got %d: %v", len(want), want, len(inputs), inputs)
	}
	for i, w := range want {
		if inputs[i] != w {
			t.Errorf("chunk %d: expected %q, got %q (all: %v)", i, w, inputs[i], inputs)
		}
	}
}

// TestEmbedder_ChunkTextWhitespaceOnlyReturnsItUnchanged covers chunkText's
// "no words" branch: whitespace-only text is sent to embedChunk as given,
// not turned into an empty chunk list.
func TestEmbedder_ChunkTextWhitespaceOnlyReturnsItUnchanged(t *testing.T) {
	embedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body embedInput
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Input != "   " {
			t.Errorf("expected the original whitespace-only text sent unchanged, got %q", body.Input)
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1}}},
		})
	}))
	defer embedSrv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: embedSrv.URL, Dimensions: 1, ChunkSizeTokens: 4})
	if _, err := e.Embed(context.Background(), "   "); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestEmbedder_ChunkEmbedFailurePropagatesWithChunkIndex(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 2 {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1}}},
		})
	}))
	defer srv.Close()

	// Same one-word-per-chunk shape as TestEmbedder_ChunksLongTextAndMeanPoolsVectors.
	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 1, ChunkSizeTokens: 2})
	_, err := e.Embed(context.Background(), "aaaaa bbbbb ccccc")
	if err == nil {
		t.Fatal("expected an error when a later chunk's embed call fails")
	}
	if !strings.Contains(err.Error(), "chunk 2/3") {
		t.Errorf("expected the error to name which chunk failed (\"chunk 2/3\"), got %v", err)
	}
}

func TestEmbedder_FitChunkToTokenBudgetPropagatesLeftHalfTokenizeError(t *testing.T) {
	embedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("embeddings endpoint should never be called when a recursive tokenize check fails")
	}))
	defer embedSrv.Close()

	var tokenizeCalls int
	tokenizeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenizeCalls++
		if tokenizeCalls == 1 {
			// The whole chunk: report it over budget, forcing a split into
			// left/right halves.
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"count": 999})
			return
		}
		// The left half's own verification call (evaluated before the
		// right half's, per fitChunkToTokenBudget's call order): fail it.
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer tokenizeSrv.Close()

	e := httpembed.New(httpembed.Config{
		BaseURL: embedSrv.URL, Dimensions: 1, ChunkSizeTokens: 4, TokenizeURL: tokenizeSrv.URL,
	})
	_, err := e.Embed(context.Background(), "aa bb cc dd")
	if err == nil {
		t.Fatal("expected an error when the left half's tokenize verification fails")
	}
	if tokenizeCalls != 2 {
		t.Errorf("expected exactly 2 tokenize calls (whole chunk, then the failing left half), got %d", tokenizeCalls)
	}
}

func TestEmbedder_FitChunkToTokenBudgetPropagatesRightHalfTokenizeError(t *testing.T) {
	embedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("embeddings endpoint should never be called when a recursive tokenize check fails")
	}))
	defer embedSrv.Close()

	var tokenizeCalls int
	tokenizeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenizeCalls++
		switch tokenizeCalls {
		case 1:
			// The whole chunk: over budget, forcing a split.
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"count": 999})
		case 2:
			// The left half: within budget, no further recursion.
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"count": 1})
		default:
			// The right half's own verification call: fail it.
			http.Error(w, "boom", http.StatusInternalServerError)
		}
	}))
	defer tokenizeSrv.Close()

	e := httpembed.New(httpembed.Config{
		BaseURL: embedSrv.URL, Dimensions: 1, ChunkSizeTokens: 4, TokenizeURL: tokenizeSrv.URL,
	})
	_, err := e.Embed(context.Background(), "aa bb cc dd")
	if err == nil {
		t.Fatal("expected an error when the right half's tokenize verification fails")
	}
	if tokenizeCalls != 3 {
		t.Errorf("expected exactly 3 tokenize calls (whole chunk, left half, then the failing right half), got %d", tokenizeCalls)
	}
}

// TestEmbedder_FitChunkToTokenBudgetPropagatesLeftHalfRuneSplitTokenizeError
// mirrors TestEmbedder_FitChunkToTokenBudgetPropagatesLeftHalfTokenizeError,
// but for the rune-split branch (no whitespace left to split on) rather
// than the word-split branch -- a single unsplittable word has
// len(strings.Fields(text)) < 2 from the first call, so it recurses
// straight into the rune-halving path.
func TestEmbedder_FitChunkToTokenBudgetPropagatesLeftHalfRuneSplitTokenizeError(t *testing.T) {
	embedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("embeddings endpoint should never be called when a recursive tokenize check fails")
	}))
	defer embedSrv.Close()

	var tokenizeCalls int
	tokenizeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenizeCalls++
		if tokenizeCalls == 1 {
			// The whole word: report it over budget, forcing a rune-based split.
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"count": 999})
			return
		}
		// The left rune half's own verification call: fail it.
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer tokenizeSrv.Close()

	e := httpembed.New(httpembed.Config{
		BaseURL: embedSrv.URL, Dimensions: 1, ChunkSizeTokens: 4, TokenizeURL: tokenizeSrv.URL,
	})
	_, err := e.Embed(context.Background(), "oneunsplittablewordnowhitespace")
	if err == nil {
		t.Fatal("expected an error when the rune-split left half's tokenize verification fails")
	}
	if tokenizeCalls != 2 {
		t.Errorf("expected exactly 2 tokenize calls (whole word, then the failing left rune half), got %d", tokenizeCalls)
	}
}

// TestEmbedder_FitChunkToTokenBudgetPropagatesRightHalfRuneSplitTokenizeError
// mirrors the left-half rune-split test above for the right rune half.
func TestEmbedder_FitChunkToTokenBudgetPropagatesRightHalfRuneSplitTokenizeError(t *testing.T) {
	embedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("embeddings endpoint should never be called when a recursive tokenize check fails")
	}))
	defer embedSrv.Close()

	var tokenizeCalls int
	tokenizeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenizeCalls++
		switch tokenizeCalls {
		case 1:
			// The whole word: over budget, forcing a rune-based split.
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"count": 999})
		case 2:
			// The left rune half: within budget, no further recursion.
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"count": 1})
		default:
			// The right rune half's own verification call: fail it.
			http.Error(w, "boom", http.StatusInternalServerError)
		}
	}))
	defer tokenizeSrv.Close()

	e := httpembed.New(httpembed.Config{
		BaseURL: embedSrv.URL, Dimensions: 1, ChunkSizeTokens: 4, TokenizeURL: tokenizeSrv.URL,
	})
	_, err := e.Embed(context.Background(), "oneunsplittablewordnowhitespace")
	if err == nil {
		t.Fatal("expected an error when the rune-split right half's tokenize verification fails")
	}
	if tokenizeCalls != 3 {
		t.Errorf("expected exactly 3 tokenize calls (whole word, left rune half, then the failing right rune half), got %d", tokenizeCalls)
	}
}

func TestEmbedder_CountTokensSendsAuthorizationHeaderWhenAPIKeySet(t *testing.T) {
	embedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1}}},
		})
	}))
	defer embedSrv.Close()

	var gotAuth string
	tokenizeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"count": 1})
	}))
	defer tokenizeSrv.Close()

	e := httpembed.New(httpembed.Config{
		BaseURL: embedSrv.URL, APIKey: "secret-key", Dimensions: 1, ChunkSizeTokens: 4, TokenizeURL: tokenizeSrv.URL,
	})
	if _, err := e.Embed(context.Background(), "aa bb"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotAuth != "Bearer secret-key" {
		t.Errorf("expected the tokenize call to carry the same Authorization header as embeddings calls, got %q", gotAuth)
	}
}

func TestEmbedder_CountTokensInvalidURLReturnsError(t *testing.T) {
	e := httpembed.New(httpembed.Config{
		BaseURL: "http://unused.invalid", Dimensions: 1, ChunkSizeTokens: 4, TokenizeURL: "://invalid",
	})
	_, err := e.Embed(context.Background(), "aa bb")
	if err == nil {
		t.Fatal("expected an error building a request against an invalid TokenizeURL")
	}
}

// TestEmbedder_CountTokensBlocksCloudMetadataEndpoint proves the same
// netguard check applies to countTokens too, even though TokenizeURL is a
// separate admin-configured URL, not BaseURL-derived.
func TestEmbedder_CountTokensBlocksCloudMetadataEndpoint(t *testing.T) {
	e := httpembed.New(httpembed.Config{
		BaseURL: "http://unused.invalid", Dimensions: 1, ChunkSizeTokens: 4,
		TokenizeURL: "http://169.254.169.254/tokenize",
	})
	_, err := e.Embed(context.Background(), "aa bb")
	if err == nil {
		t.Fatal("expected the cloud metadata TokenizeURL to be rejected")
	}
	if !strings.Contains(err.Error(), "not allowed") {
		t.Errorf("error = %v, want it to mention the URL is not allowed", err)
	}
}

func TestEmbedder_CountTokensNetworkErrorReturnsError(t *testing.T) {
	unreachable := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	tokenizeURL := unreachable.URL
	unreachable.Close() // closed before use: connections to it now fail outright

	e := httpembed.New(httpembed.Config{
		BaseURL: "http://unused.invalid", Dimensions: 1, ChunkSizeTokens: 4, TokenizeURL: tokenizeURL,
	})
	_, err := e.Embed(context.Background(), "aa bb")
	if err == nil {
		t.Fatal("expected an error when the tokenize endpoint can't be reached")
	}
}

func TestEmbedder_CountTokensBodyReadErrorReturnsError(t *testing.T) {
	tokenizeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Fatal("expected a hijackable response writer")
		}
		conn, buf, err := hj.Hijack()
		if err != nil {
			t.Fatalf("failed to hijack connection: %v", err)
		}
		defer conn.Close()
		buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\nshort")
		buf.Flush()
	}))
	defer tokenizeSrv.Close()

	e := httpembed.New(httpembed.Config{
		BaseURL: "http://unused.invalid", Dimensions: 1, ChunkSizeTokens: 4, TokenizeURL: tokenizeSrv.URL,
	})
	_, err := e.Embed(context.Background(), "aa bb")
	if err == nil {
		t.Fatal("expected an error when the tokenize response body can't be fully read")
	}
}

func TestEmbedder_CountTokensMalformedJSONReturnsError(t *testing.T) {
	tokenizeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not json"))
	}))
	defer tokenizeSrv.Close()

	e := httpembed.New(httpembed.Config{
		BaseURL: "http://unused.invalid", Dimensions: 1, ChunkSizeTokens: 4, TokenizeURL: tokenizeSrv.URL,
	})
	_, err := e.Embed(context.Background(), "aa bb")
	if err == nil {
		t.Fatal("expected an error decoding a malformed tokenize response")
	}
}

// TestEmbedder_CountTokensMissingCountFieldReturnsError guards against a
// schema mismatch silently reading as count=0 (which fitChunkToTokenBudget
// would wrongly treat as "fits") -- a missing "count" field must error.
func TestEmbedder_CountTokensMissingCountFieldReturnsError(t *testing.T) {
	tokenizeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"tokens": ["aa", "bb"]}`))
	}))
	defer tokenizeSrv.Close()

	e := httpembed.New(httpembed.Config{
		BaseURL: "http://unused.invalid", Dimensions: 1, ChunkSizeTokens: 4, TokenizeURL: tokenizeSrv.URL,
	})
	_, err := e.Embed(context.Background(), "aa bb")
	if err == nil {
		t.Fatal("expected an error when the tokenize response has no \"count\" field")
	}
	if !strings.Contains(err.Error(), "count") {
		t.Errorf("expected the error to mention the missing count field, got: %v", err)
	}
}

// TestEmbedder_EmbedImageSendsMessagesShapeNotPlainInput proves EmbedImage
// sends the chat-completions-style {"messages": [...]} request shape
// (confirmed empirically against a real deployed vision-language
// embedding model -- see EmbedImage's own doc comment), not Embed's plain
// {"input": "..."} shape, and that mimeType/base64Data land correctly in
// the data URI.
func TestEmbedder_EmbedImageSendsMessagesShapeNotPlainInput(t *testing.T) {
	var gotBody map[string]interface{}
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{0.4, 0.5, 0.6}}},
		})
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, APIKey: "secret-key", Model: "vl-embed", Dimensions: 3})
	vec, err := e.EmbedImage(context.Background(), "QUJD", "image/png")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(vec) != 3 || vec[0] != 0.4 {
		t.Errorf("unexpected vector: %v", vec)
	}
	if _, hasInput := gotBody["input"]; hasInput {
		t.Errorf("expected no plain \"input\" field, got body: %v", gotBody)
	}
	if gotBody["model"] != "vl-embed" {
		t.Errorf("expected model to be set, got body: %v", gotBody)
	}
	messages, ok := gotBody["messages"].([]interface{})
	if !ok || len(messages) != 1 {
		t.Fatalf("expected exactly one message, got body: %v", gotBody)
	}
	msg := messages[0].(map[string]interface{})
	if msg["role"] != "user" {
		t.Errorf("expected role user, got: %v", msg)
	}
	content := msg["content"].([]interface{})[0].(map[string]interface{})
	if content["type"] != "image_url" {
		t.Errorf("expected content type image_url, got: %v", content)
	}
	imageURL := content["image_url"].(map[string]interface{})["url"]
	if imageURL != "data:image/png;base64,QUJD" {
		t.Errorf("expected a data URI with the given mime type and base64 data, got: %v", imageURL)
	}
	if gotAuth != "Bearer secret-key" {
		t.Errorf("expected Authorization header, got %q", gotAuth)
	}
}

// TestEmbedder_EmbedImageEmptyMimeTypeFallsBackToOctetStream proves an
// empty mimeType still produces a valid, decodable data URI rather than
// "data:;base64,...".
func TestEmbedder_EmbedImageEmptyMimeTypeFallsBackToOctetStream(t *testing.T) {
	var gotBody map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1}}},
		})
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 1})
	if _, err := e.EmbedImage(context.Background(), "QUJD", ""); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	messages := gotBody["messages"].([]interface{})
	content := messages[0].(map[string]interface{})["content"].([]interface{})[0].(map[string]interface{})
	imageURL := content["image_url"].(map[string]interface{})["url"]
	if imageURL != "data:application/octet-stream;base64,QUJD" {
		t.Errorf("expected octet-stream fallback mime type, got: %v", imageURL)
	}
}

// TestEmbedder_EmbedImageDimensionMismatchReturnsError proves EmbedImage
// reuses the same dimension validation Embed does -- shares embedOnce.
func TestEmbedder_EmbedImageDimensionMismatchReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1, 2, 3}}},
		})
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 128})
	_, err := e.EmbedImage(context.Background(), "QUJD", "image/png")
	if err == nil {
		t.Fatal("expected a dimension mismatch error")
	}
	if !containsAll(err.Error(), "128", "3") {
		t.Errorf("expected error to mention both dimension counts, got: %v", err)
	}
}

// TestEmbedder_EmbedImageRetries429ThenSucceeds proves EmbedImage shares
// embedWithRetry with Embed -- a transient 429 is retried, not surfaced.
func TestEmbedder_EmbedImageRetries429ThenSucceeds(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1}}},
		})
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 1, RateLimitInitialBackoff: time.Millisecond})
	if _, err := e.EmbedImage(context.Background(), "QUJD", "image/png"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if calls != 2 {
		t.Errorf("expected exactly 2 attempts (1 retry), got %d", calls)
	}
}

// TestEmbedder_EmbedImageStreamSendsTheSameShapeAsEmbedImage proves
// EmbedImageStream builds byte-for-byte the same request JSON EmbedImage
// does, just streamed rather than pre-built as one []byte -- the source
// bytes are never given as a ready-made base64 string here, only a plain
// io.Reader, so the server-observed base64 payload proves the streaming
// encoder itself works, not just the surrounding JSON.
func TestEmbedder_EmbedImageStreamSendsTheSameShapeAsEmbedImage(t *testing.T) {
	var gotBody map[string]interface{}
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{0.4, 0.5, 0.6}}},
		})
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, APIKey: "secret-key", Model: "vl-embed", Dimensions: 3})
	vec, err := e.EmbedImageStream(context.Background(), strings.NewReader("ABC"), "image/png")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(vec) != 3 || vec[0] != 0.4 {
		t.Errorf("unexpected vector: %v", vec)
	}
	if gotBody["model"] != "vl-embed" {
		t.Errorf("expected model to be set, got body: %v", gotBody)
	}
	messages, ok := gotBody["messages"].([]interface{})
	if !ok || len(messages) != 1 {
		t.Fatalf("expected exactly one message, got body: %v", gotBody)
	}
	msg := messages[0].(map[string]interface{})
	if msg["role"] != "user" {
		t.Errorf("expected role user, got: %v", msg)
	}
	content := msg["content"].([]interface{})[0].(map[string]interface{})
	if content["type"] != "image_url" {
		t.Errorf("expected content type image_url, got: %v", content)
	}
	wantURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("ABC"))
	imageURL := content["image_url"].(map[string]interface{})["url"]
	if imageURL != wantURL {
		t.Errorf("expected %q, got %v", wantURL, imageURL)
	}
	if gotAuth != "Bearer secret-key" {
		t.Errorf("expected Authorization header, got %q", gotAuth)
	}
}

// TestEmbedder_EmbedImageStreamEscapesQuotesInModelAndMimeType proves a model
// name or mime type containing JSON-significant characters (a double quote, a
// backslash) is escaped by the encoder, so the body stays valid JSON and
// round-trips the exact strings -- never breaking out of its string.
func TestEmbedder_EmbedImageStreamEscapesQuotesInModelAndMimeType(t *testing.T) {
	var gotBody map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("request body is not valid JSON: %v", err)
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{0.1, 0.2, 0.3}}},
		})
	}))
	defer srv.Close()

	const model = `evil","x":"y\model`
	const mime = `image/png"};{"a":"b\`
	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Model: model, Dimensions: 3})
	if _, err := e.EmbedImageStream(context.Background(), strings.NewReader("ABC"), mime); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotBody["model"] != model {
		t.Errorf("expected model %q to round-trip, got %v", model, gotBody["model"])
	}
	if _, extra := gotBody["x"]; extra {
		t.Errorf("model name broke out of its JSON string: %v", gotBody)
	}
	content := gotBody["messages"].([]interface{})[0].(map[string]interface{})["content"].([]interface{})[0].(map[string]interface{})
	wantURL := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString([]byte("ABC"))
	if got := content["image_url"].(map[string]interface{})["url"]; got != wantURL {
		t.Errorf("expected url %q to round-trip, got %v", wantURL, got)
	}
}

// TestEmbedder_EmbedImageStreamRejectsPlaceholderCollision proves a mime type
// containing the internal splice placeholder is refused rather than producing
// a malformed body.
func TestEmbedder_EmbedImageStreamRejectsPlaceholderCollision(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Model: "m", Dimensions: 3})
	_, err := e.EmbedImageStream(context.Background(), strings.NewReader("ABC"), "image/@@STREAM-PAYLOAD@@")
	if err == nil {
		t.Fatal("expected an error for a mime type containing the placeholder")
	}
	if called {
		t.Error("no request should have been sent")
	}
}

// TestEmbedder_EmbedImageStreamEmptyMimeTypeFallsBackToOctetStream mirrors
// TestEmbedder_EmbedImageEmptyMimeTypeFallsBackToOctetStream.
func TestEmbedder_EmbedImageStreamEmptyMimeTypeFallsBackToOctetStream(t *testing.T) {
	var gotBody map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1}}},
		})
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 1})
	if _, err := e.EmbedImageStream(context.Background(), strings.NewReader("ABC"), ""); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	messages := gotBody["messages"].([]interface{})
	content := messages[0].(map[string]interface{})["content"].([]interface{})[0].(map[string]interface{})
	imageURL := content["image_url"].(map[string]interface{})["url"]
	wantURL := "data:application/octet-stream;base64," + base64.StdEncoding.EncodeToString([]byte("ABC"))
	if imageURL != wantURL {
		t.Errorf("expected octet-stream fallback mime type, got: %v", imageURL)
	}
}

// TestEmbedder_EmbedImageStreamDimensionMismatchReturnsError proves
// EmbedImageStream reuses the same response validation Embed/EmbedImage
// do -- shares sendEmbedRequest.
func TestEmbedder_EmbedImageStreamDimensionMismatchReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{{"embedding": []float32{1, 2, 3}}},
		})
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 128})
	_, err := e.EmbedImageStream(context.Background(), strings.NewReader("ABC"), "image/png")
	if err == nil {
		t.Fatal("expected a dimension mismatch error")
	}
	if !containsAll(err.Error(), "128", "3") {
		t.Errorf("expected error to mention both dimension counts, got: %v", err)
	}
}

// TestEmbedder_EmbedImageStreamDoesNotRetryOn429 proves EmbedImageStream
// deliberately does NOT share embedWithRetry's backoff -- a 429 fails the
// call outright, in exactly one attempt, since its source io.Reader can
// only be read once (see EmbedImageStream's own doc comment).
func TestEmbedder_EmbedImageStreamDoesNotRetryOn429(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 1, RateLimitInitialBackoff: time.Millisecond})
	if _, err := e.EmbedImageStream(context.Background(), strings.NewReader("ABC"), "image/png"); err == nil {
		t.Fatal("expected an error from the 429 response")
	}
	if calls != 1 {
		t.Errorf("expected exactly 1 attempt (no retry), got %d", calls)
	}
}

// infiniteReader always succeeds with a full buffer of data and never
// returns EOF -- used by TestEmbedder_EmbedImageStreamDoesNotLeakGoroutine...
// below to keep EmbedImageStream's background base64-copy goroutine
// perpetually feeding its io.Pipe, so the only thing that can ever stop it
// is the pipe itself being force-closed, never the source reader running
// dry on its own.
type infiniteReader struct{}

func (infiniteReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	return len(p), nil
}

// TestEmbedder_EmbedImageStreamDoesNotLeakGoroutineOnContextCancellation
// proves the fix for a real goroutine leak: EmbedImageStream's background
// copy goroutine writes base64 bytes into an io.Pipe whose read end (pr) is
// handed to net/http as a plain io.Reader request body -- net/http wraps a
// non-io.Closer body in a no-op Closer, so on ctx cancellation the real pr
// is never closed by the stdlib, and the goroutine's blocked pw.Write would
// never return without EmbedImageStream itself forcing the pipe closed.
//
// The server here reads a little of the body (so the transfer is genuinely
// underway, not just refused instantly) and then hangs without responding,
// so ctx's short deadline is what ends the call -- the exact "cancelled
// mid-transfer" scenario the leak needs. There's no goroutine-leak-detector
// dependency in this package, so the proof is a bounded poll of
// runtime.NumGoroutine() back down to its pre-call baseline: without the
// fix, this loop times out instead.
func TestEmbedder_EmbedImageStreamDoesNotLeakGoroutineOnContextCancellation(t *testing.T) {
	// unblockServer releases the handler goroutine once this test is done
	// with it -- a plain in-process httptest connection doesn't reliably
	// get torn down just because the *client's* ctx expired, so waiting on
	// r.Context().Done() instead would leave the handler goroutine blocked
	// indefinitely too, polluting this test's own goroutine count with a
	// leak that has nothing to do with EmbedImageStream. closeOnce guards
	// against the deferred cleanup double-closing it after an early return
	// (e.g. a failed assertion above).
	unblockServer := make(chan struct{})
	var closeOnce sync.Once
	unblock := func() { closeOnce.Do(func() { close(unblockServer) }) }
	defer unblock()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 16)
		_, _ = io.ReadFull(r.Body, buf)
		<-unblockServer // hang -- never responds -- until the test releases it
	}))
	defer srv.Close()

	// Let any goroutines from earlier subtests/the runtime settle before
	// taking the baseline, so a slow-to-exit unrelated goroutine doesn't
	// make this flaky.
	runtime.GC()
	before := runtime.NumGoroutine()

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	e := httpembed.New(httpembed.Config{BaseURL: srv.URL, Dimensions: 1})
	if _, err := e.EmbedImageStream(ctx, infiniteReader{}, "image/png"); err == nil {
		t.Fatal("expected an error from the cancelled context")
	}

	unblock() // the handler goroutine itself is not what's under test here

	deadline := time.Now().Add(5 * time.Second)
	for {
		if runtime.NumGoroutine() <= before {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("goroutine count did not return to its pre-call baseline (%d), still %d after 5s -- EmbedImageStream's background copy goroutine leaked", before, runtime.NumGoroutine())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

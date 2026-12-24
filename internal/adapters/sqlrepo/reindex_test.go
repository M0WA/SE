package sqlrepo_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"searchengine/internal/adapters/sqlrepo"
	"searchengine/internal/domain"
)

// newRepoWithRawDB opens a SQLite repository plus a second raw connection
// to the same in-memory database, for tests that need to rewrite state the
// Repository API cannot (a document "indexed by the old tokenizer", a
// column dropped to simulate a pre-upgrade schema, a trigger forcing an
// error). The raw handle is kept open for the whole test: a shared-cache
// memory database vanishes once every connection to it closes.
func newRepoWithRawDB(t *testing.T) (*sqlrepo.Repository, *sql.DB, string) {
	t.Helper()
	n := atomic.AddInt64(&dsnCounter, 1)
	dsn := fmt.Sprintf("file:testreindex%d?mode=memory&cache=shared", n)
	raw, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	repo, err := sqlrepo.New(context.Background(), "sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	return repo, raw, dsn
}

func rawExec(t *testing.T, raw *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := raw.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// makeLegacy rewrites id as the previous tokenizer left it: version 1, no
// postings for text it could not tokenize, doc_length from the old rules.
func makeLegacy(t *testing.T, raw *sql.DB, id string, docLength int) {
	t.Helper()
	rawExec(t, raw, `DELETE FROM postings WHERE doc_id = ?`, id)
	rawExec(t, raw, `UPDATE documents SET tokenizer_version = 1, doc_length = ? WHERE id = ?`, docLength, id)
}

func saveDoc(t *testing.T, repo *sqlrepo.Repository, id, title, text string) {
	t.Helper()
	if err := repo.SaveDocument(context.Background(), domain.Document{ID: id, URL: "https://example.com/" + id, Title: title, Text: text}, nil, 3, 2); err != nil {
		t.Fatal(err)
	}
}

func intQuery(t *testing.T, raw *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := raw.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

func TestSaveDocument_StampsTokenizerVersionAndVocabularyFlag(t *testing.T) {
	repo, raw, _ := newRepoWithRawDB(t)
	ctx := context.Background()
	saveDoc(t, repo, "a", "Titel", "Katzen sind toll")
	if err := repo.SaveDocumentOptionalVocabulary(ctx, domain.Document{ID: "b", URL: "https://example.com/b", Title: "t", Text: "nur ähnlichkeit"}, nil, 3, 2, false); err != nil {
		t.Fatal(err)
	}
	if v := intQuery(t, raw, `SELECT tokenizer_version FROM documents WHERE id = 'a'`); v != domain.TokenizerVersion {
		t.Errorf("tokenizer_version = %d, want %d", v, domain.TokenizerVersion)
	}
	if v := intQuery(t, raw, `SELECT index_vocabulary FROM documents WHERE id = 'a'`); v != 1 {
		t.Errorf("index_vocabulary(a) = %d, want 1", v)
	}
	if v := intQuery(t, raw, `SELECT index_vocabulary FROM documents WHERE id = 'b'`); v != 0 {
		t.Errorf("index_vocabulary(b) = %d, want 0", v)
	}
	n, err := repo.CountDocumentsBelowTokenizerVersion(ctx, domain.TokenizerVersion)
	if err != nil || n != 0 {
		t.Errorf("freshly saved documents are current: n=%d err=%v", n, err)
	}
}

// assertRebuiltPostingsCoverEveryTerm covers every expected rebuilt term
// having exactly one posting pointing at the reindexed document, and the
// title term's TermFreq reflecting the title weighting.
func assertRebuiltPostingsCoverEveryTerm(t *testing.T, ctx context.Context, repo *sqlrepo.Repository) {
	t.Helper()
	postings, err := repo.PostingsForTerms(ctx, []string{"普通", "通话", "标题"})
	if err != nil {
		t.Fatal(err)
	}
	for _, term := range []string{"普通", "通话", "标题"} {
		if len(postings[term]) != 1 || postings[term][0].DocID != "zh" {
			t.Errorf("no posting for %q after rebuild: %+v", term, postings[term])
		}
	}
	// Title weight 2: "标题" repeated twice in front of the text.
	if tf := postings["标题"][0].TermFreq; tf != 2 {
		t.Errorf("title term freq = %d, want 2 (title weight)", tf)
	}
}

// assertRebuiltDocLengthAndCorpusStats covers doc_length and the corpus-wide
// average both reflecting the rebuilt tokenization, and the document no
// longer counting as below the current tokenizer version.
func assertRebuiltDocLengthAndCorpusStats(t *testing.T, ctx context.Context, repo *sqlrepo.Repository, raw *sql.DB) {
	t.Helper()
	wantLen := len(domain.Tokenize("标题 标题 他每天都说普通话"))
	if got := intQuery(t, raw, `SELECT doc_length FROM documents WHERE id = 'zh'`); got != wantLen || got == 0 {
		t.Errorf("doc_length = %d, want %d", got, wantLen)
	}
	if _, avg, _ := repo.CorpusStats(ctx); avg != float64(wantLen) {
		t.Errorf("average doc length = %v, want %d (BM25 stats follow doc_length)", avg, wantLen)
	}
	if n, _ := repo.CountDocumentsBelowTokenizerVersion(ctx, domain.TokenizerVersion); n != 0 {
		t.Errorf("outdated after rebuild = %d", n)
	}
}

func TestReindexDocument_RebuildsPostingsDocLengthAndVersion(t *testing.T) {
	repo, raw, _ := newRepoWithRawDB(t)
	ctx := context.Background()
	saveDoc(t, repo, "zh", "标题", "他每天都说普通话")
	makeLegacy(t, raw, "zh", 0) // the old tokenizer indexed nothing of this

	before, avgBefore, _ := repo.CorpusStats(ctx)
	if before != 1 || avgBefore != 0 {
		t.Fatalf("setup: docs=%d avg=%v", before, avgBefore)
	}
	if n, _ := repo.CountDocumentsBelowTokenizerVersion(ctx, domain.TokenizerVersion); n != 1 {
		t.Fatalf("outdated = %d, want 1", n)
	}

	doc, skipped, found, err := repo.ReindexDocument(ctx, "zh", 2, domain.TokenizerVersion)
	if err != nil || skipped || !found {
		t.Fatalf("skipped=%v found=%v err=%v", skipped, found, err)
	}
	if doc.ID != "zh" || doc.Title != "标题" || doc.Text != "他每天都说普通话" || doc.URL != "https://example.com/zh" {
		t.Errorf("returned document = %+v", doc)
	}

	assertRebuiltPostingsCoverEveryTerm(t, ctx, repo)
	assertRebuiltDocLengthAndCorpusStats(t, ctx, repo, raw)
}

func TestReindexDocument_IsIdempotentAndHandlesMissingDocuments(t *testing.T) {
	repo, raw, _ := newRepoWithRawDB(t)
	ctx := context.Background()
	saveDoc(t, repo, "a", "t", "hallo welt")
	makeLegacy(t, raw, "a", 0)

	if _, skipped, found, err := repo.ReindexDocument(ctx, "a", 1, domain.TokenizerVersion); err != nil || skipped || !found {
		t.Fatalf("first: skipped=%v found=%v err=%v", skipped, found, err)
	}
	doc, skipped, found, err := repo.ReindexDocument(ctx, "a", 1, domain.TokenizerVersion)
	if err != nil || !skipped || !found || doc.ID != "a" {
		t.Fatalf("second run must skip an up-to-date document: doc=%+v skipped=%v found=%v err=%v", doc, skipped, found, err)
	}
	if _, skipped, found, err := repo.ReindexDocument(ctx, "gone", 1, domain.TokenizerVersion); err != nil || skipped || found {
		t.Errorf("missing document: skipped=%v found=%v err=%v, want not found and no error", skipped, found, err)
	}
	// A document newer than the target stays untouched too.
	rawExec(t, raw, `UPDATE documents SET tokenizer_version = 99 WHERE id = 'a'`)
	if _, skipped, _, _ := repo.ReindexDocument(ctx, "a", 1, domain.TokenizerVersion); !skipped {
		t.Error("a document on a newer version must be skipped")
	}
}

func TestReindexDocument_NonVocabularyUploadStaysOutOfPostings(t *testing.T) {
	repo, raw, _ := newRepoWithRawDB(t)
	ctx := context.Background()
	if err := repo.SaveDocumentOptionalVocabulary(ctx, domain.Document{ID: "up", URL: "upload://up", Title: "t", Text: "geheimer inhalt"}, nil, 3, 2, false); err != nil {
		t.Fatal(err)
	}
	makeLegacy(t, raw, "up", 1)
	if _, skipped, found, err := repo.ReindexDocument(ctx, "up", 2, domain.TokenizerVersion); err != nil || skipped || !found {
		t.Fatalf("skipped=%v found=%v err=%v", skipped, found, err)
	}
	if n := intQuery(t, raw, `SELECT COUNT(*) FROM postings WHERE doc_id = 'up'`); n != 0 {
		t.Errorf("an upload kept out of keyword search got %d postings from the rebuild", n)
	}
	if intQuery(t, raw, `SELECT doc_length FROM documents WHERE id = 'up'`) == 0 {
		t.Error("doc_length must still be updated")
	}
	if v := intQuery(t, raw, `SELECT tokenizer_version FROM documents WHERE id = 'up'`); v != domain.TokenizerVersion {
		t.Errorf("tokenizer_version = %d", v)
	}
}

func TestReindexDocument_OverlongWordsAreDroppedWithoutError(t *testing.T) {
	repo, raw, _ := newRepoWithRawDB(t)
	ctx := context.Background()
	saveDoc(t, repo, "a", "t", "normal "+strings.Repeat("x", domain.MaxTokenRunes+50))
	if n := intQuery(t, raw, `SELECT COUNT(*) FROM postings WHERE doc_id = 'a'`); n != 1 {
		t.Errorf("postings = %d, want only the normal word", n)
	}
	makeLegacy(t, raw, "a", 0)
	if _, _, _, err := repo.ReindexDocument(ctx, "a", 1, domain.TokenizerVersion); err != nil {
		t.Fatal(err)
	}
	if n := intQuery(t, raw, `SELECT COUNT(*) FROM postings WHERE doc_id = 'a'`); n != 1 {
		t.Errorf("postings after rebuild = %d, want 1", n)
	}
}

func TestReindexDocument_ReplacesStalePostings(t *testing.T) {
	repo, raw, _ := newRepoWithRawDB(t)
	ctx := context.Background()
	saveDoc(t, repo, "a", "t", "echtes wort")
	makeLegacy(t, raw, "a", 5)
	rawExec(t, raw, `INSERT INTO postings (term, doc_id, term_freq) VALUES ('altlast', 'a', 9)`)
	if _, _, _, err := repo.ReindexDocument(ctx, "a", 1, domain.TokenizerVersion); err != nil {
		t.Fatal(err)
	}
	if intQuery(t, raw, `SELECT COUNT(*) FROM postings WHERE term = 'altlast'`) != 0 {
		t.Error("old-tokenizer postings must be deleted")
	}
	if intQuery(t, raw, `SELECT COUNT(*) FROM postings WHERE term = 'echtes'`) != 1 {
		t.Error("new postings must be written")
	}
}

func TestDocumentIDsNeedingReindex_KeysetPagingAndFiltering(t *testing.T) {
	repo, raw, _ := newRepoWithRawDB(t)
	ctx := context.Background()
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		saveDoc(t, repo, id, "t", "wort "+id+id)
	}
	for _, id := range []string{"a", "b", "d", "e"} {
		makeLegacy(t, raw, id, 1)
	}
	// "c" stays current and must never be listed.

	got, err := repo.DocumentIDsNeedingReindex(ctx, "", domain.TokenizerVersion, 3)
	if err != nil || strings.Join(got, ",") != "a,b,d" {
		t.Fatalf("page 1 = %v err=%v", got, err)
	}
	got, err = repo.DocumentIDsNeedingReindex(ctx, "d", domain.TokenizerVersion, 3)
	if err != nil || strings.Join(got, ",") != "e" {
		t.Fatalf("page 2 = %v err=%v", got, err)
	}
	got, err = repo.DocumentIDsNeedingReindex(ctx, "e", domain.TokenizerVersion, 3)
	if err != nil || len(got) != 0 {
		t.Fatalf("past the end = %v err=%v", got, err)
	}
	if n, err := repo.CountDocumentsBelowTokenizerVersion(ctx, domain.TokenizerVersion); err != nil || n != 4 {
		t.Errorf("count = %d err=%v, want 4", n, err)
	}
}

func TestMigrate_AddsTokenizerColumnsAndBackfillsVocabularyFlag(t *testing.T) {
	repo, raw, dsn := newRepoWithRawDB(t)
	ctx := context.Background()
	saveDoc(t, repo, "crawled", "t", "normaler inhalt")
	if err := repo.SaveDocumentOptionalVocabulary(ctx, domain.Document{ID: "upload", URL: "upload://u", Title: "t", Text: "nur aehnlichkeit"}, nil, 3, 2, false); err != nil {
		t.Fatal(err)
	}
	job, err := repo.CreateDocumentJob(ctx, "u.txt", "text/plain", 3, domain.DocumentJobSourceUpload, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.MarkDocumentJobDone(ctx, job.ID, "upload", 3); err != nil {
		t.Fatal(err)
	}
	job2, err := repo.CreateDocumentJob(ctx, "c.txt", "text/plain", 3, domain.DocumentJobSourceUpload, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.MarkDocumentJobDone(ctx, job2.ID, "crawled", 3); err != nil {
		t.Fatal(err)
	}

	// Pre-upgrade schema: neither column (nor its index) exists yet.
	rawExec(t, raw, `DROP INDEX idx_documents_tokenizer_version`)
	rawExec(t, raw, `ALTER TABLE documents DROP COLUMN tokenizer_version`)
	rawExec(t, raw, `ALTER TABLE documents DROP COLUMN index_vocabulary`)

	repo2, err := sqlrepo.New(ctx, "sqlite", dsn)
	if err != nil {
		t.Fatalf("migrating the pre-upgrade schema: %v", err)
	}
	t.Cleanup(func() { _ = repo2.Close() })

	for _, id := range []string{"crawled", "upload"} {
		if v := intQuery(t, raw, `SELECT tokenizer_version FROM documents WHERE id = ?`, id); v != 1 {
			t.Errorf("%s: tokenizer_version = %d, want legacy 1", id, v)
		}
	}
	if v := intQuery(t, raw, `SELECT index_vocabulary FROM documents WHERE id = 'crawled'`); v != 1 {
		t.Errorf("crawled index_vocabulary = %d, want 1", v)
	}
	if v := intQuery(t, raw, `SELECT index_vocabulary FROM documents WHERE id = 'upload'`); v != 0 {
		t.Errorf("upload index_vocabulary = %d, want 0 (backfilled from document_jobs)", v)
	}
	if n, _ := repo2.CountDocumentsBelowTokenizerVersion(ctx, domain.TokenizerVersion); n != 2 {
		t.Errorf("outdated = %d, want both pre-existing documents", n)
	}

	// The backfill runs once: a document that later turns vocabulary on must
	// not be flipped back by the next startup.
	rawExec(t, raw, `UPDATE documents SET index_vocabulary = 1 WHERE id = 'upload'`)
	repo3, err := sqlrepo.New(ctx, "sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo3.Close() })
	if v := intQuery(t, raw, `SELECT index_vocabulary FROM documents WHERE id = 'upload'`); v != 1 {
		t.Errorf("a second migrate overwrote index_vocabulary: %d", v)
	}
}

func TestReindexDocument_DatabaseErrors(t *testing.T) {
	ctx := context.Background()
	newLegacy := func(t *testing.T) (*sqlrepo.Repository, *sql.DB) {
		repo, raw, _ := newRepoWithRawDB(t)
		saveDoc(t, repo, "a", "t", "hallo welt")
		makeLegacy(t, raw, "a", 0)
		rawExec(t, raw, `INSERT INTO postings (term, doc_id, term_freq) VALUES ('altlast', 'a', 1)`)
		return repo, raw
	}
	cases := map[string]string{
		"update":        `CREATE TRIGGER fail_update BEFORE UPDATE ON documents BEGIN SELECT RAISE(ABORT, 'update denied'); END`,
		"delete":        `CREATE TRIGGER fail_delete BEFORE DELETE ON postings BEGIN SELECT RAISE(ABORT, 'delete denied'); END`,
		"postings":      `CREATE TRIGGER fail_insert BEFORE INSERT ON postings BEGIN SELECT RAISE(ABORT, 'insert denied'); END`,
		"read document": `ALTER TABLE documents RENAME COLUMN index_vocabulary TO index_vocabulary_renamed`,
	}
	for name, ddl := range cases {
		t.Run(name, func(t *testing.T) {
			repo, raw := newLegacy(t)
			rawExec(t, raw, ddl)
			if _, _, _, err := repo.ReindexDocument(ctx, "a", 1, domain.TokenizerVersion); err == nil {
				t.Fatal("want an error")
			}
		})
	}

	t.Run("begin", func(t *testing.T) {
		repo, _, _ := newRepoWithRawDB(t)
		_ = repo.Close()
		if _, _, _, err := repo.ReindexDocument(ctx, "a", 1, domain.TokenizerVersion); err == nil {
			t.Fatal("want an error on a closed database")
		}
	})
	t.Run("list and count", func(t *testing.T) {
		repo, _, _ := newRepoWithRawDB(t)
		_ = repo.Close()
		if _, err := repo.DocumentIDsNeedingReindex(ctx, "", 2, 10); err == nil {
			t.Error("list: want an error on a closed database")
		}
		if _, err := repo.CountDocumentsBelowTokenizerVersion(ctx, 2); err == nil {
			t.Error("count: want an error on a closed database")
		}
	})
}

func TestReindexDocument_FailedRebuildLeavesDocumentOutdated(t *testing.T) {
	repo, raw, _ := newRepoWithRawDB(t)
	ctx := context.Background()
	saveDoc(t, repo, "a", "t", "hallo welt")
	makeLegacy(t, raw, "a", 7)
	rawExec(t, raw, `INSERT INTO postings (term, doc_id, term_freq) VALUES ('altlast', 'a', 1)`)
	rawExec(t, raw, `CREATE TRIGGER fail_insert BEFORE INSERT ON postings BEGIN SELECT RAISE(ABORT, 'insert denied'); END`)
	if _, _, _, err := repo.ReindexDocument(ctx, "a", 1, domain.TokenizerVersion); err == nil {
		t.Fatal("want an error")
	}
	// All-or-nothing: the transaction rolled back, so the old postings,
	// doc_length and version are all still there for a retry.
	if intQuery(t, raw, `SELECT COUNT(*) FROM postings WHERE term = 'altlast'`) != 1 {
		t.Error("a failed rebuild must roll back the postings delete")
	}
	if n := intQuery(t, raw, `SELECT doc_length FROM documents WHERE id = 'a'`); n != 7 {
		t.Errorf("doc_length = %d, want the old 7", n)
	}
	if n, _ := repo.CountDocumentsBelowTokenizerVersion(ctx, domain.TokenizerVersion); n != 1 {
		t.Error("the document must still be outdated")
	}
}

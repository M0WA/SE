package sqlrepo

import (
	"context"
	"database/sql/driver"
	"regexp"
	"strings"
	"testing"

	"searchengine/internal/domain"
)

// These tests run the real Repository against a recording database/sql
// driver (see recording_driver_test.go) and assert the exact SQL text each
// dialect's driver receives. SQLite exercises the same code paths in the
// rest of the suite against a real engine; Postgres and MySQL cannot run
// in CI here, so this is what pins their placeholder numbering and the
// dynamically-assembled statements (IN lists, multi-row inserts, per-shard
// pgvector queries) down.

// wantStmt is one statement a scenario must send: SQL is compared exactly
// (whitespace-squashed), unless Contains is set, in which case each listed
// fragment must appear in a statement of that Kind with NArgs arguments.
type wantStmt struct {
	Kind     string
	SQL      string
	NArgs    int
	Contains []string
}

// repoSQLReply answers just enough queries for each scenario to run past
// its first read.
func repoSQLReply(q string) *recReply {
	q = squashSpace(q)
	switch {
	case strings.HasPrefix(q, "SELECT COALESCE(MIN(pagerank), 0), COALESCE(MAX(pagerank), 0), COUNT(*)"):
		return &recReply{Cols: []string{"a", "b", "c"}, Rows: [][]driver.Value{{0.1, 0.9, int64(5)}}}
	case strings.Contains(q, "SELECT COUNT(DISTINCT canonical_id)"):
		return &recReply{Cols: []string{"a"}, Rows: [][]driver.Value{{int64(2)}}}
	case strings.HasPrefix(q, "SELECT DISTINCT canonical_id"):
		return &recReply{Cols: []string{"a"}, Rows: [][]driver.Value{{"c1"}, {"c2"}}}
	case strings.HasPrefix(q, "SELECT id, url, host, title, doc_length"):
		row := func(id string) []driver.Value {
			return []driver.Value{id, "http://h/" + id, "h", "t", int64(1), int64(1), "2020-01-01T00:00:00Z", 0.1}
		}
		return &recReply{Cols: make([]string, 8), Rows: [][]driver.Value{row("d1"), row("d2")}}
	case strings.HasPrefix(q, "SELECT COUNT(DISTINCT term)"):
		return &recReply{Cols: []string{"a"}, Rows: [][]driver.Value{{int64(3)}}}
	case strings.HasPrefix(q, "SELECT url, title, text, index_vocabulary, tokenizer_version"):
		return &recReply{Cols: make([]string, 5), Rows: [][]driver.Value{{"http://u", "title", "some body text", true, int64(0)}}}
	case strings.HasPrefix(q, "SELECT de.doc_id, de.embedding FROM document_embeddings de"):
		return &recReply{Cols: make([]string, 2), Rows: [][]driver.Value{{"d1", EncodeEmbedding([]float32{1, 2, 3, 4})}}}
	case strings.HasPrefix(q, "SELECT from_id, to_url FROM links WHERE to_id"):
		return &recReply{Cols: make([]string, 2), Rows: [][]driver.Value{{"f1", "http://t/1"}, {"f2", "http://t/2"}}}
	}
	return nil
}

// dialectSQL turns a Postgres-form expectation into dialect's own form:
// "$n" -> "?" for SQLite/MySQL.
var pgParam = regexp.MustCompile(`\$\d+`)

func dialectSQL(pgSQL, dialect string) string {
	if dialect == "postgres" {
		return pgSQL
	}
	return pgParam.ReplaceAllString(pgSQL, "?")
}

// wantMatchesStmt reports whether one recorded statement satisfies a single
// wantStmt expectation: same Kind/NArgs, and either every Contains fragment
// present or (when Contains is unset) the squashed SQL matches exactly.
func wantMatchesStmt(g recordedStmt, w wantStmt, dialect string) bool {
	sqlText := squashSpace(g.SQL)
	if g.Kind != w.Kind || g.NArgs != w.NArgs {
		return false
	}
	if len(w.Contains) > 0 {
		for _, frag := range w.Contains {
			if !strings.Contains(sqlText, dialectSQL(frag, dialect)) {
				return false
			}
		}
		return true
	}
	return sqlText == dialectSQL(w.SQL, dialect)
}

func assertSent(t *testing.T, dialect string, got []recordedStmt, want []wantStmt) {
	t.Helper()
	for _, w := range want {
		found := false
		for _, g := range got {
			if wantMatchesStmt(g, w, dialect) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("%s: expected a %s with %d args:\n  %s %v\nbut it sent:\n%s", dialect, w.Kind, w.NArgs, w.SQL, w.Contains, formatStmts(got))
		}
	}
}

func formatStmts(stmts []recordedStmt) string {
	var sb strings.Builder
	for _, s := range stmts {
		sb.WriteString("  " + s.Kind + " [" + squashSpace(s.SQL) + "]\n")
	}
	return sb.String()
}

func TestRepositorySQLPerDialect(t *testing.T) {
	ctx := context.Background()
	hosts := []string{"a.com", "b.org"}
	scenarios := []struct {
		name string
		run  func(r *Repository) error
		want []wantStmt
	}{
		{"DocumentIDsByHost", func(r *Repository) error { _, e := r.DocumentIDsByHost(ctx, hosts); return e }, []wantStmt{
			{"query", `SELECT id FROM documents WHERE (host = $1 OR host LIKE $2) OR (host = $3 OR host LIKE $4) LIMIT $5`, 5, nil},
			{"query", `SELECT DISTINCT canonical_id FROM document_aliases WHERE (host = $1 OR host LIKE $2) OR (host = $3 OR host LIKE $4) LIMIT $5`, 5, nil},
		}},
		{"ResolveAliasHosts", func(r *Repository) error { _, e := r.ResolveAliasHosts(ctx, hosts); return e }, []wantStmt{
			{"query", `SELECT DISTINCT d.host FROM document_aliases da JOIN documents d ON d.id = da.canonical_id WHERE (da.host = $1 OR da.host LIKE $2) OR (da.host = $3 OR da.host LIKE $4) LIMIT $5`, 5, nil},
		}},
		{"HostsIndexed", func(r *Repository) error { _, e := r.HostsIndexed(ctx, hosts); return e }, []wantStmt{
			{"query", `SELECT DISTINCT host FROM documents WHERE (host = $1 OR host LIKE $2) OR (host = $3 OR host LIKE $4)`, 4, nil},
		}},
		{"ExistingDocumentIDs", func(r *Repository) error { _, e := r.ExistingDocumentIDs(ctx, []string{"x", "y"}); return e }, []wantStmt{
			{"query", `SELECT id FROM documents WHERE id IN ($1, $2)`, 2, nil},
		}},
		{"EmbeddingsForDocs", func(r *Repository) error { _, e := r.EmbeddingsForDocs(ctx, []string{"x", "y", "z"}, "prov"); return e }, []wantStmt{
			{"query", `SELECT de.doc_id, de.embedding, de.norm_embedding, d.pagerank FROM document_embeddings de JOIN documents d ON d.id = de.doc_id WHERE de.provider = $1 AND de.doc_id IN ($2, $3, $4)`, 4, nil},
		}},
		{"DocumentsByIDs", func(r *Repository) error { _, e := r.DocumentsByIDs(ctx, []string{"x", "y", "z"}); return e }, []wantStmt{
			{"query", `SELECT id, url, title, text, crawled_at FROM documents WHERE id IN ($1, $2, $3)`, 3, nil},
		}},
		{"DocumentsByIDsSortedByCrawledAt", func(r *Repository) error {
			_, e := r.DocumentsByIDsSortedByCrawledAt(ctx, []string{"x", "y"})
			return e
		}, []wantStmt{
			{"query", `SELECT id, url, title, text, crawled_at FROM documents WHERE id IN ($1, $2) ORDER BY crawled_at DESC, id ASC`, 2, nil},
		}},
		{"PostingsForTerms", func(r *Repository) error { _, e := r.PostingsForTerms(ctx, []string{"t1", "t2", "t3"}); return e }, []wantStmt{
			{"query", `SELECT p.term, p.doc_id, p.term_freq, d.doc_length FROM postings p JOIN documents d ON d.id = p.doc_id WHERE p.term IN ($1, $2, $3)`, 3, nil},
		}},
		{"ListDocuments", func(r *Repository) error { _, e := r.ListDocuments(ctx, 10, ""); return e }, []wantStmt{
			{"query", `SELECT id, url, host, title, doc_length, version, crawled_at, pagerank FROM documents ORDER BY id LIMIT $1`, 1, nil},
			{"query", `SELECT l.from_id, SUM(CASE WHEN l.to_host = d.host THEN 1 ELSE 0 END), SUM(CASE WHEN l.to_host != d.host THEN 1 ELSE 0 END) FROM links l JOIN documents d ON d.id = l.from_id WHERE l.from_id IN ($1, $2) GROUP BY l.from_id`, 2, nil},
			{"query", `SELECT to_url, COUNT(DISTINCT from_id) FROM links WHERE to_url IN ($1, $2) GROUP BY to_url`, 2, nil},
		}},
		{"ListDocumentsByHost", func(r *Repository) error { _, e := r.ListDocuments(ctx, 10, "h"); return e }, []wantStmt{
			{"query", `SELECT id, url, host, title, doc_length, version, crawled_at, pagerank FROM documents WHERE host = $1 ORDER BY id LIMIT $2`, 2, nil},
		}},
		{"ListDocumentAliasGroups", func(r *Repository) error { _, _, e := r.ListDocumentAliasGroups(ctx, 5, 0); return e }, []wantStmt{
			{"query", `SELECT DISTINCT canonical_id FROM document_aliases ORDER BY canonical_id LIMIT $1 OFFSET $2`, 2, nil},
			{"query", `SELECT canonical_id, alias_url, reason FROM document_aliases WHERE canonical_id IN ($1, $2) ORDER BY canonical_id, alias_url`, 2, nil},
			{"query", `SELECT id, url FROM documents WHERE id IN ($1, $2)`, 2, nil},
		}},
		{"VocabularyStats", func(r *Repository) error { _, _, _, e := r.VocabularyStats(ctx, 10, 0, "", "freq", "desc"); return e }, []wantStmt{
			{"query", `SELECT term, COUNT(*) AS doc_freq, SUM(term_freq) AS total_freq FROM postings GROUP BY term ORDER BY doc_freq DESC, term ASC LIMIT $1 OFFSET $2`, 2, nil},
		}},
		{"VocabularyStatsSearch", func(r *Repository) error { _, _, _, e := r.VocabularyStats(ctx, 10, 5, "ab", "term", "asc"); return e }, []wantStmt{
			{"query", `SELECT COUNT(DISTINCT term) FROM postings WHERE term LIKE $1`, 1, nil},
			{"query", `SELECT term, COUNT(*) AS doc_freq, SUM(term_freq) AS total_freq FROM postings WHERE term LIKE $1 GROUP BY term ORDER BY term ASC, term ASC LIMIT $2 OFFSET $3`, 3, nil},
		}},
		{"PageRankHistogram", func(r *Repository) error { _, _, _, e := r.PageRankHistogram(ctx); return e }, []wantStmt{
			{"query", ``, 21, []string{
				`SELECT SUM(CASE WHEN pagerank >= $1 AND pagerank < $2 THEN 1 ELSE 0 END), SUM(CASE WHEN pagerank >= $3 AND pagerank < $4 THEN 1 ELSE 0 END)`,
				`SUM(CASE WHEN pagerank >= $19 AND pagerank <= $20 THEN 1 ELSE 0 END), SUM(CASE WHEN pagerank <= $21 THEN 1 ELSE 0 END) FROM documents`,
			}},
		}},
		{"UpdatePageRanks", func(r *Repository) error { return r.UpdatePageRanks(ctx, map[string]float64{"a": 1, "b": 2, "c": 3}) }, []wantStmt{
			{"exec", ``, 9, []string{`UPDATE documents SET pagerank = CASE id WHEN $1 THEN`, `WHEN $5 THEN`, `END WHERE id IN ($7, $8, $9)`}},
		}},
		{"SaveDocument", func(r *Repository) error {
			return r.SaveDocument(ctx, domain.Document{ID: "d1", URL: "http://x.com/a", Title: "Hello world", Text: "hello big world again",
				Links: []string{"http://y.com/1", "http://z.com/2", "http://y.com/3"}}, map[string][]float32{"p": {1, 2, 3, 4}}, 3, 2)
		}, []wantStmt{
			{"query", `SELECT version, text, pagerank FROM documents WHERE id = $1`, 1, nil},
			{"exec", `DELETE FROM postings WHERE doc_id = $1`, 1, nil},
			{"exec", `DELETE FROM links WHERE from_id = $1`, 1, nil},
			{"exec", `INSERT INTO postings (term, doc_id, term_freq) VALUES ($1, $2, $3), ($4, $5, $6), ($7, $8, $9), ($10, $11, $12)`, 12, nil},
			{"exec", `INSERT INTO links (from_id, to_url, to_host, to_id) SELECT $1, v.to_url, v.to_host, COALESCE(d.id, da.canonical_id, '') FROM (SELECT $2 AS to_url, $3 AS to_host UNION ALL SELECT $4, $5 UNION ALL SELECT $6, $7) v LEFT JOIN documents d ON d.url = v.to_url LEFT JOIN document_aliases da ON da.alias_url = v.to_url`, 7, nil},
		}},
		{"ReindexDocument", func(r *Repository) error { _, _, _, e := r.ReindexDocument(ctx, "d1", 2, 5); return e }, []wantStmt{
			{"exec", `UPDATE documents SET doc_length = $1, tokenizer_version = $2 WHERE id = $3`, 3, nil},
			{"exec", `DELETE FROM postings WHERE doc_id = $1`, 1, nil},
		}},
		{"ResolvePendingLinks", func(r *Repository) error { _, e := r.ResolvePendingLinks(ctx); return e }, []wantStmt{
			{"query", `SELECT from_id, to_url FROM links WHERE to_id = $1 LIMIT $2`, 2, nil},
			{"query", `SELECT url, id FROM documents WHERE url IN ($1, $2)`, 2, nil},
			{"query", `SELECT alias_url, canonical_id FROM document_aliases WHERE alias_url IN ($1, $2)`, 2, nil},
		}},
		{"BackfillVectorColumn1Shard", func(r *Repository) error { return r.backfillVectorColumn(ctx, "p", 1, vectorShardBounds(4, 1)) }, []wantStmt{
			{"query", `SELECT de.doc_id, de.embedding FROM document_embeddings de JOIN documents d ON d.id = de.doc_id WHERE de.provider = $1 AND d.embedding_vector_p IS NULL`, 1, nil},
			{"exec", `UPDATE documents SET embedding_vector_p = $1::halfvec WHERE id = $2`, 2, nil},
		}},
		{"BackfillVectorColumn2Shards", func(r *Repository) error { return r.backfillVectorColumn(ctx, "p", 2, vectorShardBounds(4, 2)) }, []wantStmt{
			{"exec", `UPDATE documents SET embedding_vector_p_0 = $1::halfvec, embedding_vector_p_1 = $2::halfvec WHERE id = $3`, 3, nil},
		}},
		{"SaveDocumentWithANN1Shard", func(r *Repository) error {
			r.ann.markAvailable("p", 1)
			return r.SaveDocument(ctx, domain.Document{ID: "d9", URL: "http://x.com/9", Title: "t", Text: "x"}, map[string][]float32{"p": {1, 2, 3, 4}}, 3, 2)
		}, []wantStmt{
			{"exec", `UPDATE documents SET embedding_vector_p = $1::halfvec WHERE id = $2`, 2, nil},
			{"stmt-exec", ``, 4, []string{`INSERT INTO document_embeddings (doc_id, provider, embedding, norm_embedding) VALUES ($1, $2, $3, $4)`}},
		}},
		{"SaveDocumentWithANN2Shards", func(r *Repository) error {
			r.ann.markAvailable("q", 2)
			return r.SaveDocument(ctx, domain.Document{ID: "d9", URL: "http://x.com/9", Title: "t", Text: "x"}, map[string][]float32{"q": {1, 2, 3, 4}}, 3, 2)
		}, []wantStmt{
			{"exec", `UPDATE documents SET embedding_vector_q_0 = $1::halfvec, embedding_vector_q_1 = $2::halfvec WHERE id = $3`, 3, nil},
		}},
		{"TopSemanticMatches1Shard", func(r *Repository) error {
			r.ann.markAvailable("p", 1)
			_, _, e := r.TopSemanticMatches(ctx, []float32{1, 2, 3, 4}, 7, "p")
			return e
		}, []wantStmt{
			{"exec", `SET LOCAL hnsw.ef_search = 7`, 0, nil},
			{"query", `SELECT de.doc_id, de.embedding, de.norm_embedding, d.pagerank FROM documents d JOIN document_embeddings de ON de.doc_id = d.id AND de.provider = $1 WHERE d.embedding_vector_p IS NOT NULL ORDER BY d.embedding_vector_p <=> $2::halfvec LIMIT $3`, 3, nil},
		}},
		{"TopSemanticMatches2Shards", func(r *Repository) error {
			r.ann.markAvailable("q", 2)
			_, _, e := r.TopSemanticMatches(ctx, []float32{1, 2, 3, 4}, 7, "q")
			return e
		}, []wantStmt{
			{"query", `WITH candidates AS ((SELECT d.id AS doc_id FROM documents d WHERE d.embedding_vector_q_0 IS NOT NULL ORDER BY d.embedding_vector_q_0 <=> $1::halfvec LIMIT $2) UNION (SELECT d.id AS doc_id FROM documents d WHERE d.embedding_vector_q_1 IS NOT NULL ORDER BY d.embedding_vector_q_1 <=> $3::halfvec LIMIT $4)) SELECT de.doc_id, de.embedding, de.norm_embedding, d.pagerank FROM (SELECT DISTINCT doc_id FROM candidates) c JOIN documents d ON d.id = c.doc_id JOIN document_embeddings de ON de.doc_id = d.id AND de.provider = $5`, 5, nil},
		}},
		{"StaticQueries", func(r *Repository) error {
			_, _ = r.GetUser(ctx, "u1")
			return r.DeleteChat(ctx, "u1", "c1")
		}, []wantStmt{
			{"query", `SELECT ` + userColumns + ` FROM users WHERE id = $1`, 1, nil},
			{"exec", `DELETE FROM uploaded_files WHERE user_id = $1 AND chat_id = $2`, 2, nil},
			{"exec", `DELETE FROM chats WHERE user_id = $1 AND id = $2`, 2, nil},
		}},
	}

	for _, dialect := range []string{"postgres", "sqlite", "mysql"} {
		for _, sc := range scenarios {
			t.Run(dialect+"/"+sc.name, func(t *testing.T) {
				db, st := newRecordingDB(t, repoSQLReply)
				r := NewWithDB(db, dialect)
				_ = sc.run(r) // the canned replies are only deep enough to reach the SQL under test
				assertSent(t, dialect, st.statements(), sc.want)
			})
		}
	}
}

// TestRepositorySQL_RowLockAndPostgresOnlyStatements pins the pieces that
// legitimately differ between dialects beyond placeholder syntax.
func TestRepositorySQL_RowLockAndPostgresOnlyStatements(t *testing.T) {
	ctx := context.Background()
	lock := map[string]string{"postgres": " FOR UPDATE", "mysql": " FOR UPDATE", "sqlite": ""}
	for dialect, suffix := range lock {
		db, st := newRecordingDB(t, repoSQLReply)
		r := NewWithDB(db, dialect)
		if _, _, _, err := r.ReindexDocument(ctx, "d1", 2, 5); err != nil {
			t.Fatalf("%s: %v", dialect, err)
		}
		assertSent(t, dialect, st.statements(), []wantStmt{
			{"query", `SELECT url, title, text, index_vocabulary, tokenizer_version FROM documents WHERE id = $1` + suffix, 1, nil},
		})
	}

	pgDB, pgSt := newRecordingDB(t, repoSQLReply)
	if err := NewWithDB(pgDB, "postgres").SaveDocument(ctx, domain.Document{ID: "d1", URL: "http://x.com/a", Title: "t", Text: "x", Links: []string{"http://y.com"}}, nil, 3, 2); err != nil {
		t.Fatal(err)
	}
	assertSent(t, "postgres", pgSt.statements(), []wantStmt{
		{"exec", `SET LOCAL work_mem = '64MB'`, 0, nil},
		{"prepare", `INSERT INTO document_embeddings (doc_id, provider, embedding, norm_embedding) VALUES ($1, $2, $3, $4) ON CONFLICT (doc_id, provider) DO UPDATE SET embedding=EXCLUDED.embedding, norm_embedding=EXCLUDED.norm_embedding`, 0, nil},
	})

	// Postgres types a CASE's THEN parameters explicitly; the other dialects don't.
	pgRankDB, pgRankSt := newRecordingDB(t, repoSQLReply)
	if err := NewWithDB(pgRankDB, "postgres").UpdatePageRanks(ctx, map[string]float64{"a": 1, "b": 2}); err != nil {
		t.Fatal(err)
	}
	assertSent(t, "postgres", pgRankSt.statements(), []wantStmt{
		{"exec", `UPDATE documents SET pagerank = CASE id WHEN $1 THEN CAST($2 AS DOUBLE PRECISION) WHEN $3 THEN CAST($4 AS DOUBLE PRECISION) END WHERE id IN ($5, $6)`, 6, nil},
	})

	liteDB, liteSt := newRecordingDB(t, repoSQLReply)
	if err := NewWithDB(liteDB, "sqlite").UpdatePageRanks(ctx, map[string]float64{"a": 1}); err != nil {
		t.Fatal(err)
	}
	assertSent(t, "sqlite", liteSt.statements(), []wantStmt{
		{"exec", `UPDATE documents SET pagerank = CASE id WHEN ? THEN ? END WHERE id IN (?)`, 3, nil},
	})
}

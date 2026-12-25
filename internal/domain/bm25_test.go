package domain_test

import (
	"math"
	"testing"

	"searchengine/internal/domain"
)

func TestBM25Score_HigherTermFreqScoresHigher(t *testing.T) {
	base := domain.PostingStats{DocLength: 100, DocFreq: 5, TotalDocs: 1000, AvgDocLen: 100}
	low := base
	low.TermFreq = 1
	high := base
	high.TermFreq = 10

	if domain.BM25Score(high, domain.DefaultBM25K1, domain.DefaultBM25B) <= domain.BM25Score(low, domain.DefaultBM25K1, domain.DefaultBM25B) {
		t.Error("expected higher score for higher term frequency")
	}
}

func TestBM25Score_RareTermScoresHigherThanCommon(t *testing.T) {
	rare := domain.PostingStats{TermFreq: 2, DocLength: 100, DocFreq: 2, TotalDocs: 1000, AvgDocLen: 100}
	common := domain.PostingStats{TermFreq: 2, DocLength: 100, DocFreq: 800, TotalDocs: 1000, AvgDocLen: 100}

	if domain.BM25Score(rare, domain.DefaultBM25K1, domain.DefaultBM25B) <= domain.BM25Score(common, domain.DefaultBM25K1, domain.DefaultBM25B) {
		t.Error("expected higher score for rare term (higher IDF)")
	}
}

func TestBM25Score_LongerDocPenalizedRelativeToAvg(t *testing.T) {
	short := domain.PostingStats{TermFreq: 3, DocLength: 50, DocFreq: 10, TotalDocs: 1000, AvgDocLen: 100}
	long := domain.PostingStats{TermFreq: 3, DocLength: 500, DocFreq: 10, TotalDocs: 1000, AvgDocLen: 100}

	if domain.BM25Score(long, domain.DefaultBM25K1, domain.DefaultBM25B) >= domain.BM25Score(short, domain.DefaultBM25K1, domain.DefaultBM25B) {
		t.Error("expected length normalization: very long document should score lower")
	}
}

func TestBM25Score_HigherBIncreasesLengthPenalty(t *testing.T) {
	long := domain.PostingStats{TermFreq: 3, DocLength: 500, DocFreq: 10, TotalDocs: 1000, AvgDocLen: 100}

	lowB := domain.BM25Score(long, domain.DefaultBM25K1, 0.1)
	highB := domain.BM25Score(long, domain.DefaultBM25K1, 1.0)
	if highB >= lowB {
		t.Error("expected a higher b to penalize long documents more")
	}
}

func TestBM25ScoreDocument_SumsAcrossTerms(t *testing.T) {
	stats := []domain.PostingStats{
		{TermFreq: 2, DocLength: 100, DocFreq: 10, TotalDocs: 1000, AvgDocLen: 100},
		{TermFreq: 1, DocLength: 100, DocFreq: 50, TotalDocs: 1000, AvgDocLen: 100},
	}
	sum := domain.BM25ScoreDocument(stats, domain.DefaultBM25K1, domain.DefaultBM25B)
	single := domain.BM25Score(stats[0], domain.DefaultBM25K1, domain.DefaultBM25B)
	if sum <= single {
		t.Error("expected sum over multiple terms to be greater than a single score")
	}
}

func TestBM25Score_ZeroDocFreqNoNaN(t *testing.T) {
	s := domain.PostingStats{TermFreq: 1, DocLength: 10, DocFreq: 0, TotalDocs: 100, AvgDocLen: 10}
	score := domain.BM25Score(s, domain.DefaultBM25K1, domain.DefaultBM25B)
	if math.IsNaN(score) || math.IsInf(score, 0) {
		t.Error("expected finite score even with df=0")
	}
}

func TestBM25TermScores_EmptyTermsReturnsNil(t *testing.T) {
	if got := domain.BM25TermScores(nil, nil, domain.DefaultBM25K1, domain.DefaultBM25B); got != nil {
		t.Errorf("expected nil for no terms, got %+v", got)
	}
}

// TestBM25TermScores_SumsToBM25ScoreDocument verifies the breakdown is a
// genuine decomposition of BM25ScoreDocument's total, not an independent
// computation that could drift from it.
func TestBM25TermScores_SumsToBM25ScoreDocument(t *testing.T) {
	terms := []string{"cats", "dogs"}
	stats := []domain.PostingStats{
		{TermFreq: 2, DocLength: 100, DocFreq: 10, TotalDocs: 1000, AvgDocLen: 100},
		{TermFreq: 1, DocLength: 100, DocFreq: 50, TotalDocs: 1000, AvgDocLen: 100},
	}
	total := domain.BM25ScoreDocument(stats, domain.DefaultBM25K1, domain.DefaultBM25B)
	breakdown := domain.BM25TermScores(terms, stats, domain.DefaultBM25K1, domain.DefaultBM25B)
	if len(breakdown) != 2 {
		t.Fatalf("expected 2 term scores, got %+v", breakdown)
	}
	sum := breakdown[0].Score + breakdown[1].Score
	if math.Abs(sum-total) > 1e-9 {
		t.Errorf("expected breakdown to sum to BM25ScoreDocument's total %v, got %v", total, sum)
	}
}

// TestBM25TermScores_MismatchedLengthsPanics verifies the parallel-slice
// invariant is enforced rather than silently producing wrong zero-value
// entries (postingsPerTerm shorter than terms) or an index-out-of-range
// panic from inside the loop (postingsPerTerm longer than terms).
func TestBM25TermScores_MismatchedLengthsPanics(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Error("expected a panic for mismatched terms/postingsPerTerm lengths")
		}
	}()
	terms := []string{"cats", "dogs"}
	stats := []domain.PostingStats{
		{TermFreq: 2, DocLength: 100, DocFreq: 10, TotalDocs: 1000, AvgDocLen: 100},
	}
	domain.BM25TermScores(terms, stats, domain.DefaultBM25K1, domain.DefaultBM25B)
}

// TestBM25TermScores_SortedByDescendingScore verifies the strongest
// contributor leads, since the admin UI renders these bars top-to-bottom.
func TestBM25TermScores_SortedByDescendingScore(t *testing.T) {
	terms := []string{"common", "rare"}
	stats := []domain.PostingStats{
		{TermFreq: 1, DocLength: 100, DocFreq: 900, TotalDocs: 1000, AvgDocLen: 100}, // low IDF
		{TermFreq: 1, DocLength: 100, DocFreq: 2, TotalDocs: 1000, AvgDocLen: 100},   // high IDF
	}
	breakdown := domain.BM25TermScores(terms, stats, domain.DefaultBM25K1, domain.DefaultBM25B)
	if len(breakdown) != 2 || breakdown[0].Term != "rare" {
		t.Errorf("expected 'rare' (higher IDF) to lead, got %+v", breakdown)
	}
}

// A stale (too small) corpus size must never produce a negative score.
func TestBM25Score_StaleCorpusSizeDoesNotGoNegative(t *testing.T) {
	for _, total := range []int{0, 1, 5} {
		got := domain.BM25Score(domain.PostingStats{TermFreq: 1, DocLength: 10, DocFreq: 5, TotalDocs: total, AvgDocLen: 10}, 1.2, 0.75)
		if got <= 0 || math.IsNaN(got) || math.IsInf(got, 0) {
			t.Errorf("TotalDocs=%d < DocFreq=5: want a positive finite score, got %v", total, got)
		}
	}
}

// An unset average document length must not produce NaN/Inf.
func TestBM25Score_ZeroAverageLengthIsFinite(t *testing.T) {
	got := domain.BM25Score(domain.PostingStats{TermFreq: 2, DocLength: 10, DocFreq: 1, TotalDocs: 10, AvgDocLen: 0}, 1.2, 0.75)
	if got <= 0 || math.IsNaN(got) || math.IsInf(got, 0) {
		t.Errorf("want a positive finite score, got %v", got)
	}
}

package domain

import (
	"fmt"
	"math"
	"sort"
)

const (
	DefaultBM25K1 = 1.2
	DefaultBM25B  = 0.75
)

// PostingStats is the raw data returned by the SQL repository.
type PostingStats struct {
	DocID     string
	TermFreq  int
	DocLength int
	DocFreq   int
	TotalDocs int
	AvgDocLen float64
}

// BM25Score computes the relevance score for a single term/document match.
// k1 controls term-frequency saturation, b controls length normalization
// strength -- both tunable at runtime via TuningSettings.
func BM25Score(s PostingStats, k1, b float64) float64 {
	// TotalDocs comes from a periodically refreshed corpus-stats cache while
	// DocFreq is read live, so right after a bulk delete (Clear content) or a
	// burst of new documents the cached corpus can be smaller than a term's
	// document frequency. Without this floor the log argument drops below 1
	// and the score turns negative, ranking a real match below a non-match.
	totalDocs := math.Max(float64(s.TotalDocs), float64(s.DocFreq))
	idf := math.Log((totalDocs-float64(s.DocFreq)+0.5)/(float64(s.DocFreq)+0.5) + 1)
	// An unset average length would divide by zero; treat it as "average".
	lengthRatio := 1.0
	if s.AvgDocLen > 0 {
		lengthRatio = float64(s.DocLength) / s.AvgDocLen
	}
	numerator := float64(s.TermFreq) * (k1 + 1)
	denominator := float64(s.TermFreq) + k1*(1-b+b*lengthRatio)
	return idf * (numerator / denominator)
}

// BM25ScoreDocument sums BM25 over all query terms for a document.
func BM25ScoreDocument(postingsPerTerm []PostingStats, k1, b float64) float64 {
	total := 0.0
	for _, p := range postingsPerTerm {
		total += BM25Score(p, k1, b)
	}
	return total
}

// TermStat is a single term's aggregate stats across the whole corpus, used
// by the admin vocabulary diagnostics.
type TermStat struct {
	Term      string
	DocFreq   int
	TotalFreq int
}

// TermScore is one query term's BM25 contribution to a document, for the
// admin debug view showing which terms drove a result's score.
type TermScore struct {
	Term      string
	TermFreq  int
	DocFreq   int
	DocLength int
	Score     float64
}

// BM25TermScores is BM25ScoreDocument's per-term counterpart: the same total
// score split by term. terms and postingsPerTerm must be parallel slices --
// a caller breaking that invariant is a programming bug, not a recoverable
// runtime condition, so it panics immediately rather than silently
// fabricating zero-value entries or indexing out of range.
// Sorted by descending score.
func BM25TermScores(terms []string, postingsPerTerm []PostingStats, k1, b float64) []TermScore {
	if len(terms) == 0 {
		return nil
	}
	if len(terms) != len(postingsPerTerm) {
		panic(fmt.Sprintf("domain: BM25TermScores: terms and postingsPerTerm must be parallel slices, got %d terms and %d postings", len(terms), len(postingsPerTerm)))
	}
	out := make([]TermScore, len(terms))
	for i, term := range terms {
		p := postingsPerTerm[i]
		out[i] = TermScore{
			Term: term, TermFreq: p.TermFreq, DocFreq: p.DocFreq, DocLength: p.DocLength,
			Score: BM25Score(p, k1, b),
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}

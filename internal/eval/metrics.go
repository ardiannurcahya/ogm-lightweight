// Package eval provides benchmark evaluation for ogm-lightweight recall quality.
package eval

import "math"

// Metrics holds IR evaluation metrics for a set of queries.
type Metrics struct {
	Total         int
	RecallAt3     float64
	RecallAt5     float64
	RecallAt10    float64
	PrecisionAt3  float64
	PrecisionAt5  float64
	PrecisionAt10 float64
	MRR           float64
	NDCGAt10      float64
}

// EvaluateQuery computes metrics for a single query result.
func EvaluateQuery(expected map[string]bool, retrieved []string) (recall3, recall5, recall10, prec3, prec5, prec10, rr, ndcg10 float64) {
	if len(expected) == 0 {
		if len(retrieved) == 0 {
			return 1, 1, 1, 1, 1, 1, 1, 1
		}
		return 0, 0, 0, 0, 0, 0, 0, 0
	}
	rr = 0
	for i, id := range retrieved {
		if expected[id] {
			rr = 1.0 / float64(i+1)
			break
		}
	}
	relevantAt := func(k int) int {
		count := 0
		for i := 0; i < k && i < len(retrieved); i++ {
			if expected[retrieved[i]] {
				count++
			}
		}
		return count
	}
	r3 := relevantAt(3)
	r5 := relevantAt(5)
	r10 := relevantAt(10)
	total := len(expected)
	recall3 = float64(r3) / float64(total)
	recall5 = float64(r5) / float64(total)
	recall10 = float64(r10) / float64(total)
	prec3 = float64(r3) / 3.0
	prec5 = float64(r5) / 5.0
	prec10 = float64(r10) / 10.0
	ndcg10 = ndcgAt(expected, retrieved, 10)
	return
}

// QueryResult holds metrics for a single query.
type QueryResult struct {
	Question      string
	Category      int
	RecallAt3     float64
	RecallAt5     float64
	RecallAt10    float64
	PrecisionAt3  float64
	PrecisionAt5  float64
	PrecisionAt10 float64
	MRR           float64
	NDCGAt10      float64
}

// AggregateMetrics computes aggregate metrics over a set of query results.
func AggregateMetrics(results []QueryResult) Metrics {
	if len(results) == 0 {
		return Metrics{}
	}
	var m Metrics
	m.Total = len(results)
	for _, r := range results {
		m.RecallAt3 += r.RecallAt3
		m.RecallAt5 += r.RecallAt5
		m.RecallAt10 += r.RecallAt10
		m.PrecisionAt3 += r.PrecisionAt3
		m.PrecisionAt5 += r.PrecisionAt5
		m.PrecisionAt10 += r.PrecisionAt10
		m.MRR += r.MRR
		m.NDCGAt10 += r.NDCGAt10
	}
	n := float64(m.Total)
	m.RecallAt3 /= n
	m.RecallAt5 /= n
	m.RecallAt10 /= n
	m.PrecisionAt3 /= n
	m.PrecisionAt5 /= n
	m.PrecisionAt10 /= n
	m.MRR /= n
	m.NDCGAt10 /= n
	return m
}

func ndcgAt(expected map[string]bool, retrieved []string, k int) float64 {
	dcg := 0.0
	for i := 0; i < k && i < len(retrieved); i++ {
		if expected[retrieved[i]] {
			dcg += 1.0 / math.Log2(float64(i+2))
		}
	}
	ideal := 0.0
	n := len(expected)
	if n > k {
		n = k
	}
	for i := 0; i < n; i++ {
		ideal += 1.0 / math.Log2(float64(i+2))
	}
	if ideal == 0 {
		return 0
	}
	return dcg / ideal
}

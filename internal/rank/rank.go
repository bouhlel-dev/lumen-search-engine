// Package rank implements BM25F scoring, re-ranking signals and reciprocal
// rank fusion.
package rank

import (
	"math"
	"sort"
)

const (
	DefaultK1 = 1.2
	DefaultB  = 0.75
)

func IDF(n, df int64) float64 {
	if df <= 0 {
		return 0
	}
	// Clamp to a small positive value: deletes can make live N smaller than
	// posting DF, which would otherwise produce a negative IDF and drop matches.
	v := math.Log(1 + (float64(n)-float64(df)+0.5)/(float64(df)+0.5))
	if v < 1e-6 {
		return 1e-6
	}
	return v
}

func BM25(tf int, dl int, avgdl, idf, boost, k1, b float64) float64 {
	if tf <= 0 || idf == 0 {
		return 0
	}
	if avgdl <= 0 {
		avgdl = 1
	}
	norm := 1 - b + b*(float64(dl)/avgdl)
	return idf * (float64(tf) * (k1 + 1)) / (float64(tf) + k1*norm) * boost
}

// MaxBM25 is a safe upper bound for a term block with maxTF and minimum
// document length 1 (BM25 decreases with document length for b>0).
func MaxBM25(maxTF int, avgdl, idf, boost, k1, b float64) float64 {
	return BM25(maxTF, 1, avgdl, idf, boost, k1, b)
}

// Rerank applies recency and popularity signals to a base score. The weights
// are exposed per request via RerankWeights.
type RerankWeights struct {
	Recency    float64
	Popularity float64
	HalfLife   float64 // seconds
}

func (w RerankWeights) Apply(base float64, timestamp int64, popularity float64, now int64) float64 {
	out := base
	if w.Recency != 0 && timestamp > 0 && w.HalfLife > 0 {
		age := float64(now - timestamp)
		if age < 0 {
			age = 0
		}
		out += w.Recency * base * math.Exp(-age/w.HalfLife)
	}
	if w.Popularity != 0 {
		out += w.Popularity * math.Log1p(math.Max(0, popularity))
	}
	return out
}

// RRF fuses ranked lists (already ordered) using reciprocal rank fusion.
func RRF(lists [][]string, k float64) []string {
	if k <= 0 {
		k = 60
	}
	scores := map[string]float64{}
	for _, list := range lists {
		for i, id := range list {
			scores[id] += 1.0 / (k + float64(i+1))
		}
	}
	out := make([]string, 0, len(scores))
	for id := range scores {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool {
		if scores[out[i]] == scores[out[j]] {
			return out[i] < out[j]
		}
		return scores[out[i]] > scores[out[j]]
	})
	return out
}

func RRFScore(rank int, k float64) float64 {
	if k <= 0 {
		k = 60
	}
	return 1.0 / (k + float64(rank))
}

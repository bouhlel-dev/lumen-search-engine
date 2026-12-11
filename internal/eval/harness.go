// Package eval runs the Lumen relevance harness: nDCG@10 and recall@100 per
// language (EN/FR/JA) and mode (bm25/vector/hybrid), gated against a baseline.
package eval

import (
	"fmt"
	"math"
	"path/filepath"

	"github.com/lumen-search/lumen/internal/core"
	"github.com/lumen-search/lumen/internal/index"
	"github.com/lumen-search/lumen/internal/query"
)

// Metric is the measured relevance for one (language, mode) pair.
type Metric struct {
	Lang       string
	Mode       string
	NDCG10     float64
	Recall100  float64
	NRelevant  int
	Retrieved  []string
}

// Run builds a fixture shard from Docs, runs every judgment query, and returns
// the per-(language, mode) metrics.
func Run(dir string) ([]Metric, error) {
	schema := core.DefaultSchema(8)
	s, err := index.Open(filepath.Join(dir, "eval-shard"), schema, 0)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	s.AutoRefreshDocs = -1 // manual refresh

	for _, d := range Docs {
		doc := core.Document{
			ID:      d.ID,
			Lang:    d.Lang,
			Popularity: d.Pop,
			Vector:  d.Vector,
			Fields: map[string]any{
				"title":    d.Title,
				"body":     d.Body,
				"lang":     d.Lang,
				"category": d.Category,
				"popularity": d.Pop,
				"url":      "",
			},
		}
		if _, err := s.Add(doc); err != nil {
			return nil, err
		}
	}
	if err := s.Refresh(); err != nil {
		return nil, err
	}

	var metrics []Metric
	for _, q := range Queries {
		p := query.Params{Size: 100}
		switch q.Mode {
		case "bm25":
			p.Query = query.Query{Kind: "match", Field: "body", Text: q.Text}
			p.Mode = "bm25"
		case "vector":
			p.Mode = "vector"
			p.Vector = q.Vector
		case "hybrid":
			p.Query = query.Query{Kind: "match", Field: "body", Text: q.Text}
			p.Mode = "hybrid"
			p.Vector = q.Vector
		default:
			return nil, fmt.Errorf("unknown mode %q", q.Mode)
		}
		resp, err := s.Search(p)
		if err != nil {
			return nil, err
		}
		ids := hitIDs(resp)
		metrics = append(metrics, Metric{
			Lang:       q.Lang,
			Mode:       q.Mode,
			NDCG10:     ndcg10(q.Relevant, ids),
			Recall100:  recall100(q.Relevant, ids),
			NRelevant:  len(q.Relevant),
			Retrieved:  ids,
		})
	}
	return metrics, nil
}

func hitIDs(resp *core.SearchResponse) []string {
	ids := make([]string, 0, len(resp.Hits))
	for _, h := range resp.Hits {
		ids = append(ids, h.ID)
	}
	return ids
}

func ndcg10(relevant map[string]bool, ids []string) float64 {
	dcg := 0.0
	for i := 0; i < 10 && i < len(ids); i++ {
		if relevant[ids[i]] {
			dcg += 1.0 / math.Log2(float64(i + 2))
		}
	}
	n := len(relevant)
	if n > 10 {
		n = 10
	}
	idcg := 0.0
	for i := 0; i < n; i++ {
		idcg += 1.0 / math.Log2(float64(i + 2))
	}
	if idcg == 0 {
		return 1.0
	}
	return dcg / idcg
}

func recall100(relevant map[string]bool, ids []string) float64 {
	found := 0
	limit := 100
	if limit > len(ids) {
		limit = len(ids)
	}
	for i := 0; i < limit; i++ {
		if relevant[ids[i]] {
			found++
		}
	}
	if len(relevant) == 0 {
		return 1.0
	}
	return float64(found) / float64(len(relevant))
}

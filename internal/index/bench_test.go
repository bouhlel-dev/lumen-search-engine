package index

import (
	"fmt"
	"math"
	"path/filepath"
	"testing"

	"github.com/lumen-search/lumen/internal/core"
	"github.com/lumen-search/lumen/internal/query"
)

func openBenchShard(b *testing.B) *Shard {
	b.Helper()
	dir := filepath.Join(b.TempDir(), "shard-bench")
	s, err := Open(dir, core.DefaultSchema(8), 0)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = s.Close() })
	s.AutoRefreshDocs = -1
	return s
}

func corpusDoc(i int) core.Document {
	return core.Document{
		ID:   fmt.Sprintf("d%d", i),
		Lang: "en",
		Fields: map[string]any{
			"title":      fmt.Sprintf("document %d about distributed search", i),
			"body":       "alpha beta gamma delta epsilon retrieval ranking shard segment vector",
			"lang":       "en",
			"category":   []string{"engineering", "linguistics", "ml"}[i%3],
			"timestamp":  int64(1700000000 + i),
			"popularity": float64(i % 100),
		},
	}
}

func BenchmarkShardAdd(b *testing.B) {
	s := openBenchShard(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.Add(corpusDoc(i)); err != nil {
			b.Fatal(err)
		}
	}
}

func buildBenchCorpus(b *testing.B, n int) *Shard {
	b.Helper()
	s := openBenchShard(b)
	for i := 0; i < n; i++ {
		doc := corpusDoc(i)
		// Deterministic 8-dim vector: a sparse one-hot plus noise.
		vec := make([]float32, 8)
		vec[i%8] = 1
		vec[(i+3)%8] = 0.5
		var norm float64
		for _, x := range vec {
			norm += float64(x) * float64(x)
		}
		norm = math.Sqrt(norm)
		for j := range vec {
			vec[j] = float32(float64(vec[j]) / norm)
		}
		doc.Vector = vec
		if _, err := s.Add(doc); err != nil {
			b.Fatal(err)
		}
	}
	if err := s.Refresh(); err != nil {
		b.Fatal(err)
	}
	return s
}

func BenchmarkShardSearchBM25(b *testing.B) {
	s := buildBenchCorpus(b, 2000)
	p := query.Params{Query: query.Query{Kind: "match", Field: "body", Text: "alpha retrieval"}, Size: 10}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.Search(p); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkShardSearchVector(b *testing.B) {
	s := buildBenchCorpus(b, 2000)
	vec := make([]float32, 8)
	vec[2] = 1
	p := query.Params{Query: query.Query{Kind: "match_all"}, Size: 10, Mode: "vector", Vector: vec}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.Search(p); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkShardSearchHybrid(b *testing.B) {
	s := buildBenchCorpus(b, 2000)
	vec := make([]float32, 8)
	vec[2] = 1
	p := query.Params{Query: query.Query{Kind: "match", Field: "body", Text: "alpha retrieval"}, Size: 10, Mode: "hybrid", Vector: vec}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.Search(p); err != nil {
			b.Fatal(err)
		}
	}
}

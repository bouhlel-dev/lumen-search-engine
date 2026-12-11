package index

import (
	"fmt"
	"math"
	"math/rand"
	"path/filepath"
	"sort"
	"testing"

	"github.com/lumen-search/lumen/internal/core"
	"github.com/lumen-search/lumen/internal/segment"
)

func TestShardVectorHNSWRecall(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shard-v")
	s, err := Open(dir, testSchema(), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.AutoRefreshDocs = -1
	rng := rand.New(rand.NewSource(42))
	const n = 300
	const dim = 4
	for i := 0; i < n; i++ {
		v := make([]float32, dim)
		for j := range v {
			v[j] = rng.Float32()*2 - 1
		}
		// normalize
		var sum float64
		for _, x := range v {
			sum += float64(x) * float64(x)
		}
		norm := float32(1.0 / math.Sqrt(sum))
		for j := range v {
			v[j] *= norm
		}
		_, err := s.Add(core.Document{ID: fmt.Sprintf("d%d", i), Lang: "en", Fields: map[string]any{"title": "v", "body": "v", "lang": "en", "category": "x"}, Vector: v})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Refresh(); err != nil {
		t.Fatal(err)
	}

	q := make([]float32, dim)
	for j := range q {
		q[j] = rng.Float32()*2 - 1
	}
	var sum float64
	for _, x := range q {
		sum += float64(x) * float64(x)
	}
	norm := float32(1.0 / math.Sqrt(sum))
	for j := range q {
		q[j] *= norm
	}

	// brute force
	type cand struct {
		id    uint64
		score float64
	}
	var brute []cand
	for _, seg := range s.Segments() {
		_ = seg
	}
	// access segments via SearchVectorHNSW builds index; for brute force use segment vectors directly.
	s.mu.RLock()
	segs := append([]*segment.Segment(nil), s.segments...)
	s.mu.RUnlock()
	for _, seg := range segs {
		for _, id := range seg.DocIDs() {
			if !seg.Live(id) {
				continue
			}
			vec := seg.Vector(id)
			if len(vec) == 0 {
				continue
			}
			brute = append(brute, cand{id: id, score: cosineTest(q, vec)})
		}
	}
	sort.Slice(brute, func(i, j int) bool { return brute[i].score > brute[j].score })
	if len(brute) > 10 {
		brute = brute[:10]
	}

	got := s.SearchVectorHNSW(q, 10)
	if len(got) == 0 {
		t.Fatal("no hnsw results")
	}
	// Recall@10: intersection / 10
	set := map[uint64]bool{}
	for _, g := range got {
		set[g.ID] = true
	}
	hit := 0
	for _, b := range brute {
		if set[b.id] {
			hit++
		}
	}
	recall := float64(hit) / float64(len(brute))
	t.Logf("recall@10=%.2f (%d/%d)", recall, hit, len(brute))
	if recall < 0.5 {
		t.Fatalf("recall too low: %.2f", recall)
	}
}

func cosineTest(a, b []float32) float64 {
	var dot, na, nb float64
	for i := range a {
		x, y := float64(a[i]), float64(b[i])
		dot += x * y
		na += x * x
		nb += y * y
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}



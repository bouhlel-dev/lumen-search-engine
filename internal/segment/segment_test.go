package segment

import (
	"fmt"
	"math/rand"
	"path/filepath"
	"testing"

	"github.com/lumen-search/lumen/internal/core"
)

func testSchema() core.Schema {
	s := core.DefaultSchema(8)
	for i := range s.Fields {
		if s.Fields[i].Name == "embedding" {
			s.Fields[i].DocValues = boolPtr(true)
		}
	}
	return s
}

func boolPtr(b bool) *bool { return &b }

func buildTestSegment(t *testing.T, n int) *Segment {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "seg_1")
	docs := make([]InputDoc, n)
	rng := rand.New(rand.NewSource(42))
	langs := []string{"en", "fr", "ja"}
	texts := map[string][]string{
		"en": {"the quick brown fox jumps over the lazy dog", "distributed search engine with shards and replicas", "information retrieval ranking with bm25"},
		"fr": {"le renard brun rapide saute par-dessus le chien paresseux", "moteur de recherche distribué avec des fragments", "classement de l'information avec bm25"},
		"ja": {"東京で検索エンジンを研究しています", "分散システムとレプリカの障害対応", "日本語の形態素解析とランキング"},
	}
	for i := 0; i < n; i++ {
		lang := langs[i%3]
		vec := make([]float32, 8)
		for j := range vec {
			vec[j] = rng.Float32()
		}
		docs[i] = InputDoc{
			ID:         uint64(i + 1),
			ExternalID: fmt.Sprintf("doc-%d", i+1),
			Lang:       lang,
			Timestamp:  int64(1700000000 + i),
			Popularity: float64(i % 100),
			Fields: map[string]any{
				"title":      fmt.Sprintf("%s document %d", lang, i),
				"body":       fmt.Sprintf("%s %s", texts[lang][i%3], texts[lang][(i+1)%3]),
				"url":        fmt.Sprintf("https://example.org/%d", i),
				"lang":       lang,
				"category":   []any{"science", "culture", "tech"}[i%3],
				"timestamp":  int64(1700000000 + i),
				"popularity": float64(i % 100),
			},
			Vector: vec,
		}
	}
	seg, err := Build(dir, testSchema(), docs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { seg.Close() })
	return seg
}

func TestSegmentRoundTrip(t *testing.T) {
	seg := buildTestSegment(t, 300)
	if err := seg.Validate(); err != nil {
		t.Fatal(err)
	}
	if seg.NumDocs() != 300 || seg.LiveDocs() != 300 {
		t.Fatalf("docs=%d live=%d", seg.NumDocs(), seg.LiveDocs())
	}
	sd, err := seg.Stored(42)
	if err != nil {
		t.Fatal(err)
	}
	if sd.ID != "doc-42" || sd.Lang != "ja" {
		t.Fatalf("stored=%+v", sd)
	}
	if got := sd.Fields["category"]; got != "tech" {
		t.Fatalf("category=%v", got)
	}
	v, ok := seg.NumericValue("popularity", 42)
	if !ok || v != 41 {
		t.Fatalf("popularity=%v %v", v, ok)
	}
	if vec := seg.Vector(42); len(vec) != 8 {
		t.Fatalf("vector len=%d", len(vec))
	}
}

func TestPostingsIteration(t *testing.T) {
	seg := buildTestSegment(t, 300)
	p, ok := seg.Lookup("body", "search")
	if !ok {
		// English body terms are stemmed; "search" may only appear as "search".
		t.Fatalf("missing term; terms=%v", seg.Terms("body", "sea", 10))
	}
	var ids []uint64
	for p.Next() {
		ids = append(ids, p.DocID())
		if p.TF() == 0 || p.DL() == 0 {
			t.Fatalf("bad tf/dl at %d", p.DocID())
		}
	}
	if len(ids) == 0 {
		t.Fatal("no docs")
	}
	for i := 1; i < len(ids); i++ {
		if ids[i] <= ids[i-1] {
			t.Fatalf("not sorted: %v", ids)
		}
	}
	// Advance to the middle document and verify.
	mid := ids[len(ids)/2]
	q, _ := seg.Lookup("body", "search")
	for q.Advance(mid) {
		if q.DocID() >= mid {
			break
		}
	}
	if q.DocID() != mid {
		t.Fatalf("advance got %d want %d", q.DocID(), mid)
	}
}

func TestTermsPrefixAndFacets(t *testing.T) {
	seg := buildTestSegment(t, 300)
	terms := seg.Terms("body", "dis", 10)
	if len(terms) == 0 {
		t.Fatalf("no prefix terms: %v", seg.AllTerms("body")[:5])
	}
	for _, e := range terms {
		if len(e.Term) < 3 || e.Term[:3] != "dis" {
			t.Fatalf("bad prefix term %q", e.Term)
		}
	}
	facets := seg.FacetPostings("category")
	if len(facets["science"]) == 0 || len(facets["tech"]) == 0 {
		t.Fatalf("facets=%v", facets)
	}
}

func TestDeletedDocsHonoured(t *testing.T) {
	seg := buildTestSegment(t, 50)
	del := map[uint64]bool{5: true, 10: true}
	if err := seg.WriteDeletes(seg.Dir, del); err != nil {
		t.Fatal(err)
	}
	seg.Close()
	seg2, err := Open(seg.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer seg2.Close()
	if seg2.LiveDocs() != 48 {
		t.Fatalf("live=%d", seg2.LiveDocs())
	}
	if seg2.Live(5) || !seg2.Live(6) {
		t.Fatal("delete state wrong")
	}
}

func TestMergePreservesDocs(t *testing.T) {
	a := buildTestSegment(t, 40)
	// copy segment dirs to a scratch area and build a second segment
	dirB := filepath.Join(t.TempDir(), "seg_2")
	var docsB []InputDoc
	for i := 100; i < 140; i++ {
		docsB = append(docsB, InputDoc{ID: uint64(i), ExternalID: fmt.Sprintf("doc-%d", i), Lang: "en", Fields: map[string]any{"title": "merge test", "body": "alpha beta gamma", "category": "test", "lang": "en"}, Vector: make([]float32, 8)})
	}
	b, err := Build(dirB, testSchema(), docsB)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ia, _ := a.InputDocs()
	ib, _ := b.InputDocs()
	merged, err := Build(filepath.Join(t.TempDir(), "seg_m"), testSchema(), append(ia, ib...))
	if err != nil {
		t.Fatal(err)
	}
	defer merged.Close()
	want := a.LiveDocs() + b.LiveDocs()
	if merged.NumDocs() != want {
		t.Fatalf("merged docs=%d want %d", merged.NumDocs(), want)
	}
	for _, id := range []uint64{1, 20, 40, 100, 139} {
		sm, err := merged.Stored(id)
		if err != nil {
			t.Fatal(err)
		}
		if id <= 40 {
			sa, err := a.Stored(id)
			if err != nil {
				t.Fatal(err)
			}
			if sa.ID != sm.ID {
				t.Fatalf("doc %d id mismatch %s %s", id, sa.ID, sm.ID)
			}
		}
	}
}

func FuzzBitPack(f *testing.F) {
	f.Add(uint64(0), 1)
	f.Add(uint64(255), 8)
	f.Fuzz(func(t *testing.T, seed uint64, width int) {
		if width < 1 || width > 64 {
			t.Skip()
		}
		rng := rand.New(rand.NewSource(int64(seed)))
		n := 1 + int(seed%200)
		vals := make([]uint64, n)
		mask := uint64(1)<<width - 1
		for i := range vals {
			vals[i] = rng.Uint64() & mask
		}
		packed := packU64(vals, width)
		got := unpackU64(packed, n, width)
		for i := range vals {
			if got[i] != vals[i] {
				t.Fatalf("mismatch at %d width=%d", i, width)
			}
		}
	})
}

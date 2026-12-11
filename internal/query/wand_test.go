package query

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/lumen-search/lumen/internal/core"
	"github.com/lumen-search/lumen/internal/segment"
)

func TestWANDTopKMatchesFullScan(t *testing.T) {
	schema := core.DefaultSchema(4)
	var docs []segment.InputDoc
	for i := 1; i <= 200; i++ {
		body := "common"
		if i%2 == 0 {
			body += " alpha"
		}
		if i%3 == 0 {
			body += " beta"
		}
		if i%5 == 0 {
			body += " gamma"
		}
		docs = append(docs, segment.InputDoc{
			ID: uint64(i), ExternalID: fmt.Sprintf("d%d", i), Lang: "en", Timestamp: int64(i), Popularity: float64(i),
			Fields: map[string]any{"title": fmt.Sprintf("doc %d", i), "body": body, "lang": "en", "category": "c", "timestamp": int64(i), "popularity": float64(i)},
		})
	}
	dir := filepath.Join(t.TempDir(), "seg")
	seg, err := segment.Build(dir, schema, docs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { seg.Close() })
	e := New(schema)

	// WAND path (no facets/sort)
	wand := mustSearch(t, e, []*segment.Segment{seg}, Params{Query: Query{Kind: "match", Field: "body", Text: "alpha beta gamma"}, Size: 5})
	// Full-scan path (facets forces non-WAND)
	full := mustSearch(t, e, []*segment.Segment{seg}, Params{Query: Query{Kind: "match", Field: "body", Text: "alpha beta gamma"}, Size: 5, Facets: []string{"category"}})

	if len(wand.Hits) == 0 || len(full.Hits) == 0 {
		t.Fatalf("wand=%d full=%d", len(wand.Hits), len(full.Hits))
	}
	// Same top IDs in same order.
	for i := 0; i < len(wand.Hits) && i < len(full.Hits); i++ {
		if wand.Hits[i].ID != full.Hits[i].ID {
			t.Fatalf("rank %d: wand=%s full=%s (wand=%v full=%v)", i, wand.Hits[i].ID, full.Hits[i].ID, ids(wand), ids(full))
		}
	}
}

func TestFilterCache(t *testing.T) {
	segs := testSegments(t)
	e := New(core.DefaultSchema(4))
	q := Params{Query: Query{Kind: "match", Field: "body", Text: "alpha"}, Filters: []Query{{Kind: "term", Field: "category", Value: "science"}}, Size: 10}
	r1 := mustSearch(t, e, segs, q)
	r2 := mustSearch(t, e, segs, q)
	if fmt.Sprint(ids(r1)) != fmt.Sprint(ids(r2)) {
		t.Fatalf("cached mismatch: %v vs %v", ids(r1), ids(r2))
	}
	if e.FilterCache.Len() == 0 {
		t.Fatal("expected filter cache to be populated")
	}
}

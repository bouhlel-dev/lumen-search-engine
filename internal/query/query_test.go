package query

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/lumen-search/lumen/internal/core"
	"github.com/lumen-search/lumen/internal/segment"
)

func testSegments(t *testing.T) []*segment.Segment {
	t.Helper()
	schema := core.DefaultSchema(4)
	docs := []segment.InputDoc{
		{
			ID: 1, ExternalID: "doc-1", Lang: "en", Timestamp: 1000, Popularity: 10,
			Fields: map[string]any{
				"title": "first record", "body": "alpha bravo delta", "url": "https://e/1",
				"lang": "en", "category": "science", "timestamp": int64(1000), "popularity": 10.0,
			},
			Vector: []float32{1, 0, 0, 0},
		},
		{
			ID: 2, ExternalID: "doc-2", Lang: "en", Timestamp: 2000, Popularity: 90,
			Fields: map[string]any{
				"title": "second record", "body": "alpha echo foxtrot", "url": "https://e/2",
				"lang": "en", "category": "tech", "timestamp": int64(2000), "popularity": 90.0,
			},
			Vector: []float32{0, 1, 0, 0},
		},
		{
			ID: 3, ExternalID: "doc-3", Lang: "en", Timestamp: 3000, Popularity: 50,
			Fields: map[string]any{
				"title": "third record", "body": "bravo echo delta", "url": "https://e/3",
				"lang": "en", "category": "science", "timestamp": int64(3000), "popularity": 50.0,
			},
			Vector: []float32{0, 0, 1, 0},
		},
		{
			ID: 4, ExternalID: "doc-4", Lang: "en", Timestamp: 4000, Popularity: 20,
			Fields: map[string]any{
				"title": "fourth record", "body": "gamma only", "url": "https://e/4",
				"lang": "en", "category": "culture", "timestamp": int64(4000), "popularity": 20.0,
			},
			Vector: []float32{0, 0, 0, 1},
		},
	}
	dir := filepath.Join(t.TempDir(), "seg_1")
	seg, err := segment.Build(dir, schema, docs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { seg.Close() })
	return []*segment.Segment{seg}
}

func mustSearch(t *testing.T, e *Engine, segs []*segment.Segment, p Params) *core.SearchResponse {
	t.Helper()
	got, err := e.Search(segs, p)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func ids(resp *core.SearchResponse) []string {
	out := make([]string, len(resp.Hits))
	for i, h := range resp.Hits {
		out[i] = h.ID
	}
	return out
}

func TestMatchDoesNotSkipFirstDoc(t *testing.T) {
	segs := testSegments(t)
	e := New(core.DefaultSchema(4))
	resp := mustSearch(t, e, segs, Params{Query: Query{Kind: "match", Field: "body", Text: "alpha"}, Size: 10})
	got := fmt.Sprint(ids(resp))
	if got != "[doc-1 doc-2]" {
		t.Fatalf("hits=%s want [doc-1 doc-2]", got)
	}
}

func TestTermKeywordAndRange(t *testing.T) {
	segs := testSegments(t)
	e := New(core.DefaultSchema(4))
	resp := mustSearch(t, e, segs, Params{Query: Query{Kind: "term", Field: "category", Value: "science"}, Size: 10})
	if got := fmt.Sprint(ids(resp)); got != "[doc-3 doc-1]" && got != "[doc-1 doc-3]" {
		t.Fatalf("science hits=%s", got)
	}
	lo, hi := 30.0, 100.0
	resp = mustSearch(t, e, segs, Params{Query: Query{Kind: "range", Field: "popularity", Range: Range{Gte: &lo, Lte: &hi}}, Size: 10})
	got := fmt.Sprint(ids(resp))
	if got != "[doc-2 doc-3]" {
		t.Fatalf("range hits=%s", got)
	}
}

func TestPhraseAndBool(t *testing.T) {
	segs := testSegments(t)
	e := New(core.DefaultSchema(4))
	// "alpha bravo" only appears in doc-1.
	resp := mustSearch(t, e, segs, Params{Query: Query{Kind: "phrase", Field: "body", Text: "alpha bravo"}, Size: 10})
	if got := fmt.Sprint(ids(resp)); got != "[doc-1]" {
		t.Fatalf("phrase hits=%s", got)
	}
	// must body:alpha, must_not body:echo, filter category:science
	q := Query{Kind: "bool",
		Must:    []Query{{Kind: "match", Field: "body", Text: "alpha"}, {Kind: "match", Field: "body", Text: "delta"}},
		Filter:  []Query{{Kind: "term", Field: "category", Value: "science"}},
		MustNot: []Query{{Kind: "term", Field: "category", Value: "tech"}},
	}
	resp = mustSearch(t, e, segs, Params{Query: q, Size: 10})
	if got := fmt.Sprint(ids(resp)); got != "[doc-1]" {
		t.Fatalf("bool hits=%s", got)
	}
}

func TestFacetsSortHighlight(t *testing.T) {
	segs := testSegments(t)
	e := New(core.DefaultSchema(4))
	resp := mustSearch(t, e, segs, Params{
		Query:  Query{Kind: "match", Field: "body", Text: "alpha bravo"},
		Size:   10,
		Facets: []string{"category"},
		Sort:   []SortSpec{{Field: "popularity", Desc: true}},
	})
	if got := fmt.Sprint(ids(resp)); got != "[doc-2 doc-3 doc-1]" {
		t.Fatalf("sorted hits=%s", got)
	}
	if len(resp.Facets) != 1 {
		t.Fatalf("facets=%+v", resp.Facets)
	}
	found := false
	for _, b := range resp.Facets[0].Buckets {
		if b.Key == "science" && b.Count == 2 {
			found = true
		}
	}
	if !found {
		t.Fatalf("science bucket missing: %+v", resp.Facets[0].Buckets)
	}
	resp = mustSearch(t, e, segs, Params{
		Query:     Query{Kind: "match", Field: "body", Text: "alpha"},
		Size:      10,
		Highlight: true,
	})
	if resp.Hits[0].Highlight["body"] == "" {
		t.Fatalf("missing highlight: %+v", resp.Hits[0])
	}
}

func TestVectorAndHybrid(t *testing.T) {
	segs := testSegments(t)
	e := New(core.DefaultSchema(4))
	resp := mustSearch(t, e, segs, Params{
		Query:  Query{Kind: "match_all"},
		Mode:   "vector",
		Vector: []float32{1, 0, 0, 0},
		Size:   2,
	})
	if got := fmt.Sprint(ids(resp)); got != "[doc-1 doc-2]" {
		t.Fatalf("vector hits=%s", got)
	}
	resp = mustSearch(t, e, segs, Params{
		Query:  Query{Kind: "match", Field: "body", Text: "bravo"},
		Mode:   "hybrid",
		Vector: []float32{1, 0, 0, 0},
		Size:   4,
	})
	if len(resp.Hits) == 0 {
		t.Fatal("hybrid returned no hits")
	}
	if resp.Hits[0].ID != "doc-1" {
		t.Fatalf("hybrid top=%s want doc-1", resp.Hits[0].ID)
	}
}

func TestSuggestOnTypo(t *testing.T) {
	segs := testSegments(t)
	e := New(core.DefaultSchema(4))
	resp := mustSearch(t, e, segs, Params{Query: Query{Kind: "match", Field: "body", Text: "alpah"}, Size: 5})
	found := false
	for _, s := range resp.Suggestions {
		if s.Text == "alpha" {
			found = true
		}
	}
	if !found {
		t.Fatalf("suggestions=%+v", resp.Suggestions)
	}
}

func TestParser(t *testing.T) {
	q := ParseString(`+title:alpha -category:tech "bravo delta" beta~1`)
	if q.Kind != "bool" {
		t.Fatalf("kind=%s", q.Kind)
	}
	if len(q.Must) != 1 || len(q.MustNot) != 1 || len(q.Should) != 2 {
		t.Fatalf("must=%d mustnot=%d should=%d", len(q.Must), len(q.MustNot), len(q.Should))
	}
}

package index

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/lumen-search/lumen/internal/core"
	"github.com/lumen-search/lumen/internal/query"
)

func testSchema() core.Schema { return core.DefaultSchema(4) }

func openTestShard(t *testing.T) *Shard {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "shard-0")
	s, err := Open(dir, testSchema(), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func mustAdd(t *testing.T, s *Shard, id, title, body, lang, category string, pop float64) {
	t.Helper()
	_, err := s.Add(core.Document{
		ID: id, Lang: lang, Popularity: pop,
		Fields: map[string]any{
			"title": title, "body": body, "lang": lang, "category": category, "popularity": pop,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
}

func searchIDs(t *testing.T, s *Shard, q query.Query) []string {
	t.Helper()
	resp, err := s.Search(query.Params{Query: q, Size: 20})
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(resp.Hits))
	for _, h := range resp.Hits {
		out = append(out, h.ID)
	}
	return out
}

func TestShardAddSearchRefresh(t *testing.T) {
	s := openTestShard(t)
	s.AutoRefreshDocs = -1 // manual
	mustAdd(t, s, "d1", "Hello", "alpha beta", "en", "science", 10)
	mustAdd(t, s, "d2", "World", "alpha gamma", "en", "tech", 20)

	// Not visible before refresh.
	if got := searchIDs(t, s, query.Query{Kind: "match", Field: "body", Text: "alpha"}); len(got) != 0 {
		t.Fatalf("expected no hits before refresh, got %v", got)
	}
	if err := s.Refresh(); err != nil {
		t.Fatal(err)
	}
	got := searchIDs(t, s, query.Query{Kind: "match", Field: "body", Text: "alpha"})
	if len(got) != 2 {
		t.Fatalf("got %v", got)
	}
}

func TestShardDeleteAndUpsert(t *testing.T) {
	s := openTestShard(t)
	mustAdd(t, s, "d1", "Doc1", "alpha", "en", "science", 1)
	mustAdd(t, s, "d2", "Doc2", "alpha", "en", "science", 2)
	if err := s.Refresh(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Delete("d1"); err != nil {
		t.Fatal(err)
	}
	if err := s.Refresh(); err != nil {
		t.Fatal(err)
	}
	got := searchIDs(t, s, query.Query{Kind: "match", Field: "body", Text: "alpha"})
	if len(got) != 1 || got[0] != "d2" {
		t.Fatalf("after delete got %v", got)
	}

	// Upsert d2 with different content.
	mustAdd(t, s, "d2", "Doc2", "beta", "en", "science", 3)
	if err := s.Refresh(); err != nil {
		t.Fatal(err)
	}
	got = searchIDs(t, s, query.Query{Kind: "match", Field: "body", Text: "alpha"})
	if len(got) != 0 {
		t.Fatalf("old term should be gone, got %v", got)
	}
	got = searchIDs(t, s, query.Query{Kind: "match", Field: "body", Text: "beta"})
	if len(got) != 1 || got[0] != "d2" {
		t.Fatalf("upserted doc not found, got %v", got)
	}
}

func TestShardCommitAndReopen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shard-0")
	schema := testSchema()
	s, err := Open(dir, schema, 1)
	if err != nil {
		t.Fatal(err)
	}
	s.AutoRefreshDocs = -1
	mustAdd(t, s, "d1", "One", "alpha", "en", "science", 1)
	mustAdd(t, s, "d2", "Two", "beta", "en", "tech", 2)
	if err := s.Commit(); err != nil {
		t.Fatal(err)
	}
	// Add another doc but do not commit (translog should replay it).
	mustAdd(t, s, "d3", "Three", "gamma", "en", "science", 3)
	seqBefore := s.Seq()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s2, err := Open(dir, schema, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if s2.Seq() != seqBefore {
		t.Fatalf("seq=%d want %d", s2.Seq(), seqBefore)
	}
	for _, tc := range []struct {
		term string
		want string
	}{
		{"alpha", "d1"},
		{"beta", "d2"},
		{"gamma", "d3"},
	} {
		got := searchIDs(t, s2, query.Query{Kind: "match", Field: "body", Text: tc.term})
		if len(got) != 1 || got[0] != tc.want {
			t.Fatalf("term %s got %v", tc.term, got)
		}
	}
}

func TestShardReopenAfterDelete(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shard-0")
	schema := testSchema()
	s, err := Open(dir, schema, 2)
	if err != nil {
		t.Fatal(err)
	}
	mustAdd(t, s, "d1", "One", "alpha", "en", "science", 1)
	mustAdd(t, s, "d2", "Two", "alpha", "en", "science", 2)
	if err := s.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Delete("d1"); err != nil {
		t.Fatal(err)
	}
	if err := s.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s2, err := Open(dir, schema, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	got := searchIDs(t, s2, query.Query{Kind: "match", Field: "body", Text: "alpha"})
	if len(got) != 1 || got[0] != "d2" {
		t.Fatalf("got %v", got)
	}
	if _, ok := s2.Get("d1"); ok {
		t.Fatalf("deleted doc should not be gettable")
	}
}

func TestShardMergePreservesDocs(t *testing.T) {
	s := openTestShard(t)
	s.AutoRefreshDocs = 1 // every add becomes its own segment
	for i := 0; i < 20; i++ {
		mustAdd(t, s, fmt.Sprintf("d%d", i), "Doc", fmt.Sprintf("term%d common", i), "en", "science", float64(i))
	}
	if err := s.Refresh(); err != nil {
		t.Fatal(err)
	}
	if len(s.Segments()) < 2 {
		t.Fatalf("expected multiple segments, got %d", len(s.Segments()))
	}
	before := searchIDs(t, s, query.Query{Kind: "match", Field: "body", Text: "common"})
	if len(before) != 20 {
		t.Fatalf("before merge got %d hits", len(before))
	}
	if err := s.ForceMerge(); err != nil {
		t.Fatal(err)
	}
	if len(s.Segments()) != 1 {
		t.Fatalf("expected 1 segment after merge, got %v", s.Segments())
	}
	after := searchIDs(t, s, query.Query{Kind: "match", Field: "body", Text: "common"})
	if len(after) != 20 {
		t.Fatalf("after merge got %d hits", len(after))
	}
	// Spot check a specific doc.
	got := searchIDs(t, s, query.Query{Kind: "match", Field: "body", Text: "term7"})
	if len(got) != 1 || got[0] != "d7" {
		t.Fatalf("term7 got %v", got)
	}
}

func TestShardStatsAndGet(t *testing.T) {
	s := openTestShard(t)
	mustAdd(t, s, "d1", "One", "alpha", "en", "science", 1)
	if err := s.Refresh(); err != nil {
		t.Fatal(err)
	}
	st := s.Stats()
	if st.Docs != 1 || st.Segments != 1 {
		t.Fatalf("stats=%+v", st)
	}
	d, ok := s.Get("d1")
	if !ok || d.ID != "d1" {
		t.Fatalf("get=%+v ok=%v", d, ok)
	}
}

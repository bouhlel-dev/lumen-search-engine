package index

import (
	"path/filepath"
	"testing"

	"github.com/lumen-search/lumen/internal/core"
)

func TestShardVectorHNSW(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shard-v")
	s, err := Open(dir, testSchema(), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.AutoRefreshDocs = -1
	for i := 0; i < 10; i++ {
		vec := []float32{0, 0, 0, 0}
		vec[i%4] = 1
		_, err := s.Add(core.Document{ID: string(rune('a' + i)), Lang: "en", Fields: map[string]any{"title": "v", "body": "v", "lang": "en", "category": "x"}, Vector: vec})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Refresh(); err != nil {
		t.Fatal(err)
	}
	got := s.SearchVectorHNSW([]float32{1, 0, 0, 0}, 3)
	if len(got) == 0 {
		t.Fatal("no results")
	}
	// top result should have score ~1.0
	if got[0].Score < 0.99 {
		t.Fatalf("top=%+v", got[0])
	}
}

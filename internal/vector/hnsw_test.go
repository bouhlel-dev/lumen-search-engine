package vector

import (
	"math/rand"
	"path/filepath"
	"testing"
)

func TestHNSWBasic(t *testing.T) {
	h := New()
	h.Add(1, []float32{1, 0, 0, 0})
	h.Add(2, []float32{0.9, 0.1, 0, 0})
	h.Add(3, []float32{0, 1, 0, 0})
	h.Add(4, []float32{0, 0, 1, 0})

	got := h.Search([]float32{1, 0, 0, 0}, 2)
	if len(got) < 2 {
		t.Fatalf("got=%v", got)
	}
	if got[0].ID != 1 {
		t.Fatalf("top=%v", got)
	}
	// second should be id 2
	found2 := false
	for _, c := range got {
		if c.ID == 2 {
			found2 = true
		}
	}
	if !found2 {
		t.Fatalf("expected id 2 in %v", got)
	}
}

func TestHNSWSaveLoad(t *testing.T) {
	h := New()
	rng := rand.New(rand.NewSource(7))
	for i := uint64(1); i <= 50; i++ {
		v := []float32{rng.Float32(), rng.Float32(), rng.Float32(), rng.Float32()}
		h.Add(i, v)
	}
	path := filepath.Join(t.TempDir(), "hnsw.bin")
	if err := h.Save(path); err != nil {
		t.Fatal(err)
	}
	h2, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	q := []float32{1, 0, 0, 0}
	a := h.Search(q, 5)
	b := h2.Search(q, 5)
	if len(a) == 0 || len(a) != len(b) {
		t.Fatalf("a=%v b=%v", a, b)
	}
	for i := range a {
		if a[i].ID != b[i].ID {
			t.Fatalf("mismatch at %d: %v vs %v", i, a, b)
		}
	}
}

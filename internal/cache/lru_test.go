package cache

import "testing"

func TestLRU(t *testing.T) {
	c := New[string, int](2)
	c.Add("a", 1)
	c.Add("b", 2)
	if v, ok := c.Get("a"); !ok || v != 1 {
		t.Fatalf("a=%v %v", v, ok)
	}
	c.Add("c", 3) // evicts b
	if _, ok := c.Get("b"); ok {
		t.Fatal("b should be evicted")
	}
	if v, _ := c.Get("a"); v != 1 {
		t.Fatal("a missing")
	}
	if v, _ := c.Get("c"); v != 3 {
		t.Fatal("c missing")
	}
}

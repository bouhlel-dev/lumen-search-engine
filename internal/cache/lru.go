package cache

import (
	"container/list"
	"sync"
)

// LRU is a small thread-safe least-recently-used cache. It is used for query
// result and filter bitmap caches; callers must treat stored values as
// immutable/read-only.
type LRU[K comparable, V any] struct {
	mu    sync.Mutex
	max   int
	ll    *list.List
	items map[K]*list.Element
}

type entry[K comparable, V any] struct {
	key K
	val V
}

func New[K comparable, V any](max int) *LRU[K, V] {
	if max <= 0 {
		max = 1024
	}
	return &LRU[K, V]{max: max, ll: list.New(), items: map[K]*list.Element{}}
}

func (c *LRU[K, V]) Get(key K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.items[key]; ok {
		c.ll.MoveToFront(e)
		return e.Value.(entry[K, V]).val, true
	}
	var zero V
	return zero, false
}

func (c *LRU[K, V]) Add(key K, val V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.items[key]; ok {
		c.ll.MoveToFront(e)
		e.Value = entry[K, V]{key: key, val: val}
		return
	}
	e := c.ll.PushFront(entry[K, V]{key: key, val: val})
	c.items[key] = e
	for c.ll.Len() > c.max {
		back := c.ll.Back()
		if back == nil {
			break
		}
		c.ll.Remove(back)
		en := back.Value.(entry[K, V])
		delete(c.items, en.key)
	}
}

func (c *LRU[K, V]) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ll.Len()
}

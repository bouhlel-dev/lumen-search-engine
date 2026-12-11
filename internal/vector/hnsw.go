package vector

import (
	"encoding/binary"
	"errors"
	"math"
	"math/rand"
	"os"
	"sort"
	"sync"
)

const (
	DefaultM              = 48
	DefaultEfConstruction = 400
	DefaultEfSearch       = 256
)

type HNSW struct {
	mu              sync.RWMutex
	M               int
	M0              int
	EfConstruction  int
	EfSearch        int
	LevelMultiplier float64

	nodes    map[uint64]*node
	entry    uint64
	hasEntry bool
	maxLevel int
	rng      *rand.Rand
}

type node struct {
	id      uint64
	vec     []float32
	level   int
	friends [][]uint64 // per level
}

type Candidate struct {
	ID    uint64
	Score float64 // cosine similarity, higher is better
}

func New() *HNSW {
	return &HNSW{
		M:               DefaultM,
		M0:              DefaultM * 2,
		EfConstruction:  DefaultEfConstruction,
		EfSearch:        DefaultEfSearch,
		LevelMultiplier: 1.0 / math.Log(float64(DefaultM)),
		nodes:           map[uint64]*node{},
		rng:             rand.New(rand.NewSource(1)),
	}
}

func (h *HNSW) Len() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.nodes)
}

func (h *HNSW) Add(id uint64, vec []float32) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, exists := h.nodes[id]; exists {
		// Replace: remove old links lazily by overwriting node.
		delete(h.nodes, id)
	}
	level := h.randomLevel()
	n := &node{id: id, vec: copyVec(vec), level: level, friends: make([][]uint64, level+1)}
	for i := range n.friends {
		n.friends[i] = []uint64{}
	}
	if !h.hasEntry {
		h.nodes[id] = n
		h.entry = id
		h.hasEntry = true
		h.maxLevel = level
		return
	}

	entry := h.entry
	// Greedy descent from top to level+1.
	for l := h.maxLevel; l > level; l-- {
		entry = h.greedyClosest(entry, vec, l)
	}
	maxL := level
	if maxL > h.maxLevel {
		maxL = h.maxLevel
	}
	for l := maxL; l >= 0; l-- {
		candidates := h.searchLayer(entry, vec, h.EfConstruction, l)
		neighbors := h.selectNeighbors(vec, candidates, h.maxConn(l))
		n.friends[l] = idsFromCandidates(neighbors)
		for _, nb := range neighbors {
			nn := h.nodes[nb.ID]
			if nn == nil {
				continue
			}
			nn.friends[l] = append(nn.friends[l], id)
			nn.friends[l] = h.pruneConnections(nn, l)
		}
		if len(candidates) > 0 {
			entry = candidates[0].ID
		}
	}
	h.nodes[id] = n
	if level > h.maxLevel {
		h.maxLevel = level
		h.entry = id
	}
}

func (h *HNSW) Search(q []float32, k int) []Candidate {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if !h.hasEntry || k <= 0 {
		return nil
	}
	entry := h.entry
	for l := h.maxLevel; l > 0; l-- {
		entry = h.greedyClosest(entry, q, l)
	}
	ef := h.EfSearch
	if ef < k {
		ef = k
	}
	cands := h.searchLayer(entry, q, ef, 0)
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].Score == cands[j].Score {
			return cands[i].ID < cands[j].ID
		}
		return cands[i].Score > cands[j].Score
	})
	if len(cands) > k {
		cands = cands[:k]
	}
	return cands
}

func (h *HNSW) randomLevel() int {
	lvl := 0
	for h.rng.Float64() < 1.0/float64(h.M) && lvl < 16 {
		lvl++
	}
	return lvl
}

func (h *HNSW) maxConn(level int) int {
	if level == 0 {
		return h.M0
	}
	return h.M
}

func (h *HNSW) greedyClosest(entry uint64, q []float32, level int) uint64 {
	cur := entry
	curScore := cosine(q, h.nodes[cur].vec)
	changed := true
	for changed {
		changed = false
		n := h.nodes[cur]
		if n == nil || level >= len(n.friends) {
			break
		}
		for _, nbID := range n.friends[level] {
			nb := h.nodes[nbID]
			if nb == nil {
				continue
			}
			s := cosine(q, nb.vec)
			if s > curScore {
				curScore = s
				cur = nbID
				changed = true
			}
		}
	}
	return cur
}

func (h *HNSW) searchLayer(entry uint64, q []float32, ef, level int) []Candidate {
	visited := map[uint64]bool{entry: true}
	entryNode := h.nodes[entry]
	if entryNode == nil {
		return nil
	}
	entryCand := Candidate{ID: entry, Score: cosine(q, entryNode.vec)}
	candidates := []Candidate{entryCand} // min by score? we'll keep sorted desc and also track worst
	result := []Candidate{entryCand}

	for len(candidates) > 0 {
		// pop best candidate (highest score) to explore
		bestIdx := 0
		for i := range candidates {
			if candidates[i].Score > candidates[bestIdx].Score {
				bestIdx = i
			}
		}
		cur := candidates[bestIdx]
		candidates = append(candidates[:bestIdx], candidates[bestIdx+1:]...)

		// worst in result
		worstIdx := 0
		for i := range result {
			if result[i].Score < result[worstIdx].Score {
				worstIdx = i
			}
		}
		if cur.Score < result[worstIdx].Score && len(result) >= ef {
			break
		}

		curNode := h.nodes[cur.ID]
		if curNode == nil || level >= len(curNode.friends) {
			continue
		}
		for _, nbID := range curNode.friends[level] {
			if visited[nbID] {
				continue
			}
			visited[nbID] = true
			nb := h.nodes[nbID]
			if nb == nil {
				continue
			}
			s := cosine(q, nb.vec)
			worstIdx = 0
			for i := range result {
				if result[i].Score < result[worstIdx].Score {
					worstIdx = i
				}
			}
			if len(result) < ef || s > result[worstIdx].Score {
				cand := Candidate{ID: nbID, Score: s}
				candidates = append(candidates, cand)
				result = append(result, cand)
				if len(result) > ef {
					// remove worst
					worstIdx = 0
					for i := range result {
						if result[i].Score < result[worstIdx].Score {
							worstIdx = i
						}
					}
					result = append(result[:worstIdx], result[worstIdx+1:]...)
				}
			}
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Score == result[j].Score {
			return result[i].ID < result[j].ID
		}
		return result[i].Score > result[j].Score
	})
	return result
}

func (h *HNSW) selectNeighbors(q []float32, candidates []Candidate, max int) []Candidate {
	// Simple heuristic: keep top max by score.
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Score == candidates[j].Score {
			return candidates[i].ID < candidates[j].ID
		}
		return candidates[i].Score > candidates[j].Score
	})
	if len(candidates) > max {
		candidates = candidates[:max]
	}
	out := make([]Candidate, len(candidates))
	copy(out, candidates)
	return out
}

func (h *HNSW) pruneConnections(n *node, level int) []uint64 {
	max := h.maxConn(level)
	if level >= len(n.friends) || len(n.friends[level]) <= max {
		if level < len(n.friends) {
			return dedupe(n.friends[level])
		}
		return nil
	}
	cands := make([]Candidate, 0, len(n.friends[level]))
	seen := map[uint64]bool{}
	for _, id := range n.friends[level] {
		if id == n.id || seen[id] {
			continue
		}
		seen[id] = true
		nb := h.nodes[id]
		if nb == nil {
			continue
		}
		cands = append(cands, Candidate{ID: id, Score: cosine(n.vec, nb.vec)})
	}
	cands = h.selectNeighbors(n.vec, cands, max)
	return idsFromCandidates(cands)
}

func idsFromCandidates(c []Candidate) []uint64 {
	out := make([]uint64, 0, len(c))
	for _, x := range c {
		out = append(out, x.ID)
	}
	return out
}

func dedupe(ids []uint64) []uint64 {
	seen := map[uint64]bool{}
	out := make([]uint64, 0, len(ids))
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func copyVec(v []float32) []float32 {
	out := make([]float32, len(v))
	copy(out, v)
	return out
}

func cosine(a, b []float32) float64 {
	var dot, na, nb float64
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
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

// Save writes a simple binary snapshot (not the final segment format; used as
// a sidecar/cache). Format is intentionally simple for the demo.
func (h *HNSW) Save(path string) error {
	h.mu.RLock()
	defer h.mu.RUnlock()
	// Collect nodes deterministically.
	ids := make([]uint64, 0, len(h.nodes))
	for id := range h.nodes {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	buf := make([]byte, 0, 1024)
	buf = append(buf, []byte("LHNS")...)
	buf = append(buf, 1) // version
	buf = binary.LittleEndian.AppendUint32(buf, uint32(h.M))
	buf = binary.LittleEndian.AppendUint32(buf, uint32(h.EfConstruction))
	buf = binary.LittleEndian.AppendUint64(buf, h.entry)
	buf = binary.LittleEndian.AppendUint32(buf, uint32(len(ids)))
	for _, id := range ids {
		n := h.nodes[id]
		buf = binary.LittleEndian.AppendUint64(buf, n.id)
		buf = binary.LittleEndian.AppendUint32(buf, uint32(n.level))
		buf = binary.LittleEndian.AppendUint32(buf, uint32(len(n.vec)))
		for _, v := range n.vec {
			buf = binary.LittleEndian.AppendUint32(buf, math.Float32bits(v))
		}
		buf = binary.LittleEndian.AppendUint32(buf, uint32(len(n.friends)))
		for l := 0; l < len(n.friends); l++ {
			buf = binary.LittleEndian.AppendUint32(buf, uint32(len(n.friends[l])))
			for _, nb := range n.friends[l] {
				buf = binary.LittleEndian.AppendUint64(buf, nb)
			}
		}
	}
	return os.WriteFile(path, buf, 0o644)
}

func Load(path string) (*HNSW, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(b) < 5 || string(b[:4]) != "LHNS" {
		return nil, errors.New("bad hnsw file")
	}
	pos := 5
	readU32 := func() uint32 { v := binary.LittleEndian.Uint32(b[pos:]); pos += 4; return v }
	readU64 := func() uint64 { v := binary.LittleEndian.Uint64(b[pos:]); pos += 8; return v }
	h := New()
	h.M = int(readU32())
	h.M0 = h.M * 2
	h.EfConstruction = int(readU32())
	h.entry = readU64()
	n := int(readU32())
	for i := 0; i < n; i++ {
		id := readU64()
		level := int(readU32())
		dim := int(readU32())
		vec := make([]float32, dim)
		for j := 0; j < dim; j++ {
			vec[j] = math.Float32frombits(readU32())
		}
		levels := int(readU32())
		friends := make([][]uint64, levels)
		for l := 0; l < levels; l++ {
			k := int(readU32())
			friends[l] = make([]uint64, k)
			for m := 0; m < k; m++ {
				friends[l][m] = readU64()
			}
		}
		h.nodes[id] = &node{id: id, vec: vec, level: level, friends: friends}
		if !h.hasEntry || level > h.maxLevel {
			h.maxLevel = level
			h.hasEntry = true
		}
	}
	if len(h.nodes) > 0 {
		h.hasEntry = true
	}
	return h, nil
}



package query

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"math"
	"sort"

	"github.com/lumen-search/lumen/internal/segment"
)

// vecHit is one approximate/exact nearest-neighbour result. Until the HNSW
// index lands the search is exact (brute-force cosine over live vectors).
type vecHit struct {
	seg   *segment.Segment
	id    uint64
	score float64
}

// vectorSearch returns the top-k documents by cosine similarity to q. Filters
// are applied as an intersection (logical AND).
func (ss *searchState) vectorSearch(q []float32, k int, filters []Query) []vecHit {
	if len(q) == 0 {
		return nil
	}
	var hits []vecHit
	for _, seg := range ss.segs {
		var allow map[uint64]bool
		if len(filters) > 0 {
			allow = ss.filterBitmap(seg, filters)
			if len(allow) == 0 {
				continue
			}
		}
		for _, id := range seg.DocIDs() {
			if !seg.Live(id) {
				continue
			}
			if allow != nil && !allow[id] {
				continue
			}
			v := seg.Vector(id)
			if len(v) == 0 || len(v) != len(q) {
				continue
			}
			hits = append(hits, vecHit{seg: seg, id: id, score: cosine(q, v)})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score == hits[j].score {
			return hits[i].id < hits[j].id
		}
		return hits[i].score > hits[j].score
	})
	if k > 0 && len(hits) > k {
		hits = hits[:k]
	}
	return hits
}

func cosine(a, b []float32) float64 {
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

// filterBitmap intersects the live-doc sets of all filter clauses.
func (ss *searchState) filterBitmap(seg *segment.Segment, filters []Query) map[uint64]bool {
	key := ""
	if ss.engine != nil && ss.engine.FilterCache != nil {
		b, _ := json.Marshal(filters)
		h := sha1.Sum(b)
		key = seg.Dir + "|" + hex.EncodeToString(h[:])
		if v, ok := ss.engine.FilterCache.Get(key); ok {
			return v
		}
	}
	var out map[uint64]bool
	for _, f := range filters {
		m := ss.bitmap(seg, f)
		if out == nil {
			out = m
			continue
		}
		for id := range out {
			if !m[id] {
				delete(out, id)
			}
		}
	}
	if out == nil {
		out = map[uint64]bool{}
	}
	if key != "" && ss.engine.FilterCache != nil {
		ss.engine.FilterCache.Add(key, out)
	}
	return out
}


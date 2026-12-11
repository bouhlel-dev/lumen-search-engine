package query

import (
	"container/heap"
	"sort"

	"github.com/lumen-search/lumen/internal/core"
	"github.com/lumen-search/lumen/internal/segment"
)

type scoredDoc struct {
	seg   *segment.Segment
	id    uint64
	score float64
	exp   *core.Explanation
}

type topKHeap []scoredDoc

func (h topKHeap) Len() int { return len(h) }
func (h topKHeap) Less(i, j int) bool {
	if h[i].score == h[j].score {
		return h[i].id > h[j].id
	}
	return h[i].score < h[j].score
}
func (h topKHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *topKHeap) Push(x any)   { *h = append(*h, x.(scoredDoc)) }
func (h *topKHeap) Pop() any {
	old := *h
	n := len(old)
	x := old[n-1]
	*h = old[:n-1]
	return x
}

func (h topKHeap) threshold() float64 {
	if len(h) == 0 {
		return 0
	}
	return h[0].score
}

func (h *topKHeap) offer(d scoredDoc, k int) {
	heap.Push(h, d)
	if h.Len() > k {
		heap.Pop(h)
	}
}

func heapToHits(h *topKHeap) []rawHit {
	out := make([]rawHit, 0, h.Len())
	for h.Len() > 0 {
		d := heap.Pop(h).(scoredDoc)
		out = append(out, rawHit{seg: d.seg, id: d.id, score: d.score, exp: d.exp})
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// collectTopK scores all documents from sc and keeps the best k in a heap.
func collectTopK(seg *segment.Segment, sc scorer, k int, minScore float64, explain bool) []rawHit {
	if k <= 0 {
		k = 10
	}
	h := &topKHeap{}
	heap.Init(h)
	for sc.Next() {
		score := sc.Score()
		if score < minScore {
			continue
		}
		if h.Len() >= k && score <= h.threshold() {
			continue
		}
		var exp *core.Explanation
		if explain {
			x := sc.Explanation()
			exp = &x
		}
		h.offer(scoredDoc{seg: seg, id: sc.DocID(), score: score, exp: exp}, k)
	}
	return heapToHits(h)
}

// collectWAND scores a disjunction with block-max upper bounds.
func collectWAND(seg *segment.Segment, sc scorer, k int, minScore float64, explain bool) []rawHit {
	disj, ok := sc.(*disjScorer)
	if !ok || len(disj.children) == 0 {
		return collectTopK(seg, sc, k, minScore, explain)
	}
	active := make([]scorer, 0, len(disj.children))
	for _, c := range disj.children {
		if c.Next() {
			active = append(active, c)
		}
	}
	return wandCollect(seg, active, k, minScore, explain)
}

func wandCollect(seg *segment.Segment, active []scorer, k int, minScore float64, explain bool) []rawHit {
	if k <= 0 {
		k = 10
	}
	h := &topKHeap{}
	heap.Init(h)

	for len(active) > 0 {
		sort.Slice(active, func(i, j int) bool { return active[i].DocID() < active[j].DocID() })

		threshold := minScore
		if h.Len() >= k && h.threshold() > threshold {
			threshold = h.threshold()
		}

		// Find pivot: first scorer where cumulative max score exceeds threshold.
		pivot := -1
		var cum float64
		for i := 0; i < len(active); i++ {
			cum += active[i].MaxScore()
			if cum > threshold {
				pivot = i
				break
			}
		}
		if pivot < 0 {
			if h.Len() < k {
				// Heap not full yet: score the current minimum doc.
				pivot = 0
			} else {
				// No remaining doc can beat threshold; advance weakest max scorer.
				minI := 0
				for i := 1; i < len(active); i++ {
					if active[i].MaxScore() < active[minI].MaxScore() {
						minI = i
					}
				}
				target := active[0].DocID() + 1
				if active[minI].DocID() >= target {
					target = active[minI].DocID() + 1
				}
				if !active[minI].Advance(target) {
					active = append(active[:minI], active[minI+1:]...)
				}
				continue
			}
		}

		pivotDoc := active[pivot].DocID()
		if active[0].DocID() == pivotDoc {
			var score float64
			var exp *core.Explanation
			if explain {
				e := core.Explanation{Description: "wand_sum"}
				exp = &e
			}
			for i := 0; i < len(active) && active[i].DocID() == pivotDoc; i++ {
				score += active[i].Score()
				if explain {
					exp.Add(active[i].Explanation())
				}
			}
			if score >= minScore && (h.Len() < k || score > h.threshold()) {
				h.offer(scoredDoc{seg: seg, id: pivotDoc, score: score, exp: exp}, k)
			}
			for i := 0; i < len(active); {
				if active[i].DocID() == pivotDoc {
					if !active[i].Next() {
						active = append(active[:i], active[i+1:]...)
						continue
					}
				}
				i++
			}
			continue
		}

		// Advance scorers behind pivotDoc up to pivotDoc.
		for i := 0; i < pivot && i < len(active); i++ {
			if active[i].DocID() < pivotDoc {
				if !active[i].Advance(pivotDoc) {
					active = append(active[:i], active[i+1:]...)
					i--
					pivot--
				}
			}
		}
	}
	return heapToHits(h)
}

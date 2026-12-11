package segment

import (
	"fmt"
	"sort"
)

// Postings is a block-based postings iterator. Blocks of 128 doc IDs are
// delta- and bit-packed; the skip table stores the first doc ID and maximum
// term frequency / document length so Block-Max WAND can skip whole blocks.
type Postings struct {
	entry       *TermEntry
	data        []byte
	blockOffs   []int64
	blockFirst  []uint64
	blockMaxTF  []int
	blockMaxDL  []int
	block       int
	ids         []uint64
	tfs         []uint64
	dls         []uint64
	poss        [][]int32
	idx         int
	valid       bool
}

func newPostings(data []byte, e *TermEntry) (*Postings, error) {
	p := &Postings{entry: e, data: data, block: -1}
	pos := int(e.SkipOffset)
	if pos < 0 || pos >= len(data) {
		return nil, fmt.Errorf("bad skip offset")
	}
	n := int(readUvarint(data, &pos))
	p.blockOffs = make([]int64, n)
	p.blockFirst = make([]uint64, n)
	p.blockMaxTF = make([]int, n)
	p.blockMaxDL = make([]int, n)
	for i := 0; i < n; i++ {
		p.blockOffs[i] = int64(readUvarint(data, &pos))
		p.blockFirst[i] = readUvarint(data, &pos)
		p.blockMaxTF[i] = int(readUvarint(data, &pos))
		p.blockMaxDL[i] = int(readUvarint(data, &pos))
	}
	if n > 0 {
		if err := p.loadBlock(0); err != nil {
			return nil, err
		}
		// Postings consumers use before-first iteration: Next() must move onto
		// the first document.
		p.idx = -1
	}
	return p, nil
}

func (p *Postings) loadBlock(b int) error {
	if b < 0 || b >= len(p.blockOffs) {
		p.valid = false
		return nil
	}
	p.block = b
	pos := int(p.entry.Offset + p.blockOffs[b])
	if pos < 0 || pos >= len(p.data) {
		return fmt.Errorf("bad postings offset")
	}
	count := int(readUvarint(p.data, &pos))
	first := readUvarint(p.data, &pos)
	p.ids = make([]uint64, count)
	p.ids[0] = first
	if count > 1 {
		w := int(p.data[pos])
		pos++
		nb := ((count-1)*w + 7) / 8
		deltas := unpackU64(p.data[pos:pos+nb], count-1, w)
		pos += nb
		for i := 1; i < count; i++ {
			p.ids[i] = p.ids[i-1] + deltas[i-1]
		}
	}
	tw := int(p.data[pos])
	pos++
	nb := (count*tw + 7) / 8
	tfs := unpackU64(p.data[pos:pos+nb], count, tw)
	pos += nb
	p.tfs = tfs
	dw := int(p.data[pos])
	pos++
	nb = (count*dw + 7) / 8
	p.dls = unpackU64(p.data[pos:pos+nb], count, dw)
	pos += nb
	p.poss = make([][]int32, count)
	for i := 0; i < count; i++ {
		npos := int(readUvarint(p.data, &pos))
		if npos == 0 {
			continue
		}
		pw := int(p.data[pos])
		pos++
		nb := (npos*pw + 7) / 8
		deltas := unpackU64(p.data[pos:pos+nb], npos, pw)
		pos += nb
		ps := make([]int32, npos)
		prev := int32(0)
		for j, d := range deltas {
			prev += int32(d)
			ps[j] = prev
		}
		p.poss[i] = ps
	}
	p.idx = 0
	p.valid = true
	return nil
}

func (p *Postings) DocID() uint64 {
	if !p.valid || p.idx < 0 || p.idx >= len(p.ids) {
		return ^uint64(0)
	}
	return p.ids[p.idx]
}

func (p *Postings) TF() int {
	if !p.valid || p.idx < 0 || p.idx >= len(p.tfs) {
		return 0
	}
	return int(p.tfs[p.idx])
}

func (p *Postings) DL() int {
	if !p.valid || p.idx < 0 || p.idx >= len(p.dls) {
		return 0
	}
	return int(p.dls[p.idx])
}

func (p *Postings) Positions() []int32 {
	if !p.valid || p.idx < 0 || p.idx >= len(p.poss) {
		return nil
	}
	return p.poss[p.idx]
}

func (p *Postings) Next() bool {
	if !p.valid {
		return false
	}
	if p.idx+1 < len(p.ids) {
		p.idx++
		return true
	}
	if p.block+1 >= len(p.blockOffs) {
		p.valid = false
		return false
	}
	if err := p.loadBlock(p.block + 1); err != nil {
		p.valid = false
		return false
	}
	return true
}

func (p *Postings) Advance(target uint64) bool {
	if !p.valid {
		return false
	}
	if p.idx < 0 {
		p.idx = 0
	}
	if p.DocID() >= target {
		return true
	}
	// Jump to the last block whose first doc is <= target.
	b := sort.Search(len(p.blockFirst), func(i int) bool { return p.blockFirst[i] > target }) - 1
	if b < 0 {
		b = 0
	}
	if b != p.block {
		if err := p.loadBlock(b); err != nil {
			return false
		}
	}
	for p.valid {
		if p.DocID() >= target {
			return true
		}
		i := sort.Search(len(p.ids), func(i int) bool { return p.ids[i] >= target })
		if i < len(p.ids) {
			p.idx = i
			return true
		}
		if p.block+1 >= len(p.blockOffs) {
			p.valid = false
			return false
		}
		if err := p.loadBlock(p.block + 1); err != nil {
			p.valid = false
			return false
		}
	}
	return false
}

func (p *Postings) BlockMaxTF() int { return p.blockMaxTF[p.block] }
func (p *Postings) BlockMaxDL() int { return p.blockMaxDL[p.block] }
func (p *Postings) BlockFirst() uint64 { return p.blockFirst[p.block] }
func (p *Postings) BlockLast() uint64 {
	if p.block >= 0 && p.block < len(p.blockOffs) && p.block+1 < len(p.blockOffs) {
		return p.blockFirst[p.block+1] - 1
	}
	if len(p.ids) > 0 {
		return p.ids[len(p.ids)-1]
	}
	return 0
}
func (p *Postings) Size() int { return p.entry.DF }
func (p *Postings) Entry() *TermEntry { return p.entry }

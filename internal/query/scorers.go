package query

import (
	"fmt"
	"sort"
	"strings"

	"github.com/lumen-search/lumen/internal/analyze"
	"github.com/lumen-search/lumen/internal/core"
	"github.com/lumen-search/lumen/internal/rank"
	"github.com/lumen-search/lumen/internal/segment"
)

type scorer interface {
	DocID() uint64
	Next() bool
	Advance(uint64) bool
	Score() float64
	MaxScore() float64
	Explanation() core.Explanation
}

type termScorer struct {
	seg    *segment.Segment
	p      *segment.Postings
	field  string
	term   string
	idf    float64
	boost  float64
	k1, b  float64
	avgdl  float64
	curExp core.Explanation
}

func (t *termScorer) DocID() uint64 { return t.p.DocID() }

func (t *termScorer) Next() bool {
	for t.p.Next() {
		if t.seg.Live(t.p.DocID()) {
			return true
		}
	}
	return false
}

func (t *termScorer) Advance(doc uint64) bool {
	if !t.p.Advance(doc) {
		return false
	}
	for t.p.DocID() != ^uint64(0) {
		if t.seg.Live(t.p.DocID()) {
			return true
		}
		if !t.p.Next() {
			return false
		}
	}
	return false
}

func (t *termScorer) Score() float64 {
	sc := rank.BM25(t.p.TF(), t.p.DL(), t.avgdl, t.idf, t.boost, t.k1, t.b)
	t.curExp = core.Explanation{
		Value:       sc,
		Description: fmt.Sprintf("bm25(%s:%s)", t.field, t.term),
		Details: []core.Explanation{
			{Value: t.idf, Description: "idf"},
			{Value: t.boost, Description: "field_boost"},
			{Value: float64(t.p.TF()), Description: "tf"},
			{Value: float64(t.p.DL()), Description: "doc_len"},
			{Value: t.avgdl, Description: "avg_doc_len"},
		},
	}
	return sc
}

func (t *termScorer) MaxScore() float64 {
	return rank.MaxBM25(t.p.BlockMaxTF(), t.avgdl, t.idf, t.boost, t.k1, t.b)
}

func (t *termScorer) Explanation() core.Explanation { return t.curExp }

type matchAllScorer struct {
	seg *segment.Segment
	ids []uint64
	i   int
}

func newMatchAll(seg *segment.Segment) *matchAllScorer {
	ids := make([]uint64, 0, len(seg.DocIDs()))
	for _, id := range seg.DocIDs() {
		if seg.Live(id) {
			ids = append(ids, id)
		}
	}
	return &matchAllScorer{seg: seg, ids: ids, i: -1}
}

func (m *matchAllScorer) DocID() uint64 {
	if m.i < 0 || m.i >= len(m.ids) {
		return ^uint64(0)
	}
	return m.ids[m.i]
}
func (m *matchAllScorer) Next() bool {
	m.i++
	return m.i < len(m.ids)
}
func (m *matchAllScorer) Advance(doc uint64) bool {
	for m.Next() {
		if m.DocID() >= doc {
			return true
		}
	}
	return false
}
func (m *matchAllScorer) Score() float64         { return 0 }
func (m *matchAllScorer) MaxScore() float64      { return 0 }
func (m *matchAllScorer) Explanation() core.Explanation { return core.Explanation{Description: "match_all"} }

type bitmapScorer struct {
	ids []uint64
	i   int
}

func newBitmapScorer(ids []uint64) *bitmapScorer {
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return &bitmapScorer{ids: ids, i: -1}
}
func (b *bitmapScorer) DocID() uint64 {
	if b.i < 0 || b.i >= len(b.ids) {
		return ^uint64(0)
	}
	return b.ids[b.i]
}
func (b *bitmapScorer) Next() bool {
	b.i++
	return b.i < len(b.ids)
}
func (b *bitmapScorer) Advance(doc uint64) bool {
	i := sort.Search(len(b.ids), func(i int) bool { return b.ids[i] >= doc })
	b.i = i
	return i < len(b.ids)
}
func (b *bitmapScorer) Score() float64    { return 0 }
func (b *bitmapScorer) MaxScore() float64 { return 0 }
func (b *bitmapScorer) Explanation() core.Explanation { return core.Explanation{Description: "filter"} }

func newTermScorer(ss *searchState, seg *segment.Segment, field, term string, boost float64) *termScorer {
	p, ok := seg.Lookup(field, term)
	if !ok {
		return nil
	}
	df := ss.df(field, term)
	return &termScorer{
		seg: seg, p: p, field: field, term: term,
		idf: rank.IDF(ss.n, df), boost: boost, k1: rank.DefaultK1, b: rank.DefaultB,
		avgdl: ss.avgdl[field],
	}
}

type conjScorer struct {
	children []scorer
	started  bool
}

func newConj(children []scorer) *conjScorer {
	out := &conjScorer{}
	for _, c := range children {
		if c != nil {
			out.children = append(out.children, c)
		}
	}
	return out
}

func (c *conjScorer) DocID() uint64 {
	if len(c.children) == 0 {
		return ^uint64(0)
	}
	return c.children[0].DocID()
}

func (c *conjScorer) Next() bool {
	if len(c.children) == 0 {
		return false
	}
	if !c.started {
		c.started = true
		for _, ch := range c.children {
			if !ch.Next() {
				return false
			}
		}
	} else if !c.children[0].Next() {
		return false
	}
	return c.align()
}

func (c *conjScorer) Advance(doc uint64) bool {
	if len(c.children) == 0 {
		return false
	}
	if !c.started {
		c.started = true
		for _, ch := range c.children {
			if !ch.Advance(doc) {
				return false
			}
		}
		return c.align()
	}
	if !c.children[0].Advance(doc) {
		return false
	}
	return c.align()
}

func (c *conjScorer) align() bool {
	for {
		maxDoc := c.children[0].DocID()
		for _, ch := range c.children[1:] {
			if ch.DocID() > maxDoc {
				maxDoc = ch.DocID()
			}
		}
		if maxDoc == ^uint64(0) {
			return false
		}
		aligned := true
		for _, ch := range c.children {
			if ch.DocID() != maxDoc {
				if !ch.Advance(maxDoc) {
					return false
				}
				aligned = false
			}
		}
		if aligned {
			return true
		}
	}
}

func (c *conjScorer) Score() float64 {
	s := 0.0
	for _, ch := range c.children {
		s += ch.Score()
	}
	return s
}
func (c *conjScorer) MaxScore() float64 {
	s := 0.0
	for _, ch := range c.children {
		s += ch.MaxScore()
	}
	return s
}
func (c *conjScorer) Explanation() core.Explanation {
	e := core.Explanation{Description: "sum_of"}
	for _, ch := range c.children {
		e.Add(ch.Explanation())
	}
	return e
}

type disjScorer struct {
	children []scorer
	cur      uint64
	started  bool
}

func newDisj(children []scorer) *disjScorer {
	out := &disjScorer{cur: ^uint64(0)}
	for _, c := range children {
		if c != nil {
			out.children = append(out.children, c)
		}
	}
	return out
}

func (d *disjScorer) DocID() uint64 { return d.cur }

// init positions every child at its first document (children are constructed
// before-first) and drops exhausted children.
func (d *disjScorer) init() {
	for i := 0; i < len(d.children); i++ {
		if !d.children[i].Next() {
			d.children = append(d.children[:i], d.children[i+1:]...)
			i--
		}
	}
}

// advanceCur advances every child that currently sits on d.cur.
func (d *disjScorer) advanceCur() {
	for i := 0; i < len(d.children); i++ {
		if d.children[i].DocID() == d.cur {
			if !d.children[i].Next() {
				d.children = append(d.children[:i], d.children[i+1:]...)
				i--
			}
		}
	}
}

func (d *disjScorer) pickMin() bool {
	min := ^uint64(0)
	for _, c := range d.children {
		if c.DocID() < min {
			min = c.DocID()
		}
	}
	if min == ^uint64(0) {
		d.cur = ^uint64(0)
		return false
	}
	d.cur = min
	return true
}

func (d *disjScorer) Next() bool {
	if !d.started {
		d.started = true
		d.init()
	} else {
		d.advanceCur()
	}
	return d.pickMin()
}

func (d *disjScorer) Advance(doc uint64) bool {
	if !d.started {
		d.started = true
		d.init()
		if !d.pickMin() {
			return false
		}
	}
	if d.cur >= doc {
		return true
	}
	for i := 0; i < len(d.children); i++ {
		if d.children[i].DocID() < doc {
			if !d.children[i].Advance(doc) {
				d.children = append(d.children[:i], d.children[i+1:]...)
				i--
			}
		}
	}
	return d.pickMin()
}

func (d *disjScorer) Score() float64 {
	s := 0.0
	for _, c := range d.children {
		if c.DocID() == d.cur {
			s += c.Score()
		}
	}
	return s
}
func (d *disjScorer) MaxScore() float64 {
	s := 0.0
	for _, c := range d.children {
		if c.DocID() == d.cur {
			s += c.MaxScore()
		}
	}
	return s
}
func (d *disjScorer) Explanation() core.Explanation {
	e := core.Explanation{Description: "sum_of"}
	for _, c := range d.children {
		if c.DocID() == d.cur {
			e.Add(c.Explanation())
		}
	}
	return e
}

type boolScorer struct {
	positive scorer
	exclude  map[uint64]bool
	optional []scorer
}

func (b *boolScorer) skip() bool {
	for b.positive.DocID() != ^uint64(0) {
		if b.exclude[b.positive.DocID()] {
			if !b.positive.Next() {
				return false
			}
			continue
		}
		for _, o := range b.optional {
			o.Advance(b.positive.DocID())
		}
		return true
	}
	return false
}
func (b *boolScorer) DocID() uint64 { return b.positive.DocID() }
func (b *boolScorer) Next() bool {
	if !b.positive.Next() {
		return false
	}
	return b.skip()
}
func (b *boolScorer) Advance(doc uint64) bool {
	if !b.positive.Advance(doc) {
		return false
	}
	return b.skip()
}
func (b *boolScorer) Score() float64 {
	s := b.positive.Score()
	for _, o := range b.optional {
		if o.DocID() == b.positive.DocID() {
			s += o.Score()
		}
	}
	return s
}
func (b *boolScorer) MaxScore() float64 {
	s := b.positive.MaxScore()
	for _, o := range b.optional {
		s += o.MaxScore()
	}
	return s
}
func (b *boolScorer) Explanation() core.Explanation {
	e := core.Explanation{Description: "bool"}
	e.Add(b.positive.Explanation())
	for _, o := range b.optional {
		if o.DocID() == b.DocID() {
			e.Add(o.Explanation())
		}
	}
	return e
}

type phraseScorer struct {
	terms   []*termScorer
	seg     *segment.Segment
	cur     uint64
	started bool
}

func newPhrase(terms []*termScorer) *phraseScorer {
	if len(terms) == 0 {
		return nil
	}
	return &phraseScorer{terms: terms, seg: terms[0].seg, cur: ^uint64(0)}
}
func (p *phraseScorer) DocID() uint64 { return p.cur }
func (p *phraseScorer) find() bool {
	first := p.terms[0]
	for first.p.DocID() != ^uint64(0) {
		doc := first.p.DocID()
		ok := true
		for _, t := range p.terms[1:] {
			if !t.p.Advance(doc) || t.p.DocID() != doc {
				ok = false
				break
			}
		}
		if ok && p.positionsMatch() && p.seg.Live(doc) {
			p.cur = doc
			return true
		}
		if !first.p.Next() {
			break
		}
	}
	return false
}
func (p *phraseScorer) positionsMatch() bool {
	sets := make([][]int32, len(p.terms))
	for i, t := range p.terms {
		sets[i] = t.p.Positions()
	}
	for _, start := range sets[0] {
		ok := true
		for i := 1; i < len(sets); i++ {
			want := start + int32(i)
			found := false
			for _, pos := range sets[i] {
				if pos == want {
					found = true
					break
				}
			}
			if !found {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}
func (p *phraseScorer) Next() bool {
	if !p.terms[0].p.Next() {
		return false
	}
	return p.find()
}
func (p *phraseScorer) Advance(doc uint64) bool {
	if !p.terms[0].p.Advance(doc) {
		return false
	}
	return p.find()
}
func (p *phraseScorer) Score() float64 {
	s := 0.0
	for _, t := range p.terms {
		s += t.Score()
	}
	return s * 1.5 // phrase matches are more specific
}
func (p *phraseScorer) MaxScore() float64 {
	s := 0.0
	for _, t := range p.terms {
		s += t.MaxScore()
	}
	return s * 1.5
}
func (p *phraseScorer) Explanation() core.Explanation {
	e := core.Explanation{Value: p.Score(), Description: "phrase"}
	for _, t := range p.terms {
		e.Add(t.Explanation())
	}
	return e
}

func wildcardMatch(pattern, s string) bool {
	p := []rune(strings.ToLower(pattern))
	t := []rune(strings.ToLower(s))
	dp := make([]bool, len(t)+1)
	dp[0] = true
	for _, pc := range p {
		next := make([]bool, len(t)+1)
		if pc == '*' {
			next[0] = dp[0]
			for j := 1; j <= len(t); j++ {
				next[j] = dp[j] || next[j-1]
			}
		} else {
			for j := 1; j <= len(t); j++ {
				if dp[j-1] && (pc == '?' || pc == t[j-1]) {
					next[j] = true
				}
			}
		}
		dp = next
	}
	return dp[len(t)]
}

func editDistance(a, b string) int {
	ar, br := []rune(a), []rune(b)
	if len(ar) > len(br) {
		ar, br = br, ar
	}
	prev := make([]int, len(ar)+1)
	cur := make([]int, len(ar)+1)
	for i := range prev {
		prev[i] = i
	}
	for j := 1; j <= len(br); j++ {
		cur[0] = j
		for i := 1; i <= len(ar); i++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			cur[i] = min3(cur[i-1]+1, prev[i]+1, prev[i-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(ar)]
}

func min3(a, b, c int) int {
	if a < b {
		if a < c {
			return a
		}
		return c
	}
	if b < c {
		return b
	}
	return c
}

// expandTerms returns analyzed terms for a field, honouring the field's
// analyzer. Keyword fields are never tokenized; the whole value is the term.
func (ss *searchState) expandTerms(field core.Field, text, lang string) []string {
	name := field.Analyzer
	if field.Type == core.TypeKeyword {
		name = "keyword"
	}
	an := analyze.For(lang, name)
	var out []string
	for _, t := range an.Analyze(text) {
		out = append(out, t.Term)
	}
	return out
}

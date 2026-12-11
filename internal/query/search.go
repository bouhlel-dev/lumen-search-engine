package query

import (
	"fmt"
	"html"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lumen-search/lumen/internal/analyze"
	"github.com/lumen-search/lumen/internal/cache"
	"github.com/lumen-search/lumen/internal/core"
	"github.com/lumen-search/lumen/internal/rank"
	"github.com/lumen-search/lumen/internal/segment"
)

type Engine struct {
	Schema      core.Schema
	FilterCache *cache.LRU[string, map[uint64]bool]
}

func New(schema core.Schema) *Engine {
	return &Engine{Schema: schema, FilterCache: cache.New[string, map[uint64]bool](2048)}
}

type searchState struct {
	engine  *Engine
	segs    []*segment.Segment
	schema  core.Schema
	n       int64
	avgdl   map[string]float64
	lang    string
	params  Params
}

type rawHit struct {
	seg   *segment.Segment
	id    uint64
	score float64
	exp   *core.Explanation
}

func (ss *searchState) df(field, term string) int64 {
	var df int64
	for _, seg := range ss.segs {
		if p, ok := seg.Lookup(field, term); ok {
			df += int64(p.Size())
		}
	}
	return df
}

func (ss *searchState) textFields() []core.Field {
	var out []core.Field
	for _, f := range ss.schema.Fields {
		if f.Type == core.TypeText {
			out = append(out, f)
		}
	}
	return out
}

func (ss *searchState) fieldBoost(name string) float64 {
	if f, ok := ss.schema.Field(name); ok {
		return f.BoostOr(1)
	}
	return 1
}

// Search executes a query across the supplied segments (one shard).
func (e *Engine) Search(segs []*segment.Segment, p Params) (*core.SearchResponse, error) {
	p.Normalize()
	start := time.Now()
	ss := &searchState{engine: e, segs: segs, schema: e.Schema, avgdl: map[string]float64{}, params: p}
	for _, seg := range segs {
		ss.n += int64(seg.LiveDocs())
	}
	for _, f := range e.Schema.Fields {
		if f.Type == core.TypeText {
			var docs, total int64
			for _, seg := range segs {
				st := seg.FieldStats(f.Name)
				docs += st.Docs
				total += st.TotalLen
			}
			if docs > 0 {
				ss.avgdl[f.Name] = float64(total) / float64(docs)
			}
		}
	}
	lang := p.Lang
	if lang == "" || lang == "auto" {
		lang = analyze.Detect(queryText(p.Query))
	}
	ss.lang = analyze.NormalizeLang(lang)

	resp := &core.SearchResponse{Mode: p.Mode}
	if p.IncludeTokens {
		for _, t := range analyze.For(ss.lang, "auto").Analyze(queryText(p.Query)) {
			resp.Tokens = append(resp.Tokens, core.TokenInfo{Term: t.Term, Surface: t.Surface, Reading: t.Reading, Position: t.Position, Start: t.Start, End: t.End})
		}
	}

	var all []rawHit
	var matchedBySeg = map[*segment.Segment][]uint64{}
	sh := core.ShardStats{Total: 1, Successful: 1}

	if p.Mode == "vector" || p.Mode == "hybrid" {
		if len(p.Vector) == 0 {
			p.Mode = "bm25"
			resp.Mode = "bm25"
		}
	}

	if p.Mode == "vector" {
		hits := ss.vectorSearch(p.Vector, maxInt(p.Size+p.From, 100), p.Filters)
		for _, h := range hits {
			all = append(all, rawHit{seg: h.seg, id: h.id, score: h.score})
		}
		sh.Total, sh.Successful = 1, 1
	} else {
		// Block-max WAND is used for pure score-ranked top-k requests where we
		// do not need the full matched set for facets/field sorting.
		useWAND := p.Mode != "hybrid" && len(p.Facets) == 0 && len(p.Sort) == 0
		topK := p.Size + p.From
		if topK <= 0 {
			topK = 10
		}
		for _, seg := range segs {
			sc, err := ss.compile(seg, p.Query)
			if err != nil {
				return nil, err
			}
			if sc == nil {
				continue
			}
			if len(p.Filters) > 0 {
				sc = &allowScorer{child: sc, allow: ss.filterBitmap(seg, p.Filters)}
			}
			var segHits []rawHit
			if useWAND {
				segHits = collectWAND(seg, sc, topK, p.MinScore, p.Explain)
			} else {
				for sc.Next() {
					id := sc.DocID()
					score := sc.Score()
					if score < p.MinScore {
						continue
					}
					var exp *core.Explanation
					if p.Explain {
						x := sc.Explanation()
						exp = &x
					}
					segHits = append(segHits, rawHit{seg: seg, id: id, score: score, exp: exp})
					if len(p.Facets) > 0 || len(p.Sort) > 0 {
						matchedBySeg[seg] = append(matchedBySeg[seg], id)
					}
				}
			}
			all = append(all, segHits...)
		}
	}
	total := len(all)

	// Hybrid: fuse BM25 with ANN using reciprocal rank fusion.
	if p.Mode == "hybrid" {
		bm := append([]rawHit(nil), all...)
		sortHits(bm)
		ann := ss.vectorSearch(p.Vector, maxInt(p.Size+p.From, 100), p.Filters)
		fused := fuseRRF(bm, ann, p.HybridK)
		all = fused
	}
	if p.Mode == "bm25" && p.Rerank != nil {
		top := maxInt(p.Size+p.From, 200)
		if len(all) > top {
			sortHits(all)
			all = all[:top]
		}
		now := time.Now().Unix()
		for i := range all {
			sd, err := all[i].seg.Stored(all[i].id)
			if err != nil {
				continue
			}
			all[i].score = p.Rerank.Apply(all[i].score, sd.Timestamp, sd.Popularity, now)
			if all[i].exp != nil {
				all[i].exp.Add(core.Explanation{Value: all[i].score, Description: "rerank(recency,popularity)"})
			}
		}
	}

	if len(p.Sort) > 0 {
		sortByFields(segs, all, p.Sort)
	} else {
		sortHits(all)
	}
	if p.From > len(all) {
		all = nil
	} else if p.From > 0 {
		all = all[p.From:]
	}
	if p.Size < len(all) {
		all = all[:p.Size]
	}

	for _, rh := range all {
		h := core.Hit{ID: externalID(rh.seg, rh.id), Score: round(rh.score), Lang: ""}
		if sd, err := rh.seg.Stored(rh.id); err == nil {
			h.Lang = sd.Lang
			h.Source = maskSource(sd.Fields, p.Fields)
		}
		if p.Highlight {
			h.Highlight = highlight(rh.seg, rh.id, p, ss.lang)
		}
		h.Explanation = rh.exp
		resp.Hits = append(resp.Hits, h)
	}
	if resp.Hits == nil {
		resp.Hits = []core.Hit{}
	}

	if len(p.Facets) > 0 {
		resp.Facets = ss.facets(matchedBySeg, p.Facets)
	}
	if total == 0 {
		resp.Suggestions = e.Suggest(segs, queryText(p.Query), defaultSuggestFields(e.Schema), 5)
	}
	resp.Stats = core.SearchStats{Total: total, TookMillis: time.Since(start).Milliseconds(), Shards: sh}
	if len(resp.Hits) > 0 {
		resp.Stats.MaxScore = resp.Hits[0].Score
	}
	resp.QueryID = fmt.Sprintf("q_%d", start.UnixNano())
	return resp, nil
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func externalID(seg *segment.Segment, id uint64) string {
	if sd, err := seg.Stored(id); err == nil && sd.ID != "" {
		return sd.ID
	}
	return strconv.FormatUint(id, 10)
}

func round(f float64) float64 { return math.Round(f*10000) / 10000 }

func sortHits(h []rawHit) {
	sort.SliceStable(h, func(i, j int) bool {
		if h[i].score == h[j].score {
			return h[i].id < h[j].id
		}
		return h[i].score > h[j].score
	})
}

func fuseRRF(bm []rawHit, ann []vecHit, k float64) []rawHit {
	if k <= 0 {
		k = 60
	}
	type hitKey struct {
		seg *segment.Segment
		id  uint64
	}
	scores := map[hitKey]float64{}
	byKey := map[hitKey]rawHit{}
	for i, h := range bm {
		hk := hitKey{h.seg, h.id}
		scores[hk] += rank.RRFScore(i+1, k)
		byKey[hk] = h
	}
	for i, h := range ann {
		hk := hitKey{h.seg, h.id}
		scores[hk] += rank.RRFScore(i+1, k)
		if _, ok := byKey[hk]; !ok {
			byKey[hk] = rawHit{seg: h.seg, id: h.id}
		}
	}
	out := make([]rawHit, 0, len(scores))
	for hk, s := range scores {
		h := byKey[hk]
		h.score = s
		out = append(out, h)
	}
	sortHits(out)
	return out
}

// Apply converts the request-level rerank knobs into the rank package weights.
func (r *Rerank) Apply(base float64, timestamp int64, popularity float64, now int64) float64 {
	if r == nil {
		return base
	}
	w := rank.RerankWeights{Recency: r.Recency, Popularity: r.Popularity, HalfLife: r.HalfLife}
	return w.Apply(base, timestamp, popularity, now)
}

func sortByFields(segs []*segment.Segment, hits []rawHit, specs []SortSpec) {
	type keyed struct {
		h    rawHit
		keys []float64
		strs []string
	}
	ks := make([]keyed, len(hits))
	for i, h := range hits {
		k := keyed{h: h}
		for _, sp := range specs {
			if sp.Field == "_score" || sp.Field == "score" {
				k.keys = append(k.keys, h.score)
				k.strs = append(k.strs, "")
				continue
			}
			if v, ok := h.seg.NumericValue(sp.Field, h.id); ok {
				k.keys = append(k.keys, v)
				k.strs = append(k.strs, "")
			} else if vals := h.seg.KeywordValues(h.id); vals != nil && len(vals[sp.Field]) > 0 {
				k.strs = append(k.strs, vals[sp.Field][0])
			} else {
				k.strs = append(k.strs, "")
			}
		}
		ks[i] = k
	}
	sort.SliceStable(ks, func(i, j int) bool {
		for n, sp := range specs {
			if n < len(ks[i].strs) && ks[i].strs[n] != "" {
				c := strings.Compare(ks[i].strs[n], ks[j].strs[n])
				if c != 0 {
					if sp.Desc {
						return c > 0
					}
					return c < 0
				}
				continue
			}
			a, b := 0.0, 0.0
			if n < len(ks[i].keys) {
				a = ks[i].keys[n]
			}
			if n < len(ks[j].keys) {
				b = ks[j].keys[n]
			}
			if a == b {
				continue
			}
			if sp.Desc {
				return a > b
			}
			return a < b
		}
		return ks[i].h.score > ks[j].h.score
	})
	for i := range ks {
		hits[i] = ks[i].h
	}
}

type allowScorer struct {
	child scorer
	allow map[uint64]bool
}
func (a *allowScorer) DocID() uint64 { return a.child.DocID() }
func (a *allowScorer) Next() bool {
	for a.child.Next() {
		if a.allow[a.child.DocID()] {
			return true
		}
	}
	return false
}
func (a *allowScorer) Advance(doc uint64) bool {
	if !a.child.Advance(doc) {
		return false
	}
	for {
		if a.allow[a.child.DocID()] {
			return true
		}
		if !a.child.Next() {
			return false
		}
	}
}
func (a *allowScorer) Score() float64 { return a.child.Score() }
func (a *allowScorer) MaxScore() float64 { return a.child.MaxScore() }
func (a *allowScorer) Explanation() core.Explanation { return a.child.Explanation() }

func (ss *searchState) compile(seg *segment.Segment, q Query) (scorer, error) {
	switch q.Kind {
	case "", "match_all":
		return newMatchAll(seg), nil
	case "match":
		if q.Field == "" {
			fields := ss.textFields()
			var children []scorer
			for _, f := range fields {
				s := ss.matchField(seg, f, q.Text, q.Operator, q.Boost)
				if s != nil {
					children = append(children, s)
				}
			}
			if len(children) == 0 {
				return nil, nil
			}
			if q.Operator == "and" {
				return newConj(children), nil
			}
			return newDisj(children), nil
		}
		f, ok := ss.schema.Field(q.Field)
		if !ok {
			return nil, nil
		}
		return ss.matchField(seg, f, q.Text, q.Operator, q.Boost), nil
	case "phrase":
		f, ok := ss.schema.Field(q.Field)
		if !ok {
			return nil, nil
		}
		terms := ss.expandTerms(f, q.Text, ss.lang)
		var children []*termScorer
		for _, term := range terms {
			ts := newTermScorer(ss, seg, f.Name, term, f.BoostOr(1)*boostOr(q.Boost))
			if ts == nil {
				return nil, nil
			}
			children = append(children, ts)
		}
		if len(children) == 0 {
			return nil, nil
		}
		return newPhrase(children), nil
	case "term":
		f, ok := ss.schema.Field(q.Field)
		if !ok {
			return nil, nil
		}
		v := q.Value
		if f.Type == core.TypeKeyword {
			v = strings.ToLower(v)
		}
		ts := newTermScorer(ss, seg, f.Name, v, f.BoostOr(1)*boostOr(q.Boost))
		if ts == nil {
			return nil, nil
		}
		return ts, nil
	case "terms":
		f, ok := ss.schema.Field(q.Field)
		if !ok {
			return nil, nil
		}
		var children []scorer
		for _, v := range q.Values {
			if f.Type == core.TypeKeyword {
				v = strings.ToLower(v)
			}
			if ts := newTermScorer(ss, seg, f.Name, v, f.BoostOr(1)); ts != nil {
				children = append(children, ts)
			}
		}
		return newDisj(children), nil
	case "prefix", "wildcard", "fuzzy":
		f, ok := ss.schema.Field(q.Field)
		if !ok {
			return nil, nil
		}
		pattern := q.Value
		if q.Kind == "fuzzy" {
			pattern = analyze.Fold(q.Value)
		} else {
			pattern = analyze.Fold(pattern)
		}
		var children []scorer
		for _, fld := range []core.Field{f} {
			for _, e := range seg.AllTerms(fld.Name) {
				match := false
				switch q.Kind {
				case "prefix":
					match = strings.HasPrefix(e.Term, pattern)
				case "wildcard":
					match = wildcardMatch(pattern, e.Term)
				case "fuzzy":
					d := q.Fuzziness
					if d <= 0 {
						d = 2
					}
					match = editDistance(pattern, e.Term) <= d
				}
				if match {
					if ts := newTermScorer(ss, seg, fld.Name, e.Term, fld.BoostOr(1)); ts != nil {
						children = append(children, ts)
					}
					if len(children) >= 64 {
						break
					}
				}
			}
		}
		return newDisj(children), nil
	case "range":
		ids := ss.rangeBitmap(seg, q.Field, q.Range)
		return newBitmapScorer(ids), nil
	case "bool":
		return ss.compileBool(seg, q)
	case "knn":
		return nil, nil
	case "must_not":
		return nil, nil
	}
	return nil, fmt.Errorf("unsupported query kind %q", q.Kind)
}

func boostOr(b float64) float64 {
	if b <= 0 {
		return 1
	}
	return b
}

func (ss *searchState) matchField(seg *segment.Segment, f core.Field, text, operator string, boost float64) scorer {
	terms := ss.expandTerms(f, text, ss.lang)
	if len(terms) == 0 {
		return nil
	}
	var children []scorer
	seen := map[string]bool{}
	for _, term := range terms {
		if seen[term] {
			continue
		}
		seen[term] = true
		if ts := newTermScorer(ss, seg, f.Name, term, f.BoostOr(1)*boostOr(boost)); ts != nil {
			children = append(children, ts)
		}
	}
	if len(children) == 0 {
		return nil
	}
	if operator == "and" {
		return newConj(children)
	}
	return newDisj(children)
}

func (ss *searchState) compileBool(seg *segment.Segment, q Query) (scorer, error) {
	var must []scorer
	var should []scorer
	exclude := map[uint64]bool{}
	for _, c := range q.Must {
		if c.Kind == "must_not" {
			for id := range ss.bitmap(seg, c) {
				exclude[id] = true
			}
			continue
		}
		s, err := ss.compile(seg, c)
		if err != nil {
			return nil, err
		}
		if s != nil {
			must = append(must, s)
		}
	}
	for _, c := range q.Filter {
		for id := range ss.bitmap(seg, c) {
			if _, ok := exclude[id]; ok {
				continue
			}
		}
		s, err := ss.compile(seg, c)
		if err != nil {
			return nil, err
		}
		if s != nil {
			must = append(must, s)
		}
	}
	shouldOnly := len(must) == 0
	for _, c := range q.Should {
		s, err := ss.compile(seg, c)
		if err != nil {
			return nil, err
		}
		if s != nil {
			should = append(should, s)
		}
	}
	for _, c := range q.MustNot {
		for id := range ss.bitmap(seg, c) {
			exclude[id] = true
		}
	}
	var positive scorer
	if len(must) > 0 {
		positive = newConj(must)
	} else if len(should) > 0 {
		if shouldOnly {
			positive = newDisj(should)
			should = nil
		} else {
			positive = newMatchAll(seg)
		}
	} else {
		positive = newMatchAll(seg)
	}
	return &boolScorer{positive: positive, exclude: exclude, optional: should}, nil
}

func (ss *searchState) bitmap(seg *segment.Segment, q Query) map[uint64]bool {
	out := map[uint64]bool{}
	switch q.Kind {
	case "match_all", "":
		for _, id := range seg.DocIDs() {
			if seg.Live(id) {
				out[id] = true
			}
		}
	case "term":
		f, ok := ss.schema.Field(q.Field)
		if !ok {
			return out
		}
		v := q.Value
		if f.Type == core.TypeKeyword {
			v = strings.ToLower(v)
		}
		if p, ok := seg.Lookup(f.Name, v); ok {
			for p.Next() {
				if seg.Live(p.DocID()) {
					out[p.DocID()] = true
				}
			}
		}
	case "terms":
		f, ok := ss.schema.Field(q.Field)
		if !ok {
			return out
		}
		for _, v := range q.Values {
			if f.Type == core.TypeKeyword {
				v = strings.ToLower(v)
			}
			if p, ok := seg.Lookup(f.Name, v); ok {
				for p.Next() {
					if seg.Live(p.DocID()) {
						out[p.DocID()] = true
					}
				}
			}
		}
	case "range":
		for _, id := range ss.rangeBitmap(seg, q.Field, q.Range) {
			out[id] = true
		}
	case "bool":
		var base map[uint64]bool
		clauses := append(append([]Query{}, q.Must...), q.Filter...)
		for _, c := range clauses {
			m := ss.bitmap(seg, c)
			if base == nil {
				base = map[uint64]bool{}
				for id := range m {
					base[id] = true
				}
				continue
			}
			for id := range base {
				if !m[id] {
					delete(base, id)
				}
			}
		}
		if base == nil {
			base = map[uint64]bool{}
			if len(q.Should) > 0 {
				for _, c := range q.Should {
					for id := range ss.bitmap(seg, c) {
						base[id] = true
					}
				}
			} else {
				for _, id := range seg.DocIDs() {
					if seg.Live(id) {
						base[id] = true
					}
				}
			}
		}
		for _, c := range q.MustNot {
			for id := range ss.bitmap(seg, c) {
				delete(base, id)
			}
		}
		return base
	default:
		sc, err := ss.compile(seg, q)
		if err == nil && sc != nil {
			for sc.Next() {
				out[sc.DocID()] = true
			}
		}
	}
	return out
}

func (ss *searchState) rangeBitmap(seg *segment.Segment, field string, r Range) []uint64 {
	var out []uint64
	for _, id := range seg.DocIDs() {
		if !seg.Live(id) {
			continue
		}
		v, ok := seg.NumericValue(field, id)
		if !ok {
			continue
		}
		if r.Gte != nil && v < *r.Gte {
			continue
		}
		if r.Gt != nil && v <= *r.Gt {
			continue
		}
		if r.Lte != nil && v > *r.Lte {
			continue
		}
		if r.Lt != nil && v >= *r.Lt {
			continue
		}
		out = append(out, id)
	}
	return out
}

func (ss *searchState) facets(matched map[*segment.Segment][]uint64, fields []string) []core.Facet {
	var out []core.Facet
	for _, field := range fields {
		f, ok := ss.schema.Field(field)
		if !ok {
			continue
		}
		if f.Type == core.TypeKeyword {
			counts := map[string]int{}
			for _, seg := range ss.segs {
				for _, id := range matched[seg] {
					for _, v := range seg.KeywordValues(id)[field] {
						counts[v]++
					}
				}
			}
			buckets := make([]core.FacetBucket, 0, len(counts))
			for k, v := range counts {
				buckets = append(buckets, core.FacetBucket{Key: k, Count: v})
			}
			sort.Slice(buckets, func(i, j int) bool {
				if buckets[i].Count == buckets[j].Count {
					return buckets[i].Key < buckets[j].Key
				}
				return buckets[i].Count > buckets[j].Count
			})
			if len(buckets) > 20 {
				buckets = buckets[:20]
			}
			out = append(out, core.Facet{Field: field, Buckets: buckets})
		} else if f.Type == core.TypeInt || f.Type == core.TypeFloat || f.Type == core.TypeDate {
			st := core.FacetStats{}
			first := true
			for _, seg := range ss.segs {
				for _, id := range matched[seg] {
					if v, ok := seg.NumericValue(field, id); ok {
						if first {
							st.Min, st.Max = v, v
							first = false
						}
						if v < st.Min {
							st.Min = v
						}
						if v > st.Max {
							st.Max = v
						}
						st.Sum += v
						st.Count++
					}
				}
			}
			if st.Count > 0 {
				st.Avg = st.Sum / float64(st.Count)
			}
			out = append(out, core.Facet{Field: field, Stats: &st})
		}
	}
	return out
}

func queryText(q Query) string {
	switch q.Kind {
	case "match", "phrase":
		return q.Text
	case "bool":
		var parts []string
		for _, c := range append(append(append([]Query{}, q.Must...), q.Should...), q.Filter...) {
			if t := queryText(c); t != "" {
				parts = append(parts, t)
			}
		}
		return strings.Join(parts, " ")
	}
	return q.Value
}

func defaultSuggestFields(s core.Schema) []string {
	var out []string
	for _, f := range s.Fields {
		if f.Type == core.TypeText {
			out = append(out, f.Name)
			if len(out) >= 2 {
				break
			}
		}
	}
	return out
}

func maskSource(m map[string]any, fields []string) map[string]any {
	if len(fields) == 0 {
		return m
	}
	out := map[string]any{}
	for _, f := range fields {
		if v, ok := m[f]; ok {
			out[f] = v
		}
	}
	return out
}

// Suggest implements did-you-mean by scanning terms close to the query tokens,
// plus prefix completions for the last token.
func (e *Engine) Suggest(segs []*segment.Segment, text string, fields []string, limit int) []core.Suggestion {
	if limit <= 0 {
		limit = 5
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	lang := analyze.Detect(text)
	an := analyze.For(lang, "auto")
	toks := an.Analyze(text)
	if len(toks) == 0 {
		return nil
	}
	scores := map[string]float64{}
	for _, seg := range segs {
		for _, field := range fields {
			for _, tk := range toks {
				prefix := []rune(tk.Term)
				pfx := ""
				if len(prefix) > 1 {
					pfx = string(prefix[:1])
				}
				for _, te := range seg.AllTerms(field) {
					if pfx != "" && !strings.HasPrefix(te.Term, pfx) {
						continue
					}
					d := editDistance(tk.Term, te.Term)
					if d > 0 && d <= 2 {
						scores[te.Term] += float64(te.DF) / float64(d)
					}
					if strings.HasPrefix(te.Term, tk.Term) && te.Term != tk.Term {
						scores[te.Term] += float64(te.DF) * 0.5
					}
				}
			}
		}
	}
	out := make([]core.Suggestion, 0, len(scores))
	for t, s := range scores {
		out = append(out, core.Suggestion{Text: t, Score: s, Kind: "term"})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score == out[j].Score {
			return out[i].Text < out[j].Text
		}
		return out[i].Score > out[j].Score
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// Autocomplete returns prefix completions ordered by document frequency.
func (e *Engine) Autocomplete(segs []*segment.Segment, prefix, field string, limit int) []core.Suggestion {
	if limit <= 0 {
		limit = 10
	}
	prefix = analyze.Fold(prefix)
	counts := map[string]int{}
	for _, seg := range segs {
		for _, te := range seg.Terms(field, prefix, 200) {
			counts[te.Term] += te.DF
		}
	}
	out := make([]core.Suggestion, 0, len(counts))
	for t, c := range counts {
		out = append(out, core.Suggestion{Text: t, Score: float64(c), Kind: "completion"})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score == out[j].Score {
			return out[i].Text < out[j].Text
		}
		return out[i].Score > out[j].Score
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func highlight(seg *segment.Segment, id uint64, p Params, lang string) map[string]string {
	sd, err := seg.Stored(id)
	if err != nil {
		return nil
	}
	fields := p.HighlightFields
	if len(fields) == 0 {
		fields = []string{"title", "body"}
	}
	terms := map[string]bool{}
	for _, tk := range analyze.For(lang, "auto").Analyze(queryText(p.Query)) {
		if len([]rune(tk.Surface)) >= 2 {
			terms[strings.ToLower(tk.Surface)] = true
		}
	}
	out := map[string]string{}
	for _, f := range fields {
		v, ok := sd.Fields[f]
		if !ok {
			continue
		}
		text, ok := v.(string)
		if !ok || text == "" {
			continue
		}
		if s := makeSnippet(text, terms); s != "" {
			out[f] = s
		}
	}
	return out
}

func makeSnippet(text string, terms map[string]bool) string {
	low := strings.ToLower(text)
	best := -1
	for t := range terms {
		if i := strings.Index(low, t); i >= 0 {
			if best < 0 || i < best {
				best = i
			}
		}
	}
	if best < 0 {
		return ""
	}
	start := best - 60
	if start < 0 {
		start = 0
	}
	end := best + 160
	if end > len(text) {
		end = len(text)
	}
	// Avoid splitting UTF-8 runes.
	for start > 0 && !utf8Start(text[start]) {
		start--
	}
	for end < len(text) && !utf8Start(text[end]) {
		end++
	}
	frag := text[start:end]
	if start > 0 {
		frag = "…" + frag
	}
	if end < len(text) {
		frag += "…"
	}
	esc := html.EscapeString(frag)
	for t := range terms {
		re := regexpQuote(t)
		esc = regexpReplaceInsensitive(esc, re, "<mark>$0</mark>")
	}
	return esc
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

func regexpQuote(s string) string {
	repl := []string{"\\", "/", ".", "*", "+", "?", "(", ")", "|", "[", "]", "{", "}", "^", "$"}
	out := s
	for _, r := range repl {
		out = strings.ReplaceAll(out, r, "\\"+r)
	}
	return out
}

func regexpReplaceInsensitive(s, pattern, repl string) string {
	// A tiny case-insensitive replace for already-escaped literals.
	low := strings.ToLower(s)
	plow := strings.ToLower(strings.TrimSuffix(pattern, ""))
	var b strings.Builder
	for {
		i := strings.Index(low, plow)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i])
		b.WriteString(strings.ReplaceAll(repl, "$0", s[i:i+len(plow)]))
		s = s[i+len(plow):]
		low = low[i+len(plow):]
	}
}



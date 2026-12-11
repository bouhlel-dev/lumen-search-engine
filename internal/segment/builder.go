package segment

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/lumen-search/lumen/internal/analyze"
	"github.com/lumen-search/lumen/internal/core"
)

const formatVersion = 1

type InputDoc struct {
	ID         uint64
	ExternalID string
	Fields     map[string]any
	Tenant     string
	Lang       string
	Timestamp  int64
	Popularity float64
	Vector     []float32
}

type FieldStats struct {
	Docs     int64   `json:"docs"`
	TotalLen int64   `json:"total_len,omitempty"`
	Sum      float64 `json:"sum,omitempty"`
	Min      float64 `json:"min,omitempty"`
	Max      float64 `json:"max,omitempty"`
}

type Meta struct {
	ID         string                `json:"id"`
	Version    int                   `json:"format_version"`
	NumDocs    int                   `json:"num_docs"`
	MinID      uint64                `json:"min_id"`
	MaxID      uint64                `json:"max_id"`
	Created    int64                 `json:"create_time"`
	Fields     map[string]FieldStats `json:"fields"`
	Langs      map[string]int        `json:"langs"`
	TermCount  int                   `json:"term_count"`
	VectorDim  int                   `json:"vector_dim,omitempty"`
	Files      map[string]int64      `json:"files"`
}

type TermEntry struct {
	Field      string
	Term       string
	DF         int
	TotalTF    int
	MaxTF      int
	MaxDL      int
	Blocks     int
	Offset     int64
	SkipOffset int64
}

type termPostings struct {
	field string
	term  string
	ids   []uint64
	tfs   []int32
	dls   []int32
	poss  [][]int32
}

type ColumnKind byte

const (
	ColKeyword ColumnKind = 's'
	ColNumeric ColumnKind = 'n'
	ColVector  ColumnKind = 'v'
)

type Column struct {
	Name    string
	Kind    ColumnKind
	Dict    []string
	PerDoc  [][]string // materialised keyword values (small segments)
	Numeric []float64
	Present []bool
	Dim     int
	Vecs    [][]float32
}

type StoredDoc struct {
	ID         string         `json:"id"`
	Tenant     string         `json:"tenant,omitempty"`
	Lang       string         `json:"lang,omitempty"`
	Timestamp  int64          `json:"timestamp,omitempty"`
	Popularity float64        `json:"popularity,omitempty"`
	Fields     map[string]any `json:"fields"`
}

// Build writes an immutable segment and returns an opened reader. Documents
// must have unique, monotonically increasing IDs (the caller guarantees it).
func Build(dir string, schema core.Schema, docs []InputDoc) (*Segment, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	sort.Slice(docs, func(i, j int) bool { return docs[i].ID < docs[j].ID })
	id := filepath.Base(dir)
	meta := Meta{
		ID: id, Version: formatVersion, NumDocs: len(docs), Created: time.Now().UnixMilli(),
		Fields: map[string]FieldStats{}, Langs: map[string]int{}, VectorDim: schema.VectorDim,
	}
	terms := map[[2]string]*termPostings{}
	kwCols := map[string]*Column{}
	numCols := map[string]*Column{}
	sw := newStoredBuilder(dir)
	var vecCol *Column
	if schema.VectorDim > 0 {
		vecCol = &Column{Name: "embedding", Kind: ColVector, Dim: schema.VectorDim}
	}

	for _, f := range schema.Fields {
		if f.HasDocValues() {
			switch f.Type {
			case core.TypeKeyword:
				kwCols[f.Name] = &Column{Name: f.Name, Kind: ColKeyword}
			case core.TypeInt, core.TypeFloat, core.TypeDate:
				numCols[f.Name] = &Column{Name: f.Name, Kind: ColNumeric}
			case core.TypeBool:
				numCols[f.Name] = &Column{Name: f.Name, Kind: ColNumeric}
			}
		}
		if f.Type == core.TypeVector && f.HasDocValues() && schema.VectorDim > 0 {
			vecCol = &Column{Name: f.Name, Kind: ColVector, Dim: schema.VectorDim}
		}
	}
	vecFields := map[string]bool{}
	for _, f := range schema.Fields {
		if f.Type == core.TypeVector {
			vecFields[f.Name] = true
		}
	}

	for di, d := range docs {
		meta.Langs[normalizeLang(d.Lang)]++
		if di == 0 || d.ID < meta.MinID {
			meta.MinID = d.ID
		}
		if d.ID > meta.MaxID {
			meta.MaxID = d.ID
		}
		src := StoredDoc{ID: d.ExternalID, Tenant: d.Tenant, Lang: d.Lang, Timestamp: d.Timestamp, Popularity: d.Popularity, Fields: map[string]any{}}
		for name, v := range d.Fields {
			if vecFields[name] {
				continue
			}
			src.Fields[name] = v
		}
		// Stored source is kept for merges; the API applies field masks.
		if err := sw.add(src); err != nil {
			return nil, err
		}

		for _, f := range schema.Fields {
			vals := docValues(d.Fields, f.Name)
			if len(vals) == 0 {
				continue
			}
			switch f.Type {
			case core.TypeText:
				lang := d.Lang
				if lang == "" {
					lang = f.Lang
				}
				if lang == "" {
					lang = schema.DefaultLang
				}
				if lang == "auto" {
					lang = ""
				}
				an := analyze.For(lang, f.Analyzer)
				var toks []analyze.Token
				for _, val := range vals {
					text, ok := core.AsString(val)
					if !ok {
						continue
					}
					useLang := lang
					if f.Analyzer == "auto" || f.Analyzer == "" {
						useLang = analyze.Detect(text)
						an = analyze.For(useLang, "auto")
					}
					toks = append(toks, an.Analyze(text)...)
				}
				tokenCount := len(toks)
				for _, t := range toks {
					addTerm(terms, f.Name, t.Term, d.ID, int32(t.Position), int32(tokenCount))
				}
				st := meta.Fields[f.Name]
				st.Docs++
				st.TotalLen += int64(tokenCount)
				meta.Fields[f.Name] = st
			case core.TypeKeyword:
				if col := kwCols[f.Name]; col != nil {
					for _, val := range vals {
						s, ok := core.AsString(val)
						if !ok {
							continue
						}
						col.PerDocAppend(di, s)
						addTerm(terms, f.Name, strings.ToLower(s), d.ID, 0, 1)
					}
				}
			case core.TypeInt, core.TypeFloat, core.TypeDate, core.TypeBool:
				if col := numCols[f.Name]; col != nil {
					for _, val := range vals {
						n, ok := core.AsFloat(val)
						if !ok {
							continue
						}
						col.AppendNumeric(di, n)
						st := meta.Fields[f.Name]
						if st.Docs == 0 {
							st.Min, st.Max = n, n
						} else {
							if n < st.Min {
								st.Min = n
							}
							if n > st.Max {
								st.Max = n
							}
						}
						st.Docs++
						st.Sum += n
						meta.Fields[f.Name] = st
					}
				}
			}
		}
		if vecCol != nil {
			vec := d.Vector
			if len(vec) == 0 {
				if v, ok := d.Fields["embedding"].([]float32); ok {
					vec = v
				}
			}
			if len(vec) > 0 {
				if len(vec) != vecCol.Dim {
					return nil, fmt.Errorf("doc %s: vector dim %d != schema dim %d", d.ExternalID, len(vec), vecCol.Dim)
				}
				vecCol.AppendVector(di, vec)
			}
		}
	}
	if err := sw.finalize(); err != nil {
		return nil, err
	}

	// Finalise term postings and write postings.bin.
	keys := make([][2]string, 0, len(terms))
	for k := range terms {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i][0] != keys[j][0] {
			return keys[i][0] < keys[j][0]
		}
		return keys[i][1] < keys[j][1]
	})
	var postings []byte
	entries := make([]TermEntry, 0, len(keys))
	for _, k := range keys {
		tp := terms[k]
		blob, skip, blocks, maxTF, maxDL := encodePostings(tp)
		off := int64(len(postings))
		postings = append(postings, blob...)
		skipOff := int64(len(postings))
		postings = append(postings, skip...)
		totalTF := 0
		for _, tf := range tp.tfs {
			totalTF += int(tf)
		}
		entries = append(entries, TermEntry{
			Field: tp.field, Term: tp.term, DF: len(tp.ids), TotalTF: totalTF,
			MaxTF: maxTF, MaxDL: maxDL, Blocks: blocks, Offset: off, SkipOffset: skipOff,
		})
	}
	if err := os.WriteFile(filepath.Join(dir, "postings.bin"), postings, 0o644); err != nil {
		return nil, err
	}
	termsBlob := encodeTerms(entries)
	if err := os.WriteFile(filepath.Join(dir, "terms.bin"), termsBlob, 0o644); err != nil {
		return nil, err
	}
	meta.TermCount = len(entries)

	// Doc values, stored fields, vectors, docs list.
	var cols []*Column
	for _, c := range kwCols {
		cols = append(cols, c)
	}
	for _, c := range numCols {
		cols = append(cols, c)
	}
	if vecCol != nil {
		cols = append(cols, vecCol)
	}
	dv := encodeColumns(cols, len(docs), docs)
	if err := os.WriteFile(filepath.Join(dir, "docvalues.bin"), dv, 0o644); err != nil {
		return nil, err
	}
	
	vecBlob := encodeVectors(vecCol, len(docs), docs)
	if err := os.WriteFile(filepath.Join(dir, "vectors.bin"), vecBlob, 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "deleted.bin"), []byte("LDEL\x01\x00"), 0o644); err != nil {
		return nil, err
	}
	docIDs := make([]uint64, len(docs))
	for i, d := range docs {
		docIDs[i] = d.ID
	}
	db := []byte("LDOC\x01")
	db = putUvarint(db, uint64(len(docIDs)))
	for _, id := range docIDs {
		db = putUvarint(db, id)
	}
	if err := os.WriteFile(filepath.Join(dir, "docs.bin"), db, 0o644); err != nil {
		return nil, err
	}
	// field length stats are already emitted via total_len; Min/Max for text
	// are intentionally absent (BM25 only needs totals).
	meta.Files = fileSizes(dir)
	b, _ := json.MarshalIndent(meta, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), append(b, '\n'), 0o644); err != nil {
		return nil, err
	}
	return Open(dir)
}

func normalizeLang(l string) string {
	if l == "" {
		return "en"
	}
	return analyze.NormalizeLang(l)
}

func docValues(fields map[string]any, name string) []any {
	v, ok := fields[name]
	if !ok {
		return nil
	}
	switch x := v.(type) {
	case []any:
		return x
	case []string:
		out := make([]any, len(x))
		for i := range x {
			out[i] = x[i]
		}
		return out
	case nil:
		return nil
	default:
		return []any{x}
	}
}

func addTerm(terms map[[2]string]*termPostings, field, term string, id uint64, pos, dl int32) {
	if term == "" {
		return
	}
	k := [2]string{field, term}
	tp := terms[k]
	if tp == nil {
		tp = &termPostings{field: field, term: term}
		terms[k] = tp
	}
	if n := len(tp.ids); n > 0 && tp.ids[n-1] == id {
		tp.tfs[n-1]++
		tp.poss[n-1] = append(tp.poss[n-1], pos)
		if dl > tp.dls[n-1] {
			tp.dls[n-1] = dl
		}
		return
	}
	tp.ids = append(tp.ids, id)
	tp.tfs = append(tp.tfs, 1)
	tp.dls = append(tp.dls, dl)
	tp.poss = append(tp.poss, []int32{pos})
}

func encodePostings(tp *termPostings) (blob, skip []byte, blocks, maxTF, maxDL int) {
	const blockSize = 128
	n := len(tp.ids)
	type blockInfo struct {
		off    uint64
		first  uint64
		maxTF  uint64
		maxDL  uint64
	}
	var infos []blockInfo
	for start := 0; start < n; start += blockSize {
		end := start + blockSize
		if end > n {
			end = n
		}
		count := end - start
		b := putUvarint(nil, uint64(count))
		b = putUvarint(b, tp.ids[start])
		deltas := make([]uint64, count-1)
		for i := 1; i < count; i++ {
			deltas[i-1] = tp.ids[start+i] - tp.ids[start+i-1]
		}
		var maxDelta uint64
		for _, d := range deltas {
			if d > maxDelta {
				maxDelta = d
			}
		}
		w := bitsFor(maxDelta)
		b = append(b, byte(w))
		b = append(b, packU64(deltas, w)...)
		var btf uint64
		for i := 0; i < count; i++ {
			if uint64(tp.tfs[start+i]) > btf {
				btf = uint64(tp.tfs[start+i])
			}
		}
		tw := bitsFor(btf)
		b = append(b, byte(tw))
		tfs := make([]uint64, count)
		for i := 0; i < count; i++ {
			tfs[i] = uint64(tp.tfs[start+i])
		}
		b = append(b, packU64(tfs, tw)...)
		var bdl uint64
		for i := 0; i < count; i++ {
			if uint64(tp.dls[start+i]) > bdl {
				bdl = uint64(tp.dls[start+i])
			}
		}
		dw := bitsFor(bdl)
		b = append(b, byte(dw))
		dls := make([]uint64, count)
		for i := 0; i < count; i++ {
			dls[i] = uint64(tp.dls[start+i])
		}
		b = append(b, packU64(dls, dw)...)
		for i := 0; i < count; i++ {
			poss := tp.poss[start+i]
			b = putUvarint(b, uint64(len(poss)))
			if len(poss) == 0 {
				continue
			}
			d := make([]uint64, len(poss))
			prev := int32(0)
			var mx uint64
			for j, p := range poss {
				d[j] = uint64(p - prev)
				prev = p
				if d[j] > mx {
					mx = d[j]
				}
			}
			pw := bitsFor(mx)
			b = append(b, byte(pw))
			b = append(b, packU64(d, pw)...)
		}
		mTF, mDL := uint64(0), uint64(0)
		for i := 0; i < count; i++ {
			if uint64(tp.tfs[start+i]) > mTF {
				mTF = uint64(tp.tfs[start+i])
			}
			if uint64(tp.dls[start+i]) > mDL {
				mDL = uint64(tp.dls[start+i])
			}
		}
		b = putUvarint(b, mTF)
		b = putUvarint(b, mDL)
		infos = append(infos, blockInfo{off: uint64(len(blob)), first: tp.ids[start], maxTF: mTF, maxDL: mDL})
		blob = append(blob, b...)
		if int(mTF) > maxTF {
			maxTF = int(mTF)
		}
		if int(mDL) > maxDL {
			maxDL = int(mDL)
		}
	}
	skip = putUvarint(nil, uint64(len(infos)))
	for _, bi := range infos {
		skip = putUvarint(skip, bi.off)
		skip = putUvarint(skip, bi.first)
		skip = putUvarint(skip, bi.maxTF)
		skip = putUvarint(skip, bi.maxDL)
	}
	return blob, skip, len(infos), maxTF, maxDL
}

func encodeTerms(entries []TermEntry) []byte {
	b := []byte("LTRM")
	b = append(b, formatVersion)
	b = putUvarint(b, uint64(len(entries)))
	const block = 64
	for start := 0; start < len(entries); start += block {
		end := start + block
		if end > len(entries) {
			end = len(entries)
		}
		b = putUvarint(b, uint64(end-start))
		prev := ""
		for i := start; i < end; i++ {
			e := entries[i]
			key := e.Field + "\x00" + e.Term
			common := 0
			if i > start {
				for common < len(prev) && common < len(key) && prev[common] == key[common] {
					common++
				}
			}
			b = putUvarint(b, uint64(common))
			b = putString(b, key[common:])
			prev = key
		}
		for i := start; i < end; i++ {
			e := entries[i]
			b = putUvarint(b, uint64(e.DF))
			b = putUvarint(b, uint64(e.TotalTF))
			b = putUvarint(b, uint64(e.MaxTF))
			b = putUvarint(b, uint64(e.MaxDL))
			b = putUvarint(b, uint64(e.Blocks))
			b = putUvarint(b, uint64(e.Offset))
			b = putUvarint(b, uint64(e.SkipOffset))
		}
	}
	return b
}

func encodeColumns(cols []*Column, n int, docs []InputDoc) []byte {
	b := []byte("LDVL")
	b = append(b, formatVersion)
	b = putUvarint(b, uint64(len(cols)))
	for _, c := range cols {
		b = putString(b, c.Name)
		b = append(b, byte(c.Kind))
		b = putUvarint(b, uint64(n))
		switch c.Kind {
		case ColKeyword:
			dict := []string{}
			idx := map[string]uint32{}
			for _, vals := range c.PerDoc {
				for _, v := range vals {
					if _, ok := idx[v]; !ok {
						idx[v] = uint32(len(dict))
						dict = append(dict, v)
					}
				}
			}
			b = putUvarint(b, uint64(len(dict)))
			for _, s := range dict {
				b = putString(b, s)
			}
			for i := 0; i < n; i++ {
				var vals []string
				if i < len(c.PerDoc) {
					vals = c.PerDoc[i]
				}
				b = putUvarint(b, uint64(len(vals)))
				for _, v := range vals {
					b = putUvarint(b, uint64(idx[v]))
				}
			}
		case ColNumeric:
			present := make([]byte, (n+7)/8)
			for i := 0; i < n; i++ {
				if i < len(c.Present) && c.Present[i] {
					present[i/8] |= 1 << (i % 8)
				}
			}
			b = append(b, present...)
			for i := 0; i < n; i++ {
				v := 0.0
				if i < len(c.Numeric) {
					v = c.Numeric[i]
				}
				var tmp [8]byte
				binary.LittleEndian.PutUint64(tmp[:], math.Float64bits(v))
				b = append(b, tmp[:]...)
			}
		case ColVector:
			b = putUvarint(b, uint64(c.Dim))
			for i := 0; i < n; i++ {
				var vec []float32
				if i < len(c.Vecs) {
					vec = c.Vecs[i]
				}
				if len(vec) == 0 {
					b = append(b, 0)
					continue
				}
				b = append(b, 1)
				for _, f := range vec {
					var tmp [4]byte
					binary.LittleEndian.PutUint32(tmp[:], math.Float32bits(f))
					b = append(b, tmp[:]...)
				}
			}
		}
	}
	return b
}

func encodeVectors(c *Column, n int, docs []InputDoc) []byte {
	dim := 0
	if c != nil {
		dim = c.Dim
	}
	b := []byte("LVEC")
	b = append(b, formatVersion)
	b = putUvarint(b, uint64(dim))
	b = putUvarint(b, uint64(n))
	for i := 0; i < n; i++ {
		var vec []float32
		if i < len(docs) {
			vec = docs[i].Vector
			if len(vec) == 0 {
				if v, ok := docs[i].Fields["embedding"].([]float32); ok {
					vec = v
				}
			}
		}
		if len(vec) != dim {
			b = append(b, 0)
			continue
		}
		b = append(b, 1)
		for _, f := range vec {
			var tmp [4]byte
			binary.LittleEndian.PutUint32(tmp[:], math.Float32bits(f))
			b = append(b, tmp[:]...)
		}
	}
	return b
}

func (c *Column) PerDocAppend(i int, s string) {
	for len(c.PerDoc) <= i {
		c.PerDoc = append(c.PerDoc, nil)
	}
	c.PerDoc[i] = append(c.PerDoc[i], s)
}

func (c *Column) AppendNumeric(i int, v float64) {
	for len(c.Numeric) <= i {
		c.Numeric = append(c.Numeric, 0)
		c.Present = append(c.Present, false)
	}
	c.Numeric[i] = v
	c.Present[i] = true
}

func (c *Column) AppendVector(i int, v []float32) {
	for len(c.Vecs) <= i {
		c.Vecs = append(c.Vecs, nil)
	}
	c.Vecs[i] = v
}

type storedBuilder struct {
	dir     string
	entries [][2]uint64
	blob    []byte
	enc     *zstd.Encoder
}

func newStoredBuilder(dir string) *storedBuilder {
	enc, _ := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault))
	return &storedBuilder{dir: dir, enc: enc}
}

func (b *storedBuilder) add(d StoredDoc) error {
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}
	comp := b.enc.EncodeAll(raw, nil)
	b.entries = append(b.entries, [2]uint64{uint64(len(b.blob)), uint64(len(comp))})
	b.blob = append(b.blob, comp...)
	return nil
}

func (b *storedBuilder) finalize() error {
	b.enc.Close()
	out := []byte("LSTO")
	out = append(out, formatVersion)
	out = putUvarint(out, uint64(len(b.entries)))
	for _, e := range b.entries {
		out = putUvarint(out, e[0])
		out = putUvarint(out, e[1])
	}
	out = append(out, b.blob...)
	return os.WriteFile(filepath.Join(b.dir, "stored.bin"), out, 0o644)
}

func fileSizes(dir string) map[string]int64 {
	m := map[string]int64{}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		if info, err := e.Info(); err == nil {
			m[e.Name()] = info.Size()
		}
	}
	return m
}


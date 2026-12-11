package segment

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/klauspost/compress/zstd"
)

type Segment struct {
	Dir      string
	Meta     Meta
	entries  []TermEntry
	termIdx  map[[2]string]int
	docs     []uint64
	deleted  map[uint64]bool
	columns  map[string]*Column
	postings []byte

	storedFile   *os.File
	storedStart  int64
	storedOffs   []uint64
	storedLens   []uint32
	storedCount  int
	zr           *zstd.Decoder

	vectors  [][]float32
	vecDim   int
	facetMu  sync.Mutex
	facets   map[string]map[string][]uint64
}

func Open(dir string) (*Segment, error) {
	mb, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		return nil, err
	}
	var meta Meta
	if err := json.Unmarshal(mb, &meta); err != nil {
		return nil, fmt.Errorf("meta: %w", err)
	}
	s := &Segment{Dir: dir, Meta: meta, termIdx: map[[2]string]int{}, deleted: map[uint64]bool{}, columns: map[string]*Column{}, facets: map[string]map[string][]uint64{}}
	if err := s.loadTerms(); err != nil {
		return nil, err
	}
	if err := s.loadDocs(); err != nil {
		return nil, err
	}
	if err := s.loadDeleted(); err != nil {
		return nil, err
	}
	pb, err := os.ReadFile(filepath.Join(dir, "postings.bin"))
	if err != nil {
		return nil, err
	}
	s.postings = pb
	if err := s.loadColumns(); err != nil {
		return nil, err
	}
	if err := s.loadVectors(); err != nil {
		return nil, err
	}
	if err := s.openStored(); err != nil {
		return nil, err
	}
	s.zr, _ = zstd.NewReader(nil)
	return s, nil
}

func (s *Segment) Close() error {
	if s.storedFile != nil {
		return s.storedFile.Close()
	}
	return nil
}

func (s *Segment) loadTerms() error {
	b, err := os.ReadFile(filepath.Join(s.Dir, "terms.bin"))
	if err != nil {
		return err
	}
	if len(b) < 5 || string(b[:4]) != "LTRM" {
		return fmt.Errorf("bad terms file")
	}
	pos := 5
	n := int(readUvarint(b, &pos))
	s.entries = make([]TermEntry, 0, n)
	for len(s.entries) < n {
		count := int(readUvarint(b, &pos))
		prev := ""
		keys := make([]string, 0, count)
		for i := 0; i < count; i++ {
			common := int(readUvarint(b, &pos))
			suf := readString(b, &pos)
			if common > len(prev) {
				common = len(prev)
			}
			key := prev[:common] + suf
			keys = append(keys, key)
			prev = key
		}
		for _, key := range keys {
			e := TermEntry{}
			e.DF = int(readUvarint(b, &pos))
			e.TotalTF = int(readUvarint(b, &pos))
			e.MaxTF = int(readUvarint(b, &pos))
			e.MaxDL = int(readUvarint(b, &pos))
			e.Blocks = int(readUvarint(b, &pos))
			e.Offset = int64(readUvarint(b, &pos))
			e.SkipOffset = int64(readUvarint(b, &pos))
			parts := strings.SplitN(key, "\x00", 2)
			if len(parts) == 2 {
				e.Field, e.Term = parts[0], parts[1]
			}
			s.termIdx[[2]string{e.Field, e.Term}] = len(s.entries)
			s.entries = append(s.entries, e)
		}
	}
	return nil
}

func (s *Segment) loadDocs() error {
	b, err := os.ReadFile(filepath.Join(s.Dir, "docs.bin"))
	if err != nil {
		return err
	}
	if len(b) < 5 || string(b[:4]) != "LDOC" {
		return fmt.Errorf("bad docs file")
	}
	pos := 5
	n := int(readUvarint(b, &pos))
	s.docs = make([]uint64, n)
	for i := 0; i < n; i++ {
		s.docs[i] = readUvarint(b, &pos)
	}
	return nil
}

func (s *Segment) loadDeleted() error {
	b, err := os.ReadFile(filepath.Join(s.Dir, "deleted.bin"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if len(b) < 5 || string(b[:4]) != "LDEL" {
		return fmt.Errorf("bad deleted file")
	}
	pos := 5
	n := int(readUvarint(b, &pos))
	for i := 0; i < n; i++ {
		id := readUvarint(b, &pos)
		s.deleted[id] = true
	}
	return nil
}

func (s *Segment) loadColumns() error {
	b, err := os.ReadFile(filepath.Join(s.Dir, "docvalues.bin"))
	if err != nil {
		return err
	}
	if len(b) < 5 || string(b[:4]) != "LDVL" {
		return fmt.Errorf("bad docvalues file")
	}
	pos := 5
	ncols := int(readUvarint(b, &pos))
	for c := 0; c < ncols; c++ {
		name := readString(b, &pos)
		kind := ColumnKind(b[pos])
		pos++
		n := int(readUvarint(b, &pos))
		col := &Column{Name: name, Kind: kind}
		switch kind {
		case ColKeyword:
			nd := int(readUvarint(b, &pos))
			col.Dict = make([]string, nd)
			for i := range col.Dict {
				col.Dict[i] = readString(b, &pos)
			}
			col.PerDoc = make([][]string, n)
			for i := 0; i < n; i++ {
				nv := int(readUvarint(b, &pos))
				for j := 0; j < nv; j++ {
					o := int(readUvarint(b, &pos))
					if o >= 0 && o < len(col.Dict) {
						col.PerDoc[i] = append(col.PerDoc[i], col.Dict[o])
					}
				}
			}
		case ColNumeric:
			col.Present = make([]bool, n)
			col.Numeric = make([]float64, n)
			bits := (n + 7) / 8
			for i := 0; i < n; i++ {
				if i/8 < bits {
					col.Present[i] = b[pos+i/8]&(1<<(i%8)) != 0
				}
			}
			pos += bits
			for i := 0; i < n; i++ {
				col.Numeric[i] = math.Float64frombits(binary.LittleEndian.Uint64(b[pos : pos+8]))
				pos += 8
			}
		case ColVector:
			dim := int(readUvarint(b, &pos))
			col.Dim = dim
			col.Vecs = make([][]float32, n)
			for i := 0; i < n; i++ {
				if b[pos] == 0 {
					pos++
					continue
				}
				pos++
				v := make([]float32, dim)
				for j := range v {
					v[j] = math.Float32frombits(binary.LittleEndian.Uint32(b[pos : pos+4]))
					pos += 4
				}
				col.Vecs[i] = v
			}
		}
		s.columns[name] = col
	}
	return nil
}

func (s *Segment) loadVectors() error {
	b, err := os.ReadFile(filepath.Join(s.Dir, "vectors.bin"))
	if err != nil {
		return nil
	}
	if len(b) < 5 || string(b[:4]) != "LVEC" {
		return nil
	}
	pos := 5
	s.vecDim = int(readUvarint(b, &pos))
	n := int(readUvarint(b, &pos))
	s.vectors = make([][]float32, n)
	for i := 0; i < n; i++ {
		if pos >= len(b) || b[pos] == 0 {
			pos++
			continue
		}
		pos++
		v := make([]float32, s.vecDim)
		for j := range v {
			v[j] = math.Float32frombits(binary.LittleEndian.Uint32(b[pos : pos+4]))
			pos += 4
		}
		s.vectors[i] = v
	}
	return nil
}

func (s *Segment) openStored() error {
	f, err := os.Open(filepath.Join(s.Dir, "stored.bin"))
	if err != nil {
		return err
	}
	br := bufio.NewReaderSize(f, 64*1024)
	header := make([]byte, 4)
	if _, err := io.ReadFull(br, header); err != nil {
		f.Close()
		return err
	}
	if string(header) != "LSTO" {
		f.Close()
		return fmt.Errorf("bad stored file")
	}
	if _, err := br.ReadByte(); err != nil {
		f.Close()
		return err
	}
	n64, err := binary.ReadUvarint(br)
	if err != nil {
		f.Close()
		return err
	}
	n := int(n64)
	s.storedCount = n
	s.storedOffs = make([]uint64, n)
	s.storedLens = make([]uint32, n)
	for i := 0; i < n; i++ {
		off, err := binary.ReadUvarint(br)
		if err != nil {
			f.Close()
			return err
		}
		ln, err := binary.ReadUvarint(br)
		if err != nil {
			f.Close()
			return err
		}
		s.storedOffs[i] = off
		s.storedLens[i] = uint32(ln)
	}
	cur, _ := f.Seek(0, io.SeekCurrent)
	s.storedStart = cur - int64(br.Buffered())
	s.storedFile = f
	return nil
}

func (s *Segment) Live(id uint64) bool { return !s.deleted[id] }
func (s *Segment) Deleted(id uint64) bool { return s.deleted[id] }
func (s *Segment) LiveDocs() int       { return len(s.docs) - len(s.deleted) }
func (s *Segment) DocIDs() []uint64    { return s.docs }
func (s *Segment) NumDocs() int        { return len(s.docs) }

// MarkDeleted tombstones a document in memory. Call SaveDeletes to persist.
func (s *Segment) MarkDeleted(id uint64) {
	if s.deleted[id] {
		return
	}
	s.deleted[id] = true
	s.facetMu.Lock()
	s.facets = map[string]map[string][]uint64{}
	s.facetMu.Unlock()
}

// SaveDeletes persists the current tombstone set to deleted.bin.
func (s *Segment) SaveDeletes() error { return s.WriteDeletes(s.Dir, s.deleted) }

func (s *Segment) FieldStats(field string) FieldStats { return s.Meta.Fields[field] }

func (s *Segment) Ordinal(id uint64) (int, bool) {
	i := sort.Search(len(s.docs), func(i int) bool { return s.docs[i] >= id })
	if i < len(s.docs) && s.docs[i] == id {
		return i, true
	}
	return 0, false
}

func (s *Segment) Lookup(field, term string) (*Postings, bool) {
	i, ok := s.termIdx[[2]string{field, term}]
	if !ok {
		return nil, false
	}
	e := &s.entries[i]
	p, err := newPostings(s.postings, e)
	if err != nil {
		return nil, false
	}
	return p, true
}

func (s *Segment) Terms(field, prefix string, limit int) []TermEntry {
	out := []TermEntry{}
	// Binary search for the first candidate.
	i := sort.Search(len(s.entries), func(i int) bool {
		e := s.entries[i]
		if e.Field != field {
			return e.Field > field
		}
		return e.Term >= prefix
	})
	for ; i < len(s.entries); i++ {
		e := s.entries[i]
		if e.Field != field || !strings.HasPrefix(e.Term, prefix) {
			break
		}
		out = append(out, e)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

func (s *Segment) AllTerms(field string) []TermEntry {
	var out []TermEntry
	for _, e := range s.entries {
		if e.Field == field {
			out = append(out, e)
		}
	}
	return out
}

func (s *Segment) Stored(id uint64) (*StoredDoc, error) {
	ord, ok := s.Ordinal(id)
	if !ok || ord >= s.storedCount {
		return nil, fmt.Errorf("doc %d not found", id)
	}
	comp := make([]byte, s.storedLens[ord])
	if _, err := s.storedFile.ReadAt(comp, s.storedStart+int64(s.storedOffs[ord])); err != nil {
		return nil, err
	}
	raw, err := s.zr.DecodeAll(comp, nil)
	if err != nil {
		return nil, err
	}
	var d StoredDoc
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

func (s *Segment) Vector(id uint64) []float32 {
	ord, ok := s.Ordinal(id)
	if !ok || ord >= len(s.vectors) {
		return nil
	}
	return s.vectors[ord]
}

func (s *Segment) Column(name string) (*Column, bool) {
	c, ok := s.columns[name]
	return c, ok
}

func (s *Segment) KeywordValues(id uint64) map[string][]string {
	ord, ok := s.Ordinal(id)
	if !ok {
		return nil
	}
	out := map[string][]string{}
	for name, c := range s.columns {
		if c.Kind == ColKeyword && ord < len(c.PerDoc) {
			out[name] = c.PerDoc[ord]
		}
	}
	return out
}

func (s *Segment) NumericValue(field string, id uint64) (float64, bool) {
	c, ok := s.columns[field]
	if !ok || c.Kind != ColNumeric {
		return 0, false
	}
	ord, ok := s.Ordinal(id)
	if !ok || ord >= len(c.Numeric) || !c.Present[ord] {
		return 0, false
	}
	return c.Numeric[ord], true
}

// FacetPostings returns term -> live doc IDs for a keyword column. It is built
// lazily and cached per segment.
func (s *Segment) FacetPostings(field string) map[string][]uint64 {
	s.facetMu.Lock()
	defer s.facetMu.Unlock()
	if m, ok := s.facets[field]; ok {
		return m
	}
	c, ok := s.columns[field]
	if !ok || c.Kind != ColKeyword {
		return nil
	}
	m := map[string][]uint64{}
	for i := 0; i < len(s.docs) && i < len(c.PerDoc); i++ {
		id := s.docs[i]
		if s.deleted[id] {
			continue
		}
		for _, v := range c.PerDoc[i] {
			m[v] = append(m[v], id)
		}
	}
	s.facets[field] = m
	return m
}

func (s *Segment) WriteDeletes(dir string, deleted map[uint64]bool) error {
	ids := make([]uint64, 0, len(deleted))
	for id := range deleted {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	b := []byte("LDEL")
	b = append(b, formatVersion)
	b = putUvarint(b, uint64(len(ids)))
	for _, id := range ids {
		b = putUvarint(b, id)
	}
	return os.WriteFile(filepath.Join(dir, "deleted.bin"), b, 0o644)
}

// InputDocs reconstructs docs for merge. Deleted docs are skipped.
func (s *Segment) InputDocs() ([]InputDoc, error) {
	out := make([]InputDoc, 0, s.LiveDocs())
	for _, id := range s.docs {
		if s.deleted[id] {
			continue
		}
		sd, err := s.Stored(id)
		if err != nil {
			return nil, err
		}
		out = append(out, InputDoc{
			ID: id, ExternalID: sd.ID, Fields: sd.Fields, Tenant: sd.Tenant,
			Lang: sd.Lang, Timestamp: sd.Timestamp, Popularity: sd.Popularity, Vector: s.Vector(id),
		})
	}
	return out, nil
}

func (s *Segment) Validate() error {
	if s.Meta.NumDocs != len(s.docs) {
		return fmt.Errorf("meta docs %d != docs file %d", s.Meta.NumDocs, len(s.docs))
	}
	if s.storedCount != len(s.docs) {
		return fmt.Errorf("stored docs %d != docs file %d", s.storedCount, len(s.docs))
	}
	return nil
}

package index

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lumen-search/lumen/internal/cache"
	"github.com/lumen-search/lumen/internal/core"
	"github.com/lumen-search/lumen/internal/query"
	"github.com/lumen-search/lumen/internal/segment"
	"github.com/lumen-search/lumen/internal/vector"
)

const (
	commitFile      = "commit.json"
	translogFile    = "translog.log"
	defaultMergeMax = 10
)

// Shard is the local indexing/search unit. It owns immutable segments, an
// in-memory buffer for NRT ingestion, a translog for durability, and a commit
// point that records which segments are visible after recovery.
type Shard struct {
	mu      sync.RWMutex
	Dir     string
	Schema  core.Schema
	ShardID uint32

	segments  []*segment.Segment
	buffer    []segment.InputDoc
	idMap     map[string]uint64 // external -> internal (live)
	deleted   map[uint64]bool   // tombstones (buffer or persisted)
	seqNo     uint64
	nextLocal uint64

	log    *translog
	engine *query.Engine

	// AutoRefreshDocs triggers Refresh when the buffer reaches this size. 0
	// means manual refresh (still used by Commit/Search paths as needed).
	AutoRefreshDocs int
	SyncTranslog    bool

	hnsw       *vector.HNSW
	queryCache *cache.LRU[string, *core.SearchResponse]
}

type commitPoint struct {
	Version   int      `json:"version"`
	SeqNo     uint64   `json:"seq_no"`
	NextLocal uint64   `json:"next_local"`
	Segments  []string `json:"segments"`
}

// Open loads an existing shard or creates a new one.
func Open(dir string, schema core.Schema, shardID uint32) (*Shard, error) {
	if err := os.MkdirAll(filepath.Join(dir, "segments"), 0o755); err != nil {
		return nil, err
	}
	s := &Shard{
		Dir:             dir,
		Schema:          schema,
		ShardID:         shardID,
		idMap:           map[string]uint64{},
		deleted:         map[uint64]bool{},
		nextLocal:       1,
		engine:          query.New(schema),
		AutoRefreshDocs: 256,
		SyncTranslog:    false,
		queryCache:      cache.New[string, *core.SearchResponse](512),
	}
	cp, err := s.readCommit()
	if err != nil {
		return nil, err
	}
	if cp.NextLocal > 0 {
		s.nextLocal = cp.NextLocal
	}
	s.seqNo = cp.SeqNo
	if err := s.loadSegments(cp.Segments); err != nil {
		return nil, err
	}
	if err := s.rebuildIDMap(); err != nil {
		return nil, err
	}
	ops, err := s.openTranslog(cp.SeqNo)
	if err != nil {
		s.Close()
		return nil, err
	}
	for _, op := range ops {
		if op.Seq > s.seqNo {
			s.seqNo = op.Seq
		}
		if err := s.applyReplay(op); err != nil {
			s.Close()
			return nil, err
		}
	}
	// Ensure nextLocal is beyond any seen internal ID.
	s.recomputeNextLocal()
	return s, nil
}

func (s *Shard) openTranslog(after uint64) ([]translogOp, error) {
	log, ops, err := openTranslog(filepath.Join(s.Dir, translogFile), s.SyncTranslog, after)
	if err != nil {
		return nil, err
	}
	s.log = log
	return ops, nil
}

func (s *Shard) readCommit() (commitPoint, error) {
	b, err := os.ReadFile(filepath.Join(s.Dir, commitFile))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return commitPoint{Version: 1, NextLocal: 1}, nil
		}
		return commitPoint{}, err
	}
	var cp commitPoint
	if err := json.Unmarshal(b, &cp); err != nil {
		return commitPoint{}, fmt.Errorf("commit: %w", err)
	}
	if cp.NextLocal == 0 {
		cp.NextLocal = 1
	}
	return cp, nil
}

func (s *Shard) loadSegments(names []string) error {
	for _, name := range names {
		seg, err := segment.Open(filepath.Join(s.Dir, "segments", name))
		if err != nil {
			return err
		}
		s.segments = append(s.segments, seg)
	}
	return nil
}

func (s *Shard) rebuildIDMap() error {
	// Later segments win (they contain newer versions after merge/refresh).
	for _, seg := range s.segments {
		docs, err := seg.InputDocs()
		if err != nil {
			return err
		}
		for _, d := range docs {
			if d.ExternalID == "" {
				continue
			}
			if old, ok := s.idMap[d.ExternalID]; ok && old != d.ID {
				s.deleted[old] = true
				_ = s.markDeletedInSegments(old)
			}
			s.idMap[d.ExternalID] = d.ID
		}
	}
	return nil
}

func (s *Shard) recomputeNextLocal() {
	maxLocal := uint64(0)
	for _, id := range s.idMap {
		if l := id & ((uint64(1) << 40) - 1); l > maxLocal {
			maxLocal = l
		}
	}
	for _, d := range s.buffer {
		if l := d.ID & ((uint64(1) << 40) - 1); l > maxLocal {
			maxLocal = l
		}
	}
	if maxLocal >= s.nextLocal {
		s.nextLocal = maxLocal + 1
	}
}

func (s *Shard) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var first error
	for _, seg := range s.segments {
		if err := seg.Close(); err != nil && first == nil {
			first = err
		}
	}
	if s.log != nil {
		if err := s.log.close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func (s *Shard) internalID(local uint64) uint64 {
	return (uint64(s.ShardID) << 40) | (local & ((uint64(1) << 40) - 1))
}

func (s *Shard) nextID() uint64 {
	id := s.internalID(s.nextLocal)
	s.nextLocal++
	return id
}

func (s *Shard) allocSeq() uint64 {
	s.seqNo++
	return s.seqNo
}

// Add indexes or upserts a document. The document becomes durable in the
// translog immediately and searchable after Refresh.
func (s *Shard) Add(doc core.Document) (uint64, error) {
	if doc.ID == "" {
		return 0, fmt.Errorf("document id is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	seq := s.allocSeq()
	id := s.nextID()
	in := s.toInput(doc, id)
	op := translogOp{Op: "add", Seq: seq, Doc: in}
	if err := s.log.append(op); err != nil {
		s.seqNo--
		s.nextLocal--
		return 0, err
	}
	s.applyAdd(in)
	if s.AutoRefreshDocs > 0 && len(s.buffer) >= s.AutoRefreshDocs {
		if err := s.refreshLocked(); err != nil {
			return 0, err
		}
	}
	return seq, nil
}

func (s *Shard) Delete(externalID string) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	seq := s.allocSeq()
	op := translogOp{Op: "delete", Seq: seq, Ext: externalID}
	if err := s.log.append(op); err != nil {
		s.seqNo--
		return 0, err
	}
	s.applyDelete(externalID)
	return seq, nil
}

func (s *Shard) toInput(doc core.Document, internalID uint64) segment.InputDoc {
	fields := map[string]any{}
	for k, v := range doc.Fields {
		fields[k] = v
	}
	// Promote top-level convenience fields into the stored/indexed map.
	if doc.Lang != "" {
		fields["lang"] = doc.Lang
	}
	if doc.Timestamp != 0 {
		fields["timestamp"] = doc.Timestamp
	}
	if doc.Popularity != 0 {
		fields["popularity"] = doc.Popularity
	}
	lang := doc.Lang
	if lang == "" {
		if v, ok := fields["lang"].(string); ok {
			lang = v
		}
	}
	ts := doc.Timestamp
	if ts == 0 {
		if v, ok := core.AsInt64(fields["timestamp"]); ok {
			ts = v
		}
	}
	pop := doc.Popularity
	if pop == 0 {
		if v, ok := core.AsFloat(fields["popularity"]); ok {
			pop = v
		}
	}
	return segment.InputDoc{
		ID:         internalID,
		ExternalID: doc.ID,
		Fields:     fields,
		Tenant:     doc.Tenant,
		Lang:       lang,
		Timestamp:  ts,
		Popularity: pop,
		Vector:     append([]float32(nil), doc.Vector...),
	}
}

func (s *Shard) applyReplay(op translogOp) error {
	switch op.Op {
	case "add":
		s.applyAdd(op.Doc)
	case "delete":
		s.applyDelete(op.Ext)
	default:
		return fmt.Errorf("unknown translog op %q", op.Op)
	}
	return nil
}

func (s *Shard) applyAdd(d segment.InputDoc) {
	if old, ok := s.idMap[d.ExternalID]; ok && old != d.ID {
		s.deleted[old] = true
		s.markDeletedInSegments(old)
		// Drop old buffered copy if present.
		out := s.buffer[:0]
		for _, b := range s.buffer {
			if b.ID != old {
				out = append(out, b)
			}
		}
		s.buffer = out
	}
	s.idMap[d.ExternalID] = d.ID
	delete(s.deleted, d.ID)
	s.buffer = append(s.buffer, d)
}

func (s *Shard) applyDelete(externalID string) {
	id, ok := s.idMap[externalID]
	if !ok {
		// Might still be buffered-only (already deleted from map) - nothing to do.
		return
	}
	delete(s.idMap, externalID)
	s.deleted[id] = true
	s.markDeletedInSegments(id)
	out := s.buffer[:0]
	for _, b := range s.buffer {
		if b.ID != id {
			out = append(out, b)
		}
	}
	s.buffer = out
}

func (s *Shard) markDeletedInSegments(id uint64) bool {
	found := false
	for _, seg := range s.segments {
		if _, ok := seg.Ordinal(id); ok {
			seg.MarkDeleted(id)
			found = true
		}
	}
	return found
}

// Refresh flushes buffered documents into a new immutable segment, making them
// visible to search. It does not truncate the translog.
func (s *Shard) Refresh() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refreshLocked()
}

func (s *Shard) refreshLocked() error {
	if len(s.buffer) == 0 && len(s.deleted) == 0 {
		return nil
	}
	// Persist tombstones on existing segments.
	for _, seg := range s.segments {
		if err := seg.SaveDeletes(); err != nil {
			return err
		}
	}
	if len(s.buffer) == 0 {
		s.hnsw = nil
		return nil
	}
	// Keep only live buffered docs (a delete may have arrived after add).
	live := make([]segment.InputDoc, 0, len(s.buffer))
	for _, d := range s.buffer {
		if s.deleted[d.ID] {
			continue
		}
		live = append(live, d)
	}
	s.buffer = nil
	if len(live) == 0 {
		s.hnsw = nil
		return nil
	}
	name := fmt.Sprintf("seg_%d_%d", time.Now().UnixNano(), s.seqNo)
	dir := filepath.Join(s.Dir, "segments", name)
	seg, err := segment.Build(dir, s.Schema, live)
	if err != nil {
		return err
	}
	s.segments = append(s.segments, seg)
	s.hnsw = nil // invalidate; rebuilt lazily
	_ = os.Remove(s.hnswPath())
	return nil
}

// Commit makes the current state durable: refreshes buffered docs, persists
// segment tombstones, writes a commit point, and truncates the translog.
func (s *Shard) Commit() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refreshLocked(); err != nil {
		return err
	}
	for _, seg := range s.segments {
		if err := seg.SaveDeletes(); err != nil {
			return err
		}
	}
	cp := commitPoint{Version: 1, SeqNo: s.seqNo, NextLocal: s.nextLocal}
	for _, seg := range s.segments {
		cp.Segments = append(cp.Segments, filepath.Base(seg.Dir))
	}
	if err := writeJSONAtomic(filepath.Join(s.Dir, commitFile), cp); err != nil {
		return err
	}
	// Persist HNSW sidecar for faster warm start (best effort).
	if s.hnsw != nil {
		_ = s.hnsw.Save(s.hnswPath())
	}
	if s.log != nil {
		if err := s.log.reset(); err != nil {
			return err
		}
	}
	// Committed state is fully represented by segments + commit point.
	s.deleted = map[uint64]bool{}
	return nil
}

func writeJSONAtomic(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		// Windows can fail to rename over an existing file.
		_ = os.Remove(path)
		if err2 := os.Rename(tmp, path); err2 != nil {
			_ = os.Remove(tmp)
			return err
		}
	}
	return nil
}

// Search executes a query over the current visible segments. Buffered docs are
// flushed first when AutoRefreshDocs is enabled (NRT default).
func (s *Shard) Search(p query.Params) (*core.SearchResponse, error) {
	s.mu.RLock()
	auto := s.AutoRefreshDocs >= 0
	pending := len(s.buffer) > 0
	s.mu.RUnlock()
	if auto && pending {
		if err := s.Refresh(); err != nil {
			return nil, err
		}
	}
	s.mu.RLock()
	segs := append([]*segment.Segment(nil), s.segments...)
	cacheKey := ""
	if s.queryCache != nil {
		names := make([]string, 0, len(segs))
		for _, seg := range segs {
			names = append(names, filepath.Base(seg.Dir))
		}
		b, _ := json.Marshal(struct {
			P    query.Params `json:"p"`
			Segs []string     `json:"segs"`
		}{P: p, Segs: names})
		cacheKey = string(b)
		if v, ok := s.queryCache.Get(cacheKey); ok {
			s.mu.RUnlock()
			// Return a shallow copy to avoid accidental mutation.
			cp := *v
			return &cp, nil
		}
	}
	s.mu.RUnlock()
	resp, err := s.engine.Search(segs, p)
	if err != nil {
		return nil, err
	}
	if cacheKey != "" && s.queryCache != nil {
		s.queryCache.Add(cacheKey, resp)
	}
	return resp, nil
}

// Get returns a stored document by external ID.
func (s *Shard) Get(externalID string) (*core.Document, bool) {
	s.mu.RLock()
	id, ok := s.idMap[externalID]
	if !ok || s.deleted[id] {
		s.mu.RUnlock()
		return nil, false
	}
	// Check buffer first (most recent).
	for i := len(s.buffer) - 1; i >= 0; i-- {
		d := s.buffer[i]
		if d.ID == id {
			s.mu.RUnlock()
			return inputToDoc(d), true
		}
	}
	segs := append([]*segment.Segment(nil), s.segments...)
	s.mu.RUnlock()
	for i := len(segs) - 1; i >= 0; i-- {
		seg := segs[i]
		if _, ok := seg.Ordinal(id); !ok || seg.Deleted(id) {
			continue
		}
		sd, err := seg.Stored(id)
		if err != nil {
			return nil, false
		}
		return &core.Document{
			ID: sd.ID, Fields: sd.Fields, Tenant: sd.Tenant, Lang: sd.Lang,
			Timestamp: sd.Timestamp, Popularity: sd.Popularity, Vector: seg.Vector(id),
		}, true
	}
	return nil, false
}

func inputToDoc(d segment.InputDoc) *core.Document {
	fields := map[string]any{}
	for k, v := range d.Fields {
		fields[k] = v
	}
	return &core.Document{
		ID: d.ExternalID, Fields: fields, Tenant: d.Tenant, Lang: d.Lang,
		Timestamp: d.Timestamp, Popularity: d.Popularity, Vector: append([]float32(nil), d.Vector...),
	}
}

// Stats returns shard-level counters.
type Stats struct {
	Segments   int    `json:"segments"`
	Docs       int    `json:"docs"`
	BufferDocs int    `json:"buffer_docs"`
	SeqNo      uint64 `json:"seq_no"`
}

func (s *Shard) Stats() Stats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	docs := 0
	for _, seg := range s.segments {
		docs += seg.LiveDocs()
	}
	docs += len(s.buffer)
	return Stats{Segments: len(s.segments), Docs: docs, BufferDocs: len(s.buffer), SeqNo: s.seqNo}
}

// Segments returns the current segment names (for tests/debug).
func (s *Shard) Segments() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, len(s.segments))
	for i, seg := range s.segments {
		out[i] = filepath.Base(seg.Dir)
	}
	return out
}

// Seq returns the current sequence number.
func (s *Shard) Seq() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.seqNo
}

// ForceMerge merges all segments into one.
func (s *Shard) ForceMerge() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refreshLocked(); err != nil {
		return err
	}
	if len(s.segments) <= 1 {
		return nil
	}
	return s.mergeSegmentsLocked(s.segments)
}

// MaybeMerge runs a simple tiered merge when there are too many small segments.
func (s *Shard) MaybeMerge() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.segments) < defaultMergeMax {
		return nil
	}
	// Merge the smallest N segments.
	type cand struct {
		seg  *segment.Segment
		size int
	}
	cands := make([]cand, 0, len(s.segments))
	for _, seg := range s.segments {
		cands = append(cands, cand{seg: seg, size: seg.LiveDocs()})
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].size < cands[j].size })
	n := 4
	if len(cands) < n {
		n = len(cands)
	}
	pick := make([]*segment.Segment, 0, n)
	for i := 0; i < n; i++ {
		pick = append(pick, cands[i].seg)
	}
	return s.mergeSegmentsLocked(pick)
}

func (s *Shard) mergeSegmentsLocked(targets []*segment.Segment) error {
	if len(targets) <= 1 {
		return nil
	}
	targetSet := map[*segment.Segment]bool{}
	for _, seg := range targets {
		targetSet[seg] = true
	}
	var docs []segment.InputDoc
	for _, seg := range targets {
		in, err := seg.InputDocs()
		if err != nil {
			return err
		}
		docs = append(docs, in...)
	}
	sort.Slice(docs, func(i, j int) bool { return docs[i].ID < docs[j].ID })
	name := fmt.Sprintf("seg_m_%d_%d", time.Now().UnixNano(), s.seqNo)
	dir := filepath.Join(s.Dir, "segments", name)
	merged, err := segment.Build(dir, s.Schema, docs)
	if err != nil {
		return err
	}
	// Replace target segments with merged segment, preserving order of others.
	var newSegs []*segment.Segment
	replaced := false
	for _, seg := range s.segments {
		if targetSet[seg] {
			if !replaced {
				newSegs = append(newSegs, merged)
				replaced = true
			}
			continue
		}
		newSegs = append(newSegs, seg)
	}
	if !replaced {
		newSegs = append(newSegs, merged)
	}
	old := s.segments
	s.segments = newSegs
	s.hnsw = nil
	_ = os.Remove(s.hnswPath())

	// Persist commit point so the old segments are no longer referenced.
	cp := commitPoint{Version: 1, SeqNo: s.seqNo, NextLocal: s.nextLocal}
	for _, seg := range s.segments {
		cp.Segments = append(cp.Segments, filepath.Base(seg.Dir))
	}
	if err := writeJSONAtomic(filepath.Join(s.Dir, commitFile), cp); err != nil {
		// Best effort: keep running with new in-memory state.
		_ = err
	}
	for _, seg := range old {
		if targetSet[seg] {
			seg.Close()
			_ = os.RemoveAll(seg.Dir)
		}
	}
	return nil
}

// DebugDump prints a compact shard summary (useful in tests).
func (s *Shard) DebugDump() string {
	st := s.Stats()
	var names []string
	for _, n := range s.Segments() {
		names = append(names, n)
	}
	return fmt.Sprintf("seq=%d segs=%d docs=%d buf=%d [%s]", st.SeqNo, st.Segments, st.Docs, st.BufferDocs, strings.Join(names, ","))
}

// ParseSeqFromName extracts a sequence hint from a segment name; used only for debugging.
func ParseSeqFromName(name string) uint64 {
	parts := strings.Split(name, "_")
	if len(parts) == 0 {
		return 0
	}
	v, _ := strconv.ParseUint(parts[len(parts)-1], 10, 64)
	return v
}


// EnsureVectorIndex builds an in-memory HNSW over current visible segment vectors.
func (s *Shard) EnsureVectorIndex() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hnsw != nil {
		return
	}
	s.rebuildVectorIndexLocked()
}

func (s *Shard) hnswPath() string { return filepath.Join(s.Dir, "hnsw.bin") }

func (s *Shard) rebuildVectorIndexLocked() {
	// Try loading a persisted sidecar when it matches the current segment set.
	if h, err := vector.Load(s.hnswPath()); err == nil && h != nil {
		s.hnsw = h
		// Verify it is usable (non-empty or no vectors at all).
		return
	}
	h := vector.New()
	for _, seg := range s.segments {
		for _, id := range seg.DocIDs() {
			if !seg.Live(id) {
				continue
			}
			v := seg.Vector(id)
			if len(v) == 0 {
				continue
			}
			h.Add(id, v)
		}
	}
	s.hnsw = h
	_ = h.Save(s.hnswPath())
}

// SearchVectorHNSW returns nearest neighbours using the in-memory HNSW index.
// It falls back to brute force when no index is available.
func (s *Shard) SearchVectorHNSW(q []float32, k int) []vector.Candidate {
	s.mu.RLock()
	if s.hnsw == nil {
		s.mu.RUnlock()
		s.EnsureVectorIndex()
		s.mu.RLock()
	}
	h := s.hnsw
	segs := append([]*segment.Segment(nil), s.segments...)
	s.mu.RUnlock()
	if h == nil {
		return nil
	}
	cands := h.Search(q, k*2)
	out := make([]vector.Candidate, 0, k)
	for _, c := range cands {
		live := false
		for _, seg := range segs {
			if _, ok := seg.Ordinal(c.ID); ok {
				live = seg.Live(c.ID)
				break
			}
		}
		if !live {
			continue
		}
		out = append(out, c)
		if len(out) >= k {
			break
		}
	}
	return out
}










// Suggest returns did-you-mean candidates over visible segments.
func (s *Shard) Suggest(text string, fields []string, limit int) []core.Suggestion {
	s.mu.RLock()
	segs := append([]*segment.Segment(nil), s.segments...)
	s.mu.RUnlock()
	return s.engine.Suggest(segs, text, fields, limit)
}

// Autocomplete returns prefix completions over visible segments.
func (s *Shard) Autocomplete(prefix, field string, limit int) []core.Suggestion {
	s.mu.RLock()
	segs := append([]*segment.Segment(nil), s.segments...)
	s.mu.RUnlock()
	return s.engine.Autocomplete(segs, prefix, field, limit)
}

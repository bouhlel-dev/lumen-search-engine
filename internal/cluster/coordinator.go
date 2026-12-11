package cluster

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"

	"github.com/lumen-search/lumen/internal/core"
	"github.com/lumen-search/lumen/internal/query"
	"github.com/lumen-search/lumen/internal/snapshot"
)

// ReplicationOp is an ordered operation shipped to shard replicas.
type ReplicationOp struct {
	Seq     uint64        `json:"seq"`
	Index   string        `json:"index"`
	ShardID int           `json:"shard_id"`
	Op      string        `json:"op"` // add|delete
	DocID   string        `json:"doc_id,omitempty"`
	Doc     *core.Document `json:"doc,omitempty"`
}

// Coordinator owns cluster-wide routing, replication, failover and search fan-out.
type Coordinator struct {
	meta  MetadataStore
	mu    sync.RWMutex
	nodes map[string]*Node
	seq   uint64
	snaps snapshot.Uploader
}

func NewCoordinator(meta MetadataStore) *Coordinator {
	return &Coordinator{meta: meta, nodes: map[string]*Node{}}
}

func (c *Coordinator) RegisterNode(ctx context.Context, info NodeInfo) error {
	if _, err := c.meta.RegisterNode(ctx, info); err != nil { return err }
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.nodes[info.ID]; exists { return nil }
	c.nodes[info.ID] = NewNode(info, c.meta)
	return nil
}

func (c *Coordinator) Node(id string) (*Node, bool) {
	c.mu.RLock(); defer c.mu.RUnlock()
	n, ok := c.nodes[id]
	return n, ok
}

// RecoverShards opens every shard that metadata assigns to a registered node
// and restores the replication sequence counter from the persisted op log.
// Without this a restarted coordinator would serve an empty shard map even
// though the segment and translog files are still on disk, and new writes would
// reuse sequence numbers that replicas already applied.
func (c *Coordinator) RecoverShards(ctx context.Context) error {
	state, err := c.meta.Get(ctx)
	if err != nil { return err }
	var maxSeq uint64
	for _, op := range state.OpLog {
		if op.Seq > maxSeq { maxSeq = op.Seq }
	}
	c.mu.Lock()
	if maxSeq > c.seq { c.seq = maxSeq }
	c.mu.Unlock()
	names := make([]string, 0, len(state.Indexes))
	for name := range state.Indexes { names = append(names, name) }
	sort.Strings(names)
	for _, name := range names {
		meta := state.Indexes[name]
		assignments := append([]ShardAssignment(nil), state.Assignments[name]...)
		sort.Slice(assignments, func(i, j int) bool { return assignments[i].ShardID < assignments[j].ShardID })
		for _, a := range assignments {
			for _, nodeID := range a.Nodes {
				n, ok := c.Node(nodeID)
				if !ok { continue }
				if _, err := n.OpenShard(name, a.ShardID, meta.Schema); err != nil {
					return fmt.Errorf("recover %s/%d on %s: %w", name, a.ShardID, nodeID, err)
				}
			}
		}
	}
	return nil
}

func (c *Coordinator) Close() error {
	c.mu.RLock()
	nodes := make([]*Node, 0, len(c.nodes))
	for _, n := range c.nodes { nodes = append(nodes, n) }
	c.mu.RUnlock()
	var first error
	for _, n := range nodes {
		if err := n.Close(); err != nil && first == nil { first = err }
	}
	return first
}

func (c *Coordinator) State(ctx context.Context) (*ClusterState, error) { return c.meta.Get(ctx) }

func (c *Coordinator) CreateIndex(ctx context.Context, cfg core.IndexConfig) error {
	cfg.Normalize()
	if err := cfg.Schema.Validate(); err != nil { return fmt.Errorf("%w: %v", ErrBadRequest, err) }
	state, err := c.meta.Get(ctx)
	if err != nil { return err }
	var nodeIDs []string
	for id, info := range state.Nodes {
		if info.Healthy { nodeIDs = append(nodeIDs, id) }
	}
	sort.Strings(nodeIDs)
	if len(nodeIDs) == 0 { return fmt.Errorf("%w: no healthy nodes", ErrBadRequest) }

	assignments := make([]ShardAssignment, cfg.Shards)
	for i := 0; i < cfg.Shards; i++ {
		primary := nodeIDs[i%len(nodeIDs)]
		nodes := []string{primary}
		for r := 1; r <= cfg.Replicas; r++ {
			nodes = append(nodes, nodeIDs[(i+r)%len(nodeIDs)])
		}
		assignments[i] = ShardAssignment{Index: cfg.Name, ShardID: i, Nodes: dedupeStrings(nodes)}
	}
	meta := IndexMeta{Name: cfg.Name, Shards: cfg.Shards, Replicas: cfg.Replicas, Schema: cfg.Schema}
	if _, err := c.meta.CreateIndex(ctx, meta, assignments); err != nil { return err }

	// Open shards on all assigned nodes. Any directory left behind by an older
	// index with the same name is removed first so the new index starts empty.
	for _, a := range assignments {
		for _, nodeID := range a.Nodes {
			n, ok := c.Node(nodeID)
			if !ok { continue }
			if err := n.DeleteShard(cfg.Name, a.ShardID); err != nil {
				return fmt.Errorf("reset %s/%d on %s: %w", cfg.Name, a.ShardID, nodeID, err)
			}
			if _, err := n.OpenShard(cfg.Name, a.ShardID, cfg.Schema); err != nil { return err }
		}
	}
	return nil
}

func dedupeStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if seen[s] { continue }
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func (c *Coordinator) DeleteIndex(ctx context.Context, name string) error {
	state, err := c.meta.Get(ctx)
	if err != nil { return err }
	// Remove shard data before dropping metadata. Otherwise recreating an index
	// with the same name reopens the old segments and translog, resurrecting
	// documents and their term statistics.
	for _, a := range state.Assignments[name] {
		for _, nodeID := range a.Nodes {
			n, ok := c.Node(nodeID)
			if !ok { continue }
			if err := n.DeleteShard(name, a.ShardID); err != nil {
				return fmt.Errorf("delete %s/%d on %s: %w", name, a.ShardID, nodeID, err)
			}
		}
	}
	_, err = c.meta.DeleteIndex(ctx, name)
	return err
}

func (c *Coordinator) indexMeta(ctx context.Context, name string) (IndexMeta, []ShardAssignment, error) {
	state, err := c.meta.Get(ctx)
	if err != nil { return IndexMeta{}, nil, err }
	meta, ok := state.Indexes[name]
	if !ok { return IndexMeta{}, nil, fmt.Errorf("%w: index %s", ErrNotFound, name) }
	return meta, state.Assignments[name], nil
}

func assignmentForShard(assignments []ShardAssignment, shardID int) (ShardAssignment, bool) {
	for _, a := range assignments {
		if a.ShardID == shardID { return a, true }
	}
	return ShardAssignment{}, false
}

func (c *Coordinator) nextSeq() uint64 {
	c.mu.Lock(); defer c.mu.Unlock()
	c.seq++
	return c.seq
}

// IndexDocument routes the document to its shard, writes the primary and then
// replicates to every assigned backup. Sequence numbers and per-node checkpoints
// are recorded in cluster metadata for catch-up replay.
func (c *Coordinator) IndexDocument(ctx context.Context, indexName string, doc core.Document) (uint64, error) {
	if doc.ID == "" { return 0, fmt.Errorf("%w: document id required", ErrBadRequest) }
	meta, assignments, err := c.indexMeta(ctx, indexName)
	if err != nil { return 0, err }
	shardID := ShardForDoc(doc.ID, meta.Shards)
	if _, ok := assignmentForShard(assignments, shardID); !ok {
		return 0, fmt.Errorf("%w: assignment for %s/%d", ErrNotFound, indexName, shardID)
	}
	seq := c.nextSeq()
	op := ReplicationOp{Seq: seq, Index: indexName, ShardID: shardID, Op: "add", DocID: doc.ID, Doc: &doc}
	if err := c.applyOp(ctx, op); err != nil { return 0, err }
	return seq, nil
}

func (c *Coordinator) DeleteDocument(ctx context.Context, indexName, docID string) (uint64, error) {
	meta, assignments, err := c.indexMeta(ctx, indexName)
	if err != nil { return 0, err }
	shardID := ShardForDoc(docID, meta.Shards)
	if _, ok := assignmentForShard(assignments, shardID); !ok {
		return 0, fmt.Errorf("%w: assignment for %s/%d", ErrNotFound, indexName, shardID)
	}
	seq := c.nextSeq()
	op := ReplicationOp{Seq: seq, Index: indexName, ShardID: shardID, Op: "delete", DocID: docID}
	if err := c.applyOp(ctx, op); err != nil { return 0, err }
	return seq, nil
}

func (c *Coordinator) applyOp(ctx context.Context, op ReplicationOp) error {
	state, err := c.meta.Get(ctx)
	if err != nil { return err }
	assign, ok := assignmentForShard(state.Assignments[op.Index], op.ShardID)
	if !ok { return fmt.Errorf("%w: assignment %s/%d", ErrNotFound, op.Index, op.ShardID) }
	if len(assign.Nodes) == 0 { return fmt.Errorf("%w: no nodes for shard", ErrBadRequest) }

	primary := assign.Nodes[0]
	healthy := false
	if info, ok := state.Nodes[primary]; ok { healthy = info.Healthy }
	if !healthy {
		// Failover: promote the first healthy replica.
		promoted := ""
		for _, id := range assign.Nodes[1:] {
			if info, ok := state.Nodes[id]; ok && info.Healthy {
				promoted = id
				break
			}
		}
		if promoted == "" { return fmt.Errorf("%w: no healthy primary for shard", ErrBadRequest) }
		assign.Nodes[0], assign.Nodes[1] = promoted, primary
		state.Assignments[op.Index][op.ShardID] = assign
		if err := c.meta.SetAssignments(ctx, op.Index, state.Assignments[op.Index]); err != nil { return err }
		primary = promoted
	}
	if _, err := c.applyOnNode(ctx, primary, op); err != nil {
		return err
	}
	for _, nodeID := range assign.Nodes[1:] {
		_, _ = c.applyOnNode(ctx, nodeID, op) // best-effort; catch-up via checkpoint replay
	}
	if err := c.meta.AppendOp(ctx, op); err != nil { return err }
	return nil
}

func (c *Coordinator) applyOnNode(ctx context.Context, nodeID string, op ReplicationOp) (uint64, error) {
	n, ok := c.Node(nodeID)
	if !ok { return 0, fmt.Errorf("%w: node %s", ErrNotFound, nodeID) }
	var localSeq uint64
	var err error
	switch op.Op {
	case "add":
		if op.Doc == nil { return 0, fmt.Errorf("%w: missing doc", ErrBadRequest) }
		localSeq, err = n.IndexDocument(ctx, op.Index, op.ShardID, *op.Doc)
	case "delete":
		localSeq, err = n.DeleteDocument(ctx, op.Index, op.ShardID, op.DocID)
	default:
		return 0, fmt.Errorf("%w: op %q", ErrBadRequest, op.Op)
	}
	if err == nil {
		_ = c.meta.SetCheckpoint(ctx, nodeID, op.Seq)
		_ = localSeq
	}
	return localSeq, err
}

// ReplayTo applies any operations after a node's checkpoint. This is the
// catch-up path used when a replica was offline or an apply failed.
func (c *Coordinator) ReplayTo(ctx context.Context, nodeID string) (int, error) {
	state, err := c.meta.Get(ctx)
	if err != nil { return 0, err }
	cp := state.Checkpoints[nodeID]
	applied := 0
	for _, op := range state.OpLog {
		if op.Seq <= cp { continue }
		// A deleted index leaves historical ops behind; replaying them into a
		// node that no longer hosts the shard would fail and pin the
		// checkpoint forever.
		if _, ok := state.Indexes[op.Index]; !ok { continue }
		if _, err := c.applyOnNode(ctx, nodeID, op); err != nil { return applied, err }
		applied++
	}
	return applied, nil
}

func (c *Coordinator) GetDocument(ctx context.Context, indexName, docID string) (*core.Document, error) {
	meta, assignments, err := c.indexMeta(ctx, indexName)
	if err != nil { return nil, err }
	shardID := ShardForDoc(docID, meta.Shards)
	assign, ok := assignmentForShard(assignments, shardID)
	if !ok { return nil, fmt.Errorf("%w: assignment", ErrNotFound) }
	var lastErr error
	for _, nodeID := range assign.Nodes {
		if n, ok := c.Node(nodeID); ok {
			if doc, err := n.GetDocument(ctx, indexName, shardID, docID); err == nil { return doc, nil } else { lastErr = err }
		}
	}
	if lastErr == nil { lastErr = fmt.Errorf("%w: doc %s", ErrNotFound, docID) }
	return nil, lastErr
}

// Search fans out to every primary shard and merges top hits and facet counts.
func (c *Coordinator) Search(ctx context.Context, indexName string, p query.Params) (*core.SearchResponse, error) {
	_, assignments, err := c.indexMeta(ctx, indexName)
	if err != nil { return nil, err }
	p.Normalize()
	type result struct { resp *core.SearchResponse; err error }
	results := make([]result, len(assignments))
	var wg sync.WaitGroup
	for i, a := range assignments {
		wg.Add(1)
		go func(i int, a ShardAssignment) {
			defer wg.Done()
			var lastErr error
			for _, nodeID := range a.Nodes {
				n, ok := c.Node(nodeID)
				if !ok { continue }
				resp, err := n.SearchShard(ctx, indexName, a.ShardID, p)
				if err == nil { results[i] = result{resp: resp}; return }
				lastErr = err
			}
			if lastErr == nil { lastErr = fmt.Errorf("%w: shard %d", ErrNotFound, a.ShardID) }
			results[i] = result{err: lastErr}
		}(i, a)
	}
	wg.Wait()

	merged := &core.SearchResponse{Mode: p.Mode}
	var failures []string
	for _, r := range results {
		if r.err != nil { failures = append(failures, r.err.Error()); continue }
		if r.resp == nil { continue }
		merged.Hits = append(merged.Hits, r.resp.Hits...)
		merged.Tokens = append(merged.Tokens, r.resp.Tokens...)
		merged.Suggestions = append(merged.Suggestions, r.resp.Suggestions...)
		merged.Facets = mergeFacets(merged.Facets, r.resp.Facets)
		merged.Stats.Total += r.resp.Stats.Total
		merged.Stats.Shards.Total++
		merged.Stats.Shards.Successful++
	}
	sort.SliceStable(merged.Hits, func(i, j int) bool {
		if merged.Hits[i].Score == merged.Hits[j].Score { return merged.Hits[i].ID < merged.Hits[j].ID }
		return merged.Hits[i].Score > merged.Hits[j].Score
	})
	if len(merged.Hits) > p.Size { merged.Hits = merged.Hits[:p.Size] }
	if len(merged.Hits) > 0 { merged.Stats.MaxScore = merged.Hits[0].Score }
	merged.Stats.Shards.Failed = len(failures)
	merged.Stats.Shards.Failures = failures
	return merged, nil
}

func mergeFacets(dst, src []core.Facet) []core.Facet {
	byField := map[string]int{}
	for i, f := range dst { byField[f.Field] = i }
	for _, f := range src {
		idx, ok := byField[f.Field]
		if !ok {
			byField[f.Field] = len(dst)
			dst = append(dst, f)
			continue
		}
		dst[idx].Buckets = append(dst[idx].Buckets, f.Buckets...)
		if f.Stats != nil {
			if dst[idx].Stats == nil { s := *f.Stats; dst[idx].Stats = &s } else {
				s := dst[idx].Stats
				if s.Count == 0 { *s = *f.Stats } else {
					total := s.Count + f.Stats.Count
					s.Avg = (s.Avg*float64(s.Count) + f.Stats.Avg*float64(f.Stats.Count)) / float64(total)
					s.Sum += f.Stats.Sum
					s.Count = total
					if f.Stats.Min < s.Min { s.Min = f.Stats.Min }
					if f.Stats.Max > s.Max { s.Max = f.Stats.Max }
				}
			}
		}
	}
	for i := range dst {
		counts := map[string]int{}
		for _, b := range dst[i].Buckets { counts[b.Key] += b.Count }
		buckets := make([]core.FacetBucket, 0, len(counts))
		for k, c := range counts { buckets = append(buckets, core.FacetBucket{Key: k, Count: c}) }
		sort.Slice(buckets, func(i,j int) bool {
			if buckets[i].Count == buckets[j].Count { return buckets[i].Key < buckets[j].Key }
			return buckets[i].Count > buckets[j].Count
		})
		if len(buckets) > 20 { buckets = buckets[:20] }
		dst[i].Buckets = buckets
	}
	return dst
}

func (c *Coordinator) Suggest(ctx context.Context, indexName, text string, limit int) ([]core.Suggestion, error) {
	_, assignments, err := c.indexMeta(ctx, indexName)
	if err != nil { return nil, err }
	if limit <= 0 { limit = 5 }
	seen := map[string]bool{}
	var out []core.Suggestion
	for _, a := range assignments {
		for _, nodeID := range a.Nodes {
			n, ok := c.Node(nodeID)
			if !ok { continue }
			sh, ok := n.GetShard(indexName, a.ShardID)
			if !ok { continue }
			for _, s := range sh.Suggest(text, defaultFields(sh.Schema), limit) {
				if seen[s.Text] { continue }
				seen[s.Text] = true
				out = append(out, s)
			}
			break
		}
	}
	sort.Slice(out, func(i,j int) bool { return out[i].Score > out[j].Score })
	if len(out) > limit { out = out[:limit] }
	return out, nil
}

func defaultFields(s core.Schema) []string {
	var out []string
	for _, f := range s.Fields {
		if f.Type == core.TypeText { out = append(out, f.Name); if len(out) >= 2 { break } }
	}
	return out
}

func (c *Coordinator) Stats(ctx context.Context) (*ClusterState, error) {
	state, err := c.meta.Get(ctx)
	if err != nil { return nil, err }
	return state, nil
}

// MarkNodeDown / MarkNodeUp are hooks used by failover tests and health checks.
func (c *Coordinator) MarkNodeDown(nodeID string) { c.setNodeHealth(nodeID, false) }
func (c *Coordinator) MarkNodeUp(nodeID string)   { c.setNodeHealth(nodeID, true) }
func (c *Coordinator) setNodeHealth(nodeID string, healthy bool) {
	ctx := context.Background()
	st, err := c.meta.Get(ctx)
	if err != nil { return }
	if _, ok := st.Nodes[nodeID]; !ok { return }
	_ = c.meta.SetNodeHealth(ctx, nodeID, healthy)
}

// Rebalance assigns shards of healthy indices across currently healthy nodes.
// It is intentionally simple: assignments are recomputed round-robin and new
// nodes open their shard copies; existing shards remain readable.
func (c *Coordinator) Rebalance(ctx context.Context) error {
	st, err := c.meta.Get(ctx)
	if err != nil { return err }
	var ids []string
	for id, info := range st.Nodes { if info.Healthy { ids = append(ids, id) } }
	sort.Strings(ids)
	if len(ids) == 0 { return nil }
	for name, meta := range st.Indexes {
		assigns := make([]ShardAssignment, meta.Shards)
		for i := 0; i < meta.Shards; i++ {
			nodes := []string{ids[i%len(ids)]}
			for r := 1; r <= meta.Replicas; r++ { nodes = append(nodes, ids[(i+r)%len(ids)]) }
			assigns[i] = ShardAssignment{Index: name, ShardID: i, Nodes: dedupeStrings(nodes)}
		}
		if err := c.meta.SetAssignments(ctx, name, assigns); err != nil { return err }
		for _, a := range assigns {
			for _, id := range a.Nodes {
				if n, ok := c.Node(id); ok { _, _ = n.OpenShard(name, a.ShardID, meta.Schema) }
			}
		}
	}
	return nil
}

func IsNotFound(err error) bool { return errors.Is(err, ErrNotFound) }
func IsBadRequest(err error) bool { return errors.Is(err, ErrBadRequest) }







// Autocomplete fans out prefix completion over shard primaries.
func (c *Coordinator) Autocomplete(ctx context.Context, indexName, prefix, field string, limit int) ([]core.Suggestion, error) {
	_, assignments, err := c.indexMeta(ctx, indexName)
	if err != nil { return nil, err }
	if limit <= 0 { limit = 10 }
	seen := map[string]bool{}
	var out []core.Suggestion
	for _, a := range assignments {
		for _, nodeID := range a.Nodes {
			n, ok := c.Node(nodeID)
			if !ok { continue }
			sh, ok := n.GetShard(indexName, a.ShardID)
			if !ok { continue }
			f := field
			if f == "" { f = defaultFields(sh.Schema)[0] }
			for _, s := range sh.Autocomplete(prefix, f, limit) {
				if seen[s.Text] { continue }
				seen[s.Text] = true
				out = append(out, s)
			}
			break
		}
	}
	sort.Slice(out, func(i,j int) bool {
		if out[i].Score == out[j].Score { return out[i].Text < out[j].Text }
		return out[i].Score > out[j].Score
	})
	if len(out) > limit { out = out[:limit] }
	return out, nil
}

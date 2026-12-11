package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/lumen-search/lumen/internal/core"
	"github.com/lumen-search/lumen/internal/index"
	"github.com/lumen-search/lumen/internal/query"
)

var (
	ErrNotFound      = errors.New("not found")
	ErrAlreadyExists = errors.New("already exists")
	ErrBadRequest    = errors.New("bad request")
)

// IndexMeta is cluster metadata for an index.
type IndexMeta struct {
	Name      string      `json:"name"`
	Shards    int         `json:"shard_count"`
	Replicas  int         `json:"replica_count"`
	Schema    core.Schema `json:"schema"`
	CreatedAt int64       `json:"create_time"`
	Version   int64       `json:"version"`
}

// ShardAssignment maps a shard to nodes. The first is primary.
type ShardAssignment struct {
	Index   string   `json:"index"`
	ShardID int      `json:"shard_id"`
	Nodes   []string `json:"nodes"` // node IDs
}

type ClusterState struct {
	Indexes     map[string]IndexMeta     `json:"indexes"`
	Assignments map[string][]ShardAssignment `json:"assignments"` // index -> shard assignments
	Nodes       map[string]NodeInfo      `json:"nodes"`
	OpLog       []ReplicationOp          `json:"op_log,omitempty"`
	Checkpoints map[string]uint64        `json:"checkpoints,omitempty"` // node id -> last replicated seq
}

type NodeInfo struct {
	ID       string `json:"id"`
	Address  string `json:"address"` // gRPC/HTTP base
	DataDir  string `json:"data_dir"`
	Role     string `json:"role"`
	Healthy  bool   `json:"healthy"`
}

func NewClusterState() *ClusterState {
	return &ClusterState{Indexes: map[string]IndexMeta{}, Assignments: map[string][]ShardAssignment{}, Nodes: map[string]NodeInfo{}, Checkpoints: map[string]uint64{}}
}

func (s *ClusterState) Clone() *ClusterState {
	b, _ := json.Marshal(s)
	var out ClusterState
	_ = json.Unmarshal(b, &out)
	if out.Indexes == nil { out.Indexes = map[string]IndexMeta{} }
	if out.Assignments == nil { out.Assignments = map[string][]ShardAssignment{} }
	if out.Nodes == nil { out.Nodes = map[string]NodeInfo{} }; if out.Checkpoints == nil { out.Checkpoints = map[string]uint64{} }
	return &out
}

// MetadataStore is the cluster metadata authority. In production this is
// backed by Raft; tests may use MemoryMetaStore.
type MetadataStore interface {
	Get(ctx context.Context) (*ClusterState, error)
	CreateIndex(ctx context.Context, meta IndexMeta, assignments []ShardAssignment) (*ClusterState, error)
	DeleteIndex(ctx context.Context, name string) (*ClusterState, error)
	RegisterNode(ctx context.Context, info NodeInfo) (*ClusterState, error)
	SetNodeHealth(ctx context.Context, nodeID string, healthy bool) error
	SetAssignments(ctx context.Context, indexName string, assignments []ShardAssignment) error
	AppendOp(ctx context.Context, op ReplicationOp) error
	SetCheckpoint(ctx context.Context, nodeID string, seq uint64) error
}

type MemoryMetaStore struct {
	mu    sync.Mutex
	state *ClusterState
}

func NewMemoryMetaStore() *MemoryMetaStore { return &MemoryMetaStore{state: NewClusterState()} }

func (m *MemoryMetaStore) Get(_ context.Context) (*ClusterState, error) {
	m.mu.Lock(); defer m.mu.Unlock()
	return m.state.Clone(), nil
}

func (m *MemoryMetaStore) RegisterNode(_ context.Context, info NodeInfo) (*ClusterState, error) {
	m.mu.Lock(); defer m.mu.Unlock()
	if info.ID == "" { return nil, fmt.Errorf("%w: node id required", ErrBadRequest) }
	info.Healthy = true
	m.state.Nodes[info.ID] = info
	return m.state.Clone(), nil
}

func (m *MemoryMetaStore) CreateIndex(_ context.Context, meta IndexMeta, assignments []ShardAssignment) (*ClusterState, error) {
	m.mu.Lock(); defer m.mu.Unlock()
	if meta.Name == "" { return nil, fmt.Errorf("%w: index name required", ErrBadRequest) }
	if _, exists := m.state.Indexes[meta.Name]; exists {
		return nil, fmt.Errorf("%w: index %s", ErrAlreadyExists, meta.Name)
	}
	meta.CreatedAt = time.Now().Unix()
	meta.Version = 1
	m.state.Indexes[meta.Name] = meta
	m.state.Assignments[meta.Name] = assignments
	return m.state.Clone(), nil
}

func (m *MemoryMetaStore) DeleteIndex(_ context.Context, name string) (*ClusterState, error) {
	m.mu.Lock(); defer m.mu.Unlock()
	if _, exists := m.state.Indexes[name]; !exists {
		return nil, fmt.Errorf("%w: index %s", ErrNotFound, name)
	}
	delete(m.state.Indexes, name)
	delete(m.state.Assignments, name)
	return m.state.Clone(), nil
}
func (m *MemoryMetaStore) SetNodeHealth(_ context.Context, nodeID string, healthy bool) error {
	m.mu.Lock(); defer m.mu.Unlock()
	info, ok := m.state.Nodes[nodeID]
	if !ok { return fmt.Errorf("%w: node %s", ErrNotFound, nodeID) }
	info.Healthy = healthy
	m.state.Nodes[nodeID] = info
	return nil
}

func (m *MemoryMetaStore) SetAssignments(_ context.Context, name string, assignments []ShardAssignment) error {
	m.mu.Lock(); defer m.mu.Unlock()
	m.state.Assignments[name] = assignments
	return nil
}

func (m *MemoryMetaStore) AppendOp(_ context.Context, op ReplicationOp) error {
	m.mu.Lock(); defer m.mu.Unlock()
	m.state.OpLog = append(m.state.OpLog, op)
	return nil
}

func (m *MemoryMetaStore) SetCheckpoint(_ context.Context, nodeID string, seq uint64) error {
	m.mu.Lock(); defer m.mu.Unlock()
	if seq > m.state.Checkpoints[nodeID] { m.state.Checkpoints[nodeID] = seq }
	return nil
}

// Node hosts local shards and serves local operations.
type Node struct {
	Info  NodeInfo
	mu    sync.RWMutex
	shards map[string]map[int]*index.Shard // index -> shardID -> shard
	meta   MetadataStore
}

func NewNode(info NodeInfo, meta MetadataStore) *Node {
	return &Node{Info: info, meta: meta, shards: map[string]map[int]*index.Shard{}}
}

func (n *Node) Close() error {
	n.mu.Lock(); defer n.mu.Unlock()
	var first error
	for _, m := range n.shards {
		for _, sh := range m {
			if err := sh.Close(); err != nil && first == nil { first = err }
		}
	}
	return first
}

func (n *Node) shardPath(indexName string, shardID int) string {
	return filepath.Join(n.Info.DataDir, "indices", indexName, fmt.Sprintf("shard_%d", shardID))
}

func (n *Node) OpenShard(indexName string, shardID int, schema core.Schema) (*index.Shard, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if _, ok := n.shards[indexName]; !ok { n.shards[indexName] = map[int]*index.Shard{} }
	if sh, ok := n.shards[indexName][shardID]; ok { return sh, nil }
	dir := n.shardPath(indexName, shardID)
	if err := os.MkdirAll(dir, 0o755); err != nil { return nil, err }
	sh, err := index.Open(dir, schema, uint32(shardID))
	if err != nil { return nil, err }
	n.shards[indexName][shardID] = sh
	return sh, nil
}

// DeleteShard closes the shard and removes its on-disk files. Recreation must
// start from a clean directory; otherwise stale documents and their term
// statistics leak into the new index and make scoring non-reproducible.
func (n *Node) DeleteShard(indexName string, shardID int) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	var first error
	if m, ok := n.shards[indexName]; ok {
		if sh, ok := m[shardID]; ok {
			if err := sh.Close(); err != nil { first = err }
			delete(m, shardID)
		}
		if len(m) == 0 { delete(n.shards, indexName) }
	}
	dir := n.shardPath(indexName, shardID)
	if err := os.RemoveAll(dir); err != nil && first == nil { first = err }
	// Best effort: drop the index directory when this node no longer has any
	// shard of that index. os.Remove fails harmlessly if other shards remain.
	_ = os.Remove(filepath.Dir(dir))
	return first
}

func (n *Node) GetShard(indexName string, shardID int) (*index.Shard, bool) {
	n.mu.RLock(); defer n.mu.RUnlock()
	m, ok := n.shards[indexName]
	if !ok { return nil, false }
	sh, ok := m[shardID]
	return sh, ok
}

func (n *Node) IndexDocument(ctx context.Context, indexName string, shardID int, doc core.Document) (uint64, error) {
	sh, ok := n.GetShard(indexName, shardID)
	if !ok { return 0, fmt.Errorf("%w: shard %s/%d", ErrNotFound, indexName, shardID) }
	return sh.Add(doc)
}

func (n *Node) DeleteDocument(ctx context.Context, indexName string, shardID int, docID string) (uint64, error) {
	sh, ok := n.GetShard(indexName, shardID)
	if !ok { return 0, fmt.Errorf("%w: shard %s/%d", ErrNotFound, indexName, shardID) }
	return sh.Delete(docID)
}

func (n *Node) GetDocument(ctx context.Context, indexName string, shardID int, docID string) (*core.Document, error) {
	sh, ok := n.GetShard(indexName, shardID)
	if !ok { return nil, fmt.Errorf("%w: shard %s/%d", ErrNotFound, indexName, shardID) }
	d, found := sh.Get(docID)
	if !found { return nil, fmt.Errorf("%w: doc %s", ErrNotFound, docID) }
	return d, nil
}

func (n *Node) SearchShard(ctx context.Context, indexName string, shardID int, p query.Params) (*core.SearchResponse, error) {
	sh, ok := n.GetShard(indexName, shardID)
	if !ok { return nil, fmt.Errorf("%w: shard %s/%d", ErrNotFound, indexName, shardID) }
	return sh.Search(p)
}

func (n *Node) ShardStats(indexName string, shardID int) (index.Stats, error) {
	sh, ok := n.GetShard(indexName, shardID)
	if !ok { return index.Stats{}, fmt.Errorf("%w: shard %s/%d", ErrNotFound, indexName, shardID) }
	return sh.Stats(), nil
}

func (n *Node) ListLocalShards() []string {
	n.mu.RLock(); defer n.mu.RUnlock()
	var out []string
	for idx, m := range n.shards {
		for sid := range m {
			out = append(out, fmt.Sprintf("%s/%d", idx, sid))
		}
	}
	sort.Strings(out)
	return out
}

// ShardForDoc chooses a shard by a stable hash of the document ID.
func ShardForDoc(docID string, shardCount int) int {
	if shardCount <= 0 { return 0 }
	// FNV-1a 32-bit
	var h uint32 = 2166136261
	for i := 0; i < len(docID); i++ {
		h ^= uint32(docID[i])
		h *= 16777619
	}
	return int(h % uint32(shardCount))
}



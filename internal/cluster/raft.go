package cluster

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/hashicorp/raft"
)

// metaCommand is the unit of replication for cluster metadata. Commands are
// serialized as JSON and applied deterministically by every Raft peer.
type metaCommand struct {
	Type        string            `json:"type"`
	Index       IndexMeta         `json:"index,omitempty"`
	IndexName   string            `json:"index_name,omitempty"`
	Assignments []ShardAssignment `json:"assignments,omitempty"`
	Node        NodeInfo          `json:"node,omitempty"`
	NodeID      string            `json:"node_id,omitempty"`
	Healthy     bool              `json:"healthy,omitempty"`
	Op          ReplicationOp     `json:"op,omitempty"`
	Seq         uint64            `json:"seq,omitempty"`
}

type metaApplyResponse struct {
	State   *ClusterState `json:"state,omitempty"`
	ErrKind string        `json:"err_kind,omitempty"`
	ErrMsg  string        `json:"err_msg,omitempty"`
}

func commandError(kind, msg string) error {
	switch kind {
	case "not_found":
		return fmt.Errorf("%w: %s", ErrNotFound, msg)
	case "already_exists":
		return fmt.Errorf("%w: %s", ErrAlreadyExists, msg)
	case "bad_request":
		return fmt.Errorf("%w: %s", ErrBadRequest, msg)
	default:
		return fmt.Errorf("%s", msg)
	}
}

// metaFSM holds the authoritative ClusterState and is the Raft state machine.
type metaFSM struct {
	mu    sync.RWMutex
	state *ClusterState
}

func newMetaFSM() *metaFSM { return &metaFSM{state: NewClusterState()} }

func (f *metaFSM) clone() *ClusterState {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.state.Clone()
}

func (f *metaFSM) applyCommand(cmd metaCommand) (string, string) {
	switch cmd.Type {
	case "register_node":
		if cmd.Node.ID == "" {
			return "bad_request", "node id required"
		}
		info := cmd.Node
		info.Healthy = true
		f.state.Nodes[info.ID] = info
	case "create_index":
		if cmd.Index.Name == "" {
			return "bad_request", "index name required"
		}
		if _, exists := f.state.Indexes[cmd.Index.Name]; exists {
			return "already_exists", "index " + cmd.Index.Name
		}
		f.state.Indexes[cmd.Index.Name] = cmd.Index
		f.state.Assignments[cmd.Index.Name] = cmd.Assignments
	case "delete_index":
		if _, exists := f.state.Indexes[cmd.IndexName]; !exists {
			return "not_found", "index " + cmd.IndexName
		}
		delete(f.state.Indexes, cmd.IndexName)
		delete(f.state.Assignments, cmd.IndexName)
	case "set_node_health":
		info, ok := f.state.Nodes[cmd.NodeID]
		if !ok {
			return "not_found", "node " + cmd.NodeID
		}
		info.Healthy = cmd.Healthy
		f.state.Nodes[cmd.NodeID] = info
	case "set_assignments":
		f.state.Assignments[cmd.IndexName] = cmd.Assignments
	case "append_op":
		f.state.OpLog = append(f.state.OpLog, cmd.Op)
		if len(f.state.OpLog) > 10000 {
			f.state.OpLog = append([]ReplicationOp(nil), f.state.OpLog[len(f.state.OpLog)-10000:]...)
		}
	case "set_checkpoint":
		if cmd.Seq > f.state.Checkpoints[cmd.NodeID] {
			f.state.Checkpoints[cmd.NodeID] = cmd.Seq
		}
	default:
		return "bad_request", "unknown metadata command " + cmd.Type
	}
	return "", ""
}

func (f *metaFSM) Apply(l *raft.Log) interface{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	var cmd metaCommand
	if err := json.Unmarshal(l.Data, &cmd); err != nil {
		return metaApplyResponse{ErrKind: "bad_request", ErrMsg: "decode command: " + err.Error()}
	}
	kind, msg := f.applyCommand(cmd)
	return metaApplyResponse{State: f.state.Clone(), ErrKind: kind, ErrMsg: msg}
}

type metaFSMSnapshot struct {
	state *ClusterState
}

func (f *metaFSM) Snapshot() (raft.FSMSnapshot, error) {
	return &metaFSMSnapshot{state: f.clone()}, nil
}

func (f *metaFSM) Restore(r io.ReadCloser) error {
	defer r.Close()
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	state := NewClusterState()
	if len(b) > 0 {
		if err := json.Unmarshal(b, state); err != nil {
			return err
		}
	}
	if state.Indexes == nil {
		state.Indexes = map[string]IndexMeta{}
	}
	if state.Assignments == nil {
		state.Assignments = map[string][]ShardAssignment{}
	}
	if state.Nodes == nil {
		state.Nodes = map[string]NodeInfo{}
	}
	if state.Checkpoints == nil {
		state.Checkpoints = map[string]uint64{}
	}
	f.mu.Lock()
	f.state = state
	f.mu.Unlock()
	return nil
}

func (s *metaFSMSnapshot) Persist(sink raft.SnapshotSink) error {
	b, err := json.Marshal(s.state)
	if err != nil {
		_ = sink.Cancel()
		return err
	}
	if _, err := sink.Write(b); err != nil {
		_ = sink.Cancel()
		return err
	}
	return sink.Close()
}

func (s *metaFSMSnapshot) Release() {}

// RaftOptions configures a RaftMetaStore.
type RaftOptions struct {
	NodeID    string    // unique raft server id
	DataDir   string    // directory for the raft log and snapshots
	Bootstrap bool      // bootstrap a single-node cluster when empty
	LogOutput io.Writer // optional raft log destination
}

// RaftMetaStore is a MetadataStore backed by an embedded single-node Raft
// group. It persists the replicated log and snapshots to disk, so metadata
// survives restarts, and uses the same ClusterState model as MemoryMetaStore.
type RaftMetaStore struct {
	fsm  *metaFSM
	raft *raft.Raft
}

func NewRaftMetaStore(opts RaftOptions) (*RaftMetaStore, error) {
	if opts.NodeID == "" {
		opts.NodeID = "lumen-0"
	}
	if opts.DataDir == "" {
		return nil, fmt.Errorf("raft: data dir required")
	}
	if err := os.MkdirAll(opts.DataDir, 0o755); err != nil {
		return nil, err
	}
	logDir := filepath.Join(opts.DataDir, "raft")
	store, err := newFileStore(logDir)
	if err != nil {
		return nil, err
	}
	snaps, err := raft.NewFileSnapshotStore(logDir, 2, opts.LogOutput)
	if err != nil {
		return nil, err
	}
	cfg := raft.DefaultConfig()
	cfg.LocalID = raft.ServerID(opts.NodeID)
	cfg.LogLevel = "WARN"
	cfg.SnapshotThreshold = 512
	cfg.SnapshotInterval = 30 * time.Second
	if opts.LogOutput != nil {
		cfg.LogOutput = opts.LogOutput
	}
	addr, transport := raft.NewInmemTransport(raft.NewInmemAddr())
	fsm := newMetaFSM()
	r, err := raft.NewRaft(cfg, fsm, store, store, snaps, transport)
	if err != nil {
		return nil, err
	}
	if opts.Bootstrap {
		hasState, err := raft.HasExistingState(store, store, snaps)
		if err != nil {
			return nil, err
		}
		if !hasState {
			future := r.BootstrapCluster(raft.Configuration{Servers: []raft.Server{{
				ID:      cfg.LocalID,
				Address: addr,
			}}})
			if err := future.Error(); err != nil && err != raft.ErrCantBootstrap {
				_ = r.Shutdown().Error()
				return nil, err
			}
		}
	}
	return &RaftMetaStore{fsm: fsm, raft: r}, nil
}

func (s *RaftMetaStore) Close() error {
	if s == nil || s.raft == nil {
		return nil
	}
	return s.raft.Shutdown().Error()
}

func (s *RaftMetaStore) apply(cmd metaCommand) (*ClusterState, error) {
	data, err := json.Marshal(cmd)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if s.raft.State() == raft.Leader {
			future := s.raft.Apply(data, 3*time.Second)
			if err := future.Error(); err != nil {
				retry := err == raft.ErrNotLeader || err == raft.ErrLeadershipLost || err == raft.ErrEnqueueTimeout
				if retry && time.Now().Before(deadline) {
					time.Sleep(20 * time.Millisecond)
					continue
				}
				return nil, err
			}
			resp, ok := future.Response().(metaApplyResponse)
			if !ok {
				return nil, fmt.Errorf("raft: unexpected apply response %T", future.Response())
			}
			if resp.ErrKind != "" {
				return nil, commandError(resp.ErrKind, resp.ErrMsg)
			}
			return resp.State, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("raft: %w", raft.ErrNotLeader)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (s *RaftMetaStore) Get(_ context.Context) (*ClusterState, error) {
	return s.fsm.clone(), nil
}

func (s *RaftMetaStore) RegisterNode(_ context.Context, info NodeInfo) (*ClusterState, error) {
	return s.apply(metaCommand{Type: "register_node", Node: info})
}

func (s *RaftMetaStore) CreateIndex(_ context.Context, meta IndexMeta, assignments []ShardAssignment) (*ClusterState, error) {
	if meta.CreatedAt == 0 {
		meta.CreatedAt = time.Now().Unix()
	}
	if meta.Version == 0 {
		meta.Version = 1
	}
	return s.apply(metaCommand{Type: "create_index", Index: meta, Assignments: assignments})
}

func (s *RaftMetaStore) DeleteIndex(_ context.Context, name string) (*ClusterState, error) {
	return s.apply(metaCommand{Type: "delete_index", IndexName: name})
}

func (s *RaftMetaStore) SetNodeHealth(_ context.Context, nodeID string, healthy bool) error {
	_, err := s.apply(metaCommand{Type: "set_node_health", NodeID: nodeID, Healthy: healthy})
	return err
}

func (s *RaftMetaStore) SetAssignments(_ context.Context, indexName string, assignments []ShardAssignment) error {
	_, err := s.apply(metaCommand{Type: "set_assignments", IndexName: indexName, Assignments: assignments})
	return err
}

func (s *RaftMetaStore) AppendOp(_ context.Context, op ReplicationOp) error {
	_, err := s.apply(metaCommand{Type: "append_op", Op: op})
	return err
}

func (s *RaftMetaStore) SetCheckpoint(_ context.Context, nodeID string, seq uint64) error {
	_, err := s.apply(metaCommand{Type: "set_checkpoint", NodeID: nodeID, Seq: seq})
	return err
}

var _ MetadataStore = (*RaftMetaStore)(nil)

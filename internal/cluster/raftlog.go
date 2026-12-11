package cluster

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/hashicorp/raft"
)

// fileStore is a small file-backed implementation of raft.LogStore and
// raft.StableStore. Metadata operations are low volume (index and assignment
// changes), so the whole log is serialized atomically on every mutation. This
// keeps the format simple and dependency free while remaining crash safe: the
// new contents are written to a temporary file and renamed into place.
type fileStore struct {
	mu     sync.Mutex
	path   string
	logs   map[uint64]*raft.Log
	stable map[string]string // hex encoded key -> base64 value
	u64    map[string]uint64 // hex encoded key -> uint64 value
}

type fileStoreData struct {
	Logs   map[uint64]*raft.Log `json:"logs"`
	Stable map[string]string    `json:"stable"`
	U64    map[string]uint64    `json:"u64"`
}

func newFileStore(dir string) (*fileStore, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	fs := &fileStore{
		path:   filepath.Join(dir, "raft-state.json"),
		logs:   map[uint64]*raft.Log{},
		stable: map[string]string{},
		u64:    map[string]uint64{},
	}
	if err := fs.load(); err != nil {
		return nil, err
	}
	return fs, nil
}

func (f *fileStore) load() error {
	b, err := os.ReadFile(f.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if len(b) == 0 {
		return nil
	}
	var data fileStoreData
	if err := json.Unmarshal(b, &data); err != nil {
		return fmt.Errorf("raft state: %w", err)
	}
	if data.Logs != nil {
		f.logs = data.Logs
	}
	if data.Stable != nil {
		f.stable = data.Stable
	}
	if data.U64 != nil {
		f.u64 = data.U64
	}
	return nil
}

func (f *fileStore) persist() error {
	data := fileStoreData{Logs: f.logs, Stable: f.stable, U64: f.u64}
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	tmp := f.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, f.path)
}

func (f *fileStore) FirstIndex() (uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.logs) == 0 {
		return 0, nil
	}
	first := uint64(0)
	for idx := range f.logs {
		if first == 0 || idx < first {
			first = idx
		}
	}
	return first, nil
}

func (f *fileStore) LastIndex() (uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var last uint64
	for idx := range f.logs {
		if idx > last {
			last = idx
		}
	}
	return last, nil
}

func (f *fileStore) GetLog(index uint64, out *raft.Log) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.logs[index]
	if !ok {
		return raft.ErrLogNotFound
	}
	*out = *l
	if out.Data != nil {
		out.Data = append([]byte(nil), out.Data...)
	}
	return nil
}

func (f *fileStore) StoreLog(l *raft.Log) error {
	return f.StoreLogs([]*raft.Log{l})
}

func (f *fileStore) StoreLogs(logs []*raft.Log) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, l := range logs {
		cp := *l
		if l.Data != nil {
			cp.Data = append([]byte(nil), l.Data...)
		}
		f.logs[l.Index] = &cp
	}
	return f.persist()
}

func (f *fileStore) DeleteRange(min, max uint64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for idx := range f.logs {
		if idx >= min && idx <= max {
			delete(f.logs, idx)
		}
	}
	return f.persist()
}

func (f *fileStore) Set(key []byte, val []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stable[hex.EncodeToString(key)] = base64.StdEncoding.EncodeToString(val)
	return f.persist()
}

func (f *fileStore) Get(key []byte) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.stable[hex.EncodeToString(key)]
	if !ok {
		return nil, nil
	}
	return base64.StdEncoding.DecodeString(v)
}

func (f *fileStore) SetUint64(key []byte, val uint64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.u64[hex.EncodeToString(key)] = val
	return f.persist()
}

func (f *fileStore) GetUint64(key []byte) (uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.u64[hex.EncodeToString(key)], nil
}


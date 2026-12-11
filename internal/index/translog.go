package index

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"os"
	"sync"

	"github.com/lumen-search/lumen/internal/segment"
)

// translogOp is one durable operation. Seq is a per-shard monotonic sequence
// number; a commit records the highest applied Seq, and recovery replays every
// operation with a greater Seq.
type translogOp struct {
	Op  string            `json:"op"`
	Seq uint64            `json:"seq"`
	Doc segment.InputDoc  `json:"doc,omitempty"`
	Ext string            `json:"ext,omitempty"`
}

type translog struct {
	mu   sync.Mutex
	f    *os.File
	sync bool
}

// openTranslog opens (creating if needed) the translog, validates its frame
// CRCs, truncates any torn tail and returns the operations after `after`.
func openTranslog(path string, syncWrites bool, after uint64) (*translog, []translogOp, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, nil, err
	}
	all, validLen, err := readFrames(f)
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if err := f.Truncate(validLen); err != nil {
		f.Close()
		return nil, nil, err
	}
	if _, err := f.Seek(validLen, 0); err != nil {
		f.Close()
		return nil, nil, err
	}
	var ops []translogOp
	for _, op := range all {
		if op.Seq > after {
			ops = append(ops, op)
		}
	}
	return &translog{f: f, sync: syncWrites}, ops, nil
}

func readFrames(f *os.File) ([]translogOp, int64, error) {
	st, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	size := st.Size()
	buf := make([]byte, size)
	if size > 0 {
		if _, err := f.ReadAt(buf, 0); err != nil {
			return nil, 0, err
		}
	}
	var ops []translogOp
	var pos int64
	for pos+8 <= size {
		n := int64(binary.LittleEndian.Uint32(buf[pos : pos+4]))
		want := binary.LittleEndian.Uint32(buf[pos+4 : pos+8])
		if n <= 0 || pos+8+n > size {
			break
		}
		payload := buf[pos+8 : pos+8+n]
		if crc32.ChecksumIEEE(payload) != want {
			break
		}
		var op translogOp
		if err := json.Unmarshal(payload, &op); err != nil {
			break
		}
		ops = append(ops, op)
		pos += 8 + n
	}
	return ops, pos, nil
}

func (t *translog) append(op translogOp) error {
	payload, err := json.Marshal(op)
	if err != nil {
		return err
	}
	var hdr [8]byte
	binary.LittleEndian.PutUint32(hdr[:4], uint32(len(payload)))
	binary.LittleEndian.PutUint32(hdr[4:], crc32.ChecksumIEEE(payload))
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, err := t.f.Write(hdr[:]); err != nil {
		return err
	}
	if _, err := t.f.Write(payload); err != nil {
		return err
	}
	if t.sync {
		return t.f.Sync()
	}
	return nil
}

func (t *translog) reset() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.f.Truncate(0); err != nil {
		return err
	}
	if _, err := t.f.Seek(0, 0); err != nil {
		return err
	}
	return t.f.Sync()
}

func (t *translog) close() error {
	if t == nil || t.f == nil {
		return nil
	}
	return t.f.Close()
}

func (t *translog) String() string { return fmt.Sprintf("translog(%s)", t.f.Name()) }

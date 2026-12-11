package cluster

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/lumen-search/lumen/internal/core"
	"github.com/lumen-search/lumen/internal/snapshot"
)

// IndexSnapshot describes one uploaded snapshot of an index.
type IndexSnapshot struct {
	Index     string    `json:"index"`
	Bucket    string    `json:"bucket"`
	Prefix    string    `json:"prefix"`
	Shards    int       `json:"shards"`
	Files     int       `json:"files"`
	Bytes     int64     `json:"bytes"`
	CreatedAt time.Time `json:"created_at"`
}

type snapshotManifest struct {
	Index       string            `json:"index"`
	Schema      core.Schema       `json:"schema"`
	Assignments []ShardAssignment `json:"assignments"`
	CreatedAt   time.Time         `json:"created_at"`
	Shards      int               `json:"shards"`
	Bytes       int64             `json:"bytes"`
	Files       []string          `json:"files"`
}

// SetSnapshotStore configures the object store used by SnapshotIndex. Passing
// nil disables snapshots.
func (c *Coordinator) SetSnapshotStore(s snapshot.Uploader) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.snaps = s
}

// SnapshotIndex uploads every primary shard of an index to object storage and
// writes a manifest describing the shard layout.
func (c *Coordinator) SnapshotIndex(ctx context.Context, indexName string) (IndexSnapshot, error) {
	c.mu.RLock()
	store := c.snaps
	c.mu.RUnlock()
	var out IndexSnapshot
	if store == nil {
		return out, fmt.Errorf("%w: snapshot store is not configured", ErrBadRequest)
	}
	meta, assignments, err := c.indexMeta(ctx, indexName)
	if err != nil {
		return out, err
	}
	if err := store.EnsureBucket(ctx); err != nil {
		return out, fmt.Errorf("snapshot bucket: %w", err)
	}
	created := time.Now().UTC()
	prefix := fmt.Sprintf("%s/%s", indexName, created.Format("20060102T150405Z"))
	out = IndexSnapshot{Index: indexName, Bucket: store.Bucket(), Prefix: prefix, CreatedAt: created}

	var manifestFiles []string
	for _, a := range assignments {
		if len(a.Nodes) == 0 {
			continue
		}
		primary := a.Nodes[0]
		node, ok := c.Node(primary)
		if !ok {
			continue
		}
		dir := filepath.Join(node.Info.DataDir, "indices", indexName, fmt.Sprintf("shard_%d", a.ShardID))
		if _, err := os.Stat(dir); err != nil {
			continue
		}
		dest := fmt.Sprintf("%s/%s/shard_%d", prefix, primary, a.ShardID)
		files, bytes, err := store.UploadDir(ctx, dir, dest)
		if err != nil {
			return out, fmt.Errorf("upload shard %d: %w", a.ShardID, err)
		}
		out.Shards++
		out.Files += files
		out.Bytes += bytes
		manifestFiles = append(manifestFiles, dest)
	}

	manifest := snapshotManifest{
		Index:       indexName,
		Schema:      meta.Schema,
		Assignments: assignments,
		CreatedAt:   created,
		Shards:      out.Shards,
		Bytes:       out.Bytes,
		Files:       manifestFiles,
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return out, err
	}
	if err := store.UploadBytes(ctx, prefix+"/manifest.json", raw, "application/json"); err != nil {
		return out, err
	}
	return out, nil
}

// readManifest fetches and parses the snapshot manifest for a prefix, if present.
func readManifest(ctx context.Context, store snapshot.Uploader, prefix string) (*snapshotManifest, error) {
	raw, err := store.ReadObject(ctx, prefix+"/manifest.json")
	if err != nil {
		return nil, err
	}
	var m snapshotManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// ListIndexSnapshots returns snapshot prefixes for an index, oldest first.
func (c *Coordinator) ListIndexSnapshots(ctx context.Context, indexName string) ([]IndexSnapshot, error) {
	c.mu.RLock()
	store := c.snaps
	c.mu.RUnlock()
	if store == nil {
		return nil, fmt.Errorf("%w: snapshot store is not configured", ErrBadRequest)
	}
	if _, _, err := c.indexMeta(ctx, indexName); err != nil {
		return nil, err
	}
	ids, err := store.Prefixes(ctx, indexName+"/")
	if err != nil {
		return nil, err
	}
	out := make([]IndexSnapshot, 0, len(ids))
	for _, id := range ids {
		t, err := time.Parse("20060102T150405Z", id)
		if err != nil {
			continue
		}
		prefix := fmt.Sprintf("%s/%s", indexName, id)
		keys, err := store.ListPrefix(ctx, prefix+"/")
		if err != nil {
			return nil, err
		}
		snap := IndexSnapshot{
			Index:     indexName,
			Bucket:    store.Bucket(),
			Prefix:    prefix,
			Files:     len(keys),
			CreatedAt: t.UTC(),
		}
		if m, err := readManifest(ctx, store, prefix); err == nil {
			snap.Shards = m.Shards
			snap.Bytes = m.Bytes
		}
		out = append(out, snap)
	}
	return out, nil
}

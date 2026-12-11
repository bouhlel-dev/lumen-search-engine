package cluster

import (
	"context"
	"fmt"
	"path"
	"strings"
	"sync"
	"testing"

	"github.com/lumen-search/lumen/internal/core"
	"github.com/lumen-search/lumen/internal/query"
)

type fakeUploader struct {
	mu      sync.Mutex
	bucket  string
	objects map[string][]byte
}

func newFakeUploader() *fakeUploader {
	return &fakeUploader{bucket: "test-bucket", objects: map[string][]byte{}}
}

func (f *fakeUploader) Bucket() string { return f.bucket }

func (f *fakeUploader) EnsureBucket(context.Context) error { return nil }

func (f *fakeUploader) UploadFile(_ context.Context, key, p string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[key] = []byte(p)
	return int64(len(p)), nil
}

func (f *fakeUploader) UploadBytes(_ context.Context, key string, data []byte, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[key] = append([]byte(nil), data...)
	return nil
}

func (f *fakeUploader) UploadDir(_ context.Context, dir, prefix string) (int, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	// The real store walks dir; for the fake, record one object per shard.
	f.objects[prefix+"/segment.bin"] = []byte(dir)
	return 1, int64(len(dir)), nil
}

func (f *fakeUploader) ListPrefix(_ context.Context, prefix string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for k := range f.objects {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	return out, nil
}

func (f *fakeUploader) ReadObject(_ context.Context, key string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, ok := f.objects[key]
	if !ok {
		return nil, fmt.Errorf("object %q not found", key)
	}
	out := append([]byte(nil), data...)
	return out, nil
}

func (f *fakeUploader) Prefixes(ctx context.Context, prefix string) ([]string, error) {
	keys, err := f.ListPrefix(ctx, prefix)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	for _, k := range keys {
		rest := strings.TrimPrefix(k, prefix)
		if i := strings.IndexByte(rest, '/'); i > 0 {
			rest = rest[:i]
		}
		if rest != "" && !seen[rest] {
			seen[rest] = true
			out = append(out, rest)
		}
	}
	return out, nil
}

func TestSnapshotIndexUploadsManifest(t *testing.T) {
	c, _ := newTestCoordinator(t)
	defer c.Close()
	ctx := context.Background()
	cfg := core.IndexConfig{Name: "snap", Shards: 3, Replicas: 1, Schema: core.DefaultSchema(4)}
	if err := c.CreateIndex(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		doc := core.Document{ID: fmt.Sprintf("d%d", i), Lang: "en", Fields: map[string]any{"title": "snapshot", "body": "alpha beta", "lang": "en"}}
		if _, err := c.IndexDocument(ctx, "snap", doc); err != nil {
			t.Fatal(err)
		}
	}
	// Trigger NRT refresh so shard files exist on disk.
	if _, err := c.Search(ctx, "snap", query.Params{Query: query.Query{Kind: "match", Field: "body", Text: "alpha"}, Size: 3}); err != nil {
		t.Fatal(err)
	}

	up := newFakeUploader()
	c.SetSnapshotStore(up)

	snap, err := c.SnapshotIndex(ctx, "snap")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Index != "snap" || snap.Shards != 3 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	if snap.Files < 3 {
		t.Fatalf("files=%d", snap.Files)
	}
	manifestKey := snap.Prefix + "/manifest.json"
	if _, ok := up.objects[manifestKey]; !ok {
		t.Fatalf("manifest %q missing; have %v", manifestKey, keysOf(up))
	}

	list, err := c.ListIndexSnapshots(ctx, "snap")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || path.Base(list[0].Prefix) != path.Base(snap.Prefix) {
		t.Fatalf("list=%+v", list)
	}
}

func keysOf(f *fakeUploader) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.objects))
	for k := range f.objects {
		out = append(out, k)
	}
	return out
}

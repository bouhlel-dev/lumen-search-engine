package cluster

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/lumen-search/lumen/internal/core"
	"github.com/lumen-search/lumen/internal/query"
)

func newTestCoordinator(t *testing.T) (*Coordinator, *MemoryMetaStore) {
	t.Helper()
	meta := NewMemoryMetaStore()
	c := NewCoordinator(meta)
	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("node-%d", i)
		info := NodeInfo{ID: id, Address: fmt.Sprintf("127.0.0.1:900%d", i), DataDir: t.TempDir(), Role: "node"}
		if err := c.RegisterNode(context.Background(), info); err != nil {
			t.Fatal(err)
		}
	}
	return c, meta
}

func TestCoordinatorIndexSearchReplicate(t *testing.T) {
	c, meta := newTestCoordinator(t)
	defer c.Close()
	ctx := context.Background()
	cfg := core.IndexConfig{Name: "wiki", Shards: 3, Replicas: 1, Schema: core.DefaultSchema(4)}
	if err := c.CreateIndex(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 30; i++ {
		doc := core.Document{ID: fmt.Sprintf("d%d", i), Lang: "en", Fields: map[string]any{
			"title": fmt.Sprintf("doc %d", i), "body": "alpha beta gamma", "lang": "en", "category": "science", "timestamp": int64(i), "popularity": float64(i),
		}}
		if _, err := c.IndexDocument(ctx, "wiki", doc); err != nil {
			t.Fatal(err)
		}
	}
	resp, err := c.Search(ctx, "wiki", query.Params{Query: query.Query{Kind: "match", Field: "body", Text: "alpha"}, Size: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Hits) != 10 {
		t.Fatalf("hits=%d", len(resp.Hits))
	}
	if resp.Stats.Total < 20 {
		t.Fatalf("total=%d", resp.Stats.Total)
	}

	state, err := meta.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Every assignment should have a live replica copy.
	for _, a := range state.Assignments["wiki"] {
		if len(a.Nodes) < 2 {
			t.Fatalf("assignment %+v missing replica", a)
		}
		for _, nodeID := range a.Nodes {
			if _, ok := state.Checkpoints[nodeID]; !ok {
				t.Fatalf("missing checkpoint for %s", nodeID)
			}
		}
	}
	// Get by ID follows routing.
	got, err := c.GetDocument(ctx, "wiki", "d7")
	if err != nil || got.ID != "d7" {
		t.Fatalf("get=%+v err=%v", got, err)
	}
}

func TestCoordinatorFailoverPromotesReplica(t *testing.T) {
	c, meta := newTestCoordinator(t)
	defer c.Close()
	ctx := context.Background()
	if err := c.CreateIndex(ctx, core.IndexConfig{Name: "fail", Shards: 1, Replicas: 2, Schema: core.DefaultSchema(4)}); err != nil {
		t.Fatal(err)
	}
	state, _ := meta.Get(ctx)
	primary := state.Assignments["fail"][0].Nodes[0]
	c.MarkNodeDown(primary)

	if _, err := c.IndexDocument(ctx, "fail", core.Document{ID: "x", Lang: "en", Fields: map[string]any{"title": "x", "body": "alpha", "lang": "en", "category": "c"}}); err != nil {
		t.Fatalf("write after failover: %v", err)
	}
	state2, _ := meta.Get(ctx)
	assign := state2.Assignments["fail"][0]
	if assign.Nodes[0] == primary {
		t.Fatalf("primary was not promoted: %+v", assign)
	}
	if _, err := c.GetDocument(ctx, "fail", "x"); err != nil {
		t.Fatalf("get after failover: %v", err)
	}
}

func TestCoordinatorRecoversShardsFromDisk(t *testing.T) {
	ctx := context.Background()
	meta := NewMemoryMetaStore()
	dirs := make([]string, 3)
	register := func(c *Coordinator) {
		for i := range dirs {
			if dirs[i] == "" { dirs[i] = t.TempDir() }
			info := NodeInfo{ID: fmt.Sprintf("node-%d", i), Address: fmt.Sprintf("127.0.0.1:900%d", i), DataDir: dirs[i], Role: "node"}
			if err := c.RegisterNode(ctx, info); err != nil { t.Fatal(err) }
		}
	}

	first := NewCoordinator(meta)
	register(first)
	if err := first.CreateIndex(ctx, core.IndexConfig{Name: "recover", Shards: 3, Replicas: 1, Schema: core.DefaultSchema(4)}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 15; i++ {
		doc := core.Document{ID: fmt.Sprintf("d%d", i), Lang: "en", Fields: map[string]any{
			"title": fmt.Sprintf("doc %d", i), "body": "alpha beta", "lang": "en", "category": "science",
		}}
		if _, err := first.IndexDocument(ctx, "recover", doc); err != nil { t.Fatal(err) }
	}
	before, err := first.Search(ctx, "recover", query.Params{Query: query.Query{Kind: "match", Field: "body", Text: "alpha"}, Size: 5})
	if err != nil { t.Fatal(err) }
	if len(before.Hits) == 0 { t.Fatal("no hits before restart") }
	if err := first.Close(); err != nil { t.Fatal(err) }

	second := NewCoordinator(meta)
	defer second.Close()
	register(second)
	if err := second.RecoverShards(ctx); err != nil { t.Fatal(err) }
	after, err := second.Search(ctx, "recover", query.Params{Query: query.Query{Kind: "match", Field: "body", Text: "alpha"}, Size: 5})
	if err != nil { t.Fatalf("search after restart: %v", err) }
	if len(after.Hits) != len(before.Hits) {
		t.Fatalf("hits after restart=%d want %d", len(after.Hits), len(before.Hits))
	}
}

func TestCoordinatorSeqContinuesAfterRestart(t *testing.T) {
	ctx := context.Background()
	meta := NewMemoryMetaStore()
	dirs := make([]string, 3)
	register := func(c *Coordinator) {
		for i := range dirs {
			if dirs[i] == "" { dirs[i] = t.TempDir() }
			info := NodeInfo{ID: fmt.Sprintf("node-%d", i), Address: fmt.Sprintf("127.0.0.1:900%d", i), DataDir: dirs[i], Role: "node"}
			if err := c.RegisterNode(ctx, info); err != nil { t.Fatal(err) }
		}
	}
	doc := func(id string) core.Document {
		return core.Document{ID: id, Lang: "en", Fields: map[string]any{
			"title": id, "body": "alpha beta", "lang": "en", "category": "science",
		}}
	}

	first := NewCoordinator(meta)
	register(first)
	if err := first.CreateIndex(ctx, core.IndexConfig{Name: "seq", Shards: 1, Replicas: 1, Schema: core.DefaultSchema(4)}); err != nil {
		t.Fatal(err)
	}
	lastSeq, err := first.IndexDocument(ctx, "seq", doc("a"))
	if err != nil { t.Fatal(err) }
	if err := first.Close(); err != nil { t.Fatal(err) }

	second := NewCoordinator(meta)
	defer second.Close()
	register(second)
	if err := second.RecoverShards(ctx); err != nil { t.Fatal(err) }
	nextSeq, err := second.IndexDocument(ctx, "seq", doc("b"))
	if err != nil { t.Fatal(err) }
	if nextSeq <= lastSeq {
		t.Fatalf("seq after restart=%d must be greater than %d", nextSeq, lastSeq)
	}
	state, err := meta.Get(ctx)
	if err != nil { t.Fatal(err) }
	var maxSeq uint64
	for _, op := range state.OpLog {
		if op.Seq > maxSeq { maxSeq = op.Seq }
	}
	if maxSeq != nextSeq {
		t.Fatalf("op log max seq=%d want %d", maxSeq, nextSeq)
	}
}

func TestReplaySkipsDeletedIndexOps(t *testing.T) {
	ctx := context.Background()
	meta := NewMemoryMetaStore()
	dirs := make([]string, 3)
	register := func(c *Coordinator) {
		for i := range dirs {
			if dirs[i] == "" { dirs[i] = t.TempDir() }
			info := NodeInfo{ID: fmt.Sprintf("node-%d", i), Address: fmt.Sprintf("127.0.0.1:900%d", i), DataDir: dirs[i], Role: "node"}
			if err := c.RegisterNode(ctx, info); err != nil { t.Fatal(err) }
		}
	}

	first := NewCoordinator(meta)
	register(first)
	if err := first.CreateIndex(ctx, core.IndexConfig{Name: "gone", Shards: 1, Replicas: 0, Schema: core.DefaultSchema(4)}); err != nil {
		t.Fatal(err)
	}
	doc := core.Document{ID: "a", Lang: "en", Fields: map[string]any{"title": "a", "body": "alpha", "lang": "en"}}
	if _, err := first.IndexDocument(ctx, "gone", doc); err != nil { t.Fatal(err) }
	if err := first.DeleteIndex(ctx, "gone"); err != nil { t.Fatal(err) }
	if err := first.Close(); err != nil { t.Fatal(err) }

	second := NewCoordinator(meta)
	defer second.Close()
	register(second)
	if err := second.RecoverShards(ctx); err != nil { t.Fatal(err) }
	if err := meta.SetCheckpoint(ctx, "node-0", 0); err != nil { t.Fatal(err) }
	applied, err := second.ReplayTo(ctx, "node-0")
	if err != nil {
		t.Fatalf("replay after index deletion: %v", err)
	}
	if applied != 0 {
		t.Fatalf("replayed %d ops for a deleted index, want 0", applied)
	}
}

func TestDeleteIndexRemovesShardData(t *testing.T) {
	ctx := context.Background()
	meta := NewMemoryMetaStore()
	dir := t.TempDir()
	c := NewCoordinator(meta)
	defer c.Close()
	if err := c.RegisterNode(ctx, NodeInfo{ID: "node-0", Address: "127.0.0.1:9000", DataDir: dir, Role: "node"}); err != nil {
		t.Fatal(err)
	}
	cfg := core.IndexConfig{Name: "recreate", Shards: 1, Replicas: 0, Schema: core.DefaultSchema(4)}
	if err := c.CreateIndex(ctx, cfg); err != nil { t.Fatal(err) }
	doc := core.Document{ID: "a", Lang: "en", Fields: map[string]any{
		"title": "stale document", "body": "alpha beta", "lang": "en",
	}}
	if _, err := c.IndexDocument(ctx, "recreate", doc); err != nil { t.Fatal(err) }
	if err := c.DeleteIndex(ctx, "recreate"); err != nil { t.Fatal(err) }
	if _, err := os.Stat(filepath.Join(dir, "indices", "recreate")); !os.IsNotExist(err) {
		t.Fatalf("index directory still present after delete: %v", err)
	}
	if err := c.CreateIndex(ctx, cfg); err != nil { t.Fatal(err) }
	resp, err := c.Search(ctx, "recreate", query.Params{Query: query.Query{Kind: "match", Field: "body", Text: "alpha"}, Size: 10})
	if err != nil { t.Fatal(err) }
	if resp.Stats.Total != 0 {
		t.Fatalf("stale documents reappeared after recreate: total=%d hits=%+v", resp.Stats.Total, resp.Hits)
	}
}

func TestShardForDocStable(t *testing.T) {
	a := ShardForDoc("hello", 8)
	if a != ShardForDoc("hello", 8) || a < 0 || a >= 8 {
		t.Fatalf("bad shard: %d", a)
	}
	if ShardForDoc("hello", 8) == ShardForDoc("world", 8) {
		t.Log("hash collision (acceptable but unlikely)")
	}
}


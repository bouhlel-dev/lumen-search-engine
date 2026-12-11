package cluster

import (
	"context"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"github.com/lumen-search/lumen/internal/core"
)

func waitFor(t *testing.T, what string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

func TestRaftMetaStorePersistsState(t *testing.T) {
	dir := t.TempDir()
	store, err := NewRaftMetaStore(RaftOptions{NodeID: "raft-0", DataDir: dir, Bootstrap: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	waitFor(t, "raft leader", func() bool { return store.raft.State() == raft.Leader })

	if _, err := store.RegisterNode(ctx, NodeInfo{ID: "n0", Address: "127.0.0.1:9000", DataDir: dir, Role: "node"}); err != nil {
		t.Fatalf("register: %v", err)
	}
	meta := IndexMeta{Name: "wiki", Shards: 2, Replicas: 1, Schema: core.DefaultSchema(4)}
	assignments := []ShardAssignment{{Index: "wiki", ShardID: 0, Nodes: []string{"n0"}}}
	if _, err := store.CreateIndex(ctx, meta, assignments); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := store.CreateIndex(ctx, meta, assignments); err == nil {
		t.Fatal("expected duplicate index error")
	}
	if err := store.SetCheckpoint(ctx, "n0", 42); err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	// Reopen: the log must replay into a fresh FSM.
	store2, err := NewRaftMetaStore(RaftOptions{NodeID: "raft-0", DataDir: dir, Bootstrap: true})
	if err != nil {
		t.Fatal(err)
	}
	defer store2.Close()
	waitFor(t, "replayed state", func() bool {
		st, err := store2.Get(ctx)
		return err == nil && len(st.Indexes) == 1 && st.Checkpoints["n0"] == 42
	})
	st, err := store2.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := st.Indexes["wiki"]; !ok {
		t.Fatalf("index missing after restart: %+v", st.Indexes)
	}
	if len(st.Assignments["wiki"]) != 1 {
		t.Fatalf("assignments missing: %+v", st.Assignments)
	}
	if _, ok := st.Nodes["n0"]; !ok {
		t.Fatalf("node missing: %+v", st.Nodes)
	}
}

func TestRaftMetaStoreDrivesCoordinator(t *testing.T) {
	dir := t.TempDir()
	meta, err := NewRaftMetaStore(RaftOptions{NodeID: "raft-0", DataDir: dir, Bootstrap: true})
	if err != nil {
		t.Fatal(err)
	}
	defer meta.Close()
	coord := NewCoordinator(meta)
	defer coord.Close()
	ctx := context.Background()
	if err := coord.RegisterNode(ctx, NodeInfo{ID: "n0", Address: "127.0.0.1:9001", DataDir: t.TempDir(), Role: "node"}); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := coord.CreateIndex(ctx, core.IndexConfig{Name: "raftwiki", Shards: 1, Replicas: 0, Schema: core.DefaultSchema(4)}); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := coord.IndexDocument(ctx, "raftwiki", core.Document{ID: "d1", Lang: "en", Fields: map[string]any{
		"title": "Hello", "body": "alpha beta", "lang": "en", "category": "science",
	}}); err != nil {
		t.Fatalf("index: %v", err)
	}
	doc, err := coord.GetDocument(ctx, "raftwiki", "d1")
	if err != nil || doc.ID != "d1" {
		t.Fatalf("get: %+v %v", doc, err)
	}
}

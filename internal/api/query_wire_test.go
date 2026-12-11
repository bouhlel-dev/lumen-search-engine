package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"testing"

	"github.com/lumen-search/lumen/internal/core"
	"github.com/lumen-search/lumen/internal/query"
)

func TestSearchRequestJSONRoundTrip(t *testing.T) {
	in := &SearchRequest{Index: "x", Query: "hello world", Mode: "bm25", Size: 5,
		Params: query.Params{Query: query.Query{Kind: "match", Field: "body", Text: "hello"}}}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("wire: %s", b)
	var out SearchRequest
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	t.Logf("out.Query=%q out.Params.Query=%+v", out.Query, out.Params.Query)
	if out.Query != "hello world" {
		t.Fatalf("top-level query lost: %q", out.Query)
	}
	if out.Params.Query.Kind != "match" || out.Params.Query.Text != "hello" {
		t.Fatalf("params query lost: %+v", out.Params.Query)
	}
}

func TestSearchRequestPlainStringQueryUnmarshal(t *testing.T) {
	body := []byte(`{"query":"distributed","size":3,"mode":"bm25"}`)
	var req SearchRequest
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("unmarshal plain string query: %v", err)
	}
	// Convenience form: top-level Query string is populated; Params.Query is
	// empty until Server.Search copies it via query.ParseString.
	if req.Query != "distributed" {
		t.Fatalf("top-level query = %q, want %q", req.Query, "distributed")
	}
	if req.Size != 3 || req.Mode != "bm25" {
		t.Fatalf("size=%d mode=%q, want 3 bm25", req.Size, req.Mode)
	}
	if req.Params.Query.Kind != "" {
		t.Fatalf("params query should be empty until Server.Search, got %+v", req.Params.Query)
	}
	// Server.Search populates Params.Query from the top-level string.
	p := req.Params
	if p.Query.Kind == "" && req.Query != "" {
		p.Query = query.ParseString(req.Query)
	}
	if p.Query.Kind != "match" || p.Query.Text != "distributed" {
		t.Fatalf("after ParseString: %+v, want Kind=match Text=distributed", p.Query)
	}
}

func TestGRPCSearchKeepsQuery(t *testing.T) {
	s, cleanup := testServer(t)
	defer cleanup()
	ctx := context.Background()
	cfg := core.IndexConfig{Name: "qwiki", Shards: 2, Replicas: 1, Schema: core.DefaultSchema(4)}
	if err := s.Coord.CreateIndex(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	for _, d := range []core.Document{
		{ID: "hit", Lang: "en", Fields: map[string]any{"title": "Alpha", "body": "alpha", "lang": "en", "category": "x"}},
		{ID: "miss", Lang: "en", Fields: map[string]any{"title": "Beta", "body": "beta", "lang": "en", "category": "y"}},
	} {
		if _, err := s.Coord.IndexDocument(ctx, "qwiki", d); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Coord.Search(ctx, "qwiki", query.Params{Query: query.Query{Kind: "match_all"}, Size: 10}); err != nil {
		t.Fatal(err)
	}

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gs := s.GRPCServer()
	go func() { _ = gs.Serve(lis) }()
	defer gs.Stop()

	client, err := DialClient(ctx, lis.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	// Top-level string form, as the REST convenience route and eval harness use.
	resp, err := client.Search(ctx, &SearchRequest{Index: "qwiki", Query: "alpha", Size: 5})
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("top-level hits: %+v\n", resp.Result.Hits)
	if len(resp.Result.Hits) != 1 || resp.Result.Hits[0].ID != "hit" {
		t.Fatalf("top-level query not honored: %+v", resp.Result.Hits)
	}

	// Params form with a structured Query.
	resp2, err := client.Search(ctx, &SearchRequest{Index: "qwiki", Params: query.Params{
		Query: query.Query{Kind: "match", Field: "body", Text: "alpha"}, Size: 5,
	}})
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("params hits: %+v\n", resp2.Result.Hits)
	if len(resp2.Result.Hits) != 1 || resp2.Result.Hits[0].ID != "hit" {
		t.Fatalf("params query not honored: %+v", resp2.Result.Hits)
	}
}

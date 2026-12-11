package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/lumen-search/lumen/internal/cluster"
	"github.com/lumen-search/lumen/internal/core"
	"github.com/lumen-search/lumen/internal/query"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

func testServer(t *testing.T) (*Server, func()) {
	t.Helper()
	meta := cluster.NewMemoryMetaStore()
	c := cluster.NewCoordinator(meta)
	for i := 0; i < 3; i++ {
		info := cluster.NodeInfo{ID: fmt.Sprintf("n%d", i), Address: fmt.Sprintf("127.0.0.1:950%d", i), DataDir: t.TempDir(), Role: "node"}
		if err := c.RegisterNode(context.Background(), info); err != nil { t.Fatal(err) }
	}
	s := NewServer(c)
	cleanup := func() { _ = c.Close() }
	return s, cleanup
}

func TestRESTLifecycle(t *testing.T) {
	s, cleanup := testServer(t)
	defer cleanup()
	gw := NewGateway(s)
	ts := httptest.NewServer(gw)
	defer ts.Close()

	body := `{"name":"wiki","shard_count":3,"replica_count":1,"schema":` + schemaJSON() + `}`
	resp, err := http.Post(ts.URL+"/v1/indexes", "application/json", bytes.NewBufferString(body))
	if err != nil { t.Fatal(err) }
	if resp.StatusCode != 200 { t.Fatalf("create status=%d body=%s", resp.StatusCode, readBody(resp)) }
	resp.Body.Close()

	doc := `{"id":"d1","lang":"en","fields":{"title":"Hello","body":"alpha beta","lang":"en","category":"science"}}`
	resp, err = http.Post(ts.URL+"/v1/indexes/wiki/documents", "application/json", bytes.NewBufferString(doc))
	if err != nil { t.Fatal(err) }
	if resp.StatusCode != 200 { t.Fatalf("index status=%d body=%s", resp.StatusCode, readBody(resp)) }
	resp.Body.Close()

	resp, err = http.Post(ts.URL+"/v1/indexes/wiki/documents:search", "application/json", bytes.NewBufferString(`{"query":"alpha","size":5}`))
	if err != nil { t.Fatal(err) }
	if resp.StatusCode != 200 { t.Fatalf("search status=%d body=%s", resp.StatusCode, readBody(resp)) }
	var sr SearchResponse
	if err := json.NewDecoder(resp.Body).Decode(&sr); err != nil { t.Fatal(err) }
	resp.Body.Close()
	if len(sr.Result.Hits) != 1 || sr.Result.Hits[0].ID != "d1" { t.Fatalf("hits=%+v", sr.Result.Hits) }

	resp, err = http.Get(ts.URL + "/v1/health")
	if err != nil { t.Fatal(err) }
	if resp.StatusCode != 200 { t.Fatalf("health status=%d", resp.StatusCode) }
	resp.Body.Close()
}

func TestBulkNDJSON(t *testing.T) {
	s, cleanup := testServer(t)
	defer cleanup()
	gw := NewGateway(s)
	ts := httptest.NewServer(gw)
	defer ts.Close()

	body := `{"name":"bulk","shard_count":2,"replica_count":0,"schema":` + schemaJSON() + `}`
	resp, err := http.Post(ts.URL+"/v1/indexes", "application/json", bytes.NewBufferString(body))
	if err != nil { t.Fatal(err) }
	if resp.StatusCode != 200 { t.Fatalf("create status=%d body=%s", resp.StatusCode, readBody(resp)) }
	resp.Body.Close()

	ndjson := "{\"id\":\"b1\",\"lang\":\"en\",\"fields\":{\"title\":\"one\",\"body\":\"alpha\",\"lang\":\"en\",\"category\":\"x\"}}\n" +
		"{\"index\":{\"id\":\"b2\",\"lang\":\"en\",\"fields\":{\"title\":\"two\",\"body\":\"beta\",\"lang\":\"en\",\"category\":\"y\"}}}\n" +
		"{\"delete\":\"b1\"}\n"
	resp, err = http.Post(ts.URL+"/v1/indexes/bulk/documents:bulk", "application/x-ndjson", bytes.NewBufferString(ndjson))
	if err != nil { t.Fatal(err) }
	if resp.StatusCode != 200 { t.Fatalf("bulk status=%d body=%s", resp.StatusCode, readBody(resp)) }
	var br BulkResponse
	if err := json.NewDecoder(resp.Body).Decode(&br); err != nil { t.Fatal(err) }
	resp.Body.Close()
	if br.Indexed != 2 || br.Deleted != 1 || br.Failed != 0 {
		t.Fatalf("bulk response=%+v", br)
	}

	resp, err = http.Post(ts.URL+"/v1/indexes/bulk/documents:search", "application/json", bytes.NewBufferString(`{"query":"alpha","size":5}`))
	if err != nil { t.Fatal(err) }
	var sr SearchResponse
	if err := json.NewDecoder(resp.Body).Decode(&sr); err != nil { t.Fatal(err) }
	resp.Body.Close()
	if len(sr.Result.Hits) != 0 { t.Fatalf("deleted doc still searchable: %+v", sr.Result.Hits) }
}

func TestGRPCJSONCodec(t *testing.T) {
	s, cleanup := testServer(t)
	defer cleanup()
	lis := bufconn.Listen(1024 * 1024)
	gs := s.GRPCServer()
	go func() { _ = gs.Serve(lis) }()
	defer gs.Stop()

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.CallContentSubtype("json")),
	)
	if err != nil { t.Fatal(err) }
	defer conn.Close()
	ctx := context.Background()
	cfg := core.IndexConfig{Name: "grpcwiki", Shards: 2, Replicas: 1, Schema: core.DefaultSchema(4)}
	var created CreateIndexResponse
	if err := conn.Invoke(ctx, "/lumen.v1.IndexService/CreateIndex", &CreateIndexRequest{Index: cfg}, &created); err != nil { t.Fatalf("create: %v", err) }
	var indexed IndexDocumentResponse
	if err := conn.Invoke(ctx, "/lumen.v1.DocumentService/Index", &IndexDocumentRequest{Index: "grpcwiki", Document: core.Document{ID: "a", Lang: "en", Fields: map[string]any{"title": "A", "body": "alpha", "lang": "en", "category": "x"}}}, &indexed); err != nil { t.Fatalf("index: %v", err) }
	var found SearchResponse
	if err := conn.Invoke(ctx, "/lumen.v1.SearchService/Search", &SearchRequest{Index: "grpcwiki", Params: query.Params{Query: query.Query{Kind: "match", Field: "body", Text: "alpha"}, Size: 5}}, &found); err != nil { t.Fatalf("search: %v", err) }
	if len(found.Result.Hits) != 1 { t.Fatalf("hits=%+v", found.Result.Hits) }
}

func schemaJSON() string {
	return `{"default_lang":"en","vector_dim":4,"fields":[{"name":"title","type":"text","analyzer":"auto"},{"name":"body","type":"text","analyzer":"auto"},{"name":"lang","type":"keyword"},{"name":"category","type":"keyword"},{"name":"timestamp","type":"date"},{"name":"popularity","type":"float"}]}`
}

func readBody(r *http.Response) string {
	var b bytes.Buffer
	_, _ = b.ReadFrom(r.Body)
	return b.String()
}

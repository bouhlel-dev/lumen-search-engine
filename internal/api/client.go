package api

import (
	"context"

	"github.com/lumen-search/lumen/internal/obs"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// Client is a small gRPC JSON client for the Lumen API. It is used by the
// gateway role and by tests/tools that need to talk to a coordinator.
type Client struct {
	Conn *grpc.ClientConn
}

func DialClient(ctx context.Context, addr string) (*Client, error) {
	_ = ctx
	// The gateway is a separate process from the coordinator, so it must
	// register the JSON codec locally before using CallContentSubtype("json").
	RegisterJSONCodec()
	conn, err := grpc.NewClient("passthrough:///"+addr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.CallContentSubtype("json")),
	)
	if err != nil { return nil, err }
	return &Client{Conn: conn}, nil
}

func (c *Client) Close() error { return c.Conn.Close() }

func call[Req any, Resp any](ctx context.Context, c *Client, method string, req *Req, resp *Resp) error {
	ctx, span := obs.StartClientSpan(ctx, method)
	defer span.End()
	ctx = obs.InjectContext(ctx)
	return c.Conn.Invoke(ctx, method, req, resp)
}

func (c *Client) CreateIndex(ctx context.Context, req *CreateIndexRequest) (*CreateIndexResponse, error) {
	var out CreateIndexResponse
	if err := call(ctx, c, "/lumen.v1.IndexService/CreateIndex", req, &out); err != nil { return nil, err }
	return &out, nil
}
func (c *Client) ListIndexes(ctx context.Context, req *ListIndexesRequest) (*ListIndexesResponse, error) {
	var out ListIndexesResponse
	if err := call(ctx, c, "/lumen.v1.IndexService/ListIndexes", req, &out); err != nil { return nil, err }
	return &out, nil
}
func (c *Client) GetIndex(ctx context.Context, req *GetIndexRequest) (*GetIndexResponse, error) {
	var out GetIndexResponse
	if err := call(ctx, c, "/lumen.v1.IndexService/GetIndex", req, &out); err != nil { return nil, err }
	return &out, nil
}
func (c *Client) DeleteIndex(ctx context.Context, req *DeleteIndexRequest) (*DeleteIndexResponse, error) {
	var out DeleteIndexResponse
	if err := call(ctx, c, "/lumen.v1.IndexService/DeleteIndex", req, &out); err != nil { return nil, err }
	return &out, nil
}
func (c *Client) Index(ctx context.Context, req *IndexDocumentRequest) (*IndexDocumentResponse, error) {
	var out IndexDocumentResponse
	if err := call(ctx, c, "/lumen.v1.DocumentService/Index", req, &out); err != nil { return nil, err }
	return &out, nil
}
func (c *Client) Bulk(ctx context.Context, req *BulkRequest) (*BulkResponse, error) {
	var out BulkResponse
	if err := call(ctx, c, "/lumen.v1.DocumentService/Bulk", req, &out); err != nil { return nil, err }
	return &out, nil
}
func (c *Client) Get(ctx context.Context, req *GetDocumentRequest) (*GetDocumentResponse, error) {
	var out GetDocumentResponse
	if err := call(ctx, c, "/lumen.v1.DocumentService/Get", req, &out); err != nil { return nil, err }
	return &out, nil
}
func (c *Client) Delete(ctx context.Context, req *DeleteDocumentRequest) (*DeleteDocumentResponse, error) {
	var out DeleteDocumentResponse
	if err := call(ctx, c, "/lumen.v1.DocumentService/Delete", req, &out); err != nil { return nil, err }
	return &out, nil
}
func (c *Client) Search(ctx context.Context, req *SearchRequest) (*SearchResponse, error) {
	var out SearchResponse
	if err := call(ctx, c, "/lumen.v1.SearchService/Search", req, &out); err != nil { return nil, err }
	return &out, nil
}
func (c *Client) Suggest(ctx context.Context, req *SuggestRequest) (*SuggestResponse, error) {
	var out SuggestResponse
	if err := call(ctx, c, "/lumen.v1.SearchService/Suggest", req, &out); err != nil { return nil, err }
	return &out, nil
}
func (c *Client) Autocomplete(ctx context.Context, req *AutocompleteRequest) (*AutocompleteResponse, error) {
	var out AutocompleteResponse
	if err := call(ctx, c, "/lumen.v1.SearchService/Autocomplete", req, &out); err != nil { return nil, err }
	return &out, nil
}
func (c *Client) Health(ctx context.Context, req *HealthRequest) (*HealthResponse, error) {
	var out HealthResponse
	if err := call(ctx, c, "/lumen.v1.ClusterService/Health", req, &out); err != nil { return nil, err }
	return &out, nil
}
func (c *Client) Stats(ctx context.Context, req *StatsRequest) (*StatsResponse, error) {
	var out StatsResponse
	if err := call(ctx, c, "/lumen.v1.ClusterService/Stats", req, &out); err != nil { return nil, err }
	return &out, nil
}
func (c *Client) SnapshotIndex(ctx context.Context, req *SnapshotIndexRequest) (*SnapshotIndexResponse, error) {
	var out SnapshotIndexResponse
	if err := call(ctx, c, "/lumen.v1.ClusterService/SnapshotIndex", req, &out); err != nil { return nil, err }
	return &out, nil
}
func (c *Client) ListSnapshots(ctx context.Context, req *ListSnapshotsRequest) (*ListSnapshotsResponse, error) {
	var out ListSnapshotsResponse
	if err := call(ctx, c, "/lumen.v1.ClusterService/ListSnapshots", req, &out); err != nil { return nil, err }
	return &out, nil
}

var _ Backend = (*Client)(nil)
var _ Backend = (*Server)(nil)

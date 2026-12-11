package api

import (
	"context"
	"fmt"
	"sort"

	"github.com/lumen-search/lumen/internal/cluster"
	"github.com/lumen-search/lumen/internal/core"
	"github.com/lumen-search/lumen/internal/obs"
	"github.com/lumen-search/lumen/internal/query"
	"google.golang.org/grpc"
)

const Version = "0.1.0"

// Server implements the Lumen gRPC/JSON and AIP-style REST APIs.
type Server struct {
	Coord *cluster.Coordinator
}

func NewServer(c *cluster.Coordinator) *Server { return &Server{Coord: c} }

func (s *Server) CreateIndex(ctx context.Context, req *CreateIndexRequest) (*CreateIndexResponse, error) {
	if req == nil { return nil, grpcError(InvalidArgument("request is required")) }
	cfg := req.Index
	if req.IndexID != "" { cfg.Name = req.IndexID }
	if err := s.Coord.CreateIndex(ctx, cfg); err != nil { return nil, grpcError(err) }
	cfg.Normalize()
	return &CreateIndexResponse{Index: cfg}, nil
}

func (s *Server) ListIndexes(ctx context.Context, _ *ListIndexesRequest) (*ListIndexesResponse, error) {
	state, err := s.Coord.State(ctx)
	if err != nil { return nil, grpcError(err) }
	out := make([]core.IndexConfig, 0, len(state.Indexes))
	for _, m := range state.Indexes { out = append(out, configFromMeta(m)) }
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return &ListIndexesResponse{Indexes: out}, nil
}

func (s *Server) GetIndex(ctx context.Context, req *GetIndexRequest) (*GetIndexResponse, error) {
	state, err := s.Coord.State(ctx)
	if err != nil { return nil, grpcError(err) }
	m, ok := state.Indexes[req.Name]
	if !ok { return nil, grpcError(fmt.Errorf("%w: index %s", cluster.ErrNotFound, req.Name)) }
	return &GetIndexResponse{Index: configFromMeta(m), Meta: m}, nil
}

func (s *Server) DeleteIndex(ctx context.Context, req *DeleteIndexRequest) (*DeleteIndexResponse, error) {
	if err := s.Coord.DeleteIndex(ctx, req.Name); err != nil { return nil, grpcError(err) }
	return &DeleteIndexResponse{Name: req.Name, Deleted: true}, nil
}

func (s *Server) Index(ctx context.Context, req *IndexDocumentRequest) (*IndexDocumentResponse, error) {
	if req == nil { return nil, grpcError(InvalidArgument("request is required")) }
	seq, err := s.Coord.IndexDocument(ctx, req.Index, req.Document)
	if err != nil { return nil, grpcError(err) }
	state, _ := s.Coord.State(ctx)
	shardID := 0
	if m, ok := state.Indexes[req.Index]; ok { shardID = cluster.ShardForDoc(req.Document.ID, m.Shards) }
	return &IndexDocumentResponse{Index: req.Index, ID: req.Document.ID, SeqNo: seq, ShardID: shardID}, nil
}

func (s *Server) Get(ctx context.Context, req *GetDocumentRequest) (*GetDocumentResponse, error) {
	doc, err := s.Coord.GetDocument(ctx, req.Index, req.ID)
	if err != nil { return nil, grpcError(err) }
	return &GetDocumentResponse{Document: doc}, nil
}

func (s *Server) Delete(ctx context.Context, req *DeleteDocumentRequest) (*DeleteDocumentResponse, error) {
	seq, err := s.Coord.DeleteDocument(ctx, req.Index, req.ID)
	if err != nil { return nil, grpcError(err) }
	return &DeleteDocumentResponse{Index: req.Index, ID: req.ID, SeqNo: seq}, nil
}

// Bulk applies a batch of index/delete operations. It is not atomic: each
// operation succeeds or fails independently and failures are reported per line.
func (s *Server) Bulk(ctx context.Context, req *BulkRequest) (*BulkResponse, error) {
	if req == nil { return nil, grpcError(InvalidArgument("request is required")) }
	if req.Index == "" { return nil, grpcError(InvalidArgument("index is required")) }
	resp := &BulkResponse{Index: req.Index}
	for i, op := range req.Operations {
		switch {
		case op.Index != nil:
			if _, err := s.Coord.IndexDocument(ctx, req.Index, *op.Index); err != nil {
				resp.Failed++
				resp.Errors = append(resp.Errors, BulkError{Position: i, ID: op.Index.ID, Message: err.Error()})
				continue
			}
			resp.Indexed++
		case op.Delete != "":
			if _, err := s.Coord.DeleteDocument(ctx, req.Index, op.Delete); err != nil {
				resp.Failed++
				resp.Errors = append(resp.Errors, BulkError{Position: i, ID: op.Delete, Message: err.Error()})
				continue
			}
			resp.Deleted++
		default:
			resp.Failed++
			resp.Errors = append(resp.Errors, BulkError{Position: i, Message: "empty bulk operation"})
		}
	}
	return resp, nil
}

func (s *Server) Search(ctx context.Context, req *SearchRequest) (*SearchResponse, error) {
	if req == nil { return nil, grpcError(InvalidArgument("request is required")) }
	p := req.Params
	if p.Query.Kind == "" {
		if req.Query != "" { p.Query = query.ParseString(req.Query) } else { p.Query = query.Query{Kind: "match_all"} }
	}
	if req.Size > 0 { p.Size = req.Size }
	if req.From > 0 { p.From = req.From }
	if req.Mode != "" { p.Mode = req.Mode }
	if req.Lang != "" { p.Lang = req.Lang }
	if len(req.Vector) > 0 { p.Vector = req.Vector }
	if len(req.Facets) > 0 { p.Facets = req.Facets }
	if req.Highlight { p.Highlight = true }
	if req.Explain { p.Explain = true }
	resp, err := s.Coord.Search(ctx, req.Index, p)
	if err != nil { return nil, grpcError(err) }
	return &SearchResponse{Result: *resp}, nil
}

func (s *Server) Suggest(ctx context.Context, req *SuggestRequest) (*SuggestResponse, error) {
	out, err := s.Coord.Suggest(ctx, req.Index, req.Query, req.Limit)
	if err != nil { return nil, grpcError(err) }
	return &SuggestResponse{Suggestions: out}, nil
}

func (s *Server) Autocomplete(ctx context.Context, req *AutocompleteRequest) (*AutocompleteResponse, error) {
	out, err := s.Coord.Autocomplete(ctx, req.Index, req.Prefix, req.Field, req.Limit)
	if err != nil { return nil, grpcError(err) }
	return &AutocompleteResponse{Suggestions: out}, nil
}

func (s *Server) Health(ctx context.Context, _ *HealthRequest) (*HealthResponse, error) {
	state, err := s.Coord.State(ctx)
	if err != nil { return nil, grpcError(err) }
	healthy := 0
	for _, n := range state.Nodes { if n.Healthy { healthy++ } }
	st := "ok"
	if healthy == 0 { st = "degraded" }
	return &HealthResponse{Status: st, Version: Version, NodeCount: len(state.Nodes), IndexCount: len(state.Indexes)}, nil
}

func (s *Server) Stats(ctx context.Context, _ *StatsRequest) (*StatsResponse, error) {
	state, err := s.Coord.State(ctx)
	if err != nil { return nil, grpcError(err) }
	return &StatsResponse{State: state}, nil
}

func (s *Server) SnapshotIndex(ctx context.Context, req *SnapshotIndexRequest) (*SnapshotIndexResponse, error) {
	if req == nil || req.Index == "" { return nil, grpcError(InvalidArgument("index is required")) }
	snap, err := s.Coord.SnapshotIndex(ctx, req.Index)
	if err != nil { return nil, grpcError(err) }
	return &SnapshotIndexResponse{Snapshot: snap}, nil
}

func (s *Server) ListSnapshots(ctx context.Context, req *ListSnapshotsRequest) (*ListSnapshotsResponse, error) {
	if req == nil || req.Index == "" { return nil, grpcError(InvalidArgument("index is required")) }
	snaps, err := s.Coord.ListIndexSnapshots(ctx, req.Index)
	if err != nil { return nil, grpcError(err) }
	return &ListSnapshotsResponse{Snapshots: snaps}, nil
}

func configFromMeta(m cluster.IndexMeta) core.IndexConfig {
	return core.IndexConfig{
		Name: m.Name, Shards: m.Shards, Replicas: m.Replicas, Schema: m.Schema,
		Created: m.CreatedAt, Version: m.Version,
	}
}

func unaryHandler[Req any, Resp any](service, method string, fn func(*Server, context.Context, *Req) (*Resp, error)) func(any, context.Context, func(any) error, grpc.UnaryServerInterceptor) (any, error) {
	fullMethod := "/" + service + "/" + method
	return func(srv any, ctx context.Context, dec func(any) error, interceptor grpc.UnaryServerInterceptor) (any, error) {
		in := new(Req)
		if err := dec(in); err != nil { return nil, err }
		if interceptor == nil { return fn(srv.(*Server), ctx, in) }
		info := &grpc.UnaryServerInfo{Server: srv, FullMethod: fullMethod}
		handler := func(ctx context.Context, req any) (any, error) { return fn(srv.(*Server), ctx, req.(*Req)) }
		return interceptor(ctx, in, info, handler)
	}
}

var (
	indexServiceDesc = grpc.ServiceDesc{
		ServiceName: "lumen.v1.IndexService",
		HandlerType: (*interface{})(nil),
		Methods: []grpc.MethodDesc{
			{MethodName: "CreateIndex", Handler: unaryHandler("lumen.v1.IndexService", "CreateIndex", (*Server).CreateIndex)},
			{MethodName: "GetIndex", Handler: unaryHandler("lumen.v1.IndexService", "GetIndex", (*Server).GetIndex)},
			{MethodName: "DeleteIndex", Handler: unaryHandler("lumen.v1.IndexService", "DeleteIndex", (*Server).DeleteIndex)},
			{MethodName: "ListIndexes", Handler: unaryHandler("lumen.v1.IndexService", "ListIndexes", (*Server).ListIndexes)},
		},
	}
	documentServiceDesc = grpc.ServiceDesc{
		ServiceName: "lumen.v1.DocumentService",
		HandlerType: (*interface{})(nil),
		Methods: []grpc.MethodDesc{
			{MethodName: "Index", Handler: unaryHandler("lumen.v1.DocumentService", "Index", (*Server).Index)},
			{MethodName: "Bulk", Handler: unaryHandler("lumen.v1.DocumentService", "Bulk", (*Server).Bulk)},
			{MethodName: "Get", Handler: unaryHandler("lumen.v1.DocumentService", "Get", (*Server).Get)},
			{MethodName: "Delete", Handler: unaryHandler("lumen.v1.DocumentService", "Delete", (*Server).Delete)},
		},
	}
	searchServiceDesc = grpc.ServiceDesc{
		ServiceName: "lumen.v1.SearchService",
		HandlerType: (*interface{})(nil),
		Methods: []grpc.MethodDesc{
			{MethodName: "Search", Handler: unaryHandler("lumen.v1.SearchService", "Search", (*Server).Search)},
			{MethodName: "Suggest", Handler: unaryHandler("lumen.v1.SearchService", "Suggest", (*Server).Suggest)},
			{MethodName: "Autocomplete", Handler: unaryHandler("lumen.v1.SearchService", "Autocomplete", (*Server).Autocomplete)},
		},
	}
	clusterServiceDesc = grpc.ServiceDesc{
		ServiceName: "lumen.v1.ClusterService",
		HandlerType: (*interface{})(nil),
		Methods: []grpc.MethodDesc{
			{MethodName: "Health", Handler: unaryHandler("lumen.v1.ClusterService", "Health", (*Server).Health)},
			{MethodName: "Stats", Handler: unaryHandler("lumen.v1.ClusterService", "Stats", (*Server).Stats)},
			{MethodName: "SnapshotIndex", Handler: unaryHandler("lumen.v1.ClusterService", "SnapshotIndex", (*Server).SnapshotIndex)},
			{MethodName: "ListSnapshots", Handler: unaryHandler("lumen.v1.ClusterService", "ListSnapshots", (*Server).ListSnapshots)},
		},
	}
)

// GRPCServer builds a gRPC server speaking the JSON wire codec.
func (s *Server) GRPCServer(opts ...grpc.ServerOption) *grpc.Server {
	RegisterJSONCodec()
	opts = append(opts, grpc.ForceServerCodec(jsonCodec{}), grpc.ChainUnaryInterceptor(obs.TraceUnaryServer()))
	gs := grpc.NewServer(opts...)
	gs.RegisterService(&indexServiceDesc, s)
	gs.RegisterService(&documentServiceDesc, s)
	gs.RegisterService(&searchServiceDesc, s)
	gs.RegisterService(&clusterServiceDesc, s)
	return gs
}


// Backend is the set of operations used by the REST gateway. *Server implements
// it directly; *Client implements it over the gRPC JSON wire protocol.
type Backend interface {
	CreateIndex(context.Context, *CreateIndexRequest) (*CreateIndexResponse, error)
	ListIndexes(context.Context, *ListIndexesRequest) (*ListIndexesResponse, error)
	GetIndex(context.Context, *GetIndexRequest) (*GetIndexResponse, error)
	DeleteIndex(context.Context, *DeleteIndexRequest) (*DeleteIndexResponse, error)
	Index(context.Context, *IndexDocumentRequest) (*IndexDocumentResponse, error)
	Bulk(context.Context, *BulkRequest) (*BulkResponse, error)
	Get(context.Context, *GetDocumentRequest) (*GetDocumentResponse, error)
	Delete(context.Context, *DeleteDocumentRequest) (*DeleteDocumentResponse, error)
	Search(context.Context, *SearchRequest) (*SearchResponse, error)
	Suggest(context.Context, *SuggestRequest) (*SuggestResponse, error)
	Autocomplete(context.Context, *AutocompleteRequest) (*AutocompleteResponse, error)
	Health(context.Context, *HealthRequest) (*HealthResponse, error)
	Stats(context.Context, *StatsRequest) (*StatsResponse, error)
	SnapshotIndex(context.Context, *SnapshotIndexRequest) (*SnapshotIndexResponse, error)
	ListSnapshots(context.Context, *ListSnapshotsRequest) (*ListSnapshotsResponse, error)
}

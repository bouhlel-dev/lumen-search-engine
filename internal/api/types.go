package api

import (
	"github.com/lumen-search/lumen/internal/cluster"
	"github.com/lumen-search/lumen/internal/core"
	"github.com/lumen-search/lumen/internal/query"
)

// CreateIndexRequest creates an index with the supplied configuration.
type CreateIndexRequest struct {
	Index   core.IndexConfig `json:"index"`
	IndexID string           `json:"index_id,omitempty"`
}

type CreateIndexResponse struct {
	Index core.IndexConfig `json:"index"`
}

type GetIndexRequest struct {
	Name string `json:"name"`
}

type GetIndexResponse struct {
	Index core.IndexConfig `json:"index"`
	Meta  cluster.IndexMeta `json:"meta"`
}

type DeleteIndexRequest struct {
	Name string `json:"name"`
}

type DeleteIndexResponse struct {
	Name    string `json:"name"`
	Deleted bool   `json:"deleted"`
}

type ListIndexesRequest struct{}

type ListIndexesResponse struct {
	Indexes []core.IndexConfig `json:"indexes"`
}

type IndexDocumentRequest struct {
	Index    string        `json:"index"`
	Document core.Document `json:"document"`
}

type IndexDocumentResponse struct {
	Index   string `json:"index"`
	ID      string `json:"id"`
	SeqNo   uint64 `json:"seq_no"`
	ShardID int    `json:"shard_id"`
}

type GetDocumentRequest struct {
	Index string `json:"index"`
	ID    string `json:"id"`
}

type GetDocumentResponse struct {
	Document *core.Document `json:"document"`
}

type DeleteDocumentRequest struct {
	Index string `json:"index"`
	ID    string `json:"id"`
}

type DeleteDocumentResponse struct {
	Index string `json:"index"`
	ID    string `json:"id"`
	SeqNo uint64 `json:"seq_no"`
}

// BulkOperation is one NDJSON line in a bulk request. Exactly one of Index or
// Delete should be set.
type BulkOperation struct {
	Index  *core.Document `json:"index,omitempty"`
	Delete string         `json:"delete,omitempty"`
}

type BulkRequest struct {
	Index      string          `json:"index"`
	Operations []BulkOperation `json:"operations"`
}

type BulkError struct {
	Position int    `json:"position"`
	ID       string `json:"id,omitempty"`
	Message  string `json:"message"`
}

type BulkResponse struct {
	Index   string      `json:"index"`
	Indexed int         `json:"indexed"`
	Deleted int         `json:"deleted"`
	Failed  int         `json:"failed"`
	Errors  []BulkError `json:"errors,omitempty"`
}

type SearchRequest struct {
	Index  string       `json:"index"`
	Params query.Params `json:"params"`
	// Convenience fields for simple callers.
	Query     string    `json:"query,omitempty"`
	Size      int       `json:"size,omitempty"`
	From      int       `json:"from,omitempty"`
	Mode      string    `json:"mode,omitempty"`
	Lang      string    `json:"lang,omitempty"`
	Vector    []float32 `json:"vector,omitempty"`
	Facets    []string  `json:"facets,omitempty"`
	Highlight bool      `json:"highlight,omitempty"`
	Explain   bool      `json:"explain,omitempty"`
}

type SearchResponse struct {
	Result core.SearchResponse `json:"result"`
}

type SuggestRequest struct {
	Index string `json:"index"`
	Query string `json:"query"`
	Limit int    `json:"limit,omitempty"`
}

type SuggestResponse struct {
	Suggestions []core.Suggestion `json:"suggestions"`
}

type AutocompleteRequest struct {
	Index  string `json:"index"`
	Prefix string `json:"prefix"`
	Field  string `json:"field,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

type AutocompleteResponse struct {
	Suggestions []core.Suggestion `json:"suggestions"`
}

type HealthRequest struct{}

type HealthResponse struct {
	Status     string `json:"status"`
	Version    string `json:"version"`
	NodeCount  int    `json:"node_count"`
	IndexCount int    `json:"index_count"`
}

type StatsRequest struct{}

type StatsResponse struct {
	State *cluster.ClusterState `json:"state"`
}

type SnapshotIndexRequest struct {
	Index string `json:"index"`
}

type SnapshotIndexResponse struct {
	Snapshot cluster.IndexSnapshot `json:"snapshot"`
}

type ListSnapshotsRequest struct {
	Index string `json:"index"`
}

type ListSnapshotsResponse struct {
	Snapshots []cluster.IndexSnapshot `json:"snapshots"`
}

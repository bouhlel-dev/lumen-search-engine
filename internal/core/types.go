// Package core contains the shared data model for Lumen.
package core

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

type FieldType string

const (
	TypeText    FieldType = "text"
	TypeKeyword FieldType = "keyword"
	TypeInt     FieldType = "int"
	TypeFloat   FieldType = "float"
	TypeBool    FieldType = "bool"
	TypeDate    FieldType = "date"
	TypeVector  FieldType = "vector"
)

// Field describes one indexed field. Zero values are replaced by schema defaults.
type Field struct {
	Name      string    `json:"name"`
	Type      FieldType `json:"type"`
	Analyzer  string    `json:"analyzer,omitempty"`
	Lang      string    `json:"lang,omitempty"`
	Boost     float64   `json:"boost,omitempty"`
	Stored    *bool     `json:"stored,omitempty"`
	Indexed   *bool     `json:"indexed,omitempty"`
	DocValues *bool     `json:"doc_values,omitempty"`
	Facetable bool      `json:"facetable,omitempty"`
	Sortable  bool      `json:"sortable,omitempty"`
}

func (f Field) IsStored() bool     { return f.Stored == nil || *f.Stored }
func (f Field) IsIndexed() bool    { return f.Indexed == nil || *f.Indexed }
func (f Field) HasDocValues() bool { return f.DocValues == nil || *f.DocValues }
func (f Field) BoostOr(def float64) float64 {
	if f.Boost > 0 {
		return f.Boost
	}
	return def
}

// Schema is the immutable mapping of an index.
type Schema struct {
	Fields       []Field `json:"fields"`
	DefaultLang  string  `json:"default_lang"`
	Dynamic      bool    `json:"dynamic,omitempty"`
	VectorDim    int     `json:"vector_dim,omitempty"`
	VectorMetric string  `json:"vector_metric,omitempty"` // cosine | dot
}

func (s Schema) Field(name string) (Field, bool) {
	for _, f := range s.Fields {
		if f.Name == name {
			return f, true
		}
	}
	return Field{}, false
}

func (s Schema) Validate() error {
	if len(s.Fields) == 0 {
		return fmt.Errorf("schema has no fields")
	}
	seen := map[string]bool{}
	for _, f := range s.Fields {
		if f.Name == "" || strings.HasPrefix(f.Name, "_") {
			return fmt.Errorf("invalid field name %q", f.Name)
		}
		if seen[f.Name] {
			return fmt.Errorf("duplicate field %q", f.Name)
		}
		seen[f.Name] = true
		switch f.Type {
		case TypeText, TypeKeyword, TypeInt, TypeFloat, TypeBool, TypeDate, TypeVector:
		default:
			return fmt.Errorf("field %q: unknown type %q", f.Name, f.Type)
		}
	}
	if s.VectorDim < 0 {
		return fmt.Errorf("vector_dim must be >= 0")
	}
	return nil
}

// Document is the internal representation of a source document.
type Document struct {
	ID         string         `json:"id"`
	Fields     map[string]any `json:"fields"`
	Tenant     string         `json:"tenant,omitempty"`
	Lang       string         `json:"lang,omitempty"`
	Timestamp  int64          `json:"timestamp,omitempty"`
	Popularity float64        `json:"popularity,omitempty"`
	Vector     []float32      `json:"vector,omitempty"`
}

func (d *Document) Value(name string) (any, bool) {
	v, ok := d.Fields[name]
	return v, ok
}

// Values returns all values for a field, accepting scalars and arrays.
func (d *Document) Values(name string) []any {
	v, ok := d.Fields[name]
	if !ok {
		return nil
	}
	switch x := v.(type) {
	case []any:
		return x
	case []string:
		out := make([]any, len(x))
		for i := range x {
			out[i] = x[i]
		}
		return out
	case nil:
		return nil
	default:
		return []any{x}
	}
}

func AsString(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case json.Number:
		return x.String(), true
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), true
	case int:
		return strconv.Itoa(x), true
	case int64:
		return strconv.FormatInt(x, 10), true
	case bool:
		return strconv.FormatBool(x), true
	}
	return "", false
}

func AsFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(x, 64)
		return f, err == nil
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	}
	return 0, false
}

func AsInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case int64:
		return x, true
	case int:
		return int64(x), true
	case float64:
		return int64(x), true
	case json.Number:
		i, err := x.Int64()
		return i, err == nil
	case string:
		i, err := strconv.ParseInt(x, 10, 64)
		return i, err == nil
	}
	return 0, false
}

// IndexConfig is the user-facing index resource.
type IndexConfig struct {
	Name     string   `json:"name"`
	Shards   int      `json:"shard_count"`
	Replicas int      `json:"replica_count"`
	Schema   Schema   `json:"schema"`
	Aliases  []string `json:"aliases,omitempty"`
	Tenant   string   `json:"tenant,omitempty"`
	Created  int64    `json:"create_time,omitempty"`
	Version  int64    `json:"version,omitempty"`
	ETag     string   `json:"etag,omitempty"`
}

func (c *IndexConfig) Normalize() {
	if c.Shards <= 0 {
		c.Shards = 3
	}
	if c.Replicas < 0 {
		c.Replicas = 1
	}
	if c.Schema.DefaultLang == "" {
		c.Schema.DefaultLang = "en"
	}
	if c.Schema.VectorMetric == "" {
		c.Schema.VectorMetric = "cosine"
	}
	for i := range c.Schema.Fields {
		f := &c.Schema.Fields[i]
		if f.Type == "" {
			f.Type = TypeText
		}
		if f.Type == TypeText && f.Analyzer == "" {
			f.Analyzer = "auto"
		}
		if f.Type == TypeVector && c.Schema.VectorDim == 0 {
			c.Schema.VectorDim = 384
		}
		if f.Type == TypeKeyword {
			f.Facetable = true
			f.Sortable = true
		}
	}
}

// DefaultSchema mirrors the Wikipedia demo mapping.
func DefaultSchema(dim int) Schema {
	t, f := true, false
	return Schema{
		DefaultLang: "en",
		VectorDim:   dim,
		Fields: []Field{
			{Name: "title", Type: TypeText, Analyzer: "auto", Boost: 3, Stored: &t},
			{Name: "body", Type: TypeText, Analyzer: "auto", Stored: &t},
			{Name: "url", Type: TypeKeyword, Stored: &t},
			{Name: "lang", Type: TypeKeyword, Facetable: t, Sortable: t, Stored: &t},
			{Name: "category", Type: TypeKeyword, Facetable: t, Sortable: t, Stored: &t},
			{Name: "timestamp", Type: TypeDate, Sortable: t, DocValues: &t, Stored: &f},
			{Name: "popularity", Type: TypeFloat, Sortable: t, DocValues: &t, Stored: &f},
			{Name: "embedding", Type: TypeVector, Stored: &f, Indexed: &f, DocValues: &t},
		},
	}
}

// Hit is one search result.
type Hit struct {
	ID         string         `json:"id"`
	Score      float64        `json:"score"`
	Source     map[string]any `json:"source,omitempty"`
	Highlight  map[string]string `json:"highlight,omitempty"`
	Explanation *Explanation  `json:"explanation,omitempty"`
	Lang       string         `json:"lang,omitempty"`
}

type Explanation struct {
	Value       float64       `json:"value"`
	Description string        `json:"description"`
	Details     []Explanation `json:"details,omitempty"`
}

func (e *Explanation) Add(d Explanation) {
	e.Value += d.Value
	e.Details = append(e.Details, d)
}

type FacetBucket struct {
	Key      string  `json:"key"`
	Count    int     `json:"count"`
	Selected bool    `json:"selected,omitempty"`
}

type Facet struct {
	Field   string        `json:"field"`
	Buckets []FacetBucket `json:"buckets"`
	Stats   *FacetStats   `json:"stats,omitempty"`
}

type FacetStats struct {
	Min  float64 `json:"min"`
	Max  float64 `json:"max"`
	Avg  float64 `json:"avg"`
	Sum  float64 `json:"sum"`
	Count int    `json:"count"`
}

type SearchStats struct {
	Total      int   `json:"total"`
	MaxScore   float64 `json:"max_score"`
	TookMillis int64 `json:"took_ms"`
	Shards     ShardStats `json:"_shards"`
}

type ShardStats struct {
	Total      int      `json:"total"`
	Successful int      `json:"successful"`
	Failed     int      `json:"failed"`
	Failures   []string `json:"failures,omitempty"`
}

type SearchResponse struct {
	Hits        []Hit       `json:"hits"`
	Facets      []Facet     `json:"facets,omitempty"`
	Stats       SearchStats `json:"stats"`
	Suggestions []Suggestion `json:"suggestions,omitempty"`
	QueryID     string      `json:"query_id,omitempty"`
	Mode        string      `json:"mode,omitempty"`
	Tokens      []TokenInfo `json:"tokens,omitempty"`
}

type TokenInfo struct {
	Term     string `json:"term"`
	Surface  string `json:"surface"`
	Reading  string `json:"reading,omitempty"`
	Position int    `json:"position"`
	Start    int    `json:"start"`
	End      int    `json:"end"`
}

type Suggestion struct {
	Text   string  `json:"text"`
	Score  float64 `json:"score"`
	Kind   string  `json:"kind,omitempty"`
}

// Operation is an AIP-151 long-running operation.
type Operation struct {
	Name     string         `json:"name"`
	Done     bool           `json:"done"`
	Metadata map[string]any `json:"metadata,omitempty"`
	Error    map[string]any `json:"error,omitempty"`
	Response map[string]any `json:"response,omitempty"`
}

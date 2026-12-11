// Package query compiles the query DSL, executes boolean/phrase/prefix/fuzzy
// queries with BM25 and Block-Max WAND pruning, and builds facets, highlights
// and suggestions.
package query

import (
	"encoding/json"
	"strconv"
	"strings"
)

type Range struct {
	Gte *float64 `json:"gte,omitempty"`
	Gt  *float64 `json:"gt,omitempty"`
	Lte *float64 `json:"lte,omitempty"`
	Lt  *float64 `json:"lt,omitempty"`
}

type Query struct {
	Kind      string    `json:"kind"`
	Field     string    `json:"field,omitempty"`
	Fields    []string  `json:"fields,omitempty"`
	Text      string    `json:"text,omitempty"`
	Value     string    `json:"value,omitempty"`
	Values    []string  `json:"values,omitempty"`
	Boost     float64   `json:"boost,omitempty"`
	Fuzziness int       `json:"fuzziness,omitempty"`
	Operator  string    `json:"operator,omitempty"`
	Range     Range     `json:"range"`
	Must      []Query   `json:"must,omitempty"`
	Should    []Query   `json:"should,omitempty"`
	MustNot   []Query   `json:"must_not,omitempty"`
	Filter    []Query   `json:"filter,omitempty"`
	Vector    []float32 `json:"vector,omitempty"`
	K         int       `json:"k,omitempty"`
}

type SortSpec struct {
	Field string `json:"field"`
	Desc  bool   `json:"desc"`
}

type Params struct {
	Query           Query      `json:"query"`
	Size            int        `json:"size"`
	From            int        `json:"from"`
	Sort            []SortSpec `json:"sort"`
	Facets          []string   `json:"facets"`
	Highlight       bool       `json:"highlight"`
	HighlightFields []string   `json:"highlight_fields"`
	Explain         bool       `json:"explain"`
	Mode            string     `json:"mode"` // bm25 | vector | hybrid
	Vector          []float32  `json:"vector"`
	Lang            string     `json:"lang"`
	Fields          []string   `json:"fields"`
	Filters         []Query    `json:"filters"`
	MinScore        float64    `json:"min_score"`
	IncludeTokens   bool       `json:"include_tokens"`
	Rerank          *Rerank    `json:"rerank,omitempty"`
	HybridK         float64    `json:"hybrid_k,omitempty"`
}

type Rerank struct {
	Recency    float64 `json:"recency"`
	Popularity float64 `json:"popularity"`
	HalfLife   float64 `json:"half_life_seconds"`
}

func (p *Params) Normalize() {
	if p.Size <= 0 {
		p.Size = 10
	}
	if p.Size > 1000 {
		p.Size = 1000
	}
	if p.From < 0 {
		p.From = 0
	}
	if p.Mode == "" {
		p.Mode = "bm25"
	}
	if p.HybridK <= 0 {
		p.HybridK = 60
	}
}

func (q *Query) UnmarshalJSON(b []byte) error {
	// A plain JSON string is a convenience form: a text query with no field.
	if len(b) > 0 && b[0] == '"' {
		var text string
		if err := json.Unmarshal(b, &text); err != nil {
			return err
		}
		*q = Query{Kind: "match", Text: text}
		return nil
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(b, &probe); err != nil {
		return err
	}
	if k, ok := probe["kind"]; ok {
		var kind string
		_ = json.Unmarshal(k, &kind)
		type plain Query
		var p plain
		if err := json.Unmarshal(b, &p); err != nil {
			return err
		}
		*q = Query(p)
		q.Kind = kind
		return nil
	}
	*q = Query{}
	for key, raw := range probe {
		switch key {
		case "match", "match_phrase":
			var x struct {
				Field    string  `json:"field"`
				Query    string  `json:"query"`
				Operator string  `json:"operator"`
				Boost    float64 `json:"boost"`
			}
			if err := json.Unmarshal(raw, &x); err != nil {
				return err
			}
			q.Kind = "match"
			if key == "match_phrase" {
				q.Kind = "phrase"
			}
			q.Field, q.Text, q.Operator, q.Boost = x.Field, x.Query, x.Operator, x.Boost
			return nil
		case "multi_match":
			var x struct {
				Fields []string `json:"fields"`
				Query  string   `json:"query"`
				Boost  float64  `json:"boost"`
			}
			if err := json.Unmarshal(raw, &x); err != nil {
				return err
			}
			q.Kind, q.Fields, q.Text, q.Boost = "multi_match", x.Fields, x.Query, x.Boost
			return nil
		case "term":
			var x struct {
				Field string `json:"field"`
				Value any    `json:"value"`
			}
			if err := json.Unmarshal(raw, &x); err != nil {
				return err
			}
			q.Kind, q.Field = "term", x.Field
			q.Value = anyString(x.Value)
			return nil
		case "terms":
			var x struct {
				Field  string   `json:"field"`
				Values []string `json:"values"`
			}
			if err := json.Unmarshal(raw, &x); err != nil {
				return err
			}
			q.Kind, q.Field, q.Values = "terms", x.Field, x.Values
			return nil
		case "prefix":
			var x struct{ Field, Value string }
			if err := json.Unmarshal(raw, &x); err != nil {
				return err
			}
			q.Kind, q.Field, q.Value = "prefix", x.Field, x.Value
			return nil
		case "wildcard":
			var x struct{ Field, Value string }
			if err := json.Unmarshal(raw, &x); err != nil {
				return err
			}
			q.Kind, q.Field, q.Value = "wildcard", x.Field, x.Value
			return nil
		case "fuzzy":
			var x struct {
				Field     string `json:"field"`
				Value     string `json:"value"`
				Fuzziness int    `json:"fuzziness"`
			}
			if err := json.Unmarshal(raw, &x); err != nil {
				return err
			}
			q.Kind, q.Field, q.Value, q.Fuzziness = "fuzzy", x.Field, x.Value, x.Fuzziness
			return nil
		case "phrase":
			var x struct{ Field, Query string }
			if err := json.Unmarshal(raw, &x); err != nil {
				return err
			}
			q.Kind, q.Field, q.Text = "phrase", x.Field, x.Query
			return nil
		case "range":
			var x map[string]Range
			if err := json.Unmarshal(raw, &x); err != nil {
				return err
			}
			for f, r := range x {
				q.Kind, q.Field, q.Range = "range", f, r
				return nil
			}
			return nil
		case "bool":
			var x struct {
				Must    []Query `json:"must"`
				Should  []Query `json:"should"`
				MustNot []Query `json:"must_not"`
				Filter  []Query `json:"filter"`
			}
			if err := json.Unmarshal(raw, &x); err != nil {
				return err
			}
			q.Kind, q.Must, q.Should, q.MustNot, q.Filter = "bool", x.Must, x.Should, x.MustNot, x.Filter
			return nil
		case "match_all":
			q.Kind = "match_all"
			return nil
		case "knn":
			var x struct {
				Field  string    `json:"field"`
				Vector []float32 `json:"vector"`
				K      int       `json:"k"`
			}
			if err := json.Unmarshal(raw, &x); err != nil {
				return err
			}
			q.Kind, q.Field, q.Vector, q.K = "knn", x.Field, x.Vector, x.K
			return nil
		}
	}
	if q.Kind == "" {
		q.Kind = "match_all"
	}
	return nil
}

func anyString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	default:
		b, _ := json.Marshal(v)
		return strings.Trim(string(b), `"`)
	}
}

// String renders a compact debug form.
func (q Query) String() string {
	switch q.Kind {
	case "match":
		return q.Field + ":" + q.Text
	case "phrase":
		return q.Field + `:"` + q.Text + `"`
	case "term":
		return q.Field + "=" + q.Value
	}
	return q.Kind
}

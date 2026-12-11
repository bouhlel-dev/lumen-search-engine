package api

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/lumen-search/lumen/internal/core"
)

// Gateway provides an AIP-style REST facade over Server.
type Gateway struct {
	Server     Backend
	ConsoleDir string // optional: serve the built web console for non-/v1 paths
	Metrics    http.Handler
}

func NewGateway(b Backend) *Gateway { return &Gateway{Server: b} }

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimSpace(r.URL.Path), "/")
	if path == "metrics" && g.Metrics != nil {
		g.Metrics.ServeHTTP(w, r)
		return
	}
	if path == "" && g.ConsoleDir != "" {
		g.serveConsole(w, r)
		return
	}
	if path == "" || path == "v1" {
		WriteJSON(w, http.StatusOK, map[string]any{"name": "lumen", "version": Version})
		return
	}
	if path == "v1/health" {
		resp, err := g.Server.Health(r.Context(), &HealthRequest{})
		if err != nil { WriteError(w, err); return }
		WriteJSON(w, http.StatusOK, resp)
		return
	}
	if path == "v1/stats" {
		resp, err := g.Server.Stats(r.Context(), &StatsRequest{})
		if err != nil { WriteError(w, err); return }
		WriteJSON(w, http.StatusOK, resp)
		return
	}
	if path != "v1/indexes" && !strings.HasPrefix(path, "v1/indexes/") {
		if !strings.HasPrefix(path, "v1/") && g.ConsoleDir != "" {
			g.serveConsole(w, r)
			return
		}
		WriteError(w, NotFound("unknown resource %q", r.URL.Path))
		return
	}
	rest := strings.TrimPrefix(path, "v1/indexes")
	rest = strings.TrimPrefix(rest, "/")
	if rest == "" {
		switch r.Method {
		case http.MethodGet:
			resp, err := g.Server.ListIndexes(r.Context(), &ListIndexesRequest{})
			if err != nil { WriteError(w, err); return }
			WriteJSON(w, http.StatusOK, resp)
		case http.MethodPost:
			g.createIndex(w, r)
		default:
			WriteError(w, InvalidArgument("method %s not allowed", r.Method))
		}
		return
	}
	parts := strings.Split(rest, "/")
	name, err := url.PathUnescape(parts[0])
	if err != nil || name == "" { WriteError(w, InvalidArgument("invalid index name")); return }
	// AIP custom methods: /v1/indexes/{index}:snapshot and :snapshots
	if strings.HasSuffix(name, ":snapshot") && r.Method == http.MethodPost {
		idx, _ := url.PathUnescape(strings.TrimSuffix(name, ":snapshot"))
		resp, err := g.Server.SnapshotIndex(r.Context(), &SnapshotIndexRequest{Index: idx})
		if err != nil { WriteError(w, err); return }
		WriteJSON(w, http.StatusOK, resp)
		return
	}
	if strings.HasSuffix(name, ":snapshots") && r.Method == http.MethodGet {
		idx, _ := url.PathUnescape(strings.TrimSuffix(name, ":snapshots"))
		resp, err := g.Server.ListSnapshots(r.Context(), &ListSnapshotsRequest{Index: idx})
		if err != nil { WriteError(w, err); return }
		WriteJSON(w, http.StatusOK, resp)
		return
	}
	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			resp, err := g.Server.GetIndex(r.Context(), &GetIndexRequest{Name: name})
			if err != nil { WriteError(w, err); return }
			WriteJSON(w, http.StatusOK, resp)
		case http.MethodDelete:
			resp, err := g.Server.DeleteIndex(r.Context(), &DeleteIndexRequest{Name: name})
			if err != nil { WriteError(w, err); return }
			WriteJSON(w, http.StatusOK, resp)
		default:
			WriteError(w, InvalidArgument("method %s not allowed", r.Method))
		}
		return
	}
	sub := strings.Join(parts[1:], "/")
	switch {
	case sub == "documents" && r.Method == http.MethodPost:
		g.indexDocument(w, r, name)
	case (sub == "documents:bulk" || sub == "documents/bulk") && r.Method == http.MethodPost:
		g.bulk(w, r, name)
	case strings.HasPrefix(sub, "documents:search"):
		g.search(w, r, name)
	case strings.HasPrefix(sub, "documents/"):
		id, _ := url.PathUnescape(strings.TrimPrefix(sub, "documents/"))
		switch r.Method {
		case http.MethodGet:
			resp, err := g.Server.Get(r.Context(), &GetDocumentRequest{Index: name, ID: id})
			if err != nil { WriteError(w, err); return }
			WriteJSON(w, http.StatusOK, resp)
		case http.MethodDelete:
			resp, err := g.Server.Delete(r.Context(), &DeleteDocumentRequest{Index: name, ID: id})
			if err != nil { WriteError(w, err); return }
			WriteJSON(w, http.StatusOK, resp)
		default:
			WriteError(w, InvalidArgument("method %s not allowed", r.Method))
		}
	case sub == "suggest":
		q := r.URL.Query().Get("q")
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		resp, err := g.Server.Suggest(r.Context(), &SuggestRequest{Index: name, Query: q, Limit: limit})
		if err != nil { WriteError(w, err); return }
		WriteJSON(w, http.StatusOK, resp)
	case sub == "autocomplete":
		prefix := r.URL.Query().Get("prefix")
		if prefix == "" { prefix = r.URL.Query().Get("q") }
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		resp, err := g.Server.Autocomplete(r.Context(), &AutocompleteRequest{Index: name, Prefix: prefix, Field: r.URL.Query().Get("field"), Limit: limit})
		if err != nil { WriteError(w, err); return }
		WriteJSON(w, http.StatusOK, resp)
	case sub == "snapshots" && r.Method == http.MethodPost:
		resp, err := g.Server.SnapshotIndex(r.Context(), &SnapshotIndexRequest{Index: name})
		if err != nil { WriteError(w, err); return }
		WriteJSON(w, http.StatusOK, resp)
	case sub == "snapshots" && r.Method == http.MethodGet:
		resp, err := g.Server.ListSnapshots(r.Context(), &ListSnapshotsRequest{Index: name})
		if err != nil { WriteError(w, err); return }
		WriteJSON(w, http.StatusOK, resp)
	default:
		WriteError(w, NotFound("unknown resource %q", r.URL.Path))
	}
}

func (g *Gateway) createIndex(w http.ResponseWriter, r *http.Request) {
	body, err := readAll(r)
	if err != nil { WriteError(w, InvalidArgument("read body: %v", err)); return }
	var probe map[string]json.RawMessage
	_ = json.Unmarshal(body, &probe)
	var cfg core.IndexConfig
	if _, ok := probe["index"]; ok {
		var req CreateIndexRequest
		if err := json.Unmarshal(body, &req); err != nil { WriteError(w, InvalidArgument("invalid body: %v", err)); return }
		cfg = req.Index
		if req.IndexID != "" { cfg.Name = req.IndexID }
	} else {
		if err := json.Unmarshal(body, &cfg); err != nil { WriteError(w, InvalidArgument("invalid body: %v", err)); return }
	}
	if id := r.URL.Query().Get("index_id"); id != "" { cfg.Name = id }
	if cfg.Name == "" { WriteError(w, InvalidArgument("index name is required")); return }
	resp, err := g.Server.CreateIndex(r.Context(), &CreateIndexRequest{Index: cfg})
	if err != nil { WriteError(w, err); return }
	WriteJSON(w, http.StatusOK, resp)
}

func (g *Gateway) indexDocument(w http.ResponseWriter, r *http.Request, name string) {
	var doc core.Document
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&doc); err != nil { WriteError(w, InvalidArgument("invalid document: %v", err)); return }
	resp, err := g.Server.Index(r.Context(), &IndexDocumentRequest{Index: name, Document: doc})
	if err != nil { WriteError(w, err); return }
	WriteJSON(w, http.StatusOK, resp)
}

// bulk accepts either a JSON body with an "operations" array or NDJSON with one
// operation per line. Supported lines: a document, {"index": <document>} and
// {"delete": "<id>"} (or {"delete": {"id": "<id>"}}).
func (g *Gateway) bulk(w http.ResponseWriter, r *http.Request, name string) {
	body, err := readAll(r)
	if err != nil { WriteError(w, InvalidArgument("read body: %v", err)); return }
	req := BulkRequest{Index: name}
	trimmed := bytes.TrimSpace(body)
	var probe map[string]json.RawMessage
	if len(trimmed) > 0 && trimmed[0] == '{' && json.Unmarshal(trimmed, &probe) == nil {
		if _, ok := probe["operations"]; ok {
			if err := json.Unmarshal(trimmed, &req); err != nil { WriteError(w, InvalidArgument("invalid bulk body: %v", err)); return }
			req.Index = name
			resp, err := g.Server.Bulk(r.Context(), &req)
			if err != nil { WriteError(w, err); return }
			WriteJSON(w, http.StatusOK, resp)
			return
		}
	}
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" { continue }
		var env struct {
			Index  json.RawMessage `json:"index"`
			Delete json.RawMessage `json:"delete"`
		}
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			WriteError(w, InvalidArgument("invalid bulk line: %v", err)); return
		}
		if len(env.Delete) > 0 {
			id := ""
			if err := json.Unmarshal(env.Delete, &id); err != nil {
				var obj struct{ ID string `json:"id"` }
				if err2 := json.Unmarshal(env.Delete, &obj); err2 != nil {
					WriteError(w, InvalidArgument("invalid delete line: %v", err)); return
				}
				id = obj.ID
			}
			if id == "" { WriteError(w, InvalidArgument("delete line missing id")); return }
			req.Operations = append(req.Operations, BulkOperation{Delete: id})
			continue
		}
		var doc core.Document
		if len(env.Index) > 0 {
			if err := json.Unmarshal(env.Index, &doc); err != nil { WriteError(w, InvalidArgument("invalid index line: %v", err)); return }
		} else if err := json.Unmarshal([]byte(line), &doc); err != nil {
			WriteError(w, InvalidArgument("invalid document line: %v", err)); return
		}
		req.Operations = append(req.Operations, BulkOperation{Index: &doc})
	}
	if err := scanner.Err(); err != nil { WriteError(w, InvalidArgument("read bulk body: %v", err)); return }
	resp, err := g.Server.Bulk(r.Context(), &req)
	if err != nil { WriteError(w, err); return }
	WriteJSON(w, http.StatusOK, resp)
}

func (g *Gateway) search(w http.ResponseWriter, r *http.Request, name string) {
	var req SearchRequest
	if r.Method == http.MethodGet {
		req.Index = name
		req.Query = r.URL.Query().Get("q")
		req.Size, _ = strconv.Atoi(r.URL.Query().Get("size"))
		req.From, _ = strconv.Atoi(r.URL.Query().Get("from"))
		req.Mode = r.URL.Query().Get("mode")
		req.Lang = r.URL.Query().Get("lang")
		if f := r.URL.Query().Get("facets"); f != "" { req.Params.Facets = strings.Split(f, ",") }
		if h := r.URL.Query().Get("highlight"); h == "true" || h == "1" { req.Params.Highlight = true }
		if e := r.URL.Query().Get("explain"); e == "true" || e == "1" { req.Params.Explain = true }
	} else if r.Method == http.MethodPost {
		body, err := readAll(r)
		if err != nil { WriteError(w, InvalidArgument("read body: %v", err)); return }
		var probe map[string]json.RawMessage
		_ = json.Unmarshal(body, &probe)
		if _, ok := probe["params"]; ok {
			if err := json.Unmarshal(body, &req); err != nil { WriteError(w, InvalidArgument("invalid search body: %v", err)); return }
		} else if raw, ok := probe["query"]; ok && len(raw) > 0 && raw[0] == '"' {
			// Convenience form: a top-level query string plus optional fields.
			// Decode into the full SearchRequest so vector/facets/highlight/explain
			// are not silently dropped.
			if err := json.Unmarshal(body, &req); err != nil { WriteError(w, InvalidArgument("invalid search body: %v", err)); return }
		} else {
			if err := json.Unmarshal(body, &req.Params); err != nil { WriteError(w, InvalidArgument("invalid search body: %v", err)); return }
		}
		req.Index = name
	} else {
		WriteError(w, InvalidArgument("method %s not allowed", r.Method))
		return
	}
	resp, err := g.Server.Search(r.Context(), &req)
	if err != nil { WriteError(w, err); return }
	WriteJSON(w, http.StatusOK, resp)
}

func readAll(r *http.Request) ([]byte, error) {
	defer r.Body.Close()
	return io.ReadAll(r.Body)
}





// serveConsole serves the built single-page console. Unknown extension-less
// paths fall back to index.html so client-side routes keep working.
func (g *Gateway) serveConsole(w http.ResponseWriter, r *http.Request) {
	rel := strings.TrimPrefix(filepath.Clean("/"+strings.TrimSpace(r.URL.Path)), "/")
	if rel == "" || rel == "." {
		rel = "index.html"
	}
	full := filepath.Join(g.ConsoleDir, filepath.FromSlash(rel))
	if info, err := os.Stat(full); err == nil && !info.IsDir() {
		http.ServeFile(w, r, full)
		return
	}
	index := filepath.Join(g.ConsoleDir, "index.html")
	if _, err := os.Stat(index); err != nil {
		WriteError(w, NotFound("console not found"))
		return
	}
	http.ServeFile(w, r, index)
}

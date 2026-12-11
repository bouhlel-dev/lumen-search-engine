// Command eval runs Lumen's retrieval quality harness against a live cluster.
//
// It creates an isolated index, bulk-loads a small multilingual corpus, runs
// judged queries in each mode, and reports nDCG@10 and recall@100 per language
// and mode. Results are compared with eval/baseline.json and a non-zero exit
// code is returned when a metric regresses below its gate.
//
// Usage:
//
//	go run ./eval --base http://127.0.0.1:8080
//	go run ./eval --base http://127.0.0.1:8080 --update-baseline
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

type field struct {
	Name      string  `json:"name"`
	Type      string  `json:"type"`
	Analyzer  string  `json:"analyzer,omitempty"`
	Boost     float64 `json:"boost,omitempty"`
	Facetable bool    `json:"facetable,omitempty"`
	Sortable  bool    `json:"sortable,omitempty"`
}

type schema struct {
	Fields       []field `json:"fields"`
	DefaultLang  string  `json:"default_lang"`
	VectorDim    int     `json:"vector_dim"`
	VectorMetric string  `json:"vector_metric"`
}

type doc struct {
	ID     string         `json:"id"`
	Lang   string         `json:"lang"`
	Fields map[string]any `json:"fields"`
	Vector []float32      `json:"vector,omitempty"`
}

type judgedQuery struct {
	ID       string         `json:"id"`
	Lang     string         `json:"lang"`
	Text     string         `json:"text"`
	Relevant map[string]int `json:"relevant"`
}

type hit struct {
	ID string `json:"id"`
}

type searchResult struct {
	Hits []hit `json:"hits"`
}

type searchEnvelope struct {
	Result searchResult `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type metric struct {
	NDCG10    float64 `json:"ndcg_at_10"`
	Recall100 float64 `json:"recall_at_100"`
}

type baselineFile struct {
	BM25   metric `json:"bm25"`
	Hybrid metric `json:"hybrid"`
	Vector metric `json:"vector"`
}

type report struct {
	Overall map[string]metric            `json:"overall"`
	ByLang  map[string]map[string]metric `json:"by_language"`
	Queries int                          `json:"queries"`
}

var corpus = []doc{
	{ID: "en-1", Lang: "en", Fields: map[string]any{
		"title": "Distributed search with Lumen", "body": "Lumen is a distributed multilingual search engine with sharding, replication and BM25 ranking.", "lang": "en", "category": "engineering", "timestamp": 1700000000, "popularity": 42.5,
	}},
	{ID: "en-2", Lang: "en", Fields: map[string]any{
		"title": "Block-max WAND explained", "body": "WAND pruning skips documents that cannot enter the top-k results, making retrieval fast.", "lang": "en", "category": "engineering", "timestamp": 1700000100, "popularity": 31.0,
	}},
	{ID: "en-3", Lang: "en", Fields: map[string]any{
		"title": "Vector retrieval and HNSW", "body": "Hybrid search combines BM25 lexical retrieval with vector nearest neighbours using reciprocal rank fusion.", "lang": "en", "category": "machine learning", "timestamp": 1700000150, "popularity": 28.0,
	}},
	{ID: "fr-1", Lang: "fr", Fields: map[string]any{
		"title": "Recherche distribuée", "body": "Lumen prend en charge le français avec élision, accents et racinisation pour la recherche plein texte.", "lang": "fr", "category": "ingénierie", "timestamp": 1700000200, "popularity": 27.0,
	}},
	{ID: "fr-2", Lang: "fr", Fields: map[string]any{
		"title": "Analyse multilingue", "body": "Les analyseurs détectent la langue et appliquent la bonne tokenisation, la racinisation et les accents.", "lang": "fr", "category": "linguistique", "timestamp": 1700000300, "popularity": 19.5,
	}},
	{ID: "fr-3", Lang: "fr", Fields: map[string]any{
		"title": "Moteur de recherche hybride", "body": "Le moteur combine recherche lexicale et vecteurs pour classer les documents pertinents.", "lang": "fr", "category": "ingénierie", "timestamp": 1700000350, "popularity": 24.0,
	}},
	{ID: "ja-1", Lang: "ja", Fields: map[string]any{
		"title": "分散検索エンジン", "body": "Lumen は日本語の形態素解析と読みがなに対応した分散検索エンジンです。", "lang": "ja", "category": "エンジニアリング", "timestamp": 1700000400, "popularity": 22.0,
	}},
	{ID: "ja-2", Lang: "ja", Fields: map[string]any{
		"title": "ベクトル検索入門", "body": "ハイブリッド検索は BM25 とベクトル検索を RRF で統合します。", "lang": "ja", "category": "機械学習", "timestamp": 1700000500, "popularity": 15.0,
	}},
	{ID: "ja-3", Lang: "ja", Fields: map[string]any{
		"title": "形態素解析と辞書", "body": "日本語の形態素解析は辞書と Viterbi アルゴリズムで単語境界を推定します。", "lang": "ja", "category": "自然言語処理", "timestamp": 1700000600, "popularity": 18.0,
	}},
}

var queries = []judgedQuery{
	{ID: "en-distributed", Lang: "en", Text: "distributed search", Relevant: map[string]int{"en-1": 3, "en-2": 1}},
	{ID: "en-wand", Lang: "en", Text: "wand pruning", Relevant: map[string]int{"en-2": 3, "en-1": 1}},
	{ID: "en-vector", Lang: "en", Text: "vector retrieval", Relevant: map[string]int{"en-3": 3, "en-1": 1}},
	{ID: "fr-recherche", Lang: "fr", Text: "recherche distribuée", Relevant: map[string]int{"fr-1": 3, "fr-3": 1}},
	{ID: "fr-analyse", Lang: "fr", Text: "analyse multilingue", Relevant: map[string]int{"fr-2": 3, "fr-1": 1}},
	{ID: "fr-moteur", Lang: "fr", Text: "moteur de recherche", Relevant: map[string]int{"fr-3": 3, "fr-1": 2}},
	{ID: "ja-bunsan", Lang: "ja", Text: "分散検索", Relevant: map[string]int{"ja-1": 3}},
	{ID: "ja-vector", Lang: "ja", Text: "ベクトル検索", Relevant: map[string]int{"ja-2": 3, "ja-1": 1}},
	{ID: "ja-morph", Lang: "ja", Text: "形態素解析", Relevant: map[string]int{"ja-3": 3, "ja-1": 1}},
}

func main() {
	base := flag.String("base", "http://127.0.0.1:8080", "Lumen REST base URL")
	index := flag.String("index", "lumen-eval", "evaluation index name")
	baselinePath := flag.String("baseline", "eval/baseline.json", "baseline gate file")
	update := flag.Bool("update-baseline", false, "write observed metrics to the baseline file")
	flag.Parse()

	client := &http.Client{Timeout: 30 * time.Second}
	if err := resetIndex(client, *base, *index); err != nil {
		fmt.Fprintf(os.Stderr, "eval setup: %v\n", err)
		os.Exit(1)
	}

	rep := run(client, *base, *index)
	printReport(rep)

	if *update {
		b := baselineFor(rep)
		if err := writeJSON(*baselinePath, b); err != nil {
			fmt.Fprintf(os.Stderr, "write baseline: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("\nupdated %s\n", *baselinePath)
		return
	}

	gate, err := readBaseline(*baselinePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read baseline: %v\n", err)
		os.Exit(1)
	}
	if failures := checkGates(rep, gate); len(failures) > 0 {
		fmt.Fprintf(os.Stderr, "\nquality gate failed:\n  %s\n", strings.Join(failures, "\n  "))
		os.Exit(1)
	}
	fmt.Println("\nquality gate passed")
}

func resetIndex(c *http.Client, base, index string) error {
	// Ignore 404: the index may not exist yet.
	_, _, _ = doJSON(c, http.MethodDelete, base+"/v1/indexes/"+index, nil)
	body := map[string]any{
		"name":          index,
		"shard_count":   3,
		"replica_count": 1,
		"schema": schema{
			DefaultLang:  "en",
			VectorDim:    16,
			VectorMetric: "cosine",
			Fields: []field{
				{Name: "title", Type: "text", Analyzer: "auto", Boost: 3},
				{Name: "body", Type: "text", Analyzer: "auto"},
				{Name: "lang", Type: "keyword", Facetable: true, Sortable: true},
				{Name: "category", Type: "keyword", Facetable: true, Sortable: true},
				{Name: "timestamp", Type: "date", Sortable: true},
				{Name: "popularity", Type: "float", Sortable: true},
			},
		},
	}
	if _, _, err := doJSON(c, http.MethodPost, base+"/v1/indexes", body); err != nil {
		return err
	}
	docs := make([]doc, len(corpus))
	copy(docs, corpus)
	for i := range docs {
		text := fmt.Sprint(docs[i].Fields["title"]) + " " + fmt.Sprint(docs[i].Fields["body"])
		docs[i].Vector = embed(text)
	}
	if _, _, err := doJSON(c, http.MethodPost, base+"/v1/indexes/"+index+"/documents:bulk", map[string]any{"operations": indexOps(docs)}); err != nil {
		return err
	}
	return nil
}

func indexOps(docs []doc) []map[string]any {
	ops := make([]map[string]any, 0, len(docs))
	for _, d := range docs {
		ops = append(ops, map[string]any{"index": d})
	}
	return ops
}

func run(c *http.Client, base, index string) report {
	rep := report{Overall: map[string]metric{}, ByLang: map[string]map[string]metric{}, Queries: len(queries)}
	sums := map[string][]metric{}
	langSums := map[string]map[string][]metric{}

	for _, mode := range []string{"bm25", "vector", "hybrid"} {
		for _, q := range queries {
			body := map[string]any{
				"query": q.Text, "lang": q.Lang, "mode": mode, "size": 10,
			}
			if mode != "bm25" {
				body["vector"] = embed(q.Text)
			}
			raw, status, err := doJSON(c, http.MethodPost, base+"/v1/indexes/"+index+"/documents:search", body)
			var ids []string
			if err != nil || status >= 300 {
				fmt.Printf("  ! %s/%s failed (status %d): %v %s\n", mode, q.ID, status, err, string(raw))
			} else {
				var env searchEnvelope
				if err := json.Unmarshal(raw, &env); err != nil {
					fmt.Printf("  ! %s/%s decode: %v\n", mode, q.ID, err)
				} else {
					for _, h := range env.Result.Hits {
						ids = append(ids, h.ID)
					}
				}
			}
			m := metric{NDCG10: ndcgAt10(ids, q.Relevant), Recall100: recallAtK(ids, q.Relevant, 100)}
			sums[mode] = append(sums[mode], m)
			if langSums[q.Lang] == nil {
				langSums[q.Lang] = map[string][]metric{}
			}
			langSums[q.Lang][mode] = append(langSums[q.Lang][mode], m)
		}
		rep.Overall[mode] = average(sums[mode])
	}
	for lang, byMode := range langSums {
		rep.ByLang[lang] = map[string]metric{}
		for mode, list := range byMode {
			rep.ByLang[lang][mode] = average(list)
		}
	}
	return rep
}

func average(ms []metric) metric {
	if len(ms) == 0 {
		return metric{}
	}
	var n, r float64
	for _, m := range ms {
		n += m.NDCG10
		r += m.Recall100
	}
	return metric{NDCG10: n / float64(len(ms)), Recall100: r / float64(len(ms))}
}

func ndcgAt10(ids []string, rel map[string]int) float64 {
	k := 10
	if len(ids) < k {
		k = len(ids)
	}
	var dcg float64
	for i := 0; i < k; i++ {
		r := rel[ids[i]]
		dcg += (math.Pow(2, float64(r)) - 1) / math.Log2(float64(i)+2)
	}
	grades := make([]int, 0, len(rel))
	for _, g := range rel {
		grades = append(grades, g)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(grades)))
	var idcg float64
	if len(grades) > k {
		grades = grades[:k]
	}
	for i, g := range grades {
		idcg += (math.Pow(2, float64(g)) - 1) / math.Log2(float64(i)+2)
	}
	if idcg == 0 {
		return 0
	}
	return dcg / idcg
}

func recallAtK(ids []string, rel map[string]int, k int) float64 {
	if len(rel) == 0 {
		return 0
	}
	seen := map[string]bool{}
	for i, id := range ids {
		if i >= k {
			break
		}
		if rel[id] > 0 {
			seen[id] = true
		}
	}
	return float64(len(seen)) / float64(len(rel))
}

// embed is a deterministic 16-dimensional feature hash. It gives the harness a
// reproducible "semantic" signal without external models: character trigrams of
// the text hash into buckets, then the vector is L2-normalised.
func embed(text string) []float32 {
	const dim = 16
	v := make([]float32, dim)
	rs := []rune(strings.ToLower(text))
	for i := 0; i+2 < len(rs); i++ {
		h := uint32(2166136261)
		for _, r := range rs[i : i+3] {
			h ^= uint32(r)
			h *= 16777619
		}
		v[h%dim] += 1
	}
	var norm float64
	for _, x := range v {
		norm += float64(x) * float64(x)
	}
	if norm == 0 {
		return v
	}
	norm = math.Sqrt(norm)
	for i := range v {
		v[i] = float32(float64(v[i]) / norm)
	}
	return v
}

func doJSON(c *http.Client, method, url string, body any) ([]byte, int, error) {
	var reader *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		reader = bytes.NewReader(b)
	} else {
		reader = bytes.NewReader(nil)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(resp.Body); err != nil {
		return nil, resp.StatusCode, err
	}
	return buf.Bytes(), resp.StatusCode, nil
}

func printReport(rep report) {
	fmt.Printf("Lumen retrieval eval: %d queries\n\n", rep.Queries)
	fmt.Printf("%-8s %-10s %-12s\n", "mode", "nDCG@10", "recall@100")
	for _, mode := range []string{"bm25", "vector", "hybrid"} {
		m := rep.Overall[mode]
		fmt.Printf("%-8s %-10.4f %-12.4f\n", mode, m.NDCG10, m.Recall100)
	}
	fmt.Println()
	fmt.Printf("%-4s %-8s %-10s %-12s\n", "lang", "mode", "nDCG@10", "recall@100")
	langs := make([]string, 0, len(rep.ByLang))
	for lang := range rep.ByLang {
		langs = append(langs, lang)
	}
	sort.Strings(langs)
	for _, lang := range langs {
		for _, mode := range []string{"bm25", "vector", "hybrid"} {
			m := rep.ByLang[lang][mode]
			fmt.Printf("%-4s %-8s %-10.4f %-12.4f\n", lang, mode, m.NDCG10, m.Recall100)
		}
	}
}

func baselineFor(rep report) baselineFile {
	return baselineFile{
		BM25:   rep.Overall["bm25"],
		Hybrid: rep.Overall["hybrid"],
		Vector: rep.Overall["vector"],
	}
}

func readBaseline(path string) (baselineFile, error) {
	var b baselineFile
	raw, err := os.ReadFile(path)
	if err != nil {
		return b, err
	}
	return b, json.Unmarshal(raw, &b)
}

func writeJSON(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}

func checkGates(rep report, gate baselineFile) []string {
	var failures []string
	check := func(mode string, g metric) {
		got := rep.Overall[mode]
		if g.NDCG10 > 0 && got.NDCG10+1e-9 < g.NDCG10 {
			failures = append(failures, fmt.Sprintf("%s nDCG@10 %.4f < baseline %.4f", mode, got.NDCG10, g.NDCG10))
		}
		if g.Recall100 > 0 && got.Recall100+1e-9 < g.Recall100 {
			failures = append(failures, fmt.Sprintf("%s recall@100 %.4f < baseline %.4f", mode, got.Recall100, g.Recall100))
		}
	}
	check("bm25", gate.BM25)
	check("hybrid", gate.Hybrid)
	check("vector", gate.Vector)
	return failures
}

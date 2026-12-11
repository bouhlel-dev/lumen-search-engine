# Lumen Benchmarks

Measured on Windows 11, Go 1.27.4, amd64 (Intel Core i5-11320H, 8 logical
cores, Docker Desktop 28.3). Numbers are from this machine; expect some
variance elsewhere. The corpus is the deterministic synthetic fixture used by
the eval harness (9 judgment queries across EN/FR/JA, 8-dim embeddings).

## Relevance (live HTTP eval)

The eval harness resets a dedicated `lumen-eval` index, indexes the fixture,
and issues BM25 / vector / hybrid searches over the public REST API. It then
compares the observed metrics with `eval/baseline.json` and exits non-zero on a
regression.

Run:

```powershell
go run ./eval --base http://127.0.0.1:19080          # gate against baseline
go run ./eval --base http://127.0.0.1:19080 --update-baseline
```

The same numbers are produced when the request goes through the gateway role
(`--base http://127.0.0.1:8080`), confirming the gRPC JSON hop preserves query
semantics.

### Overall

| Mode   | nDCG@10 | recall@100 |
|--------|---------|------------|
| bm25   | 0.9695  | 0.8333     |
| vector | 0.8332  | 1.0000     |
| hybrid | 0.8673  | 1.0000     |

### Per language

| Lang | Mode   | nDCG@10 | recall@100 |
|------|--------|---------|------------|
| en   | bm25   | 0.9173  | 0.5000     |
| en   | vector | 0.9681  | 1.0000     |
| en   | hybrid | 0.9606  | 1.0000     |
| fr   | bm25   | 0.9913  | 1.0000     |
| fr   | vector | 0.7643  | 1.0000     |
| fr   | hybrid | 0.8610  | 1.0000     |
| ja   | bm25   | 1.0000  | 1.0000     |
| ja   | vector | 0.7672  | 1.0000     |
| ja   | hybrid | 0.7802  | 1.0000     |

BM25 is strongest for exact term matching (EN/FR/JA); vector search trades
lexical precision for recall, and hybrid RRF recovers most of the gap. The
English BM25 recall@100 of 0.5 reflects the tiny 2-document judgment set, not
a retrieval failure: nDCG@10 stays at 0.9173.

## Engine microbenchmarks

In-process shard benchmarks (`internal/index/bench_test.go`). The search
benchmarks build a 2,000-document corpus with 8-dim vectors, refresh once, then
run 10-result queries.

```text
goos: windows
goarch: amd64
cpu: 11th Gen Intel(R) Core(TM) i5-11320H @ 3.20GHz

BenchmarkShardAdd-8            89674    14494 ns/op    2373 B/op    31 allocs/op
BenchmarkShardSearchBM25-8    317578     3893 ns/op    2351 B/op     7 allocs/op
BenchmarkShardSearchVector-8  341059     3600 ns/op    2410 B/op     7 allocs/op
BenchmarkShardSearchHybrid-8  191967     6030 ns/op    2424 B/op     7 allocs/op
```

Run:

```powershell
go test ./internal/index -bench=. -benchmem -run=^$
```

Interpretation:

- **Add** is ~69k docs/s single-threaded when a document carries a vector;
  text-only documents are faster because vector indexing is skipped.
- **BM25** top-10 over 2,000 docs is ~257k queries/s (block-max WAND prunes
  aggressively once the top-k heap is full).
- **Vector** top-10 is ~278k queries/s for 8 dimensions via HNSW.
- **Hybrid** performs both passes plus RRF and lands at ~166k queries/s.

These are engine-level numbers; an HTTP round trip adds a few hundred
microseconds of JSON/gRPC overhead.

## Notes and caveats

- Block-max WAND is used only for pure score-ranked BM25 top-k (no facets, no
  field sort, not hybrid). `Stats.Total` is approximate when WAND prunes.
- HNSW recall is modest on low-dimensional synthetic data; brute-force vector
  fallback is available and used when no sidecar index exists.
- These are synthetic fixtures, not production throughput. Real QPS depends on
  corpus size, analyzer cost, segment layout, and shard count.
- Re-run `go run ./eval --update-baseline` only after an intentional relevance
  change; the committed baseline is the regression gate.

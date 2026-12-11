# Lumen

Lumen is a production-quality distributed multilingual (EN/FR/JA)
mini-Elasticsearch: a single Go binary with `node`, `coordinator`, and
`gateway` roles. It implements its own index/ranking/sharding engine, an M3
web console, tests, docs, Docker deployment, and an offline relevance eval.
No Lucene/Tantivy/Elasticsearch is embedded in the engine; reference engines
are used only for differential tests.

Module: `github.com/lumen-search/lumen` — Go 1.27.4.

- Engine: immutable LSM segments, sorted term dictionary, delta+bitpacked
  postings with skip lists, doc values, translog, tiered merges, tombstones,
  NRT refresh, BM25F with rerank/explain, block-max WAND, facets, highlighting,
  suggestions/autocomplete, HNSW vector search, and hybrid RRF.
- Analyzers: Porter2 (EN), French elision/accents/stemming (FR), and Japanese
  Viterbi + IPADIC style dictionary, bigram fallback, and readings (JA).
- Cluster: sharding, primary-backup replication with `seq_no`/checkpoints,
  failover promotion, rebalance, and Raft-backed metadata.
- Operations: AIP-style REST, Prometheus metrics, optional OTLP tracing,
  MinIO snapshots, Docker Compose with Grafana and an OpenTelemetry collector.

## Demo

https://github.com/user-attachments/assets/165041a7-5f22-4404-8db9-9284bfb94aed

Console tour: faceted search with highlighting, EN/FR/JA locales, index
creation, and cluster status.

[MP4 file](screenshots/demo.mp4) · [GIF preview](screenshots/demo.gif)

<details>
<summary>Animated GIF preview</summary>

![Lumen console demo: search, facets, locales, indexes and cluster](screenshots/demo.gif)

</details>

## Screenshots

Captured from the production console build served by the Docker stack
(`http://127.0.0.1:18080`), with the `lumen-eval` and `wikipedia` indexes
loaded. Desktop is 1440 × 1000, mobile is 390 × 844.

### Search

![English search home](screenshots/01-home-en.png)

![English faceted search results with highlighting](screenshots/02-search-results-en.png)

![French faceted search results](screenshots/03-search-results-fr.png)

![Japanese faceted search results](screenshots/04-search-results-ja.png)

![Dark theme search results](screenshots/08-search-dark.png)

### Index management

![Index list with document counts](screenshots/05-indexes.png)

![Create index form with schema presets](screenshots/06-create-index.png)

### Cluster

![Cluster nodes, shard assignments and checkpoints](screenshots/07-cluster.png)

### Mobile

<img src="screenshots/09-mobile-home.png" alt="Mobile search home" width="320">
<img src="screenshots/10-mobile-search.png" alt="Mobile search results" width="320">

## Quick start (local)

```powershell
# Build the binary and the console
go build -o lumen.exe ./cmd/lumen
cd console; npm ci; npm run build; cd ..

# Start a Raft coordinator with 3 virtual data nodes + built console.
# REST 19080, gRPC 19081 (port 8080 is reserved by a system service here).
.\lumen.exe coordinator --data-dir ./data --http 127.0.0.1:19080 --grpc 127.0.0.1:19081 `
  --meta raft --raft-id lumen-0 --nodes 3 --console-dir console\dist

# In another shell, create the demo index and bulk-load documents
.\scripts\seed.ps1 -Base http://127.0.0.1:19080 -Index wikipedia
#   (Linux/macOS: ./scripts/seed.sh http://127.0.0.1:19080 wikipedia)

# Health + search
curl.exe -s http://127.0.0.1:19080/v1/health
curl.exe -s "http://127.0.0.1:19080/v1/indexes/wikipedia/documents:search?q=distributed&size=5&facets=category,lang&highlight=true"

# Open the console at http://127.0.0.1:19080/
```

To develop the console with hot reload instead:

```powershell
cd console
$env:LUMEN_API="http://127.0.0.1:19080"
npm run dev   # http://127.0.0.1:5173
```

## CLI

```
lumen node        --data-dir DIR [--http :8080] [--grpc :8081] [--id node-0] [--meta raft] [--console-dir DIR]
lumen coordinator --data-dir DIR [--http :8080] [--grpc :8081] [--nodes 3] [--meta raft] [--console-dir DIR]
lumen gateway     --coordinator HOST:PORT [--http :8080] [--console-dir DIR]
```

`--meta raft` persists metadata under `<data-dir>/meta` via the embedded
(file-backed) Raft store. Every role serves Prometheus metrics at `/metrics`.

Snapshot configuration (coordinator, S3-compatible):

```
LUMEN_S3_ENDPOINT=minio:9000
LUMEN_S3_BUCKET=lumen-snapshots
LUMEN_S3_ACCESS_KEY=lumen
LUMEN_S3_SECRET_KEY=lumen-secret
LUMEN_S3_SSL=false
```

Set `LUMEN_OTLP_ENDPOINT=http://collector:4318/v1/traces` to export traces.

## API (AIP-style REST)

- `GET /v1/health` — cluster health
- `GET /v1/stats` — cluster state
- `GET|POST|DELETE /v1/indexes` — list/create/delete indexes
- `POST /v1/indexes/{name}/documents` — index one doc
- `POST /v1/indexes/{name}/documents:bulk` — NDJSON or `{operations:[...]}`
- `POST /v1/indexes/{name}/documents:search` — BM25 / vector / hybrid
- `GET /v1/indexes/{name}/suggest?q=...` — suggestions
- `GET /v1/indexes/{name}/autocomplete?prefix=...` — autocomplete
- `POST /v1/indexes/{name}:snapshot` — upload primary shards to object storage
- `GET /v1/indexes/{name}:snapshots` — list snapshots

Errors use AIP-193 envelopes (`{error:{code,message,status}}`). Full spec:
`openapi.yaml`.

## Verification

```powershell
go build ./...
go test ./... -count=1
cd console; npm run build
```

Console end-to-end and accessibility gates (Playwright starts Vite; the API must
be reachable through `LUMEN_API`, default `http://127.0.0.1:18080`):

```powershell
cd console
npx playwright install chromium   # once
npm run test:e2e                  # UI, API and axe checks
```

Live relevance eval (nDCG@10 / recall@100 per EN/FR/JA × bm25/vector/hybrid,
with a regression gate against `eval/baseline.json`):

```powershell
go run ./eval --base http://127.0.0.1:19080
go run ./eval --base http://127.0.0.1:19080 --update-baseline   # refresh gate
```

Unit-level analyzer and eval checks run as part of `go test ./...`.

## Docker

```powershell
docker compose up --build -d
# console/API:  http://127.0.0.1:8080   (override with LUMEN_PORT)
# MinIO:        :9000  (console :9001)  Prometheus: :9090  Grafana: :3000
# OTel OTLP:    :4317 (gRPC) / :4318 (HTTP)
.\scripts\seed.ps1 -Base http://127.0.0.1:8080 -Index wikipedia
```

The coordinator runs five virtual data nodes with Raft metadata, replicates
shards, and exposes snapshots to the `lumen-snapshots` bucket. Prometheus
scrapes both coordinator and gateway; Grafana is provisioned with the
"Lumen overview" dashboard.

## Project layout

- `cmd/lumen` — CLI roles
- `internal/core` — schema/document/hit types
- `internal/analyze` — EN/FR/JA analyzers, Porter2, Viterbi JA
- `internal/segment` — LSM segments, postings, merges, deletes
- `internal/rank` — BM25/IDF, rerank, RRF
- `internal/query` — DSL, scorers, WAND, vector/hybrid
- `internal/index` — shard lifecycle, translog, NRT, HNSW sidecar
- `internal/vector` — HNSW graph + recall helpers
- `internal/cluster` — Raft meta, coordinator, replication, failover, snapshots
- `internal/api` — JSON codec, gRPC descriptors, REST gateway
- `internal/obs` — Prometheus metrics + OTLP tracing
- `internal/snapshot` — S3/MinIO uploader
- `internal/eval` — in-process analyzer/retrieval checks
- `eval/` — live HTTP eval harness + `baseline.json`
- `console/` — React 19 + Vite + @material/web console
- `scripts/` — demo corpus + PowerShell/sh seeding
- `deploy/` — Prometheus config + Grafana provisioning/dashboard
- `otel-collector/` — collector config
- `docker-compose.yml`, `Dockerfile`, `openapi.yaml`, `BENCHMARKS.md`,
  `docs/design.md`

## Documentation

- `docs/design.md` — architecture (Mermaid), Japanese section, bugs found
- `BENCHMARKS.md` — measured relevance and engine microbenchmarks
- `README.fr.md`, `README.ja.md` — French and Japanese guides
- `.github/workflows/ci.yml` — build, test, console build, OpenAPI lint

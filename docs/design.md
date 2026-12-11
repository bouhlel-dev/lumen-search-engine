# Lumen Design

Lumen is a production-quality distributed multilingual (EN/FR/JA)
mini-Elasticsearch: a single Go binary (`lumen`) with `node`,
`coordinator`, and `gateway` roles. No Lucene/Tantivy/Elasticsearch is
embedded in the engine; reference engines are used only for differential
tests.

## Architecture (Mermaid)

```mermaid
flowchart TD
    subgraph Client["Console / Clients"]
        UI[React 19 + Vite + @material/web]
        API[REST AIP / gRPC JSON]
    end

    subgraph GW["Gateway role (REST only)"]
        GWsrv[Gateway -> Backend over gRPC]
    end

    subgraph COORD["Coordinator role"]
        APIsrv[API Server]
        Meta[Raft metadata store file-backed]
        State[ClusterState: indexes/assignments/nodes/checkpoints/oplog]
        Repl[Primary-backup replication + seq_no]
    end

    subgraph NODE["Node role (data)"]
        Shard[Shard: LSM segments]
        Translog[CRC-framed translog]
        Merge[Tiered merges + tombstones]
        HNSW[In-memory HNSW + hnsw.bin sidecar]
        DV[Doc values + stored zstd docs]
    end

    subgraph STORE["Object storage"]
        MinIO[(MinIO snapshots)]
    end

    UI -->|REST /v1| GWsrv
    API -->|gRPC JSON codec| COORD
    GWsrv -->|gRPC| COORD
    COORD --> Meta
    COORD --> State
    COORD --> Repl
    Repl --> NODE
    NODE --> Shard
    Shard --> Translog
    Shard --> Merge
    Shard --> HNSW
    Shard --> DV
    COORD -.->|snapshot| MinIO
```

## Roles

| Role | Responsibility |
|------|----------------|
| `node` | Data node: owns shards, LSM segments, translog, merges, HNSW sidecar |
| `coordinator` | Metadata (Raft), routing (FNV), primary-backup replication, search fan-out/merge, failover promotion |
| `gateway` | REST-only facade proxying to a coordinator over gRPC |

## Segment format

Per segment: `meta.json`, `docs.bin`, `terms.bin`, `postings.bin`,
`stored.bin`, `docvalues.bin`, `vectors.bin`, `deleted.bin`. Postings use
128-doc blocks with delta + bitpacking, skip lists, maxTF/maxDL. Shard-global
`uint64` doc IDs. BM25 `rank.IDF` clamps to a small positive floor. Iterators
use before-first semantics (`Next()` positions on the first doc).

## Replication & consistency

- Metadata consensus: embedded Raft (`hashicorp/raft`), single-node bootstrap
  store; file-backed `LogStore`+`StableStore` (atomic temp-file + rename),
  file snapshot store, in-memory transport; `CLI --meta raft` bootstraps
  `<data-dir>/meta`.
- Data replication: custom primary-backup with `seq_no` and checkpoints;
  `SetNodeHealth` drives failover; `applyOp` promotes first healthy backup.
- Multi-node Raft peer transport is not yet implemented.

## Query path

`Coordinator.Search` fans out to shards → each `Shard.Search` auto-refreshes
buffered docs (NRT), runs BM25 (block-max WAND when eligible) or vector/HNSW,
hybrid fuses via RRF, then coordinator merges hits, facets, and suggestions.
`Stats.Total` is approximate when WAND prunes.

## Analyzers

- EN: Porter2 stemmer
- FR: elision + accent stripping + French stemmer
- JA: Viterbi IPADIC dictionary + bigram + readings + romaji; language
  detection via `internal/analyze`

## Console

React 19 + TS + Vite 6 + @material/web 2.3, designed with Google's Material 3
language: Google-blue M3 palette, top app bar with `md-tabs` routing
(`/`, `/indexes`, `/cluster`), Material fields/selects/switches/chips/cards.
Material Web custom elements emit native DOM events, so thin React adapters
(`TextField`, `Select`, `Toggle`) attach `change` listeners. `md-tabs` and
`md-primary-tab` get explicit `role="tablist"`/`role="tab"` because Material
Web only exposes roles through `ElementInternals`, which Playwright's role
engine cannot see. Custom i18n context persisted in `localStorage`
(`lumen.locale`). EN/FR/JA dictionaries. `md-filled-button` uses
`type="button"` + `onClick` (native form submit bug).

## Japanese section（日本語セクション）

Lumenは日本語検索をサポートします。

- 形態素解析: Viterbiアルゴリズム + IPADIC辞書
- フォールバック: ビグラム分割
- 読み仮定: カタカナ読みとローマ字をトークン情報として保持
- 評価: nDCG@10 / recall@100 の ja 評価が baseline を通過
- コンソールUI: 日本語辞書（ナビゲーション、検索、クラスタビュー）を完備

例: `Lumen はシャーディング、レプリケーション、BM25 ランキングを備えた分散多言語検索エンジンです。`

## Observability

Every role exposes a Prometheus scrape endpoint at `/metrics` on its REST
listener. `internal/obs` registers request counters/latency histograms (with
bounded route labels), document-index counters, and per-mode search counters.
The gateway and coordinator are both scraped by the bundled Prometheus; Grafana
is provisioned with a "Lumen overview" dashboard (request rate, p95 latency,
searches by mode, documents indexed).

Tracing is optional: set `LUMEN_OTLP_ENDPOINT` (for example
`http://otel-collector:4318/v1/traces`) to export spans over OTLP/HTTP. The
Compose stack includes an OpenTelemetry Collector that receives OTLP and logs
traces.

## Snapshots to MinIO

`POST /v1/indexes/{index}:snapshot` (also `/snapshots`) walks each primary
shard's segment directory, uploads every file to the S3-compatible bucket
(`LUMEN_S3_*`), and writes a `manifest.json` with the schema and shard
assignments. `GET /v1/indexes/{index}:snapshots` lists snapshot prefixes. The
reference Compose stack points the coordinator at the bundled MinIO bucket
`lumen-snapshots`.

## Bugs found & fixes

1. **PowerShell double-encoding (mojibake).** `Get-Content -Raw` +
   `Set-Content -Encoding UTF8` on UTF-8 files double-encoded non-ASCII bytes,
   so accented French and Japanese text turned into sequence-of-`U+FFFD`
   garbage. Fixed by rewriting the affected files with the edit/write tools;
   a repo-wide grep confirms no replacement-character sequences remain in
   source or fixtures.
2. **Material filled button does not submit native forms.** `md-filled-button`
   `type="submit"` does not trigger form submission; changed to
   `type="button"` + `onClick` for Search and Create index.
3. **Gateway/coordinator gRPC codec split.** `CallContentSubtype("json")`
   failed with `no codec registered for content-subtype json` when the gateway
   ran as its own process, because only the server path registered the codec.
   `DialClient` now calls `RegisterJSONCodec()` before dialing. This was hidden
   by in-process tests where the server registered the codec globally.
4. **REST search dropped vector/hybrid fields.** The convenience POST branch
   decoded only query/size/from/mode/lang, so top-level `vector`, `facets`,
   `highlight`, and `explain` were silently discarded and vector/hybrid fell
   back to identical BM25 results. The branch now decodes the full
   `SearchRequest`.
5. **Compose image tag collision.** Coordinator and gateway both exported
   `lumen:dev`, so `docker compose build` failed with `image ... already
   exists`. Each service now uses a distinct tag (`lumen-coordinator:dev`,
   `lumen-gateway:dev`).
6. **`curl` aliased to `Invoke-WebRequest` on Windows PowerShell.** Demo/run
   docs use `curl.exe` explicitly to avoid ambiguous `-m`/`-Method` binding.
7. **HNSW recall is modest (~0.60).** Brute-force vector fallback remains
   available; tuned HNSW defaults are in `internal/vector`.
8. **gRPC JSON hop silently replaced queries with `match_all`.** `query.Query`
   had a custom `UnmarshalJSON` for the Elasticsearch-style object form but no
   matching `MarshalJSON`/tags, so encoding a structured query produced
   capitalized keys (`Kind`, `Text`). The coordinator decoded that as an empty
   query and defaulted to `match_all`, which made BM25/hybrid results identical
   to a full scan whenever the gateway role was used, while vector search
   (query-independent) looked fine. `Query` now has canonical lowercase JSON
   tags that always emit `"kind"`. Regression tests in
   `internal/api/query_wire_test.go` cover both the top-level string form and
   the structured `params.query` form across a real gRPC-JSON round trip.
9. **Demo corpus double-encoded.** `scripts/demo-docs.ndjson` (and the older
   `seed/bulk.ndjson`) contained mojibake in French/Japanese titles from an
   earlier PowerShell re-encoding. Both fixtures were rewritten as clean UTF-8.
10. **Restart left the shard map empty.** After `docker compose restart` the
    coordinator re-registered nodes but never reopened the shards that metadata
    assigned to them, so every search returned `not found: shard
    wikipedia/0` even though `translog.log` and `segments/` were still on disk.
    `Coordinator.RecoverShards` now replays assignments into `Node.OpenShard`
    on boot (called by both the `node` and `coordinator` roles), and
    `TestCoordinatorRecoversShardsFromDisk` asserts an identical hit count
    across a close/reopen cycle.
11. **Pill radius collapsed the Material search input.** Setting
    `--md-outlined-text-field-container-shape: 999px` made Material Web derive
    `padding-inline-end` from the shape token (`max(trailing-space, radius)`),
    producing a 999px right pad and a 0px-wide inner `<input>`; Playwright
    correctly reported the field as hidden. The field now uses the M3
    extra-large 28px radius (a true pill at 56px height), and a comment in
    `styles.css` warns against large shape tokens on text fields.
12. **Sequence counter reset on restart.** `Coordinator.seq` was process-local
    and started at 0, so a restarted coordinator reused `seq` values already
    applied by replicas. `RecoverShards` now seeds the counter from the maximum
    `seq` in the persisted op log. `TestCoordinatorSeqContinuesAfterRestart`
    asserts monotonicity. Replay also skips operations for deleted indexes
    (`TestReplaySkipsDeletedIndexOps`): otherwise replaying historical ops into
    a node that no longer hosts the shard failed and pinned the checkpoint
    forever.
13. **Playwright could not start the dev server on Windows.** Vite's default
    `localhost` host resolved to `::1` only, while Playwright polled
    `http://127.0.0.1:5173`, so the `webServer` check timed out unless a server
    was already running. `vite.config.ts` now pins `host: "127.0.0.1"` with
    `strictPort: true`, which also matches the documented console URL. The full
    suite passes with Playwright launching Vite from a cold start.
14. **Deleted indexes resurrected their data.** `DeleteIndex` only removed
    metadata; shard segment and translog files stayed on disk. Recreating an
    index with the same name reopened those files, so old documents returned and
    their term statistics polluted BM25 scores. This made the relevance eval
    drift downward on every run (`0.9695` → `0.9511` → `0.8939` → `0.7544`).
    `Coordinator.DeleteIndex` now closes shards and removes their directories on
    every assigned node before dropping metadata, and `CreateIndex` clears any
    legacy directory before opening a fresh shard.
    `TestDeleteIndexRemovesShardData` covers delete-then-recreate. Three
    consecutive eval runs now reproduce the baseline exactly
    (bm25 `0.9695`, vector `0.8332`, hybrid `0.8673`).
15. **Loading spinners had no accessible name.** `md-circular-progress`
    exposes an ARIA progressbar, so axe intermittently failed `/indexes` with
    `aria-progressbar-name` while data was loading. Every spinner now sets
    `aria-label` from `common.loading`, and the axe suite passes repeatedly
    (`--repeat-each=3`).


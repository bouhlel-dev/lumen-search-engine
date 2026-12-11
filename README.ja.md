# Lumen (日本語)

Lumen は、分散型多言語 (EN/FR/JA) ミニ-Elasticsearch です。単一の Go
バイナリで `node`、`coordinator`、`gateway` の各ロールを持ち、独自の
インデックス/ランキング/シャーディングエンジン、Material 3 コンソール、
テスト、ドキュメント、Docker デプロイ、オフライン関連性評価を提供します。
Lucene/Tantivy/Elasticsearch はエンジンに組み込まれていません（参照
エンジンは差分テストにのみ使用）。

モジュール: `github.com/lumen-search/lumen` — Go 1.27.4。

- エンジン: 不変 LSM セグメント、ソート済み語辞書、delta+ビットパック
  ポスティングとスキップリスト、doc values、トランスログ、階層マージ、
  トゥームストーン、NRT リフレッシュ、BM25F（rerank/explain）、
  ブロックマックス WAND、ファセット、ハイライト、サジェスト/補完、
  HNSW ベクトル検索、ハイブリッド RRF。
- アナライザ: Porter2 (EN)、フランス語のエリジョン/アクセント/ステミング
  (FR)、日本語の Viterbi + IPADIC 風辞書、ビグラムフォールバック、読み
  (JA)。
- クラスタ: シャーディング、`seq_no`/チェックポイント付きプライマリ-
  バックアップ複製、障害時の昇格、リバランス、Raft メタデータ。
- 運用: AIP スタイル REST、Prometheus メトリクス、任意の OTLP トレース、
  MinIO スナップショット、Grafana と OpenTelemetry Collector を含む Docker
  Compose。

## コンソールツアー

https://github.com/user-attachments/assets/45c3a3b7-8d3c-410d-86b7-546a12e92771

ファセット検索とハイライト、EN/FR/JA ロケール、インデックス作成、
クラスタ状態のツアーです。

[MP4 版](screenshots/demo.mp4) · [GIF プレビュー](screenshots/demo.gif) · [スクリーンショットギャラリー (EN)](README.md#screenshots)

<details>
<summary>アニメーション GIF プレビュー</summary>

![Lumen コンソールツアー: 検索、ファセット、EN/FR ロケール、インデックス、クラスタ](screenshots/demo.gif)

</details>

## クイックスタート (ローカル)

```powershell
# バイナリとコンソールをビルド
go build -o lumen.exe ./cmd/lumen
cd console; npm ci; npm run build; cd ..

# Raft コーディネータを 3 つの仮想データノード + ビルド済みコンソールで起動。
# REST 19080, gRPC 19081 (この環境では 8080 はシステムサービスが使用)。
.\lumen.exe coordinator --data-dir ./data --http 127.0.0.1:19080 --grpc 127.0.0.1:19081 `
  --meta raft --raft-id lumen-0 --nodes 3 --console-dir console\dist

# 別シェルでデモインデックスを作成しドキュメントを一括投入
.\scripts\seed.ps1 -Base http://127.0.0.1:19080 -Index wikipedia
#   (Linux/macOS: ./scripts/seed.sh http://127.0.0.1:19080 wikipedia)

# ヘルス + 検索
curl.exe -s http://127.0.0.1:19080/v1/health
curl.exe -s "http://127.0.0.1:19080/v1/indexes/wikipedia/documents:search?q=distributed&size=5&facets=category,lang&highlight=true"

# コンソール: http://127.0.0.1:19080/
```

ホットリロードでコンソールを開発する場合:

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

`--meta raft` はメタデータを `<data-dir>/meta` に、組み込み（ファイルベース）
Raft ストアで永続化します。全ロールが `/metrics` を公開します。

スナップショット設定（コーディネータ、S3 互換）:

```
LUMEN_S3_ENDPOINT=minio:9000
LUMEN_S3_BUCKET=lumen-snapshots
LUMEN_S3_ACCESS_KEY=lumen
LUMEN_S3_SECRET_KEY=lumen-secret
LUMEN_S3_SSL=false
```

`LUMEN_OTLP_ENDPOINT=http://collector:4318/v1/traces` でトレースを送信できます。

## API (AIP スタイル REST)

- `GET /v1/health` — クラスタの状態
- `GET /v1/stats` — クラスタのメタデータ状態
- `GET|POST|DELETE /v1/indexes` — インデックスの一覧/作成/削除
- `POST /v1/indexes/{name}/documents` — ドキュメントのインデックス
- `POST /v1/indexes/{name}/documents:bulk` — NDJSON または `{operations:[...]}`
- `POST /v1/indexes/{name}/documents:search` — BM25 / ベクトル / ハイブリッド
- `GET /v1/indexes/{name}/suggest?q=...` — サジェスト
- `GET /v1/indexes/{name}/autocomplete?prefix=...` — 補完
- `POST /v1/indexes/{name}:snapshot` — プライマリシャードをアップロード
- `GET /v1/indexes/{name}:snapshots` — スナップショット一覧

エラーは AIP-193 エンベロープ (`{error:{code,message,status}}`) を使用します。
完全な仕様: `openapi.yaml`。

## 検証

```powershell
go build ./...
go test ./... -count=1
cd console; npm run build
```

コンソールの E2E とアクセシビリティ検証 (Playwright が Vite を起動。API は
`LUMEN_API`、既定は `http://127.0.0.1:18080`):

```powershell
cd console
npx playwright install chromium   # 初回のみ
npm run test:e2e                  # UI・API・axe チェック
```

ライブ関連性評価 (nDCG@10 / recall@100 を EN/FR/JA × bm25/ベクトル/
ハイブリッド で、`eval/baseline.json` に対する回帰ゲート付き):

```powershell
go run ./eval --base http://127.0.0.1:19080
go run ./eval --base http://127.0.0.1:19080 --update-baseline   # ゲート更新
```

## Docker

```powershell
docker compose up --build -d
# コンソール/API:  http://127.0.0.1:8080   (LUMEN_PORT で変更可)
# MinIO:        :9000  (コンソール :9001)  Prometheus: :9090  Grafana: :3000
# OTel OTLP:    :4317 (gRPC) / :4318 (HTTP)
.\scripts\seed.ps1 -Base http://127.0.0.1:8080 -Index wikipedia
```

コーディネータは 5 つの仮想データノードを Raft メタデータで実行し、シャード
を複製し、`lumen-snapshots` バケットへスナップショットを公開します。
Prometheus はコーディネータとゲートウェイを収集し、Grafana には
「Lumen overview」ダッシュボードが用意されます。

## アナライザ

- EN: Porter2 ステミング
- FR: エリジョン + アクセント除去 + フランス語ステミング
- JA: Viterbi IPADIC 辞書 + ビグラム + 読み + ローマ字

## コンソール

React 19 + TS + Vite 6 + @material/web 2.3。i18n は EN/FR/JA で、
`localStorage` (`lumen.locale`) に保持。

## ドキュメント

- `docs/design.md` — 設計 (Mermaid)、日本語セクション、修正済みバグ
- `BENCHMARKS.md` — 実測の関連性とマイクロベンチマーク
- `README.md` (英語) — プロジェクト全体
- `README.fr.md` — フランス語ガイド

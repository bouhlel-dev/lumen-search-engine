# Lumen (français)

Lumen est un mini-Elasticsearch distribué multilingue (EN/FR/JA) de qualité
production : un binaire Go unique avec les rôles `node`, `coordinator` et
`gateway`. Il fournit son propre moteur d'indexation/classement/sharding, une
console web Material 3, des tests, une documentation, un déploiement Docker et
une évaluation de pertinence hors ligne. Lucene/Tantivy/Elasticsearch n'est pas
embarqué dans le moteur (moteurs de référence uniquement pour les tests
différentiels).

Module : `github.com/lumen-search/lumen` — Go 1.27.4.

- Moteur : segments LSM immuables, dictionnaire de termes trié, postings
  delta+bitpack avec skip lists, doc values, translog, fusions par niveaux,
  tombstones, rafraîchissement NRT, BM25F avec rerank/explain, WAND block-max,
  facettes, surlignage, suggestions/autocomplétion, recherche vectorielle HNSW
  et fusion hybride RRF.
- Analyseurs : Porter2 (EN), élision/accents/racinisation française (FR), et
  japonais Viterbi + dictionnaire type IPADIC, repli bigramme et lectures (JA).
- Cluster : sharding, réplication primaire-sauvegarde avec `seq_no`/points de
  contrôle, promotion en cas de panne, rééquilibrage, métadonnées Raft.
- Exploitation : REST style AIP, métriques Prometheus, traçage OTLP optionnel,
  snapshots MinIO, Docker Compose avec Grafana et collecteur OpenTelemetry.

## Visite de la console

https://github.com/user-attachments/assets/45c3a3b7-8d3c-410d-86b7-546a12e92771

Visite : recherche à facettes avec surlignage, locales EN/FR/JA, création
d'index et état du cluster.

[Version MP4](screenshots/demo.mp4) · [Aperçu GIF](screenshots/demo.gif) · [Galerie de captures (EN)](README.md#screenshots)

<details>
<summary>Aperçu GIF animé</summary>

![Visite de la console Lumen : recherche, facettes, locales EN/FR, index, cluster](screenshots/demo.gif)

</details>

## Démarrage rapide (local)

```powershell
# Compiler le binaire et la console
go build -o lumen.exe ./cmd/lumen
cd console; npm ci; npm run build; cd ..

# Coordinateur Raft avec 3 nœuds de données virtuels + console compilée.
# REST 19080, gRPC 19081 (le port 8080 est réservé par un service système ici).
.\lumen.exe coordinator --data-dir ./data --http 127.0.0.1:19080 --grpc 127.0.0.1:19081 `
  --meta raft --raft-id lumen-0 --nodes 3 --console-dir console\dist

# Dans un autre shell : créer l'index de démo et charger les documents
.\scripts\seed.ps1 -Base http://127.0.0.1:19080 -Index wikipedia
#   (Linux/macOS : ./scripts/seed.sh http://127.0.0.1:19080 wikipedia)

# Santé + recherche
curl.exe -s http://127.0.0.1:19080/v1/health
curl.exe -s "http://127.0.0.1:19080/v1/indexes/wikipedia/documents:search?q=distributed&size=5&facets=category,lang&highlight=true"

# Ouvrir la console : http://127.0.0.1:19080/
```

Pour développer la console avec rechargement à chaud :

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

`--meta raft` persiste les métadonnées sous `<data-dir>/meta` via le magasin
Raft embarqué (soutenu par fichier). Chaque rôle expose `/metrics`.

Configuration des snapshots (coordinateur, compatible S3) :

```
LUMEN_S3_ENDPOINT=minio:9000
LUMEN_S3_BUCKET=lumen-snapshots
LUMEN_S3_ACCESS_KEY=lumen
LUMEN_S3_SECRET_KEY=lumen-secret
LUMEN_S3_SSL=false
```

Définir `LUMEN_OTLP_ENDPOINT=http://collector:4318/v1/traces` pour exporter les
traces.

## API (REST style AIP)

- `GET /v1/health` — santé du cluster
- `GET /v1/stats` — état du cluster
- `GET|POST|DELETE /v1/indexes` — lister/créer/supprimer des index
- `POST /v1/indexes/{name}/documents` — indexer un document
- `POST /v1/indexes/{name}/documents:bulk` — NDJSON ou `{operations:[...]}`
- `POST /v1/indexes/{name}/documents:search` — BM25 / vecteur / hybride
- `GET /v1/indexes/{name}/suggest?q=...` — suggestions
- `GET /v1/indexes/{name}/autocomplete?prefix=...` — autocomplétion
- `POST /v1/indexes/{name}:snapshot` — téléverser les shards primaires
- `GET /v1/indexes/{name}:snapshots` — lister les snapshots

Les erreurs utilisent les enveloppes AIP-193 (`{error:{code,message,status}}`).
Spécification complète : `openapi.yaml`.

## Vérification

```powershell
go build ./...
go test ./... -count=1
cd console; npm run build
```

Portes E2E et accessibilité de la console (Playwright démarre Vite ; l'API doit
être joignable via `LUMEN_API`, par défaut `http://127.0.0.1:18080`) :

```powershell
cd console
npx playwright install chromium   # une fois
npm run test:e2e                  # UI, API et vérifications axe
```

Évaluation de pertinence en direct (nDCG@10 / recall@100 par EN/FR/JA ×
bm25/vecteur/hybride, avec porte de régression sur `eval/baseline.json`) :

```powershell
go run ./eval --base http://127.0.0.1:19080
go run ./eval --base http://127.0.0.1:19080 --update-baseline   # rafraîchir
```

## Docker

```powershell
docker compose up --build -d
# console/API :  http://127.0.0.1:8080   (modifiable via LUMEN_PORT)
# MinIO :        :9000  (console :9001)  Prometheus : :9090  Grafana : :3000
# OTel OTLP :    :4317 (gRPC) / :4318 (HTTP)
.\scripts\seed.ps1 -Base http://127.0.0.1:8080 -Index wikipedia
```

Le coordinateur exécute cinq nœuds de données virtuels avec métadonnées Raft,
réplique les shards et expose les snapshots dans le bucket `lumen-snapshots`.
Prometheus collecte le coordinateur et la passerelle ; Grafana est provisionné
avec le tableau de bord « Lumen overview ».

## Analyseurs

- EN : stemmer Porter2
- FR : élision + suppression des accents + stemmer français
- JA : dictionnaire IPADIC Viterbi + bigramme + lectures + romaji

## Console

React 19 + TS + Vite 6 + @material/web 2.3. i18n EN/FR/JA persistant dans
`localStorage` (`lumen.locale`).

## Documentation

- `docs/design.md` — architecture (Mermaid), section japonaise, bogues corrigés
- `BENCHMARKS.md` — pertinence mesurée et micro-benchmarks
- `README.md` (anglais) — arborescence complète
- `README.ja.md` — guide japonais

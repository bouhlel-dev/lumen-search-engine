#!/bin/sh
# Seed the Wikipedia demo index. Usage: ./scripts/seed.sh [base-url] [index]
set -eu
BASE="${1:-http://127.0.0.1:8080}"
INDEX="${2:-wikipedia}"
DIR="$(cd "$(dirname "$0")" && pwd)"

curl -fsS -X POST "$BASE/v1/indexes" -H 'Content-Type: application/json' -d '{
  "name": "'"$INDEX"'",
  "shard_count": 3,
  "replica_count": 1,
  "schema": {
    "default_lang": "en",
    "vector_dim": 8,
    "vector_metric": "cosine",
    "fields": [
      {"name":"title","type":"text","analyzer":"auto","boost":3},
      {"name":"body","type":"text","analyzer":"auto"},
      {"name":"url","type":"keyword"},
      {"name":"lang","type":"keyword","facetable":true,"sortable":true},
      {"name":"category","type":"keyword","facetable":true,"sortable":true},
      {"name":"timestamp","type":"date","sortable":true},
      {"name":"popularity","type":"float","sortable":true}
    ]
  }
}' >/dev/null 2>&1 || echo "index $INDEX already exists"

curl -fsS -X POST "$BASE/v1/indexes/$INDEX/documents:bulk" \
  -H 'Content-Type: application/x-ndjson' \
  --data-binary "@$DIR/demo-docs.ndjson"
echo
curl -fsS "$BASE/v1/indexes/$INDEX/documents:search?q=distributed&size=3&facets=category,lang&highlight=true"
echo

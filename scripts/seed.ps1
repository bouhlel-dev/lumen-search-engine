param(
  [string]$Base = "http://127.0.0.1:8080",
  [string]$Index = "wikipedia"
)

$ErrorActionPreference = "Stop"
$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$docsPath = Join-Path $scriptDir "demo-docs.ndjson"

$schema = '{"fields":[{"name":"title","type":"text","analyzer":"auto","boost":3},{"name":"body","type":"text","analyzer":"auto"},{"name":"url","type":"keyword"},{"name":"lang","type":"keyword","facetable":true,"sortable":true},{"name":"category","type":"keyword","facetable":true,"sortable":true},{"name":"timestamp","type":"date","sortable":true},{"name":"popularity","type":"float","sortable":true}],"default_lang":"en","vector_dim":8,"vector_metric":"cosine"}'
$indexBody = '{"name":"' + $Index + '","shard_count":3,"replica_count":1,"schema":' + $schema + '}'

try {
  Invoke-RestMethod -Uri "$Base/v1/indexes" -Method Post -ContentType "application/json" -Body $indexBody | Out-Null
  Write-Host "created index $Index"
} catch {
  Write-Host "index $Index already exists or create failed: $($_.Exception.Message)"
}

$bytes = [IO.File]::ReadAllBytes($docsPath)
Invoke-RestMethod -Uri "$Base/v1/indexes/$Index/documents:bulk" -Method Post -ContentType "application/x-ndjson; charset=utf-8" -Body $bytes | Out-Null

$r = Invoke-RestMethod -Uri "$Base/v1/indexes/$Index/documents:search?q=distributed&size=3&facets=category,lang&highlight=true" -Method Get
Write-Host ("seeded: hits={0} total={1} facets={2}" -f $r.result.hits.Count, $r.result.stats.total, $r.result.facets.Count)

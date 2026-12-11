// Typed client for the Lumen AIP-style REST API.

export interface Field {
  name: string;
  type: string;
  analyzer?: string;
  lang?: string;
  boost?: number;
  stored?: boolean;
  indexed?: boolean;
  doc_values?: boolean;
  facetable?: boolean;
  sortable?: boolean;
}

export interface Schema {
  fields: Field[];
  default_lang: string;
  dynamic?: boolean;
  vector_dim?: number;
  vector_metric?: string;
}

export interface IndexConfig {
  name: string;
  shard_count: number;
  replica_count: number;
  schema: Schema;
  aliases?: string[];
  tenant?: string;
  create_time?: number;
  version?: number;
}

export interface IndexMeta extends IndexConfig {
  created_at?: number;
}

export interface NodeInfo {
  id: string;
  address: string;
  data_dir: string;
  role: string;
  healthy: boolean;
}

export interface ShardAssignment {
  index: string;
  shard_id: number;
  nodes: string[];
}

export interface ClusterState {
  indexes: Record<string, IndexMeta>;
  assignments: Record<string, ShardAssignment[]>;
  nodes: Record<string, NodeInfo>;
  checkpoints?: Record<string, number>;
}

export interface Explanation {
  value: number;
  description: string;
  details?: Explanation[];
}

export interface Hit {
  id: string;
  score: number;
  source?: Record<string, unknown>;
  highlight?: Record<string, string>;
  explanation?: Explanation;
  lang?: string;
}

export interface FacetBucket {
  key: string;
  count: number;
  selected?: boolean;
}

export interface Facet {
  field: string;
  buckets: FacetBucket[];
  stats?: { min: number; max: number; avg: number; sum: number; count: number };
}

export interface SearchStats {
  total: number;
  max_score: number;
  took_ms: number;
  _shards: { total: number; successful: number; failed: number; failures?: string[] };
}

export interface SearchResponse {
  hits: Hit[];
  facets?: Facet[];
  stats: SearchStats;
  suggestions?: { text: string; score: number; kind?: string }[];
  mode?: string;
}

export interface HealthResponse {
  status: string;
  version: string;
  node_count: number;
  index_count: number;
}

export interface StatsResponse {
  state: ClusterState;
}

export class ApiError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
    this.name = "ApiError";
  }
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const response = await fetch(path, {
    ...init,
    headers: {
      Accept: "application/json",
      ...(init?.body ? { "Content-Type": "application/json" } : {}),
      ...(init?.headers ?? {}),
    },
  });
  const text = await response.text();
  let body: unknown = null;
  if (text) {
    try {
      body = JSON.parse(text);
    } catch {
      body = text;
    }
  }
  if (!response.ok) {
    const envelope = body as { error?: { message?: string } } | null;
    throw new ApiError(response.status, envelope?.error?.message ?? response.statusText);
  }
  return body as T;
}

export async function listIndexes(): Promise<IndexConfig[]> {
  const response = await request<{ indexes: IndexConfig[] }>("/v1/indexes");
  return response.indexes ?? [];
}

export async function createIndex(config: IndexConfig): Promise<IndexConfig> {
  const response = await request<{ index: IndexConfig }>("/v1/indexes", {
    method: "POST",
    body: JSON.stringify(config),
  });
  return response.index;
}

export async function deleteIndex(name: string): Promise<void> {
  await request<{ deleted: boolean }>(`/v1/indexes/${encodeURIComponent(name)}`, { method: "DELETE" });
}

export interface SearchOptions {
  index: string;
  query: string;
  size?: number;
  mode?: string;
  facets?: string[];
  highlight?: boolean;
  explain?: boolean;
  lang?: string;
}

export async function search(options: SearchOptions): Promise<SearchResponse> {
  const body = {
    query: options.query,
    size: options.size ?? 10,
    mode: options.mode || "bm25",
    facets: options.facets ?? [],
    highlight: options.highlight ?? false,
    explain: options.explain ?? false,
    ...(options.lang && options.lang !== "auto" ? { lang: options.lang } : {}),
  };
  const response = await request<{ result: SearchResponse }>(
    `/v1/indexes/${encodeURIComponent(options.index)}/documents:search`,
    { method: "POST", body: JSON.stringify(body) },
  );
  return response.result;
}

export async function autocomplete(index: string, prefix: string, limit = 6, signal?: AbortSignal): Promise<string[]> {
  const params = new URLSearchParams({ prefix, limit: String(limit) });
  const response = await request<{ suggestions: { text: string }[] }>(
    `/v1/indexes/${encodeURIComponent(index)}/autocomplete?${params.toString()}`,
    { signal },
  );
  return (response.suggestions ?? []).map((suggestion) => suggestion.text);
}

export async function stats(): Promise<ClusterState> {
  const response = await request<StatsResponse>("/v1/stats");
  return response.state;
}

export async function health(): Promise<HealthResponse> {
  return request<HealthResponse>("/v1/health");
}

export function demoFields(): Field[] {
  return [
    { name: "title", type: "text", analyzer: "auto", boost: 3 },
    { name: "body", type: "text", analyzer: "auto" },
    { name: "url", type: "keyword" },
    { name: "lang", type: "keyword", facetable: true, sortable: true },
    { name: "category", type: "keyword", facetable: true, sortable: true },
    { name: "timestamp", type: "date", sortable: true },
    { name: "popularity", type: "float", sortable: true },
    { name: "embedding", type: "vector" },
  ];
}

export function basicFields(): Field[] {
  return [
    { name: "title", type: "text", analyzer: "auto", boost: 3 },
    { name: "body", type: "text", analyzer: "auto" },
    { name: "lang", type: "keyword", facetable: true, sortable: true },
    { name: "category", type: "keyword", facetable: true, sortable: true },
  ];
}

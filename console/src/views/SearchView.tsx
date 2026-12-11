import { useEffect, useState, type FormEvent } from "react";
import { autocomplete, search, type Hit, type IndexConfig, type SearchResponse } from "../api";
import { useI18n } from "../i18n";
import { Select, TextField, Toggle } from "../components";

interface Filter {
  field: string;
  value: string;
}

interface Props {
  indexes: IndexConfig[];
  activeIndex: string;
  onActiveIndexChange: (name: string) => void;
  loading: boolean;
}

function asText(value: unknown): string {
  if (typeof value === "string") return value;
  if (typeof value === "number" || typeof value === "boolean") return String(value);
  if (value == null) return "";
  return JSON.stringify(value);
}

function parseFacets(input: string): string[] {
  return input
    .split(",")
    .map((value) => value.trim())
    .filter(Boolean);
}

function hitTitle(hit: Hit): string {
  return asText(hit.source?.title) || hit.id;
}

function avatarFor(lang: string): string {
  switch (lang) {
    case "fr":
      return "FR";
    case "ja":
      return "JA";
    default:
      return "EN";
  }
}

function hostOf(url: string): string {
  try {
    return new URL(url).host;
  } catch {
    return "";
  }
}

export default function SearchView({ indexes, activeIndex, onActiveIndexChange, loading }: Props) {
  const { t } = useI18n();
  const [query, setQuery] = useState("");
  const [size, setSize] = useState("10");
  const [mode, setMode] = useState("bm25");
  const [facetInput, setFacetInput] = useState("");
  const [highlight, setHighlight] = useState(true);
  const [explain, setExplain] = useState(false);
  const [lang, setLang] = useState("auto");
  const [filters, setFilters] = useState<Filter[]>([]);
  const [suggestions, setSuggestions] = useState<string[]>([]);
  const [result, setResult] = useState<SearchResponse | null>(null);
  const [searching, setSearching] = useState(false);
  const [error, setError] = useState("");
  const [searched, setSearched] = useState(false);

  const index = activeIndex || indexes[0]?.name || "";

  useEffect(() => {
    if (!activeIndex && indexes[0]) onActiveIndexChange(indexes[0].name);
  }, [activeIndex, indexes, onActiveIndexChange]);

  // Debounced autocomplete against the selected index.
  useEffect(() => {
    const prefix = query.trim();
    if (!index || prefix.length < 2 || prefix.includes(":")) {
      setSuggestions([]);
      return;
    }
    const controller = new AbortController();
    const timer = window.setTimeout(() => {
      autocomplete(index, prefix, 6, controller.signal)
        .then((items) => setSuggestions(items.filter((item) => item.toLowerCase() !== prefix.toLowerCase())))
        .catch((err) => {
          if ((err as Error).name !== "AbortError") setSuggestions([]);
        });
    }, 220);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [index, query]);

  async function runSearch(nextFilters: Filter[] = filters) {
    if (!index) return;
    setSearching(true);
    setError("");
    try {
      const parts = [query.trim()];
      for (const filter of nextFilters) {
        const escaped = filter.value.replace(/\\/g, "\\\\").replace(/"/g, '\\"');
        parts.push(`${filter.field}:"${escaped}"`);
      }
      const effectiveQuery = parts.filter(Boolean).join(" ");
      const response = await search({
        index,
        query: effectiveQuery,
        size: Math.max(1, Math.min(100, Number(size) || 10)),
        mode,
        facets: parseFacets(facetInput),
        highlight,
        explain,
        lang,
      });
      setResult(response);
      setSearched(true);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
      setResult(null);
    } finally {
      setSearching(false);
    }
  }

  function onSubmit(event: FormEvent) {
    event.preventDefault();
    void runSearch();
  }

  function toggleFilter(field: string, value: string) {
    const exists = filters.some((filter) => filter.field === field && filter.value === value);
    const next = exists
      ? filters.filter((filter) => !(filter.field === field && filter.value === value))
      : [...filters, { field, value }];
    setFilters(next);
    if (searched) void runSearch(next);
  }

  const facets = result?.facets ?? [];
  const hasApproxTotal = result != null && mode === "bm25" && filters.length === 0;

  return (
    <section className="page search-page">
      <h1 className="sr-only">{t("search.title")}</h1>

      {indexes.length === 0 && !loading && <div className="info-banner">{t("search.emptyIndex")}</div>}
      {error && <div className="error-banner">{error}</div>}

      <form className="search-shell" onSubmit={onSubmit}>
        <div className="search-main">
          <TextField
            className="search-field"
            label={t("search.query")}
            placeholder={t("search.placeholder")}
            value={query}
            onValue={setQuery}
            leadingIcon="search"
          />
          <md-filled-button
            className="search-submit"
            type="button"
            disabled={searching || !index}
            onClick={() => void runSearch()}
          >
            {searching ? (
              <md-circular-progress indeterminate aria-label={t("common.loading")} style={{ width: 18, height: 18 }} />
            ) : (
              <>
                <md-icon slot="icon">search</md-icon>
                {t("search.submit")}
              </>
            )}
          </md-filled-button>
        </div>

        {suggestions.length > 0 && (
          <div className="suggestions" aria-label={t("search.suggestions")}>
            {suggestions.map((suggestion) => (
              <md-suggestion-chip key={suggestion} onClick={() => setQuery(suggestion)}>
                <md-icon slot="icon">north_west</md-icon>
                {suggestion}
              </md-suggestion-chip>
            ))}
          </div>
        )}

        <div className="option-grid">
          <Select
            label={t("search.index")}
            value={index}
            options={
              indexes.length === 0
                ? [{ value: "", label: "—" }]
                : indexes.map((item) => ({ value: item.name, label: item.name }))
            }
            onChange={(value) => {
              onActiveIndexChange(value);
              setResult(null);
              setSearched(false);
              setFilters([]);
            }}
          />
          <Select
            label={t("search.mode")}
            value={mode}
            options={[
              { value: "bm25", label: t("mode.bm25") },
              { value: "vector", label: t("mode.vector") },
              { value: "hybrid", label: t("mode.hybrid") },
            ]}
            onChange={setMode}
          />
          <Select
            label={t("search.lang")}
            value={lang}
            options={[
              { value: "auto", label: t("search.allLangs") },
              { value: "en", label: "English" },
              { value: "fr", label: "Français" },
              { value: "ja", label: "日本語" },
            ]}
            onChange={setLang}
          />
          <TextField
            label={t("search.size")}
            type="number"
            min={1}
            max={100}
            value={size}
            onValue={setSize}
          />
          <TextField
            label={t("search.facets")}
            placeholder={t("search.facetsPlaceholder")}
            value={facetInput}
            onValue={setFacetInput}
            supportingText={t("search.facetsPlaceholder")}
          />
          <div className="toggle-group">
            <Toggle label={t("search.highlight")} selected={highlight} onChange={setHighlight} />
            <Toggle label={t("search.explain")} selected={explain} onChange={setExplain} />
          </div>
        </div>

        {filters.length > 0 && (
          <div className="filters">
            <span className="filters-label">{t("search.filters")}</span>
            {filters.map((filter) => (
              <md-filter-chip
                key={`${filter.field}:${filter.value}`}
                selected
                onClick={() => toggleFilter(filter.field, filter.value)}
              >
                <md-icon slot="icon">close</md-icon>
                {filter.field}: {filter.value}
              </md-filter-chip>
            ))}
            <md-text-button
              type="button"
              onClick={() => {
                setFilters([]);
                if (searched) void runSearch([]);
              }}
            >
              {t("search.clearFilters")}
            </md-text-button>
          </div>
        )}
      </form>

      <div className="results-layout">
        <div className="results-column">
          <div className="results-head">
            <div>
              <h2 className="section-title">
                {result ? t("search.about", { count: String(result.stats.total) }) : t("search.results")}
              </h2>
              {hasApproxTotal && <p className="results-note">{t("search.showingApprox")}</p>}
            </div>
            {result && (
              <div className="results-meta">
                <span>{result.stats.took_ms} ms</span>
                <span className="mode-chip">{result.mode || mode}</span>
                <span className="shard-chip">
                  {result.stats._shards.successful}/{result.stats._shards.total} shards
                </span>
              </div>
            )}
          </div>

          {searching && (
            <div className="center">
              <md-circular-progress indeterminate aria-label={t("common.loading")} />
            </div>
          )}

          {!searching && !result && (
            <div className="empty-state">
              <div className="empty-icon">
                <md-icon>manage_search</md-icon>
              </div>
              <h3>{t("search.noResults")}</h3>
              <p>{t("search.noResultsHint")}</p>
            </div>
          )}

          {!searching && result && result.hits.length === 0 && (
            <div className="empty-state">
              <div className="empty-icon">
                <md-icon>search_off</md-icon>
              </div>
              <h3>{t("search.noResults")}</h3>
            </div>
          )}

          {!searching &&
            result?.hits.map((hit) => {
              const snippet = hit.highlight?.body;
              const titleHtml = hit.highlight?.title;
              const category = asText(hit.source?.category);
              const url = asText(hit.source?.url);
              const hitLang = hit.lang || lang || "en";
              const host = hostOf(url);
              return (
                <article className="hit" key={hit.id}>
                  <div className="hit-top">
                    <div className="hit-source">
                      <span className="hit-favicon">{avatarFor(hitLang)}</span>
                      <span className="hit-breadcrumb">
                        {host || hit.id}
                        {category && (
                          <>
                            <span className="crumb-sep">›</span>
                            {category}
                          </>
                        )}
                      </span>
                    </div>
                    <span className="score-chip" title={t("search.score")}>
                      {hit.score.toFixed(3)}
                    </span>
                  </div>

                  {url && titleHtml ? (
                    <a
                      className="hit-title"
                      href={url}
                      target="_blank"
                      rel="noreferrer noopener"
                      dangerouslySetInnerHTML={{ __html: titleHtml }}
                    />
                  ) : url ? (
                    <a className="hit-title" href={url} target="_blank" rel="noreferrer noopener">
                      {hitTitle(hit)}
                    </a>
                  ) : (
                    <h3 className="hit-title">{hitTitle(hit)}</h3>
                  )}

                  {snippet ? (
                    <p className="snippet" dangerouslySetInnerHTML={{ __html: snippet }} />
                  ) : (
                    asText(hit.source?.body) && <p className="snippet">{asText(hit.source?.body).slice(0, 240)}</p>
                  )}

                  <div className="hit-footer">
                    <span className="badge">{hit.lang?.toUpperCase() || hitLang.toUpperCase()}</span>
                    <span className="mono">{hit.id}</span>
                    {url && (
                      <a className="hit-link" href={url} target="_blank" rel="noreferrer noopener">
                        {t("search.open")}
                        <md-icon>open_in_new</md-icon>
                      </a>
                    )}
                  </div>

                  {hit.explanation && (
                    <details className="explain">
                      <summary>{t("explain.show")}</summary>
                      <pre>{JSON.stringify(hit.explanation, null, 2)}</pre>
                    </details>
                  )}
                </article>
              );
            })}
        </div>

        <aside className="card facets-card">
          <div className="facets-head">
            <md-icon>tune</md-icon>
            <h3>{t("search.filtersTitle")}</h3>
          </div>
          {facets.length === 0 && <p className="muted">{t("search.facetsEmpty")}</p>}
          {facets.map((facet) => (
            <div className="facet-group" key={facet.field}>
              <h4>{facet.field}</h4>
              <div className="facet-chips">
                {facet.buckets.map((bucket) => {
                  const active = filters.some(
                    (filter) => filter.field === facet.field && filter.value === bucket.key,
                  );
                  return (
                    <md-filter-chip
                      key={bucket.key}
                      selected={active}
                      onClick={() => toggleFilter(facet.field, bucket.key)}
                    >
                      <md-icon slot="icon">{active ? "check" : "add"}</md-icon>
                      {bucket.key} · {bucket.count}
                    </md-filter-chip>
                  );
                })}
              </div>
            </div>
          ))}
        </aside>
      </div>
    </section>
  );
}

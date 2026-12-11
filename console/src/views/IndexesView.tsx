import { useState } from "react";
import { basicFields, createIndex, deleteIndex, demoFields, type IndexConfig, type Schema } from "../api";
import { useI18n } from "../i18n";
import { Select, TextField } from "../components";

interface Props {
  indexes: IndexConfig[];
  loading: boolean;
  onChanged: () => Promise<void>;
  onOpenSearch: (name: string) => void;
}

export default function IndexesView({ indexes, loading, onChanged, onOpenSearch }: Props) {
  const { t, locale } = useI18n();
  const [name, setName] = useState("");
  const [shards, setShards] = useState("3");
  const [replicas, setReplicas] = useState("1");
  const [preset, setPreset] = useState("demo");
  const [customSchema, setCustomSchema] = useState("");
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [showCreate, setShowCreate] = useState(false);

  function buildSchema(): Schema {
    if (preset === "demo") {
      return { fields: demoFields(), default_lang: "en", vector_dim: 384, vector_metric: "cosine" };
    }
    if (preset === "basic") {
      return { fields: basicFields(), default_lang: "en", vector_metric: "cosine" };
    }
    const parsed = JSON.parse(customSchema) as Schema;
    if (!parsed.fields || !Array.isArray(parsed.fields)) {
      throw new Error("schema.fields must be an array");
    }
    if (!parsed.default_lang) parsed.default_lang = "en";
    return parsed;
  }

  async function create() {
    setError("");
    setNotice("");
    if (!name.trim()) {
      setError(t("indexes.nameRequired"));
      return;
    }
    setBusy("create");
    try {
      const schema = buildSchema();
      await createIndex({
        name: name.trim(),
        shard_count: Math.max(1, Math.min(64, Number(shards) || 1)),
        replica_count: Math.max(0, Math.min(16, Number(replicas) || 0)),
        schema,
      });
      setNotice(t("indexes.createdOk", { name: name.trim() }));
      setName("");
      setShowCreate(false);
      await onChanged();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy("");
    }
  }

  async function onDelete(indexName: string) {
    if (!window.confirm(t("indexes.deleteConfirm", { name: indexName }))) return;
    setError("");
    setNotice("");
    setBusy(indexName);
    try {
      await deleteIndex(indexName);
      setNotice(t("indexes.deletedOk", { name: indexName }));
      await onChanged();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy("");
    }
  }

  const totalShards = indexes.reduce((sum, index) => sum + (index.shard_count || 0), 0);
  const totalReplicas = indexes.reduce(
    (sum, index) => sum + (index.shard_count || 0) * (index.replica_count || 0),
    0,
  );

  return (
    <section className="page">
      <div className="page-head">
        <div>
          <span className="eyebrow">{t("indexes.eyebrow")}</span>
          <h1 className="page-title">{t("indexes.title")}</h1>
          <p className="page-subtitle">{t("indexes.subtitle")}</p>
        </div>
        <md-filled-button type="button" onClick={() => setShowCreate((open) => !open)}>
          <md-icon slot="icon">{showCreate ? "close" : "add"}</md-icon>
          {showCreate ? t("indexes.cancel") : t("indexes.create")}
        </md-filled-button>
      </div>

      {error && <div className="error-banner">{error}</div>}
      {notice && <div className="info-banner">{notice}</div>}

      <div className="stats-row">
        <div className="stat-card">
          <span className="stat-label">{t("indexes.total")}</span>
          <span className="stat-value">{indexes.length}</span>
        </div>
        <div className="stat-card">
          <span className="stat-label">{t("indexes.totalShards")}</span>
          <span className="stat-value">{totalShards}</span>
        </div>
        <div className="stat-card">
          <span className="stat-label">{t("indexes.totalReplicas")}</span>
          <span className="stat-value">{totalReplicas}</span>
        </div>
      </div>

      {showCreate && (
        <div className="card create-card">
          <div className="card-heading">
            <div>
              <h2>{t("indexes.create")}</h2>
              <p>{t("indexes.createHint")}</p>
            </div>
          </div>
          <div className="form-grid">
            <TextField
              label={t("indexes.name")}
              placeholder="wikipedia-en"
              value={name}
              onValue={setName}
            />
            <TextField
              label={t("indexes.shards")}
              type="number"
              min={1}
              max={64}
              value={shards}
              onValue={setShards}
            />
            <TextField
              label={t("indexes.replicas")}
              type="number"
              min={0}
              max={16}
              value={replicas}
              onValue={setReplicas}
            />
            <Select
              label={t("indexes.preset")}
              value={preset}
              options={[
                { value: "demo", label: t("indexes.presetDemo") },
                { value: "basic", label: t("indexes.presetEmpty") },
                { value: "custom", label: t("indexes.customSchema") },
              ]}
              onChange={setPreset}
            />
          </div>
          {preset === "custom" && (
            <label className="code-field">
              <span className="field-label">{t("indexes.schemaJson")}</span>
              <textarea
                className="code-input"
                rows={8}
                value={customSchema}
                onChange={(event) => setCustomSchema(event.target.value)}
                placeholder='{"fields":[{"name":"title","type":"text"}],"default_lang":"en"}'
              />
            </label>
          )}
          <div className="form-actions">
            <md-filled-button type="button" disabled={busy === "create"} onClick={() => void create()}>
              {busy === "create" ? (
                <md-circular-progress indeterminate aria-label={t("common.loading")} style={{ width: 16, height: 16 }} />
              ) : (
                <>
                  <md-icon slot="icon">add</md-icon>
                  {t("indexes.create")}
                </>
              )}
            </md-filled-button>
            <md-text-button type="button" onClick={() => setShowCreate(false)}>
              {t("indexes.cancel")}
            </md-text-button>
          </div>
        </div>
      )}

      {loading && indexes.length === 0 && (
        <div className="center">
          <md-circular-progress indeterminate aria-label={t("common.loading")} />
        </div>
      )}

      {!loading && indexes.length === 0 && (
        <div className="empty-state">
          <div className="empty-icon">
            <md-icon>database</md-icon>
          </div>
          <h2>{t("indexes.empty")}</h2>
        </div>
      )}

      <div className="index-grid">
        {indexes.map((index) => (
          <md-outlined-card className="index-card" key={index.name}>
            <div className="index-card-head">
              <div className="index-avatar">{index.name.charAt(0).toUpperCase()}</div>
              <div className="index-card-title">
                <h2>{index.name}</h2>
                <span className="muted">
                  {index.schema?.fields?.length ?? 0} {t("indexes.fields")}
                </span>
              </div>
              <md-icon-button
                type="button"
                aria-label={t("indexes.delete")}
                disabled={busy === index.name}
                onClick={() => void onDelete(index.name)}
              >
                <md-icon>delete</md-icon>
              </md-icon-button>
            </div>

            <div className="index-meta-grid">
              <div>
                <span className="meta-label">{t("indexes.shards")}</span>
                <span className="meta-value">{index.shard_count}</span>
              </div>
              <div>
                <span className="meta-label">{t("indexes.replicas")}</span>
                <span className="meta-value">{index.replica_count}</span>
              </div>
              <div>
                <span className="meta-label">{t("cluster.version")}</span>
                <span className="meta-value">{index.version ?? 1}</span>
              </div>
            </div>

            {index.create_time ? (
              <p className="muted index-created">
                {t("indexes.created")}: {new Date(index.create_time * 1000).toLocaleString(locale)}
              </p>
            ) : null}

            <div className="index-actions">
              <md-filled-tonal-button type="button" onClick={() => onOpenSearch(index.name)}>
                <md-icon slot="icon">search</md-icon>
                {t("indexes.openSearch")}
              </md-filled-tonal-button>
            </div>
          </md-outlined-card>
        ))}
      </div>
    </section>
  );
}

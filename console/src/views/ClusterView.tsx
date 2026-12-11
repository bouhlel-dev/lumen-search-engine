import { useCallback, useEffect, useState } from "react";
import { health, stats, type ClusterState, type HealthResponse } from "../api";
import { useI18n } from "../i18n";

export default function ClusterView() {
  const { t } = useI18n();
  const [state, setState] = useState<ClusterState | null>(null);
  const [status, setStatus] = useState<HealthResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const [nextState, nextStatus] = await Promise.all([stats(), health()]);
      setState(nextState);
      setStatus(nextStatus);
      setError("");
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
    const timer = window.setInterval(() => void load(), 10_000);
    return () => window.clearInterval(timer);
  }, [load]);

  const nodes = state ? Object.values(state.nodes).sort((a, b) => a.id.localeCompare(b.id)) : [];
  const assignments = state ? Object.entries(state.assignments).sort(([a], [b]) => a.localeCompare(b)) : [];
  const healthy = status?.status === "ok";
  const healthyNodes = nodes.filter((node) => node.healthy).length;
  const shards = assignments.reduce((sum, [, list]) => sum + list.length, 0);
  const indexCount = state ? Object.keys(state.indexes).length : 0;

  return (
    <section className="page">
      <div className="page-head">
        <div>
          <span className="eyebrow">{t("cluster.eyebrow")}</span>
          <h1 className="page-title">{t("cluster.title")}</h1>
          <p className="page-subtitle">{t("cluster.subtitle")}</p>
        </div>
        <md-filled-tonal-button type="button" onClick={() => void load()} disabled={loading}>
          <md-icon slot="icon">refresh</md-icon>
          {t("cluster.refresh")}
        </md-filled-tonal-button>
      </div>

      {error && <div className="error-banner">{error}</div>}
      {loading && <md-linear-progress indeterminate className="top-progress" />}

      <div className="stats-row">
        <div className="stat-card">
          <span className="stat-label">{t("cluster.nodes")}</span>
          <span className="stat-value">{nodes.length}</span>
          <span className="stat-hint">
            {healthyNodes} {t("cluster.healthyNodes")}
          </span>
        </div>
        <div className="stat-card">
          <span className="stat-label">{t("cluster.indexes")}</span>
          <span className="stat-value">{indexCount}</span>
        </div>
        <div className="stat-card">
          <span className="stat-label">{t("cluster.totalShards")}</span>
          <span className="stat-value">{shards}</span>
        </div>
        <div className="stat-card">
          <span className="stat-label">{t("cluster.version")}</span>
          <span className="stat-value">{status ? `v${status.version}` : "—"}</span>
          <span className="stat-hint">{healthy ? t("cluster.healthy") : t("cluster.degraded")}</span>
        </div>
      </div>

      <div className="card">
        <div className="card-heading">
          <div>
            <h2>{t("cluster.nodes")}</h2>
            <p>{t("cluster.summary")}</p>
          </div>
          <span className={`status-pill ${healthy ? "ok" : "warn"}`}>
            <span className="status-dot" aria-hidden="true" />
            {healthy ? t("cluster.healthy") : t("cluster.degraded")}
          </span>
        </div>
        {nodes.length === 0 ? (
          <p className="muted">{t("cluster.noIndexes")}</p>
        ) : (
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th>{t("cluster.node")}</th>
                  <th>{t("cluster.address")}</th>
                  <th>{t("cluster.role")}</th>
                  <th>{t("cluster.state")}</th>
                  <th>{t("cluster.checkpoint")}</th>
                </tr>
              </thead>
              <tbody>
                {nodes.map((node) => (
                  <tr key={node.id}>
                    <td className="mono">{node.id}</td>
                    <td className="mono">{node.address}</td>
                    <td>{node.role}</td>
                    <td>
                      <span className={`badge ${node.healthy ? "ok" : "warn"}`}>
                        {node.healthy ? t("cluster.online") : t("cluster.offline")}
                      </span>
                    </td>
                    <td className="mono">{state?.checkpoints?.[node.id] ?? 0}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>

      <div className="card">
        <div className="card-heading">
          <div>
            <h2>{t("cluster.assignments")}</h2>
          </div>
        </div>
        {assignments.length === 0 ? (
          <p className="muted">{t("cluster.noIndexes")}</p>
        ) : (
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th>{t("cluster.index")}</th>
                  <th>{t("cluster.shard")}</th>
                  <th>{t("cluster.holders")}</th>
                </tr>
              </thead>
              <tbody>
                {assignments.flatMap(([indexName, list]) =>
                  [...list]
                    .sort((a, b) => a.shard_id - b.shard_id)
                    .map((shard) => (
                      <tr key={`${indexName}-${shard.shard_id}`}>
                        <td>{indexName}</td>
                        <td className="mono">{shard.shard_id}</td>
                        <td>
                          <div className="chips">
                            {shard.nodes.map((node, position) => (
                              <span key={node} className={`badge ${position === 0 ? "ok" : ""}`}>
                                {node}
                                {position === 0 ? ` · ${t("cluster.primary")}` : ` · ${t("cluster.replica")}`}
                              </span>
                            ))}
                          </div>
                        </td>
                      </tr>
                    )),
                )}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </section>
  );
}

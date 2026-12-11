import { useCallback, useEffect, useRef, useState } from "react";
import { health as fetchHealth, listIndexes, type HealthResponse, type IndexConfig } from "./api";
import { I18nProvider, localeNames, useI18n, type Locale } from "./i18n";
import { Select } from "./components";
import SearchView from "./views/SearchView";
import IndexesView from "./views/IndexesView";
import ClusterView from "./views/ClusterView";

type View = "search" | "indexes" | "cluster";

const viewPaths: Record<View, string> = {
  search: "/",
  indexes: "/indexes",
  cluster: "/cluster",
};

function viewFromLocation(): View {
  const path = window.location.pathname;
  if (path.startsWith("/indexes")) return "indexes";
  if (path.startsWith("/cluster")) return "cluster";
  return "search";
}

function Shell() {
  const { t, locale, setLocale } = useI18n();
  const [view, setView] = useState<View>(viewFromLocation);
  const [indexes, setIndexes] = useState<IndexConfig[]>([]);
  const [activeIndex, setActiveIndex] = useState<string>("");
  const [loadError, setLoadError] = useState<string>("");
  const [loading, setLoading] = useState(true);
  const [health, setHealth] = useState<HealthResponse | null>(null);
  const tabsRef = useRef<HTMLElement & { activeTabIndex: number }>(null);

  const reload = useCallback(async () => {
    setLoading(true);
    try {
      const next = await listIndexes();
      setIndexes(next);
      setLoadError("");
      setActiveIndex((current) => {
        if (current && next.some((index) => index.name === current)) return current;
        return next[0]?.name ?? "";
      });
    } catch (error) {
      setLoadError(error instanceof Error ? error.message : String(error));
    } finally {
      setLoading(false);
    }
  }, []);

  const refreshHealth = useCallback(async () => {
    try {
      setHealth(await fetchHealth());
    } catch {
      setHealth(null);
    }
  }, []);

  useEffect(() => {
    void reload();
  }, [reload]);

  useEffect(() => {
    void refreshHealth();
    const timer = window.setInterval(() => void refreshHealth(), 15_000);
    return () => window.clearInterval(timer);
  }, [refreshHealth]);

  useEffect(() => {
    const onPop = () => setView(viewFromLocation());
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, []);

  const navigate = useCallback((next: View) => {
    setView((current) => {
      if (next !== current) window.history.pushState({}, "", viewPaths[next]);
      return next;
    });
  }, []);

  const navItems: { key: View; label: string; icon: string }[] = [
    { key: "search", label: t("nav.search"), icon: "search" },
    { key: "indexes", label: t("nav.indexes"), icon: "database" },
    { key: "cluster", label: t("nav.cluster"), icon: "lan" },
  ];
  const viewIndex = navItems.findIndex((item) => item.key === view);

  useEffect(() => {
    const el = tabsRef.current;
    if (el && el.activeTabIndex !== viewIndex) el.activeTabIndex = viewIndex;
  }, [viewIndex]);

  useEffect(() => {
    const el = tabsRef.current;
    if (!el) return;
    const handler = () => {
      const next = navItems[el.activeTabIndex]?.key;
      if (next) navigate(next);
    };
    el.addEventListener("change", handler);
    return () => el.removeEventListener("change", handler);
  }, [navigate, navItems]);

  const openSearch = useCallback(
    (name: string) => {
      setActiveIndex(name);
      navigate("search");
    },
    [navigate],
  );

  const index = activeIndex || (indexes[0]?.name ?? "");
  const healthy = health?.status === "ok";
  const statusLabel = !health ? t("app.checking") : healthy ? t("app.healthy") : t("app.degraded");

  return (
    <div className="app">
      <header className="app-bar">
        <div className="app-bar-inner">
          <a
            className="brand"
            href="/"
            onClick={(event) => {
              event.preventDefault();
              navigate("search");
            }}
          >
            <span className="brand-mark">
              <md-icon>search</md-icon>
            </span>
            <span className="brand-copy">
              <span className="brand-name">Lumen</span>
              <span className="brand-sub">{t("app.subtitle")}</span>
            </span>
          </a>

          <nav className="tabs" aria-label={t("nav.primary")}>
            <md-tabs ref={tabsRef as never} role="tablist" activeTabIndex={viewIndex}>
              {navItems.map((item) => (
                <md-primary-tab key={item.key} role="tab">
                  <md-icon slot="icon">{item.icon}</md-icon>
                  {item.label}
                </md-primary-tab>
              ))}
            </md-tabs>
          </nav>

          <div className="app-actions">
            <span className={`status-pill ${healthy ? "ok" : health ? "warn" : ""}`} title={statusLabel}>
              <span className="status-dot" aria-hidden="true" />
              {statusLabel}
            </span>
            <Select
              className="lang-select"
              label={t("language")}
              value={locale}
              options={(Object.keys(localeNames) as Locale[]).map((code) => ({
                value: code,
                label: localeNames[code],
              }))}
              onChange={(value) => setLocale(value as Locale)}
            />
          </div>
        </div>
      </header>

      <main className="main">
        {loadError && <div className="error-banner">{loadError}</div>}
        {view === "search" && (
          <SearchView
            indexes={indexes}
            activeIndex={index}
            onActiveIndexChange={setActiveIndex}
            loading={loading}
          />
        )}
        {view === "indexes" && (
          <IndexesView
            indexes={indexes}
            loading={loading}
            onChanged={reload}
            onOpenSearch={openSearch}
          />
        )}
        {view === "cluster" && <ClusterView />}
      </main>

      <footer className="app-footer">
        <span className="footer-brand">Lumen</span>
        <span>{t("app.footer")}</span>
        {health && <span className="footer-meta">v{health.version}</span>}
      </footer>
    </div>
  );
}

export default function App() {
  return (
    <I18nProvider>
      <Shell />
    </I18nProvider>
  );
}

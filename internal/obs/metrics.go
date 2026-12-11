// Package obs wires operational telemetry: Prometheus metrics and an optional
// OpenTelemetry trace exporter. It intentionally keeps the surface small so the
// same binary can run in tests, locally, and in the Docker cluster.
package obs

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics registers Lumen's Prometheus collectors on a dedicated registry.
type Metrics struct {
	registry *prometheus.Registry

	httpRequests *prometheus.CounterVec
	httpDuration *prometheus.HistogramVec
	docsIndexed  *prometheus.CounterVec
	searches     *prometheus.CounterVec
	searchTime   *prometheus.HistogramVec
}

// NewMetrics builds a registry with Lumen collectors registered.
func NewMetrics() *Metrics {
	reg := prometheus.NewRegistry()
	reg.MustRegister(prometheus.NewGoCollector())
	reg.MustRegister(prometheus.NewProcessCollector(prometheus.ProcessCollectorOpts{}))

	m := &Metrics{registry: reg}
	m.httpRequests = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "lumen_http_requests_total",
		Help: "REST requests by method, route and status code.",
	}, []string{"method", "route", "status"})
	m.httpDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "lumen_http_request_duration_seconds",
		Help:    "REST request latency by route.",
		Buckets: prometheus.DefBuckets,
	}, []string{"route"})
	m.docsIndexed = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "lumen_documents_indexed_total",
		Help: "Documents indexed by outcome.",
	}, []string{"outcome"})
	m.searches = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "lumen_searches_total",
		Help: "Searches by mode and outcome.",
	}, []string{"mode", "outcome"})
	m.searchTime = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "lumen_search_duration_seconds",
		Help:    "Search latency by mode.",
		Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5},
	}, []string{"mode"})

	reg.MustRegister(m.httpRequests, m.httpDuration, m.docsIndexed, m.searches, m.searchTime)
	return m
}

// Handler exposes the Prometheus scrape endpoint.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

// ObserveSearch records search count and latency.
func (m *Metrics) ObserveSearch(mode string, took time.Duration, err error) {
	if m == nil {
		return
	}
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	if mode == "" {
		mode = "bm25"
	}
	m.searches.WithLabelValues(mode, outcome).Inc()
	m.searchTime.WithLabelValues(mode).Observe(took.Seconds())
}

// ObserveIndex records one document index/delete result.
func (m *Metrics) ObserveIndex(err error) {
	if m == nil {
		return
	}
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	m.docsIndexed.WithLabelValues(outcome).Inc()
}

// Instrument wraps a handler with request counters and latency. The route label
// is derived from the URL so cardinality stays bounded (index names collapse to
// a single route).
func (m *Metrics) Instrument(next http.Handler) http.Handler {
	if m == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		route := routeLabel(r.URL.Path)
		status := strconv.Itoa(rec.status)
		m.httpRequests.WithLabelValues(r.Method, route, status).Inc()
		m.httpDuration.WithLabelValues(route).Observe(time.Since(start).Seconds())
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func routeLabel(path string) string {
	path = strings.Trim(path, "/")
	switch {
	case path == "" || path == "v1":
		return "/"
	case path == "metrics":
		return "/metrics"
	case path == "v1/health":
		return "/v1/health"
	case path == "v1/stats":
		return "/v1/stats"
	case path == "v1/indexes":
		return "/v1/indexes"
	case strings.HasPrefix(path, "v1/indexes/"):
		rest := strings.TrimPrefix(path, "v1/indexes/")
		parts := strings.Split(rest, "/")
		if len(parts) == 1 {
			return "/v1/indexes/{index}"
		}
		tail := strings.Join(parts[1:], "/")
		switch {
		case tail == "documents":
			return "/v1/indexes/{index}/documents"
		case strings.HasPrefix(tail, "documents:search"):
			return "/v1/indexes/{index}/documents:search"
		case strings.HasPrefix(tail, "documents:bulk"), strings.HasPrefix(tail, "documents/bulk"):
			return "/v1/indexes/{index}/documents:bulk"
		case strings.HasPrefix(tail, "documents/"):
			return "/v1/indexes/{index}/documents/{id}"
		case tail == "suggest":
			return "/v1/indexes/{index}/suggest"
		case tail == "autocomplete":
			return "/v1/indexes/{index}/autocomplete"
		}
	}
	return "/other"
}

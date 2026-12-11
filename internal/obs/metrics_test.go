package obs

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMetricsEndpoint(t *testing.T) {
	m := NewMetrics()
	m.ObserveIndex(nil)
	m.ObserveSearch("bm25", 1200*1000, nil)
	ts := httptest.NewServer(m.Instrument(m.Handler()))
	defer ts.Close()

	// First scrape initializes the request counter; the second includes it.
	if r, err := http.Get(ts.URL + "/metrics"); err == nil {
		r.Body.Close()
	}
	resp, err := http.Get(ts.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	for _, want := range []string{"lumen_http_requests_total", "lumen_searches_total", "lumen_documents_indexed_total"} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in metrics output", want)
		}
	}
}

func TestRouteLabel(t *testing.T) {
	cases := map[string]string{
		"/v1/health":                              "/v1/health",
		"/v1/indexes/wiki":                        "/v1/indexes/{index}",
		"/v1/indexes/wiki/documents":              "/v1/indexes/{index}/documents",
		"/v1/indexes/wiki/documents:search":       "/v1/indexes/{index}/documents:search",
		"/v1/indexes/wiki/documents:bulk":         "/v1/indexes/{index}/documents:bulk",
		"/v1/indexes/wiki/documents/abc":          "/v1/indexes/{index}/documents/{id}",
		"/v1/indexes/wiki/autocomplete":           "/v1/indexes/{index}/autocomplete",
	}
	for path, want := range cases {
		if got := routeLabel(path); got != want {
			t.Fatalf("routeLabel(%q)=%q want %q", path, got, want)
		}
	}
}

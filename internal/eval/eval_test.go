package eval

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type baselineEntry struct {
	NDCG10    float64 `json:"ndcg10"`
	Recall100 float64 `json:"recall100"`
}

type baselineMap map[string]map[string]baselineEntry

func loadBaseline(t *testing.T) baselineMap {
	t.Helper()
	path := filepath.Join("testdata", "baseline.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read baseline: %v", err)
	}
	var m baselineMap
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("parse baseline: %v", err)
	}
	return m
}

func TestRelevanceBaselineGate(t *testing.T) {
	baseline := loadBaseline(t)
	metrics, err := Run(t.TempDir())
	if err != nil {
		t.Fatalf("eval run: %v", err)
	}

	failed := false
	t.Logf("%-6s %-8s %-8s %-8s %-10s %-10s", "lang", "mode", "ndcg10", "recall100", "base_ndcg", "base_recall")
	for _, m := range metrics {
		langBase := baseline[m.Lang]
		modeBase := baselineEntry{NDCG10: 0.85, Recall100: 1.0}
		if langBase != nil {
			if be, ok := langBase[m.Mode]; ok {
				modeBase = be
			}
		}
		ok := m.NDCG10 >= modeBase.NDCG10 && m.Recall100 >= modeBase.Recall100
		if !ok {
			failed = true
		}
		t.Logf("%-6s %-8s %-8.4f %-8.4f %-10.4f %-10.4f %v", m.Lang, m.Mode, m.NDCG10, m.Recall100, modeBase.NDCG10, modeBase.Recall100, okStatus(ok))
	}
	if failed {
		t.Fail()
	}
}

func okStatus(ok bool) string {
	if ok {
		return "PASS"
	}
	return "FAIL"
}

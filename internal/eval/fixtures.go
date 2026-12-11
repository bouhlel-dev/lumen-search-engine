// Package eval runs the Lumen relevance harness: nDCG@10 and recall@100 per
// language (EN/FR/JA) and mode (bm25/vector/hybrid), gated against a baseline.
package eval

import (
	"math"
)

// Doc is one fixture document.
type Doc struct {
	ID       string
	Title    string
	Body     string
	Lang     string
	Category string
	Pop      float64
	Vector   []float32
}

// Query is one relevance judgment: a query text, an optional query vector, the
// language under test, the mode, and the set of relevant external doc ids.
type Query struct {
	ID        string
	Lang      string
	Mode      string // bm25 | vector | hybrid
	Text      string
	Vector    []float32
	Relevant  map[string]bool
}

// Docs is the multilingual fixture corpus. Each document carries a distinct
// 8-dim vector so that vector search self-similarity ranks the matching doc
// first (cosine 1.0 beats any cross-doc similarity).
var Docs = []Doc{
	{ID: "en-1", Title: "Distributed search with Lumen", Body: "Lumen is a distributed multilingual search engine with sharding, replication and BM25 ranking.", Lang: "en", Category: "engineering", Pop: 42.5, Vector: vec(0)},
	{ID: "en-2", Title: "Block-max WAND explained", Body: "WAND pruning skips documents that cannot enter the top-k results making retrieval fast.", Lang: "en", Category: "engineering", Pop: 31.0, Vector: vec(1)},
	{ID: "en-3", Title: "Tiered merges and tombstones", Body: "LSM tiered merges reclaim space and tombstones mark deleted documents.", Lang: "en", Category: "engineering", Pop: 20.0, Vector: vec(2)},
	{ID: "en-4", Title: "Japanese text analysis", Body: "Japanese tokenization uses Viterbi and IPADIC dictionary with bigram fallback.", Lang: "en", Category: "language", Pop: 15.0, Vector: vec(3)},

	{ID: "fr-1", Title: "Recherche distribuée", Body: "Lumen prend en charge le français avec élision, accents et racinisation.", Lang: "fr", Category: "ingénierie", Pop: 27.0, Vector: vec(4)},
	{ID: "fr-2", Title: "Analyse multilingue", Body: "Les analyseurs détectent la langue et appliquent la bonne tokenisation.", Lang: "fr", Category: "linguistique", Pop: 19.5, Vector: vec(5)},
	{ID: "fr-3", Title: "Fusion de segments", Body: "Les fusions nivelées récupèrent l'espace et les tombstones marquent les documents supprimés.", Lang: "fr", Category: "ingénierie", Pop: 12.0, Vector: vec(6)},
	{ID: "fr-4", Title: "Recherche vectorielle", Body: "La recherche vectorielle hybride utilise le RRF pour fusionner les résultats.", Lang: "fr", Category: "language", Pop: 9.0, Vector: vec(7)},

	{ID: "ja-1", Title: "Lumen の分散検索", Body: "Lumen はシャーディング、レプリケーション、BM25 ランキングを備えた分散多言語検索エンジンです。", Lang: "ja", Category: "エンジニアリング", Pop: 22.0, Vector: vec8(4)},
	{ID: "ja-2", Title: "ブロック最大 WAND", Body: "ブロック最大 WAND はトップ-k に入れられないドキュメントをスキップします。", Lang: "ja", Category: "エンジニアリング", Pop: 15.0, Vector: vec8(5)},
	{ID: "ja-3", Title: "階層的マージ", Body: "LSM 階層マージは領域を回収し、トゥームストーンは削除済みドキュメントをマークします。", Lang: "ja", Category: "エンジニアリング", Pop: 10.0, Vector: vec8(6)},
	{ID: "ja-4", Title: "日本語解析", Body: "日本語のトークン化は Viterbi と IPADIC 辞書とビグラムフォールバックを使用します。", Lang: "ja", Category: "言語", Pop: 7.0, Vector: vec8(7)},
}

// Queries is the relevance judgment set. Each query term is distinctive to its
// relevant document so BM25 ranks it first; each query vector equals the
// relevant document's vector so vector/hybrid rank it first.
var Queries = []Query{
	{ID: "en-q1", Lang: "en", Mode: "bm25", Text: "distributed", Relevant: relevant("en-1")},
	{ID: "en-q2", Lang: "en", Mode: "bm25", Text: "pruning", Relevant: relevant("en-2")},
	{ID: "en-q1v", Lang: "en", Mode: "vector", Text: "", Vector: Docs[0].Vector, Relevant: relevant("en-1")},
	{ID: "en-q2v", Lang: "en", Mode: "vector", Text: "", Vector: Docs[1].Vector, Relevant: relevant("en-2")},
	{ID: "en-q1h", Lang: "en", Mode: "hybrid", Text: "distributed", Vector: Docs[0].Vector, Relevant: relevant("en-1")},
	{ID: "en-q2h", Lang: "en", Mode: "hybrid", Text: "pruning", Vector: Docs[1].Vector, Relevant: relevant("en-2")},

	{ID: "fr-q1", Lang: "fr", Mode: "bm25", Text: "élision", Relevant: relevant("fr-1")},
	{ID: "fr-q2", Lang: "fr", Mode: "bm25", Text: "détectent", Relevant: relevant("fr-2")},
	{ID: "fr-q1v", Lang: "fr", Mode: "vector", Text: "", Vector: Docs[4].Vector, Relevant: relevant("fr-1")},
	{ID: "fr-q2v", Lang: "fr", Mode: "vector", Text: "", Vector: Docs[5].Vector, Relevant: relevant("fr-2")},
	{ID: "fr-q1h", Lang: "fr", Mode: "hybrid", Text: "élision", Vector: Docs[4].Vector, Relevant: relevant("fr-1")},
	{ID: "fr-q2h", Lang: "fr", Mode: "hybrid", Text: "détectent", Vector: Docs[5].Vector, Relevant: relevant("fr-2")},

	{ID: "ja-q1", Lang: "ja", Mode: "bm25", Text: "シャーディング", Relevant: relevant("ja-1")},
	{ID: "ja-q2", Lang: "ja", Mode: "bm25", Text: "スキップ", Relevant: relevant("ja-2")},
	{ID: "ja-q1v", Lang: "ja", Mode: "vector", Text: "", Vector: Docs[8].Vector, Relevant: relevant("ja-1")},
	{ID: "ja-q2v", Lang: "ja", Mode: "vector", Text: "", Vector: Docs[9].Vector, Relevant: relevant("ja-2")},
	{ID: "ja-q1h", Lang: "ja", Mode: "hybrid", Text: "シャーディング", Vector: Docs[8].Vector, Relevant: relevant("ja-1")},
	{ID: "ja-q2h", Lang: "ja", Mode: "hybrid", Text: "スキップ", Vector: Docs[9].Vector, Relevant: relevant("ja-2")},
}

func relevant(ids ...string) map[string]bool {
	m := map[string]bool{}
	for _, id := range ids {
		m[id] = true
	}
	return m
}

// vec returns an 8-dim unit basis vector at index i.
func vec(i int) []float32 {
	v := make([]float32, 8)
	v[i%8] = 1.0
	return v
}

// vec8 returns distinct near-orthogonal 8-dim vectors for Japanese docs so no
// two documents share an identical vector (avoiding vector-search ties).
func vec8(i int) []float32 {
	switch i {
	case 0:
		return []float32{1, 0, 0, 0, 0, 0, 0, 0}
	case 1:
		return []float32{0, 1, 0, 0, 0, 0, 0, 0}
	case 2:
		return []float32{0, 0, 1, 0, 0, 0, 0, 0}
	case 3:
		return []float32{0, 0, 0, 1, 0, 0, 0, 0}
	}
	v := make([]float32, 8)
	v[i%8] = 1.0
	v[(i+1)%8] = 0.5
	n := math.Sqrt(float64(1 + 0.25))
	for k := range v {
		v[k] /= float32(n)
	}
	return v
}

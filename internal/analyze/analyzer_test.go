package analyze

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "update golden files")

type goldenCase struct {
	Name     string  `json:"name"`
	Analyzer string  `json:"analyzer"`
	Lang     string  `json:"lang"`
	Input    string  `json:"input"`
	Tokens   []Token `json:"tokens"`
}

var cases = []struct {
	name, analyzer, lang, input string
}{
	{"english-basic", "english", "en", "The QUICK brown foxes were running and jumping over 42 lazy dogs."},
	{"english-stemming", "english", "en", "relational conditional rational valenci digitizer conformabli"},
	{"french-elision", "french", "fr", "L'homme et l'enfant d'aujourd'hui qu'il était à l'école."},
	{"french-accents", "french", "fr", "Les élèves étudiaient les mathématiques appliquées à Paris."},
	{"japanese-compound", "japanese", "ja", "東京で検索エンジンを研究しています。"},
	{"japanese-mixed", "japanese", "ja", "Pythonと日本語の形態素解析、2026年の人工知能。"},
	{"japanese-katakana", "japanese", "ja", "コンピュータとフランス語のデータを比較する。"},
	{"japanese-bigram", "japanese_bigram", "ja", "東京都で検索エンジン"},
	{"japanese-fullwidth", "japanese", "ja", "ﾃｽﾄ　ＡＢＣ　１２３"},
	{"mixed-emoji", "auto", "en", "Hello 👋 world 🌍 — café naïve 🚀"},
	{"autodetect-fr", "auto", "", "L'écrivain français a publié un roman à Paris."},
	{"autodetect-ja", "auto", "", "日本語の検索エンジンについて説明します。"},
}

func analyzerFor(name, lang string) Analyzer {
	if name == "auto" {
		l := lang
		if l == "" {
			l = Detect("")
		}
		return For(l, "auto")
	}
	return For(lang, name)
}

func TestGolden(t *testing.T) {
	dir := filepath.Join("testdata", "golden")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			lang := c.lang
			if c.analyzer == "auto" {
				lang = Detect(c.input)
			}
			toks := analyzerFor(c.analyzer, lang).Analyze(c.input)
			g := goldenCase{Name: c.name, Analyzer: c.analyzer, Lang: lang, Input: c.input, Tokens: toks}
			path := filepath.Join(dir, c.name+".json")
			if *update {
				b, _ := json.MarshalIndent(g, "", "  ")
				if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("missing golden (run go test ./internal/analyze -update): %v", err)
			}
			var want goldenCase
			if err := json.Unmarshal(b, &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(want.Tokens, toks) {
				t.Fatalf("golden mismatch for %s\nwant %s\ngot  %s", c.name, mustJSON(want.Tokens), mustJSON(toks))
			}
		})
	}
}

func mustJSON(v any) string { b, _ := json.MarshalIndent(v, "", "  "); return string(b) }

func TestPorter2(t *testing.T) {
	cases := map[string]string{
		"consign": "consign", "consigned": "consign", "consigning": "consign",
		"relational": "relat", "conditional": "condit", "rational": "ration",
		"digitizer": "digit", "vietnamization": "vietnam", "operator": "oper",
		"feudalism": "feudal", "decisiveness": "decis", "hopefulness": "hope",
		"formaliti": "formal", "triplicate": "triplic", "formative": "format",
		"electrical": "electr", "goodness": "good", "revival": "reviv",
		"allowance": "allow", "inference": "infer", "adjustable": "adjust",
		"dependent": "depend", "adoption": "adopt", "communism": "commun",
		"activate": "activ", "effective": "effect", "bowdlerize": "bowdler",
		"probate": "probat", "cease": "ceas", "controll": "control",
	}
	for in, want := range cases {
		if got := Porter2(in); got != want {
			t.Errorf("Porter2(%q)=%q want %q", in, got, want)
		}
	}
}

func TestFrenchAndDetection(t *testing.T) {
	if got := FrenchStem("élèves"); got != "élèv" {
		t.Errorf("FrenchStem(élèves)=%q", got)
	}
	for text, want := range map[string]string{
		"Le chat est sur la table avec les enfants.": "fr",
		"The cat is on the table with the children.": "en",
		"東京都で検索エンジンを研究しています。":                     "ja",
		"Hello 世界, this is mixed.":                  "en",
	} {
		if got := Detect(text); got != want {
			t.Errorf("Detect(%q)=%q want %q", text, got, want)
		}
	}
}

func TestJapaneseReadings(t *testing.T) {
	toks := Japanese().Analyze("東京タワー")
	has := map[string]bool{}
	for _, tk := range toks {
		has[tk.Term] = true
	}
	for _, want := range []string{"東京", "とうきょうたわー", "tokyotawa", "タワ", "ワー"} {
		if !has[want] {
			t.Errorf("missing term %q in %v", want, has)
		}
	}
}

func TestOffsets(t *testing.T) {
	text := "L'homme était là"
	for _, tk := range For("fr", "french").Analyze(text) {
		if tk.Start < 0 || tk.End > len(text) || tk.Start >= tk.End {
			t.Fatalf("bad offsets for %+v (len %d)", tk, len(text))
		}
		if !strings.EqualFold(text[tk.Start:tk.End], tk.Surface) {
			// Accent folding can change surface; only check bounds here.
			t.Logf("surface %q vs raw %q", tk.Surface, text[tk.Start:tk.End])
		}
	}
}

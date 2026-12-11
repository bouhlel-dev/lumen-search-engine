package analyze

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

type jpEntry struct {
	Surface string
	Reading string
	Cost    int
	Runes   int
}

type JPDict struct {
	Entries map[string][]jpEntry
	MaxLen  int
}

func newJPDict() *JPDict { return &JPDict{Entries: map[string][]jpEntry{}, MaxLen: 1} }

func (d *JPDict) add(surface, reading string, cost int) {
	surface = norm.NFKC.String(surface)
	reading = kataToHira(norm.NFKC.String(reading))
	n := len([]rune(surface))
	if n == 0 {
		return
	}
	d.Entries[surface] = append(d.Entries[surface], jpEntry{Surface: surface, Reading: reading, Cost: cost, Runes: n})
	if n > d.MaxLen {
		d.MaxLen = n
	}
}

// LoadIPADIC accepts a TSV dictionary (surface, reading, cost) produced by
// deploy/wiki-prep/ipadic_tsv.py from mecab-ipadic. Unknown malformed lines are
// skipped. The built-in seed dictionary remains available as a fallback.
func LoadIPADIC(path string) (*JPDict, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	d := newJPDict()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 2 {
			continue
		}
		cost := 3000
		if len(parts) > 2 {
			if c, err := strconv.Atoi(parts[2]); err == nil {
				cost = c
			}
		}
		d.add(parts[0], parts[1], cost)
	}
	return d, sc.Err()
}

var activeJPDict atomic.Pointer[JPDict]

func builtinDict() *JPDict {
	d := newJPDict()
	for _, line := range strings.Split(strings.TrimSpace(builtinTSV), "\n") {
		parts := strings.Split(strings.TrimSpace(line), "\t")
		if len(parts) < 2 {
			continue
		}
		cost := 2500
		if len(parts) > 2 {
			cost, _ = strconv.Atoi(parts[2])
		}
		d.add(strings.ReplaceAll(parts[0], "_", ""), parts[1], cost)
	}
	return d
}

func init() { activeJPDict.Store(builtinDict()) }

func SetIPADICFile(path string) error {
	d, err := LoadIPADIC(path)
	if err != nil {
		return err
	}
	activeJPDict.Store(d)
	return nil
}

func Japanese() Analyzer             { return JapaneseWithMode(true) }
func JapaneseBigram() Analyzer       { return JapaneseWithMode(false) }
func JapaneseWithMode(dict bool) Analyzer { return &japaneseAnalyzer{useDict: dict, dict: activeJPDict.Load()} }

type japaneseAnalyzer struct {
	useDict bool
	dict    *JPDict
}

func (a *japaneseAnalyzer) Name() string {
	if a.useDict {
		return "japanese"
	}
	return "japanese_bigram"
}

func (a *japaneseAnalyzer) Analyze(text string) []Token {
	var out []Token
	pos := 0
	rs := []rune(text)
	byteAt := make([]int, len(rs)+1)
	b := 0
	for i, r := range rs {
		byteAt[i] = b
		b += len(string(r))
	}
	byteAt[len(rs)] = b

	for i := 0; i < len(rs); {
		if isJapaneseRune(rs[i]) {
			j := i
			for j < len(rs) && isJapaneseRune(rs[j]) {
				j++
			}
			if !a.useDict {
				for k := i; k < j; k++ {
					surface := string(rs[k : k+1])
					term := norm.NFKC.String(surface)
					if japaneseStop[term] {
						pos++
						continue
					}
					out = append(out, Token{Term: term, Surface: surface, Position: pos, Start: byteAt[k], End: byteAt[k+1]})
					if k+1 < j {
						bg := norm.NFKC.String(string(rs[k : k+2]))
						out = append(out, Token{Term: bg, Surface: string(rs[k : k+2]), Position: pos, Start: byteAt[k], End: byteAt[k+2]})
					}
					pos++
				}
				i = j
				continue
			}
			words := a.segment(rs[i:j])
			at := i
			for _, w := range words {
				surface := string(rs[at : at+w.Runes])
				normSurface := norm.NFKC.String(surface)
				if normSurface == "" {
					at += w.Runes
					continue
				}
				reading := w.Reading
				if reading == "" {
					reading = defaultReading(rs[at : at+w.Runes])
				}
				start, end := byteAt[at], byteAt[at+w.Runes]
				at += w.Runes
				if japaneseStop[strings.ToLower(normSurface)] {
					pos++
					continue
				}
				out = append(out, Token{Term: strings.ToLower(normSurface), Surface: surface, Reading: reading, Position: pos, Start: start, End: end})
				// Character bigrams are always indexed alongside dictionary
				// words. They keep short queries able to match long compounds
				// and provide the documented bigram fallback behaviour.
				if nr := []rune(normSurface); len(nr) > 2 {
					for k := 0; k+1 < len(nr); k++ {
						bg := string(nr[k : k+2])
						out = append(out, Token{Term: bg, Surface: surface, Reading: reading, Position: pos, Start: start, End: end})
					}
				}
				if reading != "" && reading != normSurface {
					out = append(out, Token{Term: reading, Surface: surface, Reading: reading, Position: pos, Start: start, End: end})
					if romaji := hiraToRomaji(reading); romaji != "" && romaji != reading && romaji != normSurface {
						out = append(out, Token{Term: romaji, Surface: surface, Reading: reading, Position: pos, Start: start, End: end})
					}
				}
				pos++
			}
			i = j
			continue
		}
		if unicode.IsLetter(rs[i]) || unicode.IsDigit(rs[i]) {
			j := i
			for j < len(rs) && (unicode.IsLetter(rs[j]) || unicode.IsDigit(rs[j])) && !isJapaneseRune(rs[j]) {
				j++
			}
			for _, sp := range WordSpans(string(rs[i:j])) {
				raw := string(rs[i:j])[sp.Start:sp.End]
				term := Fold(raw)
				if term == "" || englishStop[term] {
					pos++
					continue
				}
				out = append(out, Token{Term: Porter2(term), Surface: raw, Position: pos, Start: byteAt[i] + sp.Start, End: byteAt[i] + sp.End})
				pos++
			}
			i = j
			continue
		}
		i++
	}
	return out
}

func (a *japaneseAnalyzer) segment(rs []rune) []jpEntry {
	if !a.useDict || a.dict == nil {
		return bigramSegments(rs)
	}
	n := len(rs)
	const inf = int(^uint(0) >> 1)
	cost := make([]int, n+1)
	prev := make([]jpEntry, n+1)
	prevCount := make([]int, n+1)
	for i := 1; i <= n; i++ {
		cost[i] = inf
	}
	for i := 0; i < n; i++ {
		if cost[i] == inf {
			continue
		}
		cands := a.candidates(rs, i)
		for _, c := range cands {
			end := i + c.Runes
			if end > n {
				continue
			}
			nc := cost[i] + c.Cost
			if nc < cost[end] {
				cost[end] = nc
				prev[end] = c
				prevCount[end] = i
			}
		}
	}
	var rev []jpEntry
	for at := n; at > 0; {
		e := prev[at]
		if e.Runes == 0 {
			e = jpEntry{Surface: string(rs[at-1 : at]), Runes: 1, Cost: 3000}
			at--
		} else {
			at = prevCount[at]
		}
		rev = append(rev, e)
	}
	out := make([]jpEntry, 0, len(rev))
	for i := len(rev) - 1; i >= 0; i-- {
		out = append(out, rev[i])
	}
	return out
}

func (a *japaneseAnalyzer) candidates(rs []rune, i int) []jpEntry {
	var out []jpEntry
	for l := 1; l <= a.dict.MaxLen && i+l <= len(rs); l++ {
		s := string(rs[i : i+l])
		if es, ok := a.dict.Entries[s]; ok {
			out = append(out, es...)
		}
	}
	// Always offer an unknown single-character path (guarantees a solution).
	out = append(out, jpEntry{Surface: string(rs[i : i+1]), Runes: 1, Cost: 3200})
	// Group unknown katakana loanwords, and short unknown kanji names.
	class := runeClass(rs[i])
	if class == 'k' {
		max := 0
		for j := i; j < len(rs) && runeClass(rs[j]) == 'k' && max < 12; j++ {
			max++
		}
		for l := 2; l <= max; l++ {
			out = append(out, jpEntry{Surface: string(rs[i : i+l]), Runes: l, Cost: 2800 + 600*l})
		}
	} else if class == 'c' {
		for l := 2; l <= 3 && i+l <= len(rs) && runeClass(rs[i+l-1]) == 'c'; l++ {
			out = append(out, jpEntry{Surface: string(rs[i : i+l]), Runes: l, Cost: 2600 + 900*l})
		}
	}
	return out
}

func bigramSegments(rs []rune) []jpEntry {
	var out []jpEntry
	for i := 0; i < len(rs); i++ {
		out = append(out, jpEntry{Surface: string(rs[i : i+1]), Runes: 1, Cost: 1000})
		if i+1 < len(rs) {
			out = append(out, jpEntry{Surface: string(rs[i : i+2]), Runes: 2, Cost: 800})
		}
	}
	return out
}

func runeClass(r rune) byte {
	switch {
	case unicode.In(r, unicode.Hiragana):
		return 'h'
	case unicode.In(r, unicode.Katakana):
		return 'k'
	case unicode.In(r, unicode.Han):
		return 'c'
	}
	return 'o'
}

func isJapaneseRune(r rune) bool {
	if r == 'ー' || r == '・' || r == '゠' || r == 0xFF70 {
		return true
	}
	return unicode.In(r, unicode.Hiragana, unicode.Katakana, unicode.Han)
}

func defaultReading(rs []rune) string {
	switch runeClass(rs[0]) {
	case 'k':
		return kataToHira(string(rs))
	case 'h':
		return string(rs)
	}
	return ""
}

func kataToHira(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 0x30A1 && r <= 0x30F6 {
			b.WriteRune(r - 0x60)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func hiraToRomaji(s string) string {
	var b strings.Builder
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		if r == 'っ' && i+1 < len(rs) {
			var nxt string
			if i+1 < len(rs)-1 {
				nxt = romajiDigraphs[string(rs[i+1:i+3])]
			}
			if nxt == "" {
				nxt = romajiTable[rs[i+1]]
			}
			if nxt != "" {
				b.WriteByte(nxt[0])
			}
			continue
		}
		if r == 'ー' {
			continue
		}
		if i+1 < len(rs) {
			if v, ok := romajiDigraphs[string([]rune{r, rs[i+1]})]; ok {
				b.WriteString(v)
				i++
				continue
			}
		}
		if v, ok := romajiTable[r]; ok {
			b.WriteString(v)
			continue
		}
		b.WriteRune(r)
	}
	out := b.String()
	out = strings.ReplaceAll(out, "ou", "o")
	out = strings.ReplaceAll(out, "oo", "o")
	out = strings.ReplaceAll(out, "uu", "u")
	return out
}

var romajiDigraphs = map[string]string{
	"きゃ": "kya", "きゅ": "kyu", "きょ": "kyo", "ぎゃ": "gya", "ぎゅ": "gyu", "ぎょ": "gyo",
	"しゃ": "sha", "しゅ": "shu", "しょ": "sho", "じゃ": "ja", "じゅ": "ju", "じょ": "jo",
	"ちゃ": "cha", "ちゅ": "chu", "ちょ": "cho", "ぢゃ": "ja", "ぢゅ": "ju", "ぢょ": "jo",
	"にゃ": "nya", "にゅ": "nyu", "にょ": "nyo", "ひゃ": "hya", "ひゅ": "hyu", "ひょ": "hyo",
	"びゃ": "bya", "びゅ": "byu", "びょ": "byo", "ぴゃ": "pya", "ぴゅ": "pyu", "ぴょ": "pyo",
	"みゃ": "mya", "みゅ": "myu", "みょ": "myo", "りゃ": "rya", "りゅ": "ryu", "りょ": "ryo",
	"ふぁ": "fa", "ふぃ": "fi", "ふぇ": "fe", "ふぉ": "fo", "てぃ": "ti", "でぃ": "di",
	"うぇ": "we", "うぃ": "wi", "ゔぁ": "va", "ゔぃ": "vi", "ゔぇ": "ve", "ゔぉ": "vo",
}

var romajiTable = map[rune]string{
	'あ': "a", 'い': "i", 'う': "u", 'え': "e", 'お': "o",
	'か': "ka", 'き': "ki", 'く': "ku", 'け': "ke", 'こ': "ko",
	'が': "ga", 'ぎ': "gi", 'ぐ': "gu", 'げ': "ge", 'ご': "go",
	'さ': "sa", 'し': "shi", 'す': "su", 'せ': "se", 'そ': "so",
	'ざ': "za", 'じ': "ji", 'ず': "zu", 'ぜ': "ze", 'ぞ': "zo",
	'た': "ta", 'ち': "chi", 'つ': "tsu", 'て': "te", 'と': "to",
	'だ': "da", 'ぢ': "ji", 'づ': "zu", 'で': "de", 'ど': "do",
	'な': "na", 'に': "ni", 'ぬ': "nu", 'ね': "ne", 'の': "no",
	'は': "ha", 'ひ': "hi", 'ふ': "fu", 'へ': "he", 'ほ': "ho",
	'ば': "ba", 'び': "bi", 'ぶ': "bu", 'べ': "be", 'ぼ': "bo",
	'ぱ': "pa", 'ぴ': "pi", 'ぷ': "pu", 'ぺ': "pe", 'ぽ': "po",
	'ま': "ma", 'み': "mi", 'む': "mu", 'め': "me", 'も': "mo",
	'や': "ya", 'ゆ': "yu", 'よ': "yo", 'ら': "ra", 'り': "ri", 'る': "ru", 'れ': "re", 'ろ': "ro",
	'わ': "wa", 'を': "wo", 'ん': "n", 'ゔ': "vu",
	'ぁ': "a", 'ぃ': "i", 'ぅ': "u", 'ぇ': "e", 'ぉ': "o",
	'ゃ': "ya", 'ゅ': "yu", 'ょ': "yo", 'ゎ': "wa",
}

const builtinTSV = `
東京	とうきょう	1200
東京都	とうきょうと	1500
日本	にほん	1100
日本語	にほんご	1400
日本人	にほんじん	1600
検索	けんさく	1300
エンジン	えんじん	1600
検索エンジン	けんさくえんじん	1800
分散	ぶんさん	1500
多言語	たげんご	1600
言語	げんご	1200
処理	しょり	1300
解析	かいせき	1500
形態素	けいたいそ	2000
辞書	じしょ	1400
機械	きかい	1400
学習	がくしゅう	1500
人工知能	じんこうちのう	1800
人工	じんこう	1600
知能	ちのう	1700
コンピュータ	こんぴゅーた	1700
科学	かがく	1300
技術	ぎじゅつ	1300
大学	だいがく	1200
研究	けんきゅう	1300
会社	かいしゃ	1200
世界	せかい	1100
経済	けいざい	1400
文化	ぶんか	1300
歴史	れきし	1300
地図	ちず	1500
気候	きこう	1600
音楽	おんがく	1400
映画	えいが	1400
文学	ぶんがく	1500
料理	りょうり	1500
旅行	りょこう	1500
観光	かんこう	1500
桜	さくら	1800
富士山	ふじさん	1700
京都	きょうと	1300
大阪	おおさか	1300
東京タワー	とうきょうたわー	2000
新聞	しんぶん	1500
記事	きじ	1400
情報	じょうほう	1200
データ	でーた	1500
ベクトル	べくとる	1800
類似	るいじ	1700
文書	ぶんしょ	1400
品質	ひんしつ	1600
評価	ひょうか	1500
質問	しつもん	1500
回答	かいとう	1500
翻訳	ほんやく	1600
英語	えいご	1300
フランス語	ふらんすご	1700
猫	ねこ	1800
犬	いぬ	1800
本	ほん	1200
水	みず	1300
火	ひ	1300
山	やま	1400
川	かわ	1400
空	そら	1400
海	うみ	1400
人	ひと	1200
学生	がくせい	1400
先生	せんせい	1500
友達	ともだち	1500
家族	かぞく	1400
食べる	たべる	1700
飲む	のむ	1700
行く	いく	1400
来る	くる	1400
見る	みる	1400
書く	かく	1500
読む	よむ	1500
走る	はしる	1600
泳ぐ	およぐ	1700
美しい	うつくしい	1800
速い	はやい	1700
新しい	あたらしい	1600
古い	ふるい	1600
大きい	おおきい	1500
小さい	ちいさい	1500
高い	たかい	1500
安い	やすい	1600
良い	いい	1500
悪い	わるい	1600
そして	そして	2600
しかし	しかし	2600
ため	ため	2500
こと	こと	2500
もの	もの	2500
です	です	2700
ます	ます	2700
する	する	2400
ある	ある	2400
いる	いる	2400
の	の	2800
は	は	2800
が	が	2800
を	を	2800
に	に	2800
で	で	2800
と	と	2800
も	も	2800
から	から	2700
まで	まで	2700
より	より	2700
へ	へ	2800
や	や	2800
ね	ね	2900
よ	よ	2900
か	か	2800
これ	これ	2500
それ	それ	2500
あれ	あれ	2500
この	この	2500
その	その	2500
あの	あの	2500
ここ	ここ	2600
そこ	そこ	2600
どこ	どこ	2600
私	わたし	2600
あなた	あなた	2600
彼	かれ	2600
彼女	かのじょ	2600
たち	たち	2700
`

func DictionaryStats() (terms, maxLen int) {
	d := activeJPDict.Load()
	return len(d.Entries), d.MaxLen
}

func ExplainJapanese(text string) string {
	toks := Japanese().Analyze(text)
	var b strings.Builder
	for _, t := range toks {
		fmt.Fprintf(&b, "%s[%s] ", t.Term, t.Reading)
	}
	return strings.TrimSpace(b.String())
}

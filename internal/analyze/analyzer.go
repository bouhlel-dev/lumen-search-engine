package analyze

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Token is one analyzed unit. Start/End are byte offsets in the original text.
type Token struct {
	Term     string `json:"term"`
	Surface  string `json:"surface"`
	Reading  string `json:"reading,omitempty"`
	Position int    `json:"position"`
	Start    int    `json:"start"`
	End      int    `json:"end"`
}

type Analyzer interface {
	Name() string
	Analyze(text string) []Token
}

type Span struct{ Start, End int }

// WordSpans implements a UAX#29-inspired word boundary scan. It keeps
// apostrophes inside words so the French elision filter can split them.
func WordSpans(text string) []Span {
	var out []Span
	start := -1
	rs := []rune(text)
	byteAt := make([]int, len(rs)+1)
	b := 0
	for i, r := range rs {
		byteAt[i] = b
		b += len(string(r))
	}
	byteAt[len(rs)] = b
	for i, r := range rs {
		ok := unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
		if r == '\'' || r == '\u2019' {
			ok = i > 0 && i+1 < len(rs) && unicode.IsLetter(rs[i-1]) && unicode.IsLetter(rs[i+1])
		}
		if ok {
			if start < 0 {
				start = i
			}
		} else if start >= 0 {
			out = append(out, Span{byteAt[start], byteAt[i]})
			start = -1
		}
	}
	if start >= 0 {
		out = append(out, Span{byteAt[start], byteAt[len(rs)]})
	}
	return out
}

func Fold(s string) string {
	s = norm.NFKC.String(s)
	s = norm.NFD.String(s)
	var b strings.Builder
	for _, r := range s {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		b.WriteRune(r)
	}
	return strings.ToLower(norm.NFC.String(b.String()))
}

type basic struct {
	name      string
	lang      string
	stop      map[string]bool
	stem      func(string) string
	fold      bool
	elision   bool
	keepAccents bool
}

func (a *basic) Name() string { return a.name }

func (a *basic) Analyze(text string) []Token {
	var out []Token
	pos := 0
	for _, sp := range WordSpans(text) {
		raw := text[sp.Start:sp.End]
		parts := []string{raw}
		if a.elision {
			parts = splitElision(raw)
		}
		for pi, part := range parts {
			surface := part
			term := part
			if a.fold {
				term = Fold(term)
			} else {
				term = strings.ToLower(term)
			}
			if term == "" {
				continue
			}
			if a.stop[term] {
				pos++
				continue
			}
			if a.stem != nil {
				term = a.stem(term)
			}
			if term == "" {
				continue
			}
			start, end := sp.Start, sp.End
			if len(parts) > 1 {
				// Offsets are exact for the first part; subsequent parts
				// are located within the original token for highlighting.
				idx := strings.Index(strings.ToLower(raw), strings.ToLower(part))
				if idx >= 0 {
					start = sp.Start + idx
					end = start + len(part)
				}
			}
			_ = pi
			out = append(out, Token{Term: term, Surface: surface, Position: pos, Start: start, End: end})
			pos++
		}
	}
	return out
}

func splitElision(s string) []string {
	low := strings.ToLower(s)
	i := strings.IndexAny(low, "'\u2019")
	if i <= 0 || i == len(low)-1 {
		return []string{s}
	}
	prefix, rest := s[:i], s[i+1:]
	switch strings.ToLower(prefix) {
	case "l", "d", "qu", "j", "n", "m", "t", "s", "c", "jusqu", "lorsqu", "puisqu":
		return []string{prefix, rest}
	}
	return []string{s}
}

var englishStop = words(`a about above after again against all am an and any are aren't as at be because been before being below between both but by can't cannot could couldn't did didn't do does doesn't doing don't down during each few for from further had hadn't has hasn't have haven't having he he'd he'll he's her here here's hers herself him himself his how how's i i'd i'll i'm i've if in into is isn't it it's its itself let's me more most mustn't my myself no nor not of off on once only or other ought our ours ourselves out over own same shan't she she'd she'll she's should shouldn't so some such than that that's the their theirs them themselves then there there's these they they'd they'll they're they've this those through to too under until up very was wasn't we we'd we'll we're we've were weren't what what's when when's where where's which while who who's whom why why's with won't would wouldn't you you'd you'll you're you've your yours yourself yourselves`)

var frenchStop = words(`a au aux avec ce ces dans de des du elle en et eux il ils je la le les leur lui ma mais me même mes moi mon ne nos notre nous on ou par pas pour qu que qui sa se ses son sur ta te tes toi ton tu un une vos votre vous c d j l à m n s t y été étée étées étés être suis es est sommes êtes sont serai seras sera serons serez seront aurais aurait aurons aurez auraient avais avait avions aviez avaient fut fût sois soit soyons soyez soient fus fusse fusses fussions fussiez fussent ayant eu eue eues eus ai as avons avez ont`)

var japaneseStop = words(`の は が を に で と も から まで より へ や ね よ か です ます する ある いる こと もの ため そして しかし また など この その あの これ それ あれ ここ そこ どこ 私 あなた 彼 彼女 たち`)

func words(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

// For resolves an analyzer by field language and analyzer name.
func For(lang, name string) Analyzer {
	lang = NormalizeLang(lang)
	switch strings.ToLower(name) {
	case "keyword":
		return keywordAnalyzer{}
	case "standard", "simple":
		return &basic{name: "standard", lang: lang, fold: true}
	case "english", "en":
		return &basic{name: "english", lang: "en", stop: englishStop, stem: Porter2, fold: true}
	case "french", "fr":
		return &basic{name: "french", lang: "fr", stop: frenchStop, stem: FrenchStem, fold: true, elision: true}
	case "japanese", "ja":
		return Japanese()
	case "auto", "":
		switch lang {
		case "fr":
			return &basic{name: "french", lang: "fr", stop: frenchStop, stem: FrenchStem, fold: true, elision: true}
		case "ja":
			return Japanese()
		default:
			return &basic{name: "english", lang: "en", stop: englishStop, stem: Porter2, fold: true}
		}
	}
	return &basic{name: "standard", lang: lang, fold: true}
}

type keywordAnalyzer struct{}

func (keywordAnalyzer) Name() string { return "keyword" }
func (keywordAnalyzer) Analyze(text string) []Token {
	t := strings.TrimSpace(norm.NFKC.String(text))
	if t == "" {
		return nil
	}
	return []Token{{Term: strings.ToLower(t), Surface: t, Position: 0, Start: 0, End: len(text)}}
}

func NormalizeLang(l string) string {
	switch strings.ToLower(strings.TrimSpace(l)) {
	case "en", "eng", "english":
		return "en"
	case "fr", "fra", "fre", "french", "français", "francais":
		return "fr"
	case "ja", "jpn", "japanese", "日本語":
		return "ja"
	}
	return "en"
}

// AnalyzeWithLang runs automatic language detection and picks the analyzer.
func AnalyzeWithLang(text, lang string) []Token {
	if lang == "" || lang == "auto" {
		lang = Detect(text)
	}
	return For(lang, "auto").Analyze(text)
}

// Detect implements a compact script+stopword trigram-free language detector
// for the three languages supported by Lumen.
func Detect(text string) string {
	if text == "" {
		return "en"
	}
	ja, latin := 0, 0
	for _, r := range text {
		switch {
		case unicode.In(r, unicode.Hiragana, unicode.Katakana, unicode.Han):
			ja++
		case unicode.IsLetter(r):
			latin++
		}
	}
	if ja > 0 && ja*4 >= latin {
		return "ja"
	}
	words := strings.Fields(strings.ToLower(Fold(text)))
	enScore, frScore := 0, 0
	for _, w := range words {
		if frenchStop[w] {
			frScore += 3
		}
		if englishStop[w] {
			enScore += 3
		}
	}
	for _, r := range text {
		switch r {
		case 'é', 'è', 'ê', 'ë', 'à', 'â', 'ç', 'ô', 'û', 'ù', 'î', 'ï', 'œ', 'æ':
			frScore += 2
		}
	}
	low := strings.ToLower(text)
	for _, el := range []string{"l'", "d'", "qu'", "j'", "n'", "c'", "jusqu'", "lorsqu'"} {
		if strings.Contains(low, el) {
			frScore += 4
		}
	}
	for _, w := range []string{" the ", " and ", " of ", " to ", " is ", " in ", " that "} {
		if strings.Contains(" "+low+" ", w) {
			enScore += 2
		}
	}
	if frScore > enScore {
		return "fr"
	}
	return "en"
}

package analyze

import "strings"

// FrenchStem is a conservative light stemmer. It handles plural, feminine and
// the most common verb/derivation endings while avoiding aggressive collapsing
// of short words (which hurts French relevance).
func FrenchStem(w string) string {
	if len([]rune(w)) <= 3 {
		return w
	}
	w = strings.ToLower(w)
	// Elided articles are stopwords and normally removed before stemming.
	if strings.HasSuffix(w, "aux") && len(w) > 4 {
		w = w[:len(w)-3] + "al"
	} else if strings.HasSuffix(w, "eaux") && len(w) > 5 {
		w = w[:len(w)-1]
	} else if strings.HasSuffix(w, "x") && !strings.HasSuffix(w, "eux") {
		w = w[:len(w)-1]
	} else if strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") && !strings.HasSuffix(w, "us") {
		w = w[:len(w)-1]
	}
	// Feminine and past participle marks.
	for _, suf := range []string{"issements", "issement", "ements", "ement"} {
		if strings.HasSuffix(w, suf) && len(w)-len(suf) >= 4 {
			w = w[:len(w)-len(suf)]
			break
		}
	}
	for _, suf := range []string{"ations", "ation", "itions", "ition"} {
		if strings.HasSuffix(w, suf) && len(w)-len(suf) >= 3 {
			w = w[:len(w)-len(suf)]
			break
		}
	}
	for _, suf := range []string{"euses", "euse", "eurs", "eur", "ances", "ance", "ences", "ence", "iques", "ique", "istes", "iste", "ables", "able", "ibles", "ible", "ités", "ité", "ives", "ive", "eux"} {
		if strings.HasSuffix(w, suf) && len(w)-len(suf) >= 4 {
			w = w[:len(w)-len(suf)]
			break
		}
	}
	for _, suf := range []string{"ées", "ée", "és", "es", "e"} {
		if strings.HasSuffix(w, suf) && len(w)-len(suf) >= 4 {
			w = w[:len(w)-len(suf)]
			break
		}
	}
	return w
}

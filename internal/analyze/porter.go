package analyze

import "strings"

// Porter2 implements the Snowball English stemmer (Porter2). It is a clean
// room implementation used by the English analyzer.
func Porter2(word string) string {
	w := strings.ToLower(word)
	if len(w) <= 2 {
		return w
	}
	switch w {
	case "skis":
		return "ski"
	case "skies":
		return "sky"
	case "dying":
		return "die"
	case "lying":
		return "lie"
	case "tying":
		return "tie"
	case "idly":
		return "idl"
	case "gently":
		return "gentl"
	case "ugly":
		return "ugli"
	case "early":
		return "earli"
	case "only":
		return "onli"
	case "singly":
		return "singl"
	case "sky", "news", "howe", "atlas", "cosmos", "bias", "andes":
		return w
	}
	// Step 0
	w = strings.TrimSuffix(w, "'s'")
	w = strings.TrimSuffix(w, "'s")
	w = strings.TrimSuffix(w, "'")

	r1, r2 := porterRegions(w)

	// Step 1a
	switch {
	case strings.HasSuffix(w, "sses"):
		w = w[:len(w)-2]
	case strings.HasSuffix(w, "ied"), strings.HasSuffix(w, "ies"):
		if len(w) > 4 {
			w = w[:len(w)-2]
		} else {
			w = w[:len(w)-1]
		}
	case strings.HasSuffix(w, "us"), strings.HasSuffix(w, "ss"):
		// unchanged
	case strings.HasSuffix(w, "s"):
		if porterHasVowel(w[:len(w)-2]) {
			w = w[:len(w)-1]
		}
	}
	switch w {
	case "inning", "outing", "canning", "herring", "earring", "proceed", "exceed", "succeed":
		return w
	}
	r1, r2 = porterRegions(w)

	// Step 1b
	if strings.HasSuffix(w, "eedly") || strings.HasSuffix(w, "eed") {
		suf := "eed"
		if strings.HasSuffix(w, "eedly") {
			suf = "eedly"
		}
		if len(w)-len(suf) >= r1 {
			w = w[:len(w)-len(suf)] + "ee"
		}
	} else {
		removed := false
		for _, suf := range []string{"ingly", "edly", "ing", "ed"} {
			if strings.HasSuffix(w, suf) && porterHasVowel(w[:len(w)-len(suf)]) {
				w = w[:len(w)-len(suf)]
				removed = true
				break
			}
		}
		if removed {
			switch {
			case strings.HasSuffix(w, "at"), strings.HasSuffix(w, "bl"), strings.HasSuffix(w, "iz"):
				w += "e"
			case porterDouble(w):
				w = w[:len(w)-1]
			case porterShort(w, r1):
				w += "e"
			}
		}
	}
	r1, r2 = porterRegions(w)

	// Step 1c
	if strings.HasSuffix(w, "y") && len(w) > 2 {
		prev := w[len(w)-2]
		if !porterIsVowelByte(prev, w, len(w)-2) {
			w = w[:len(w)-1] + "i"
		}
	}
	r1, r2 = porterRegions(w)

	// Step 2
	type rep struct{ suf, to string }
	for _, r := range []rep{
		{"ational", "ate"}, {"tional", "tion"}, {"enci", "ence"}, {"anci", "ance"},
		{"abli", "able"}, {"entli", "ent"}, {"izer", "ize"}, {"ization", "ize"},
		{"ation", "ate"}, {"ator", "ate"}, {"alism", "al"}, {"aliti", "al"},
		{"alli", "al"}, {"fulness", "ful"}, {"ousli", "ous"}, {"ousness", "ous"},
		{"iveness", "ive"}, {"iviti", "ive"}, {"biliti", "ble"}, {"bli", "ble"},
		{"ogi", "og"}, {"fulli", "ful"}, {"lessli", "less"}, {"li", ""},
	} {
		if strings.HasSuffix(w, r.suf) {
			cut := len(w) - len(r.suf)
			if cut >= r1 {
				if r.suf == "ogi" && (cut == 0 || w[cut-1] != 'l') {
					continue
				}
				if r.suf == "li" && cut > 0 && !strings.ContainsRune("cdeghkmnrt", rune(w[cut-1])) {
					continue
				}
				w = w[:cut] + r.to
			}
			break
		}
	}
	r1, r2 = porterRegions(w)

	// Step 3
	for _, r := range []rep{
		{"tional", "tion"}, {"ational", "ate"}, {"alize", "al"},
		{"icate", "ic"}, {"iciti", "ic"}, {"ical", "ic"}, {"ful", ""}, {"ness", ""},
	} {
		if strings.HasSuffix(w, r.suf) {
			cut := len(w) - len(r.suf)
			if cut >= r1 {
				w = w[:cut] + r.to
			}
			break
		}
	}
	if strings.HasSuffix(w, "ative") {
		cut := len(w) - 5
		if cut >= r2 {
			w = w[:cut]
		}
	}
	r1, r2 = porterRegions(w)

	// Step 4
	for _, suf := range []string{"ement", "ance", "ence", "able", "ible", "ment", "ant", "ent", "ism", "ate", "iti", "ous", "ive", "ize", "al", "er", "ic"} {
		if strings.HasSuffix(w, suf) {
			cut := len(w) - len(suf)
			if cut >= r2 {
				w = w[:cut]
			}
			break
		}
	}
	if strings.HasSuffix(w, "ion") {
		cut := len(w) - 3
		if cut >= r2 && cut > 0 && (w[cut-1] == 's' || w[cut-1] == 't') {
			w = w[:cut]
		}
	}
	r1, r2 = porterRegions(w)

	// Step 5
	if strings.HasSuffix(w, "e") {
		cut := len(w) - 1
		if cut >= r2 || (cut >= r1 && !porterShort(w[:cut], r1)) {
			w = w[:cut]
		}
	} else if strings.HasSuffix(w, "ll") && len(w)-1 >= r2 {
		w = w[:len(w)-1]
	}
	return w
}

func porterVowel(b byte) bool { return strings.ContainsRune("aeiou", rune(b)) }

func porterIsVowelByte(b byte, s string, i int) bool {
	if porterVowel(b) {
		return true
	}
	if b != 'y' {
		return false
	}
	if i == 0 {
		return true
	}
	return !porterIsVowelByte(s[i-1], s, i-1)
}

func porterHasVowel(s string) bool {
	for i := 0; i < len(s); i++ {
		if porterIsVowelByte(s[i], s, i) {
			return true
		}
	}
	return false
}

func porterRegions(s string) (r1, r2 int) {
	r1, r2 = len(s), len(s)
	prevVowel := false
	for i := 0; i < len(s); i++ {
		v := porterIsVowelByte(s[i], s, i)
		if !v && prevVowel {
			r1 = i + 1
			break
		}
		prevVowel = v
	}
	prevVowel = false
	for i := r1; i < len(s); i++ {
		v := porterIsVowelByte(s[i], s, i)
		if !v && prevVowel {
			r2 = i + 1
			break
		}
		prevVowel = v
	}
	return
}

func porterDouble(s string) bool {
	if len(s) < 2 {
		return false
	}
	c := s[len(s)-1]
	return c == s[len(s)-2] && strings.ContainsRune("bdfgmnprt", rune(c))
}

func porterShort(s string, r1 int) bool {
	if r1 < len(s) {
		return false
	}
	n := len(s)
	if n == 0 {
		return false
	}
	// vowel at the beginning followed by a non-vowel
	if n == 2 {
		return porterIsVowelByte(s[0], s, 0) && !porterIsVowelByte(s[1], s, 1) && !strings.ContainsRune("wxY", rune(s[1]))
	}
	if n >= 3 && !porterIsVowelByte(s[n-3], s, n-3) && porterIsVowelByte(s[n-2], s, n-2) &&
		!porterIsVowelByte(s[n-1], s, n-1) && !strings.ContainsRune("wxY", rune(s[n-1])) {
		return true
	}
	return false
}

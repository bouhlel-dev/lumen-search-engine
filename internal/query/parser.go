package query

import (
	"strconv"
	"strings"
)

// ParseString parses the human query syntax used by the search box:
// bare terms, "phrases", field:value, +required, -excluded, prefix*, fuzzy~2,
// AND/OR (uppercase) and field:[1 TO 10].
func ParseString(s string) Query {
	s = strings.TrimSpace(s)
	if s == "" {
		return Query{Kind: "match_all"}
	}
	if parts := splitTop(s, "OR"); len(parts) > 1 {
		q := Query{Kind: "bool"}
		for _, p := range parts {
			q.Should = append(q.Should, ParseString(p))
		}
		q.Should = append(q.Should, Query{Kind: "match_all", Boost: 0})
		return q
	}
	if parts := splitTop(s, "AND"); len(parts) > 1 {
		q := Query{Kind: "bool"}
		for _, p := range parts {
			q.Must = append(q.Must, ParseString(p))
		}
		return q
	}
	clauses := scanClauses(s)
	if len(clauses) == 0 {
		return Query{Kind: "match_all"}
	}
	if len(clauses) == 1 && !clauses[0].req && !clauses[0].not {
		return clauses[0].q
	}
	q := Query{Kind: "bool"}
	for _, c := range clauses {
		switch {
		case c.not:
			q.MustNot = append(q.MustNot, c.q)
		case c.req:
			q.Must = append(q.Must, c.q)
		default:
			q.Should = append(q.Should, c.q)
		}
	}
	return q
}

func splitTop(s, op string) []string {
	var out []string
	depth := 0
	inQuote := false
	start := 0
	upper := strings.ToUpper(s)
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			inQuote = !inQuote
		case '(':
			if !inQuote {
				depth++
			}
		case ')':
			if !inQuote && depth > 0 {
				depth--
			}
		}
		if inQuote || depth > 0 {
			continue
		}
		if strings.HasPrefix(upper[i:], op) {
			before := i == 0 || s[i-1] == ' ' || s[i-1] == '('
			after := i+len(op) == len(s) || s[i+len(op)] == ' ' || s[i+len(op)] == ')'
			if before && after {
				part := strings.TrimSpace(s[start:i])
				if part != "" {
					out = append(out, strings.Trim(part, "()"))
				}
				start = i + len(op)
				i += len(op) - 1
			}
		}
	}
	if len(out) > 0 {
		if part := strings.TrimSpace(s[start:]); part != "" {
			out = append(out, strings.Trim(part, "()"))
		}
	}
	return out
}

// clause pairs a parsed query with the boolean modifier that preceded it.
type clause struct {
	q    Query
	req  bool
	not  bool
}

// scanClauses splits on whitespace outside quotes and parses each clause.
func scanClauses(s string) []clause {
	var out []clause
	var raw strings.Builder
	flush := func() {
		t := strings.TrimSpace(raw.String())
		raw.Reset()
		if t != "" {
			out = append(out, parseClause(t))
		}
	}
	inQuote := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '"' {
			inQuote = !inQuote
			raw.WriteByte(c)
			continue
		}
		if !inQuote && (c == ' ' || c == '\t' || c == '\n') {
			flush()
			continue
		}
		raw.WriteByte(c)
	}
	flush()
	return out
}

func parseClause(t string) clause {
	c := clause{}
	if strings.HasPrefix(t, "-") {
		c.not = true
		t = t[1:]
	} else if strings.HasPrefix(t, "+") {
		c.req = true
		t = t[1:]
	}
	field := ""
	if i := strings.Index(t, ":"); i > 0 && !strings.HasPrefix(t, "http") {
		field = t[:i]
		t = t[i+1:]
		if strings.HasPrefix(t, "\"") && strings.HasSuffix(t, "\"") && len(t) >= 2 {
			t = t[1 : len(t)-1]
		}
	}
	if field != "" && strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
		c.q = Query{Kind: "range", Field: field, Range: parseRange(t)}
		return c
	}
	boost := 1.0
	if i := strings.LastIndex(t, "^"); i > 0 {
		if b, err := strconv.ParseFloat(t[i+1:], 64); err == nil {
			boost = b
			t = t[:i]
		}
	}
	if strings.HasPrefix(t, "\"") && strings.HasSuffix(t, "\"") && len(t) >= 2 {
		c.q = Query{Kind: "phrase", Field: field, Text: t[1 : len(t)-1], Boost: boost}
		return c
	}
	if strings.HasSuffix(t, "*") || strings.ContainsAny(t, "*?") {
		c.q = Query{Kind: "wildcard", Field: field, Value: t, Boost: boost}
		return c
	}
	if i := strings.LastIndex(t, "~"); i > 0 {
		if n, err := strconv.Atoi(t[i+1:]); err == nil {
			c.q = Query{Kind: "fuzzy", Field: field, Value: t[:i], Fuzziness: n, Boost: boost}
			return c
		}
	}
	c.q = Query{Kind: "match", Field: field, Text: t, Boost: boost}
	return c
}

func parseRange(t string) Range {
	t = strings.TrimSuffix(strings.TrimPrefix(t, "["), "]")
	parts := strings.SplitN(strings.ToUpper(t), " TO ", 2)
	var r Range
	if len(parts) == 2 {
		if s := strings.TrimSpace(parts[0]); s != "*" && s != "" {
			if v, err := strconv.ParseFloat(s, 64); err == nil {
				r.Gte = &v
			}
		}
		if s := strings.TrimSpace(parts[1]); s != "*" && s != "" {
			if v, err := strconv.ParseFloat(s, 64); err == nil {
				r.Lte = &v
			}
		}
	}
	return r
}

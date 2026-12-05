package archive

import (
	"errors"
	"strings"
	"unicode"
)

const (
	MaxQueryBytes = 512
	MaxQueryTerms = 32
)

var ErrQueryTooLong = errors.New("search query too long")

// FTSQuery turns user input into a safe FTS5 MATCH expression. The input is
// split into "quoted phrases" (an unterminated quote runs to the end) and
// whitespace-separated words; a word ending in * is a prefix term. Every
// term becomes a quoted FTS5 string with " and * removed, so FTS operators
// (AND, OR, NOT, NEAR), parentheses, ^, : and - are plain text; terms
// without a letter or digit are dropped. Terms are joined with spaces
// (implicit AND); at most MaxQueryTerms are kept. ok is false when no term
// remains.
func FTSQuery(input string) (expr string, ok bool, err error) {
	if len(input) > MaxQueryBytes {
		return "", false, ErrQueryTooLong
	}
	var terms []string
	add := func(raw string, prefix bool) {
		if len(terms) >= MaxQueryTerms {
			return
		}
		clean := strings.Join(strings.Fields(strings.NewReplacer(`"`, "", "*", "").Replace(raw)), " ")
		if !strings.ContainsFunc(clean, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
			return
		}
		term := `"` + clean + `"`
		if prefix {
			term += "*"
		}
		terms = append(terms, term)
	}

	rest := input
	for rest != "" {
		rest = strings.TrimLeftFunc(rest, unicode.IsSpace)
		if rest == "" {
			break
		}
		if rest[0] == '"' {
			phrase, after, _ := strings.Cut(rest[1:], `"`)
			add(phrase, false)
			rest = after
			continue
		}
		end := strings.IndexFunc(rest, func(r rune) bool { return unicode.IsSpace(r) || r == '"' })
		if end < 0 {
			end = len(rest)
		}
		word := rest[:end]
		add(word, strings.HasSuffix(word, "*"))
		rest = rest[end:]
	}
	if len(terms) == 0 {
		return "", false, nil
	}
	return strings.Join(terms, " "), true, nil
}

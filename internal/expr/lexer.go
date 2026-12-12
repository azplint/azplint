package expr

import (
	"unicode"
	"unicode/utf16"
)

type tokenKind int

const (
	tokEOF tokenKind = iota
	tokString
	tokNumber  // starts like a number: may turn out to be a version or invalid
	tokKeyword // function name, named value, property name, true/false
	tokPunct   // ( ) [ ] , . *
	tokBadString
)

type token struct {
	kind tokenKind
	raw  string // text as written
	str  string // value of a string literal
	pos  int    // 1-based position in UTF-16 code units, as the server reports it
}

// isWhitespace is Unicode White_Space, as the server's lexer and trim()
// have it: no-break and ideographic spaces and line separators count;
// U+180E, U+200B, U+FEFF and U+001C-U+001F don't.
func isWhitespace(c rune) bool { return unicode.IsSpace(c) }

func isPunct(c rune) bool {
	switch c {
	case '(', ')', '[', ']', ',', '.':
		return true
	}
	return false
}

// lex splits an expression into tokens.
func lex(src string) []token {
	runes := []rune(src)
	// pos[i] is the 1-based UTF-16 position of runes[i].
	pos := make([]int, len(runes)+1)
	p := 1
	for i, r := range runes {
		pos[i] = p
		p += utf16.RuneLen(r)
	}
	pos[len(runes)] = p

	var toks []token
	i := 0
	for i < len(runes) {
		c := runes[i]
		start := i
		switch {
		case isWhitespace(c):
			i++

		case c == '\'':
			// 'text', with '' for a quote.
			i++
			var s []rune
			closed := false
			for i < len(runes) && !closed {
				switch {
				case runes[i] != '\'':
					s = append(s, runes[i])
					i++
				case i+1 == len(runes) || runes[i+1] != '\'':
					// A single quote closes the string.
					closed = true
					i++
				default:
					// '' is a quote in the text.
					s = append(s, '\'')
					i += 2
				}
			}
			kind := tokString
			if !closed {
				kind = tokBadString
			}
			toks = append(toks, token{kind: kind, raw: string(runes[start:i]), str: string(s), pos: pos[start]})

		case c == '-' || (c >= '0' && c <= '9') || (c == '.' && numberMayStart(toks)):
			// Read up to whitespace or punctuation, but keep '.': numbers and
			// versions contain it. Anything else stays in the token too (1e3,
			// 1-2, 1*), so that the error names all of it, as the server's does.
			i++
			for i < len(runes) && !isWhitespace(runes[i]) && (runes[i] == '.' || !isPunct(runes[i])) {
				i++
			}
			toks = append(toks, token{kind: tokNumber, raw: string(runes[start:i]), pos: pos[start]})

		case isPunct(c) || c == '*':
			// '*' is a token only where one starts: it is the wildcard in
			// .* and [*]. Inside a name or number (true*, 1*) it is part
			// of that token.
			i++
			toks = append(toks, token{kind: tokPunct, raw: string(c), pos: pos[start]})

		default:
			i++
			for i < len(runes) && !isWhitespace(runes[i]) && !isPunct(runes[i]) {
				i++
			}
			toks = append(toks, token{kind: tokKeyword, raw: string(runes[start:i]), pos: pos[start]})
		}
	}
	return append(toks, token{kind: tokEOF, pos: pos[len(runes)]})
}

// numberMayStart reports whether a '.' starts a number (".5") rather than
// dereferencing a property. After a value, '.' is always a dereference, even
// after a literal, where the parser then rejects it.
func numberMayStart(toks []token) bool {
	if len(toks) == 0 {
		return true
	}
	last := toks[len(toks)-1]
	return last.kind == tokPunct && (last.raw == "(" || last.raw == "[" || last.raw == ",")
}

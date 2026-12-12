package expr

import (
	"slices"
	"testing"
)

func TestLex(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []token // without the final tokEOF
		end  int     // position of tokEOF
	}{
		{"empty", "", nil, 1},
		{"only spaces", "  ", nil, 3},

		{"function call", "eq(1, 'a')", []token{
			{kind: tokKeyword, raw: "eq", pos: 1},
			{kind: tokPunct, raw: "(", pos: 3},
			{kind: tokNumber, raw: "1", pos: 4},
			{kind: tokPunct, raw: ",", pos: 5},
			{kind: tokString, raw: "'a'", str: "a", pos: 7},
			{kind: tokPunct, raw: ")", pos: 10},
		}, 11},

		// Strings.
		{"empty string", "''", []token{{kind: tokString, raw: "''", pos: 1}}, 3},
		{"quote in a string", "'it''s'", []token{{kind: tokString, raw: "'it''s'", str: "it's", pos: 1}}, 8},
		{"only a quote in a string", "''''", []token{{kind: tokString, raw: "''''", str: "'", pos: 1}}, 5},
		{"punctuation in a string", "'a, b)'", []token{{kind: tokString, raw: "'a, b)'", str: "a, b)", pos: 1}}, 8},
		{"unclosed string", "'abc", []token{{kind: tokBadString, raw: "'abc", str: "abc", pos: 1}}, 5},

		// Numbers keep their dots. Whether the text is a number, a version or
		// an error is decided later.
		{"version", "1.2.3", []token{{kind: tokNumber, raw: "1.2.3", pos: 1}}, 6},
		{"leading point", ".5", []token{{kind: tokNumber, raw: ".5", pos: 1}}, 3},
		{"negative", "-.5", []token{{kind: tokNumber, raw: "-.5", pos: 1}}, 4},
		{"exponent", "1e3", []token{{kind: tokNumber, raw: "1e3", pos: 1}}, 4},
		{"no subtraction", "1-2", []token{{kind: tokNumber, raw: "1-2", pos: 1}}, 4},
		{"leading point in an argument", "f(.5)", []token{
			{kind: tokKeyword, raw: "f", pos: 1},
			{kind: tokPunct, raw: "(", pos: 2},
			{kind: tokNumber, raw: ".5", pos: 3},
			{kind: tokPunct, raw: ")", pos: 5},
		}, 6},

		// After a value, '.' reads a property.
		{"property", "a.b", []token{
			{kind: tokKeyword, raw: "a", pos: 1},
			{kind: tokPunct, raw: ".", pos: 2},
			{kind: tokKeyword, raw: "b", pos: 3},
		}, 4},
		{"point after a name", "a.5", []token{
			{kind: tokKeyword, raw: "a", pos: 1},
			{kind: tokPunct, raw: ".", pos: 2},
			{kind: tokNumber, raw: "5", pos: 3},
		}, 4},

		// '*' is a token of its own only where a token starts.
		{"wildcard", "a[*]", []token{
			{kind: tokKeyword, raw: "a", pos: 1},
			{kind: tokPunct, raw: "[", pos: 2},
			{kind: tokPunct, raw: "*", pos: 3},
			{kind: tokPunct, raw: "]", pos: 4},
		}, 5},
		{"star before a name", "*true", []token{
			{kind: tokPunct, raw: "*", pos: 1},
			{kind: tokKeyword, raw: "true", pos: 2},
		}, 6},
		{"star after a name", "true*", []token{{kind: tokKeyword, raw: "true*", pos: 1}}, 6},
		{"star after a number", "1*", []token{{kind: tokNumber, raw: "1*", pos: 1}}, 3},

		// Other symbols are read like a name; the parser rejects them.
		{"unknown symbols", "a && b", []token{
			{kind: tokKeyword, raw: "a", pos: 1},
			{kind: tokKeyword, raw: "&&", pos: 3},
			{kind: tokKeyword, raw: "b", pos: 6},
		}, 7},

		// Whitespace is Unicode's: a no-break space separates tokens, a
		// zero-width space doesn't.
		{"no-break space", "a\u00a0b", []token{
			{kind: tokKeyword, raw: "a", pos: 1},
			{kind: tokKeyword, raw: "b", pos: 3},
		}, 4},
		{"zero-width space", "a\u200bb", []token{{kind: tokKeyword, raw: "a\u200bb", pos: 1}}, 4},

		// Positions count UTF-16 code units: U+1F600 takes two.
		{"position after an emoji", "'\U0001F600' b", []token{
			{kind: tokString, raw: "'\U0001F600'", str: "\U0001F600", pos: 1},
			{kind: tokKeyword, raw: "b", pos: 6},
		}, 7},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want := append(slices.Clone(tt.want), token{kind: tokEOF, pos: tt.end})
			if got := lex(tt.src); !slices.Equal(got, want) {
				t.Errorf("lex(%q)\n got %+v\nwant %+v", tt.src, got, want)
			}
		})
	}
}

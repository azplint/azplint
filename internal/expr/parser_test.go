package expr

import (
	"errors"
	"testing"
)

// What the cases in cases/expr don't reach yet.

func TestLiterals(t *testing.T) {
	tests := []struct {
		src  string
		kind Kind
		want string
	}{
		{"'it''s'", KindString, "it's"},
		{"''", KindString, ""},
		{"'42'", KindString, "42"},
		{"TRUE", KindBoolean, "True"},
		{"false", KindBoolean, "False"},
		{"1.2", KindNumber, "1.2"},
		{"1.2.3", KindVersion, "1.2.3"},
	}
	for _, tt := range tests {
		e, err := Parse(tt.src)
		if err != nil {
			t.Errorf("Parse(%q): %v", tt.src, err)
			continue
		}
		v, err := e.Evaluate()
		if err != nil {
			t.Errorf("Evaluate(%q): %v", tt.src, err)
			continue
		}
		if got, _ := v.AsString(); v.Kind() != tt.kind || got != tt.want {
			t.Errorf("%q = kind %d, %q; want kind %d, %q", tt.src, v.Kind(), got, tt.kind, tt.want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct {
		src   string
		err   ServerError
		token string
		pos   int
	}{
		{"'abc", ErrUnrecognizedValue, "'abc", 1},
		{"1.+5", ErrUnrecognizedValue, "1.+5", 1},
		{"(1)", ErrUnexpectedSymbol, "(", 1},
		{"1 2", ErrUnexpectedSymbol, "2", 3},
		{"1 1e3", ErrUnrecognizedValue, "1e3", 3},
		{"not", ErrExpectedOpenParen, "not", 1},
		{"not(", ErrUnclosedFunction, "not", 1},
		{"and(true, not(false)", ErrUnclosedFunction, "and", 1},
		{"not(true false)", ErrUnexpectedSymbol, "false", 10},
		{"not(true)[", ErrUnclosedIndexer, "[", 10},
		{"not(true)[1", ErrUnclosedIndexer, "[", 10},
		{"not(true)[1 2]", ErrUnexpectedSymbol, "2", 13},
		{"not(true)[]", ErrUnexpectedSymbol, "]", 11},
		// An unknown name is reported only when the syntax is right.
		{"foo", ErrUnrecognizedValue, "foo", 1},
		{"foo(1)", ErrUnrecognizedValue, "foo", 1},
		{"foo(", ErrUnclosedFunction, "foo", 1},
		{"foo)", ErrUnexpectedSymbol, ")", 4},
	}
	for _, tt := range tests {
		_, err := Parse(tt.src)
		var pe *ParseError
		if !errors.As(err, &pe) {
			t.Errorf("Parse(%q): got %v, want a ParseError", tt.src, err)
			continue
		}
		want := ParseError{Err: tt.err, Token: tt.token, Pos: tt.pos, Expr: tt.src}
		if *pe != want {
			t.Errorf("Parse(%q): got %v, want %v", tt.src, pe, &want)
		}
	}

	if _, err := Parse(""); err != ErrExpressionExpected {
		t.Errorf("Parse of an empty expression: got %v, want %v", err, ErrExpressionExpected)
	}
}

func TestNotImplemented(t *testing.T) {
	for _, src := range []string{"format('a')", "parameters.x", "not(true).x", "not(true)[*]"} {
		_, err := evalToString(src)
		if _, ok := errors.AsType[*NotImplementedError](err); !ok {
			t.Errorf("%q: got %v, want a NotImplementedError", src, err)
		}
	}
}

package expr

import (
	"errors"
	"strings"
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
		e, err := Parse(tt.src, ParseOptions{})
		if err != nil {
			t.Errorf("Parse(%q): %v", tt.src, err)
			continue
		}
		v, err := e.Evaluate(&Context{})
		if err != nil {
			t.Errorf("Evaluate(%q): %v", tt.src, err)
			continue
		}
		if got, _ := v.AsString(); v.Kind() != tt.kind || got != tt.want {
			t.Errorf("%q = kind %d, %q; want kind %d, %q", tt.src, v.Kind(), got, tt.kind, tt.want)
		}
	}
}

func TestSubstringCutsPair(t *testing.T) {
	for _, src := range []string{"substring('😀', 0, 1)", "substring('😀', 1)", "substring('a😀b', 2, 1)"} {
		e, err := Parse(src, ParseOptions{})
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.Evaluate(&Context{})
		if _, ok := errors.AsType[*NotImplementedError](err); !ok {
			t.Errorf("%s: got error %v, want a NotImplementedError", src, err)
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
		_, err := Parse(tt.src, ParseOptions{})
		pe, ok := errors.AsType[*ParseError](err)
		if !ok {
			t.Errorf("Parse(%q): got %v, want a ParseError", tt.src, err)
			continue
		}
		want := ParseError{Err: tt.err, Token: tt.token, Pos: tt.pos, Expr: tt.src}
		if *pe != want {
			t.Errorf("Parse(%q): got %v, want %v", tt.src, pe, &want)
		}
	}

	if _, err := Parse("", ParseOptions{}); err != ErrExpressionExpected {
		t.Errorf("Parse of an empty expression: got %v, want %v", err, ErrExpressionExpected)
	}
}

// The server's answers for conditions of jobs and for $[ ] in variables.
func TestRuntimeFunctions(t *testing.T) {
	tests := []struct {
		name string
		fns  map[string]*function
		src  string
		want string // the error without its position, "" for none
	}{
		{"condition", ConditionFunctions, "always()", ""},
		{"condition", ConditionFunctions, "or(failed(), always())", ""},
		{"condition", ConditionFunctions, "not(canceled())", ""},
		{"condition", ConditionFunctions, "failed('a', 'b')", ""},
		{"condition", ConditionFunctions, "succeeded('a', 'b', 'c')", ""},
		{"condition", ConditionFunctions, "succeeded('a').x", ""},
		{"condition", ConditionFunctions, "succeededOrFailed('a')", ""},
		{"condition", ConditionFunctions, "always(1)", "Unexpected symbol: ')'. Located at position 9"},
		{"condition", ConditionFunctions, "canceled(1)", "Unexpected symbol: ')'. Located at position 11"},
		{"condition", ConditionFunctions, "always(1, 2)", "Unexpected symbol: ','. Located at position 9"},
		{"condition", ConditionFunctions, "always(1 2)", "Unexpected symbol: '2'. Located at position 10"},
		{"condition", ConditionFunctions, "eq(counter('a', 1), 1)", "Unrecognized value: 'counter'. Located at position 4"},
		// An unknown name is reported as soon as it is read.
		{"condition", ConditionFunctions, "succeeded() && true", "Unrecognized value: '&&'. Located at position 13"},
		{"condition", ConditionFunctions, "succeeded() true", "Unexpected symbol: 'true'. Located at position 13"},
		{"condition", ConditionFunctions, "succeeded() eq(1, 1)", "Unexpected symbol: 'eq'. Located at position 13"},
		{"condition", ConditionFunctions, "foo && bar", "Unrecognized value: 'foo'. Located at position 1"},
		{"condition", ConditionFunctions, "foo(", "Unrecognized value: 'foo'. Located at position 1"},
		{"condition", ConditionFunctions, "eq(foo,)", "Unrecognized value: 'foo'. Located at position 4"},
		{"condition", ConditionFunctions, "1 2 foo", "Unexpected symbol: '2'. Located at position 3"},

		{"variable", VariableRuntimeFunctions, "counter()", ""},
		{"variable", VariableRuntimeFunctions, "counter('a')", ""},
		{"variable", VariableRuntimeFunctions, "format('{0}', counter('a', 1))", ""},
		{"variable", VariableRuntimeFunctions, "counter(1, 2, 3)", "Unexpected symbol: ','. Located at position 13"},
		{"variable", VariableRuntimeFunctions, "always()", "Unrecognized value: 'always'. Located at position 1"},
		{"variable", VariableRuntimeFunctions, "succeeded('a', 'b')", "Unrecognized value: 'succeeded'. Located at position 1"},
		{"variable", VariableRuntimeFunctions, "foo(", "Unrecognized value: 'foo'. Located at position 1"},
		{"variable", VariableRuntimeFunctions, "true == 1", "Unrecognized value: '=='. Located at position 6"},

		{"template", nil, "counter()", "Unrecognized value: 'counter'. Located at position 1"},
	}
	for _, tt := range tests {
		_, err := Parse(tt.src, ParseOptions{Functions: tt.fns})
		got := ""
		if err != nil {
			got, _, _ = strings.Cut(err.Error(), " within expression: ")
		}
		if got != tt.want {
			t.Errorf("%s: Parse(%q): got error %q, want %q", tt.name, tt.src, got, tt.want)
		}
	}
}

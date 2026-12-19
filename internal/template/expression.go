package template

import (
	"fmt"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/expr"
)

// What ${{ }} is in the text of a scalar: ordinary expressions, and directives
// such as if and each, which stand in keys.

// The tags of scalars whose text is a value and not a template: "${{" in it
// means nothing. A tag in a file can't have a space.
const (
	literalTag   = expr.LiteralTag  // was ${{ 'text' }}, a single string
	evaluatedTag = "evaluated text" // the result of any other expression
)

// hasExpression reports whether the scalar n has ${{ }} to evaluate.
func hasExpression(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && n.Tag != literalTag && n.Tag != evaluatedTag && strings.Contains(n.Value, "${{")
}

// part is a piece of a scalar: text, or an expression without its braces and
// the whitespace inside them.
type part struct {
	text         string
	isExpression bool
}

// split splits the text of a scalar into parts. A }} inside a string of the
// expression doesn't close it.
func split(s string) ([]part, error) {
	var parts []part
	for s != "" {
		before, after, found := strings.Cut(s, "${{")
		if before != "" {
			parts = append(parts, part{text: before})
		}
		if !found {
			break
		}
		end := closingBraces(after)
		if end < 0 {
			return nil, serverErrorf("The expression is not closed. An unescaped ${{ sequence was found, but the closing }} sequence was not found.")
		}
		text := strings.TrimSpace(after[:end])
		if text == "" {
			return nil, expr.ErrExpressionExpected
		}
		parts = append(parts, part{text: text, isExpression: true})
		s = after[end+len("}}"):]
	}
	return parts, nil
}

// closingBraces returns the index of the first }} outside a string, or -1.
func closingBraces(s string) int {
	inString := false
	for i := range len(s) {
		if s[i] == '\'' {
			inString = !inString // '' in a string leaves it and enters it again
		} else if !inString && strings.HasPrefix(s[i:], "}}") {
			return i
		}
	}
	return -1
}

// wholeExpression returns the expression of a scalar that is one ${{ }} and
// nothing else.
func wholeExpression(n *yaml.Node) (string, bool) {
	if !hasExpression(n) {
		return "", false
	}
	parts, err := split(n.Value)
	if err != nil || len(parts) != 1 {
		return "", false
	}
	return parts[0].text, true
}

// A directive is an expression that says what to do with the value of its key:
// ${{ if condition }}.
type directive struct {
	name   string // if, elseif, else, each or insert
	params []string
}

// directives are the names, in the order the server tries them, and how many
// parameters each has: "each item in list" has three.
var directives = []struct {
	name   string
	params int
}{{"insert", 0}, {"each", 3}, {"if", 1}, {"elseif", 1}, {"else", 0}}

// parseDirective returns the directive an expression is, or nil for an
// ordinary one.
func parseDirective(text string) (*directive, error) {
	for _, d := range directives {
		rest, ok := strings.CutPrefix(text, d.name)
		if !ok || rest != "" && strings.TrimLeftFunc(rest, unicode.IsSpace) == rest {
			continue
		}
		params := splitParams(rest)
		if len(params) == d.params {
			return &directive{name: d.name, params: params}, nil
		}
		if d.name == "if" {
			return nil, nil // an ordinary expression, which then has an error
		}
		return nil, serverErrorf("Exactly %d parameter(s) were expected following the directive '%s'. Actual parameter count: %d", d.params, d.name, len(params))
	}
	return nil, nil
}

// splitParams splits at whitespace that is outside strings and parentheses.
func splitParams(s string) []string {
	inString, parens := false, 0
	return strings.FieldsFunc(s, func(c rune) bool {
		switch {
		case c == '\'':
			inString = !inString
		case inString:
		case c == '(':
			parens++
		case c == ')':
			parens--
		}
		return !inString && parens == 0 && unicode.IsSpace(c)
	})
}

// keyDirective returns the directive in a key, or nil.
func keyDirective(key *yaml.Node) *directive {
	text, ok := wholeExpression(key)
	if !ok {
		return nil
	}
	d, _ := parseDirective(text) // checkSyntax has reported the error
	return d
}

// replaceLiterals replaces every scalar that is ${{ 'text' }} with its text, as
// the server does while it reads a file.
func replaceLiterals(n *yaml.Node) {
	for _, c := range n.Content {
		replaceLiterals(c)
	}
	text, ok := wholeExpression(n)
	if !ok {
		return
	}
	e, err := expr.Parse(text, expr.ParseOptions{SyntaxOnly: true})
	if err != nil {
		return
	}
	if s, ok := e.StringLiteral(); ok {
		n.Value, n.Tag, n.Style = s, literalTag, 0
	}
}

// checkSyntax lists the syntax errors of every expression in n and under it.
func (env *Env) checkSyntax(n *yaml.Node) errList {
	var errs errList
	if n.Kind == yaml.ScalarNode {
		errs.add(env.checkScalar(n, false))
	}
	for i, c := range n.Content {
		if n.Kind == yaml.MappingNode && i%2 == 0 {
			errs.add(env.checkScalar(c, true))
		} else {
			errs = append(errs, env.checkSyntax(c)...)
		}
	}
	return errs
}

// checkScalar checks the syntax of the expressions in a scalar.
func (env *Env) checkScalar(n *yaml.Node, isKey bool) error {
	if !hasExpression(n) {
		return nil
	}
	parts, err := split(n.Value)
	if err != nil {
		return env.errorAt(n, err)
	}
	for _, p := range parts {
		if !p.isExpression {
			continue
		}
		d, err := parseDirective(p.text)
		if err != nil {
			return env.errorAt(n, err)
		}
		if d == nil {
			err = checkExpression(p.text)
		} else if len(parts) > 1 {
			err = serverErrorf("The directive '%s' is not allowed in this context. Directives are not supported for expressions that are embedded within a string. Directives are only supported when the entire value is an expression.", d.name)
		} else if !isKey {
			err = serverErrorf(msgUnexpectedValue, n.Value)
		} else {
			err = d.check()
		}
		if err != nil {
			return env.errorAt(n, err)
		}
	}
	return nil
}

func checkExpression(text string) error {
	_, err := expr.Parse(text, expr.ParseOptions{SyntaxOnly: true})
	return err
}

// check checks the parameters of a directive.
func (d *directive) check() error {
	switch d.name {
	case "if", "elseif":
		return checkExpression(d.params[0])
	case "each":
		name, in, list := d.params[0], d.params[1], d.params[2]
		if in != "in" {
			return serverErrorf("The value '%s' is unexpected. The expected format of an 'each' expression is: ${ each <identifier> in <value> }", in)
		}
		if !identifierRE.MatchString(name) {
			return serverErrorf("The value '%s' is not a valid identifier. Identifiers must start with a-z, A-Z, or _ and may only be followed by a-z, A-Z, 0-9, or _.", name)
		}
		if strings.EqualFold(name, "true") || strings.EqualFold(name, "false") || name == "_" {
			return serverErrorf("The identifier '%s' is a reserved name and may not be used", name)
		}
		return checkExpression(list)
	}
	return nil
}

// notAllowed is the error for the expression in n where the server takes none.
func (env *Env) notAllowed(n *yaml.Node) error {
	if d := keyDirective(n); d == nil {
		if err := env.checkScalar(n, false); err != nil {
			return err
		}
	}
	return env.errorf(n, msgNotAllowed)
}

// escape writes text in a format string literal.
var escape = strings.NewReplacer("{", "{{", "}", "}}", "'", "''")

// asFormat returns the format() call that stands for a scalar with text and
// expressions: a${{ b }} is format('a{0}', b). The server evaluates that, and
// its errors show it.
func asFormat(parts []part) string {
	var format, args strings.Builder
	n := 0
	for _, p := range parts {
		if !p.isExpression {
			format.WriteString(escape.Replace(p.text))
			continue
		}
		fmt.Fprintf(&format, "{%d}", n)
		args.WriteString(", ")
		args.WriteString(p.text)
		n++
	}
	return "format('" + format.String() + "'" + args.String() + ")"
}

// Expressions gives the ${{ }} expressions written in s, the text of a key or
// a value as a file has it: for if and elseif the condition, for each the
// list. Text the server can't split gives none.
func Expressions(s string) []string {
	parts, err := split(s)
	if err != nil {
		return nil
	}
	var out []string
	for _, p := range parts {
		if !p.isExpression {
			continue
		}
		d, err := parseDirective(p.text)
		switch {
		case err != nil:
		case d == nil:
			out = append(out, p.text)
		case d.name == "if" || d.name == "elseif":
			out = append(out, d.params[0])
		case d.name == "each":
			out = append(out, d.params[2])
		}
	}
	return out
}

package expr

import "strings"

type node any

type literalNode struct{ v Value }

// Expression is a parsed expression.
type Expression struct {
	src  string
	root node
}

type parser struct {
	src  string
	toks []token
	i    int
}

// Parse parses an expression, the text between ${{ and }} without the
// surrounding whitespace.
func Parse(src string) (*Expression, error) {
	p := &parser{src: src, toks: lex(src)}
	root, err := p.parseValue()
	if err != nil {
		return nil, err
	}
	if t := p.peek(); t.kind != tokEOF {
		return nil, p.errorAt(ErrUnexpectedSymbol, t)
	}
	return &Expression{src: src, root: root}, nil
}

func (p *parser) peek() token { return p.toks[p.i] }

func (p *parser) next() token {
	t := p.toks[p.i]
	if t.kind != tokEOF {
		p.i++
	}
	return t
}

func (p *parser) errorAt(err ServerError, t token) *ParseError {
	// A malformed number is reported as such wherever it stands:
	// "1 1e3" is an unrecognized '1e3', but "1 2" an unexpected '2'.
	if err == ErrUnexpectedSymbol && t.kind == tokNumber && !validNumberToken(t.raw) {
		err = ErrUnrecognizedValue
	}
	return &ParseError{Err: err, Token: t.raw, Pos: t.pos, Expr: p.src}
}

func validNumberToken(s string) bool {
	if _, ok := parseNumberLiteral(s); ok {
		return true
	}
	_, ok := parseVersionLiteral(s)
	return ok
}

// parseVersionLiteral parses a version written in an expression. It has at
// least three parts: 1.2 is a number and 1.+2 nothing, although the string
// '1.+2' converts to a version.
func parseVersionLiteral(s string) (Version, bool) {
	if strings.Count(s, ".") < 2 {
		return Version{}, false
	}
	return parseVersion(s)
}

func (p *parser) parseValue() (node, error) {
	t := p.next()
	switch t.kind {
	case tokEOF:
		return nil, ErrExpressionExpected

	case tokString:
		return literalNode{Str(t.str)}, nil

	case tokBadString:
		return nil, p.errorAt(ErrUnrecognizedValue, t)

	case tokNumber:
		if n, ok := parseNumberLiteral(t.raw); ok {
			return literalNode{Num(n)}, nil
		}
		if v, ok := parseVersionLiteral(t.raw); ok {
			return literalNode{Ver(v)}, nil
		}
		return nil, p.errorAt(ErrUnrecognizedValue, t)

	case tokKeyword:
		if strings.EqualFold(t.raw, "true") || strings.EqualFold(t.raw, "false") {
			return literalNode{Bool(strings.EqualFold(t.raw, "true"))}, nil
		}
		return nil, &NotImplementedError{What: t.raw}

	default:
		return nil, p.errorAt(ErrUnexpectedSymbol, t)
	}
}

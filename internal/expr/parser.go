package expr

import "strings"

type node any

type literalNode struct{ v Value }

type callNode struct {
	fn   *function
	args []node
}

// indexNode is target[index].
type indexNode struct{ target, index node }

// Expression is a parsed expression.
type Expression struct {
	src  string
	root node
}

type parser struct {
	src  string
	toks []token
	i    int
	// unknown is the first unknown name. The server reports it only if the
	// rest of the expression has no syntax error: "foo(" is an unclosed
	// function, "foo)" an unexpected ')'.
	unknown *ParseError
}

// unknownNode stands for an unknown name while the rest is parsed.
type unknownNode struct{}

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
	if p.unknown != nil {
		return nil, p.unknown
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

func (p *parser) isPunct(t token, s string) bool { return t.kind == tokPunct && t.raw == s }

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
		if strings.EqualFold(t.raw, "parameters") || strings.EqualFold(t.raw, "variables") {
			return nil, &NotImplementedError{What: t.raw}
		}
		if lookupFunction(TemplateFunctions, t.raw) != nil {
			if !p.isPunct(p.peek(), "(") {
				return nil, p.errorAt(ErrExpectedOpenParen, t)
			}
			return p.parseCall(t)
		}
		if p.unknown == nil {
			p.unknown = p.errorAt(ErrUnrecognizedValue, t)
		}
		if p.isPunct(p.peek(), "(") {
			return p.parseCall(t)
		}
		return p.parsePostfix(unknownNode{})

	default:
		return nil, p.errorAt(ErrUnexpectedSymbol, t)
	}
}

// parseCall parses name( args ). The number of arguments is checked here, so
// a missing or extra argument is a syntax error at the ')' or ',' where it
// shows, as on the server.
func (p *parser) parseCall(name token) (node, error) {
	fn := lookupFunction(TemplateFunctions, name.raw)
	if fn == nil {
		fn = &function{min: 0, max: -1} // unknown: any number of arguments
	}
	p.next() // (
	call := callNode{fn: fn}
	if t := p.peek(); p.isPunct(t, ")") {
		if fn.min > 0 {
			return nil, p.errorAt(ErrUnexpectedSymbol, t)
		}
		p.next()
		return p.parsePostfix(call)
	}
	for {
		arg, err := p.parseValue()
		if err == ErrExpressionExpected {
			return nil, p.errorAt(ErrUnclosedFunction, name)
		}
		if err != nil {
			return nil, err
		}
		call.args = append(call.args, arg)

		t := p.next()
		switch {
		case t.kind == tokEOF:
			return nil, p.errorAt(ErrUnclosedFunction, name)
		case p.isPunct(t, ","):
			if fn.max >= 0 && len(call.args) == fn.max {
				return nil, p.errorAt(ErrUnexpectedSymbol, t)
			}
		case p.isPunct(t, ")"):
			if len(call.args) < fn.min {
				return nil, p.errorAt(ErrUnexpectedSymbol, t)
			}
			return p.parsePostfix(call)
		default:
			return nil, p.errorAt(ErrUnexpectedSymbol, t)
		}
	}
}

// parsePostfix parses .name and [index] after a name or a call.
func (p *parser) parsePostfix(target node) (node, error) {
	for {
		open := p.peek()
		if p.isPunct(open, ".") {
			return nil, &NotImplementedError{What: open.raw}
		}
		if !p.isPunct(open, "[") {
			return target, nil
		}
		p.next()
		if star := p.peek(); p.isPunct(star, "*") {
			return nil, &NotImplementedError{What: star.raw}
		}
		index, err := p.parseValue()
		if err == ErrExpressionExpected {
			return nil, p.errorAt(ErrUnclosedIndexer, open)
		}
		if err != nil {
			return nil, err
		}
		end := p.next()
		if end.kind == tokEOF {
			return nil, p.errorAt(ErrUnclosedIndexer, open)
		}
		if !p.isPunct(end, "]") {
			return nil, p.errorAt(ErrUnexpectedSymbol, end)
		}
		target = indexNode{target: target, index: index}
	}
}

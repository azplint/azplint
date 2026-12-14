package expr

import (
	"slices"
	"strings"
)

type node any

type literalNode struct{ v Value }

// namedValueNode is parameters, variables and the like.
type namedValueNode struct{ name string }

type callNode struct {
	fn   *function
	args []node
}

// propertyNode is target.name.
type propertyNode struct {
	target node
	name   string
}

// indexNode is target[index].
type indexNode struct{ target, index node }

// wildcardNode is target.* or target[*]: every item of an array or value of
// an object.
type wildcardNode struct{ target node }

// Expression is a parsed expression.
type Expression struct {
	src  string
	root node
}

// ParseOptions say which names an expression may use.
type ParseOptions struct {
	// NamedValues are the names that can start a reference, such as
	// "parameters" and "variables". Matched without regard to case.
	NamedValues []string
	// Functions are the functions a runtime expression can call:
	// ConditionFunctions or VariableRuntimeFunctions. Nil is for ${{ }},
	// with TemplateFunctions.
	Functions map[string]*function
	// SyntaxOnly checks the syntax alone: an unknown name is no error, though
	// a function must have the right number of arguments. The result can't be
	// evaluated.
	SyntaxOnly bool
}

type parser struct {
	src  string
	toks []token
	i    int
	opts ParseOptions
	// depth is the number of function calls and indexes open around the
	// value being parsed.
	depth int
	// runtime: the expression is a condition or $[ ]. The server reports an
	// unknown name there as soon as it reads it. In ${{ }} it checks the
	// syntax of the whole expression first: "foo(" is an unclosed function,
	// and "1 foo" an unexpected 'foo'.
	runtime bool
	// unknown is the first unknown name in ${{ }}, kept until the rest is
	// parsed.
	unknown *ParseError
}

// unknownNode stands for an unknown name while the rest is parsed.
type unknownNode struct{}

// Parse parses an expression, the text between ${{ and }} without the
// surrounding whitespace.
func Parse(src string, opts ParseOptions) (*Expression, error) {
	if utf16Len(src) > MaxExpressionLength {
		return nil, &LimitError{What: "length", Limit: MaxExpressionLength}
	}
	runtime := opts.Functions != nil
	if !runtime {
		opts.Functions = TemplateFunctions
	}
	if opts.SyntaxOnly {
		opts.NamedValues = nil
	}
	p := &parser{src: src, toks: lex(src), opts: opts, runtime: runtime}
	root, err := p.parseValue()
	if err != nil {
		return nil, err
	}
	if t := p.peek(); t.kind != tokEOF {
		return nil, p.errorAt(ErrUnexpectedSymbol, t)
	}
	if p.unknown != nil && !opts.SyntaxOnly {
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
	// So is an unknown name in a runtime expression, such as the && of
	// "succeeded() && true".
	if err == ErrUnexpectedSymbol && t.kind == tokKeyword && p.runtime && !p.knownName(t.raw) {
		err = ErrUnrecognizedValue
	}
	return &ParseError{Err: err, Token: t.raw, Pos: t.pos, Expr: p.src}
}

// knownName reports whether s is a boolean, a named value or a function.
func (p *parser) knownName(s string) bool {
	_, isBool := parseBool(s)
	_, isNamedValue := p.namedValue(s)
	return isBool || isNamedValue || lookupFunction(p.opts.Functions, s) != nil
}

func parseBool(s string) (value, ok bool) {
	value = equalFoldOrdinal(s, "true")
	return value, value || equalFoldOrdinal(s, "false")
}

// namedValue returns the named value s refers to, as written in the options.
func (p *parser) namedValue(s string) (string, bool) {
	for _, name := range p.opts.NamedValues {
		if equalFoldOrdinal(name, s) {
			return name, true
		}
	}
	return "", false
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

// parenAtEnd reports whether the next tokens are '(' and the end. A named
// value is then "Unclosed function" (parameters(), while parameters(1) is
// an unexpected '('); a boolean isn't (true( is an unexpected '(').
func (p *parser) parenAtEnd() bool {
	return p.isPunct(p.peek(), "(") && p.toks[p.i+1].kind == tokEOF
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
		if b, ok := parseBool(t.raw); ok {
			return literalNode{Bool(b)}, nil
		}
		if name, ok := p.namedValue(t.raw); ok {
			if p.parenAtEnd() {
				return nil, p.errorAt(ErrUnclosedFunction, t)
			}
			return p.parsePostfix(namedValueNode{name: name})
		}
		if lookupFunction(p.opts.Functions, t.raw) != nil {
			if !p.isPunct(p.peek(), "(") {
				return nil, p.errorAt(ErrExpectedOpenParen, t)
			}
			return p.parseCall(t)
		}
		if p.runtime {
			return nil, p.errorAt(ErrUnrecognizedValue, t)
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
	fn := lookupFunction(p.opts.Functions, name.raw)
	if fn == nil {
		fn = &function{min: 0, max: -1} // unknown: any number of arguments
	}
	p.next() // (
	if err := p.enter(); err != nil {
		return nil, err
	}
	call := callNode{fn: fn}
	if t := p.peek(); p.isPunct(t, ")") {
		if fn.min > 0 {
			return nil, p.errorAt(ErrUnexpectedSymbol, t)
		}
		p.next()
		p.leave()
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
			if fn.max >= 0 && len(call.args) >= fn.max {
				return nil, p.errorAt(ErrUnexpectedSymbol, t)
			}
		case p.isPunct(t, ")"):
			// The second test is for functions without arguments: the ')' of
			// always(1) is unexpected, not the 1.
			if len(call.args) < fn.min || fn.max >= 0 && len(call.args) > fn.max {
				return nil, p.errorAt(ErrUnexpectedSymbol, t)
			}
			p.leave() // an index after the call isn't inside it
			return p.parsePostfix(call)
		default:
			return nil, p.errorAt(ErrUnexpectedSymbol, t)
		}
	}
}

// parsePostfix parses any number of .name, .*, [index] and [*] after a named
// value or a call.
func (p *parser) parsePostfix(target node) (node, error) {
	for {
		var err error
		switch t := p.peek(); {
		case p.isPunct(t, "."):
			target, err = p.parseProperty(target)
		case p.isPunct(t, "["):
			target, err = p.parseIndex(target)
		default:
			return target, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// parseProperty parses .name or .* after target.
func (p *parser) parseProperty(target node) (node, error) {
	dot := p.next()
	name := p.next()
	switch {
	case name.kind == tokEOF:
		return nil, p.errorAt(ErrExpectedPropertyName, dot)
	case p.isPunct(name, "*"):
		return wildcardNode{target: target}, nil
	case name.kind == tokKeyword && isIdentifier(name.raw):
		return propertyNode{target: target, name: name.raw}, nil
	default:
		// Not errorAt: even a malformed number is unexpected here, as in
		// parameters.-
		return nil, &ParseError{Err: ErrUnexpectedSymbol, Token: name.raw, Pos: name.pos, Expr: p.src}
	}
}

// parseIndex parses [index] or [*] after target.
func (p *parser) parseIndex(target node) (node, error) {
	open := p.next()
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()
	var result node
	if p.isPunct(p.peek(), "*") {
		p.next()
		result = wildcardNode{target: target}
	} else {
		index, err := p.parseValue()
		if err == ErrExpressionExpected {
			return nil, p.errorAt(ErrUnclosedIndexer, open)
		}
		if err != nil {
			return nil, err
		}
		result = indexNode{target: target, index: index}
	}
	end := p.next()
	if end.kind == tokEOF {
		return nil, p.errorAt(ErrUnclosedIndexer, open)
	}
	if !p.isPunct(end, "]") {
		return nil, p.errorAt(ErrUnexpectedSymbol, end)
	}
	return result, nil
}

// enter opens a function call or an index. The server allows 49 of them
// nested; the 50th is "Exceeded max expression depth 50".
func (p *parser) enter() error {
	p.depth++
	if p.depth >= MaxExpressionDepth {
		return &LimitError{What: "depth", Limit: MaxExpressionDepth}
	}
	return nil
}

func (p *parser) leave() { p.depth-- }

// isIdentifier reports whether s can be a property name after '.': ASCII
// letters, digits and '_', not starting with a digit. parameters.a-b and
// parameters.é are unexpected symbols; parameters['a-b'] works.
func isIdentifier(s string) bool {
	for i, c := range s {
		switch {
		case c == '_', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		case c >= '0' && c <= '9' && i > 0:
		default:
			return false
		}
	}
	return s != ""
}

// Reference reports whether the expression only names a value that exists, such
// as item, pair.key or list[0]. It returns the named value, as in the options,
// and how many properties and indexes follow it.
func (e *Expression) Reference() (name string, accesses int, ok bool) {
	for n := e.root; ; accesses++ {
		switch target := n.(type) {
		case namedValueNode:
			return target.name, accesses, true
		case propertyNode:
			n = target.target
		case indexNode:
			n = target.target
		default:
			return "", 0, false
		}
	}
}

// StringLiteral returns the string if the expression is only that: 'text'.
func (e *Expression) StringLiteral() (string, bool) {
	literal, ok := e.root.(literalNode)
	if !ok || literal.v.Kind() != KindString {
		return "", false
	}
	return literal.v.AsString()
}

// UsesWhole reports whether the expression uses a named value as a whole: not
// only one of its properties, as variables.a does, but in variables.* or
// convertToJson(variables). length() doesn't count: it only says that it can't
// take variables.
func (e *Expression) UsesWhole(name string) bool { return usesWhole(e.root, name) }

func usesWhole(n node, name string) bool {
	switch n := n.(type) {
	case namedValueNode:
		return n.name == name
	case propertyNode:
		return !isNamedValue(n.target) && usesWhole(n.target, name)
	case indexNode:
		return !isNamedValue(n.target) && usesWhole(n.target, name) || usesWhole(n.index, name)
	case wildcardNode:
		return usesWhole(n.target, name)
	case callNode:
		if n.fn.name == "length" && isNamedValue(n.args[0]) {
			return false
		}
		return slices.ContainsFunc(n.args, func(arg node) bool { return usesWhole(arg, name) })
	}
	return false
}

func isNamedValue(n node) bool {
	_, ok := n.(namedValueNode)
	return ok
}

package template

import (
	"errors"
	"maps"
	"slices"

	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/expr"
)

// expand evaluates the expressions in n and everything under it, and follows
// its directives.
//
// With an error it still returns what it has expanded, since the server goes
// on and reads that: a value that fails is an empty string, and a key or an
// item of a list that fails is left out.
//
// Every node of the result is a new one, also in the turns of an each: the walk
// tells them apart.
func (env *Env) expand(n *yaml.Node) (*yaml.Node, error) {
	env.step()
	switch n.Kind {
	case yaml.MappingNode:
		return env.expandMapping(n)
	case yaml.SequenceNode:
		return env.expandSequence(n)
	}
	v, err := env.evaluate(n)
	if err != nil {
		v = valueNode("", n)
	} else if v == n {
		v = env.copyOf(n)
	}
	return env.made(v), err
}

func newCopy(n *yaml.Node) *yaml.Node {
	c := *n
	return &c
}

// copyOf is newCopy for a node of the result. A copy of a node that toNode
// made from a value passed to a template keeps the way to where the value is
// written (shared.from, Position).
func (env *Env) copyOf(n *yaml.Node) *yaml.Node {
	c := newCopy(n)
	if env.shared != nil && env.shared.from[n] != nil {
		env.shared.from[c] = n
	}
	return c
}

func (env *Env) expandMapping(n *yaml.Node) (*yaml.Node, error) {
	return env.expandPairs(n, func(env *Env, _ string, value *yaml.Node) (*yaml.Node, error) {
		return env.expand(value)
	})
}

// expandPairs is expandMapping with each value expanded by expandValue.
func (env *Env) expandPairs(n *yaml.Node, expandValue func(env *Env, key string, value *yaml.Node) (*yaml.Node, error)) (*yaml.Node, error) {
	out := mappingNode()
	out.Line, out.Column = n.Line, n.Column
	seen := keySet{}
	err := env.eachPair(n, func(env *Env, key, value *yaml.Node) error {
		env.step()
		key, err := env.evaluateKey(key)
		if err != nil {
			return err
		}
		key = env.made(env.copyOf(key))
		if !seen.add(key.Value) {
			return env.errorf(key, msgAlreadyDefined, key.Value)
		}
		value, err = expandValue(env, key.Value, value)
		add(out, key, value)
		return err
	})
	return env.ended(out), err
}

func (env *Env) expandSequence(n *yaml.Node) (*yaml.Node, error) {
	return env.expandItems(n, (*Env).expand)
}

// expandItems is expandSequence with each item expanded by expandItem.
func (env *Env) expandItems(n *yaml.Node, expandItem func(env *Env, item *yaml.Node) (*yaml.Node, error)) (*yaml.Node, error) {
	out := sequenceNode()
	out.Line, out.Column = n.Line, n.Column
	section := env.list
	err := env.inList("").eachItem(n, func(env *Env, item *yaml.Node) error {
		if section != "" && isTemplateRef(item) { // its items go in its place
			expanded, err := env.listTemplate(item, section)
			out.Content = append(out.Content, expanded.Content...)
			return err
		}
		expanded, err := expandItem(env, item)
		if err != nil && item.Kind == yaml.ScalarNode {
			return err // the item is left out
		}
		if item.Kind != yaml.ScalarNode {
			out.Content = append(out.Content, expanded)
			return err
		}
		given := []*yaml.Node{expanded}
		if expanded.Kind == yaml.SequenceNode { // - ${{ list }}: its items in its place
			given = expanded.Content
		}
		errs := errList{}
		errs.add(err)
		for _, g := range given {
			if section != "" && isTemplateRef(g) { // a template a parameter gives
				items, err := env.listTemplate(g, section)
				errs.add(err)
				out.Content = append(out.Content, items.Content...)
			} else {
				out.Content = append(out.Content, g)
			}
		}
		return errs.err()
	})
	return env.ended(out), err
}

// evaluate evaluates the expressions in a scalar. One that is a whole
// expression can become a mapping or a sequence. A node without expressions
// is returned as it is.
func (env *Env) evaluate(n *yaml.Node) (*yaml.Node, error) {
	if !hasExpression(n) {
		return n, nil
	}
	parts, err := split(n.Value)
	if err != nil {
		return nil, env.errorAt(n, err)
	}
	whole := len(parts) == 1
	text := parts[0].text
	if !whole {
		text = asFormat(parts)
	}
	e, v, err := env.evaluateUsed(text)
	if err != nil {
		return nil, env.errorAt(n, err)
	}
	if whole {
		n = env.place(e, n)
	}
	return env.toNode(v, n, nil), nil
}

func (env *Env) evaluateText(text string) (*expr.Expression, expr.Value, error) {
	e, err := expr.Parse(text, expr.ParseOptions{NamedValues: slices.Collect(maps.Keys(env.values))})
	if err != nil {
		return nil, expr.Value{}, err
	}
	if e.UsesWhole("variables") {
		// The server has over a hundred more, feature flags among them.
		return nil, expr.Value{}, notImplemented("an expression that needs all variables")
	}
	v, err := e.Evaluate(&expr.Context{NamedValues: env.values})
	return e, v, err
}

// evaluateUsed is evaluateText with an error if the value can't be used, such
// as an object with a bad value in it. A condition is only tested.
func (env *Env) evaluateUsed(text string) (*expr.Expression, expr.Value, error) {
	e, v, err := env.evaluateText(text)
	if err == nil {
		err = v.Used()
	}
	return e, v, err
}

// evaluateKey evaluates a key, which must become a string that isn't empty.
func (env *Env) evaluateKey(key *yaml.Node) (*yaml.Node, error) {
	if !hasExpression(key) {
		return key, nil
	}
	v, err := env.evaluate(key)
	if err != nil {
		return nil, err
	}
	if v.Kind != yaml.ScalarNode {
		return nil, env.errorf(v, "Expected a scalar value")
	}
	if v.Value == "" {
		return nil, env.errorAt(v, errEmptyKey)
	}
	return v, nil
}

var errEmptyKey = serverErrorf(msgUnexpectedValue, "")

// valueNode is a string that an expression at the place of at has given.
func valueNode(s string, at *yaml.Node) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: evaluatedTag, Value: s, Line: at.Line, Column: at.Column}
}

// toNode converts a value to YAML, all of it at the place of at, which it is
// made from (Alias): the server names that place in the errors it finds in it.
// src is the node the value was read from, if known (expr.Value.Node, or the
// item of a sequence or mapping that is); it is noted in shared.from, where
// Position finds it.
func (env *Env) toNode(v expr.Value, at, src *yaml.Node) *yaml.Node {
	if n := v.Node(); n != nil {
		src = n
	}
	var out *yaml.Node
	switch v.Kind() {
	case expr.KindArray:
		out = sequenceNode()
		items := v.Array().Items
		for i, item := range items {
			var s *yaml.Node
			if src != nil && src.Kind == yaml.SequenceNode && len(src.Content) == len(items) {
				s = src.Content[i]
			}
			out.Content = append(out.Content, env.toNode(item, at, s))
		}
	case expr.KindObject:
		out = mappingNode()
		for key, value := range v.Object().All() {
			var k, s *yaml.Node
			if src != nil && src.Kind == yaml.MappingNode {
				if i := indexOf(src, key); i >= 0 {
					k, s = src.Content[i], src.Content[i+1]
				}
			}
			add(out, env.toNode(expr.Str(key), at, k), env.toNode(value, at, s))
		}
	default:
		s, _ := v.AsString()
		out = valueNode(s, at)
	}
	out.Line, out.Column, out.Alias = at.Line, at.Column, at
	if src != nil && env.shared != nil {
		env.shared.from[out] = src
	}
	return out
}

// tokenState is what the server's reader of a value it parsed has met.
type tokenState struct {
	// lost: a mapping wasn't expected, after which the ends of the mappings
	// come one too early and the reader fails at the end.
	lost bool
	at   *yaml.Node // the first mapping that wasn't expected
}

// errEndOfTemplateObject ends the errors of a reader that got lost; the server
// then dumps its state, which azplint doesn't give.
var errEndOfTemplateObject = &endError{"Expected end of template object. State:"}

// stray reports whether err says that value, a mapping, wasn't expected while
// the server reads what it parsed: it then reads the pairs of value in place of
// those after it, and the end of value ends the mapping (tokenState).
func (env *Env) stray(err error, value *yaml.Node) bool {
	if env.tokens == nil || env.tokens.lost || value.Kind != yaml.MappingNode || !isErrorAt(err, value, msgMappingNotExpected) {
		return false
	}
	if env.tokens.at == nil {
		env.tokens.at = value
	}
	return true
}

// nextPairs returns the pairs that a reader of a mapping goes on with after
// the pair at i whose value is value, read with err, and the place before the
// next one: the pairs of value, from their start, if it was stray. stop: a
// reader inside got lost, and this one stops too.
func (env *Env) nextPairs(err error, value *yaml.Node, pairs []*yaml.Node, i int, strayed *bool) (next []*yaml.Node, at int, stop bool) {
	switch {
	case env.lostInside():
		return pairs, i, true
	case env.stray(err, value):
		*strayed = true
		return value.Content, -2, false
	}
	return pairs, i, false
}

// endPairs ends a reader of a mapping: after a mapping that wasn't expected in
// it, the ends after it end the mappings around.
func (env *Env) endPairs(strayed bool) {
	if strayed {
		env.tokens.lost = true
	}
}

// strayLeft reports whether one of errs is a mapping under root that wasn't
// expected and wasn't read as stray: what the server reads after it isn't
// known. Root itself, a mapping in place of a list, is only that error
// (param_type_stepList_map).
func strayLeft(errs errList, root *yaml.Node) bool {
	for _, err := range errs {
		if e, ok := err.(*Error); ok && e.node != nil && e.node != root && e.node.Kind == yaml.MappingNode && e.Err.Error() == msgMappingNotExpected {
			return true
		}
	}
	return false
}

// inSequence reports whether a sequence of root holds target.
func inSequence(root, target *yaml.Node) bool {
	for _, c := range root.Content {
		if c == target {
			return root.Kind == yaml.SequenceNode
		}
		if inSequence(c, target) {
			return true
		}
	}
	return false
}

// lostInside reports whether a reader of what is being read got lost.
func (env *Env) lostInside() bool { return env.tokens != nil && env.tokens.lost }

// isErrorAt reports whether err is msg at n, alone.
func isErrorAt(err error, n *yaml.Node, msg string) bool {
	e, ok := err.(*Error)
	return ok && e.node == n && e.Err.Error() == msg
}

// hasMessage reports whether err is msg, alone, wherever it is.
func hasMessage(err error, msg string) bool {
	e, ok := err.(*Error)
	return ok && e.Err.Error() == msg
}

// eachPair calls visit for every pair of a mapping, following directives: in
// place of one come the pairs of its value, if its branch is taken, once for
// each item of an each. Errors don't end it.
//
// A list in place of the mapping of a directive leaves the server's parser
// lost, after which it fails.
func (env *Env) eachPair(n *yaml.Node, visit func(env *Env, key, value *yaml.Node) error) error {
	lost, err := env.walkPairs(n, visit)
	if lost {
		err = errors.Join(err, env.fileError(env.File, errObjectReference))
	}
	return err
}

// walkPairs is eachPair, which tells whether the server's parser got lost: what
// it lists then depends on what reads the mapping.
func (env *Env) walkPairs(n *yaml.Node, visit func(env *Env, key, value *yaml.Node) error) (lost bool, err error) {
	var errs errList
	env.pairs(n, visit, &errs, &lost)
	return lost, errs.err()
}

// pairs is walkPairs adding to errs. It reports whether the walk ended, which
// ends that of the mappings around it too: their pairs are one mapping.
func (env *Env) pairs(n *yaml.Node, visit func(env *Env, key, value *yaml.Node) error, errs *errList, lost *bool) (ended bool) {
	// inserted visits the pairs of the value of a directive.
	inserted := func(env *Env, value *yaml.Node) bool {
		m, err := env.evaluate(value)
		if err != nil {
			errs.add(err)
			return false
		}
		if m.Kind != yaml.MappingNode {
			errs.add(env.errorf(m, "Expected a mapping"))
			return false
		}
		return env.pairs(m, visit, errs, lost)
	}

	var branches ifChain
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, value := n.Content[i], n.Content[i+1]
		d := keyDirective(key)
		if d != nil {
			env.step()
		}
		switch {
		case d == nil:
			errs.add(visit(env, key, value)) // an else after it still belongs to the if before it
		case d.name == "insert":
			branches = noIf
			if inserted(env, value) {
				return true
			}
		case d.name == "each" && value.Kind == yaml.SequenceNode:
			branches = noIf
			errs.add(env.loop(d, key, func(env *Env) error {
				return env.errorf(value, "Expected a mapping") // in each turn, and then lost
			}))
			if len(*errs) > 0 {
				*lost = true
				return true
			}
		case d.name == "each":
			branches = noIf
			ended := false
			errs.add(env.loop(d, key, func(env *Env) error {
				ended = ended || inserted(env, value)
				return nil
			}))
			if ended {
				return true
			}
		case branches.isOrphan(d):
			errs.add(env.orphanError(d, key))
			errs.add(visit(env, asText(key), value))
		default:
			take, err := branches.take(env, d, key)
			errs.add(err)
			switch {
			case take && value.Kind == yaml.SequenceNode:
				errs.add(env.errorf(value, "Expected a mapping"))
				*lost = true
				return true
			case take:
				if inserted(env, value) {
					return true
				}
			case value.Kind == yaml.SequenceNode: // a branch not taken: the server fails
				errs.add(env.fileError(env.File, errObjectReference))
				return true
			}
		}
	}
	return false
}

// eachItem is eachPair for the items of a sequence. A directive there is an
// item that is a mapping with the directive as its only key and a sequence as
// its value. Any other item is visited, also one with directives in it.
func (env *Env) eachItem(n *yaml.Node, visit func(env *Env, item *yaml.Node) error) error {
	var errs errList
	var branches ifChain
	for _, item := range n.Content {
		var d *directive
		if item.Kind == yaml.MappingNode && len(item.Content) == 2 && item.Content[1].Kind == yaml.SequenceNode {
			d = keyDirective(item.Content[0])
		}
		if d == nil || d.name == "insert" {
			errs.add(visit(env, item))
			continue
		}
		env.step()
		key, value := item.Content[0], item.Content[1]
		switch {
		case d.name == "each":
			branches = noIf
			errs.add(env.loop(d, key, func(env *Env) error { return env.eachItem(value, visit) }))
		case branches.isOrphan(d):
			errs.add(env.orphanError(d, key))
			plainItem := mappingNode()
			plainItem.Line, plainItem.Column = item.Line, item.Column
			add(plainItem, asText(key), value)
			errs.add(visit(env, plainItem))
		default:
			take, err := branches.take(env, d, key)
			errs.add(err)
			if take {
				errs.add(env.eachItem(value, visit))
			}
		}
	}
	return errs.err()
}

// ifChain is where a mapping or a sequence is in an if, elseif, else.
type ifChain int

const (
	noIf    ifChain = iota // no if yet, or the chain has ended
	noneYet                // after an if, with no branch taken
	taken                  // a branch has been taken
)

// isOrphan reports whether d is an elseif or else without an if.
func (c ifChain) isOrphan(d *directive) bool {
	return c == noIf && (d.name == "elseif" || d.name == "else")
}

func (env *Env) orphanError(d *directive, key *yaml.Node) error {
	return env.errorf(key, "The expression directive '%s' is not supported in this context", d.name)
}

// asText returns a key with a directive as an ordinary one: so the server reads
// an else without an if.
func asText(key *yaml.Node) *yaml.Node {
	text := newCopy(key)
	text.Tag = literalTag
	return text
}

// take reports whether the branch of an if, elseif or else is taken. A
// condition after the branch that is taken isn't evaluated.
func (c *ifChain) take(env *Env, d *directive, key *yaml.Node) (bool, error) {
	if d.name == "else" {
		take := *c == noneYet
		*c = noIf
		return take, nil
	}
	if d.name == "if" {
		*c = noneYet
	}
	if *c == taken {
		return false, nil
	}
	_, v, err := env.evaluateText(d.params[0])
	if err != nil {
		return false, env.errorAt(key, err)
	}
	if v.Truthy() {
		*c = taken
	}
	return v.Truthy(), nil
}

// loop calls body for every item of the collection of an each, with the loop
// variable in env. The items of an object are pairs with a key and a value.
func (env *Env) loop(d *directive, key *yaml.Node, body func(env *Env) error) error {
	name, collection := d.params[0], d.params[2]
	if env.hasValue(name) {
		return env.errorf(key, "The idenfifier '%s' has already been defined within the current scope", name)
	}
	_, v, err := env.evaluateUsed(collection)
	if err != nil {
		return env.errorAt(key, err)
	}

	var errs errList
	switch v.Kind() {
	case expr.KindNull:
	case expr.KindArray:
		for _, item := range v.Array().Items {
			errs.add(body(env.withLoop(name, item, loopVar{place: key})))
		}
	case expr.KindObject:
		for k, value := range v.Object().All() {
			pair := expr.NewObjectIgnoreCase()
			pair.Set("key", expr.Str(k))
			pair.Set("value", value)
			errs.add(body(env.withLoop(name, expr.ObjectOf(pair), loopVar{place: key, isPair: true})))
		}
	default:
		s, _ := v.AsString()
		return env.errorf(key, "Expected a sequence or mapping. Actual value '%s'", s)
	}
	return errs.err()
}

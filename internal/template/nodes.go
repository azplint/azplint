package template

import (
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/expr"
)

// Helpers that check the YAML of a file and build the YAML the server writes.

// keySet holds the keys of a mapping met so far. They may not repeat, ignoring
// case.
type keySet map[string]bool

// add adds key and reports whether it is new.
func (s keySet) add(key string) bool {
	key = expr.FoldKey(key)
	if s[key] {
		return false
	}
	s[key] = true
	return true
}

// has reports whether key was added, in any case.
func (s keySet) has(key string) bool { return s[expr.FoldKey(key)] }

// stands reports whether a scalar has an expression that will give its value,
// while the file is checked before anything is evaluated. One with a syntax
// error is read as text.
func (env *Env) stands(n *yaml.Node, isKey bool) bool {
	return env.before && hasExpression(n) && env.checkScalar(n, isKey) == nil
}

// expectMapping returns an error if n isn't a mapping.
func (env *Env) expectMapping(n *yaml.Node) error {
	if env.stands(n, false) {
		return errStands
	}
	switch n.Kind {
	case yaml.MappingNode:
		return nil
	case yaml.SequenceNode:
		return env.errorf(n, msgSequenceNotExpected)
	}
	if err := env.notLiteral(n); err != nil {
		return err
	}
	return env.errorf(n, msgUnexpectedValue, n.Value)
}

// expectSequence returns an error if n isn't a sequence.
func (env *Env) expectSequence(n *yaml.Node) error {
	if env.stands(n, false) {
		return errStands
	}
	switch n.Kind {
	case yaml.SequenceNode:
		return nil
	case yaml.MappingNode:
		return env.errorf(n, msgMappingNotExpected)
	}
	if err := env.notLiteral(n); err != nil {
		return err
	}
	return env.errorf(n, msgUnexpectedValue, n.Value)
}

// expectScalar returns an error if n isn't a scalar.
func (env *Env) expectScalar(n *yaml.Node) error {
	switch n.Kind {
	case yaml.MappingNode:
		return env.errorf(n, msgMappingNotExpected)
	case yaml.SequenceNode:
		return env.errorf(n, msgSequenceNotExpected)
	}
	return nil
}

// plain returns a new string, for which the server asks for no style.
func plain(s string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}
}

// copied returns a string taken from the file, in the style it has there and
// with its position, for errors found later. A string that an expression has
// given has no style, but if it starts with 0 it is single-quoted.
func copied(src *yaml.Node) *yaml.Node {
	n := plain(src.Value)
	n.Style, n.Line, n.Column = src.Style, src.Line, src.Column
	n.Alias = src // where it comes from, for the file of an error
	if src.Tag == evaluatedTag && strings.HasPrefix(src.Value, "0") {
		n.Style = yaml.SingleQuotedStyle
	}
	return n
}

func mappingNode() *yaml.Node { return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"} }

// pair returns a mapping with one key, which the server asks for no style.
func pair(key string, value *yaml.Node) *yaml.Node {
	out := mappingNode()
	add(out, plain(key), value)
	return out
}

// childFold is child, ignoring the case of the key.
func childFold(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if strings.EqualFold(m.Content[i].Value, key) {
			return m.Content[i+1]
		}
	}
	return nil
}

// indexOf returns the index of the pair of key in the mapping m, -1 if it has
// none.
func indexOf(m *yaml.Node, key string) int {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return i
		}
	}
	return -1
}

func sequenceNode(items ...*yaml.Node) *yaml.Node {
	return &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: items}
}

// readMapping checks the keys of a mapping and returns it as the server writes
// it, with each value read by read.
func (env *Env) readMapping(n *yaml.Node, read func(key, value *yaml.Node) (*yaml.Node, error)) (*yaml.Node, error) {
	if err := env.expectMapping(n); err != nil {
		return nil, err
	}
	out := mappingNode()
	out.Line, out.Column, out.Alias = n.Line, n.Column, n // for errors found later
	seen := keySet{}
	var errs errList
	pairs := n.Content
	strayed := false // a mapping wasn't expected: see tokenState
	for i := 0; i+1 < len(pairs); i += 2 {
		key, value := pairs[i], pairs[i+1]
		if env.stands(key, true) {
			continue
		}
		if err := env.notLiteral(key); err != nil {
			errs.add(err)
			continue
		}
		if !seen.add(key.Value) {
			errs.add(env.errorf(key, msgAlreadyDefined, key.Value))
			continue
		}
		v, err := read(key, value)
		errs.add(err)
		add(out, copied(key), v)
		var stop bool
		if pairs, i, stop = env.nextPairs(err, value, pairs, i, &strayed); stop {
			break
		}
	}
	env.endPairs(strayed)
	return out, errs.err()
}

// child returns the value of key in the mapping m, or nil if m has none or is
// nil itself.
func child(m *yaml.Node, key string) *yaml.Node {
	if m == nil {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// items returns the items of the sequence n, none if n is nil.
func items(n *yaml.Node) []*yaml.Node {
	if n == nil {
		return nil
	}
	return n.Content
}

// keys returns the keys of the mapping m.
func keys(m *yaml.Node) []string {
	var out []string
	for i := 0; i+1 < len(m.Content); i += 2 {
		out = append(out, m.Content[i].Value)
	}
	return out
}

// text returns the text of key in the mapping m, or "" if it has none.
func text(m *yaml.Node, key string) string {
	if n := child(m, key); n != nil {
		return n.Value
	}
	return ""
}

// add adds a pair to the end of the mapping m.
func add(m, key, value *yaml.Node) { m.Content = append(m.Content, key, value) }

package expr

import "slices"

// Path is a reference in an expression: a named value and the keys of the
// accesses on it, as far as they are literal. dependencies.A.outputs['s.v'] is
// {dependencies [A outputs s.v]}; in variables[x].y the keys stop before [x].
type Path struct {
	Name string
	Keys []string
}

// Paths gives every reference to a named value in the expression, in order,
// each at its longest.
func (e *Expression) Paths() []Path {
	var out []Path
	var walk func(n node)
	walk = func(n node) {
		switch t := n.(type) {
		case namedValueNode, propertyNode, indexNode, wildcardNode:
			if p, ok := pathOf(n); ok {
				out = append(out, p)
			}
			// Indexes that aren't literal hold references of their own, and
			// so does a call the accesses are made on: split(x, ',')[0].
			for m := n; m != nil; {
				switch u := m.(type) {
				case propertyNode:
					m = u.target
				case wildcardNode:
					m = u.target
				case indexNode:
					if _, ok := u.index.(literalNode); !ok {
						walk(u.index)
					}
					m = u.target
				case callNode:
					walk(u)
					m = nil
				default:
					m = nil
				}
			}
		case callNode:
			for _, a := range t.args {
				walk(a)
			}
		}
	}
	walk(e.root)
	return out
}

// pathOf gives the reference a chain of accesses makes, cut at the first key
// that isn't a literal string or number.
func pathOf(n node) (Path, bool) {
	var keys []string
	for {
		switch t := n.(type) {
		case namedValueNode:
			slices.Reverse(keys)
			return Path{Name: t.name, Keys: keys}, true
		case propertyNode:
			keys = append(keys, t.name)
			n = t.target
		case indexNode:
			l, ok := t.index.(literalNode)
			if !ok || (l.v.Kind() != KindString && l.v.Kind() != KindNumber) {
				keys = keys[:0]
			} else {
				s, _ := l.v.AsString()
				keys = append(keys, s)
			}
			n = t.target
		case wildcardNode:
			keys = keys[:0]
			n = t.target
		default:
			return Path{}, false
		}
	}
}

// AccessedCalls gives the names of the functions whose result an access is
// made on, in order: succeeded in succeeded().x, always in always()[0].
func (e *Expression) AccessedCalls() []string {
	var out []string
	var walk func(n node)
	walk = func(n node) {
		var target node
		switch t := n.(type) {
		case propertyNode:
			target = t.target
		case indexNode:
			target = t.target
			walk(t.index)
		case wildcardNode:
			target = t.target
		case callNode:
			for _, a := range t.args {
				walk(a)
			}
			return
		default:
			return
		}
		if c, ok := target.(callNode); ok && c.fn != nil {
			out = append(out, c.fn.name)
		}
		walk(target)
	}
	walk(e.root)
	return out
}

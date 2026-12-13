package expr

// Evaluate computes the value of the expression.
func (e *Expression) Evaluate() (Value, error) {
	return eval(e.root)
}

func eval(n node) (Value, error) {
	switch n := n.(type) {
	case literalNode:
		return n.v, nil

	case callNode:
		if n.fn.eval == nil {
			return Value{}, &NotImplementedError{What: n.fn.name}
		}
		return n.fn.eval(&callContext{args: n.args})

	default:
		panic("unknown node")
	}
}

// callContext gives a function its arguments, unevaluated, so that functions
// like and() can stop early.
type callContext struct {
	args []node
}

func (c *callContext) n() int { return len(c.args) }

// arg evaluates one argument. and, or, in and coalesce use it to stop at the
// first argument that decides the result: a later one that would fail is
// never evaluated.
func (c *callContext) arg(i int) (Value, error) { return eval(c.args[i]) }

func (c *callContext) all() ([]Value, error) {
	vals := make([]Value, len(c.args))
	for i := range c.args {
		v, err := c.arg(i)
		if err != nil {
			return nil, err
		}
		vals[i] = v
	}
	return vals, nil
}

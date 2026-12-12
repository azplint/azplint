package expr

// Evaluate computes the value of the expression.
func (e *Expression) Evaluate() (Value, error) {
	return eval(e.root)
}

func eval(n node) (Value, error) {
	switch n := n.(type) {
	case literalNode:
		return n.v, nil

	default:
		panic("unknown node")
	}
}

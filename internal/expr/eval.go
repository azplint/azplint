package expr

// Context holds the values that named values refer to.
type Context struct {
	// NamedValues maps a name, written as in ParseOptions, to its value.
	NamedValues map[string]Value
}

// Evaluate computes the value of the expression. Check Value.Used before
// writing the value anywhere.
func (e *Expression) Evaluate(ctx *Context) (Value, error) {
	return eval(ctx, e.root)
}

func eval(ctx *Context, n node) (Value, error) {
	switch n := n.(type) {
	case literalNode:
		return n.v, nil

	case namedValueNode:
		return ctx.NamedValues[n.name], nil

	case propertyNode:
		target, err := evalUsed(ctx, n.target)
		if err != nil {
			return Value{}, err
		}
		return mapFiltered(target, func(v Value) (Value, error) { return property(v, n.name) })

	case indexNode:
		target, err := evalUsed(ctx, n.target)
		if err != nil {
			return Value{}, err
		}
		// With nothing to index the index isn't evaluated, so an error in it
		// isn't raised.
		if target.kind != KindArray && target.kind != KindObject {
			return Null(), nil
		}
		idx, err := evalUsed(ctx, n.index)
		if err != nil {
			return Value{}, err
		}
		return mapFiltered(target, func(v Value) (Value, error) { return index(v, idx) })

	case wildcardNode:
		target, err := evalUsed(ctx, n.target)
		if err != nil {
			return Value{}, err
		}
		if target.kind == KindArray && target.arr.filtered {
			var items []Value
			for _, item := range target.arr.Items {
				if err := item.badErr(false); err != nil {
					return Value{}, err
				}
				items = append(items, children(item)...)
			}
			return filteredOf(items), nil
		}
		// On anything else, null included, a wildcard is an empty array.
		return filteredOf(children(target)), nil

	case callNode:
		if n.fn.eval == nil {
			return Value{}, &NotImplementedError{What: n.fn.name}
		}
		return n.fn.eval(&callContext{ctx: ctx, args: n.args})

	default:
		panic("unknown node")
	}
}

// evalUsed evaluates a node whose value is used: as an argument, an index, or
// what an index or a property is read from. A scalar out of the decimal range
// is an error here, but not in an array or object that holds one.
func evalUsed(ctx *Context, n node) (Value, error) {
	v, err := eval(ctx, n)
	if err != nil {
		return Value{}, err
	}
	return v, v.badErr(false)
}

// callContext gives a function its arguments, unevaluated, so that functions
// like and() can stop early.
type callContext struct {
	ctx  *Context
	args []node
}

func (c *callContext) n() int { return len(c.args) }

// arg evaluates one argument. and, or, in and coalesce use it to stop at the
// first argument that decides the result, and format to skip those it doesn't
// insert: an argument that would fail is then never evaluated.
func (c *callContext) arg(i int) (Value, error) { return evalUsed(c.ctx, c.args[i]) }

// stringArg evaluates argument i and converts it to a string.
func (c *callContext) stringArg(i int) (string, error) {
	v, err := c.arg(i)
	if err != nil {
		return "", err
	}
	return toString(v)
}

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

// property reads target.name. Anything but an object gives null.
func property(target Value, name string) (Value, error) {
	if target.kind == KindObject {
		return target.obj.lookup(name)
	}
	return Null(), nil
}

// index reads target[idx]: an item of an array or a property of an object.
// An index out of range, one that can't be converted, and an index on
// anything else give null.
func index(target, idx Value) (Value, error) {
	switch target.kind {
	case KindArray:
		if num, ok := idx.asNumber(); ok {
			i, err := num.arrayIndex()
			if err != nil {
				return Value{}, err
			}
			if i >= 0 && i < len(target.arr.Items) {
				return target.arr.Items[i], nil
			}
		}
	case KindObject:
		if key, ok := idx.AsString(); ok {
			return target.obj.lookup(key)
		}
	}
	return Null(), nil
}

// mapFiltered applies f to target, or, if target is the result of a
// wildcard, to each of its items, keeping the results that aren't null:
// parameters.*.a is the a of every parameter that has one.
func mapFiltered(target Value, f func(Value) (Value, error)) (Value, error) {
	if target.kind != KindArray || !target.arr.filtered {
		return f(target)
	}
	var out []Value
	for _, item := range target.arr.Items {
		if err := item.badErr(false); err != nil {
			return Value{}, err
		}
		v, err := f(item)
		if err != nil {
			return Value{}, err
		}
		if v.kind != KindNull {
			out = append(out, v)
		}
	}
	return filteredOf(out), nil
}

// children returns the items of an array or the values of an object.
func children(v Value) []Value {
	switch v.kind {
	case KindArray:
		return v.arr.Items
	case KindObject:
		return v.obj.vals
	}
	return nil
}

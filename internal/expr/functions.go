package expr

import "strings"

type function struct {
	name     string
	min, max int // max -1 means no limit
	eval     func(c *callContext) (Value, error)
}

func lookupFunction(fns map[string]*function, name string) *function {
	if f, ok := fns[strings.ToLower(name)]; ok {
		return f
	}
	return nil
}

func newFunctions(fns ...*function) map[string]*function {
	m := make(map[string]*function, len(fns))
	for _, f := range fns {
		m[strings.ToLower(f.name)] = f
	}
	return m
}

// TemplateFunctions are the functions available in ${{ }} template
// expressions. Those without eval are not implemented yet.
var TemplateFunctions = newFunctions(
	&function{name: "and", min: 2, max: -1, eval: fnAnd},
	&function{name: "or", min: 2, max: -1, eval: fnOr},
	&function{name: "not", min: 1, max: 1, eval: fnNot},
	&function{name: "xor", min: 2, max: 2, eval: fnXor},
	&function{name: "eq", min: 2, max: 2, eval: fnEq},
	&function{name: "ne", min: 2, max: 2, eval: fnNe},
	&function{name: "gt", min: 2, max: 2, eval: compareFn(func(c int) bool { return c > 0 })},
	&function{name: "ge", min: 2, max: 2, eval: compareFn(func(c int) bool { return c >= 0 })},
	&function{name: "lt", min: 2, max: 2, eval: compareFn(func(c int) bool { return c < 0 })},
	&function{name: "le", min: 2, max: 2, eval: compareFn(func(c int) bool { return c <= 0 })},
	&function{name: "in", min: 2, max: -1},
	&function{name: "notIn", min: 2, max: -1},
	&function{name: "containsValue", min: 2, max: 2},
	&function{name: "contains", min: 2, max: 2},
	&function{name: "startsWith", min: 2, max: 2},
	&function{name: "endsWith", min: 2, max: 2},
	&function{name: "lower", min: 1, max: 1},
	&function{name: "upper", min: 1, max: 1},
	&function{name: "trim", min: 1, max: 1},
	&function{name: "replace", min: 2, max: 3},
	&function{name: "split", min: 2, max: 2},
	&function{name: "join", min: 2, max: 2},
	&function{name: "length", min: 1, max: 1},
	&function{name: "coalesce", min: 2, max: -1},
	&function{name: "iif", min: 3, max: 3},
	&function{name: "substring", min: 2, max: 3},
	&function{name: "format", min: 1, max: -1},
	&function{name: "convertToJson", min: 1, max: 1},
)

// and and or stop at the first argument that decides the result, so a later
// argument that would fail is never evaluated.

func fnAnd(c *callContext) (Value, error) {
	for i := 0; i < c.n(); i++ {
		v, err := c.arg(i)
		if err != nil {
			return Value{}, err
		}
		if !v.Truthy() {
			return Bool(false), nil
		}
	}
	return Bool(true), nil
}

func fnOr(c *callContext) (Value, error) {
	for i := 0; i < c.n(); i++ {
		v, err := c.arg(i)
		if err != nil {
			return Value{}, err
		}
		if v.Truthy() {
			return Bool(true), nil
		}
	}
	return Bool(false), nil
}

func fnNot(c *callContext) (Value, error) {
	v, err := c.arg(0)
	if err != nil {
		return Value{}, err
	}
	return Bool(!v.Truthy()), nil
}

func fnXor(c *callContext) (Value, error) {
	vals, err := c.all()
	if err != nil {
		return Value{}, err
	}
	return Bool(vals[0].Truthy() != vals[1].Truthy()), nil
}

func fnEq(c *callContext) (Value, error) {
	vals, err := c.all()
	if err != nil {
		return Value{}, err
	}
	return Bool(equal(vals[0], vals[1])), nil
}

func fnNe(c *callContext) (Value, error) {
	vals, err := c.all()
	if err != nil {
		return Value{}, err
	}
	return Bool(!equal(vals[0], vals[1])), nil
}

// compareFn makes gt, ge, lt and le: match says which results of compare,
// below, equal to or above 0, are true.
func compareFn(match func(int) bool) func(c *callContext) (Value, error) {
	return func(c *callContext) (Value, error) {
		vals, err := c.all()
		if err != nil {
			return Value{}, err
		}
		cmp, err := compare(vals[0], vals[1])
		if err != nil {
			return Value{}, err
		}
		return Bool(match(cmp)), nil
	}
}

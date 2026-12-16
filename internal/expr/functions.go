package expr

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
)

type function struct {
	name     string
	min, max int // max -1 means no limit
	eval     func(c *callContext) (Value, error)
}

func lookupFunction(fns map[string]*function, name string) *function {
	if f, ok := fns[toLowerInvariant(name)]; ok {
		return f
	}
	return nil
}

func newFunctions(fns ...*function) map[string]*function {
	m := make(map[string]*function, len(fns))
	for _, f := range fns {
		m[toLowerInvariant(f.name)] = f
	}
	return m
}

// TemplateFunctions are the functions available in ${{ }} template expressions.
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
	&function{name: "in", min: 2, max: -1, eval: fnIn},
	&function{name: "notIn", min: 2, max: -1, eval: fnNotIn},
	&function{name: "containsValue", min: 2, max: 2, eval: fnContainsValue},
	&function{name: "contains", min: 2, max: 2, eval: stringTest(containsUTF16)},
	&function{name: "startsWith", min: 2, max: 2, eval: stringTest(func(s, p []uint16) bool { return len(p) <= len(s) && slices.Equal(s[:len(p)], p) })},
	&function{name: "endsWith", min: 2, max: 2, eval: stringTest(func(s, p []uint16) bool { return len(p) <= len(s) && slices.Equal(s[len(s)-len(p):], p) })},
	&function{name: "lower", min: 1, max: 1, eval: stringMap(toLowerInvariant)},
	&function{name: "upper", min: 1, max: 1, eval: stringMap(toUpperInvariant)},
	&function{name: "trim", min: 1, max: 1, eval: stringMap(func(s string) string { return strings.TrimFunc(s, unicode.IsSpace) })},
	&function{name: "replace", min: 2, max: 3, eval: fnReplace},
	&function{name: "split", min: 2, max: 2, eval: fnSplit},
	&function{name: "join", min: 2, max: 2, eval: fnJoin},
	&function{name: "length", min: 1, max: 1, eval: fnLength},
	&function{name: "coalesce", min: 2, max: -1, eval: fnCoalesce},
	&function{name: "iif", min: 3, max: 3, eval: fnIif},
	&function{name: "substring", min: 2, max: 3, eval: fnSubstring},
	&function{name: "format", min: 1, max: -1, eval: fnFormat},
	&function{name: "convertToJson", min: 1, max: 1, eval: fnConvertToJSON},
)

// IsFunction reports whether a template expression can call name. A named value
// with the name of a function can't be reached.
func IsFunction(name string) bool { return lookupFunction(TemplateFunctions, name) != nil }

// VariableRuntimeFunctions are the functions available in a $[ ] expression
// in the value of a variable.
var VariableRuntimeFunctions = runtimeFunctions(
	&function{name: "counter", min: 0, max: 2},
)

// ConditionFunctions are the functions available in the condition of a stage
// or a job.
var ConditionFunctions = runtimeFunctions(
	&function{name: "always", min: 0, max: 0},
	&function{name: "canceled", min: 0, max: 0},
	&function{name: "failed", min: 0, max: -1},
	&function{name: "succeeded", min: 0, max: -1},
	&function{name: "succeededOrFailed", min: 0, max: -1},
)

// runtimeFunctions returns the template functions and fns. The server only
// parses runtime expressions before a run, so fns need no eval.
func runtimeFunctions(fns ...*function) map[string]*function {
	m := newFunctions(fns...)
	maps.Copy(m, TemplateFunctions)
	return m
}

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

func isIn(c *callContext) (bool, error) {
	needle, err := c.arg(0)
	if err != nil {
		return false, err
	}
	for i := 1; i < c.n(); i++ {
		v, err := c.arg(i)
		if err != nil {
			return false, err
		}
		if equal(needle, v) {
			return true, nil
		}
	}
	return false, nil
}

func fnIn(c *callContext) (Value, error) {
	found, err := isIn(c)
	return Bool(found), err
}

func fnNotIn(c *callContext) (Value, error) {
	found, err := isIn(c)
	return Bool(!found), err
}

// fnContainsValue looks for a value among the items of an array or the
// property values of an object. Anything else contains nothing.
func fnContainsValue(c *callContext) (Value, error) {
	collection, err := c.arg(0)
	if err != nil {
		return Value{}, err
	}
	// Without a collection the value sought isn't evaluated
	// (dfz_containsvalue_bool_lazy, dfz_containsvalue_null_lazy).
	if collection.kind != KindArray && collection.kind != KindObject {
		return Bool(false), nil
	}
	sought, err := c.arg(1)
	if err != nil {
		return Value{}, err
	}
	// The value sought is the left side of the comparison, so its type
	// wins: containsValue(split('1,a', ','), 1) compares numbers.
	for _, item := range children(collection) {
		if err := item.badErr(false); err != nil {
			return Value{}, err
		}
		if equal(sought, item) {
			return Bool(true), nil
		}
	}
	return Bool(false), nil
}

// stringTest makes contains, startsWith and endsWith, which ignore case:
// match gets both strings in upper case.
func stringTest(match func(s, sub []uint16) bool) func(c *callContext) (Value, error) {
	return func(c *callContext) (Value, error) {
		s, err := allStrings(c)
		if err != nil {
			return Value{}, err
		}
		return Bool(match(upperUTF16(s[0]), upperUTF16(s[1]))), nil
	}
}

func containsUTF16(s, sub []uint16) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if slices.Equal(s[i:i+len(sub)], sub) {
			return true
		}
	}
	return false
}

// stringMap makes a function of one string that gives a string.
func stringMap(f func(string) string) func(c *callContext) (Value, error) {
	return func(c *callContext) (Value, error) {
		s, err := allStrings(c)
		if err != nil {
			return Value{}, err
		}
		return Str(f(s[0])), nil
	}
}

// allStrings evaluates the arguments and converts them to strings.
// Each argument is converted before the next is evaluated
// (dfz_split_array_first, dfz_replace_array_first).
func allStrings(c *callContext) ([]string, error) {
	out := make([]string, len(c.args))
	for i := range c.args {
		var err error
		if out[i], err = c.stringArg(i); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// fnReplace replaces every occurrence, with case. An empty search string
// leaves the input as it is. The replacement is optional and defaults to "",
// which the documentation doesn't mention.
func fnReplace(c *callContext) (Value, error) {
	in, err := c.stringArg(0)
	if err != nil {
		return Value{}, err
	}
	old, err := c.stringArg(1)
	if err != nil {
		return Value{}, err
	}
	// An empty search string leaves the input as it is, and the
	// replacement isn't evaluated (dfz_replace_empty_lazy).
	if old == "" {
		return Str(in), nil
	}
	repl := ""
	if len(c.args) == 3 {
		if repl, err = c.stringArg(2); err != nil {
			return Value{}, err
		}
	}
	s := []string{in, old, repl}
	if err := checkLength(len(s[0]) + strings.Count(s[0], s[1])*(len(s[2])-len(s[1]))); err != nil {
		return Value{}, err
	}
	return Str(strings.ReplaceAll(s[0], s[1], s[2])), nil
}

// fnSplit splits on the whole separator string. An empty separator gives the
// input as a single item, and an empty input one empty item.
func fnSplit(c *callContext) (Value, error) {
	s, err := allStrings(c)
	if err != nil {
		return Value{}, err
	}
	if s[1] == "" {
		return collectionOf(Str(s[0])), nil
	}
	parts := strings.Split(s[0], s[1])
	items := make([]Value, len(parts))
	for i, p := range parts {
		items[i] = Str(p)
	}
	return collectionOf(items...), nil
}

// fnJoin joins the items of an array; an item that is an array or object
// becomes an empty string. Any other value is returned as a string, an
// object as an empty one.
func fnJoin(c *callContext) (Value, error) {
	collection, err := c.arg(1)
	if err != nil {
		return Value{}, err
	}
	// Without an array the separator isn't evaluated (dfz_join_sep_error_string).
	if collection.kind != KindArray {
		s, _ := collection.AsString()
		return Str(s), nil
	}
	parts := make([]string, len(collection.arr.Items))
	for i, item := range collection.arr.Items {
		if err := item.badErr(false); err != nil {
			return Value{}, err
		}
		parts[i], _ = item.AsString()
	}
	// The separator is evaluated only when it is put between two items: one
	// with an error is no error in a join of a single item
	// (dfz_join_one_item_sep_error).
	sep := ""
	if len(parts) > 1 {
		if sep, err = c.stringArg(0); err != nil {
			return Value{}, err
		}
	}
	n := len(sep) * (len(parts) - 1)
	for _, p := range parts {
		n += len(p)
	}
	if err := checkLength(n); err != nil {
		return Value{}, err
	}
	return Str(strings.Join(parts, sep)), nil
}

func fnLength(c *callContext) (Value, error) {
	v, err := c.arg(0)
	if err != nil {
		return Value{}, err
	}
	switch {
	case v.kind == KindString:
		return Num(NumberFromInt(int64(utf16Len(v.s)))), nil
	case v.kind == KindArray && !v.arr.filtered: // the server can't count the result of a wildcard
		return Num(NumberFromInt(int64(len(v.arr.Items)))), nil
	case v.kind == KindObject && !v.obj.notCollection:
		return Num(NumberFromInt(int64(v.obj.Len()))), nil
	default:
		return Value{}, &EvalError{Msg: fmt.Sprintf("Kind '%s' not supported. Only arrays, strings, dictionaries, or collections are supported for the length function.", errorKindName(v))}
	}
}

// fnCoalesce gives the first argument that is neither null nor "", or the
// last one.
func fnCoalesce(c *callContext) (Value, error) {
	var last Value
	for i := 0; i < c.n(); i++ {
		v, err := c.arg(i)
		if err != nil {
			return Value{}, err
		}
		if v.kind != KindNull && (v.kind != KindString || v.s != "") {
			return v, nil
		}
		last = v
	}
	return last, nil
}

// fnIif evaluates all three arguments, unlike and/or: an error in the branch
// that isn't taken is still raised.
func fnIif(c *callContext) (Value, error) {
	vals, err := c.all()
	if err != nil {
		return Value{}, err
	}
	if vals[0].Truthy() {
		return vals[1], nil
	}
	return vals[2], nil
}

// fnSubstring is .NET's String.Substring: substring(s, start) or
// substring(s, start, length), in UTF-16 code units. The errors are .NET's,
// with the name of its parameter on a second line, checked in .NET's order.
func fnSubstring(c *callContext) (Value, error) {
	// The string is converted before the rest are evaluated
	// (dfz_substring_array_first); they are all evaluated before the start
	// is converted.
	s, err := c.stringArg(0)
	if err != nil {
		return Value{}, err
	}
	startArg, err := c.arg(1)
	if err != nil {
		return Value{}, err
	}
	var lengthArg Value
	if len(c.args) == 3 {
		if lengthArg, err = c.arg(2); err != nil {
			return Value{}, err
		}
	}
	u := utf16.Encode([]rune(s))
	start, err := int32Arg(startArg)
	if err != nil {
		return Value{}, err
	}
	length := len(u) - start
	if len(c.args) == 3 {
		if length, err = int32Arg(lengthArg); err != nil {
			return Value{}, err
		}
	}
	argErr := func(msg, param string) error {
		return &EvalError{Msg: msg + "\nParameter name: " + param}
	}
	switch {
	case start < 0:
		return Value{}, argErr("StartIndex cannot be less than zero.", "startIndex")
	case start > len(u):
		return Value{}, argErr("startIndex cannot be larger than length of string.", "startIndex")
	case length < 0:
		return Value{}, argErr("Length cannot be less than zero.", "length")
	case start > len(u)-length:
		return Value{}, argErr("Index and length must refer to a location within the string.", "length")
	}
	// The server works with half of a surrogate pair, but can't write it into
	// the pipeline. A Go string can't hold it.
	if length > 0 && (splitsPair(u, start) || splitsPair(u, start+length)) {
		return Value{}, &NotImplementedError{What: "substring() that cuts a surrogate pair"}
	}
	return Str(string(utf16.Decode(u[start : start+length]))), nil
}

// splitsPair reports whether i is in the middle of a surrogate pair.
func splitsPair(u []uint16, i int) bool {
	return i > 0 && i < len(u) && utf16.DecodeRune(rune(u[i-1]), rune(u[i])) != unicode.ReplacementChar
}

// int32Arg converts a function argument to a number and rounds it, halves to
// the even integer.
func int32Arg(v Value) (int, error) {
	n, ok := v.asNumber()
	if !ok {
		return 0, conversionError(v, KindNumber)
	}
	return toInt32(roundHalfEven(n.rat()))
}

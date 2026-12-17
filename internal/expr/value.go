package expr

import (
	"fmt"
	"iter"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"

	"go.yaml.in/yaml/v3"
)

// Kind is the type of a Value.
type Kind int

const (
	KindNull Kind = iota
	KindBoolean
	KindNumber
	KindString
	KindVersion
	KindArray
	KindObject
)

func (k Kind) String() string {
	return [...]string{"Null", "Boolean", "Number", "String", "Version", "Array", "Object"}[k]
}

// Value is the result of an expression. Only the field of its kind is set.
type Value struct {
	kind Kind
	b    bool
	n    Number
	s    string
	v    Version
	arr  *Array
	obj  *Object
	// bad marks a YAML scalar that doesn't fit a decimal. The server
	// converts a scalar only when it is used, so the error comes where an
	// expression uses it (badErr), not where the YAML is read.
	bad bool
}

// badErr is the error of a value that holds a scalar out of the decimal
// range: the value itself, or with deep, anything in it.
func (v Value) badErr(deep bool) error {
	if v.bad {
		return &EvalError{Msg: "Value was either too large or too small for a Decimal."}
	}
	if !deep {
		return nil
	}
	for _, c := range children(v) {
		if err := c.badErr(true); err != nil {
			return err
		}
	}
	return nil
}

// Used returns the error the server gives when v is written into the pipeline
// and holds, anywhere in it, a YAML number that is out of the decimal range.
func (v Value) Used() error { return v.badErr(true) }

// Array is a sequence. It is a pointer in Value so that eq can compare
// identity: an array equals only itself, not another with the same items.
type Array struct {
	Items []Value
	// collection marks an array made by a function such as split(). The
	// server calls it "Object" in conversion errors, and a YAML sequence
	// "Array".
	collection bool
	// filtered marks the result of a wildcard (.* or [*]): a property or
	// index after it applies to each item.
	filtered bool
	node     *yaml.Node // the sequence it was read from (FromYAML)
}

// Object is a mapping that keeps the order of its keys.
//
// The keys of a YAML mapping are looked up with case: parameters.o.key
// doesn't find Key. The containers the server builds, such as parameters
// itself, ignore case.
type Object struct {
	keys       []string
	vals       []Value
	ignoreCase bool
	// missing, if set, gives the error for reading a key that isn't there.
	// Without one, a missing key is null.
	missing func(key string) error
	// notCollection makes length() fail, as on variables.
	notCollection bool
	node          *yaml.Node // the mapping it was read from (FromYAML)
}

// NewObject returns an empty object whose keys are looked up with case, like
// a mapping read from YAML.
func NewObject() *Object { return &Object{} }

// NewObjectIgnoreCase returns an empty object whose keys ignore case.
func NewObjectIgnoreCase() *Object { return &Object{ignoreCase: true} }

// NewParameters returns an empty parameters container: keys ignore case, and
// reading one that isn't there is an error.
func NewParameters() *Object {
	return &Object{ignoreCase: true, missing: func(key string) error {
		return &EvalError{Msg: fmt.Sprintf("Key not found '%s'", key)}
	}}
}

// Lenient returns the object with the same properties, in which a missing key
// is null.
func (o *Object) Lenient() *Object {
	lenient := *o
	lenient.missing = nil
	return &lenient
}

// OnMissing sets what reading a key that isn't there gives: an error, or null
// if missing returns nil.
func (o *Object) OnMissing(missing func(key string) error) { o.missing = missing }

// NewVariables returns an empty variables container: keys ignore case, and
// length() doesn't count it.
func NewVariables() *Object { return &Object{ignoreCase: true, notCollection: true} }

func (o *Object) find(key string) int {
	for i, k := range o.keys {
		if k == key || (o.ignoreCase && equalFoldOrdinal(k, key)) {
			return i
		}
	}
	return -1
}

// Set adds or replaces a property.
func (o *Object) Set(key string, v Value) {
	if i := o.find(key); i >= 0 {
		o.vals[i] = v
		return
	}
	o.keys = append(o.keys, key)
	o.vals = append(o.vals, v)
}

// Get returns a property.
func (o *Object) Get(key string) (Value, bool) {
	if i := o.find(key); i >= 0 {
		return o.vals[i], true
	}
	return Null(), false
}

// Len returns the number of properties.
func (o *Object) Len() int { return len(o.keys) }

// All gives the properties in order.
func (o *Object) All() iter.Seq2[string, Value] {
	return func(yield func(string, Value) bool) {
		for i, k := range o.keys {
			if !yield(k, o.vals[i]) {
				return
			}
		}
	}
}

// lookup reads a property for an expression.
func (o *Object) lookup(key string) (Value, error) {
	v, ok := o.Get(key)
	if !ok && o.missing != nil {
		return v, o.missing(key)
	}
	return v, nil
}

func Null() Value                  { return Value{kind: KindNull} }
func Bool(b bool) Value            { return Value{kind: KindBoolean, b: b} }
func Num(n Number) Value           { return Value{kind: KindNumber, n: n} }
func Str(s string) Value           { return Value{kind: KindString, s: s} }
func Ver(v Version) Value          { return Value{kind: KindVersion, v: v} }
func ArrayOf(items ...Value) Value { return Value{kind: KindArray, arr: &Array{Items: items}} }
func ObjectOf(o *Object) Value     { return Value{kind: KindObject, obj: o} }

// Node gives the YAML node an array or an object was read from (FromYAML,
// WithNode), with the place of its items; nil for any other value. Lint names
// a place in a value passed to a template by it.
func (v Value) Node() *yaml.Node {
	switch {
	case v.arr != nil:
		return v.arr.node
	case v.obj != nil:
		return v.obj.node
	}
	return nil
}

// WithoutNodes forgets the nodes v and everything in it were read from: for a
// value whose YAML is in no file, such as one a run is started with.
func WithoutNodes(v Value) Value {
	switch {
	case v.arr != nil:
		v.arr.node = nil
		for _, item := range v.arr.Items {
			WithoutNodes(item)
		}
	case v.obj != nil:
		v.obj.node = nil
		for _, item := range v.obj.vals {
			WithoutNodes(item)
		}
	}
	return v
}

// WithNode notes that v, an array or an object just made, was read from n.
func WithNode(v Value, n *yaml.Node) Value {
	switch {
	case v.arr != nil:
		v.arr.node = n
	case v.obj != nil:
		v.obj.node = n
	}
	return v
}

// collectionOf returns an array made by a function, such as split().
func collectionOf(items ...Value) Value {
	return Value{kind: KindArray, arr: &Array{Items: items, collection: true}}
}

// filteredOf returns the result of a wildcard.
func filteredOf(items []Value) Value {
	return Value{kind: KindArray, arr: &Array{Items: items, collection: true, filtered: true}}
}

func (v Value) Kind() Kind      { return v.kind }
func (v Value) Array() *Array   { return v.arr }
func (v Value) Object() *Object { return v.obj }

// Truthy converts v to a boolean: null, false, 0 and "" are false.
func (v Value) Truthy() bool {
	switch v.kind {
	case KindNull:
		return false
	case KindBoolean:
		return v.b
	case KindNumber:
		return !v.n.IsZero()
	case KindString:
		return v.s != ""
	default:
		return true
	}
}

// AsString converts v to a string. Arrays and objects can't be converted.
func (v Value) AsString() (string, bool) {
	switch v.kind {
	case KindNull:
		return "", true
	case KindBoolean:
		if v.b {
			return "True", true
		}
		return "False", true
	case KindNumber:
		return v.n.String(), true
	case KindString:
		return v.s, true
	case KindVersion:
		return v.v.String(), true
	default:
		return "", false
	}
}

func (v Value) asNumber() (Number, bool) {
	switch v.kind {
	case KindNull:
		return NumberFromInt(0), true
	case KindBoolean:
		if v.b {
			return NumberFromInt(1), true
		}
		return NumberFromInt(0), true
	case KindNumber:
		return v.n, true
	case KindString:
		return parseNumberString(v.s)
	default:
		return Number{}, false
	}
}

func (v Value) asVersion() (Version, bool) {
	switch v.kind {
	case KindVersion:
		return v.v, true
	case KindNumber:
		return parseVersion(v.n.String())
	case KindString:
		return parseVersion(v.s)
	default:
		return Version{}, false
	}
}

// convertTo converts v to kind k, the way comparisons convert their right
// operand to the type of the left one.
func (v Value) convertTo(k Kind) (Value, bool) {
	if v.kind == k {
		return v, true
	}
	switch k {
	case KindNull:
		// Only the empty string converts to null.
		return Null(), v.kind == KindString && v.s == ""
	case KindBoolean:
		return Bool(v.Truthy()), true
	case KindNumber:
		n, ok := v.asNumber()
		return Num(n), ok
	case KindString:
		s, ok := v.AsString()
		return Str(s), ok
	case KindVersion:
		ver, ok := v.asVersion()
		return Ver(ver), ok
	default:
		return Value{}, false
	}
}

// errorKindName is the type name of v in a conversion error.
func errorKindName(v Value) string {
	if v.kind == KindArray && v.arr.collection {
		return "Object"
	}
	return v.kind.String()
}

// display formats v for an error message: a string in quotes, a number,
// boolean or null bare ("Value: 1.5", "Value: True", "Value: Null"), a
// version with a v ("Value: v1.2.3"), and the type name for an array
// or object ("Value: Object").
func (v Value) display() string {
	switch v.kind {
	case KindString:
		return "'" + v.s + "'"
	case KindNull:
		return "Null"
	case KindVersion:
		return "v" + v.v.String()
	case KindBoolean, KindNumber:
		s, _ := v.AsString()
		return s
	default:
		return errorKindName(v)
	}
}

func conversionError(v Value, to Kind) error {
	return &EvalError{Msg: fmt.Sprintf("Unable to convert from %s to %s. Value: %s", errorKindName(v), to, v.display())}
}

// toString converts v to a string for a function argument.
func toString(v Value) (string, error) {
	s, ok := v.AsString()
	if !ok {
		return "", conversionError(v, KindString)
	}
	return s, nil
}

// equal implements eq: the right side is converted to the type of the left
// side, and a failed conversion means not equal.
func equal(l, r Value) bool {
	rc, ok := r.convertTo(l.kind)
	if !ok {
		return false
	}
	switch l.kind {
	case KindNull:
		return true
	case KindBoolean:
		return l.b == rc.b
	case KindNumber:
		return l.n.Cmp(rc.n) == 0
	case KindString:
		return equalFoldOrdinal(l.s, rc.s)
	case KindVersion:
		return l.v.Cmp(rc.v) == 0
	case KindArray:
		return l.arr == rc.arr
	default: // KindObject
		return l.obj == rc.obj
	}
}

// compare implements gt, ge, lt and le. Unlike eq, a failed conversion is an
// error. A left side that isn't a boolean, number, string or version is
// first converted to a number: null is 0, and an array or object is an error
// whatever the right side is.
func compare(l, r Value) (int, error) {
	switch l.kind {
	case KindNull, KindArray, KindObject:
		n, ok := l.asNumber()
		if !ok {
			return 0, conversionError(l, KindNumber)
		}
		l = Num(n)
	}
	rc, ok := r.convertTo(l.kind)
	if !ok {
		return 0, conversionError(r, l.kind)
	}
	switch l.kind {
	case KindBoolean:
		switch {
		case l.b == rc.b:
			return 0, nil
		case l.b:
			return 1, nil
		default:
			return -1, nil
		}
	case KindNumber:
		return l.n.Cmp(rc.n), nil
	case KindString:
		return compareOrdinalIgnoreCase(l.s, rc.s), nil
	default: // KindVersion; other kinds became a number above
		return l.v.Cmp(rc.v), nil
	}
}

// The server's case mapping is Unicode simple case mapping with two limits,
// found by mapping every cased character:
//
//   - only mappings that map back: σ↔Σ, but ς, ı, ſ, µ, ǅ, ẞ and the
//     Kelvin, Angstrom and Ohm signs stay as they are;
//   - the tables are old: noServerUpper and noServerLower list the
//     characters Go maps and the server doesn't.
func upperRune(r rune) rune {
	m := unicode.ToUpper(r)
	if m == r || unicode.ToLower(m) != r || unicode.Is(noServerUpper, r) {
		return r
	}
	return m
}

func lowerRune(r rune) rune {
	m := unicode.ToLower(r)
	if m == r || unicode.ToUpper(m) != r || unicode.Is(noServerLower, r) {
		return r
	}
	return m
}

func toUpperInvariant(s string) string { return strings.Map(upperRune, s) }
func toLowerInvariant(s string) string { return strings.Map(lowerRune, s) }

// upperUTF16 maps s to upper case and returns UTF-16 code units for ordinal
// comparison, as .NET OrdinalIgnoreCase does.
func upperUTF16(s string) []uint16 { return utf16.Encode([]rune(FoldKey(s))) }

// FoldKey returns s in a form that two keys share if they are the same to the
// server but for their case.
func FoldKey(s string) string {
	return strings.Map(func(r rune) rune {
		if r > 0xFFFF {
			return r // a surrogate pair is two code units, never folded
		}
		return upperRune(r)
	}, s)
}

// compareOrdinalIgnoreCase is .NET StringComparison.OrdinalIgnoreCase: no
// culture rules and no multi-character folding, so "straße" != "STRASSE".
func compareOrdinalIgnoreCase(a, b string) int {
	return slices.Compare(upperUTF16(a), upperUTF16(b))
}

func equalFoldOrdinal(a, b string) bool { return compareOrdinalIgnoreCase(a, b) == 0 }

// utf16Len is the length of s as .NET counts it.
func utf16Len(s string) int { return len(utf16.Encode([]rune(s))) }

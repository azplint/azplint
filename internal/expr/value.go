package expr

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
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
)

func (k Kind) String() string {
	return [...]string{"Null", "Boolean", "Number", "String", "Version", "Array"}[k]
}

// Value is the result of an expression. Only the field of its kind is set.
type Value struct {
	kind Kind
	b    bool
	n    Number
	s    string
	v    Version
	arr  *Array
}

// Array is a sequence. It is a pointer in Value so that eq can compare
// identity: an array equals only itself, not another with the same items.
type Array struct {
	Items []Value
	// collection marks an array made by a function such as split(). The
	// server calls it "Object" in conversion errors, and a YAML sequence
	// "Array".
	collection bool
}

func Null() Value         { return Value{kind: KindNull} }
func Bool(b bool) Value   { return Value{kind: KindBoolean, b: b} }
func Num(n Number) Value  { return Value{kind: KindNumber, n: n} }
func Str(s string) Value  { return Value{kind: KindString, s: s} }
func Ver(v Version) Value { return Value{kind: KindVersion, v: v} }

// collectionOf returns an array made by a function, such as split().
func collectionOf(items ...Value) Value {
	return Value{kind: KindArray, arr: &Array{Items: items, collection: true}}
}

func (v Value) Kind() Kind { return v.kind }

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

// AsString converts v to a string. An array can't be converted.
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
// ("Value: Object").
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
	default: // KindArray
		return l.arr == rc.arr
	}
}

// compare implements gt, ge, lt and le. Unlike eq, a failed conversion is an
// error. A left side that isn't a boolean, number, string or version is
// first converted to a number: null is 0, and an array is an error whatever
// the right side is.
func compare(l, r Value) (int, error) {
	switch l.kind {
	case KindNull, KindArray:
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
func upperUTF16(s string) []uint16 {
	return utf16.Encode([]rune(strings.Map(func(r rune) rune {
		if r > 0xFFFF {
			return r // a surrogate pair is two code units, never folded
		}
		return upperRune(r)
	}, s)))
}

// compareOrdinalIgnoreCase is .NET StringComparison.OrdinalIgnoreCase: no
// culture rules and no multi-character folding, so "straße" != "STRASSE".
func compareOrdinalIgnoreCase(a, b string) int {
	return slices.Compare(upperUTF16(a), upperUTF16(b))
}

func equalFoldOrdinal(a, b string) bool { return compareOrdinalIgnoreCase(a, b) == 0 }

// utf16Len is the length of s as .NET counts it.
func utf16Len(s string) int { return len(utf16.Encode([]rune(s))) }

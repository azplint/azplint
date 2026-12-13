package expr

// Kind is the type of a Value.
type Kind int

const (
	KindNull Kind = iota
	KindBoolean
	KindNumber
	KindString
	KindVersion
)

// Value is the result of an expression. Only the field of its kind is set.
type Value struct {
	kind Kind
	b    bool
	n    Number
	s    string
	v    Version
}

func Null() Value         { return Value{kind: KindNull} }
func Bool(b bool) Value   { return Value{kind: KindBoolean, b: b} }
func Num(n Number) Value  { return Value{kind: KindNumber, n: n} }
func Str(s string) Value  { return Value{kind: KindString, s: s} }
func Ver(v Version) Value { return Value{kind: KindVersion, v: v} }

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

// AsString converts v to a string.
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

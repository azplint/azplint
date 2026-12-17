package expr

import (
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// LiteralTag is the tag of a scalar that was ${{ 'text' }} and has been replaced
// with its text: a string, though nothing around it says so. A tag in a file
// can't have a space.
const LiteralTag = "literal text"

// FromYAML converts a YAML node to a value the way the server reads template
// YAML. Its scalar rules are its own, not the YAML 1.2 core schema:
//
//   - only lowercase null, true and false are null and booleans; Null, True,
//     ~ and an empty value are strings ("" for empty);
//   - numbers follow plainScalar;
//   - quoted and block scalars are always strings.
//
// Mappings become objects whose keys are looked up with case.
func FromYAML(n *yaml.Node) (Value, error) {
	// The server's YAML reader rejects anchors before it reads anything.
	if a := findAnchor(n); a != "" {
		return Value{}, &EvalError{Msg: fmt.Sprintf("Anchors are not currently supported. Remove the anchor '%s'", a)}
	}
	return fromYAML(n)
}

func findAnchor(n *yaml.Node) string {
	if n.Anchor != "" {
		return n.Anchor
	}
	for _, c := range n.Content {
		if a := findAnchor(c); a != "" {
			return a
		}
	}
	return ""
}

func fromYAML(n *yaml.Node) (Value, error) {
	switch n.Kind {
	case yaml.SequenceNode:
		items := make([]Value, len(n.Content))
		for i, c := range n.Content {
			v, err := fromYAML(c)
			if err != nil {
				return Value{}, err
			}
			items[i] = v
		}
		return WithNode(ArrayOf(items...), n), nil
	case yaml.MappingNode:
		obj := NewObject()
		// Keys are looked up with case but must differ in more than case:
		// é and É clash.
		seen := NewObjectIgnoreCase()
		for i := 0; i+1 < len(n.Content); i += 2 {
			key := n.Content[i]
			if key.Kind != yaml.ScalarNode { // ? [a, b]
				return Value{}, &EvalError{Msg: "Expected mapping end"}
			}
			if _, dup := seen.Get(key.Value); dup {
				return Value{}, &EvalError{Msg: fmt.Sprintf("'%s' is already defined", key.Value)}
			}
			seen.Set(key.Value, Null())
			v, err := fromYAML(n.Content[i+1])
			if err != nil {
				return Value{}, err
			}
			obj.Set(key.Value, v)
		}
		return WithNode(ObjectOf(obj), n), nil
	default:
		if n.Tag == LiteralTag || n.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
			return Str(n.Value), nil
		}
		return plainScalar(n.Value), nil
	}
}

var (
	yamlDecimalRE = regexp.MustCompile(`^-?(\d+\.?\d*|\.\d+)([eE][-+]?\d+)?$`)
	yamlHexRE     = regexp.MustCompile(`^0[xX][0-9a-fA-F]+$`)
	yamlOctalRE   = regexp.MustCompile(`^0[0-9]+$`)

	maxUint64  = new(big.Int).SetUint64(math.MaxUint64)
	maxFloat64 = new(big.Rat).SetFloat64(math.MaxFloat64)
)

// plainScalar types an unquoted YAML scalar. Anything that isn't a number by
// these rules is a string, such as +1, 0o10, 0b101, 1_000 and .inf:
//
//   - hex (0x...) and octal (0 followed by digits) are 64-bit integers: a
//     value above Int64 wraps around (0xFFFFFFFFFFFFFFFF is -1), and one
//     above UInt64, or an octal with an 8 or 9, is a string;
//   - any other scalar that starts with 0 and a digit (00.5) is a string;
//   - an integer is exact and must fit in a decimal, or it is a bad value;
//   - a number with a point or an exponent goes through a double, so it
//     keeps 15 significant digits, at most 28 of them after the point (1e-29
//     is 0): beyond the double range it is a string (1e400), beyond the
//     decimal range a bad value (1e29, and 7.9228162514264337593543950335e28,
//     which rounds up).
func plainScalar(s string) Value {
	switch s {
	case "null":
		return Null()
	case "true":
		return Bool(true)
	case "false":
		return Bool(false)
	}
	switch {
	case yamlHexRE.MatchString(s):
		return int64Scalar(s, s[2:], 16)
	case yamlOctalRE.MatchString(s):
		return int64Scalar(s, s[1:], 8)
	case len(s) > 1 && s[0] == '0' && s[1] >= '0' && s[1] <= '9':
		return Str(s)
	case !yamlDecimalRE.MatchString(s):
		return Str(s)
	}

	bad := Value{kind: KindString, s: s, bad: true}
	if strings.ContainsAny(s, ".eE") {
		f, err := strconv.ParseFloat(s, 64)
		if err != nil { // out of the double range
			return Str(s)
		}
		if new(big.Rat).SetFloat64(math.Abs(f)).Cmp(maxDecimal) > 0 {
			return bad
		}
		r, _ := fitDecimal(mustRat(strconv.FormatFloat(math.Abs(f), 'g', 15, 64)), maxScale)
		if f < 0 {
			r.Neg(r)
		}
		return Num(Number{r})
	}
	r, _ := new(big.Rat).SetString(s)
	abs := new(big.Rat).Abs(r)
	switch {
	case abs.Cmp(maxFloat64) > 0:
		return Str(s)
	case abs.Cmp(maxDecimal) > 0:
		return bad
	default:
		return Num(Number{r})
	}
}

// int64Scalar parses the digits of a hex or octal scalar s as a 64-bit
// pattern, read as a signed Int64.
func int64Scalar(s, digits string, base int) Value {
	i, ok := new(big.Int).SetString(digits, base)
	if !ok || i.Cmp(maxUint64) > 0 {
		return Str(s)
	}
	return Num(NumberFromInt(int64(i.Uint64()))) //nolint:gosec // G115: the 64-bit pattern read as signed, on purpose
}

package expr

import (
	"math"
	"math/big"
	"strings"
)

// Number is a numeric value. Azure DevOps uses .NET System.Decimal: exact
// decimal fractions, at most 28 digits after the point and a range of
// ±79228162514264337593543950335. A double would lose precision above 2^53,
// which the server doesn't.
type Number struct {
	r *big.Rat
}

const maxScale = 28

var (
	maxDecimal = mustRat("79228162514264337593543950335")
	ten        = big.NewInt(10)
)

func mustRat(s string) *big.Rat {
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		panic("bad rat " + s)
	}
	return r
}

// NumberFromInt returns n as a Number.
func NumberFromInt(n int64) Number {
	return Number{new(big.Rat).SetInt64(n)}
}

func (n Number) rat() *big.Rat {
	if n.r == nil {
		return new(big.Rat)
	}
	return n.r
}

// Cmp compares n and m.
func (n Number) Cmp(m Number) int { return n.rat().Cmp(m.rat()) }

// IsZero reports whether n is zero.
func (n Number) IsZero() bool { return n.rat().Sign() == 0 }

// parseNumberLiteral parses a number token in an expression: an optional
// leading '-', digits and at most one decimal point.
func parseNumberLiteral(s string) (Number, bool) {
	neg := false
	if strings.HasPrefix(s, "-") {
		neg = true
		s = s[1:]
	}
	return parseUnsigned(s, neg)
}

// Whitespace is what .NET trims from a number: the ASCII white space.
const Whitespace = " \t\n\v\f\r"

// parseNumberString converts a string value to a number the way the server
// does: surrounding whitespace, a leading sign and thousands separators are
// allowed; exponents and hex are not. An empty string is zero, but a string
// of only whitespace is not a number.
func parseNumberString(s string) (Number, bool) {
	if s == "" {
		return NumberFromInt(0), true
	}
	s = strings.Trim(s, Whitespace)
	if s == "" {
		return Number{}, false
	}
	neg := false
	switch s[0] {
	case '-':
		neg = true
		s = s[1:]
	case '+':
		s = s[1:]
	}
	intPart, frac, hasPoint := strings.Cut(s, ".")
	var b strings.Builder
	sawDigit := false
	for _, c := range intPart {
		switch {
		case c >= '0' && c <= '9':
			sawDigit = true
			b.WriteRune(c)
		case c == ',' && sawDigit:
			// thousands separator
		default:
			return Number{}, false
		}
	}
	if hasPoint {
		b.WriteByte('.')
		b.WriteString(frac)
	}
	return parseUnsigned(b.String(), neg)
}

// parseUnsigned parses digits with an optional decimal point and applies the
// limits of System.Decimal.
func parseUnsigned(s string, neg bool) (Number, bool) {
	intPart, frac, _ := strings.Cut(s, ".")
	if intPart == "" && frac == "" {
		return Number{}, false
	}
	for _, part := range []string{intPart, frac} {
		for _, c := range part {
			if c < '0' || c > '9' {
				return Number{}, false
			}
		}
	}
	r, ok := fitDecimal(mustRat("0"+intPart+"."+frac+"0"), min(len(frac), maxScale))
	if !ok {
		return Number{}, false
	}
	if neg {
		r.Neg(r)
	}
	return Number{r}, true
}

// fitDecimal rounds r, which isn't negative, to what a decimal can hold: its
// digits, read without the point, are at most maxDecimal. It keeps as many
// digits after the point as fit, up to places; halves go to the even digit.
// It fails if r is too large even without a fraction.
func fitDecimal(r *big.Rat, places int) (*big.Rat, bool) {
	for ; places >= 0; places-- {
		scale := new(big.Int).Exp(ten, big.NewInt(int64(places)), nil)
		digits := roundHalfEven(new(big.Rat).Mul(r, new(big.Rat).SetInt(scale)))
		if digits.Cmp(maxDecimal.Num()) <= 0 {
			return new(big.Rat).SetFrac(digits, scale), true
		}
	}
	return nil, false
}

// roundHalfEven rounds r to an integer, halves to the even one.
func roundHalfEven(r *big.Rat) *big.Int {
	num := new(big.Int).Abs(r.Num())
	q, rem := new(big.Int).QuoRem(num, r.Denom(), new(big.Int))
	half := new(big.Int).Lsh(rem, 1).Cmp(r.Denom())
	if half > 0 || half == 0 && q.Bit(0) == 1 {
		q.Add(q, big.NewInt(1))
	}
	if r.Sign() < 0 {
		q.Neg(q)
	}
	return q
}

// String formats n as the server does when it converts a number to a string:
// at most 7 digits after the point, rounded half away from zero (FloatString
// does that), no trailing zeros, and never "-0".
func (n Number) String() string {
	s := strings.TrimRight(n.rat().FloatString(7), "0")
	s = strings.TrimSuffix(s, ".")
	if s == "-0" {
		return "0"
	}
	return s
}

// arrayIndex converts n to an array index the way the server does: rounded
// down, so -0.9 is -1. A negative index is out of range whatever its size;
// a positive one must fit in an Int32.
func (n Number) arrayIndex() (int, error) {
	r := n.rat()
	q := new(big.Int).Div(r.Num(), r.Denom()) // rounds down: the denominator is positive
	if q.Sign() < 0 {
		return -1, nil
	}
	return toInt32(q)
}

// toInt32 returns i as an int if it fits in an Int32.
func toInt32(i *big.Int) (int, error) {
	if i.Cmp(big.NewInt(math.MinInt32)) < 0 || i.Cmp(big.NewInt(math.MaxInt32)) > 0 {
		return 0, &EvalError{Msg: "Value was either too large or too small for an Int32."}
	}
	return int(i.Int64()), nil
}

// ParseDecimal parses a number as the server reads a number parameter
// (.NET decimal with NumberStyles.Number): like a string in an expression,
// with surrounding whitespace, thousands separators after the first digit
// and an optional point, and a sign either leading or trailing ("1-" is
// -1). Unlike in an expression, an empty string isn't a number.
//
// text is what .NET gives back for it: without sign or separators noise, but
// with the fraction digits as written, so "1.0" stays "1.0" while " 1" is "1".
func ParseDecimal(s string) (n Number, text string, ok bool) {
	s = strings.Trim(s, Whitespace)
	neg := false
	if s != "" && (s[len(s)-1] == '-' || s[len(s)-1] == '+') {
		if s[0] == '-' || s[0] == '+' {
			return Number{}, "", false
		}
		neg = s[len(s)-1] == '-'
		s = strings.TrimRight(s[:len(s)-1], Whitespace)
	}
	if s == "" {
		return Number{}, "", false
	}
	if n, ok = parseNumberString(s); !ok {
		return Number{}, "", false
	}
	if neg {
		n = Number{new(big.Rat).Neg(n.rat())}
	}
	digits := s
	if s[0] == '-' || s[0] == '+' {
		neg, digits = s[0] == '-', s[1:]
	}
	return n, decimalText(digits, neg), true
}

// decimalText is the text of ParseDecimal for the digits s.
func decimalText(s string, neg bool) string {
	intPart, frac, _ := strings.Cut(strings.ReplaceAll(s, ",", ""), ".")
	intPart = strings.TrimLeft(intPart, "0")
	if intPart == "" {
		intPart = "0"
	}
	out := intPart
	if frac != "" {
		out += "." + frac
	}
	if neg && strings.Trim(out, "0.") != "" {
		out = "-" + out
	}
	return out
}

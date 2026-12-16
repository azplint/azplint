package expr

import (
	"fmt"
	"strconv"
	"strings"
)

// maxLength is the longest string expressions make, in bytes. The server takes
// a value of 2^20 characters and refuses one of 2^23 with "Maximum object size
// exceeded" (evl_size_*); how it counts in between isn't known.
const maxLength = 1 << 20

// checkLength fails for a string of n bytes that is too long (maxLength).
func checkLength(n int) error {
	if n > maxLength {
		return &NotImplementedError{What: fmt.Sprintf("a string longer than %d characters", maxLength)}
	}
	return nil
}

// fnFormat implements format(): {N} inserts argument N, {{ and }} are literal
// braces. Unlike .NET String.Format there is no alignment, and a format
// specifier after ':' is only accepted when empty; the server allows
// specifiers only for dates, which templates don't have.
//
// The whole format string is checked first. Then the arguments are evaluated
// in the order they are inserted, and those it doesn't name not at all.
func fnFormat(c *callContext) (Value, error) {
	v, err := c.arg(0)
	if err != nil {
		return Value{}, err
	}
	format, err := toString(v)
	if err != nil {
		return Value{}, err
	}
	parts, err := parseFormat(format, c.n()-1)
	if err != nil {
		return Value{}, err
	}

	var b strings.Builder
	args := map[int]Value{} // evaluated so far
	for _, p := range parts {
		if err := checkLength(b.Len() + len(p.text)); err != nil {
			return Value{}, err
		}
		if p.arg == 0 {
			b.WriteString(p.text)
			continue
		}
		v, done := args[p.arg]
		if !done {
			if v, err = c.arg(p.arg); err != nil {
				return Value{}, err
			}
			args[p.arg] = v
		}
		s, err := toString(v)
		if err != nil {
			return Value{}, err
		}
		if p.spec != "" {
			return Value{}, &EvalError{Msg: fmt.Sprintf("The format specifiers '%s' are not valid for objects of type '%s'", p.spec, v.kind)}
		}
		if err := checkLength(b.Len() + len(s)); err != nil {
			return Value{}, err
		}
		b.WriteString(s)
	}
	return Str(b.String()), nil
}

// formatPart is a piece of a format string: text, or a placeholder.
type formatPart struct {
	text string
	arg  int    // which argument of format() to insert, 0 for text
	spec string // what follows the ':' in a placeholder
}

// parseFormat splits a format string that has n arguments to insert.
func parseFormat(format string, n int) ([]formatPart, error) {
	invalid := &EvalError{Msg: "The following format string is invalid: " + format}
	var parts []formatPart
	rest := format
	for rest != "" {
		i := strings.IndexAny(rest, "{}")
		if i < 0 {
			return append(parts, formatPart{text: rest}), nil
		}
		if i+1 < len(rest) && rest[i+1] == rest[i] { // {{ or }}
			parts = append(parts, formatPart{text: rest[:i+1]})
			rest = rest[i+2:]
			continue
		}
		if rest[i] == '}' {
			return nil, invalid
		}
		parts = append(parts, formatPart{text: rest[:i]})

		index, spec, after, ok := cutPlaceholder(rest[i+1:])
		if !ok {
			return nil, invalid
		}
		arg, ok := parseArgIndex(index)
		if !ok {
			return nil, invalid
		}
		if arg >= n {
			return nil, &EvalError{Msg: "The following format string references more arguments than were supplied: " + format}
		}
		parts = append(parts, formatPart{arg: arg + 1, spec: spec})
		rest = after
	}
	return parts, nil
}

// cutPlaceholder cuts s after the '}' that ends a placeholder, whose '{' is
// already gone. In a specifier }} is a literal '}': {0:a}}b} has the
// specifier a}b. ok is false if the placeholder doesn't end.
func cutPlaceholder(s string) (index, spec, after string, ok bool) {
	i := strings.IndexAny(s, ":}")
	if i < 0 {
		return "", "", "", false
	}
	index, after = s[:i], s[i+1:]
	if s[i] == '}' {
		return index, "", after, true
	}
	for {
		before, rest, found := strings.Cut(after, "}")
		if !found {
			return "", "", "", false
		}
		spec += before
		if !strings.HasPrefix(rest, "}") {
			return index, spec, rest, true
		}
		spec += "}"
		after = rest[1:]
	}
}

// parseArgIndex reads an index the way the server does, as a byte: only
// digits, leading zeros allowed ("{00}" is argument 0), at most 255. "{256}",
// "{ 0 }" and "{-1}" are invalid.
func parseArgIndex(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	s = strings.TrimLeft(s, "0")
	if len(s) > 3 {
		return 0, false
	}
	n, _ := strconv.Atoi(s) // "" after the zeros is 0
	return n, n <= 255
}

// fnConvertToJSON writes a value as indented JSON, the way Newtonsoft.Json
// does on the server: two spaces, "key": value, non-ASCII characters kept.
func fnConvertToJSON(c *callContext) (Value, error) {
	v, err := c.arg(0)
	if err != nil {
		return Value{}, err
	}
	if err := v.badErr(true); err != nil {
		return Value{}, err
	}
	s := JSON(v)
	if err := checkLength(len(s)); err != nil {
		return Value{}, err
	}
	return Str(s), nil
}

// JSON is v as convertToJson writes it.
func JSON(v Value) string {
	var b strings.Builder
	writeJSON(&b, v, 0)
	return b.String()
}

func writeJSON(b *strings.Builder, v Value, depth int) {
	indent := func(d int) {
		b.WriteByte('\n')
		b.WriteString(strings.Repeat("  ", d))
	}
	switch v.kind {
	case KindNull:
		b.WriteString("null")
	case KindBoolean:
		b.WriteString(strconv.FormatBool(v.b))
	case KindNumber:
		b.WriteString(v.n.String())
	case KindString:
		writeJSONString(b, v.s)
	case KindVersion:
		writeJSONString(b, v.v.String())
	case KindArray:
		if len(v.arr.Items) == 0 {
			b.WriteString("[]")
			return
		}
		b.WriteByte('[')
		for i, item := range v.arr.Items {
			if i > 0 {
				b.WriteByte(',')
			}
			indent(depth + 1)
			writeJSON(b, item, depth+1)
		}
		indent(depth)
		b.WriteByte(']')
	case KindObject:
		if v.obj.Len() == 0 {
			b.WriteString("{}")
			return
		}
		b.WriteByte('{')
		for i, k := range v.obj.keys {
			if i > 0 {
				b.WriteByte(',')
			}
			indent(depth + 1)
			writeJSONString(b, k)
			b.WriteString(": ")
			writeJSON(b, v.obj.vals[i], depth+1)
		}
		indent(depth)
		b.WriteByte('}')
	}
}

func writeJSONString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\u0085', '\u2028', '\u2029': // line breaks outside ASCII
			fmt.Fprintf(b, `\u%04x`, r)
		default:
			if r < 0x20 {
				fmt.Fprintf(b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
}

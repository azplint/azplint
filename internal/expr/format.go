package expr

import (
	"fmt"
	"strconv"
	"strings"
)

// fnFormat implements format(): {N} inserts argument N, {{ and }} are literal
// braces. Unlike .NET String.Format there is no alignment, and a format
// specifier after ':' is only accepted when empty; the server allows
// specifiers only for dates, which templates don't have.
func fnFormat(c *callContext) (Value, error) {
	vals, err := c.all()
	if err != nil {
		return Value{}, err
	}
	format, err := toString(vals[0])
	if err != nil {
		return Value{}, err
	}
	args := vals[1:]
	invalid := &EvalError{Msg: "The following format string is invalid: " + format}

	var b strings.Builder
	for i := 0; i < len(format); i++ {
		ch := format[i]
		switch {
		case ch != '{' && ch != '}':
			b.WriteByte(ch)
		case i+1 < len(format) && format[i+1] == ch: // {{ or }}
			b.WriteByte(ch)
			i++
		case ch == '}':
			return Value{}, invalid
		default:
			end := strings.IndexByte(format[i:], '}')
			if end < 0 {
				return Value{}, invalid
			}
			index, spec, _ := strings.Cut(format[i+1:i+end], ":")
			i += end

			n, ok := parseArgIndex(index)
			if !ok {
				return Value{}, invalid
			}
			if n >= len(args) {
				return Value{}, &EvalError{Msg: "The following format string references more arguments than were supplied: " + format}
			}
			if spec != "" {
				return Value{}, &EvalError{Msg: fmt.Sprintf("The format specifiers '%s' are not valid for objects of type '%s'", spec, errorKindName(args[n]))}
			}
			s, err := toString(args[n])
			if err != nil {
				return Value{}, err
			}
			b.WriteString(s)
		}
	}
	return Str(b.String()), nil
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
	var b strings.Builder
	writeJSON(&b, v, 0)
	return Str(b.String()), nil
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

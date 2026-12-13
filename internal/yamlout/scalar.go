package yamlout

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf16"

	"go.yaml.in/yaml/v3"
)

type style int

const (
	noStyle style = iota // plain, or folded if the text has line breaks
	plain
	singleQuoted
	doubleQuoted
	literal
	folded
)

// PlainSource is a style for yaml.Node.Style, a bit yaml.v3 doesn't use. It
// marks a scalar written plain in a file over several lines, which yaml.v3
// gives no style, as it does a computed one. The server tells them apart:
// plain can't hold a line break, so the first comes out single-quoted, and
// the second folded.
const PlainSource yaml.Style = 1 << 10

func styleOf(n *yaml.Node) style {
	switch {
	case n.Style&yaml.SingleQuotedStyle != 0:
		return singleQuoted
	case n.Style&yaml.DoubleQuotedStyle != 0:
		return doubleQuoted
	case n.Style&yaml.LiteralStyle != 0:
		return literal
	case n.Style&yaml.FoldedStyle != 0:
		return folded
	case n.Style&PlainSource != 0:
		return plain
	}
	return noStyle
}

// text is a scalar's text and the styles it can be written in. Double quotes
// can hold any text.
type text struct {
	value          []uint16 // UTF-16 code units, which the server works on
	isMultiline    bool
	hasSingleQuote bool
	canPlain       bool
	canSingleQuote bool
	canBlock       bool // literal and folded
}

func analyze(s string) text {
	value := utf16.Encode([]rune(s))
	if len(value) == 0 {
		return text{canSingleQuote: true} // plain would be a null
	}
	t := text{value: value, canPlain: true, canSingleQuote: true, canBlock: true}

	// isSpaceAt: whitespace, a NUL, or beyond the ends of the text.
	isSpaceAt := func(i int) bool {
		return i < 0 || i >= len(value) || isBlank(value[i]) || isBreak(value[i]) || value[i] == 0
	}
	first, last := value[0], value[len(value)-1]
	switch {
	case strings.HasPrefix(s, "---"), strings.HasPrefix(s, "..."),
		strings.ContainsRune("#,[]{}&*!|>\\\"%@`'", rune(first)),
		strings.ContainsRune("-?:", rune(first)) && isSpaceAt(1),
		first == ' ', last == ' ':
		t.canPlain = false
	}
	if last == ' ' {
		t.canBlock = false
	}
	for i, c := range value {
		switch {
		case isBreak(c):
			t.isMultiline = true
			t.canPlain = false
			if i > 0 && value[i-1] == ' ' {
				t.canSingleQuote, t.canBlock = false, false
			}
		case c == ' ' && i > 0 && isBreak(value[i-1]):
			t.canSingleQuote = false
		case !isPrintable(c):
			t.canPlain, t.canSingleQuote, t.canBlock = false, false, false
		case c == ':' && isSpaceAt(i+1), c == '#' && isSpaceAt(i-1):
			t.canPlain = false
		case c == '\'':
			t.hasSingleQuote = true
		}
	}
	return t
}

// chooseStyle returns the style t is written in when s is asked for.
func (t text) chooseStyle(s style, isSimpleKey bool) style {
	if s == noStyle {
		s = plain
		if t.isMultiline {
			s = folded
		}
	}
	switch {
	case s == plain && !t.canPlain:
		if t.canSingleQuote && !t.hasSingleQuote {
			return singleQuoted
		}
		return doubleQuoted
	case s == singleQuoted && !t.canSingleQuote:
		return doubleQuoted
	case (s == literal || s == folded) && (!t.canBlock || isSimpleKey):
		return doubleQuoted
	}
	return s
}

// isSimpleKey reports whether a key is written as "key:", not as "? key".
func isSimpleKey(key string) bool {
	t := analyze(key)
	return !t.isMultiline && len(t.value) <= maxSimpleKey
}

func (e *emitter) scalar(n *yaml.Node, isSimpleKey bool) {
	outer := e.indent
	e.indent = max(e.indent, 0) + indentStep // of its lines after the first
	t := analyze(n.Value)
	switch t.chooseStyle(styleOf(n), isSimpleKey) {
	case plain:
		e.writePlain(t.value)
	case singleQuoted:
		e.writeSingleQuoted(t.value)
	case doubleQuoted:
		e.writeDoubleQuoted(t.value)
	case literal:
		e.writeLiteral(t.value)
	case folded:
		e.writeFolded(t.value)
	}
	e.indent = outer
}

func (e *emitter) writePlain(value []uint16) {
	e.writeIndicator("", true, false, false)
	for _, c := range value {
		e.writeUnit(c)
	}
}

// writeSingleQuoted writes a line break as an empty line: a reader turns a
// single one into a space.
func (e *emitter) writeSingleQuoted(value []uint16) {
	e.writeIndicator("'", true, false, false)
	afterBreak := false
	for _, c := range value {
		if isBreak(c) {
			if !afterBreak && c == '\n' {
				e.writeBreak('\n')
			}
			e.writeBreak(c)
			e.isIndentation = true
			afterBreak = true
			continue
		}
		if afterBreak {
			e.writeIndent()
			e.isIndentation = false
			afterBreak = false
		}
		if c == '\'' {
			e.writeUnit(c)
		}
		e.writeUnit(c)
	}
	e.writeIndicator("'", false, false, false)
}

// escapes are the characters double quotes write as a backslash and a letter.
var escapes = map[uint16]string{
	0: "0", '\a': "a", '\b': "b", '\n': "n", '\v': "v", '\f': "f", '\r': "r", 0x1B: "e",
	'"': `"`, '\\': `\`, 0x85: "N", 0x2028: "L", 0x2029: "P",
}

func (e *emitter) writeDoubleQuoted(value []uint16) {
	e.writeIndicator(`"`, true, false, false)
	for i := 0; i < len(value); i++ {
		c := value[i]
		letter, escaped := escapes[c]
		switch {
		case escaped:
			e.writeString(`\` + letter)
		case isPrintable(c):
			e.writeUnit(c)
		case c <= 0xFF:
			e.writeString(fmt.Sprintf(`\x%02X`, c))
		case utf16.IsSurrogate(rune(c)): // the first of a pair: the text was valid UTF-8
			e.writeString(fmt.Sprintf(`\U%08X`, utf16.DecodeRune(rune(c), rune(value[i+1]))))
			i++
		default:
			e.writeString(fmt.Sprintf(`\u%04X`, c))
		}
	}
	e.writeIndicator(`"`, false, false, false)
}

func (e *emitter) writeLiteral(value []uint16) {
	e.writeBlockHeader("|", value)
	afterBreak := true
	for i, c := range value {
		switch {
		case c == '\r' && i+1 < len(value) && value[i+1] == '\n':
			// CR LF is one break.
		case isBreak(c):
			e.writeBreak(c)
			e.isIndentation = true
			afterBreak = true
		default:
			if afterBreak {
				e.writeIndent()
				e.isIndentation = false
				afterBreak = false
			}
			e.writeUnit(c)
		}
	}
}

// writeFolded writes an empty line for a break between two lines of text: a
// reader turns a single break there into a space. Lines that start with a
// blank keep their breaks, so they need none.
func (e *emitter) writeFolded(value []uint16) {
	e.writeBlockHeader(">", value)
	afterBreak, blankLine := true, true // blankLine: the line starts with a blank
	for i, c := range value {
		if isBreak(c) {
			if !afterBreak && !blankLine && c == '\n' {
				next := i
				for next < len(value) && isBreak(value[next]) {
					next++
				}
				if next < len(value) && !isBlank(value[next]) {
					e.writeBreak('\n')
				}
			}
			e.writeBreak(c)
			e.isIndentation = true
			afterBreak = true
			continue
		}
		if afterBreak {
			e.writeIndent()
			e.isIndentation = false
			afterBreak = false
			blankLine = isBlank(c)
		}
		e.writeUnit(c)
	}
}

// writeBlockHeader writes the first line of a literal or folded scalar: its
// indicator, the indentation if a reader can't tell it from the first line,
// and "-" for no line break at the end or "+" for more than one.
func (e *emitter) writeBlockHeader(indicator string, value []uint16) {
	if value[0] == ' ' || isBreak(value[0]) {
		indicator += strconv.Itoa(indentStep)
	}
	n := len(value)
	switch {
	case !isBreak(value[n-1]):
		indicator += "-"
	case n >= 2 && isBreak(value[n-2]):
		indicator += "+"
	}
	e.writeIndicator(indicator, true, true, false)
	e.writeBreak('\n')
	e.isIndentation = true
}

func isBlank(c uint16) bool { return c == ' ' || c == '\t' }

// isBreak: CR, LF, NEL, LS, PS.
func isBreak(c uint16) bool {
	return c == '\r' || c == '\n' || c == 0x85 || c == 0x2028 || c == 0x2029
}

// isPrintable is false for half of a surrogate pair.
func isPrintable(c uint16) bool {
	return c == '\t' || c == '\n' || c == '\r' || c >= 0x20 && c <= 0x7E || c == 0x85 ||
		c >= 0xA0 && c <= 0xD7FF || c >= 0xE000 && c <= 0xFFFD
}

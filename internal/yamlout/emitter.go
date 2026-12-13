// Package yamlout writes YAML the way Azure Pipelines writes an expanded
// pipeline, byte for byte.
//
// The server's output is that of the emitter of YamlDotNet as it was in early
// 2019, with its default settings: indent 2, no line wrapping. This package is
// a port of it, cut down to what the output uses: block mappings and
// sequences, empty flow collections, and scalars in every style. See
// THIRD_PARTY_NOTICES for its license.
package yamlout

import (
	"strings"

	"go.yaml.in/yaml/v3"
)

const (
	indentStep = 2
	// maxSimpleKey is the length of the longest key, in UTF-16 code units,
	// that is written without "? ".
	maxSimpleKey = 128
)

// Marshal writes a document, a mapping, a sequence or a scalar as a YAML
// document. Keys must be scalars. A scalar keeps the style its node has, if
// its text can be written in it. Line breaks are "\n"; the server has "\r\n".
func Marshal(n *yaml.Node) string {
	if n.Kind == yaml.DocumentNode {
		n = n.Content[0]
	}
	e := &emitter{indent: -indentStep, isWhitespace: true, isIndentation: true}
	e.node(n, false)
	e.writeIndent() // ends the last line
	return e.out.String()
}

type emitter struct {
	out strings.Builder
	// indent is the indentation of the open collection. It is negative
	// outside the first one, whose items are then at 0.
	indent int
	column int
	// isWhitespace: the last thing written was whitespace or asks for none
	// after it.
	isWhitespace bool
	// isIndentation: the line has nothing yet but indentation and the
	// indicators "-" and "?".
	isIndentation bool
}

func (e *emitter) node(n *yaml.Node, isMappingValue bool) {
	switch n.Kind {
	case yaml.ScalarNode:
		e.scalar(n, false)
	case yaml.SequenceNode:
		if len(n.Content) == 0 {
			e.writeIndicator("[]", true, false, false)
			return
		}
		e.sequence(n, isMappingValue)
	case yaml.MappingNode:
		if len(n.Content) == 0 {
			e.writeIndicator("{}", true, false, false)
			return
		}
		e.mapping(n)
	default:
		panic("yamlout: a document or an alias inside a document")
	}
}

func (e *emitter) sequence(n *yaml.Node, isMappingValue bool) {
	outer := e.indent
	// The items of "key:" are at the indentation of the key.
	if !isMappingValue || e.isIndentation {
		e.indent += indentStep
	}
	for _, item := range n.Content {
		e.writeIndent()
		e.writeIndicator("-", true, false, true)
		e.node(item, false)
	}
	e.indent = outer
}

func (e *emitter) mapping(n *yaml.Node) {
	outer := e.indent
	e.indent += indentStep
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, value := n.Content[i], n.Content[i+1]
		e.writeIndent()
		if isSimpleKey(key.Value) {
			e.scalar(key, true)
			e.writeIndicator(":", false, false, false)
		} else {
			e.writeIndicator("?", true, false, true)
			e.scalar(key, false)
			e.writeIndent()
			e.writeIndicator(":", true, false, true)
		}
		e.node(value, true)
	}
	e.indent = outer
}

// writeIndicator writes s, after a space if it needs one and has none.
// whitespace and indentation say what s leaves behind: whether the next thing
// can follow without a space, and whether s still counts as indentation.
func (e *emitter) writeIndicator(s string, needWhitespace, whitespace, indentation bool) {
	if needWhitespace && !e.isWhitespace {
		e.writeString(" ")
	}
	e.writeString(s)
	e.isWhitespace = whitespace
	e.isIndentation = e.isIndentation && indentation
}

// writeIndent goes to the indentation of the open collection, on a new line
// unless this one has nothing else yet.
func (e *emitter) writeIndent() {
	indent := max(e.indent, 0)
	if !e.isIndentation || e.column > indent || e.column == indent && !e.isWhitespace {
		e.writeBreak('\n')
	}
	for e.column < indent {
		e.writeString(" ")
	}
	e.isWhitespace = true
	e.isIndentation = true
}

func (e *emitter) writeUnit(c uint16) {
	e.out.WriteRune(rune(c))
	e.column++
}

// writeString writes ASCII text.
func (e *emitter) writeString(s string) {
	e.out.WriteString(s)
	e.column += len(s)
}

// writeBreak writes a line break: CR, LF and NEL as a new line, LS and PS as
// they are.
func (e *emitter) writeBreak(c uint16) {
	if c != 0x2028 && c != 0x2029 {
		c = '\n'
	}
	e.out.WriteRune(rune(c))
	e.column = 0
}

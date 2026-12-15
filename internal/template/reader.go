package template

import (
	"errors"

	"go.yaml.in/yaml/v3"
)

// What the server's reader of a file fails on: an anchor, which it doesn't
// support, and a key of a mapping that isn't a scalar.

// readerFailure returns the first node under n, n included, that the server's
// reader fails on, in the order written, or nil. What is under the nodes in
// unread, which the reader refused whole, doesn't count, but for an anchor.
func readerFailure(n *yaml.Node, unread map[*yaml.Node]bool) *yaml.Node {
	if n.Anchor != "" {
		return n
	}
	if unread[n] {
		return firstAnchor(n)
	}
	for i, c := range n.Content {
		if n.Kind == yaml.MappingNode && i%2 == 0 && c.Kind != yaml.ScalarNode && c.Anchor == "" {
			return c // [a, b]: c
		}
		if at := readerFailure(c, unread); at != nil {
			return at
		}
	}
	return nil
}

// firstAnchor returns the first node under n, n included, that has an anchor,
// or nil.
func firstAnchor(n *yaml.Node) *yaml.Node {
	if n.Anchor != "" {
		return n
	}
	for _, c := range n.Content {
		if at := firstAnchor(c); at != nil {
			return at
		}
	}
	return nil
}

// readerError is the server's error at a node its reader fails on, in file.
func readerError(at *yaml.Node, file string) error {
	if at.Anchor != "" {
		return &Error{File: file, Err: serverErrorf("Anchors are not currently supported. Remove the anchor '%s'", at.Anchor)}
	}
	return &Error{File: file, Err: serverErrorf("Expected mapping end")}
}

// readerFailed returns the errors of a file whose reader fails: those of
// reading it (read) that come before the place where it fails, then that
// failure in file, and last, as the server is left with nothing. nil if the
// failure is in what the reader refused whole, which it doesn't read. Only
// the errors of a root that is a mapping count: the reader reads nothing else.
func readerFailed(root *yaml.Node, read errList, file string, last error) error {
	if root.Kind != yaml.MappingNode {
		read = nil
	}
	unread := map[*yaml.Node]bool{}
	for _, err := range read {
		// By the node, not the place: a mapping has that of its first key.
		if e, ok := errors.AsType[*Error](err); ok && e.node != nil {
			unread[e.node] = true
		}
	}
	at := readerFailure(root, unread)
	if at == nil {
		return nil
	}
	var errs errList
	for _, err := range read {
		if line, col := place(err); line > 0 && (line < at.Line || line == at.Line && col < at.Column) {
			errs.add(err)
		}
	}
	errs.add(readerError(at, file))
	errs.add(last)
	return errs.err()
}

package template

import (
	"errors"
	"fmt"

	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/expr"
)

// The server's texts that are used in more than one place. A text used once
// stays where its error is found.
const (
	msgUnexpectedValue     = "Unexpected value '%s'"
	msgAlreadyDefined      = "'%s' is already defined"
	msgSequenceNotExpected = "A sequence was not expected"
	msgMappingNotExpected  = "A mapping was not expected"
)

// maxErrors is the most errors the server lists of those that have a place in a
// file.
const maxErrors = 10

// Error is an error at a place in a file, written as the server writes it:
// "/azure-pipelines.yml (Line: 23, Col: 6): message".
type Error struct {
	File      string
	Line, Col int
	Err       error
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s (Line: %d, Col: %d): %s", e.File, e.Line, e.Col, e.Err)
}

func (e *Error) Unwrap() error { return e.Err }

// YAMLError is a syntax error in a file, in the words of the YAML library. The
// server's library has others.
type YAMLError struct{ Err error }

func (e *YAMLError) Error() string { return e.Err.Error() }
func (e *YAMLError) Unwrap() error { return e.Err }

// serverErrorf is an error in the server's own words.
func serverErrorf(format string, args ...any) error {
	return expr.ServerError(fmt.Sprintf(format, args...))
}

// errorf is serverErrorf at the place of n.
func (env *Env) errorf(n *yaml.Node, format string, args ...any) error {
	return &Error{File: env.File, Line: n.Line, Col: n.Column, Err: serverErrorf(format, args...)}
}

// NotImplementedError is the error for a part of a pipeline azplint can't
// expand yet. It is the one expr has for expressions.
type NotImplementedError = expr.NotImplementedError

func notImplemented(what string) error { return &NotImplementedError{What: what} }

// errList collects errors: the server reads on after most of them and lists
// what it found, one per line.
type errList []error

// add adds err, or the errors of a list. A nil err adds nothing.
func (l *errList) add(err error) {
	if err == nil {
		return
	}
	if list, ok := err.(interface{ Unwrap() []error }); ok {
		*l = append(*l, list.Unwrap()...)
		return
	}
	*l = append(*l, err)
}

// limited returns the first maxErrors errors.
func (l errList) limited() errList { return l[:min(len(l), maxErrors)] }

// err returns the errors as one, or nil if there are none.
func (l errList) err() error {
	return errors.Join(l...)
}

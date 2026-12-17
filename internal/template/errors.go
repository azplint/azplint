package template

import (
	"cmp"
	"errors"
	"fmt"
	"slices"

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
	msgNotAllowed          = "A template expression is not allowed in this context"
	msgExpectedPair        = "Expected at least one key-value pair in the mapping"
	msgInvalidRuntime      = "'%s' is not a valid expression. Expressions must be enclosed with '$[' and ']'."
	msgNotInteger          = "Expected an integer value. Actual value: '%s'"
	msgInvalidName         = "%s has an invalid name. Valid names may only contain alphanumeric characters and '_' and may not start with a number."

	// msgLoading starts the errors the server finds while it builds the
	// pipeline after expanding it.
	msgLoading = "An error occurred while loading the YAML build pipeline. "
)

var (
	errNoStage = serverErrorf("The pipeline must contain at least one stage with no dependencies.")
	errNoJob   = serverErrorf("The pipeline must contain at least one job with no dependencies.")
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

	node *yaml.Node // where it was found
	turn int        // the turn of the walk it was found in, while evaluating
}

func (e *Error) Error() string {
	switch {
	case e.Line == 0 && e.File == "": // of a value the run was started with
		return e.Err.Error()
	case e.Line == 0: // an error of the whole file
		return fmt.Sprintf("%s: %s", e.File, e.Err)
	}
	if e.File == "" { // in a value the run was started with
		return fmt.Sprintf("(Line: %d, Col: %d): %s", e.Line, e.Col, e.Err)
	}
	return fmt.Sprintf("%s (Line: %d, Col: %d): %s", e.File, e.Line, e.Col, e.Err)
}

func (e *Error) Unwrap() error { return e.Err }

// YAMLError is a syntax error in a file, in the words of the YAML library. The
// server's library has others.
type YAMLError struct {
	File string // a template's, "" for the pipeline's
	Err  error
}

func (e *YAMLError) Error() string { return e.Err.Error() }
func (e *YAMLError) Unwrap() error { return e.Err }

// serverErrorf is an error in the server's own words.
func serverErrorf(format string, args ...any) error {
	return expr.ServerError(fmt.Sprintf(format, args...))
}

// errorf is serverErrorf at the place of n.
func (env *Env) errorf(n *yaml.Node, format string, args ...any) error {
	return env.errorAt(n, serverErrorf(format, args...))
}

// errorAt gives an error the place of n, in the file n comes from.
func (env *Env) errorAt(n *yaml.Node, err error) error {
	if env.shared != nil && !env.before {
		env.shared.failed = true
	}
	e := &Error{File: env.fileOf(n), Line: n.Line, Col: n.Column, Err: err, node: n}
	if env.walk != nil {
		e.turn = env.walk.turns
	}
	return e
}

// fileOf returns the file a node comes from, as the server names it.
func (env *Env) fileOf(n *yaml.Node) string {
	if env.shared != nil {
		// A node of the result has the node it was made from as its Alias.
		for from := n; from != nil; from = from.Alias {
			if f, ok := env.shared.fileOf[from]; ok {
				return f
			}
		}
	}
	return env.File
}

// Position returns where a node of the pipeline that Expand gave comes from:
// the file, as the server names it (/path, or /path@alias in another
// repository), and the line and column there, which are 0 for a node the
// server makes, such as the stage around jobs.
//
// A node of a value passed to a template, such as a job of a jobList, is
// where it is written, though the server's errors in it name the template's
// ${{ }} that puts it in (errorAt).
func (env *Env) Position(n *yaml.Node) (file string, line, col int) {
	if env.shared != nil {
		// A node of the result has the node it was made from as its Alias.
		for m := n; m != nil; m = m.Alias {
			if src, ok := env.shared.from[m]; ok {
				return env.Position(src)
			}
		}
	}
	return env.fileOf(n), n.Line, n.Column
}

// ServerError is an error in the server's words, such as one that
// Env.OpenRepository returns.
type ServerError = expr.ServerError

// NotImplementedError is the error for a part of a pipeline azplint can't
// expand yet. It is the one expr has for expressions.
type NotImplementedError = expr.NotImplementedError

func notImplemented(what string) error { return &NotImplementedError{What: what} }

// errList collects errors: the server reads on after most of them and lists
// what it found, one per line.
type errList []error

// errStands is returned in place of a value for which an expression stands,
// while the file is checked before anything is evaluated. It is no error.
var errStands = errors.New("an expression stands for the value")

// add adds err, or the errors of a list. A nil err adds nothing, and nothing
// is added after an error that ends the list.
func (l *errList) add(err error) {
	if err == nil || err == errStands || len(*l) > 0 && ends((*l)[len(*l)-1]) {
		return
	}
	if list, ok := err.(interface{ Unwrap() []error }); ok {
		for _, err := range list.Unwrap() {
			l.add(err)
		}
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

// comparePlaces compares where two errors are in the file. One without a place
// comes first.
func comparePlaces(a, b error) int {
	lineA, colA := place(a)
	lineB, colB := place(b)
	return cmp.Or(cmp.Compare(lineA, lineB), cmp.Compare(colA, colB))
}

// place returns the line and column of an error, 0 if it has none.
func place(err error) (line, col int) {
	if e, ok := errors.AsType[*Error](err); ok {
		return e.Line, e.Col
	}
	return 0, 0
}

// turnOfError returns the turn in which the node of an error of reading was
// made, if it has one: a node of the result, or one made from it.
func (w *walk) turnOfError(err error) (int, bool) {
	e, ok := errors.AsType[*Error](err)
	if !ok {
		return 0, false
	}
	for n := e.node; n != nil; n = n.Alias {
		if turn, ok := w.turnOf[n]; ok {
			return turn, true
		}
	}
	return 0, false
}

// merge puts the errors of evaluating and of reading the result in the order
// in which the server, which does both at once, meets them: an error of
// reading a node comes before the errors of evaluating after the node was made.
// An error without a node of the walk goes with the error before it.
func merge(evaluating, reading errList, w *walk) errList {
	var out errList
	evaluated, read := 0, 0 // the turns of the first errors
	for len(evaluating) > 0 && len(reading) > 0 {
		if e, ok := errors.AsType[*Error](evaluating[0]); ok {
			evaluated = e.turn
		}
		if turn, ok := w.turnOfError(reading[0]); ok {
			read = turn
		}
		if read < evaluated {
			out, reading = append(out, reading[0]), reading[1:]
		} else {
			out, evaluating = append(out, evaluating[0]), evaluating[1:]
		}
	}
	return slices.Concat(out, evaluating, reading)
}

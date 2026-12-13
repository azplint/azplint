package expr

import "fmt"

// ServerError is an error in the server's own words.
type ServerError string

func (e ServerError) Error() string { return string(e) }

// The errors of parsing an expression.
const (
	// ErrExpressionExpected: the expression ends where a value was expected.
	// It is shown as it is, without a place, for an empty expression; inside
	// a call or an index the parser turns it into an unclosed one.
	ErrExpressionExpected = ServerError("An expression was expected")

	// These are shown with their place, in a ParseError.
	ErrUnrecognizedValue    = ServerError("Unrecognized value")
	ErrUnexpectedSymbol     = ServerError("Unexpected symbol")
	ErrUnclosedFunction     = ServerError("Unclosed function")
	ErrUnclosedIndexer      = ServerError("Unclosed indexer")
	ErrExpectedPropertyName = ServerError("Expected a property name to follow the dereference operator '.'")
	ErrExpectedOpenParen    = ServerError("Expected '(' to follow a function")
)

// ParseError is a server error with its place in the expression.
type ParseError struct {
	Err   ServerError
	Token string // text of the offending token
	Pos   int    // 1-based position in UTF-16 code units
	Expr  string // the whole expression
}

func (e *ParseError) Error() string {
	return fmt.Sprintf("%s: '%s'. Located at position %d within expression: '%s'. For more help, refer to https://go.microsoft.com/fwlink/?linkid=842996",
		e.Err, e.Token, e.Pos, e.Expr)
}

// Limits on an expression, checked before and while parsing.
const (
	MaxExpressionLength = 21000 // UTF-16 code units
	MaxExpressionDepth  = 50    // nested function calls and indexes
)

// LimitError is an expression that is too long or too deep. Its message has
// no position.
type LimitError struct {
	What  string // "length" or "depth"
	Limit int
}

func (e *LimitError) Error() string {
	return fmt.Sprintf("Exceeded max expression %s %d. For more help, refer to https://go.microsoft.com/fwlink/?linkid=842996", e.What, e.Limit)
}

// EvalError is an error raised while evaluating, such as a failed conversion.
type EvalError struct {
	Msg string
}

func (e *EvalError) Error() string { return e.Msg }

// NotImplementedError is returned for a part of the language that azplint
// doesn't support yet, rather than a guessed result.
type NotImplementedError struct{ What string }

func (e *NotImplementedError) Error() string {
	return "azplint: not implemented yet: " + e.What
}

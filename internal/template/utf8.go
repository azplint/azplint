package template

import (
	"unicode/utf8"
)

// validUTF8 returns data with each byte of an ill-formed sequence replaced
// by U+FFFD. The server reads every file as UTF-8 and replaces what isn't
// instead of failing: a Latin-1 "ó" becomes "�" (pipe_latin1_value,
// pipe_latin1_template, pipe_latin1_comment), and a sequence cut short
// gives one "�" for each of its bytes, "\xE1\x80" two (cov_utf8_e1_short,
// cov_utf8_f1_short).
func validUTF8(data []byte) []byte {
	if utf8.Valid(data) {
		return data
	}
	// Ranging over a string gives RuneError for each byte that isn't UTF-8.
	out := make([]byte, 0, len(data)+16)
	for _, r := range string(data) {
		out = utf8.AppendRune(out, r)
	}
	return out
}

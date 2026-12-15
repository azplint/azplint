package template

import (
	"unicode/utf8"
)

// validUTF8 returns data with each ill-formed sequence replaced by U+FFFD.
// The server reads every file as UTF-8 and replaces what isn't instead of
// failing: a Latin-1 "ó" becomes "�" (pipe_latin1_value,
// pipe_latin1_template, pipe_latin1_comment). .NET replaces each maximal
// subpart of an ill-formed sequence (the Unicode recommendation), so
// "\xE2\x82x" gives one U+FFFD, not two as Go's byte-by-byte decoding does.
func validUTF8(data []byte) []byte {
	if utf8.Valid(data) {
		return data
	}
	out := make([]byte, 0, len(data)+16)
	for i := 0; i < len(data); {
		r, n := utf8.DecodeRune(data[i:])
		if r != utf8.RuneError || n > 1 {
			out = append(out, data[i:i+n]...)
			i += n
			continue
		}
		out = utf8.AppendRune(out, utf8.RuneError)
		i += maximalSubpart(data[i:])
	}
	return out
}

// maximalSubpart is the length of the ill-formed sequence at the start of
// b: its lead byte and the continuation bytes that could still have
// completed it.
func maximalSubpart(b []byte) int {
	lo, hi, need := byte(0x80), byte(0xBF), 0
	switch c := b[0]; {
	case c >= 0xC2 && c <= 0xDF:
		need = 1
	case c == 0xE0:
		lo, need = 0xA0, 2
	case c == 0xED:
		hi, need = 0x9F, 2
	case c >= 0xE1 && c <= 0xEF:
		need = 2
	case c == 0xF0:
		lo, need = 0x90, 3
	case c == 0xF4:
		hi, need = 0x8F, 3
	case c >= 0xF1 && c <= 0xF3:
		need = 3
	}
	n := 1
	for ; n <= need && n < len(b); n++ {
		if b[n] < lo || b[n] > hi {
			break
		}
		lo, hi = 0x80, 0xBF
	}
	return n
}

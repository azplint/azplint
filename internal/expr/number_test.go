package expr

import "testing"

// The limits and the rounding here were checked against the server.

func TestNumberLiteral(t *testing.T) {
	valid := []struct{ src, want string }{
		{"42", "42"},
		{"2.0", "2"},
		{".5", "0.5"},
		{"-.5", "-0.5"},
		{"1.", "1"},
		{"00012", "12"},
		{"-0", "0"},

		// At most 7 digits are printed, halves away from zero.
		{"0.1234567890123456789", "0.1234568"},
		{"0.00000005", "0.0000001"},
		{"0.00000004", "0"},
		{"-0.00000004", "0"},
		{"9.99999995", "10"},

		// The largest number, and a fraction that rounds down to it.
		{"79228162514264337593543950335", "79228162514264337593543950335"},
		{"79228162514264337593543950335.4", "79228162514264337593543950335"},
	}
	for _, tt := range valid {
		n, ok := parseNumberLiteral(tt.src)
		if !ok {
			t.Errorf("parseNumberLiteral(%q) failed, want %s", tt.src, tt.want)
			continue
		}
		if got := n.String(); got != tt.want {
			t.Errorf("parseNumberLiteral(%q) = %s, want %s", tt.src, got, tt.want)
		}
	}

	invalid := []string{
		"", "-", ".", "-.",
		"--1", "+1", "1-2", "1.+5",
		"1e3", "0xFF", "1*", "1.2.3",
		"79228162514264337593543950335.5",
		"79228162514264337593543950336",
	}
	for _, src := range invalid {
		if n, ok := parseNumberLiteral(src); ok {
			t.Errorf("parseNumberLiteral(%q) = %s, want a failure", src, n)
		}
	}
}

func TestNumberCmp(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"1.5", "1.50", 0},
		{"1.10", "1.9", -1},
		{"-1", "0", -1},
		{"9007199254740993", "9007199254740992", 1}, // equal as doubles
		{"0.00000001", "0.00000002", -1},            // both print as 0

		// Digits that don't fit are rounded off, halves to the even digit.
		{"0.00000000000000000000000000005", "0", 0},
		{"0.00000000000000000000000000015", "0.0000000000000000000000000002", 0},
		{"0.00000000000000000000000000025", "0.0000000000000000000000000002", 0},

		// 29 digits fit up to 79228162514264337593543950335, without the point.
		{"7.9228162514264337593543950335", "7.9228162514264337593543950334", 1},
		{"9.1234567890123456789012345678", "9.123456789012345678901234568", 0},
	}
	for _, tt := range tests {
		a, okA := parseNumberLiteral(tt.a)
		b, okB := parseNumberLiteral(tt.b)
		if !okA || !okB {
			t.Fatalf("parseNumberLiteral failed on %q or %q", tt.a, tt.b)
		}
		if got := a.Cmp(b); got != tt.want {
			t.Errorf("%s.Cmp(%s) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
	}
}

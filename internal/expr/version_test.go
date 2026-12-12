package expr

import "testing"

func TestParseVersion(t *testing.T) {
	valid := []struct{ src, want string }{
		{"1.2", "1.2"},
		{"1.2.3", "1.2.3"},
		{"1.2.3.4", "1.2.3.4"},
		{"0.0", "0.0"},
		{"01.002", "1.2"},
		{"2147483647.0", "2147483647.0"}, // the largest Int32
		{"+1.+2", "1.2"},
		{"1.-0.3", "1.0.3"},
		{" 1. 2 .3 ", "1.2.3"},
	}
	for _, tt := range valid {
		v, ok := parseVersion(tt.src)
		if !ok {
			t.Errorf("parseVersion(%q) failed, want %s", tt.src, tt.want)
			continue
		}
		if got := v.String(); got != tt.want {
			t.Errorf("parseVersion(%q) = %s, want %s", tt.src, got, tt.want)
		}
	}

	invalid := []string{
		"",
		"1",
		"1.2.3.4.5",
		"1..2",
		"1.2.",
		".1.2",
		"1. .3",
		"-1.2",
		"+-1.2",
		"+ 1.2",
		"1.a",
		"2147483648.0",
	}
	for _, src := range invalid {
		if v, ok := parseVersion(src); ok {
			t.Errorf("parseVersion(%q) = %s, want a failure", src, v)
		}
	}
}

func TestVersionCmp(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"1.2.3", "1.2.3", 0},
		{"1.2.3", "1.2.4", -1},
		{"2.0", "1.9.9", 1},
		{"1.10.0", "1.9.0", 1}, // numbers, not text
		{"1.2", "1.2.0", -1},   // a missing part is less than 0
	}
	for _, tt := range tests {
		a, okA := parseVersion(tt.a)
		b, okB := parseVersion(tt.b)
		if !okA || !okB {
			t.Fatalf("parseVersion failed on %q or %q", tt.a, tt.b)
		}
		if got := a.Cmp(b); got != tt.want {
			t.Errorf("%s.Cmp(%s) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
		if got := b.Cmp(a); got != -tt.want {
			t.Errorf("%s.Cmp(%s) = %d, want %d", tt.b, tt.a, got, -tt.want)
		}
	}
}

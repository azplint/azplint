package expr

import "testing"

// Null comes only from parameters and variables, which the cases don't reach
// yet.
func TestCompareNull(t *testing.T) {
	tests := []struct {
		name string
		l, r Value
		eq   bool
		cmp  int
	}{
		{"null, null", Null(), Null(), true, 0},
		{"null, ''", Null(), Str(""), true, 0},
		{"null, false", Null(), Bool(false), false, 0},
		{"null, 1", Null(), Num(NumberFromInt(1)), false, -1},
		{"'', null", Str(""), Null(), true, 0},
		{"1, null", Num(NumberFromInt(1)), Null(), false, 1},
	}
	for _, tt := range tests {
		if got := equal(tt.l, tt.r); got != tt.eq {
			t.Errorf("equal(%s) = %v, want %v", tt.name, got, tt.eq)
		}
		if got, err := compare(tt.l, tt.r); err != nil || got != tt.cmp {
			t.Errorf("compare(%s) = %d, %v; want %d", tt.name, got, err, tt.cmp)
		}
	}
}

func TestEqualFoldOrdinal(t *testing.T) {
	tests := []struct {
		a, b string
		want bool
	}{
		{"abc", "ABC", true},
		{"é", "É", true},
		{"σ", "Σ", true},
		{"ς", "Σ", false},
		{"straße", "STRASSE", false},
		{"𐐨", "𐐀", false}, // outside the BMP
		{"ა", "Ა", false}, // Georgian: in noServerUpper
	}
	for _, tt := range tests {
		if got := equalFoldOrdinal(tt.a, tt.b); got != tt.want {
			t.Errorf("equalFoldOrdinal(%q, %q) = %v, want %v", tt.a, tt.b, got, tt.want)
		}
	}
}

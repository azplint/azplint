package template

import "testing"

func TestValidUTF8(t *testing.T) {
	for in, want := range map[string]string{
		"a\xf3b":       "a�b",
		"\xe9\xe9":     "��",
		"\xe2\x82x":    "��x",
		"\xe0\x80":     "��",
		"\xf0\x9f\x98": "���",
		"\xed\xa0\x80": "���",
		"ok ó €":       "ok ó €",
	} {
		if got := string(validUTF8([]byte(in))); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

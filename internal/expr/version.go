package expr

import (
	"strconv"
	"strings"
)

// Version is a .NET System.Version: 2 to 4 non-negative components.
type Version struct {
	parts [4]int
	n     int
}

// parseVersion parses "major.minor[.build[.revision]]".
func parseVersion(s string) (Version, bool) {
	fields := strings.Split(s, ".")
	if len(fields) < 2 || len(fields) > 4 {
		return Version{}, false
	}
	var v Version
	for i, f := range fields {
		// A part is read as .NET reads an Int32: ASCII whitespace around it
		// and a sign are fine, so "+1" is 1 and "-0" is 0.
		n, err := strconv.ParseInt(strings.Trim(f, " \t\n\v\f\r"), 10, 32)
		if err != nil || n < 0 {
			return Version{}, false
		}
		v.parts[i] = int(n)
	}
	v.n = len(fields)
	return v, true
}

// component returns part i, or -1 if the version doesn't have it, as .NET does.
func (v Version) component(i int) int {
	if i >= v.n {
		return -1
	}
	return v.parts[i]
}

// Cmp compares v and w. A missing component is less than 0, so 1.2 < 1.2.0.
func (v Version) Cmp(w Version) int {
	for i := range 4 {
		a, b := v.component(i), w.component(i)
		if a != b {
			if a < b {
				return -1
			}
			return 1
		}
	}
	return 0
}

func (v Version) String() string {
	s := make([]string, v.n)
	for i := range s {
		s[i] = strconv.Itoa(v.parts[i])
	}
	return strings.Join(s, ".")
}

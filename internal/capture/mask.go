// Package capture asks Azure DevOps how it expands the cases of cases/, and
// keeps its answers as their expected results.
//
// The organization the answers come from is a private one. Its project,
// repositories, pipeline and connections have the names the cases use; its
// own name, the owner of its GitHub repositories and its ids are masked in
// the cases as org, owner and made-up ids (1111…).
package capture

import (
	"cmp"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Names are the real names the cases mask, from a secret.
type Names struct {
	Org         string            `json:"org"`         // the organization: org
	GitHubOwner string            `json:"githubOwner"` // owner
	IDs         map[string]string `json:"ids"`         // the masked ids by the real ones
	// Hidden are other names of the organization that no answer may have.
	Hidden []string `json:"hidden"`
}

// Masker masks the real names, and unmasks the masked ones.
type Masker struct {
	names          Names
	mask, unmask   []rule
	ids, maskedIDs idRule
}

// NewMasker returns the masker of n.
func NewMasker(n Names) (*Masker, error) {
	if n.Org == "" || n.GitHubOwner == "" {
		return nil, errors.New("the names of the organization and of the owner must be set")
	}
	masked := map[string]string{}
	for real, m := range n.IDs {
		masked[m] = real
	}
	return &Masker{
		names: n,
		mask: []rule{
			newRule(`dev\.azure\.com/`, n.Org, `\b`, "org"),
			newRule(`\b`, n.GitHubOwner, `/`, "owner"), // of a GitHub repository; leak finds it elsewhere
		},
		unmask: []rule{
			newRule(`dev\.azure\.com/`, "org", `\b`, n.Org),
			newRule(`\b`, "owner", `/`, n.GitHubOwner),
		},
		ids:       newIDRule(n.IDs),
		maskedIDs: newIDRule(masked),
	}, nil
}

// idRule replaces the ids of a table, whole ones only, the longest first.
type idRule struct {
	re *regexp.Regexp // nil for an empty table
	to map[string]string
}

func newIDRule(to map[string]string) idRule {
	if len(to) == 0 {
		return idRule{}
	}
	ids := slices.SortedFunc(maps.Keys(to), func(a, b string) int { return cmp.Or(len(b)-len(a), strings.Compare(a, b)) })
	for i := range ids {
		ids[i] = regexp.QuoteMeta(ids[i])
	}
	return idRule{regexp.MustCompile(`\b(?:` + strings.Join(ids, "|") + `)\b`), to}
}

func (r idRule) apply(s string) string {
	if r.re == nil {
		return s
	}
	return r.re.ReplaceAllStringFunc(s, func(id string) string { return r.to[id] })
}

// rule replaces name, where re finds it (group 2) between groups 1 and 3, by
// to, in the case of name.
type rule struct {
	re *regexp.Regexp
	to string
}

func newRule(before, name, after, to string) rule {
	return rule{regexp.MustCompile(`(?i)(` + before + `)(` + regexp.QuoteMeta(name) + `)(` + after + `)`), to}
}

func (r rule) apply(s string) string {
	return r.re.ReplaceAllStringFunc(s, func(m string) string {
		g := r.re.FindStringSubmatch(m)
		return g[1] + caseLike(g[2], r.to) + g[3]
	})
}

// caseLike is to in the case of from: upper, or as it is.
func caseLike(from, to string) string {
	if from == strings.ToUpper(from) && from != strings.ToLower(from) {
		return strings.ToUpper(to)
	}
	return to
}

// Mask turns the real names and ids in s into the masked ones.
func (m *Masker) Mask(s string) string {
	s = m.ids.apply(s)
	for _, r := range m.mask {
		s = r.apply(s)
	}
	return s
}

// Unmask turns the masked names and ids in a case's file into the real ones.
func (m *Masker) Unmask(s string) string {
	s = m.maskedIDs.apply(s)
	for _, r := range m.unmask {
		s = r.apply(s)
	}
	return s
}

// placeRE is a place in the server's errors, of a file or of the pipeline's.
var placeRE = regexp.MustCompile(`(?:(/[^\s(]+) )?\(Line: (\d+), Col: (\d+)\)`)

// MaskError masks an error of the server about files, the case's real files
// by the server's names: a column, in UTF-16 units as the server counts,
// moves as masking moves its line.
func (m *Masker) MaskError(s string, files map[string]string) string {
	s = placeRE.ReplaceAllStringFunc(s, func(place string) string {
		g := placeRE.FindStringSubmatch(place)
		file := cmp.Or(g[1], "/azure-pipelines.yml")
		line, _ := strconv.Atoi(g[2])
		col, _ := strconv.Atoi(g[3])
		lines := strings.Split(files[file], "\n")
		if line < 1 || line > len(lines) {
			return place
		}
		units := utf16.Encode([]rune(lines[line-1]))
		if col < 1 || col-1 > len(units) {
			return place
		}
		before := m.Mask(string(utf16.Decode(units[:col-1])))
		return strings.Replace(place, "Col: "+g[3], "Col: "+strconv.Itoa(len(utf16.Encode([]rune(before)))+1), 1)
	})
	return m.Mask(s)
}

// leak reports whether s still has a real name or id, in any case.
func (m *Masker) leak(s string) bool {
	lower := strings.ToLower(s)
	real := append([]string{m.names.Org, m.names.GitHubOwner}, m.names.Hidden...)
	for id := range m.names.IDs {
		real = append(real, id)
	}
	for _, name := range real {
		if strings.Contains(lower, strings.ToLower(name)) {
			return true
		}
	}
	return false
}

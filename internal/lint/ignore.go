package lint

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// Suppressing one finding: a comment in the source YAML,
//
//	condition: eq(variables.x, 'y')  # azplint-ignore: condition-status
//	# azplint-ignore: env-shadowed, condition-status -- runs after a failure on purpose
//	env: {LOWER: x}
//
// At the end of a line it applies to that line; alone on its line, to the
// next line that isn't blank or a comment. A finding is on the line of the
// node it names (an env key, a condition, a script), in the file that wrote
// that node: a template's findings are suppressed in the template. Rules are
// named (there is no bare azplint-ignore), so a suppression doesn't hide other
// problems that turn up on the line later; text after " -- " is a reason, for
// the reader. A name that isn't a rule is reported (ignore-comment), since a
// typo would leave the finding standing.
//
// A comment that suppresses nothing isn't reported: a template is expanded
// with each pipeline's parameters, so a suppression unused in one pipeline
// can be needed in another.

// ignoreRE finds an azplint-ignore comment: a # at the start of the line or
// after a space, as YAML reads a comment.
var ignoreRE = regexp.MustCompile(`(?:^|\s)(#\s*azplint-ignore:)(.*)`)

// ignoreComment is an azplint-ignore comment of a file.
type ignoreComment struct {
	line, col int // where the comment is
	target    int // the line it applies to; 0 if none
	rules     []string
}

// ignoreComments reads the azplint-ignore comments of a file's text.
func ignoreComments(src []byte) []ignoreComment {
	lines := strings.Split(strings.ReplaceAll(string(src), "\r\n", "\n"), "\n")
	var out []ignoreComment
	for i, text := range lines {
		m := ignoreRE.FindStringSubmatchIndex(text)
		if m == nil {
			continue
		}
		c := ignoreComment{line: i + 1, col: m[2] + 1, target: i + 1}
		list, _, _ := strings.Cut(text[m[4]:m[5]], " -- ")
		for r := range strings.SplitSeq(list, ",") {
			if r = strings.TrimSpace(r); r != "" {
				c.rules = append(c.rules, r)
			}
		}
		if strings.HasPrefix(strings.TrimSpace(text), "#") {
			// alone on its line: the next line with something on it
			c.target = 0
			for j := i + 1; j < len(lines); j++ {
				if t := strings.TrimSpace(lines[j]); t != "" && !strings.HasPrefix(t, "#") {
					c.target = j + 1
					break
				}
			}
		}
		out = append(out, c)
	}
	return out
}

// suppress moves the findings an azplint-ignore comment names to suppressed,
// and reports the comments that name no rule, or a name that isn't one.
func (l *linter) suppress() (suppressed []Finding) {
	comments := map[string][]ignoreComment{}
	for file, src := range l.opts.Sources {
		comments[file] = ignoreComments(src)
	}
	kept := l.findings[:0]
	for _, f := range l.findings {
		named := func(c ignoreComment) bool { return c.target == f.Line && slices.Contains(c.rules, f.Rule) }
		if f.Line > 0 && slices.ContainsFunc(comments[f.File], named) {
			suppressed = append(suppressed, f)
		} else {
			kept = append(kept, f)
		}
	}
	l.findings = kept
	for _, file := range slices.Sorted(maps.Keys(comments)) {
		for _, c := range comments[file] {
			bad := Finding{Rule: "ignore-comment", Severity: Warning, File: file, Line: c.line, Col: c.col}
			if len(c.rules) == 0 {
				bad.Message = "azplint-ignore names no rule: write # azplint-ignore: <rule>[, <rule>]"
				l.findings = append(l.findings, bad)
			}
			for _, r := range c.rules {
				if slices.Contains(Rules, r) {
					continue
				}
				bad.Message = fmt.Sprintf("azplint-ignore names '%s', which isn't a rule, so it suppresses nothing (rules: %s)", r, strings.Join(Rules, ", "))
				if s := suggest(r, Rules); s != "" {
					bad.Message = fmt.Sprintf("azplint-ignore names '%s', which isn't a rule, so it suppresses nothing. Did you mean '%s'?", r, s)
				}
				l.findings = append(l.findings, bad)
			}
		}
	}
	return suppressed
}

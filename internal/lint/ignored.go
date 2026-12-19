package lint

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/expr"
	"github.com/azplint/azplint/internal/template"
)

// What the server takes but then ignores or replaces, each seen in runs
// (runs 1050-1062 and a pull request): a run number it can't use, a variable
// read with property syntax through a dot in its name, a macro as the name of
// a step's env, pr: in a repository of Azure Repos.

// runNumberChars are the characters the server doesn't take in a run number.
const runNumberChars = `"/:<>\|?@*`

// macroRE finds the macros of a run number, with or without a colon: $(Rev:r), $(Date:yyyyMMdd),
// $(Build.SourceBranchName).
var macroRE = regexp.MustCompile(`\$\([^()]*\)`)

// runNumber checks the pipeline's name:, the format of its run number (rule
// run-number). Only the text outside macros is checked: what a macro gives
// isn't known, and the server replaces a character it can't take there with _
// ($(Build.SourceBranch) gives refs_heads_main; run 1063).
func (l *linter) runNumber(root *yaml.Node) {
	_, name := pair(root, "name")
	if name == nil || name.Kind != yaml.ScalarNode || name.Value == "" {
		return
	}
	format := name.Value
	text := macroRE.ReplaceAllString(format, "")
	// The server counts UTF-16 units, as .NET does.
	length := len(utf16.Encode([]rune(text)))
	counted := ""
	if length != utf8.RuneCountInString(text) {
		counted = ", as the server counts them (an emoji is two)"
	}
	if format == text && length == 255 {
		l.add(name, Finding{Rule: "run-number", Severity: Error,
			Message: "The run number is 255 characters long" + counted + ": the server doesn't queue the run at all. 254 is the longest it takes."})
		return
	}
	why := ""
	if i := strings.IndexAny(text, runNumberChars); i >= 0 {
		why = fmt.Sprintf("has '%c', which a run number can't hold (%s)", text[i], runNumberChars)
	} else if strings.HasSuffix(format, ".") {
		why = "ends with '.'"
	} else if length > 255 || format != text && length == 255 { // a macro makes it longer
		why = fmt.Sprintf("is longer than the 254 characters the server takes (%d without its macros%s)", length, counted)
	}
	if why != "" {
		l.add(name, Finding{Rule: "run-number", Severity: Warning, Message: fmt.Sprintf(
			"Run number '%s' %s, so the server numbers the run by the date instead (such as 20261218.1).", format, why)})
	}
}

// dotted reports variables.a.b in v, a condition or a $[ ] value of the
// expanded pipeline (rule dotted-variable).
func (l *linter) dotted(v *yaml.Node, where string) {
	src, ok := runtimeBody(v)
	fns := expr.VariableRuntimeFunctions
	if !ok {
		src, fns = v.Value, expr.ConditionFunctions
	}
	if e, err := expr.Parse(src, expr.ParseOptions{NamedValues: dependencyNames, Functions: fns}); err == nil {
		l.exprRules(v, e, where)
	}
}

// exprRules reports dotted-variable and status-property in e, a condition or
// a $[ ] parsed from v.
func (l *linter) exprRules(v *yaml.Node, e *expr.Expression, where string) {
	l.dottedPaths(e, func(msg string) {
		l.add(v, Finding{Rule: "dotted-variable", Severity: Error, Where: where, Message: msg})
	})
	statusProperty(e, func(msg string) {
		l.add(v, Finding{Rule: "status-property", Severity: Error, Where: where, Message: msg})
	})
}

// statusProperty reports an access made on a status function's result: it
// is null in a run, so succeeded().x skips the job, always()[0] too (run
// 1068). The server takes it when expanding.
func statusProperty(e *expr.Expression, report func(msg string)) {
	for _, name := range e.AccessedCalls() {
		if slices.Contains(statusFunctions, name) {
			report(fmt.Sprintf("An access after %s() is always null: the function gives true or false, which has no properties or items, so the condition doesn't follow the status. Use %s() itself.", name, name))
		}
	}
}

// dottedInTemplates reports variables.a.b in the ${{ }} of the files the
// pipeline was read from, which expansion has already replaced.
func (l *linter) dottedInTemplates() {
	for _, src := range l.sources {
		var walk func(n *yaml.Node)
		walk = func(n *yaml.Node) {
			for _, c := range n.Content {
				walk(c)
			}
			if n.Kind != yaml.ScalarNode {
				return
			}
			for _, text := range template.Expressions(n.Value) {
				// A name of an each loop isn't known here: such an
				// expression is left out.
				e, err := expr.Parse(text, expr.ParseOptions{NamedValues: []string{"variables", "parameters"}})
				if err != nil {
					continue
				}
				l.dottedPaths(e, func(msg string) {
					l.findings = append(l.findings, Finding{Rule: "dotted-variable", Severity: Error, Message: msg,
						File: src.file, Line: n.Line, Col: n.Column})
				})
			}
		}
		walk(src.root)
	}
}

// dottedPaths calls report for each reference of e that reads a variable with
// property syntax through a dot in its name: variables.Build.SourceBranch.
func (l *linter) dottedPaths(e *expr.Expression, report func(msg string)) {
	for _, p := range e.Paths() {
		if !strings.EqualFold(p.Name, "variables") || len(p.Keys) < 2 {
			continue
		}
		dotted := strings.Join(p.Keys, ".")
		report(fmt.Sprintf("%s.%s is always empty: it reads variables['%s']['%s'], and a variable holds a string. Write variables['%s'].",
			p.Name, dotted, p.Keys[0], strings.Join(p.Keys[1:], "']['"), dotted))
	}
}

// envMacro reports a macro in the name of a step's env (rule env-macro).
func (l *linter) envMacro(step *yaml.Node, where string) {
	_, vars := pair(step, "env")
	if vars == nil || vars.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(vars.Content); i += 2 {
		if key := vars.Content[i]; strings.Contains(key.Value, "$(") {
			l.add(key, Finding{Rule: "env-macro", Severity: Error, Where: where, Message: fmt.Sprintf(
				"env '%s' is never set: the agent doesn't expand a macro in a name, and drops it.", key.Value)})
		}
	}
}

// prTrigger reports pr: in a pipeline whose repository is on Azure Repos
// (rule pr-azure-repos).
func (l *linter) prTrigger(root *yaml.Node) {
	// Expansion writes pr: none as enabled: false.
	k, pr := pair(root, "pr")
	if _, enabled := pair(pr, "enabled"); pr == nil || enabled != nil && strings.EqualFold(enabled.Value, "false") {
		return
	}
	if l.opts.AzureRepos == nil || !l.opts.AzureRepos() {
		return
	}
	l.add(k, Finding{Rule: "pr-azure-repos", Severity: Warning, Message: "pr: is ignored for a repository on Azure Repos: a pull request starts no run. Add the pipeline to the branch's policy as a build validation instead."})
}

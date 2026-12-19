package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/azplint/azplint/internal/lint"
	"github.com/azplint/azplint/internal/template"
)

// lintFile expands the pipeline o names, prints what lint finds in it, and gives
// the exit code: 1 if a finding is an error.
//
// A pipeline the server would reject has the server's errors, on standard
// error as expand gives them, and no findings. In the formats other than
// text, which a CI step or a script reads, the errors are findings too, of
// the rule invalid-pipeline: so they show in the pull request, the run's
// summary and code scanning.
func lintFile(o options, stdout, stderr io.Writer) int {
	got, code := expandFile(o, stderr)
	if code != exitOK && (code != exitInvalid || o.format == "text") {
		return code
	}
	var res lint.Result
	if got.err != nil {
		res.Findings = expandErrors(got.err, got.env.File)
	} else {
		res = lint.Lint(got.pipeline, lint.Options{File: got.env.File, Position: got.env.Position,
			Tasks: got.env.Tasks, Sources: got.env.Sources(), Disable: o.disable, AzureRepos: func() bool { return azureRemote(originURL(got.root)) }})
	}
	for _, found := range [][]lint.Finding{res.Findings, res.Suppressed} {
		for i := range found {
			found[i].Repository = got.env.RepositoryOf(found[i].File)
		}
	}
	if err := writeFindings(stdout, got.root, o.format, res); err != nil {
		fmt.Fprintln(stderr, "azplint:", err)
		return exitFailed
	}
	for _, f := range res.Findings {
		if f.Severity == lint.Error {
			return exitInvalid
		}
	}
	return exitOK
}

// expandErrors gives the errors of expanding the pipeline file as findings,
// each at its place if it has one. A syntax error has its file only: the
// line the YAML library gives may be another than the mistake's.
func expandErrors(err error, file string) []lint.Finding {
	// A list of errors may hold lists: each error of them is a finding.
	if list, ok := err.(interface{ Unwrap() []error }); ok {
		var found []lint.Finding
		for _, err := range list.Unwrap() {
			found = append(found, expandErrors(err, file)...)
		}
		return found
	}
	f := lint.Finding{Rule: lint.InvalidPipeline, Severity: lint.Error, Message: err.Error(), File: yamlErrorFile(err, file)}
	if e, ok := errors.AsType[*template.Error](err); ok && e.File != "" {
		f.Message, f.File, f.Line, f.Col = e.Err.Error(), e.File, e.Line, e.Col
	}
	return []lint.Finding{f}
}

// yamlErrorFile returns the file of a syntax error in a template, else the
// pipeline's file.
func yamlErrorFile(err error, file string) string {
	if e, ok := errors.AsType[*template.YAMLError](err); ok && e.File != "" {
		return e.File
	}
	return file
}

// writeFindings prints what lint found in a format (writeFormat), sorted by
// place. A file of the pipeline's repository, whose folder is root, is named
// by its path from the working directory, as editors, GitHub and Azure
// Pipelines read it; a file of another repository keeps the server's name:
//
//	templates/build.yml:12:7: error: unknown-input: job 'build', step 2 (Bash@3): ...
func writeFindings(w io.Writer, root, format string, res lint.Result) error {
	wd, _ := os.Getwd()
	local := func(found []lint.Finding) []lint.Finding {
		found = slices.Clone(found)
		for i := range found {
			found[i].File = localName(root, wd, found[i].File, found[i].Repository != "")
		}
		slices.SortStableFunc(found, func(a, b lint.Finding) int {
			return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Col, b.Col))
		})
		return found
	}
	return writeFormat(w, format, lint.Result{Findings: local(res.Findings), Suppressed: local(res.Suppressed)})
}

// collapse keeps one finding of a rule and message at one place, and says in
// its Where how many more there were: a template used many times gives the
// same finding at each use.
func collapse(found []lint.Finding) []lint.Finding {
	type key struct {
		file, rule, message string
		line, col           int
	}
	var out []lint.Finding
	first := map[key]int{} // the index in out
	more := map[int]int{}  // by index in out
	for _, f := range found {
		if f.Line == 0 {
			out = append(out, f)
			continue
		}
		k := key{f.File, f.Rule, f.Message, f.Line, f.Col}
		if i, ok := first[k]; ok {
			more[i]++
			continue
		}
		first[k] = len(out)
		out = append(out, f)
	}
	for i, n := range more {
		out[i].Where += fmt.Sprintf(" (and %d more)", n)
	}
	return out
}

// localName returns a file, as the server names it (/path in the repository
// whose folder is root, /path@alias in another), as the user opens it: by its
// path from the working directory wd if it is below it, else by its full
// path. A file of another repository (other) keeps the server's name.
func localName(root, wd, file string, other bool) string {
	if other || !strings.HasPrefix(file, "/") {
		return file
	}
	abs := filepath.Join(root, filepath.FromSlash(file[1:]))
	if rel, err := filepath.Rel(wd, abs); err == nil && filepath.IsLocal(rel) {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(abs)
}

package cli

import (
	"bytes"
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

// lintFiles lints the pipelines of list, prints what lint finds in them
// together, and gives the exit code: the worst of the pipelines', 1 if a
// finding is an error. Of several, each line a pipeline prints on standard
// error names its file, and its name in the configuration.
//
// A pipeline the server would reject has the server's errors, on standard
// error as expand gives them, and no findings. In the formats other than
// text, which a CI step or a script reads, the errors are findings too, of
// the rule invalid-pipeline: so they show in the pull request, the run's
// summary and code scanning.
func lintFiles(list []options, stdout, stderr io.Writer) int {
	g, err := connect(list[0], stderr)
	if err != nil {
		fmt.Fprintln(stderr, "azplint:", err)
		return exitFailed
	}
	wd, _ := os.Getwd()
	var all lint.Result
	code, linted := exitOK, 0
	for _, o := range list {
		w := stderr
		if len(list) > 1 {
			w = &prefixed{w: stderr, prefix: shown(o.file, wd) + named(o.name) + ": "}
		}
		res, c := lintFile(o, g, wd, w)
		code = worse(code, c)
		if res != nil {
			linted++
			all.Findings = append(all.Findings, res.Findings...)
			all.Suppressed = append(all.Suppressed, res.Suppressed...)
		}
	}
	if linted == 0 {
		return code
	}
	if err := writeFindings(stdout, list[0].format, all); err != nil {
		fmt.Fprintln(stderr, "azplint:", err)
		return exitFailed
	}
	for _, f := range all.Findings {
		if f.Severity == lint.Error {
			return worse(code, exitInvalid)
		}
	}
	return code
}

// worse returns the worse of two exit codes: azplint failing, then an error
// found, then what it can't expand yet.
func worse(a, b int) int {
	rank := map[int]int{exitOK: 0, exitUnsupported: 1, exitInvalid: 2, exitFailed: 3}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

// shown is file as output names it: from the working directory wd, with
// slashes, if it is under it.
func shown(file, wd string) string {
	abs, err := filepath.Abs(file)
	if err != nil {
		return file
	}
	if rel, err := filepath.Rel(wd, abs); err == nil && filepath.IsLocal(rel) {
		return filepath.ToSlash(rel)
	}
	return file
}

// named is " [name]" for a pipeline the configuration names.
func named(name string) string {
	if name == "" {
		return ""
	}
	return " [" + name + "]"
}

// lintFile lints the pipeline o names, its files named by local from wd. The
// result is nil if it gives no findings: the pipeline couldn't be read, or
// the server rejects it and the format is text.
func lintFile(o options, g *orgState, wd string, stderr io.Writer) (*lint.Result, int) {
	got, code := expandFile(o, g, stderr)
	if code != exitOK && (code != exitInvalid || o.format == "text") {
		return nil, code
	}
	var res lint.Result
	if got.err != nil {
		res.Findings = expandErrors(got.err, got.env.File)
	} else {
		root := got.root
		res = lint.Lint(got.pipeline, lint.Options{File: got.env.File, Position: got.env.Position,
			Tasks: got.env.Tasks, Sources: got.env.Sources(), Disable: o.disable, AzureRepos: func() bool { return azureRemote(originURL(root)) }})
	}
	for _, found := range [][]lint.Finding{res.Findings, res.Suppressed} {
		for i := range found {
			found[i].Repository = got.env.RepositoryOf(found[i].File)
			found[i].Pipeline = o.name
		}
	}
	res.Findings = local(got.root, wd, res.Findings)
	res.Suppressed = local(got.root, wd, res.Suppressed)
	return &res, code
}

// prefixed writes to w with prefix at the start of each line.
type prefixed struct {
	w       io.Writer
	prefix  string
	midLine bool
}

func (p *prefixed) Write(b []byte) (int, error) {
	n := len(b)
	for len(b) > 0 {
		if !p.midLine {
			if _, err := io.WriteString(p.w, p.prefix); err != nil {
				return 0, err
			}
		}
		line := b
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			line = b[:i+1]
		}
		if _, err := p.w.Write(line); err != nil {
			return 0, err
		}
		p.midLine = line[len(line)-1] != '\n'
		b = b[len(line):]
	}
	return n, nil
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

// writeFindings prints res in format (writeFormat), sorted by place.
func writeFindings(w io.Writer, format string, res lint.Result) error {
	sorted := func(found []lint.Finding) []lint.Finding {
		found = slices.Clone(found)
		slices.SortStableFunc(found, func(a, b lint.Finding) int {
			return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Col, b.Col))
		})
		return found
	}
	return writeFormat(w, format, lint.Result{Findings: sorted(res.Findings), Suppressed: sorted(res.Suppressed)})
}

// local names the files of found: one of the pipeline's repository, whose
// folder is root, by its path from the working directory wd, as editors,
// GitHub and Azure Pipelines read it; one of another repository keeps the
// server's name:
//
//	templates/build.yml:12:7: error: unknown-input: job 'build', step 2 (Bash@3): ...
func local(root, wd string, found []lint.Finding) []lint.Finding {
	found = slices.Clone(found)
	for i := range found {
		found[i].File = localName(root, wd, found[i].File, found[i].Repository != "")
	}
	return found
}

// collapse keeps one finding of a rule and message at one place, and says in
// its Where how many more there were: a template used many times gives the
// same finding at each use.
func collapse(found []lint.Finding) []lint.Finding {
	type key struct {
		file, rule, message, pipeline string
		line, col                     int
	}
	var out []lint.Finding
	first := map[key]int{} // the index in out
	more := map[int]int{}  // by index in out
	for _, f := range found {
		if f.Line == 0 {
			out = append(out, f)
			continue
		}
		k := key{f.File, f.Rule, f.Message, f.Pipeline, f.Line, f.Col}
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

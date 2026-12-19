// Package lint finds what Azure Pipelines accepts in a pipeline but runs
// otherwise than its author meant: a task input the agent never passes on, a
// reference to an output that is always empty.
package lint

import (
	"fmt"
	"maps"
	"slices"

	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/tasks"
)

// Severity is how sure a finding is: an error is certain to do other than
// what was meant, a warning may.
type Severity string

const (
	Error   Severity = "error"
	Warning Severity = "warning"
)

// Finding is what Lint found at one place of the pipeline.
type Finding struct {
	Rule     string // such as unknown-input
	Severity Severity
	Where    string // the job and step, such as: job 'build', step 2 (Bash@3)
	Message  string
	// File is where the finding is, as the server names files: /path, or
	// /path@alias in another repository. Line and Col are 0 when the place
	// isn't known.
	File      string
	Line, Col int
	// Repository is the alias of the repository File is in, "" for the
	// pipeline's own: a path may hold an @ too, so File doesn't tell. Lint
	// leaves it to the caller, which knows the repositories
	// (template.Env.Alias).
	Repository string
	// Pipeline is the name the configuration gives the pipeline, "" if none:
	// one file may be linted with two sets of parameters. Lint leaves it to
	// the caller too.
	Pipeline string
}

func (f Finding) String() string {
	if f.Where == "" {
		return fmt.Sprintf("%s: %s: %s", f.Severity, f.Rule, f.Message)
	}
	return fmt.Sprintf("%s: %s: %s: %s", f.Severity, f.Rule, f.Where, f.Message)
}

// Rules are the rules lint has, as findings name them.
var Rules = []string{"unknown-input", "input-type", "unknown-option", "unknown-dependency",
	"env-shadowed", "readonly-variable", "condition-status", "deprecated", "deprecated-task", "ignore-comment",
	"run-number", "dotted-variable", "env-macro", "pr-azure-repos", "status-property"}

// InvalidPipeline is the rule of a finding that is the server's error: it
// would reject the pipeline. Lint doesn't find these, and they can't be
// turned off, so it isn't one of Rules.
const InvalidPipeline = "invalid-pipeline"

// RuleHelp says in one line what each rule finds.
var RuleHelp = map[string]string{
	"unknown-input":      "A task input that the task doesn't declare: the agent never passes it to the task.",
	"input-type":         "A boolean or int task input whose value isn't one.",
	"unknown-option":     "A pick list or radio task input whose value isn't one of its options.",
	"unknown-dependency": "A reference to an output that is always empty when the pipeline runs.",
	"env-shadowed":       "A step's env names a variable the agent sets itself, which wins: the env value is never seen.",
	"readonly-variable":  "A script sets a read-only variable with task.setvariable, which fails the step.",
	"condition-status":   "A condition without a status function replaces succeeded(): it runs after a failure too.",
	"deprecated":         "An old form the server still takes, which its schema marks deprecated (phases, queue, upload, ...).",
	"deprecated-task":    "A version of a task that its maker marks deprecated or retired, with the newest that isn't.",
	"ignore-comment":     "An azplint-ignore comment that names something that isn't a rule.",
	"run-number":         "A run number (name:) the server can't use: it numbers the run by the date instead, or doesn't queue it.",
	"dotted-variable":    "variables.a.b, property syntax through a dot in a variable's name, which is always empty.",
	"env-macro":          "A macro in the name of a step's env: the step gets no such variable.",
	"pr-azure-repos":     "pr: in a repository on Azure Repos, where it starts no run: a branch policy does.",
	"status-property":    "succeeded().x, an access after a status function, which is always null: the job is skipped.",
	InvalidPipeline:      "An error for which the server rejects the pipeline, in its words.",
}

// Result is what Lint found.
type Result struct {
	Findings []Finding
	// Suppressed are the findings an azplint-ignore comment names. A rule
	// Options.Disable turns off is in neither list.
	Suppressed []Finding
}

// Options are what Lint needs besides the pipeline.
type Options struct {
	// File is the pipeline's own file, as the server names it (as
	// template.Env.File): a finding in a template may be a warning where the
	// same in the pipeline is an error.
	File string
	// Position returns where a node of the pipeline comes from, as
	// template.Env.Position does.
	Position func(n *yaml.Node) (file string, line, col int)
	// Tasks are the tasks of the organization the pipeline was expanded
	// against, as template.Env.Tasks. If nil, they are those built into
	// azplint, which may be older than a task.
	Tasks *tasks.List
	// Sources are the texts of the files the pipeline was read from, as
	// template.Env.Sources gives them: some rules read what is written, and
	// azplint-ignore comments are read from them.
	Sources map[string][]byte
	// Disable lists rules not to report.
	Disable []string
	// AzureRepos reports whether the pipeline's repository is on Azure
	// Repos, as its git remote says; false if that isn't known. It is called
	// only for a pipeline with pr:. Nil is false.
	AzureRepos func() bool
}

// Lint checks a pipeline that template.Expand gave.
func Lint(pipeline *yaml.Node, opts Options) Result {
	l := &linter{opts: opts, tasks: opts.Tasks, sure: opts.Tasks != nil, sources: readSources(opts.Sources)}
	if l.tasks == nil {
		l.tasks = tasks.Builtin()
	}
	root := pipeline
	if root.Kind == yaml.DocumentNode && len(root.Content) == 1 {
		root = root.Content[0]
	}
	stages := l.stages(root)
	l.stepRules(root, stages)
	l.runNumber(root)
	for _, v := range runtimeValues(root) {
		l.dotted(v, "")
	}
	l.dottedInTemplates()
	l.prTrigger(root)
	l.dependencies(stages)
	l.deprecated()
	res := Result{Suppressed: l.suppress()}
	res.Findings = l.findings
	off := func(f Finding) bool { return slices.Contains(opts.Disable, f.Rule) }
	res.Findings = slices.DeleteFunc(res.Findings, off)
	res.Suppressed = slices.DeleteFunc(res.Suppressed, off)
	return res
}

type linter struct {
	opts     Options
	tasks    *tasks.List
	sure     bool // the tasks are the organization's
	findings []Finding
	sources  []source
}

// source is a file the pipeline was read from, as it is written.
type source struct {
	file string
	root *yaml.Node // the document's content
}

// readSources parses the files, in the order of their names; one that isn't
// YAML is left out.
func readSources(texts map[string][]byte) []source {
	var out []source
	for _, file := range slices.Sorted(maps.Keys(texts)) {
		var doc yaml.Node
		if yaml.Unmarshal(texts[file], &doc) == nil && len(doc.Content) > 0 {
			out = append(out, source{file: file, root: doc.Content[0]})
		}
	}
	return out
}

// add adds a finding at the place of n.
func (l *linter) add(n *yaml.Node, f Finding) {
	f.File, f.Line, f.Col = l.opts.Position(n)
	l.findings = append(l.findings, f)
}

// pair returns the key and the value of key in the mapping m, or nils.
func pair(m *yaml.Node, key string) (k, v *yaml.Node) {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i], m.Content[i+1]
		}
	}
	return nil, nil
}

// Package lint finds what Azure Pipelines accepts in a pipeline but runs
// otherwise than its author meant: a task input the agent never passes on, a
// reference to an output that is always empty.
package lint

import (
	"fmt"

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
}

func (f Finding) String() string {
	if f.Where == "" {
		return fmt.Sprintf("%s: %s: %s", f.Severity, f.Rule, f.Message)
	}
	return fmt.Sprintf("%s: %s: %s: %s", f.Severity, f.Rule, f.Where, f.Message)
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
	// template.Env.Sources gives them: some rules read what is written.
	Sources map[string][]byte
}

// Lint checks a pipeline that template.Expand gave.
func Lint(pipeline *yaml.Node, opts Options) []Finding {
	l := &linter{opts: opts, tasks: opts.Tasks, sure: opts.Tasks != nil}
	if l.tasks == nil {
		l.tasks = tasks.Builtin()
	}
	root := pipeline
	if root.Kind == yaml.DocumentNode && len(root.Content) == 1 {
		root = root.Content[0]
	}
	stages := l.stages(root)
	l.stepRules(root, stages)
	l.dependencies(stages)
	l.deprecated()
	return l.findings
}

type linter struct {
	opts     Options
	tasks    *tasks.List
	sure     bool // the tasks are the organization's
	findings []Finding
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

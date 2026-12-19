package lint

import (
	"fmt"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// The rule deprecated: the old forms the server still takes, which its
// schema marks with a deprecationMessage: phases and phase, the queue and
// server of a phase or of the root, the step upload, a repository's
// checkoutOptions, and the list form of resources (no message in the schema,
// but a type of its own, legacyResource). The server expands each as the new
// form; the rule only names the new form.
//
// The files are read as they are written, so a form in a branch of
// ${{ if }} that isn't taken is reported too. The old mapping form of a
// template's parameters isn't marked in the schema and isn't reported.

const (
	msgUseJobs       = "This option is deprecated, use `jobs` instead"
	msgUseJob        = "This option is deprecated, use `job` (inside `jobs`) instead"
	msgUsePool       = "This option is deprecated, use pool instead"
	msgUsePoolServer = "This option is deprecated, use pool:server instead"
	msgUsePublish    = "This option is deprecated, use `publish` instead"
	// The schema's own message for checkoutOptions, "This location is
	// deprecated, `checkoutOptions` should be a peer of the `repository`
	// keyword", names the place where it already is; the options are those
	// of the repository's checkout step.
	msgCheckoutPeer  = "This location is deprecated: set clean, fetchDepth, lfs, submodules and persistCredentials on the repository's `checkout` step"
	msgListResources = "This form of resources is deprecated, write `resources: repositories: - repository: self` with the same keys"
)

// deprecated checks the files the pipeline was read from.
func (l *linter) deprecated() {
	for _, src := range l.sources {
		if src.root.Kind == yaml.MappingNode {
			d := deprecations{l: l, file: src.file}
			d.root(src.root)
		}
	}
}

type deprecations struct {
	l    *linter
	file string
}

func (d *deprecations) add(n *yaml.Node, msg string) {
	d.l.findings = append(d.l.findings, Finding{Rule: "deprecated", Severity: Warning, Message: msg, File: d.file, Line: n.Line, Col: n.Column})
}

// oldPools are the keys of the root or of a phase that pool replaced, with
// their messages.
var oldPools = map[string]string{"queue": msgUsePool, "server": msgUsePoolServer}

// root checks the root of a file: a pipeline's or a template's.
func (d *deprecations) root(m *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		k, v := m.Content[i], m.Content[i+1]
		switch k.Value {
		case "phases":
			d.add(k, msgUseJobs)
			items(v, d.phase)
		case "queue", "server":
			d.add(k, oldPools[k.Value])
		case "resources":
			if v.Kind == yaml.SequenceNode {
				d.add(k, msgListResources)
			} else if _, repos := pair(v, "repositories"); repos != nil {
				items(repos, func(r *yaml.Node) {
					if k, _ := pair(r, "checkoutOptions"); k != nil {
						d.add(k, msgCheckoutPeer)
					}
				})
			}
		}
	}
	d.steps(m)
}

// phase checks an item of phases.
func (d *deprecations) phase(item *yaml.Node) {
	if k := firstKey(item); k == nil || k.Value != "phase" {
		return
	}
	d.add(item.Content[0], msgUseJob)
	for i := 0; i+1 < len(item.Content); i += 2 {
		if msg, ok := oldPools[item.Content[i].Value]; ok {
			d.add(item.Content[i], msg)
		}
	}
}

// steps looks for the step upload in every list of steps under n.
func (d *deprecations) steps(n *yaml.Node) {
	switch n.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == "steps" {
				items(n.Content[i+1], func(step *yaml.Node) {
					if k := firstKey(step); k != nil && k.Value == "upload" {
						d.add(k, msgUsePublish)
					}
				})
			}
			d.steps(n.Content[i+1])
		}
	case yaml.SequenceNode:
		for _, c := range n.Content {
			d.steps(c)
		}
	}
}

// items calls f with each item of the list n, and with the items of the
// lists under directives in it (- ${{ if c }}: [...]).
func items(n *yaml.Node, f func(*yaml.Node)) {
	if n.Kind != yaml.SequenceNode {
		return
	}
	for _, c := range n.Content {
		if k := firstKey(c); k != nil && len(c.Content) == 2 && strings.HasPrefix(strings.TrimSpace(k.Value), "${{") {
			items(c.Content[1], f)
			continue
		}
		f(c)
	}
}

// firstKey returns the first key of a mapping, which names what a step or a
// phase is, or nil if n isn't a mapping with a key.
func firstKey(n *yaml.Node) *yaml.Node {
	if n.Kind != yaml.MappingNode || len(n.Content) < 2 {
		return nil
	}
	return n.Content[0]
}

// The rule deprecated-task: a version of a task that the task API marks
// deprecated, with the newest version that isn't. Past the version's retired
// date, a run gives the job an error that names the date, yet the task still
// runs (runs 1066-1067); the server says so of some retired versions only,
// so the rule goes by the API.

// now is the clock retired dates are compared to.
var now = time.Now

// deprecatedTask checks a step. where names it.
func (l *linter) deprecatedTask(step *yaml.Node, where string) {
	task, def := l.task(step)
	if def == nil || !def.Deprecated {
		return
	}
	var msg string
	switch {
	case def.Retired == "":
		msg = task.Value + " is deprecated"
	case def.Retired <= now().Format(time.DateOnly):
		msg = fmt.Sprintf("%s was retired on %s: it still runs, but may stop", task.Value, def.Retired)
	default:
		msg = fmt.Sprintf("%s is deprecated, and retires on %s", task.Value, def.Retired)
	}
	if newest := l.tasks.Newest(*def); newest != nil {
		msg += fmt.Sprintf(". Use %s@%d.", newest.Name, newest.Major)
	} else {
		msg += ", and has no newer version."
	}
	l.add(task, Finding{Rule: "deprecated-task", Severity: Warning, Where: where, Message: msg})
}

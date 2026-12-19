package lint

import (
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/expr"
)

// The rule unknown-dependency, on references to outputs. A job's condition
// and its runtime expressions ($[ ] in its variables and strategy) read the
// jobs it depends on through dependencies.X, and the stages its stage depends
// on through stageDependencies.S.X; a stage's condition reads its stages
// through dependencies.S. Anything else is the empty string when the
// pipeline runs, silently (agent runs 865-878, 970-978): a job or stage that
// doesn't exist, one that exists but isn't a dependency, a step that the job
// doesn't have. The variable's name isn't checked: logging commands set
// outputs as the job runs.
//
// A reference in a template is a warning, in the pipeline's own file an
// error: a template is shared, and some of the pipelines that use it may
// have what it reads.

var dependencyNames = []string{"variables", "dependencies", "stageDependencies", "pipeline"}

// jobSteps are the names a job's steps go by when the job runs: a step's
// name, or for a step without one the name the agent makes, the task's name
// (CmdLine; run 865), numbered from 1 when the job has more than one
// (PowerShell1, PowerShell2; run 868), or __system_N for checkout. Any
// number is taken.
type jobSteps struct {
	named map[string]bool // lower-case
	auto  []string        // lower-case task names of the steps without one
	// A job with a strategy runs legs, and its outputs are named
	// '<leg>.<step>.<variable>' (run 870): a matrix's legs by its keys,
	// parallel's Job1 to JobN (see legs). legs is nil when they aren't known
	// (a matrix from $[ ]).
	strategy bool
	legs     []string
	// A deployment runs each hook as one job or more; its outputs are named
	// '<job>.<step>.<variable>'. hooks is nil for any other job.
	hooks []deployHook
}

// deployHook is one hook of a deployment: the jobs it runs as, matched
// ignoring case, and its steps. The jobs are named exactly, or, with
// resource set, prefix + '_' + a virtual machine's name, which lint can't
// know.
type deployHook struct {
	exact    []string
	prefix   string
	resource bool
	steps    *jobSteps
}

func (h deployHook) matches(job string) bool {
	if hasFold(h.exact, job) {
		return true
	}
	p := h.prefix + "_"
	return h.resource && len(job) > len(p) && strings.EqualFold(job[:len(p)], p)
}

func (h deployHook) names() []string {
	names := slices.Clone(h.exact)
	if h.resource {
		names = append(names, h.prefix+"_<resource>")
	}
	return names
}

// dependencies checks the references to outputs in the conditions and $[ ]
// values of every stage and job.
func (l *linter) dependencies(stages []unit) {
	for _, st := range stages {
		// A stage's condition reads the stages it depends on, directly or
		// not, through dependencies (run 867); stageDependencies is empty
		// there, even for a stage in its dependsOn (run 978). Its $[ ]
		// values read only stageDependencies.
		if _, c := pair(st.node, "condition"); c != nil {
			l.references(c, st, nil, stages, true)
		}
		for _, v := range runtimeValues(st.node) {
			l.references(v, st, nil, stages, false)
		}
		for _, j := range st.jobs {
			if _, c := pair(j.node, "condition"); c != nil {
				l.references(c, j, &st, stages, true)
			}
			for _, v := range runtimeValues(j.node) {
				l.references(v, j, &st, stages, false)
			}
		}
	}
}

// deploymentSteps gives the hooks of a deployment and the jobs each runs as
// (runs 970, 971, 973-976):
//   - runOnce, not on virtual machines: the hook's name, or the
//     deployment's when deploy is its only hook;
//   - runOnce on virtual machines, and rolling: '<Hook>_<resource>', one job
//     a machine;
//   - canary: PreDeploy, OnSuccess and OnFailure once, the other hooks once
//     an increment and once for 100: '<Hook>_<increment>'.
//
// Whether runOnce runs on virtual machines is known from resourceType; a
// resource of a type not given may be either, so both names match.
func (l *linter) deploymentSteps(name string, d *deployment) *jobSteps {
	if d == nil || len(d.hooks) == 0 {
		return nil
	}
	s := &jobSteps{}
	for _, h := range d.hooks {
		dh := deployHook{prefix: h.job, steps: l.stepsIn(h.steps)}
		switch {
		case d.strategy == "canary" && (h.job == "Deploy" || h.job == "RouteTraffic" || h.job == "PostRouteTraffic"):
			for _, n := range d.increments {
				dh.exact = append(dh.exact, h.job+"_"+n)
			}
		case d.strategy == "canary":
			dh.exact = []string{h.job}
		case d.strategy == "rolling" || d.vm:
			dh.resource = true
		default:
			dh.exact = []string{h.job}
			dh.resource = d.resource && !d.typed
		}
		s.hooks = append(s.hooks, dh)
	}
	if h := &s.hooks[0]; d.strategy == "runOnce" && len(s.hooks) == 1 && h.prefix == "Deploy" && len(h.exact) == 1 {
		h.exact[0] = name
	}
	return s
}

// stepsIn gives the names of a list of steps.
func (l *linter) stepsIn(steps []*yaml.Node) *jobSteps {
	s := &jobSteps{named: map[string]bool{}}
	for _, step := range steps {
		if _, n := pair(step, "name"); n != nil && n.Value != "" {
			s.named[strings.ToLower(n.Value)] = true
			continue
		}
		_, task := pair(step, "task")
		if task == nil {
			continue
		}
		name, _, _ := strings.Cut(task.Value, "@")
		if v := l.tasks.Versions(name); len(v) > 0 {
			name = v[0].Name // a task given by its id
		}
		s.auto = append(s.auto, strings.ToLower(name))
	}
	return s
}

// has reports whether a step goes by name, ignoring case.
func (s *jobSteps) has(name string) bool {
	name = strings.ToLower(name)
	if s.named[name] || strings.HasPrefix(name, "__") {
		return true
	}
	for _, a := range s.auto {
		if rest, ok := strings.CutPrefix(name, a); ok && strings.Trim(rest, "0123456789") == "" {
			return true
		}
	}
	return false
}

// runtimeValues gives the $[ ] values of a job's or stage's variables and of
// a job's strategy (matrix, parallel).
func runtimeValues(n *yaml.Node) []*yaml.Node {
	var out []*yaml.Node
	isRuntime := func(v *yaml.Node) bool {
		_, ok := runtimeBody(v)
		return ok
	}
	if _, vars := pair(n, "variables"); vars != nil && vars.Kind == yaml.SequenceNode {
		for _, item := range vars.Content {
			if _, v := pair(item, "value"); v != nil && isRuntime(v) {
				out = append(out, v)
			}
		}
	}
	_, s := pair(n, "strategy")
	for _, k := range []string{"matrix", "parallel"} {
		if _, v := pair(s, k); v != nil && isRuntime(v) {
			out = append(out, v)
		}
	}
	return out
}

// runtimeBody gives the expression of a value that is all $[ ].
func runtimeBody(v *yaml.Node) (string, bool) {
	s := strings.TrimSpace(v.Value)
	if v.Kind != yaml.ScalarNode || len(s) <= len("$[]") || !strings.HasPrefix(s, "$[") || !strings.HasSuffix(s, "]") {
		return "", false
	}
	return strings.TrimSpace(s[2 : len(s)-1]), true
}

// references checks the references to outputs in v, a condition (condition
// set) or a $[ ] value of self: a stage, or a job of stage.
func (l *linter) references(v *yaml.Node, self unit, stage *unit, stages []unit, condition bool) {
	src, ok := runtimeBody(v)
	if !ok {
		src = v.Value // a condition
	}
	e, err := expr.Parse(src, expr.ParseOptions{NamedValues: dependencyNames, Functions: expr.ConditionFunctions})
	if err != nil {
		e, err = expr.Parse(src, expr.ParseOptions{NamedValues: dependencyNames, Functions: expr.VariableRuntimeFunctions})
	}
	if err != nil {
		return // expand reported it
	}
	l.dottedPaths(e, func(msg string) {
		l.add(v, Finding{Rule: "dotted-variable", Severity: Error, Where: self.where, Message: msg})
	})
	severity := Error
	if file, _, _ := l.opts.Position(v); file != l.opts.File {
		severity = Warning
	}
	for _, p := range e.Paths() {
		deps := strings.EqualFold(p.Name, "dependencies")
		stageDeps := strings.EqualFold(p.Name, "stageDependencies")
		keys := p.Keys
		if !deps && !stageDeps || len(keys) == 0 {
			continue
		}
		var msg string
		switch {
		case stage != nil && deps: // dependencies.X in a job
			msg = jobReference(p.Name, keys, self, stage.name, stage.jobs, condition)
		case stage == nil && condition && stageDeps:
			msg = fmt.Sprintf("%s: a stage's condition can't read stageDependencies; dependencies.<stage>.outputs['<job>.<step>.<variable>'] can.", refText(p.Name, keys, 1))
		case stage == nil && !condition && deps:
			msg = fmt.Sprintf("%s: a stage's variables can't read dependencies; stageDependencies.<stage>.<job>.outputs['<step>.<variable>'] can.", refText(p.Name, keys, 1))
		case stage == nil && deps: // dependencies.S in a stage's condition
			msg = stageReference(p.Name, keys[0], self, stages, true)
		default: // stageDependencies.S.X, read only from the stages in dependsOn (run 977)
			st := self
			if stage != nil {
				st = *stage
			}
			if msg = stageReference(p.Name, keys[0], st, stages, false); msg == "" && len(keys) > 1 {
				if i := slices.IndexFunc(stages, func(s unit) bool { return strings.EqualFold(s.name, keys[0]) }); i >= 0 {
					msg = jobIn(p.Name, keys, stages[i])
				}
			}
		}
		if msg != "" {
			l.add(v, Finding{Rule: "unknown-dependency", Severity: severity, Where: self.where,
				Message: msg + " It is always empty when the pipeline runs."})
		}
	}
}

// refText is the reference name.keys, up to the n-th key.
func refText(name string, keys []string, n int) string {
	return name + "." + strings.Join(keys[:min(n, len(keys))], ".")
}

// stageReference checks that the stage target that a reference names is one
// that self (a stage) depends on: directly or through others for a stage's
// condition (transitive; run 867), else only one in its dependsOn.
func stageReference(name, target string, self unit, stages []unit, transitive bool) string {
	allowed := self.deps
	if transitive {
		allowed = ancestors(self, stages)
	}
	if hasFold(allowed, target) {
		return ""
	}
	for _, s := range stages {
		if strings.EqualFold(s.name, target) {
			if transitive {
				return fmt.Sprintf("%s.%s: stage '%s' doesn't depend on stage '%s' (dependsOn), directly or through other stages.", name, target, self.name, target)
			}
			return fmt.Sprintf("%s.%s: stage '%s' doesn't depend on stage '%s' (dependsOn); only the stages it names there can be read.", name, target, self.name, target)
		}
	}
	return fmt.Sprintf("%s.%s: there is no stage '%s'.", name, target, target)
}

// ancestors gives the names of the units u depends on, directly or not.
func ancestors(u unit, units []unit) []string {
	var out []string
	queue := slices.Clone(u.deps)
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if hasFold(out, name) {
			continue
		}
		out = append(out, name)
		for _, v := range units {
			if strings.EqualFold(v.name, name) {
				queue = append(queue, v.deps...)
			}
		}
	}
	return out
}

// jobReference checks dependencies.X... in a job of stage: X must be a job it
// depends on, directly or not if transitive, and outputs['step.var'] must
// name a step of X.
func jobReference(name string, keys []string, self unit, stage string, jobs []unit, transitive bool) string {
	target := keys[0]
	i := slices.IndexFunc(jobs, func(j unit) bool { return strings.EqualFold(j.name, target) })
	if i < 0 {
		return fmt.Sprintf("%s.%s: there is no job '%s' in stage '%s'.", name, target, target, stage)
	}
	if transitive && !hasFold(ancestors(self, jobs), target) {
		return fmt.Sprintf("%s.%s: job '%s' doesn't depend on job '%s' (dependsOn), directly or through other jobs.", name, target, self.name, target)
	}
	if !transitive && !hasFold(self.deps, target) {
		return fmt.Sprintf("%s.%s: job '%s' doesn't depend on job '%s' (dependsOn); only the jobs it names there can be read.", name, target, self.name, target)
	}
	return stepReference(name, keys, 1, jobs[i])
}

// jobIn checks stageDependencies.S.X...: X must be a job of stage s.
func jobIn(name string, keys []string, s unit) string {
	if len(s.jobs) == 0 {
		return ""
	}
	i := slices.IndexFunc(s.jobs, func(j unit) bool { return strings.EqualFold(j.name, keys[1]) })
	if i < 0 {
		return fmt.Sprintf("%s: there is no job '%s' in stage '%s'.", refText(name, keys, 2), keys[1], keys[0])
	}
	return stepReference(name, keys, 2, s.jobs[i])
}

// stepReference checks outputs['step.var'] after the job at keys[at-1]: for a
// plain job the step must be one of the job's; for a job with a strategy the
// output starts with a leg; for a deployment with the job of one of its
// hooks.
func stepReference(name string, keys []string, at int, job unit) string {
	if job.steps == nil || len(keys) < at+2 || !strings.EqualFold(keys[at], "outputs") {
		return ""
	}
	ref := fmt.Sprintf("%s.outputs['%s']", refText(name, keys, at), keys[at+1])
	parts := strings.Split(keys[at+1], ".")
	if hooks := job.steps.hooks; hooks != nil {
		// '<job>.<step>.<variable>', the variable's name with dots or not
		// (run 978); a virtual machine's name can't hold a dot (the agent's
		// configuration refuses it), so the job is the first part.
		if len(parts) >= 3 {
			for _, h := range hooks {
				if !h.matches(parts[0]) {
					continue
				}
				if h.steps.has(parts[1]) {
					return ""
				}
				return fmt.Sprintf("%s: job '%s' of deployment '%s' has no step named '%s'.", ref, parts[0], job.name, parts[1])
			}
		}
		var names []string
		for _, h := range hooks {
			names = append(names, h.names()...)
		}
		return fmt.Sprintf("%s: deployment '%s' runs its hooks as jobs, so its outputs are named '<job>.<step>.<variable>' (its jobs: %s).", ref, job.name, strings.Join(names, ", "))
	}
	if job.steps.strategy {
		if len(parts) < 3 {
			legs := ""
			if job.steps.legs != nil {
				legs = fmt.Sprintf(" (its legs: %s)", strings.Join(job.steps.legs, ", "))
			}
			return fmt.Sprintf("%s: job '%s' has a strategy, so its outputs are named '<leg>.<step>.<variable>'%s.", ref, job.name, legs)
		}
		if job.steps.legs != nil && !hasFold(job.steps.legs, parts[0]) {
			return fmt.Sprintf("%s: job '%s' has no leg '%s' (its legs: %s).", ref, job.name, parts[0], strings.Join(job.steps.legs, ", "))
		}
		parts = parts[1:]
	}
	switch {
	case len(parts) == 1:
		return fmt.Sprintf("%s: an output is named 'step.variable'.", ref)
	case job.steps.has(parts[0]):
		return "" // the variable's name may hold dots: s.v.x (run 978)
	case !job.steps.strategy && strings.EqualFold(parts[0], job.name):
		return fmt.Sprintf("%s: job '%s' has no step named '%s'; a job without a strategy names its outputs 'step.variable'.", ref, job.name, parts[0])
	}
	return fmt.Sprintf("%s: job '%s' has no step named '%s'.", ref, job.name, parts[0])
}

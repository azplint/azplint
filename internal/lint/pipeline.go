package lint

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// unit is a stage or a job of the pipeline as the server writes it: stages,
// their jobs, the jobs' steps.
type unit struct {
	name  string
	where string // stage 'S', or stage 'S', job 'J' (job 'J' in __default)
	deps  []string
	node  *yaml.Node
	jobs  []unit // of a stage

	// Of a job:
	steps  *jobSteps   // the names its steps go by
	deploy *deployment // nil if it isn't a deployment
}

// stages reads the stages of the pipeline and their jobs.
func (l *linter) stages(root *yaml.Node) []unit {
	_, list := pair(root, "stages")
	if list == nil {
		return nil
	}
	var out []unit
	previous := ""
	for _, s := range list.Content {
		st := unit{deps: dependsOn(s), node: s}
		if _, n := pair(s, "stage"); n != nil {
			st.name = n.Value
		}
		// A stage without dependsOn depends on the one before it; the server
		// doesn't write that (pipe_job_same_in_stages).
		if _, d := pair(s, "dependsOn"); d == nil && previous != "" {
			st.deps = []string{previous}
		}
		previous = st.name
		st.where = fmt.Sprintf("stage '%s'", st.name)
		if _, jobs := pair(s, "jobs"); jobs != nil {
			for _, j := range jobs.Content {
				st.jobs = append(st.jobs, l.job(j, st.name))
			}
		}
		out = append(out, st)
	}
	return out
}

// job reads a job or a deployment of the stage named stage.
func (l *linter) job(j *yaml.Node, stage string) unit {
	u := unit{deps: dependsOn(j), node: j}
	if _, n := pair(j, "deployment"); n != nil {
		u.name = n.Value
		u.deploy = readDeployment(j)
		u.steps = l.deploymentSteps(u.name, u.deploy)
	} else if _, n := pair(j, "job"); n != nil {
		u.name = n.Value
		var steps []*yaml.Node
		if _, s := pair(j, "steps"); s != nil {
			steps = s.Content
		}
		u.steps = l.stepsIn(steps)
		l.legs(u.steps, j)
	}
	u.where = fmt.Sprintf("stage '%s', job '%s'", stage, u.name)
	if stage == "__default" || stage == "" {
		u.where = fmt.Sprintf("job '%s'", u.name)
	}
	return u
}

// legs notes the legs of a job with a strategy: a matrix's by its keys,
// parallel's Job1 to JobN. A strategy runs legs only with a matrix of one key
// or more, or parallel of 2 or more; an empty strategy or matrix, maxParallel
// alone and parallel: 1 run one job, its outputs named as without a strategy
// (runs 1047-1049).
func (l *linter) legs(s *jobSteps, job *yaml.Node) {
	_, st := pair(job, "strategy")
	if st == nil {
		return
	}
	_, m := pair(st, "matrix")
	_, p := pair(st, "parallel")
	switch {
	case m != nil && m.Kind == yaml.MappingNode:
		for i := 0; i+1 < len(m.Content); i += 2 {
			s.legs = append(s.legs, m.Content[i].Value)
		}
	case m != nil:
		s.strategy = true // from $[ ]: the legs aren't known
	case p != nil:
		n, err := strconv.Atoi(p.Value)
		if err != nil || n < 1 || n > 99 {
			s.strategy = true // from a macro, say: how many isn't known
		}
		for i := 1; n > 1 && i <= n && n <= 99; i++ {
			s.legs = append(s.legs, fmt.Sprintf("Job%d", i))
		}
	}
	if len(s.legs) > 0 {
		s.strategy = true
	}
}

// dependsOn gives the names of the stages or jobs that a stage or a job
// depends on.
func dependsOn(n *yaml.Node) []string {
	_, d := pair(n, "dependsOn")
	switch {
	case d == nil:
		return nil
	case d.Kind == yaml.ScalarNode && d.Value != "":
		return []string{d.Value}
	}
	var out []string
	for _, c := range d.Content {
		out = append(out, c.Value)
	}
	return out
}

// deployment is what lint needs of a deployment's strategy and environment.
type deployment struct {
	strategy string // runOnce, rolling or canary
	// The environment, as the server writes it: {name: env.resource,
	// resourceName, resourceType}. resource: it names a resource; vm: of type
	// VirtualMachine; typed: its type is given.
	resource, vm, typed bool
	increments          []string // canary's, with 100
	hooks               []hook
}

// hook is a hook of a deployment's strategy, such as deploy, with its steps.
type hook struct {
	name  string // as written: preDeploy, deploy, ..., success, failure
	job   string // what its jobs are named after: PreDeploy, Deploy, ...
	steps []*yaml.Node
}

// hookJobs are the hooks of a strategy, with what their jobs are named
// after; success and failure are under on.
var hookJobs = map[string]string{
	"preDeploy": "PreDeploy", "deploy": "Deploy", "routeTraffic": "RouteTraffic",
	"postRouteTraffic": "PostRouteTraffic", "success": "OnSuccess", "failure": "OnFailure",
}

// readDeployment reads a deployment's strategy and environment, or returns
// nil if it has no strategy lint knows.
func readDeployment(job *yaml.Node) *deployment {
	_, st := pair(job, "strategy")
	var d deployment
	var body *yaml.Node
	for _, k := range []string{"runOnce", "rolling", "canary"} {
		if _, b := pair(st, k); b != nil && b.Kind == yaml.MappingNode {
			d.strategy, body = k, b
			break
		}
	}
	if body == nil {
		return nil
	}
	_, env := pair(job, "environment")
	if _, n := pair(env, "name"); n != nil {
		// env.resource; a third part is dropped
		parts := strings.Split(n.Value, ".")
		d.resource = len(parts) > 1 && parts[1] != ""
	}
	if _, r := pair(env, "resourceName"); r != nil && r.Value != "" {
		d.resource = true
	}
	if _, t := pair(env, "resourceType"); t != nil {
		d.typed = true
		if strings.EqualFold(t.Value, "VirtualMachine") {
			d.resource, d.vm = true, true
		}
	}
	if d.strategy == "canary" {
		// Increments are integers once templates are expanded: the server
		// rejects runtime values ($[ ], $(n)).
		if _, inc := pair(body, "increments"); inc != nil {
			for _, n := range inc.Content {
				if !slices.Contains(d.increments, n.Value) {
					d.increments = append(d.increments, n.Value)
				}
			}
		}
		if !slices.Contains(d.increments, "100") {
			d.increments = append(d.increments, "100")
		}
	}
	// The hooks in the order they are written, success and failure in on.
	var add func(m *yaml.Node, on bool)
	add = func(m *yaml.Node, on bool) {
		for i := 0; i+1 < len(m.Content); i += 2 {
			k, v := m.Content[i].Value, m.Content[i+1]
			job, ok := hookJobs[k]
			switch {
			case k == "on" && !on:
				add(v, true)
			case ok && on == (k == "success" || k == "failure"):
				var steps []*yaml.Node
				if _, s := pair(v, "steps"); s != nil {
					steps = s.Content
				}
				d.hooks = append(d.hooks, hook{name: k, job: job, steps: steps})
			}
		}
	}
	add(body, false)
	return &d
}

// hasFold reports whether list holds s, ignoring case.
func hasFold(list []string, s string) bool {
	return slices.ContainsFunc(list, func(x string) bool { return strings.EqualFold(x, s) })
}

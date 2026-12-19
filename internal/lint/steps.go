package lint

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/tasks"
)

// The rules from how the agent runs steps (agent runs 979-995):
//
//   - env-shadowed: a step's env names a variable the agent puts in the
//     environment itself. The variable wins, so the env value is never seen:
//     an error when the name is exactly the variable's name in the
//     environment (LOWER for lower, MY_VAR for my.var), on every agent; a
//     warning when it differs only in case (Lower), which Windows agents
//     shadow and Linux agents set as a second variable (run 988).
//   - readonly-variable: a script sets, with ##vso[task.setvariable], a
//     variable that is read-only: one declared readonly at the pipeline's
//     root (run 980) or in a stage (run 992), or a predefined one (runs 988,
//     994). The agent fails that step. A readonly job variable isn't
//     enforced (runs 988, 992), so it isn't reported.
//   - condition-status: a condition that calls none of succeeded(), failed(),
//     succeededOrFailed(), always(), canceled() replaces the default
//     succeeded(), so the step, job or stage runs after a failure before it
//     (runs 980, 988), and after a cancel too (runs 992, 995). Often a
//     mistake, sometimes meant: a warning, and only where something can have
//     failed before.

// predefinedVariables are the predefined variables the agent sets on every
// job: the documented ones that runs 993 and 994 saw in the environment of a
// hosted Linux job. setvariable fails on all of them but settablePredefined
// (run 994).
var predefinedVariables = []string{
	"Agent.BuildDirectory", "Agent.HomeDirectory", "Agent.Id", "Agent.IsSelfHosted", "Agent.JobName",
	"Agent.JobStatus", "Agent.MachineName", "Agent.Name", "Agent.OS", "Agent.OSArchitecture",
	"Agent.TempDirectory", "Agent.ToolsDirectory", "Agent.Version", "Agent.WorkFolder",
	"Build.ArtifactStagingDirectory", "Build.BinariesDirectory", "Build.BuildId", "Build.BuildNumber",
	"Build.BuildUri", "Build.ContainerId", "Build.DefinitionFolderPath", "Build.DefinitionName",
	"Build.DefinitionVersion", "Build.QueuedBy", "Build.QueuedById", "Build.Reason",
	"Build.Repository.Clean", "Build.Repository.Git.SubmoduleCheckout", "Build.Repository.ID",
	"Build.Repository.LocalPath", "Build.Repository.Name", "Build.Repository.Provider",
	"Build.Repository.Uri", "Build.RequestedFor", "Build.RequestedForEmail", "Build.RequestedForId",
	"Build.SourceBranch", "Build.SourceBranchName", "Build.SourcesDirectory", "Build.SourceVersion",
	"Build.SourceVersionAuthor", "Build.SourceVersionMessage", "Build.StagingDirectory",
	"Common.TestResultsDirectory", "Pipeline.Workspace",
	"Resources.TriggeringAlias", "Resources.TriggeringCategory", "TF_BUILD",
	"System.AccessToken", "System.ArtifactsDirectory", "System.CollectionId", "System.CollectionUri",
	"System.Culture", "System.DefaultWorkingDirectory", "System.DefinitionId", "System.DefinitionName",
	"System.EnableAccessToken", "System.HostType", "System.IsScheduled", "System.JobAttempt",
	"System.JobDisplayName", "System.JobId", "System.JobName", "System.JobPositionInPhase",
	"System.JobTimeout", "System.PhaseAttempt", "System.PhaseDisplayName", "System.PhaseName",
	"System.PlanId", "System.PullRequest.IsFork", "System.StageAttempt", "System.StageDisplayName",
	"System.StageName", "System.TeamFoundationCollectionUri", "System.TeamFoundationServerUri",
	"System.TeamProject", "System.TeamProjectId", "System.TimelineId", "System.TotalJobsInPhase",
	"System.WorkFolder",
}

// settablePredefined are the predefined variables setvariable may change
// (run 994).
var settablePredefined = []string{"Resources.TriggeringAlias", "Resources.TriggeringCategory", "TF_BUILD"}

// secretPredefined are the predefined variables that aren't in the
// environment (run 993): mapping System.AccessToken in env is how a script
// gets it, not a shadowed name.
var secretPredefined = []string{"System.AccessToken"}

// variable is a variable that a step can see.
type variable struct {
	name     string
	readonly bool
	value    *yaml.Node // as expanded; nil when not known before the run
}

// statusFunctions are the functions of a condition that give a status, true
// or false.
var statusFunctions = []string{"always", "canceled", "failed", "succeeded", "succeededOrFailed"}

var (
	setVariableRE = regexp.MustCompile(`(?i)##vso\[task\.setvariable\s+variable=([^;\]\s]+)`)
	statusCallRE  = regexp.MustCompile(`(?i)\b(` + strings.Join(statusFunctions, "|") + `)\s*\(`)
)

// stepRules checks every stage, job and step with the rules above and with
// those on the inputs of tasks.
func (l *linter) stepRules(root *yaml.Node, stages []unit) {
	rootVars := variables(root)
	readonly := map[string]string{} // the lower-case name: why it is read-only
	for _, v := range rootVars {
		if v.readonly {
			readonly[strings.ToLower(v.name)] = "declared readonly at the pipeline's root"
		}
	}
	for _, p := range predefinedVariables {
		if !slices.Contains(settablePredefined, p) {
			readonly[strings.ToLower(p)] = "a predefined variable"
		}
	}
	for _, st := range stages {
		if len(st.deps) > 0 {
			l.conditionStatus(st.node, st.where, "stage", "a stage it depends on failed or was canceled")
		}
		stageVars := variables(st.node)
		// A stage's readonly is enforced like the root's, a job's isn't
		// (run 992).
		stageReadonly := maps.Clone(readonly)
		for _, v := range stageVars {
			if v.readonly {
				stageReadonly[strings.ToLower(v.name)] = "declared readonly in stage '" + st.name + "'"
			}
		}
		for _, j := range st.jobs {
			l.jobRules(j, slices.Concat(rootVars, stageVars), stageReadonly)
		}
	}
}

// jobRules checks a job and its steps. vars are the variables of the pipeline
// and the stage, readonly those that are read-only.
func (l *linter) jobRules(j unit, vars []variable, readonly map[string]string) {
	if len(j.deps) > 0 {
		l.conditionStatus(j.node, j.where, "job", "a job it depends on failed or was canceled")
	}
	vars = slices.Concat(vars, variables(j.node))
	n := 0 // the steps are numbered on through a deployment's hooks
	check := func(steps []*yaml.Node, env environment) {
		for i, step := range steps {
			n++
			where := stepWhere(j.name, n, step)
			l.inputs(step, where)
			l.deprecatedTask(step, where)
			if i > 0 {
				l.conditionStatus(step, where, "step", "an earlier step failed or the job was canceled")
			}
			l.envShadowed(step, where, env)
			l.envMacro(step, where)
			if _, c := pair(step, "condition"); c != nil && c.Kind == yaml.ScalarNode && strings.TrimSpace(c.Value) != "" {
				l.dotted(c, where)
			}
			l.readonlyVariable(step, where, readonly)
		}
	}
	if _, steps := pair(j.node, "steps"); steps != nil {
		check(steps.Content, newEnvironment(vars))
	}
	if j.deploy != nil {
		// Each hook runs as a job of its own, with variables of its own.
		for _, h := range j.deploy.hooks {
			hookVars := slices.Clone(vars)
			for _, name := range j.deploy.variables(h.name) {
				hookVars = append(hookVars, variable{name: name})
			}
			check(h.steps, newEnvironment(hookVars))
		}
	}
}

// variables gives the variables that n declares, as the server writes them:
// mappings of name and value. A group's aren't known.
func variables(n *yaml.Node) []variable {
	_, vars := pair(n, "variables")
	if vars == nil || vars.Kind != yaml.SequenceNode {
		return nil
	}
	var out []variable
	for _, item := range vars.Content {
		_, name := pair(item, "name")
		if name == nil {
			continue
		}
		_, ro := pair(item, "readonly")
		_, value := pair(item, "value")
		out = append(out, variable{name: name.Value, readonly: ro != nil && strings.EqualFold(ro.Value, "true"), value: value})
	}
	return out
}

// stepWhere names a step: job 'build', step 2 (Bash@3), or by its name if it
// has one: job 'build', step 'tests' (Bash@3).
func stepWhere(job string, index int, step *yaml.Node) string {
	kind := "step"
	if _, t := pair(step, "task"); t != nil {
		kind = t.Value
	}
	if _, n := pair(step, "name"); n != nil && n.Value != "" {
		return fmt.Sprintf("job '%s', step '%s' (%s)", job, n.Value, kind)
	}
	return fmt.Sprintf("job '%s', step %d (%s)", job, index, kind)
}

// variables are the variables a hook of a deployment has in its environment
// besides the pipeline's (runs 995, 1029-1032):
//   - every strategy: Environment.Name, Environment.Id;
//   - on a resource: the resource's id and name, for runOnce too;
//   - rolling, canary, and runOnce on a virtual machine (on Kubernetes
//     runOnce has no more): the phase's id, Strategy.Name and
//     Strategy.CycleName;
//   - canary's deploy, routeTraffic and postRouteTraffic: Strategy.Action
//     and Strategy.Increment; its on.failure: Strategy.Action.
//
// A runOnce on a resource of unknown type gets only what is certain.
// setvariable may change these (run 995), so they aren't read-only.
func (d *deployment) variables(hook string) []string {
	vars := []string{"Environment.Name", "Environment.Id"}
	if d.resource || d.strategy == "rolling" || d.strategy == "canary" {
		vars = append(vars, "Environment.ResourceId", "Environment.ResourceName")
	}
	if d.strategy == "rolling" || d.strategy == "canary" || d.strategy == "runOnce" && d.vm {
		vars = append(vars, "Environment.DeploymentPhaseIdentifier", "Strategy.Name", "Strategy.CycleName")
	}
	if d.strategy == "canary" {
		switch hook {
		case "deploy", "routeTraffic", "postRouteTraffic":
			vars = append(vars, "Strategy.Action", "Strategy.Increment")
		case "failure":
			vars = append(vars, "Strategy.Action")
		}
	}
	return vars
}

// conditionStatus reports a condition of n that calls no status function
// (rule condition-status). kind is what n is, failure what can have failed
// before it.
func (l *linter) conditionStatus(n *yaml.Node, where, kind, failure string) {
	_, c := pair(n, "condition")
	if c == nil || c.Kind != yaml.ScalarNode || strings.TrimSpace(c.Value) == "" || strings.EqualFold(c.Value, "true") || strings.EqualFold(c.Value, "false") {
		return
	}
	// A condition that reads a status itself (Agent.JobStatus, or a
	// dependency's result) decides about failures on purpose.
	lower := strings.ToLower(c.Value)
	if statusCallRE.MatchString(c.Value) || strings.Contains(lower, "jobstatus") || strings.Contains(lower, ".result") {
		return
	}
	l.add(c, Finding{Rule: "condition-status", Severity: Warning, Where: where, Message: fmt.Sprintf(
		"Condition '%s' calls no status function, so it replaces the default succeeded(): the %s runs even when %s. Write and(succeeded(), …) unless that is meant.",
		c.Value, kind, failure)})
}

// envName is the name a variable has in a step's environment.
func envName(variable string) string {
	return strings.ToUpper(strings.ReplaceAll(variable, ".", "_"))
}

// environment is what a step's environment holds besides its env: the
// variables by their names there (envName), and their values.
type environment struct {
	names  map[string]string     // the name in the environment: the variable's
	values map[string]*yaml.Node // the lower-case name: its value, if known
}

// newEnvironment makes the environment of the steps that see vars, and the
// predefined variables.
func newEnvironment(vars []variable) environment {
	env := environment{names: map[string]string{}, values: map[string]*yaml.Node{}}
	add := func(name string) {
		if _, ok := env.names[envName(name)]; !ok { // the first one wins
			env.names[envName(name)] = name
		}
	}
	for _, v := range vars {
		add(v.name)
		env.values[strings.ToLower(v.name)] = v.value
	}
	for _, p := range predefinedVariables {
		if !slices.Contains(secretPredefined, p) {
			add(p)
		}
	}
	return env
}

// envShadowed reports the names of a step's env that a variable shadows
// (rule env-shadowed).
func (l *linter) envShadowed(step *yaml.Node, where string, env environment) {
	_, vars := pair(step, "env")
	if vars == nil || vars.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(vars.Content); i += 2 {
		key, val := vars.Content[i], vars.Content[i+1]
		en := strings.ToUpper(key.Value)
		name, ok := env.names[en]
		if !ok || env.sameValue(val, name) {
			// The step gets the variable's value either way, as with
			// WorkItemDirectory: $(workItemDirectory).
			continue
		}
		if key.Value == en {
			l.add(key, Finding{Rule: "env-shadowed", Severity: Error, Where: where, Message: fmt.Sprintf(
				"env '%s' is never seen: variable '%s' is in the step's environment as %s, and the agent's variables win over a step's env. Use another name.",
				key.Value, name, en)})
		} else {
			l.add(key, Finding{Rule: "env-shadowed", Severity: Warning, Where: where, Message: fmt.Sprintf(
				"env '%s' is never seen on Windows agents: variable '%s' is in the environment as %s, and Windows ignores case in names (Linux agents set both). Use another name.",
				key.Value, name, en)})
		}
	}
}

// macro returns name if s is only the macro $(name).
func macro(s string) (name string, ok bool) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "$(") && strings.HasSuffix(s, ")") && !strings.Contains(s[2:], "$(") {
		return s[2 : len(s)-1], true
	}
	return "", false
}

// sameValue tells whether an env value v is the own value of the variable
// name: its macro $(name) in any case, or the value it was given in the
// pipeline, or a macro of another variable with that value.
func (env environment) sameValue(v *yaml.Node, name string) bool {
	if v == nil || v.Kind != yaml.ScalarNode {
		return false
	}
	value := env.values[strings.ToLower(name)]
	given := value != nil && value.Kind == yaml.ScalarNode
	if m, ok := macro(v.Value); ok {
		if strings.EqualFold(m, name) {
			return true
		}
		if given && strings.TrimSpace(value.Value) == strings.TrimSpace(v.Value) {
			// The same macro in both, as SYSTEM_ACCESSTOKEN: $(System.AccessToken).
			return true
		}
		// Another variable's macro with the same value, as known before the
		// run, following macros of macros (BuildConfig: $(_BuildConfig),
		// _BuildConfig: $(buildConfigUpper)).
		a, aok := env.knownValue(m, 0)
		b, bok := env.knownValue(name, 0)
		return aok && bok && a == b
	}
	if !given {
		return false
	}
	if b, ok := env.knownValue(name, 0); ok && b == v.Value {
		return true
	}
	return value.Value == v.Value
}

// knownValue is the value the variable name has before the run, following a
// value that is only another variable's macro; ok is false when it isn't
// known.
func (env environment) knownValue(name string, depth int) (string, bool) {
	v := env.values[strings.ToLower(name)]
	if depth > 10 || v == nil || v.Kind != yaml.ScalarNode {
		return "", false
	}
	if m, ok := macro(v.Value); ok {
		return env.knownValue(m, depth+1)
	}
	if strings.Contains(v.Value, "$(") || strings.Contains(v.Value, "$[") {
		return "", false
	}
	return v.Value, true
}

// readonlyVariable reports a script that sets a read-only variable (rule
// readonly-variable). readonly maps the lower-case names of the read-only
// variables to why they are.
func (l *linter) readonlyVariable(step *yaml.Node, where string, readonly map[string]string) {
	// The server writes the shortcuts (script, bash, pwsh, powershell) as
	// tasks with the script in an input; AzureCLI and others call it
	// inlineScript.
	_, inputs := pair(step, "inputs")
	for _, k := range []string{"script", "inlineScript"} {
		_, s := pair(inputs, k)
		if s == nil || s.Kind != yaml.ScalarNode {
			continue
		}
		for _, m := range setVariableRE.FindAllStringSubmatch(s.Value, -1) {
			why, ok := readonly[strings.ToLower(m[1])]
			if !ok {
				continue
			}
			l.add(s, Finding{Rule: "readonly-variable", Severity: Error, Where: where, Message: fmt.Sprintf(
				"Setting '%s' fails the step: it is read-only (%s). The agent reports \"Overwriting readonly variable '%s' is not permitted.\"",
				m[1], why, m[1])})
		}
	}
}

// task gives the task of a step and its definition, or nil when the step isn't
// a task or azplint doesn't know it (expand said so).
func (l *linter) task(step *yaml.Node) (*yaml.Node, *tasks.Version) {
	_, task := pair(step, "task")
	if task == nil {
		return nil, nil
	}
	name, major, _ := strings.Cut(task.Value, "@")
	m, err := strconv.Atoi(major)
	if err != nil {
		return task, nil
	}
	return task, l.tasks.Major(name, m)
}

package template

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/expr"
	"github.com/azplint/azplint/internal/tasks"
)

// The checks the server makes of a pipeline once it is expanded.

var (
	identifierRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	taskRE       = regexp.MustCompile(`^[^@]+@[0-9]+(\.[0-9]+\.[0-9]+)?$`)
)

// checkValues checks the values of steps that must be integers, and the form
// of their tasks. The server goes on only if there are no such errors.
func (env *Env) checkValues(steps []*yaml.Node) errList {
	var errs errList
	for _, step := range steps {
		for i := 0; i+1 < len(step.Content); i += 2 {
			value := step.Content[i+1]
			switch step.Content[i].Value {
			case "task":
				if !taskRE.MatchString(value.Value) || !versionFits(value.Value) {
					errs.add(env.errorf(value, "Task reference must be in the format <NAME>@<MAJOR_VERSION> or <NAME>@<MAJOR_VERSION.MINOR_VERSION.PATCH_VERSION>. For example MyTask@2 or MyTask@2.3.1. The following task reference format is invalid: '%s'", value.Value))
				}
			case "downloadBuild":
				if !containsFold(env.aliases["builds"], value.Value) {
					errs.add(env.errorf(value, "Cannot find build resource for %s", value.Value))
				}
			case "getPackage":
				if !containsFold(env.aliases["packages"], value.Value) {
					errs.add(env.errorf(value, "Cannot find package resource for %s", value.Value))
				}
			case "retryCountOnTaskFailure", "timeoutInMinutes":
				if _, ok := int32Value(value.Value); !ok {
					errs.add(env.errorf(value, msgNotInteger, value.Value))
				}
			}
		}
	}
	return errs
}

// versionFits reports whether the numbers in the version of a task fit in an
// Int32.
func versionFits(task string) bool {
	_, version, _ := strings.Cut(task, "@")
	for part := range strings.SplitSeq(version, ".") {
		if _, ok := int32Value(part); !ok {
			return false
		}
	}
	return true
}

// stepChecks say how the steps of a job are checked.
type stepChecks struct {
	server       bool // the job runs on the server, so its tasks must be able to run there
	noConditions bool // conditions aren't checked: in the hooks of a deployment
}

// checkSteps checks the tasks, conditions, names and repositories of the steps
// of the job named job.
func (env *Env) checkSteps(job string, steps []*yaml.Node, c stepChecks) error {
	var errs, repositoryErrs errList // the server lists repositories last
	names := keySet{}
	for _, step := range steps {
		if strings.EqualFold(text(step, "enabled"), "false") {
			continue
		}
		name := text(step, "name")
		task, err := env.checkTask(step, job, name, c.server)
		if err != nil {
			errs.add(err)
			continue // nothing else of the step is checked
		}

		if condition := text(step, "condition"); condition != "" && !c.noConditions {
			if err := checkCondition(condition); err != nil {
				errs.add(serverErrorf("Job %s: Step %s specifies condition %s which is not valid. Reason: %v", job, name, condition, err))
			}
		}
		if name != "" && !identifierRE.MatchString(name) {
			errs.add(serverErrorf(msgInvalidName, "Job "+job+": Step "+name))
			continue // its repository isn't checked
		}
		if name != "" && !names.add(name) {
			errs.add(serverErrorf("Job %s: The step name %s appears more than once. Step names must be unique within a job.", job, name))
		}
		if task.ID == tasks.CheckoutID {
			repositoryErrs.add(env.checkRepository(child(step, "inputs")))
		}
	}
	errs.add(repositoryErrs.err())
	return errs.err()
}

// checkTask checks the task of a step, if it has one, and returns it: the
// steps downloadBuild and getPackage don't. The task must be one the server
// knows and that runs where the job runs. If the tasks are the built-in ones,
// an unknown one is fine if it is one of env.ExtensionTasks, and a warning if
// env.WarnTask is set: it may be from an extension.
func (env *Env) checkTask(step *yaml.Node, job, name string, server bool) (tasks.Version, error) {
	ref := text(step, "task")
	if ref == "" {
		return tasks.Version{}, nil
	}
	task, err := env.findTask(ref, job, name)
	switch {
	case err != nil && env.Tasks == nil && containsFold(env.ExtensionTasks, ref):
		return task, nil
	case err != nil && env.WarnTask != nil && env.Tasks == nil:
		env.WarnTask(err)
		return task, nil
	case err != nil:
		return task, err
	case server && !task.Server:
		return task, serverErrorf("'%s' is a server job, but contains task '%s' which can only run on agents.", job, task.Name)
	case !server && !task.Agent:
		// The server gives the full version, which changes with its releases.
		return task, serverErrorf("Job %s: Step %s references task '%s' at version '%d' which is not valid for the given job target.", job, name, task.Name, task.Major)
	}
	return task, nil
}

// findTask finds the task a step asks for. The server knows major versions
// only: no task has the version 2.0.0.
func (env *Env) findTask(task, job, step string) (tasks.Version, error) {
	v, err := env.lookTask(task, job, step)
	if _, missing := errors.AsType[ServerError](err); missing && env.Tasks != nil && env.Tasks.Refresh() {
		return env.lookTask(task, job, step)
	}
	return v, err
}

func (env *Env) lookTask(task, job, step string) (tasks.Version, error) {
	name, version, _ := strings.Cut(task, "@")
	list := env.Tasks
	if list == nil {
		list = tasks.Builtin()
	}
	versions := list.Versions(name)
	switch {
	case list.Shared(name):
		return tasks.Version{}, notImplemented("a task whose name more than one task has: " + name)
	case len(versions) == 0 && env.Tasks != nil && strings.Contains(name, "."):
		// The tasks of the organization don't say by what full names, with
		// their extension, they can be named.
		return tasks.Version{}, notImplemented("a task named with its extension: " + name)
	}
	if len(versions) == 0 || strings.Contains(version, ".") {
		return tasks.Version{}, serverErrorf("A task is missing. The pipeline references a task called '%s'. This usually indicates the task isn't installed, and you may be able to install it from the Marketplace: https://marketplace.visualstudio.com. (Task version %s, job '%s', step '%s'.)", name, version, job, step)
	}
	major, _ := strconv.Atoi(version) // checkValues has checked it
	if v := list.Major(name, major); v != nil {
		return *v, nil
	}
	return tasks.Version{}, serverErrorf("A task is missing. The pipeline references a task called '%s' with version '%s'. This indicates that the specific task version can not be found. (job '%s', step '%s'.)", name, version, job, step)
}

// checkCondition checks the condition of a step. Any name is right in it.
func checkCondition(condition string) error {
	if strings.TrimSpace(condition) == "" {
		// The server names a space, whatever the whitespace is.
		return &expr.ParseError{Err: expr.ErrUnrecognizedValue, Token: " ", Pos: 1, Expr: condition}
	}
	return checkExpression(condition)
}

// checkRepository checks the repository of a checkout: self, none, one of
// resources, or one given in place, such as git://project/repository.
func (env *Env) checkRepository(inputs *yaml.Node) error {
	if inputs == nil {
		return nil
	}
	for i := 0; i+1 < len(inputs.Content); i += 2 {
		if !strings.EqualFold(inputs.Content[i].Value, "repository") {
			continue
		}
		name := inputs.Content[i+1].Value
		if !strings.EqualFold(name, "self") && !strings.EqualFold(name, "none") && !strings.Contains(name, "://") && !containsFold(env.aliases["repositories"], name) {
			return serverErrorf("Checkout of repository '%s' is not supported. Only 'self', 'none', or a repository alias are supported.", name)
		}
	}
	return nil
}

// checkPipeline checks the expanded pipeline. The server checks in rounds and
// stops after a round with errors: the values of jobs and steps at their
// places; the $[ ] in variables; the conditions of stages and jobs; last the
// names of stages, jobs and steps, and what depends on what.
func (env *Env) checkPipeline(p pipeline) error {
	// Resources first: some errors are the only ones, then others are listed.
	res := child(p.out, "resources")
	env.aliases = resourceAliases(res)
	env.macros = env.environmentMacros(p.variables)
	if !p.repositoriesChecked {
		if err := env.checkRepositories(res); err != nil {
			return err
		}
	}
	if err := checkContainerResources(res); err != nil {
		return err
	}
	if err := checkPackageResources(res); err != nil {
		return err
	}
	stages := p.stages.Content
	var errs errList
	if p.schedules != nil {
		errs = env.checkSchedules(p.schedules)
	}
	errs = append(errs, env.checkOtherResources(res, p.out)...)
	if len(errs) > 0 && ends(errs[len(errs)-1]) {
		return errs.err()
	}
	for _, stage := range stages {
		for _, job := range jobsOf(stage) {
			// A matrix that isn't a mapping must be a $[ ] expression.
			if m := child(child(job, "strategy"), "matrix"); m != nil && m.Kind == yaml.ScalarNode && !isRuntime(m.Value) {
				errs.add(serverErrorf("Unexpected type 'LiteralToken' encountered while reading 'matrix'. The type 'MappingToken' was expected."))
				return errs.err()
			}
		}
	}
	for _, stage := range stages {
		if text(stage, "trigger") == "manual" {
			if d := child(stage, "dependsOn"); d != nil && len(d.Content) > 0 {
				errs.add(serverErrorf("Manually triggered stages cannot have dependencies. Please remove the dependsOn property."))
				return errs.err()
			}
			if len(stages) == 1 {
				errs.add(serverErrorf("Manually triggered stages cannot be used in a single stage pipeline. Please remove the trigger property."))
				return errs.err()
			}
		}
		for _, job := range jobsOf(stage) {
			if isDeployment(job) {
				errs.add(env.checkEnvironmentValues(job))
			}
			if c := child(job, "container"); c != nil && child(c, "alias") == nil && text(c, "image") == "" {
				// The server names the container with an id it makes anew.
				errs.add(serverErrorf(msgLoading+"'image' key is not defined for Docker hub container resource: %s", newID()))
				return errs.err()
			}
			pool := cmp.Or(child(job, "pool"), child(stage, "pool"), child(p.out, "pool"))
			errs.add(env.checkJobValues(job, pool))
		}
	}
	if len(errs) > 0 {
		return errs.limited().err()
	}
	if err := env.checkVariableGroups(p.variables); err != nil {
		return err
	}
	if err := checkRuntimeVariables(p.variables); err != nil {
		return err
	}
	for _, stage := range stages {
		for _, job := range jobsOf(stage) {
			if isDeployment(job) {
				if err := env.checkDeploymentLoads(job); err != nil {
					return err
				}
			}
		}
	}
	for _, stage := range stages {
		if err := checkJobCondition(stage); err != nil {
			return err
		}
		for _, job := range jobsOf(stage) {
			if err := checkJobCondition(job); err != nil {
				return err
			}
		}
	}
	return env.checkNames(stages)
}

// checkNames checks the names of the stages, then those of the jobs of each
// stage, their steps and what each job depends on, then what each stage
// depends on. Names that repeat leave nothing to check of what depends on
// them.
func (env *Env) checkNames(stages []*yaml.Node) error {
	stageNames := make([]string, len(stages))
	for i, stage := range stages {
		stageNames[i] = text(stage, "stage")
	}
	stageLabel := func(name string) string { return "Stage " + name }
	errs, stagesRepeat, err := checkUnique(stageNames, stageLabel,
		"The stage name %s appears more than once. Stage names must be unique within a pipeline.")
	if err != nil {
		return err
	}
	stageDeps := make([][]string, len(stages))
	for i, stage := range stages {
		name := stageNames[i]
		jobs := jobsOf(stage)
		names := make([]string, len(jobs))
		for j, job := range jobs {
			names[j] = jobName(job)
		}
		label := func(job string) string { return "Stage " + name + " job " + job }
		repeated := "Stage " + name + " job %s appears more than once. Job names must be unique within a stage."
		noRoot := serverErrorf("Stage %s must contain at least one job with no dependencies.", name)
		if name == "__default" { // the stage of root jobs: the jobs are the pipeline's
			label = func(job string) string { return "Job " + job }
			repeated = "The job name %s appears more than once. Job names must be unique within a pipeline."
			noRoot = errNoJob
		}
		jobErrs, jobsRepeat, err := checkUnique(names, label, repeated)
		if err != nil {
			errs.add(err)
			return errs.err()
		}
		errs = append(errs, jobErrs...)
		unnamed := 0
		for j, job := range jobs {
			name := names[j]
			if name == "" { // the server names it Job1, Job2… in its stage
				unnamed++
				name = fmt.Sprintf("Job%d", unnamed)
			}
			errs.add(env.checkUses(name, child(job, "uses")))
			if isDeployment(job) {
				errs.add(env.checkEnvironment(name, child(job, "environment")))
				errs.add(checkStrategy(child(job, "strategy")))
			}
			checks := stepChecks{server: isServerJob(job), noConditions: isDeployment(job)}
			errs.add(env.checkSteps(name, jobSteps(job), checks))
		}
		if !jobsRepeat {
			deps := make([][]string, len(jobs))
			for j, job := range jobs {
				deps[j] = dependsOn(job, "")
			}
			errs.add(checkGraph(names, deps, label, "job", noRoot))
		}
		previous := ""
		if i > 0 {
			previous = stageNames[i-1]
		}
		stageDeps[i] = dependsOn(stage, previous)
	}
	if !stagesRepeat {
		errs.add(checkGraph(stageNames, stageDeps, stageLabel, "stage", errNoStage))
	}
	return errs.err()
}

func jobsOf(stage *yaml.Node) []*yaml.Node {
	if jobs := child(stage, "jobs"); jobs != nil {
		return jobs.Content
	}
	return nil
}

// checkJobValues checks the values of a job and its steps that must be
// booleans or integers, or else whole $[ ] expressions. continueOnError and the
// steps come in the order of the file, the others after them. pool is the
// job's, its stage's or the pipeline's.
func (env *Env) checkJobValues(job, pool *yaml.Node) error {
	var errs errList
	for i := 0; i+1 < len(job.Content); i += 2 {
		switch value := job.Content[i+1]; job.Content[i].Value {
		case "continueOnError":
			if isRuntime(value.Value) {
				errs.add(env.checkRuntimeSyntax(value))
			} else if !strings.EqualFold(value.Value, "true") && !strings.EqualFold(value.Value, "false") {
				errs.add(env.errorf(value, "Expected a Boolean value. Actual value: '%s'", value.Value))
			}
		case "steps":
			errs = append(errs, env.checkValues(value.Content)...)
		}
	}
	errs.add(env.checkRuntimeValue(child(pool, "name")))
	strategy := child(job, "strategy")
	for i := 0; strategy != nil && i+1 < len(strategy.Content); i += 2 {
		switch value := strategy.Content[i+1]; strategy.Content[i].Value {
		case "parallel", "maxParallel":
			errs.add(env.checkRuntimeInteger(value))
		case "matrix":
			errs.add(env.checkRuntimeValue(value))
		}
	}
	errs.add(env.checkRuntimeInteger(child(job, "timeoutInMinutes")))
	errs.add(env.checkRuntimeInteger(child(job, "cancelTimeoutInMinutes")))
	errs.add(env.checkRuntimeValue(child(child(job, "container"), "alias")))
	services := child(job, "services")
	for i := 0; services != nil && i+1 < len(services.Content); i += 2 {
		errs.add(env.checkRuntimeValue(child(services.Content[i+1], "alias")))
	}
	return errs.err()
}

// checkRuntimeInteger checks a value that must be an integer or a whole $[ ]
// expression. nil is right.
func (env *Env) checkRuntimeInteger(n *yaml.Node) error {
	if n == nil || isRuntime(n.Value) {
		return env.checkRuntimeValue(n)
	}
	if _, ok := int32Value(n.Value); !ok {
		return env.errorf(n, msgNotInteger, n.Value)
	}
	return nil
}

// checkRuntimeValue checks the syntax of a value if it is a whole $[ ]
// expression. nil is right.
func (env *Env) checkRuntimeValue(n *yaml.Node) error {
	if n == nil || n.Kind != yaml.ScalarNode || !isRuntime(n.Value) {
		return nil
	}
	return env.checkRuntimeSyntax(n)
}

// isServerJob reports whether a job runs on the server: its pool is named
// server, in any case.
func isServerJob(job *yaml.Node) bool {
	pool := child(job, "pool")
	if pool != nil && pool.Kind == yaml.MappingNode {
		pool = child(pool, "name")
	}
	return pool != nil && pool.Kind == yaml.ScalarNode && strings.EqualFold(pool.Value, "server")
}

// checkUses checks what a job says it uses: repositories, self or one of
// resources, then pools of the organization, if they are known.
func (env *Env) checkUses(job string, uses *yaml.Node) error {
	var errs errList
	if repositories := child(uses, "repositories"); repositories != nil {
		for _, r := range repositories.Content {
			if r.Value != "self" && !containsFold(env.aliases["repositories"], r.Value) {
				errs.add(serverErrorf("Job '%s' references the repository '%s' which is not defined by the pipeline", job, r.Value))
			}
		}
	}
	if org := env.Organization; org != nil && org.Pools != nil {
		for _, p := range items(child(uses, "pools")) {
			if !containsFold(org.Pools, p.Value) {
				errs.add(serverErrorf("Job '%s' references the pool '%s' which does not exist or is not authorized for use.", job, p.Value))
			}
		}
	}
	return errs.err()
}

// newID returns an id such as the server makes: 32 hexadecimal digits.
func newID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// isRuntime reports whether s is a whole $[ ] expression. "$[]" is too short
// to be one.
func isRuntime(s string) bool {
	return len(s) > len("$[]") && strings.HasPrefix(s, "$[") && strings.HasSuffix(s, "]")
}

// checkRuntimeSyntax checks the syntax of a whole $[ ] expression. Any name is
// right in it: it is evaluated when the job is about to run.
func (env *Env) checkRuntimeSyntax(n *yaml.Node) error {
	expression := strings.TrimSpace(n.Value[len("$[") : len(n.Value)-len("]")])
	if expression == "" {
		return env.errorf(n, msgInvalidRuntime, n.Value)
	}
	if err := checkExpression(expression); err != nil {
		return env.errorAt(n, err)
	}
	return nil
}

// checkJobCondition checks the condition of a stage or a job, which may use
// only some names and functions.
func checkJobCondition(n *yaml.Node) error {
	condition := text(n, "condition")
	if condition == "" {
		return nil
	}
	if strings.TrimSpace(condition) == "" {
		return checkCondition(condition) // the error of a condition of whitespace
	}
	_, err := expr.Parse(condition, expr.ParseOptions{
		NamedValues: []string{"variables", "dependencies", "stageDependencies", "pipeline"},
		Functions:   expr.ConditionFunctions,
	})
	return err
}

// checkUnique checks names, each of which must be valid and different from
// the others, ignoring case. An empty one is right: the server names it. label
// names one in an error, and repeated is the error of one that repeats.
//
// If the same invalid name comes twice, the server fails: that is err.
func checkUnique(names []string, label func(string) string, repeated string) (errs errList, repeats bool, err error) {
	invalid := map[string]bool{}
	seen := keySet{}
	for _, name := range names {
		switch {
		case name == "":
		case !identifierRE.MatchString(name):
			if invalid[name] {
				return nil, true, serverErrorf(msgLoading + "An item with the same key has already been added.")
			}
			invalid[name] = true
			errs.add(serverErrorf(msgInvalidName, label(name)))
		case !seen.add(name):
			errs.add(serverErrorf(repeated, name))
			repeats = true
		}
	}
	return errs, repeats, nil
}

// dependsOn returns what a job or stage depends on. Without dependsOn, a stage
// depends on the one before it, previous.
func dependsOn(n *yaml.Node, previous string) []string {
	d := child(n, "dependsOn")
	if d == nil {
		if previous == "" {
			return nil
		}
		return []string{previous}
	}
	var out []string
	for _, name := range d.Content {
		out = append(out, name.Value)
	}
	return out
}

// checkGraph checks what jobs or stages depend on: one must depend on
// nothing, each on ones that exist, and none on itself through others.
func checkGraph(names []string, deps [][]string, label func(string) string, kind string, noRoot error) error {
	if !slices.ContainsFunc(deps, func(d []string) bool { return len(d) == 0 }) {
		return noRoot
	}
	index := map[string]int{}
	for i, name := range names {
		if name != "" {
			index[strings.ToUpper(name)] = i
		}
	}
	var errs errList
	for i, d := range deps {
		for _, dep := range d {
			if _, ok := index[strings.ToUpper(dep)]; !ok {
				errs.add(serverErrorf("%s depends on unknown %s %s.", label(names[i]), kind, dep))
			}
		}
	}
	if len(errs) > 0 {
		return errs.err()
	}
	// reaches reports whether from depends on to, through any others.
	reaches := func(from, to int) bool {
		seen := map[int]bool{}
		stack := []int{from}
		for len(stack) > 0 {
			i := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if i == to {
				return true
			}
			if seen[i] {
				continue
			}
			seen[i] = true
			for _, dep := range deps[i] {
				stack = append(stack, index[strings.ToUpper(dep)])
			}
		}
		return false
	}
	for i, d := range deps {
		for _, dep := range d {
			if reaches(index[strings.ToUpper(dep)], i) {
				errs.add(serverErrorf("%s depends on %s %s which creates a cycle in the dependency graph.", label(names[i]), kind, dep))
			}
		}
	}
	return errs.err()
}

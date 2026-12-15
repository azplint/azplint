package template

import (
	"cmp"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/expr"
)

// The checks of deployments once the pipeline is expanded. A deployment is a
// job that runs the hooks of its strategy, in an environment of the project.

func isDeployment(job *yaml.Node) bool { return child(job, "deployment") != nil }

// jobName returns the name of a job or a deployment, "" if it has none.
func jobName(job *yaml.Node) string {
	if name := child(job, "deployment"); name != nil {
		return name.Value
	}
	return text(job, "job")
}

// jobSteps returns the steps of a job, or those of the hooks of a deployment.
func jobSteps(job *yaml.Node) []*yaml.Node {
	if isDeployment(job) {
		return hookSteps(job)
	}
	if steps := child(job, "steps"); steps != nil {
		return steps.Content
	}
	return nil
}

// checkEnvironmentValues checks the values of the environment of a deployment
// that have a place. The server reports them before the other values of the
// deployment.
func (env *Env) checkEnvironmentValues(job *yaml.Node) error {
	e := child(job, "environment")
	if e == nil {
		return nil
	}
	var errs errList
	if id := child(e, "resourceId"); id != nil {
		if _, ok := int32Value(id.Value); !ok {
			errs.add(env.errorf(id, msgNotInteger, id.Value))
		}
	}
	name := child(e, "name")
	if name == nil {
		errs.add(env.errorf(e, "Unable to find key 'name' in environment schema."))
	}
	if r := child(e, "resourceName"); r != nil && name != nil {
		if _, resource := splitEnvironment(name.Value); resource != "" {
			errs.add(env.errorf(e, "Environment name cannot contain resourceName '%s' if resourceName is explicitly specified '%s'.", resource, r.Value))
		}
	}
	if child(e, "tags") != nil && child(e, "resourceType") == nil {
		errs.add(env.errorf(e, "When tags are specified ResourceType is a mandatory input."))
	}
	return errs.err()
}

// splitEnvironment splits the name of an environment, environment.resource. A
// third part is dropped.
func splitEnvironment(s string) (name, resource string) {
	parts := strings.Split(s, ".")
	if len(parts) > 1 {
		return parts[0], parts[1]
	}
	return s, ""
}

var errEmptyEnvironment = serverErrorf(msgLoading + "The string must have at least one character.\nParameter name: environmentName")

// checkDeploymentLoads checks what the server finds while it builds a
// deployment: an empty name of its environment, and in the steps of its hooks a
// build or a package that resources lack, or values that aren't integers. It
// reports the first alone.
func (env *Env) checkDeploymentLoads(job *yaml.Node) error {
	if name := child(child(job, "environment"), "name"); name != nil {
		if n, _ := splitEnvironment(name.Value); n == "" {
			return errEmptyEnvironment
		}
	}
	for _, step := range hookSteps(job) {
		// jobs_hook_*_missing
		if alias := child(step, "downloadBuild"); alias != nil && !containsFold(env.aliases["builds"], alias.Value) {
			return serverErrorf("Cannot find a build resource for alias %s.", alias.Value)
		}
		if alias := child(step, "getPackage"); alias != nil && !containsFold(env.aliases["packages"], alias.Value) {
			return serverErrorf("Cannot find a package resource for alias %s.", alias.Value)
		}
		for _, key := range []string{"timeoutInMinutes", "retryCountOnTaskFailure"} {
			if v := child(step, key); v != nil {
				if _, ok := int32Value(v.Value); !ok {
					return serverErrorf(msgLoading+"Could not convert string to integer: %s. Path '%s'.", v.Value, key)
				}
			}
		}
	}
	return nil
}

// hookSteps returns the steps of the hooks of a deployment, hook by hook in the
// order of the file.
func hookSteps(job *yaml.Node) []*yaml.Node {
	var steps []*yaml.Node
	for _, hook := range hooks(child(job, "strategy")) {
		if s := child(hook.value, "steps"); s != nil {
			steps = append(steps, s.Content...)
		}
	}
	return steps
}

type hook struct {
	name  string // as in the file: deploy, failure…
	value *yaml.Node
}

// hooks returns the hooks of the strategy of a deployment, with those under on
// in its place.
func hooks(strategy *yaml.Node) []hook {
	_, body := strategyKind(strategy)
	var out []hook
	for i := 0; body != nil && i+1 < len(body.Content); i += 2 {
		key, value := body.Content[i].Value, body.Content[i+1]
		if key != "on" {
			if hookNames[key] != "" {
				out = append(out, hook{key, value})
			}
			continue
		}
		for j := 0; j+1 < len(value.Content); j += 2 {
			out = append(out, hook{value.Content[j].Value, value.Content[j+1]})
		}
	}
	return out
}

// strategyKind returns the kind of the strategy of a deployment, runOnce,
// rolling or canary, and what is under it; nil if the strategy is empty.
func strategyKind(strategy *yaml.Node) (string, *yaml.Node) {
	if strategy == nil || len(strategy.Content) < 2 {
		return "", nil
	}
	return strategy.Content[0].Value, strategy.Content[1]
}

// checkEnvironment checks that the environment of a deployment, and its
// resource, are in the project, if the project's environments are known.
func (env *Env) checkEnvironment(job string, e *yaml.Node) error {
	if e == nil {
		return serverErrorf("Job %s: Environment is required.", job)
	}
	written, err := env.macros(text(e, "name"))
	if err != nil {
		return err
	}
	if written == "" {
		return errEmptyEnvironment
	}
	if env.Organization == nil || env.Organization.Environments == nil {
		return nil
	}
	name, resource := splitEnvironment(written)
	if r := child(e, "resourceName"); r != nil {
		resource = r.Value
	}
	for known, resources := range env.Organization.Environments {
		if !strings.EqualFold(known, name) {
			continue
		}
		if resource == "" || slices.ContainsFunc(resources, func(r string) bool { return strings.EqualFold(r, resource) }) {
			return nil
		}
		return serverErrorf("Job %s: Resource %s does not exist in environment %s.", job, resource, name)
	}
	return serverErrorf("Job %s: Environment %s could not be found. The environment does not exist or has not been authorized for use.", job, name)
}

// checkStrategy checks the options of the strategy of a deployment, then that
// it has a deploy hook and that each hook has steps.
func checkStrategy(strategy *yaml.Node) error {
	kind, body := strategyKind(strategy)
	if body == nil {
		return nil
	}
	var errs errList
	if m := child(body, "maxParallel"); kind == "rolling" && m != nil {
		errs.add(checkMaxParallel(m.Value))
	}
	if increments := child(body, "increments"); kind == "canary" && increments != nil {
		errs.add(checkIncrements(increments.Content))
	}
	if child(body, "deploy") == nil {
		errs.add(serverErrorf("Deployment strategy should contain life cycle hook of type 'Deploy'"))
	}
	for _, h := range hooks(strategy) {
		if child(h.value, "steps") == nil {
			errs.add(serverErrorf("Deployment life cycle hook of type %s must contain steps to be run as part of the hook.", cmp.Or(hookNames[h.name], onHookNames[h.name])))
		}
	}
	return errs.err()
}

// checkMaxParallel checks how many a rolling strategy runs at once: a positive
// integer, or a percentage from 1 to 100.
func checkMaxParallel(s string) error {
	if p, ok := strings.CutSuffix(s, "%"); ok {
		if n, ok := int32Value(p); !ok || n < 1 || n > 100 {
			return serverErrorf("Percentage rolling option should be within 1 to 100. Provided maxParallel '%s' is not valid", s)
		}
		return nil
	}
	if n, ok := int32Value(s); !ok || n < 1 {
		return serverErrorf("Rolling value should be positive integer. Provided maxParallel '%s' is not valid", s)
	}
	return nil
}

// checkIncrements checks the increments of a canary strategy: integers below
// 100, each greater than the one before. Each error comes once.
func checkIncrements(items []*yaml.Node) error {
	values := make([]int64, len(items))
	for i, item := range items {
		n, ok := int32Value(item.Value)
		if !ok {
			return serverErrorf("Failed to parse canary strategy increments. Ensure increments input is an array of integers. For e.g.: [ 10, 20 ]")
		}
		values[i] = n
	}
	var errs errList
	if slices.ContainsFunc(values, func(n int64) bool { return n >= 100 }) {
		errs.add(serverErrorf("Canary strategy increments should contain a value less than 100."))
	}
	for i := 1; i < len(values); i++ {
		if values[i] <= values[i-1] {
			errs.add(serverErrorf("Canary strategy increments should be in strictly increasing order. For e.g.: inputs like [ 10, 10 ] (or) [ 20, 10 ] are invalid"))
			break
		}
	}
	return errs.err()
}

// macroRE is a macro, $(name), the name without spaces.
var macroRE = regexp.MustCompile(`\$\(([^()\s]+)\)`)

// environmentMacros returns what replaces the macros in the name of an
// environment, as the server does before it looks the environment up: the
// variables of the server and those of the root of the pipeline, not of a stage
// or a job; names in any case; a macro of no variable stays as it is. The
// macros in each value are replaced once, from the values as written, before
// those of the name are; a value that is a whole $[ ] is evaluated. The
// variables of a group count where it is, a secret one as "", but in a $[ ],
// where what the server makes of it isn't known. With a group the
// organization isn't known to have, a macro left may be one of its.
func (env *Env) environmentMacros(variables *yaml.Node) func(string) (string, error) {
	written := map[string]string{} // by folded name
	for name, value := range env.System {
		written[expr.FoldKey(name)] = value
	}
	var order []string   // the names of the pipeline's variables
	unknown := false     // a value azplint doesn't know: of a group, or a $[ ] beside a secret
	var secrets []string // the secret variables of the groups
	for _, item := range items(variables) {
		name, value := child(item, "name"), child(item, "value")
		if group := child(item, "group"); group != nil {
			known, ok := env.Organization.variableGroup(group.Value)
			unknown = unknown || !ok
			for name, value := range known.Variables {
				written[expr.FoldKey(name)] = value
			}
			for _, name := range known.Secrets {
				written[expr.FoldKey(name)] = ""
				secrets = append(secrets, name)
			}
		}
		if name != nil && value != nil {
			written[expr.FoldKey(name.Value)] = value.Value
			order = append(order, name.Value)
		}
	}
	values := map[string]string{}
	for name, value := range written {
		values[name] = replaceMacros(value, written)
	}
	// What a $[ ] makes of a secret isn't known: its macro stays.
	for _, name := range order {
		value := strings.ToLower(values[expr.FoldKey(name)])
		if isRuntime(value) && slices.ContainsFunc(secrets, func(secret string) bool { return strings.Contains(value, strings.ToLower(secret)) }) {
			delete(values, expr.FoldKey(name))
			unknown = true
		}
	}
	env.evaluateRuntimeValues(values, order)
	return func(s string) (string, error) {
		s = replaceMacros(s, values)
		if unknown && macroRE.MatchString(s) {
			return s, notImplemented("a macro in the name of an environment that a group of variables may give")
		}
		return s, nil
	}
}

// replaceMacros replaces the macros in s with values, by folded name.
func replaceMacros(s string, values map[string]string) string {
	if !strings.Contains(s, "$(") {
		return s
	}
	return macroRE.ReplaceAllStringFunc(s, func(m string) string {
		if v, ok := values[expr.FoldKey(m[2:len(m)-1])]; ok {
			return v
		}
		return m
	})
}

// evaluateRuntimeValues evaluates the values of the variables named that are a
// whole $[ ], with the values of the others.
func (env *Env) evaluateRuntimeValues(values map[string]string, names []string) {
	vars := expr.NewVariables()
	for name, value := range values { // the server's, the groups' and the pipeline's
		vars.Set(name, expr.Str(value))
	}
	for _, name := range names {
		value := values[expr.FoldKey(name)]
		if !isRuntime(value) {
			continue
		}
		e, err := parseRuntimeVariable(value)
		if err != nil {
			continue
		}
		v, err := e.Evaluate(&expr.Context{NamedValues: map[string]expr.Value{"variables": expr.ObjectOf(vars)}})
		if err != nil {
			continue
		}
		if s, ok := v.AsString(); ok {
			values[expr.FoldKey(name)] = s
		}
	}
}

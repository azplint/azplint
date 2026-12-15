package template

import (
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Readers of stages and jobs. Like steps, each is a mapping whose first key
// says what it is; the keys are written in the order of the file.

// expandJobs expands a list of stages or jobs. Each has variables of its own
// (withOwnVariables), and the jobs of a stage those of the stage too.
//
// A whole expression can give the list, or an item or a list of items in it:
// what it gives is expanded the same way.
func (env *Env) expandJobs(n *yaml.Node, stages bool) (*yaml.Node, error) {
	if v, ok := env.evaluateCollection(n); ok {
		n = v
	}
	if n.Kind != yaml.SequenceNode {
		return env.expand(n) // which readList refuses
	}
	env.step()
	section := "jobs"
	if stages {
		section = "stages"
	}
	return env.inList(section).expandItems(n, func(env *Env, item *yaml.Node) (*yaml.Node, error) {
		if v, ok := env.evaluateCollection(item); ok {
			item = v
		}
		if item.Kind == yaml.SequenceNode {
			return env.expandJobs(item, stages) // its items go in its place
		}
		if item.Kind != yaml.MappingNode {
			return env.expand(item)
		}
		env = env.withOwnVariables()
		env.step()
		return env.expandPairs(item, func(env *Env, key string, value *yaml.Node) (*yaml.Node, error) {
			switch {
			case key == "variables":
				env.step()
				out, err := env.variables(value, true)
				if out == nil {
					out = sequenceNode()
				}
				return env.made(out), err
			case key == "jobs" && stages:
				return env.expandJobs(value, false)
			case key == "steps" && !stages:
				return env.inList("steps").expand(value)
			}
			return env.expand(value)
		})
	})
}

// evaluateCollection evaluates a scalar that is a whole expression which gives
// a mapping or a sequence. If it gives anything else, or fails, ok is false
// and expand evaluates it again.
func (env *Env) evaluateCollection(n *yaml.Node) (v *yaml.Node, ok bool) {
	if n.Kind != yaml.ScalarNode {
		return nil, false
	}
	v, err := env.evaluate(n)
	return v, err == nil && v.Kind != yaml.ScalarNode
}

// readStages reads a list of stages.
func (env *Env) readStages(n *yaml.Node) (*yaml.Node, error) {
	kinds := map[string]readPair{"stage": env.stageProperty}
	return env.readList(n, func(item *yaml.Node) (*yaml.Node, error) {
		return env.readFirstKey(item, kinds)
	})
}

// readJobs reads a list of jobs.
func (env *Env) readJobs(n *yaml.Node) (*yaml.Node, error) {
	kinds := map[string]readPair{"job": env.jobProperty, "deployment": env.deploymentProperty, "phase": env.phaseProperty}
	return env.readList(n, func(item *yaml.Node) (*yaml.Node, error) {
		job, err := env.readFirstKey(item, kinds)
		if err == nil && job != nil && job.Content[0].Value == "phase" { // the old form
			return env.phaseToJob(job)
		}
		return job, err
	})
}

// readList reads a list, each item with read.
func (env *Env) readList(n *yaml.Node, read func(item *yaml.Node) (*yaml.Node, error)) (*yaml.Node, error) {
	if err := env.expectSequence(n); err != nil {
		return nil, err
	}
	out := sequenceNode()
	var errs errList
	for _, item := range n.Content {
		if item.Kind == yaml.MappingNode && len(item.Content) > 0 && env.stands(item.Content[0], true) {
			continue // - ${{ if … }}: before anything is evaluated
		}
		v, err := read(item)
		errs.add(err)
		out.Content = append(out.Content, v)
	}
	return out, errs.err()
}

// readPair reads the value of a key of a mapping.
type readPair = func(key, value *yaml.Node) (*yaml.Node, error)

// readFirstKey reads a mapping whose first key says what it is. kinds has the
// reader of the values for each first key there can be.
func (env *Env) readFirstKey(n *yaml.Node, kinds map[string]readPair) (*yaml.Node, error) {
	if err := env.expectMapping(n); err != nil {
		return nil, err
	}
	if len(n.Content) == 0 {
		return nil, env.errorf(n, msgExpectedPair)
	}
	first := n.Content[0]
	if err := env.notLiteral(first); err != nil {
		return nil, err
	}
	switch {
	case first.Value == "template" && env.before:
		return env.checkTemplateRef(n)
	case first.Value == "template" && env.parameter && kinds["stage"] != nil:
		return env.checkTemplateValue(n, "stages")
	case first.Value == "template" && env.parameter && kinds["job"] != nil:
		return env.checkTemplateValue(n, "jobs")
	case first.Value == "template":
		return nil, notImplemented("a template here") // expand puts what it gives in its place
	case kinds[first.Value] == nil:
		return nil, env.errorf(first, msgUnexpectedValue, first.Value)
	}
	return env.readMapping(n, kinds[first.Value])
}

func (env *Env) jobProperty(key, value *yaml.Node) (*yaml.Node, error) {
	switch key.Value {
	case "job":
		return env.readText(value, false)
	case "steps":
		return env.readSteps(value)
	case "strategy":
		return env.readStrategy(value)
	}
	return env.commonJobProperty(key, value)
}

// commonJobProperty reads a key that jobs and deployments both have.
func (env *Env) commonJobProperty(key, value *yaml.Node) (*yaml.Node, error) {
	switch key.Value {
	case "displayName", "condition":
		return env.readText(value, false)
	case "continueOnError", "timeoutInMinutes", "cancelTimeoutInMinutes":
		return env.readText(value, true) // checked once the pipeline is expanded
	case "dependsOn":
		return env.readDependsOn(value)
	case "variables":
		return env.readJobVariables(value)
	case "workspace":
		return env.readMapping(value, func(key, value *yaml.Node) (*yaml.Node, error) {
			if key.Value != "clean" {
				return nil, env.errorf(key, msgUnexpectedValue, key.Value)
			}
			return env.readText(value, false)
		})
	case "templateContext":
		return env.readTemplateContext(value)
	case "pool":
		return env.readPool(value)
	case "container":
		return env.readContainer(value)
	case "services":
		return env.readServices(value, true)
	case "uses":
		return env.readUses(value)
	}
	return nil, env.errorf(key, msgUnexpectedValue, key.Value)
}

func (env *Env) stageProperty(key, value *yaml.Node) (*yaml.Node, error) {
	switch key.Value {
	case "stage", "displayName", "condition", "group":
		return env.readText(value, false)
	case "dependsOn":
		return env.readDependsOn(value)
	case "variables":
		return env.readJobVariables(value)
	case "jobs":
		return env.readJobs(value)
	case "lockBehavior":
		return env.readEnum(value, "sequential", "runLatest")
	case "trigger":
		return env.readEnum(value, "manual", "automatic")
	case "isSkippable":
		return env.readBoolean(value)
	case "templateContext":
		return env.readTemplateContext(value)
	case "checks":
		return env.readList(value, func(item *yaml.Node) (*yaml.Node, error) {
			return env.readMapping(item, func(key, value *yaml.Node) (*yaml.Node, error) {
				if key.Value != "type" {
					return nil, env.errorf(key, msgUnexpectedValue, key.Value)
				}
				return env.readEnum(value, "productionReadinessPolicy")
			})
		})
	case "pool":
		return env.readPool(value)
	}
	return nil, env.errorf(key, msgUnexpectedValue, key.Value)
}

// readDependsOn reads what a job or stage depends on: a name, which becomes a
// list of one, or a list of names. An empty name is an empty list.
func (env *Env) readDependsOn(n *yaml.Node) (*yaml.Node, error) {
	if n.Kind == yaml.SequenceNode {
		return env.readTextList(n, false)
	}
	name, err := env.readText(n, false)
	if err != nil || name.Value == "" {
		return sequenceNode(), err
	}
	return sequenceNode(name), nil
}

// readEnum reads one of the values, with case.
func (env *Env) readEnum(n *yaml.Node, values ...string) (*yaml.Node, error) {
	if err := env.expectScalar(n); err != nil {
		return nil, err
	}
	if env.stands(n, false) {
		return nil, errStands
	}
	if err := env.notLiteral(n); err != nil {
		return nil, err
	}
	if !slices.Contains(values, n.Value) {
		return nil, env.errorf(n, msgUnexpectedValue, n.Value)
	}
	return copied(n), nil
}

// readJobVariables reads the variables of a job or a stage. expandJobs has
// read them already, as those of the root are read; those of the value of a
// parameter are read here.
func (env *Env) readJobVariables(n *yaml.Node) (*yaml.Node, error) {
	switch {
	case env.before:
		return nil, env.checkVariablesForm(n)
	case !env.parameter:
		return n, nil
	case n.Kind == yaml.MappingNode: // name: value becomes an item with both
		pairs, err := env.readMapping(n, func(_, value *yaml.Node) (*yaml.Node, error) {
			return env.readText(value, false)
		})
		out := sequenceNode()
		for i := 0; i+1 < len(pairs.Content); i += 2 {
			item := mappingNode()
			add(item, plain("name"), pairs.Content[i])
			add(item, plain("value"), pairs.Content[i+1])
			out.Content = append(out.Content, item)
		}
		return out, err
	}
	kinds := map[string]readPair{
		"name": func(key, value *yaml.Node) (*yaml.Node, error) {
			switch key.Value {
			case "name":
				return env.readText(value, true)
			case "value":
				return env.readText(value, false)
			case "readonly":
				return env.readBoolean(value)
			}
			return nil, env.errorf(key, msgUnexpectedValue, key.Value)
		},
		"group": func(key, value *yaml.Node) (*yaml.Node, error) {
			if key.Value != "group" {
				return nil, env.errorf(key, msgUnexpectedValue, key.Value)
			}
			return env.readText(value, true)
		},
	}
	return env.readList(n, func(item *yaml.Node) (*yaml.Node, error) {
		if isTemplateRef(item) { // checked here, expanded where it is used
			if _, _, err := env.withParameter(false).openTemplate(item, "parameters", "variables"); err != nil {
				return nil, err
			}
			return copiedAll(item), nil
		}
		return env.readFirstKey(item, kinds)
	})
}

// readTemplateContext reads a mapping of anything, kept as it is but with every
// scalar a string. Its keys can't be empty.
func (env *Env) readTemplateContext(n *yaml.Node) (*yaml.Node, error) {
	return env.readMapping(n, func(key, value *yaml.Node) (*yaml.Node, error) {
		if key.Value == "" {
			return nil, env.errorf(key, msgUnexpectedValue, "")
		}
		return env.asIs(value), nil
	})
}

// asIs returns a value taken as it is, every scalar a string. A reader of a
// literal value doesn't meet the expressions in it (Env.unmet).
func (env *Env) asIs(n *yaml.Node) *yaml.Node {
	if env.literal {
		env.unmet = true
	}
	return copiedAll(n)
}

// copiedAll is copied for a node and everything under it.
func copiedAll(n *yaml.Node) *yaml.Node {
	if n.Kind == yaml.ScalarNode {
		return copied(n)
	}
	out := &yaml.Node{Kind: n.Kind, Tag: n.Tag, Alias: n}
	for _, c := range n.Content {
		out.Content = append(out.Content, copiedAll(c))
	}
	return out
}

// readPool reads a pool: a name, which becomes "name: name", or a mapping. Keys
// other than these are kept as they are.
func (env *Env) readPool(n *yaml.Node) (*yaml.Node, error) {
	if n.Kind == yaml.ScalarNode {
		return env.readNamed(n, "name")
	}
	return env.readMapping(n, func(key, value *yaml.Node) (*yaml.Node, error) {
		switch key.Value {
		case "name", "vmImage":
			return env.readText(value, true)
		case "demands":
			return env.readDemands(value)
		}
		return env.asIs(value), nil
	})
}

// readDemands reads the demands of a pool: one, which becomes a list of one,
// or a list.
func (env *Env) readDemands(n *yaml.Node) (*yaml.Node, error) {
	if n.Kind == yaml.ScalarNode {
		demand, err := env.readDemand(n)
		return sequenceNode(demand), err
	}
	return env.readList(n, env.readDemand)
}

// demandRE is the form of a demand: a name, or a name, -equals and a value.
var demandRE = regexp.MustCompile(`^\S+$|^\S+\s+-equals\s(.*)`)

func (env *Env) readDemand(n *yaml.Node) (*yaml.Node, error) {
	demand, err := env.readText(n, true)
	if err != nil || env.stands(n, false) {
		return demand, err
	}
	m := demandRE.FindStringSubmatch(demand.Value)
	if m == nil {
		return nil, env.errorf(n, "Invalid demand '%s'. The demand should be in the format '<NAME>' to test existence, and '<NAME> -equals <VALUE>' to test for a specific value. For example, 'VISUALSTUDIO' or 'agent.os -equals Windows_NT'.", demand.Value)
	}
	if len(strings.Fields(demand.Value)) > 1 && strings.TrimSpace(m[1]) == "" {
		// A value of whitespace: the server fails, and names no place.
		return nil, serverErrorf("The string must have at least one character.\nParameter name: value")
	}
	return demand, nil
}

// readContainer reads the container a job runs in: the alias of a container
// resource, which becomes "alias: alias", or a container of its own.
func (env *Env) readContainer(n *yaml.Node) (*yaml.Node, error) {
	if n.Kind == yaml.ScalarNode {
		return env.readNamed(n, "alias")
	}
	if child(n, "alias") != nil { // the form that a name becomes
		return env.readMapping(n, func(key, value *yaml.Node) (*yaml.Node, error) {
			if key.Value != "alias" {
				return nil, env.errorf(key, msgUnexpectedValue, key.Value)
			}
			return env.readText(value, false)
		})
	}
	return env.readMapping(n, env.containerProperty)
}

// containerProperty reads a key of a container, of a job or of resources.
func (env *Env) containerProperty(key, value *yaml.Node) (*yaml.Node, error) {
	switch key.Value {
	case "image":
		return env.readText(value, false)
	case "options", "endpoint":
		return env.readExprText(value)
	case "env":
		return env.readStringMap(value)
	case "ports", "volumes":
		return env.readList(value, env.readExprText)
	case "mapDockerSocket":
		return env.readBoolean(value)
	case "mountReadOnly":
		return env.readMountReadOnly(value)
	}
	return nil, env.errorf(key, msgUnexpectedValue, key.Value)
}

// readExprText reads a string that can hold an expression also where no other
// value can, such as in the container of the root: it is evaluated in its
// place.
func (env *Env) readExprText(n *yaml.Node) (*yaml.Node, error) {
	if !env.literal || !hasExpression(n) {
		return env.readText(n, false)
	}
	if env.checking {
		return copied(n), nil // it stands for its value
	}
	v, err := env.evaluate(n)
	if err != nil {
		return nil, err
	}
	return env.readText(v, false)
}

// readMountReadOnly reads which folders a container mounts read-only.
func (env *Env) readMountReadOnly(n *yaml.Node) (*yaml.Node, error) {
	return env.readMapping(n, func(key, value *yaml.Node) (*yaml.Node, error) {
		switch key.Value {
		case "work", "externals", "tools", "tasks":
			return env.readBoolean(value)
		}
		return nil, env.errorf(key, msgUnexpectedValue, key.Value)
	})
}

// readServices reads the containers a job uses as services, by name. In a job
// a name can't be empty.
func (env *Env) readServices(n *yaml.Node, nonEmptyNames bool) (*yaml.Node, error) {
	return env.readMapping(n, func(key, value *yaml.Node) (*yaml.Node, error) {
		if nonEmptyNames && key.Value == "" {
			return nil, env.errorf(key, msgUnexpectedValue, "")
		}
		return env.readContainer(value)
	})
}

// readStrategy reads how a job runs more than once: a matrix, or a number of
// parallel runs. It can be empty.
func (env *Env) readStrategy(n *yaml.Node) (*yaml.Node, error) {
	if n.Kind == yaml.MappingNode && len(n.Content) == 0 {
		return mappingNode(), nil
	}
	if err := env.expectMapping(n); err != nil {
		return nil, err
	}
	first := n.Content[0]
	if env.stands(first, true) {
		return nil, errStands
	}
	allowed := []string{"matrix", "maxParallel"}
	switch first.Value {
	case "matrix", "maxParallel":
	case "parallel":
		allowed = []string{"parallel"}
	default:
		return nil, env.errorf(first, msgUnexpectedValue, first.Value)
	}
	return env.readMapping(n, func(key, value *yaml.Node) (*yaml.Node, error) {
		switch {
		case !slices.Contains(allowed, key.Value):
			return nil, env.errorf(key, msgUnexpectedValue, key.Value)
		case key.Value == "matrix":
			return env.readMatrix(value)
		}
		return env.readText(value, true)
	})
}

// readMatrix reads a matrix: legs by name, each with its variables, or a $[ ]
// expression that gives them.
func (env *Env) readMatrix(n *yaml.Node) (*yaml.Node, error) {
	if n.Kind == yaml.ScalarNode {
		return env.readText(n, true)
	}
	return env.readMapping(n, func(key, value *yaml.Node) (*yaml.Node, error) {
		if key.Value == "" {
			return nil, env.errorf(key, msgUnexpectedValue, "")
		}
		return env.readStringMap(value)
	})
}

// readUses reads the repositories and pools a job says it uses.
func (env *Env) readUses(n *yaml.Node) (*yaml.Node, error) {
	return env.readMapping(n, func(key, value *yaml.Node) (*yaml.Node, error) {
		switch key.Value {
		case "repositories":
			return env.readTextList(value, false)
		case "pools":
			return env.readTextList(value, true)
		}
		return nil, env.errorf(key, msgUnexpectedValue, key.Value)
	})
}

// deploymentProperty reads a key of a deployment: a job that runs the hooks of
// its strategy, in an environment.
func (env *Env) deploymentProperty(key, value *yaml.Node) (*yaml.Node, error) {
	switch key.Value {
	case "deployment":
		return env.readText(value, false)
	case "environment":
		return env.readEnvironment(value)
	case "strategy":
		return env.readDeploymentStrategy(value)
	}
	return env.commonJobProperty(key, value)
}

// readEnvironment reads the environment of a deployment: a name, which becomes
// "name: name", or a mapping.
func (env *Env) readEnvironment(n *yaml.Node) (*yaml.Node, error) {
	if n.Kind == yaml.ScalarNode {
		return env.readNamed(n, "name")
	}
	return env.readMapping(n, func(key, value *yaml.Node) (*yaml.Node, error) {
		switch key.Value {
		case "name", "resourceName", "resourceType", "resourceId", "tags":
			return env.readText(value, true)
		}
		return nil, env.errorf(key, msgUnexpectedValue, key.Value)
	})
}

// readDeploymentStrategy reads how a deployment runs: once, rolling or canary,
// each with its hooks. It can be empty.
func (env *Env) readDeploymentStrategy(n *yaml.Node) (*yaml.Node, error) {
	if n.Kind == yaml.MappingNode && len(n.Content) == 0 {
		return mappingNode(), nil
	}
	if err := env.expectMapping(n); err != nil {
		return nil, err
	}
	first := n.Content[0]
	if env.stands(first, true) {
		return nil, errStands
	}
	if !slices.Contains([]string{"runOnce", "rolling", "canary"}, first.Value) {
		return nil, env.errorf(first, msgUnexpectedValue, first.Value)
	}
	return env.readMapping(n, func(key, value *yaml.Node) (*yaml.Node, error) {
		if key.Value != first.Value {
			return nil, env.errorf(key, msgUnexpectedValue, key.Value)
		}
		return env.readHooks(value, first.Value)
	})
}

// hookNames are the hooks of a deployment strategy, with their names in the
// server's messages; onHookNames are those under on.
var (
	hookNames   = map[string]string{"preDeploy": "PreDeploy", "deploy": "Deploy", "routeTraffic": "RouteTraffic", "postRouteTraffic": "PostRouteTraffic"}
	onHookNames = map[string]string{"failure": "OnFailure", "success": "OnSuccess"}
)

// readHooks reads the hooks of a strategy of the given kind, and its options.
func (env *Env) readHooks(n *yaml.Node, kind string) (*yaml.Node, error) {
	return env.readMapping(n, func(key, value *yaml.Node) (*yaml.Node, error) {
		switch {
		case key.Value == "on":
			return env.readMapping(value, func(key, value *yaml.Node) (*yaml.Node, error) {
				if onHookNames[key.Value] == "" {
					return nil, env.errorf(key, msgUnexpectedValue, key.Value)
				}
				return env.readHook(value)
			})
		case hookNames[key.Value] != "":
			return env.readHook(value)
		case kind == "rolling" && key.Value == "maxParallel":
			return env.readText(value, true)
		case kind == "canary" && key.Value == "increments":
			return env.readTextList(value, true)
		}
		return nil, env.errorf(key, msgUnexpectedValue, key.Value)
	})
}

// readHook reads a hook: its steps, and the pool they run in.
func (env *Env) readHook(n *yaml.Node) (*yaml.Node, error) {
	return env.readMapping(n, func(key, value *yaml.Node) (*yaml.Node, error) {
		switch key.Value {
		case "steps":
			return env.readSteps(value)
		case "pool":
			return env.readPool(value)
		}
		return nil, env.errorf(key, msgUnexpectedValue, key.Value)
	})
}

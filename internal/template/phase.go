package template

import (
	"go.yaml.in/yaml/v3"
)

// The old forms of jobs: phases in place of jobs, phase in place of job, and
// queue or server in place of a pool. The server writes them as jobs.

// readPhases reads the old name of jobs, whose items can only be phases, but
// for the jobs that a template gives.
func (env *Env) readPhases(n *yaml.Node) (*yaml.Node, error) {
	kinds := map[string]readPair{"phase": env.phaseProperty}
	return env.readList(n, func(item *yaml.Node) (*yaml.Node, error) {
		if _, ok := env.shared.fileOf[item]; ok {
			jobs, err := env.readJobs(sequenceNode(item))
			if err != nil {
				return nil, err
			}
			return jobs.Content[0], nil
		}
		phase, err := env.readFirstKey(item, kinds)
		if err != nil || phase == nil {
			return nil, err
		}
		return env.phaseToJob(phase)
	})
}

// phaseProperty reads a key of a phase.
func (env *Env) phaseProperty(key, value *yaml.Node) (*yaml.Node, error) {
	switch key.Value {
	case "phase", "displayName", "condition":
		return env.readText(value, false)
	case "continueOnError":
		return env.readText(value, true)
	case "dependsOn":
		return env.readDependsOn(value)
	case "variables":
		return env.readJobVariables(value)
	case "steps":
		return env.readSteps(value)
	case "queue", "server":
		return env.readPhaseTarget(key.Value, value)
	}
	return nil, env.errorf(key, msgUnexpectedValue, key.Value)
}

// phaseToJob makes a phase, read, a job: "job: name", then its keys in the
// order written, with its queue or server in place of the keys of the job they
// give. A phase has one of them at most.
func (env *Env) phaseToJob(phase *yaml.Node) (*yaml.Node, error) {
	if env.before {
		return phase, nil // checked only
	}
	out := mappingNode()
	out.Line, out.Column, out.Alias = phase.Line, phase.Column, phase
	add(out, plain("job"), phase.Content[1])
	var errs errList
	target := false
	for i := 2; i+1 < len(phase.Content); i += 2 {
		key, value := phase.Content[i], phase.Content[i+1]
		if key.Value != "queue" && key.Value != "server" {
			add(out, key, value)
			continue
		}
		if target {
			errs.add(env.errorf(key, msgUnexpectedValue, key.Value))
			continue
		}
		target = true
		out.Content = append(out.Content, value.Content...)
	}
	return out, errs.err()
}

// readPhaseTarget reads the queue or the server of a phase, or of the root,
// and returns the keys of the job it stands for. A queue is the name of a pool,
// or a mapping; an empty one gives no pool.
func (env *Env) readPhaseTarget(kind string, n *yaml.Node) (*yaml.Node, error) {
	out := mappingNode()
	if n.Kind == yaml.ScalarNode {
		name, err := env.readText(n, false)
		if err != nil {
			return nil, err
		}
		if kind == "server" {
			add(out, plain("pool"), serverPool())
		} else if name.Value != "" {
			pool := mappingNode()
			add(pool, plain("name"), name)
			add(out, plain("pool"), pool)
		}
		return out, nil
	}
	read, err := env.readMapping(n, func(key, value *yaml.Node) (*yaml.Node, error) {
		switch key.Value {
		case "cancelTimeoutInMinutes", "parallel", "timeoutInMinutes":
			return env.readText(value, true)
		case "matrix":
			return env.readMatrix(value)
		}
		if kind == "queue" {
			switch key.Value {
			case "container":
				return env.readText(value, true)
			case "name":
				return env.readText(value, false)
			case "demands":
				return env.readDemands(value)
			case "workspace":
				return env.readMapping(value, func(key, value *yaml.Node) (*yaml.Node, error) {
					if key.Value != "clean" {
						return nil, env.errorf(key, msgUnexpectedValue, key.Value)
					}
					return env.readText(value, false)
				})
			}
		}
		return nil, env.errorf(key, msgUnexpectedValue, key.Value)
	})
	if err != nil {
		return nil, err
	}
	for _, key := range []string{"timeoutInMinutes", "cancelTimeoutInMinutes"} {
		if v := child(read, key); v != nil {
			add(out, plain(key), v)
		}
	}
	matrix, parallel := child(read, "matrix"), child(read, "parallel")
	switch {
	case matrix != nil:
		strategy := mappingNode()
		add(strategy, plain("matrix"), matrix)
		if parallel != nil {
			add(strategy, plain("maxParallel"), parallel)
		}
		add(out, plain("strategy"), strategy)
	case parallel != nil:
		strategy := mappingNode()
		add(strategy, plain("parallel"), parallel)
		add(out, plain("strategy"), strategy)
	}
	if kind == "server" {
		add(out, plain("pool"), serverPool())
		return out, nil
	}
	name, demands := child(read, "name"), child(read, "demands")
	if name != nil && name.Value == "" {
		name = nil
	}
	if name != nil || demands != nil {
		pool := mappingNode()
		if name != nil {
			add(pool, plain("name"), name)
		}
		if demands != nil {
			add(pool, plain("demands"), demands)
		}
		add(out, plain("pool"), pool)
	}
	if c := child(read, "container"); c != nil {
		container := mappingNode()
		add(container, plain("alias"), c)
		add(out, plain("container"), container)
	}
	if w := child(read, "workspace"); w != nil {
		add(out, plain("workspace"), w)
	}
	return out, nil
}

// serverPool is the pool of a job that runs on the server.
func serverPool() *yaml.Node {
	pool := mappingNode()
	add(pool, plain("name"), plain("server"))
	return pool
}

package template

import (
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// stepKind is a kind of step, named by the first key of the step. The server
// writes it as a task: "script: echo" becomes the task CmdLine@2 with the
// input "script: echo".
type stepKind struct {
	task string
	// before and after are inputs that every step of the kind gets, before
	// and after its script.
	before, after [][2]string
	// inputs are the keys of the step that become inputs of the task.
	inputs []string
	// sorted: the inputs are written in the order of the list above, and
	// empty ones are left out. Otherwise they are written as in the file.
	sorted bool
}

var (
	inline           = [][2]string{{"targetType", "inline"}}
	powershellInputs = []string{"errorActionPreference", "failOnStderr", "ignoreLASTEXITCODE", "workingDirectory"}
)

var stepKinds = map[string]stepKind{
	"script":     {task: "CmdLine@2", inputs: []string{"failOnStderr", "workingDirectory"}, sorted: true},
	"bash":       {task: "Bash@3", before: inline, inputs: []string{"failOnStderr", "workingDirectory"}, sorted: true},
	"powershell": {task: "PowerShell@2", before: inline, inputs: powershellInputs},
	"pwsh":       {task: "PowerShell@2", before: inline, after: [][2]string{{"pwsh", "true"}}, inputs: powershellInputs},
}

// readSteps reads a list of steps and returns it as the server writes it.
func (env *Env) readSteps(n *yaml.Node) (*yaml.Node, error) {
	if err := env.expectSequence(n); err != nil {
		return nil, err
	}
	out := sequenceNode()
	var errs errList
	for _, item := range n.Content {
		step, err := env.readStep(item)
		errs.add(err)
		out.Content = append(out.Content, step)
	}
	return out, errs.err()
}

func (env *Env) readStep(n *yaml.Node) (*yaml.Node, error) {
	if err := env.expectMapping(n); err != nil {
		return nil, err
	}
	if len(n.Content) == 0 {
		return nil, env.errorf(n, "Expected at least one key-value pair in the mapping")
	}
	first, script := n.Content[0], n.Content[1]
	kind, ok := stepKinds[first.Value]
	if !ok {
		return nil, env.errorf(first, msgUnexpectedValue, first.Value)
	}
	if err := env.expectScalar(script); err != nil {
		return nil, err
	}

	out := mappingNode()
	add(out, plain("task"), plain(kind.task))
	inputs := map[string]*yaml.Node{}
	var order []string // of the inputs in the file
	seen := keySet{}
	seen.add(first.Value)
	var errs errList
	for i := 2; i+1 < len(n.Content); i += 2 {
		key, value := n.Content[i], n.Content[i+1]
		switch {
		case !seen.add(key.Value):
			errs.add(env.errorf(key, msgAlreadyDefined, key.Value))
		case slices.Contains(kind.inputs, key.Value):
			errs.add(env.expectScalar(value))
			inputs[key.Value] = copied(value)
			order = append(order, key.Value)
		default:
			property, err := env.readProperty(key, value)
			errs.add(err)
			add(out, copied(key), property)
		}
	}
	if err := errs.err(); err != nil {
		return nil, err
	}

	if kind.sorted {
		order = kind.inputs
	}
	taskInputs := mappingNode()
	addAll(taskInputs, kind.before)
	add(taskInputs, plain("script"), copied(script))
	addAll(taskInputs, kind.after)
	for _, name := range order {
		if input := inputs[name]; input != nil && !(kind.sorted && input.Value == "") {
			add(taskInputs, plain(name), input)
		}
	}
	add(out, plain("inputs"), taskInputs)
	return out, nil
}

func addAll(m *yaml.Node, pairs [][2]string) {
	for _, p := range pairs {
		add(m, plain(p[0]), plain(p[1]))
	}
}

// readProperty reads a property that every kind of step has.
func (env *Env) readProperty(key, value *yaml.Node) (*yaml.Node, error) {
	switch key.Value {
	case "displayName":
		return copied(value), env.expectScalar(value)
	case "continueOnError", "enabled":
		return env.readBoolean(value)
	case "env":
		return env.readStringMap(value)
	}
	return nil, env.errorf(key, msgUnexpectedValue, key.Value)
}

// readBoolean reads a boolean: true and false, in any case, stay as they are;
// yes, y, on and no, n, off become true and false.
func (env *Env) readBoolean(n *yaml.Node) (*yaml.Node, error) {
	if err := env.expectScalar(n); err != nil {
		return nil, err
	}
	switch strings.ToLower(n.Value) {
	case "true", "false":
		return copied(n), nil
	case "yes", "y", "on":
		return plain("true"), nil
	case "no", "n", "off":
		return plain("false"), nil
	}
	return nil, env.errorf(n, msgUnexpectedValue, n.Value)
}

// readStringMap reads a mapping of strings, such as env.
func (env *Env) readStringMap(n *yaml.Node) (*yaml.Node, error) {
	if err := env.expectMapping(n); err != nil {
		return nil, err
	}
	out := mappingNode()
	seen := keySet{}
	var errs errList
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, value := n.Content[i], n.Content[i+1]
		if !seen.add(key.Value) {
			errs.add(env.errorf(key, msgAlreadyDefined, key.Value))
			continue
		}
		errs.add(env.expectScalar(value))
		add(out, copied(key), copied(value))
	}
	return out, errs.err()
}

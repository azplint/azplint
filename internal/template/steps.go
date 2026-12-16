package template

import (
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/tasks"
)

// stepKind is a kind of step, named by the first key of the step. The server
// writes it as a task: "script: echo" becomes the task CmdLine@2 with the
// input "script: echo".
type stepKind struct {
	task string
	// input is the input that the value of the first key becomes.
	input string
	// before and after are inputs that every step of the kind gets, before
	// and after that one.
	before, after [][2]string
	// inputs are the other keys of the step that become inputs, and rename
	// the names of those inputs that differ from the key.
	inputs []string
	rename map[string]string
	// sorted: the inputs are written in the order of the list above, not of
	// the file.
	sorted bool
	// dropEmpty: empty inputs are left out.
	dropEmpty bool
	// nonEmpty: the value of the first key can't be empty; nonEmptyInputs:
	// the inputs can't either.
	nonEmpty, nonEmptyInputs bool
	// noTask: the step is no task; it keeps its first key.
	noTask bool
	// moreInputs: the step also takes inputs from an inputs mapping, of which
	// only those in inputs are kept, in any case.
	moreInputs bool
	// canBeNone: with the value none the step never runs.
	canBeNone bool
	// dropProperties: the properties every step has are checked, but not
	// written.
	dropProperties bool
}

var (
	inline           = [][2]string{{"targetType", "inline"}}
	scriptInputs     = []string{"failOnStderr", "workingDirectory"}
	powershellInputs = []string{"errorActionPreference", "failOnStderr", "ignoreLASTEXITCODE", "workingDirectory"}
	checkoutInputs   = []string{
		"clean", "fetchDepth", "fetchFilter", "fetchTags", "lfs", "path", "persistCredentials",
		"sparseCheckoutDirectories", "sparseCheckoutPatterns", "submodules", "workspaceRepo",
	}
	artifactName = map[string]string{"artifact": "artifactName"}
)

// stepKinds are the kinds of steps that become a task. A step of kind task is
// read by readTask.
var stepKinds = map[string]stepKind{
	"script":     {task: "CmdLine@2", input: "script", inputs: scriptInputs, sorted: true, dropEmpty: true},
	"bash":       {task: "Bash@3", input: "script", before: inline, inputs: scriptInputs, sorted: true, dropEmpty: true},
	"powershell": {task: "PowerShell@2", input: "script", before: inline, inputs: powershellInputs},
	"pwsh":       {task: "PowerShell@2", input: "script", before: inline, after: [][2]string{{"pwsh", "true"}}, inputs: powershellInputs},
	"checkout":   {task: tasks.CheckoutID + "@1", input: "repository", inputs: checkoutInputs, canBeNone: true},
	"download": {
		task: tasks.DownloadID + "@1", input: "alias", inputs: []string{"artifact", "patterns"},
		nonEmpty: true, nonEmptyInputs: true, canBeNone: true,
	},
	// Steps that download what resources give.
	"downloadBuild": {input: "alias", inputs: []string{"artifact", "path", "patterns"}, nonEmpty: true, noTask: true, moreInputs: true},
	"getPackage":    {input: "alias", inputs: []string{"path"}, nonEmpty: true, noTask: true},
	"publish": {
		task: "ecdc45f6-832d-4ad9-b52b-ee49e94659be@1", input: "path", inputs: []string{"artifact"}, rename: artifactName,
		dropEmpty: true,
	},
	"upload": { // the old name of publish
		task: "ecdc45f6-832d-4ad9-b52b-ee49e94659be@0", input: "targetPath", inputs: []string{"artifact"}, rename: artifactName,
		dropEmpty: true,
	},
	"reviewApp": {task: "ReviewApp@0", input: "resourceName", dropProperties: true},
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
		return nil, env.errorf(n, msgExpectedPair)
	}
	first := n.Content[0]
	if env.stands(first, true) {
		return nil, errStands
	}
	if first.Value == "template" && env.before {
		return env.checkTemplateRef(n)
	}
	if first.Value == "template" && env.parameter {
		return env.checkTemplateValue(n, "steps")
	}
	if first.Value == "template" {
		return nil, notImplemented("a template of steps here") // expand puts what it gives in its place
	}
	if first.Value == "task" {
		return env.readTask(n)
	}
	kind, ok := stepKinds[first.Value]
	if !ok {
		return nil, env.errorf(first, msgUnexpectedValue, first.Value)
	}
	var errs errList
	pairs, start := n.Content, 2
	strayed := false // a mapping wasn't expected: see tokenState
	value, err := env.readText(n.Content[1], kind.nonEmpty)
	switch {
	case madeStray(err, n.Content[1]):
		return nil, errMadeStray
	case env.stray(err, n.Content[1]):
		errs.add(err)
		pairs, start, strayed = n.Content[1].Content, 0, true
		value = plain("")
	case isErrorAt(err, n.Content[1], msgSequenceNotExpected):
		errs.add(err) // the server reads the pairs after it (dfz_lost_seq_then_macro)
		value = plain("")
	case err != nil:
		return nil, err
	}

	out := mappingNode()
	if kind.noTask {
		add(out, copied(first), value)
	} else {
		add(out, plain("task"), plain(kind.task))
	}
	none := kind.canBeNone && strings.EqualFold(value.Value, "none")
	if none {
		add(out, plain("condition"), plain("false"))
	}

	inputs, more := mappingNode(), mappingNode()
	seen := keySet{}
	seen.add(first.Value)
	for i := start; i+1 < len(pairs); i += 2 {
		key, v := pairs[i], pairs[i+1]
		var pairErr error // of the value
		switch {
		case env.stands(key, true):
		case !seen.add(key.Value):
			errs.add(env.errorf(key, msgAlreadyDefined, key.Value))
		case slices.Contains(kind.inputs, key.Value):
			input, err := env.readText(v, kind.nonEmptyInputs)
			errs.add(err)
			pairErr = err
			add(inputs, key, input)
		case kind.moreInputs && key.Value == "inputs":
			m, err := env.readStringMap(v)
			errs.add(err)
			pairErr = err
			if m != nil {
				more = m
			}
		default:
			property, err := env.readProperty(key, v)
			errs.add(err)
			pairErr = err
			if !kind.dropProperties && (!none || key.Value != "condition") {
				add(out, copied(key), property)
			}
		}
		if madeStray(pairErr, v) {
			return nil, errMadeStray
		}
		var stop bool
		if pairs, i, stop = env.nextPairs(pairErr, v, pairs, i, &strayed); stop {
			break
		}
	}
	env.endPairs(strayed)
	if err := errs.err(); err != nil {
		return nil, err
	}
	// An input given both as a property and in inputs, in any case. The
	// server looks only when the step has no other error
	// (cov_download_inputs, cov_download_inputs_case, cov_download_inputs_order).
	for i := 0; i+1 < len(more.Content); i += 2 {
		if k := more.Content[i]; childFold(inputs, k.Value) != nil {
			errs.add(env.errorf(k, msgAlreadyDefined, k.Value))
		}
	}
	if err := errs.err(); err != nil {
		return nil, err
	}
	// Of inputs, the server keeps only the inputs the step has, in any case;
	// the others, alias too, it drops (dfz_download_inputs_alias,
	// dfz_download_inputs_extra, dfz_download_inputs_case).
	all := kind.taskInputs(value, inputs)
	for i := 0; i+1 < len(more.Content); i += 2 {
		if containsFold(kind.inputs, more.Content[i].Value) {
			add(all, more.Content[i], more.Content[i+1])
		}
	}
	add(out, plain("inputs"), all)
	return out, nil
}

// taskInputs builds the inputs of the task a step becomes, from the value of
// its first key and its other inputs.
func (kind stepKind) taskInputs(value, inputs *yaml.Node) *yaml.Node {
	out := mappingNode()
	for _, p := range kind.before {
		add(out, plain(p[0]), plain(p[1]))
	}
	add(out, plain(kind.input), value)
	for _, p := range kind.after {
		add(out, plain(p[0]), plain(p[1]))
	}
	order := kind.inputs
	if !kind.sorted {
		order = keys(inputs)
	}
	for _, key := range order {
		input := child(inputs, key)
		if input == nil || kind.dropEmpty && input.Value == "" {
			continue
		}
		name := key
		if renamed, ok := kind.rename[key]; ok {
			name = renamed
		}
		add(out, plain(name), input)
	}
	return out
}

// readTask reads a step of kind task, which the server writes as it is.
func (env *Env) readTask(n *yaml.Node) (*yaml.Node, error) {
	if _, err := env.readText(n.Content[1], true); err != nil {
		return nil, err // alone, without the errors of the other keys
	}
	return env.readMapping(n, func(key, value *yaml.Node) (*yaml.Node, error) {
		switch key.Value {
		case "task":
			return env.readText(value, true)
		case "inputs":
			return env.readStringMap(value)
		}
		return env.readProperty(key, value)
	})
}

// readProperty reads a property that every kind of step has.
func (env *Env) readProperty(key, value *yaml.Node) (*yaml.Node, error) {
	switch key.Value {
	case "condition", "displayName", "name", "retryCountOnTaskFailure":
		return env.readText(value, false)
	case "timeoutInMinutes":
		return env.readText(value, true)
	case "continueOnError", "enabled":
		return env.readBoolean(value)
	case "env":
		return env.readStringMap(value)
	case "target":
		return env.readTarget(value)
	}
	return nil, env.errorf(key, msgUnexpectedValue, key.Value)
}

// readTarget reads where a step runs: the name of a container, which becomes
// "container: name", or a mapping.
func (env *Env) readTarget(n *yaml.Node) (*yaml.Node, error) {
	if n.Kind != yaml.MappingNode {
		container, err := env.readText(n, true)
		out := mappingNode()
		add(out, plain("container"), container)
		return out, err
	}
	return env.readMapping(n, func(key, value *yaml.Node) (*yaml.Node, error) {
		switch key.Value {
		case "container":
			return env.readText(value, true)
		case "commands":
			return env.readText(value, false)
		case "settableVariables":
			return env.readSettableVariables(value)
		}
		return nil, env.errorf(key, msgUnexpectedValue, key.Value)
	})
}

// readSettableVariables reads the variables a step may set: a list of names,
// or none, which becomes an empty list.
func (env *Env) readSettableVariables(n *yaml.Node) (*yaml.Node, error) {
	out := sequenceNode()
	if n.Kind == yaml.ScalarNode && n.Value == "none" {
		return out, nil
	}
	if err := env.expectSequence(n); err != nil {
		return nil, err
	}
	var errs errList
	for _, item := range n.Content {
		name, err := env.readText(item, true)
		errs.add(err)
		out.Content = append(out.Content, name)
	}
	return out, errs.err()
}

// errMadeStray: what the server reads after a mapping that an expression gives
// in place of a value of a step isn't known. It reads its keys as those of the
// step, and then fails otherwise than after a mapping in the file
// (dfz_lost_obj_property, dfz_lost_tpl_param_obj).
var errMadeStray = notImplemented("a mapping that an expression gives in place of a value of a step")

// madeStray reports whether err says that value, which an expression gave, is
// a mapping that wasn't expected. In the steps that are read, only a value
// that toNode made has Alias set.
func madeStray(err error, value *yaml.Node) bool {
	madeByExpression := value.Alias != nil
	return madeByExpression && isErrorAt(err, value, msgMappingNotExpected)
}

package template

import (
	"slices"

	"go.yaml.in/yaml/v3"
)

// extends at the root of a pipeline: the template's steps, jobs or stages are
// what the pipeline runs. The template can have parameters (a list only), a
// trigger (read, then not used), resources, variables and steps, jobs or
// stages; or extends in place of the variables and those. Variables can be
// defined at one level only, the pipeline's included.

// extendsKeys are the keys a template that is extended can have.
var extendsKeys = []string{"parameters", "trigger", "resources", "variables", "steps", "jobs", "stages", "extends"}

var errVariablesTwice = &Error{File: "__built-in-schema.yml", Line: 40, Col: 11, Err: serverErrorf(msgAlreadyDefined, "variables")}

// extended is what the template a pipeline extends gives it, with the
// templates it extends in turn.
type extended struct {
	section   string     // steps, jobs or stages; "" if none
	items     *yaml.Node // what it runs, read
	variables *yaml.Node // nil if none
	levels    int        // how many of the files define variables
}

// extend expands the template the pipeline extends and puts what it gives in
// the pipeline.
func (env *Env) extend(p *pipeline) error {
	var ext extended
	if err := env.extendsTemplate(p.extends, &ext); err != nil {
		return err
	}
	if p.variables != nil {
		ext.levels++
	}
	// The pipeline's own resources go first.
	for i := 0; i+1 < len(p.out.Content); i += 2 {
		if p.out.Content[i].Value == "resources" {
			pair := []*yaml.Node{p.out.Content[i], p.out.Content[i+1]}
			p.out.Content = append(pair, slices.Delete(p.out.Content, i, i+2)...)
			break
		}
	}
	if ext.levels > 1 {
		return errVariablesTwice
	}
	if p.variables == nil && ext.variables != nil {
		p.variables = ext.variables
		add(p.out, plain("variables"), ext.variables)
	}
	switch ext.section {
	case "steps":
		add(p.job, plain("steps"), ext.items)
		p.stages = sequenceNode(defaultStage(sequenceNode(p.job)))
	case "jobs":
		p.stages = sequenceNode(defaultStage(ext.items))
	case "stages":
		p.stages = ext.items
	}
	if p.stages != nil {
		add(p.out, plain("stages"), p.stages)
	}
	return nil
}

// extendsTemplate expands the template that value, the value of extends,
// refers to, and adds what it gives to out.
func (env *Env) extendsTemplate(value *yaml.Node, out *extended) error {
	t, root, passed, err := env.openFile(value, extendsKeys)
	if t == nil || err != nil {
		return err
	}
	// One of steps, jobs, stages and extends; and not variables with extends.
	body, variables := "", false
	for i := 0; i+1 < len(root.Content); i += 2 {
		key := root.Content[i]
		isBody := slices.Contains(bodyKeys, key.Value)
		switch {
		case isBody && body != "",
			key.Value == "extends" && variables,
			key.Value == "variables" && body == "extends":
			return t.errorf(key, msgUnexpectedValue, key.Value)
		}
		if isBody {
			body = key.Value
		}
		variables = variables || key.Value == "variables"
	}
	// Only a list declares parameters: without one there are none.
	parameters := child(root, "parameters")
	switch {
	case parameters == nil:
		parameters = sequenceNode()
	case parameters.Kind == yaml.MappingNode:
		return t.errorf(parameters, msgMappingNotExpected)
	}
	if err := t.templateParameters(parameters, passed, env); err != nil {
		env.shared.failed = true
		return err
	}

	for i := 0; i+1 < len(root.Content); i += 2 {
		key, value := root.Content[i].Value, root.Content[i+1]
		var errs errList
		switch key {
		case "trigger":
			_, errs = t.readLiteral(value, (*Env).readTrigger)
		case "resources":
			return notImplemented("resources")
		case "variables":
			variables, err := t.variables(value)
			if err != nil {
				return err
			}
			t.record(variables)
			out.variables = variables
			out.levels++
		case "steps", "jobs", "stages":
			expand := func(env *Env, n *yaml.Node) (*yaml.Node, error) { return env.expandSection(n, key) }
			out.items, errs = t.readSectionWith(value, expand, t.sectionReader(key))
			out.section = key
		case "extends":
			if err := t.extendsTemplate(value, out); err != nil {
				return err
			}
		}
		if len(errs) > 0 {
			return firstErrors(errs)
		}
	}
	return nil
}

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
	section   string       // steps, jobs or stages; "" if none
	items     *yaml.Node   // what it runs, read
	resources []*yaml.Node // those of each file, the innermost first
	variables *yaml.Node   // nil if none
	levels    int          // how many of the files define variables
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
	if ext.levels > 1 {
		return errVariablesTwice
	}
	own := indexOf(p.out, "resources")
	ownRes := child(p.out, "resources")
	if err := env.checkExtendedRepositories(ownRes, ext.resources); err != nil {
		return err
	}
	switch {
	case own >= 0 && len(ext.resources) == 0: // the pipeline's own go first
		pair := []*yaml.Node{p.out.Content[own], ownRes}
		p.out.Content = append(pair, slices.Delete(p.out.Content, own, own+2)...)
	case own >= 0:
		p.out.Content[own+1] = mergeResources(append(ext.resources, ownRes))
	case len(ext.resources) > 0:
		add(p.out, plain("resources"), mergeResources(ext.resources))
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
	// Its repositories are known before the rest is, the values passed to it
	// too (dfz_extends_param_repo_of_template).
	if res := child(root, "resources"); res != nil {
		env.addRepositories(res, true)
	}
	if err := t.templateParameters(parameters, passed, env); err != nil {
		env.shared.failed = true
		return err
	}

	var resources []*yaml.Node // this file's, after those it extends
	defer func() { out.resources = append(out.resources, resources...) }()
	for i := 0; i+1 < len(root.Content); i += 2 {
		key, value := root.Content[i].Value, root.Content[i+1]
		var errs errList
		switch key {
		case "trigger":
			_, errs = t.readLiteral(value, (*Env).readTrigger)
		case "resources":
			if err := t.checkResourceExpressions(value); err != nil {
				return err
			}
			res, errs := t.readSection(value, t.readResources)
			if len(errs) > 0 {
				return firstErrors(errs)
			}
			if value.Kind == yaml.SequenceNode {
				return &Error{File: env.shared.root, Err: serverErrorf("Unexpected type 'SequenceToken' encountered while reading 'resources'. The type 'MappingToken' was expected.")}
			}
			t.record(res)
			resources = append(resources, res)
		case "variables":
			variables, err := t.variables(value, false)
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

// checkExtendedRepositories checks the repositories of the templates a
// pipeline extends, levels, before they are merged with the pipeline's own:
// those first, without a file; an alias a template has again, ignoring case;
// then each level's as the pipeline's are, their errors in the pipeline's file.
func (env *Env) checkExtendedRepositories(own *yaml.Node, levels []*yaml.Node) error {
	if len(levels) == 0 {
		return nil
	}
	if err := env.checkRepositories(own); err != nil {
		return err
	}
	seen := keySet{}
	for _, alias := range resourceAliases(own)["repositories"] {
		seen.add(alias)
	}
	for _, level := range levels {
		mine := keySet{}
		for _, alias := range resourceAliases(level)["repositories"] {
			if seen.has(alias) {
				return &Error{File: env.shared.root, Err: serverErrorf("A repository already exists with alias %s", alias)}
			}
			mine.add(alias)
		}
		for alias := range mine {
			seen[alias] = true
		}
	}
	for _, level := range levels {
		if err := env.checkRepositories(level); err != nil {
			return &Error{File: env.shared.root, Err: err}
		}
	}
	return nil
}

// mergeResources merges resources sections: the lists of each kind are joined
// in the order given, the kinds in the order first met.
func mergeResources(sections []*yaml.Node) *yaml.Node {
	out := mappingNode()
	for _, res := range sections {
		for i := 0; i+1 < len(res.Content); i += 2 {
			key, list := res.Content[i], res.Content[i+1]
			at := indexOf(out, key.Value)
			if at < 0 {
				add(out, plain(key.Value), sequenceNode())
				at = len(out.Content) - 2
			}
			out.Content[at+1].Content = append(out.Content[at+1].Content, list.Content...)
		}
	}
	return out
}

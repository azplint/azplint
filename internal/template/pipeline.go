// Package template expands a pipeline file into the pipeline the server runs.
package template

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/expr"
	"github.com/azplint/azplint/internal/yamlout"
)

// ReadPipeline reads the YAML of a pipeline file and returns its root node. A
// syntax error is a *YAMLError.
func ReadPipeline(data []byte) (*yaml.Node, error) {
	if !utf8.Valid(data) {
		return nil, notImplemented("a file that isn't UTF-8")
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc, second yaml.Node
	if err := dec.Decode(&doc); err == io.EOF {
		return nil, notImplemented("a file without a document")
	} else if err != nil {
		return nil, &YAMLError{Err: err}
	}
	if err := dec.Decode(&second); err == nil {
		return nil, notImplemented("a file with more than one document")
	} else if err != io.EOF {
		return nil, &YAMLError{Err: err}
	}
	root := doc.Content[0]
	markPlain(root)
	replaceLiterals(root)
	return root, nil
}

// markPlain marks the plain scalars that span lines, which yaml.v3 doesn't
// tell from computed ones (yamlout.PlainSource).
func markPlain(n *yaml.Node) {
	if n.Kind == yaml.ScalarNode && n.Style == 0 && strings.Contains(n.Value, "\n") {
		n.Style = yamlout.PlainSource
	}
	for _, c := range n.Content {
		markPlain(c)
	}
}

// ExpandPipeline expands a pipeline and returns it as the server writes it. The
// server first checks the whole file, with each expression standing for any
// value. Only if it finds no error does it evaluate the expressions.
func ExpandPipeline(root *yaml.Node, env *Env) (*yaml.Node, error) {
	if err := checkSupported(root); err != nil {
		return nil, err
	}
	if hasExpression(root) {
		return nil, env.notAllowed(root)
	}
	if err := env.expectMapping(root); err != nil {
		return nil, err
	}
	env.start()
	before := *env
	before.before = true
	if _, errs := before.readRoot(root); len(errs) > 0 {
		slices.SortStableFunc(errs, comparePlaces)
		return nil, firstErrors(errs)
	}
	if err := env.setParameters(child(root, "parameters")); err != nil {
		return nil, env.earlierErrors(root, err)
	}
	p, errs := env.readRoot(root)
	if len(errs) > 0 {
		return nil, firstErrors(errs)
	}
	return env.finish(p)
}

// earlierErrors returns the errors of the sections before the parameters, or if
// there are none err, the error of the parameters.
func (env *Env) earlierErrors(root *yaml.Node, err error) error {
	var errs errList
	errs.add(err)
	_, missing := errors.AsType[*NotImplementedError](err)
	i := slices.Index(keys(root), "parameters")
	if missing || i < 0 {
		return firstErrors(errs)
	}
	env.values["parameters"] = expr.ObjectOf(expr.NewObjectIgnoreCase()) // any name is null
	earlier := *root
	earlier.Content = root.Content[:2*i]
	if _, found := env.readRoot(&earlier); len(found) > 0 {
		errs = found
	}
	return firstErrors(errs)
}

// firstErrors returns the errors the server shows. If azplint doesn't support
// something, that is the only one: the others may not be the server's.
func firstErrors(errs errList) error {
	if missing, ok := errors.AsType[*NotImplementedError](errs.err()); ok {
		return missing
	}
	return errs.limited().err()
}

// pipeline is what the root of a file gives.
type pipeline struct {
	out       *yaml.Node
	job       *yaml.Node // the job that root steps go into
	variables *yaml.Node // nil if none
}

func (env *Env) readRoot(root *yaml.Node) (pipeline, errList) {
	p := pipeline{out: mappingNode(), job: mappingNode()}
	add(p.job, plain("job"), plain("Job"))
	seen := keySet{}
	var errs errList
	for i := 0; i+1 < len(root.Content); i += 2 {
		key, value := root.Content[i], root.Content[i+1]
		if hasExpression(key) {
			errs.add(env.notAllowed(key))
			continue
		}
		if !seen.add(key.Value) {
			errs.add(env.errorf(key, msgAlreadyDefined, key.Value))
			continue
		}
		switch key.Value {
		case "trigger", "pr":
			trigger, found := env.readSection(value, env.readTrigger)
			errs = append(errs, found...)
			add(p.out, copied(key), trigger)
		case "parameters":
			errs = append(errs, env.checkParameters(value)...)
			add(p.out, copied(key), value) // as they are written
		case "name":
			name, found := env.readSection(value, func(n *yaml.Node) (*yaml.Node, error) { return env.readText(n, false) })
			errs = append(errs, found...)
			add(p.out, copied(key), name)
		case "variables":
			variables, found := env.readVariables(value)
			errs = append(errs, found...)
			p.variables = variables
			add(p.out, copied(key), variables)
		case "steps":
			steps, found := env.readSection(value, env.readSteps)
			errs = append(errs, found...)
			add(p.job, copied(key), steps)
		default:
			errs.add(env.errorf(key, msgUnexpectedValue, key.Value))
		}
	}
	return p, errs
}

// readSection reads the value of a root key with read, after evaluating its
// expressions, or checks it before that.
func (env *Env) readSection(value *yaml.Node, read func(n *yaml.Node) (*yaml.Node, error)) (*yaml.Node, errList) {
	var reading errList
	if env.before {
		_, err := read(value)
		reading.add(err)
		return nil, env.withSyntax(value, reading)
	}
	var evaluating errList
	w := &walk{turnOf: map[*yaml.Node]int{}}
	env.walk = w
	expanded, err := env.expand(value)
	env.walk = nil
	evaluating.add(err)
	out, err := read(expanded)
	reading.add(err)
	return out, merge(evaluating, reading, w)
}

// checkParameters checks the declarations before anything is evaluated. Later
// setParameters reads them.
func (env *Env) checkParameters(section *yaml.Node) errList {
	if !env.before {
		return nil
	}
	strict := *env
	strict.before = false // an expression doesn't stand for anything here
	_, err := strict.readParameters(section)
	var errs errList
	errs.add(err)
	return env.withSyntax(section, errs)
}

func (env *Env) readVariables(value *yaml.Node) (*yaml.Node, errList) {
	var errs errList
	if env.before {
		errs.add(env.checkVariablesForm(value))
		return nil, env.withSyntax(value, errs)
	}
	out, err := env.variables(value)
	errs.add(err)
	return out, errs
}

// withSyntax adds the syntax errors of the expressions in n to the errors of
// reading it, which can have some of them.
func (env *Env) withSyntax(n *yaml.Node, errs errList) errList {
	syntax := env.checkSyntax(n)
	listed := map[string]bool{}
	for _, err := range syntax {
		listed[err.Error()] = true
	}
	for _, err := range errs {
		if !listed[err.Error()] {
			syntax = append(syntax, err)
		}
	}
	return syntax
}

// finish checks the expanded pipeline and puts it together: root steps go into
// a job named Job, in a stage named __default.
func (env *Env) finish(p pipeline) (*yaml.Node, error) {
	steps := child(p.job, "steps")
	if steps == nil {
		return nil, serverErrorf("The pipeline must contain at least one stage with no dependencies.")
	}
	if errs := env.checkValues(steps.Content); len(errs) > 0 {
		return nil, errs.limited().err()
	}
	if err := checkRuntime(p.variables); err != nil {
		return nil, err
	}
	if err := env.checkSteps("Job", steps.Content); err != nil {
		return nil, err
	}
	stage := mappingNode()
	add(stage, plain("stage"), plain("__default"))
	add(stage, plain("jobs"), sequenceNode(p.job))
	add(p.out, plain("stages"), sequenceNode(stage)) // last, wherever steps stands
	return p.out, nil
}

// readTrigger reads the none of a trigger or pr, which becomes
// "enabled: false".
func (env *Env) readTrigger(n *yaml.Node) (*yaml.Node, error) {
	if hasExpression(n) {
		return nil, env.notAllowed(n)
	}
	if n.Kind != yaml.ScalarNode {
		return nil, notImplemented("a trigger or pr other than none")
	}
	if n.Value != "none" {
		return nil, env.errorf(n, msgUnexpectedValue, n.Value)
	}
	out := mappingNode()
	add(out, plain("enabled"), plain("false"))
	return out, nil
}

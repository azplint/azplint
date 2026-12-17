package template

import (
	"errors"
	"io"
	"maps"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/expr"
)

// The parameters section declares parameters: "- name: a, type: string,
// default: b". The value of one is what the run was started with, or else the
// default, converted to the type. No expressions are allowed in it.

// untypedParameters are types whose values can be any YAML, with every scalar
// as a string.
var untypedParameters = []string{"environment", "filePath", "legacyObject", "pool", "secureFile", "serviceConnection"}

// typedParameters are the types whose values are checked.
var typedParameters = []string{"string", "number", "boolean", "object", "stringList"}

// schemaParameters are the types whose values are read as what they are in a
// pipeline: a step, a job, a list of stages…
var schemaParameters = []string{
	"step", "stepList", "job", "jobList", "deployment", "deploymentList",
	"stage", "stageList", "container", "containerList",
}

func isParameterType(s string) bool {
	return slices.Contains(typedParameters, s) || slices.Contains(untypedParameters, s) || slices.Contains(schemaParameters, s)
}

type parameter struct {
	name         string
	nameKey      *yaml.Node
	file         string     // where it is declared
	kind         string     // the type
	defaultValue *yaml.Node // nil if none
	values       []string   // those allowed; empty for any
}

// readParameters reads the declarations.
func (env *Env) readParameters(n *yaml.Node) ([]parameter, error) {
	// An expression can't stand for the declarations or one of them; a
	// string literal is read as its string already (dfz_root_parameters_var,
	// dfz_params_item_var).
	if hasExpression(n) {
		return nil, env.notInDeclarations(n, false)
	}
	if err := env.expectSequence(n); err != nil {
		return nil, err
	}
	var parameters []parameter
	seen := keySet{}
	var errs errList
	for _, item := range n.Content {
		p, err := env.readParameter(item)
		if err == nil && !seen.add(p.name) {
			err = env.errorf(p.nameKey, "The '%s' parameter is declared more than once in the parameter list.", p.name)
		}
		if err == nil && p.defaultValue != nil {
			err = env.checkNoExpressions(p.defaultValue)
		}
		errs.add(err)
		parameters = append(parameters, p)
	}
	return parameters, errs.err()
}

// notInDeclarations is the error for an expression in n, a declaration, all of
// them or a key of one. An expression the server can't parse is read as
// text, which is no value it expects (dfz_params_scalar_parse_error,
// dfz_params_item_parse_error, dfz_params_expr_key_bad).
func (env *Env) notInDeclarations(n *yaml.Node, isKey bool) error {
	if err := env.checkScalar(n, isKey); err != nil {
		return errors.Join(err, env.errorf(n, msgUnexpectedValue, n.Value))
	}
	return env.errorf(n, msgNotAllowed)
}

// parameterKeys are the keys of a declaration.
var parameterKeys = []string{"name", "displayName", "type", "default", "values"}

// readParameter reads a declaration, up to the first error in it.
func (env *Env) readParameter(n *yaml.Node) (parameter, error) {
	p := parameter{kind: "string", file: env.File}
	if hasExpression(n) {
		return p, env.notInDeclarations(n, false)
	}
	if err := env.expectMapping(n); err != nil {
		return p, err
	}
	if len(n.Content) == 0 {
		return p, env.errorf(n, msgExpectedPair)
	}
	seen := keySet{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, value := n.Content[i], n.Content[i+1]
		if hasExpression(key) {
			return p, env.notInDeclarations(key, true)
		}
		if !seen.add(key.Value) {
			return p, env.errorf(key, msgAlreadyDefined, key.Value)
		}
		if i == 0 && key.Value != "name" {
			return p, env.errorf(key, msgUnexpectedValue, key.Value)
		}
		var err error
		switch key.Value {
		case "name":
			p.nameKey = key
			p.name, err = env.literalText(value, true)
		case "displayName":
			_, err = env.literalText(value, false)
		case "type":
			p.kind, err = env.literalText(value, true)
			// legacyObject is a type of templates only.
			if err == nil && (!isParameterType(p.kind) || p.kind == "legacyObject" && env.depth == 0) {
				err = env.errorf(value, msgUnexpectedValue, p.kind)
			}
		case "default":
			p.defaultValue = value
		case "values":
			p.values, err = env.readAllowedValues(value)
		default:
			err = env.errorf(key, msgUnexpectedValue, key.Value)
		}
		if err != nil {
			return p, err
		}
	}
	return p, nil
}

func (env *Env) readAllowedValues(n *yaml.Node) ([]string, error) {
	if err := env.checkNoExpressions(n); err != nil {
		return nil, err
	}
	if err := env.expectSequence(n); err != nil {
		return nil, err
	}
	var values []string
	for _, item := range n.Content {
		value, err := env.literalText(item, true)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, nil
}

// literalText reads a string where no expression is allowed.
func (env *Env) literalText(n *yaml.Node, nonEmpty bool) (string, error) {
	if hasExpression(n) {
		return "", env.notAllowed(n)
	}
	v, err := env.readText(n, nonEmpty)
	if err != nil {
		return "", err
	}
	return v.Value, nil
}

// checkNoExpressions lists the expressions and the repeated keys in n.
func (env *Env) checkNoExpressions(n *yaml.Node) error {
	if hasExpression(n) {
		return env.notAllowed(n)
	}
	var errs errList
	seen := keySet{}
	for i := 0; i < len(n.Content); i++ {
		c := n.Content[i]
		err := env.checkNoExpressions(c)
		errs.add(err)
		if n.Kind != yaml.MappingNode || i%2 == 1 {
			continue
		}
		if err != nil {
			i++ // the value of a key with an error isn't read
		} else if !seen.add(c.Value) {
			errs.add(env.errorf(c, msgAlreadyDefined, c.Value))
		}
	}
	return errs.err()
}

// setParameters gives every declared parameter its value.
func (env *Env) setParameters(section *yaml.Node) error {
	var declared []parameter
	if section != nil {
		var err error
		if declared, err = env.readParameters(section); err != nil {
			return err
		}
	}
	names := keySet{}
	for _, p := range declared {
		names.add(p.name)
	}
	given := map[string]string{} // by folded name
	for _, name := range slices.Sorted(maps.Keys(env.Parameters)) {
		if !names[expr.FoldKey(name)] {
			return serverErrorf("Unexpected parameter '%s'", name)
		}
		given[expr.FoldKey(name)] = env.Parameters[name]
	}

	values := expr.NewParameters()
	var errs errList
	for _, p := range declared {
		var v expr.Value
		var err error
		if text, ok := given[expr.FoldKey(p.name)]; ok {
			v, err = env.givenValue(p, text)
		} else if p.defaultValue != nil {
			v, err = env.defaultValue(p)
		} else {
			err = serverErrorf("A value for the '%s' parameter must be provided.", p.name)
		}
		errs.add(err)
		values.Set(p.name, v)
	}
	env.values["parameters"] = expr.ObjectOf(values)
	return errs.err()
}

// defaultValue converts the default of a parameter. An error in it has the
// place of the default, but for steps it has none and the errors of the steps
// follow.
func (env *Env) defaultValue(p parameter) (expr.Value, error) {
	v, err := env.convertNode(p, p.defaultValue)
	if err == nil || p.isSchema() || hasPlace(err) {
		return v, err
	}
	return v, env.errorAt(p.defaultValue, err)
}

// givenValue converts the value a run was started with. It is YAML, but for a
// string, a number and a boolean, and has no place in a file.
func (env *Env) givenValue(p parameter, text string) (expr.Value, error) {
	if text == "" {
		return expr.Value{}, p.notValid()
	}
	if p.kind == "string" || p.kind == "number" || p.kind == "boolean" {
		return p.convert(text)
	}
	n, secondDocument, err := decodeFile([]byte(text))
	switch {
	case err == io.EOF: // only comments
		return expr.Value{}, errors.Join(p.notValid(), &Error{Err: errNoDocument})
	case err != nil:
		return expr.Value{}, errors.Join(p.notValid(), err)
	case secondDocument:
		return expr.Value{}, notImplemented("a value with more than one document")
	}
	if at := readerFailure(n, nil); at != nil {
		return expr.Value{}, errors.Join(p.notValid(), readerError(at, ""))
	}
	outside := *env
	outside.File = ""
	if err := outside.checkNoExpressions(n); err != nil {
		return expr.Value{}, errors.Join(p.notValid(), err)
	}
	v, err := outside.convertNode(p, n)
	// Its nodes are in no file: lint names the place where it is used.
	v = expr.WithoutNodes(v)
	// The errors of the other kinds are the server's already
	// (cov_runtime_stringlist_list).
	if err != nil && p.kind == "object" && !isNotImplemented(err) {
		return v, p.notValid()
	}
	return v, err
}

// hasPlace reports whether err needs no place: it has one, or is
// NotImplementedError.
func hasPlace(err error) bool {
	_, ok := errors.AsType[*Error](err)
	return ok || isNotImplemented(err)
}

func isNotImplemented(err error) bool {
	_, ok := errors.AsType[*NotImplementedError](err)
	return ok
}

// isSchema reports whether the value is read as what it is in a pipeline. An
// error in it has no place, and the errors of what is read follow it.
func (p parameter) isSchema() bool { return slices.Contains(schemaParameters, p.kind) }

// typeName is the type as errors have it: String.
func (p parameter) typeName() string { return strings.ToUpper(p.kind[:1]) + p.kind[1:] }

func (p parameter) notValid() error {
	return serverErrorf("The '%s' parameter is not a valid %s.", p.name, p.typeName())
}

func (p parameter) valueNotValid(value string) error {
	return serverErrorf("The '%s' parameter value '%s' is not a valid %s.", p.name, value, p.typeName())
}

func (p parameter) valueNotAllowed(value string) error {
	return serverErrorf("The '%s' parameter value '%s' is not a valid value.", p.name, value)
}

// convertNode converts YAML to the type of a parameter.
func (env *Env) convertNode(p parameter, n *yaml.Node) (expr.Value, error) {
	switch {
	case slices.Contains(untypedParameters, p.kind):
		return untyped(n), nil
	case p.kind == "object":
		return expr.FromYAML(n)
	case p.kind == "stringList":
		return env.stringList(p, n)
	case p.isSchema():
		tokens := &tokenState{}
		inner := *env
		inner.tokens = tokens
		out, err := inner.schemaReader(p.kind)(n)
		var errs errList
		errs.add(err)
		// Not known: what a list reads after a mapping that wasn't expected,
		// which errors are listed past ten, and what follows one that wasn't
		// read as stray.
		lostInList := tokens.lost && (inSequence(n, tokens.at) || len(errs) >= maxErrors)
		if lostInList || !tokens.lost && strayLeft(errs, n) {
			return expr.Value{}, notImplemented("a mapping that isn't expected here, in a parameter of type " + p.kind)
		}
		if tokens.lost {
			err = errors.Join(err, env.fileError(env.File, errEndOfTemplateObject))
		}
		if _, noRepository := errors.AsType[errNoRepository](err); noRepository || isNotImplemented(err) {
			return expr.Value{}, err
		}
		if err != nil {
			return expr.Value{}, errors.Join(p.notValid(), err)
		}
		return untyped(out), nil
	case n.Kind != yaml.ScalarNode:
		return expr.Value{}, p.notValid()
	}
	return p.convert(n.Value)
}

// convert converts text to a string, a number or a boolean. The values that are
// allowed are compared with the text, that of a number as the server writes it:
// 1.0 isn't 1, but " 1" is.
func (p parameter) convert(text string) (expr.Value, error) {
	var v expr.Value
	asWritten := text
	switch p.kind {
	case "string":
		v = expr.Str(text)
	case "number":
		n, text, ok := expr.ParseDecimal(text)
		if !ok {
			return v, p.valueNotValid(asWritten)
		}
		v, asWritten = expr.Num(n), text
	case "boolean":
		switch strings.ToLower(strings.Trim(text, expr.Whitespace)) {
		case "true":
			return expr.Bool(true), nil
		case "false":
			return expr.Bool(false), nil
		}
		return v, p.valueNotValid(text)
	}
	if len(p.values) > 0 && !slices.Contains(p.values, asWritten) {
		return v, p.valueNotAllowed(text)
	}
	return v, nil
}

// stringList reads a list of strings, each of which must be an allowed value.
func (env *Env) stringList(p parameter, n *yaml.Node) (expr.Value, error) {
	if n.Kind == yaml.ScalarNode {
		return expr.Value{}, env.errorAt(n, p.valueNotValid(n.Value))
	}
	if n.Kind != yaml.SequenceNode { // the server names the type of its token
		return expr.Value{}, env.errorAt(n, p.valueNotValid("Microsoft.TeamFoundation.DistributedTask.Pipelines.Yaml.ObjectTemplating.Tokens.MappingToken"))
	}
	var errs errList
	if len(p.values) == 0 { // in the file of the declaration, for a value given to a run too
		decl := *env
		decl.File = p.file
		errs.add(decl.errorAt(p.nameKey, p.notValid()))
	}
	var items []expr.Value
	for _, item := range n.Content {
		if item.Kind != yaml.ScalarNode { // cov_stringlist_nested, cov_stringlist_item_mapping
			errs.add(env.errorAt(n, p.valueNotAllowed(expr.JSON(untyped(item)))))
		} else if !slices.Contains(p.values, item.Value) {
			errs.add(env.errorAt(n, p.valueNotAllowed(item.Value)))
		}
		items = append(items, expr.Str(item.Value))
	}
	return expr.ArrayOf(items...), errs.err()
}

// untyped converts YAML to a value in which every scalar is a string.
func untyped(n *yaml.Node) expr.Value {
	switch n.Kind {
	case yaml.SequenceNode:
		var items []expr.Value
		for _, c := range n.Content {
			items = append(items, untyped(c))
		}
		return expr.WithNode(expr.ArrayOf(items...), n)
	case yaml.MappingNode:
		o := expr.NewObject()
		for i := 0; i+1 < len(n.Content); i += 2 {
			o.Set(n.Content[i].Value, untyped(n.Content[i+1]))
		}
		return expr.WithNode(expr.ObjectOf(o), n)
	}
	return expr.Str(n.Value)
}

// webhookParameters adds a parameter for each webhook resource, named by its
// alias: the payload of the event that runs the pipeline, empty here. A
// declared parameter of that name is an error.
func (env *Env) webhookParameters(root *yaml.Node) error {
	webhooks := child(child(root, "resources"), "webhooks")
	if webhooks == nil || webhooks.Kind != yaml.SequenceNode {
		return nil
	}
	values := env.values["parameters"].Object()
	for _, item := range webhooks.Content {
		alias := child(item, "webhook")
		if alias == nil || alias.Kind != yaml.ScalarNode || alias.Value == "" || hasExpression(alias) {
			continue
		}
		if _, ok := values.Get(alias.Value); ok {
			return env.errorf(webhooks, "Failed to add a parameter named %s for the declared webhook resource %s", alias.Value, alias.Value)
		}
		values.Set(alias.Value, expr.ObjectOf(expr.NewObject()))
	}
	return nil
}

// schemaReader returns the reader of a parameter of a schema type.
func (env *Env) schemaReader(kind string) func(n *yaml.Node) (*yaml.Node, error) {
	env = env.withParameter(true)
	switch kind {
	case "step":
		return env.readStep
	case "stepList":
		return env.readSteps
	case "job", "deployment":
		jobs := map[string]readPair{"job": env.jobProperty, "deployment": env.deploymentProperty}
		return func(n *yaml.Node) (*yaml.Node, error) { return env.readFirstKey(n, jobs) }
	case "jobList", "deploymentList":
		return env.readJobs
	case "stage":
		return func(n *yaml.Node) (*yaml.Node, error) {
			return env.readFirstKey(n, map[string]readPair{"stage": env.stageProperty})
		}
	case "stageList":
		return env.readStages
	case "container":
		return env.readContainerResource
	case "containerList":
		return func(n *yaml.Node) (*yaml.Node, error) { return env.readList(n, env.readContainerResource) }
	}
	panic("not a schema type: " + kind)
}

// parsedPart is the part of the parameters section whose expressions the
// server parses. It reads none of a mapping (dfz_params_mapping_bad_values),
// and in a declaration it reads past the value of a key that a declaration
// doesn't have (dfz_params_unknown_key_after_name) or that has an expression
// (dfz_params_if_key_bad_value). The key with an expression stays: the server
// meets it.
func parsedPart(section *yaml.Node) *yaml.Node {
	if section.Kind == yaml.MappingNode {
		return mappingNode()
	}
	if section.Kind != yaml.SequenceNode {
		return section
	}
	skipped := map[*yaml.Node]bool{}
	for _, item := range section.Content {
		for i := 0; item.Kind == yaml.MappingNode && i+1 < len(item.Content); i += 2 {
			if key := item.Content[i]; hasExpression(key) || !slices.Contains(parameterKeys, key.Value) {
				skipped[key] = true
			}
		}
	}
	return withoutValuesOf(section, skipped)
}

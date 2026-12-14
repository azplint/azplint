package template

import (
	"errors"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/expr"
)

// The variables section is a mapping of names and values, or a list of items
// such as "- name: a, value: b" and "- group: g". The server writes both as a
// list. A variable can be used as soon as it is defined: in the one after it.

// variables expands the variables section.
func (env *Env) variables(n *yaml.Node) (*yaml.Node, error) {
	n, err := env.evaluate(n)
	if err != nil {
		return nil, err
	}
	switch n.Kind {
	case yaml.MappingNode:
		return env.variablesMapping(n)
	case yaml.SequenceNode:
		return env.variablesList(n)
	}
	return nil, env.errorf(n, msgUnexpectedValue, n.Value)
}

func (env *Env) variablesMapping(n *yaml.Node) (*yaml.Node, error) {
	out := sequenceNode()
	seen := keySet{}
	err := env.eachPair(n, func(env *Env, key, value *yaml.Node) error {
		name, err := env.evaluateKey(key)
		if errors.Is(err, errEmptyKey) {
			_, valueErr := env.variableValue(value)
			return errors.Join(valueErr, err, serverErrorf("ExpectedNonEmptyString"))
		}
		if err != nil {
			return err
		}
		if name.Value == "" {
			return env.errorf(name, msgUnexpectedValue, "")
		}
		if !seen.add(name.Value) {
			return env.errorf(name, msgAlreadyDefined, name.Value)
		}
		v, err := env.variableValue(value)
		if err := errors.Join(err, env.checkVariableName(name)); err != nil {
			return err
		}
		item := mappingNode()
		add(item, plain("name"), copied(name))
		add(item, plain("value"), v)
		out.Content = append(out.Content, item)
		env.vars.Set(name.Value, expr.Str(v.Value))
		return nil
	})
	return out, err
}

func (env *Env) variablesList(n *yaml.Node) (*yaml.Node, error) {
	out := sequenceNode()
	err := env.eachItem(n, func(env *Env, item *yaml.Node) error {
		evaluated, err := env.evaluate(item)
		if err != nil {
			return err
		}
		items := []*yaml.Node{evaluated}
		if item.Kind == yaml.ScalarNode && evaluated.Kind == yaml.SequenceNode {
			items = evaluated.Content // - ${{ list }}
		}
		var errs errList
		for _, item := range items {
			v, err := env.variableItem(item)
			errs.add(err)
			if err == nil {
				out.Content = append(out.Content, v)
			}
		}
		return errs.err()
	})
	return out, err
}

// itemKeys are the keys an item can have, by its first key.
var itemKeys = map[string][]string{
	"name":     {"name", "value", "readonly"},
	"group":    {"group"},
	"template": {"template", "parameters"},
}

// variableItem expands an item of the list: a variable or a group.
func (env *Env) variableItem(item *yaml.Node) (*yaml.Node, error) {
	if err := env.expectMapping(item); err != nil {
		return nil, err
	}
	out := mappingNode()
	seen := keySet{}
	first := ""         // the first key, which says what the item is
	var nameErr errList // reported with the first error of the values, or last
	err := env.eachPair(item, func(env *Env, key, value *yaml.Node) error {
		if first != "" && itemKeys[first] == nil {
			return nil // the first key says nothing: the server reads no more of the item
		}
		key, err := env.evaluateKey(key)
		if err != nil {
			return err
		}
		if !seen.add(key.Value) {
			return env.errorf(key, msgAlreadyDefined, key.Value)
		}
		if first == "" {
			first = key.Value
		}
		if !slices.Contains(itemKeys[first], key.Value) {
			return env.errorf(key, msgUnexpectedValue, key.Value)
		}

		var v *yaml.Node
		switch key.Value {
		case "template", "parameters":
			return notImplemented("a template of variables")
		case "name", "group":
			v, err = env.variableValue(value)
			if err == nil && v.Value == "" {
				err = env.errorf(value, msgUnexpectedValue, "")
			}
			if err != nil {
				return err
			}
			if key.Value == "name" {
				nameErr.add(env.checkVariableName(v))
			}
		case "value":
			v, err = env.variableValue(value)
		case "readonly":
			if v, err = env.variableValue(value); err == nil {
				v, err = env.readBoolean(v)
			}
		}
		if err != nil {
			err = errors.Join(nameErr.err(), err)
			nameErr = nil
			return err
		}
		add(out, plain(key.Value), v)
		return nil
	})
	if first == "" {
		err = errors.Join(err, env.errorf(item, msgExpectedPair))
	}
	if err = errors.Join(err, nameErr.err()); err != nil {
		return nil, err
	}
	if value := child(out, "value"); value != nil {
		env.vars.Set(text(out, "name"), expr.Str(value.Value))
	}
	return out, nil
}

// variableValue evaluates a value that must be a string.
func (env *Env) variableValue(n *yaml.Node) (*yaml.Node, error) {
	v, err := env.evaluate(n)
	if err != nil {
		return nil, err
	}
	if n.Kind == yaml.ScalarNode && v.Kind == yaml.MappingNode {
		return nil, notImplemented("an object as the value of a variable") // the server reads its keys as variables
	}
	return env.readText(v, false)
}

// checkVariableName returns an error if a name is that of a variable of the
// server.
func (env *Env) checkVariableName(name *yaml.Node) error {
	isSystem := isOtherSystemVariable(name.Value)
	for system := range env.System {
		if strings.EqualFold(system, name.Value) {
			isSystem = true
		}
	}
	if isSystem {
		return env.errorf(name, "Cannot override system variable '%s'", name.Value)
	}
	return nil
}

// checkVariablesForm checks the variables section before anything is evaluated.
func (env *Env) checkVariablesForm(n *yaml.Node) error {
	if n.Kind == yaml.MappingNode {
		var errs errList
		for i := 0; i+1 < len(n.Content); i += 2 {
			if !env.stands(n.Content[i], true) {
				_, err := env.readText(n.Content[i+1], false)
				errs.add(err)
			}
		}
		return errs.err()
	}
	if n.Kind != yaml.SequenceNode {
		return env.expectMapping(n)
	}
	var errs errList
	for _, item := range n.Content {
		errs.add(env.checkVariableItemForm(item))
	}
	return errs.err()
}

func (env *Env) checkVariableItemForm(item *yaml.Node) error {
	if err := env.expectMapping(item); err != nil {
		return err
	}
	if len(item.Content) == 0 {
		return env.errorf(item, msgExpectedPair)
	}
	first := item.Content[0]
	if env.stands(first, true) {
		return nil
	}
	if first.Value == "template" {
		return notImplemented("a template of variables")
	}
	// Keys that repeat are reported alone.
	var errs errList
	seen := keySet{}
	for i := 0; i+1 < len(item.Content); i += 2 {
		if key := item.Content[i]; !seen.add(key.Value) {
			errs.add(env.errorf(key, msgAlreadyDefined, key.Value))
		}
	}
	if len(errs) > 0 {
		return errs.err()
	}
	if itemKeys[first.Value] == nil {
		return env.errorf(first, msgUnexpectedValue, first.Value)
	}
	_, err := env.readMapping(item, func(key, value *yaml.Node) (*yaml.Node, error) {
		if !slices.Contains(itemKeys[first.Value], key.Value) {
			return nil, env.errorf(key, msgUnexpectedValue, key.Value)
		}
		if key.Value == "readonly" {
			return env.readBoolean(value)
		}
		return env.readText(value, key.Value != "value")
	})
	return err
}

// checkRuntime checks the $[ ] expressions in the values of variables. The
// server reports the first error alone, without its place.
func checkRuntime(variables *yaml.Node) error {
	const prefix = "An error occurred while loading the YAML build pipeline. "
	if variables == nil {
		return nil
	}
	for _, item := range variables.Content {
		value := text(item, "value")
		if len(value) <= len("$[]") || !strings.HasPrefix(value, "$[") || !strings.HasSuffix(value, "]") {
			continue
		}
		expression := strings.TrimSpace(value[len("$[") : len(value)-len("]")])
		if expression == "" {
			return serverErrorf(prefix+"'%s' is not a valid expression. Expressions must be enclosed with '$[' and ']'.", value)
		}
		_, err := expr.Parse(expression, expr.ParseOptions{
			NamedValues: []string{"variables", "pipeline", "resources"},
			Functions:   expr.VariableRuntimeFunctions,
		})
		if err != nil {
			return serverErrorf(prefix+"%v", err)
		}
	}
	return nil
}

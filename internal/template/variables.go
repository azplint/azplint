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

// variables expands the variables section, at the root of a file or, inJob,
// of a stage or a job. What the server reads after a strayError depends on it:
// of a stage or a job it isn't known (evl_lost_job_vars).
func (env *Env) variables(n *yaml.Node, inJob bool) (*yaml.Node, error) {
	v, err := env.evaluate(n)
	if err != nil { // cov_vars_error
		return nil, env.readAsEmpty(n, err)
	}
	switch v.Kind {
	case yaml.MappingNode:
		return env.variablesMapping(v, inJob)
	case yaml.SequenceNode:
		return env.variablesList(v)
	}
	return nil, env.errorf(v, msgUnexpectedValue, v.Value)
}

func (env *Env) variablesMapping(n *yaml.Node, inJob bool) (*yaml.Node, error) {
	out := sequenceNode()
	seen := keySet{}
	early := 0 // after a strayError, how many mappings the server ended too early
	err := env.eachPair(n, func(env *Env, key, value *yaml.Node) error {
		switch {
		case early == 1: // at the root of a file
			return env.keyAfterVariables(key, value)
		case early > 1:
			return nil // the server reads nothing more
		}
		name, err := env.evaluateKey(key)
		if errors.Is(err, errEmptyKey) {
			_, valueErr := env.textValue(value)
			return errors.Join(valueErr, err, serverErrorf("ExpectedNonEmptyString"))
		}
		if err != nil {
			return err
		}
		if name.Value == "" {
			return env.errorf(name, msgUnexpectedValue, "")
		}
		// The value is evaluated before the name is found again: its error
		// comes first (dfz_each_parse_error).
		v, err := env.variableValue(value)
		if !seen.add(name.Value) {
			if _, isStray := errors.AsType[*strayError](err); isStray {
				return notImplemented("a mapping that isn't expected in a variable whose name is there already")
			}
			if isNotImplemented(err) {
				return err
			}
			if hasMessage(err, msgSequenceNotExpected) {
				err = nil // the server checks the form after the name (dfz_each_var_seq_dup)
			}
			return errors.Join(err, env.errorf(name, msgAlreadyDefined, name.Value))
		}
		stray, isStray := errors.AsType[*strayError](err)
		if !isStray && isTextDirective(key) && isErrorAt(err, value, msgMappingNotExpected) {
			// The value of a directive is what the server parsed.
			stray, isStray = &strayError{err, value}, true
		}
		if isStray {
			if inJob || !isOwnKey(n, key) || directiveAfter(n, key) {
				return notImplemented("what the server reads after a mapping that isn't expected in variables here")
			}
			var errs errList
			errs.add(errors.Join(stray.err, env.checkVariableName(name)))
			early = env.rereadVariables(stray.mapping, seen, &errs)
			return errs.err()
		}
		if err != nil && !isNotImplemented(err) {
			env.vars.Set(name.Value, expr.Str("")) // what is read after it sees it empty (dfz_var_error_then_used)
		}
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
	if early > 0 {
		var errs errList
		if errs.add(err); len(errs) >= maxErrors {
			return nil, notImplemented("which errors the server lists past ten after a mapping that isn't expected in variables")
		}
		err = errors.Join(err, env.fileError(env.File, errEndOfTemplateObject))
	}
	return out, err
}

// strayError is "A mapping was not expected" at the value of a variable, a
// mapping that the server read from what it parsed, not from the file. Its
// reader then took only the start of the mapping: it reads its pairs as
// variables, and its end ends the variables (tokenState).
type strayError struct {
	err     error
	mapping *yaml.Node
}

func (e *strayError) Error() string { return e.err.Error() }
func (e *strayError) Unwrap() error { return e.err }

// isOwnKey reports whether key, by place, is a key of the mapping n itself,
// not of what a directive in it gives.
func isOwnKey(n, key *yaml.Node) bool {
	for i := 0; i+1 < len(n.Content); i += 2 {
		if k := n.Content[i]; k.Line == key.Line && k.Column == key.Column {
			return true
		}
	}
	return false
}

// directiveAfter reports whether a key of the mapping n after key, by place, is
// a directive, which azplint would evaluate where the server reads it as text.
func directiveAfter(n, key *yaml.Node) bool {
	after := false
	for i := 0; i+1 < len(n.Content); i += 2 {
		k := n.Content[i]
		if after && keyDirective(k) != nil {
			return true
		}
		after = after || k.Line == key.Line && k.Column == key.Column
	}
	return false
}

// isTextDirective reports whether key is a directive that the server didn't
// take, read as text (asText).
func isTextDirective(key *yaml.Node) bool {
	return key.Tag == literalTag && strings.HasPrefix(strings.TrimSpace(key.Value), "${{")
}

// rereadVariables reads the pairs of m as variables, as the server does after
// a strayError, adding to errs. It returns how many mappings around ended too
// early: the variables, and one more for each mapping in m.
func (env *Env) rereadVariables(m *yaml.Node, seen keySet, errs *errList) (early int) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		key, value := m.Content[i], m.Content[i+1]
		if !seen.add(key.Value) {
			errs.add(env.errorf(key, msgAlreadyDefined, key.Value))
		} else {
			errs.add(env.checkVariableName(key))
		}
		switch value.Kind {
		case yaml.MappingNode:
			errs.add(env.errorf(value, msgMappingNotExpected))
			return 1 + env.rereadVariables(value, seen, errs)
		case yaml.SequenceNode:
			if len(value.Content) != 1 || value.Content[0].Kind != yaml.ScalarNode {
				errs.add(notImplemented("what the server reads after a list that isn't expected in variables"))
				return 1
			}
			// Seen with one item only (value_map_param_seq_value): the
			// server reads nothing more.
			errs.add(env.errorf(value, msgSequenceNotExpected))
			return 2
		}
	}
	return 1
}

// rootKeys are the keys of a pipeline, in lower case: those that pipeline.go
// reads at the root, and the triggers.
var rootKeys = []string{
	"parameters", "name", "variables", "steps", "jobs", "phases", "phase", "queue", "server", "stages",
	"extends", "resources", "pool", "lockbehavior", "appendcommitmessagetorunname", "container",
	"continueonerror", "services", "strategy", "workspace", "trigger", "pr", "schedules", "template",
}

// keyAfterVariables is what the server makes of a pair of the variables at the
// root of a file after a strayError: a key of the root (evl_lost_vars_two_after,
// evl_lost_tpl_vars_after). Such a key that the root has is read as it
// (evl_lost_vars_root_key_after), which azplint doesn't do yet.
func (env *Env) keyAfterVariables(key, value *yaml.Node) error {
	if keyDirective(key) != nil || slices.Contains(rootKeys, strings.ToLower(key.Value)) || value.Kind != yaml.ScalarNode {
		return notImplemented("what the server reads after a mapping that isn't expected in variables here")
	}
	return env.errorf(key, msgUnexpectedValue, key.Value)
}

func (env *Env) variablesList(n *yaml.Node) (*yaml.Node, error) {
	out := sequenceNode()
	// The server reads the list one item ahead and records a variable only
	// when it has the next item: the ifs and eaches in between, and the next
	// item if it is a scalar, don't see it yet (dfz_if_var_list_before,
	// dfz_if_var_list_last, dfz_insert_var_list_before, dfz_if_var_list_gap,
	// dfz_tpl_var_item_then_if).
	var pending []*yaml.Node // the variables of the last item read, not recorded yet
	recordPending := func() {
		for _, v := range pending {
			if value := child(v, "value"); value != nil {
				env.vars.Set(text(v, "name"), expr.Str(value.Value))
			}
		}
		pending = nil
	}
	err := env.eachItem(n, func(env *Env, item *yaml.Node) error {
		if item.Kind != yaml.ScalarNode {
			recordPending() // a mapping is the next item: its values see the variable
		}
		if isTemplateRef(item) {
			items, err := env.variableTemplate(item)
			out.Content = append(out.Content, items...)
			pending = items
			return err
		}
		evaluated, err := env.evaluate(item)
		recordPending() // a scalar is evaluated before
		if err != nil {
			return err
		}
		items := []*yaml.Node{evaluated}
		if item.Kind == yaml.ScalarNode && evaluated.Kind == yaml.SequenceNode {
			items = evaluated.Content // - ${{ list }}
		}
		var errs errList
		for _, item := range items {
			recordPending() // the one before it in a list an expression gave
			v, err := env.variableItem(item)
			errs.add(err)
			if v != nil {
				pending = []*yaml.Node{v}
			}
			if err == nil {
				out.Content = append(out.Content, v)
			}
		}
		return errs.err()
	})
	recordPending()
	return out, err
}

// itemKeys are the keys an item can have, by its first key.
var itemKeys = map[string][]string{
	"name":     {"name", "value", "readonly"},
	"group":    {"group"},
	"template": {"template", "parameters"},
}

// variableItem expands an item of the list: a variable or a group. A variable
// whose value has an error comes with the error, with an empty value: the
// server defines it so.
func (env *Env) variableItem(item *yaml.Node) (*yaml.Node, error) {
	if err := env.expectMapping(item); err != nil {
		return nil, err
	}
	out := mappingNode()
	seen := keySet{}
	first := ""          // the first key, which says what the item is
	var nameErr errList  // reported with the first error of the values, or last
	valueFailed := false // the value has an error: the variable is still defined, empty
	lost, err := env.walkPairs(item, func(env *Env, key, value *yaml.Node) error {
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
			v, err = env.textValue(value)
			err = env.readAsEmpty(value, err)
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
			if stray, ok := errors.AsType[*strayError](err); ok {
				err = errors.Join(stray.err, env.rereadList(value, stray.mapping))
			} else if err != nil && !isNotImplemented(err) {
				valueFailed = true
			}
		case "readonly":
			if v, err = env.textValue(value); err == nil {
				v, err = env.readBoolean(v)
			}
			err = env.readAsEmpty(value, err)
		}
		if err != nil {
			err = errors.Join(nameErr.err(), err)
			nameErr = nil
			return err
		}
		add(out, plain(key.Value), v)
		return nil
	})
	if first == "" { // also when the parser got lost
		err = errors.Join(err, env.errorf(item, msgExpectedPair))
	}
	if lost { // the server dumps the state of its parser, which starts so
		err = errors.Join(err, env.fileError(env.File, &endError{"Unexpected state while attempting to read the mapping end. State:"}))
	}
	if err = errors.Join(err, nameErr.err()); err != nil {
		if name := child(out, "name"); valueFailed && name != nil {
			// What is read after it sees it empty (dfz_var_list_error_in_steps).
			empty := pair("name", name)
			add(empty, plain("value"), plain(""))
			return empty, err
		}
		return nil, err
	}
	return out, nil
}

// variableValue evaluates a value that must be a string. An expression that
// gives a mapping is a strayError: the server then reads the mapping's keys
// again, as what depends on where it is.
func (env *Env) variableValue(n *yaml.Node) (*yaml.Node, error) {
	v, err := env.evaluate(n)
	if err != nil {
		return nil, err
	}
	if hasExpression(n) && v.Kind == yaml.MappingNode {
		_, err := env.readText(v, false)
		return nil, &strayError{err, v}
	}
	return env.readText(v, false)
}

// textValue is variableValue where what the server reads after a strayError
// isn't known: a name, a group, readonly.
func (env *Env) textValue(n *yaml.Node) (*yaml.Node, error) {
	v, err := env.variableValue(n)
	if _, ok := errors.AsType[*strayError](err); ok {
		return nil, notImplemented("a mapping as the name, group or readonly of a variable") // the server reads it again
	}
	return v, err
}

// rereadList returns the errors after "A mapping was not expected" at the value
// of an item of the list form, all at the expression written: the server reads
// each key of the mapping as one of the item, "Unexpected value", then fails
// with "Expected a scalar value, a sequence, or a mapping" without a place. At
// most nine, with the first.
func (env *Env) rereadList(written, resolved *yaml.Node) error {
	var errs errList
	for i := 0; i+1 < len(resolved.Content); i += 2 {
		errs.add(env.errorf(written, msgUnexpectedValue, resolved.Content[i].Value))
	}
	errs.add(env.fileError(env.File, serverErrorf("Expected a scalar value, a sequence, or a mapping")))
	return errs[:min(len(errs), maxErrors-1)].err() // with "A mapping was not expected", ten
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
		_, _, err := env.readTemplateRef(item)
		return err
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

// parseRuntimeVariable parses the value of a variable that is a whole $[ ]
// expression.
func parseRuntimeVariable(value string) (*expr.Expression, error) {
	return expr.Parse(strings.TrimSpace(value[len("$["):len(value)-len("]")]), expr.ParseOptions{
		NamedValues: []string{"variables", "pipeline", "resources"},
		Functions:   expr.VariableRuntimeFunctions,
	})
}

// checkRuntimeVariables checks the $[ ] expressions in the values of
// variables. The server reports the first error alone, without its place.
func checkRuntimeVariables(variables *yaml.Node) error {
	if variables == nil {
		return nil
	}
	for _, item := range variables.Content {
		value := text(item, "value")
		if !isRuntime(value) {
			continue
		}
		if strings.TrimSpace(value[len("$["):len(value)-len("]")]) == "" {
			return serverErrorf(msgLoading+msgInvalidRuntime, value)
		}
		if _, err := parseRuntimeVariable(value); err != nil {
			return serverErrorf(msgLoading+"%v", err)
		}
	}
	return nil
}

// readAsEmpty adds to an error of evaluating n what the server says when it
// then reads n as empty (dfz_var_name_array, dfz_readonly_error), for an
// expression that doesn't parse too.
func (env *Env) readAsEmpty(n *yaml.Node, err error) error {
	if err == nil || isNotImplemented(err) {
		return err
	}
	_, evalErr := errors.AsType[*expr.EvalError](err)
	_, parseErr := errors.AsType[*expr.ParseError](err) // dfz_readonly_parse_error
	if !evalErr && !parseErr {
		return err
	}
	var errs errList
	errs.add(err)
	errs.add(env.errorf(n, msgUnexpectedValue, ""))
	return errs.err()
}

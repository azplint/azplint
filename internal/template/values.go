package template

import (
	"strings"

	"go.yaml.in/yaml/v3"
)

// Readers of the values that many keys have. They check a value and return it
// as the server writes it.

func (env *Env) readText(n *yaml.Node, nonEmpty bool) (*yaml.Node, error) {
	if err := env.expectScalar(n); err != nil {
		return nil, err
	}
	if nonEmpty && n.Value == "" {
		return nil, env.errorf(n, msgUnexpectedValue, "")
	}
	return copied(n), nil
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
		text, err := env.readText(value, false)
		errs.add(err)
		add(out, copied(key), text)
	}
	return out, errs.err()
}

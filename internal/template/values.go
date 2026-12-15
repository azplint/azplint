package template

import (
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Readers of the values that many keys have. They check a value and return it
// as the server writes it.

func (env *Env) readText(n *yaml.Node, nonEmpty bool) (*yaml.Node, error) {
	if err := env.expectScalar(n); err != nil {
		return nil, err
	}
	if err := env.notLiteral(n); err != nil {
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
	if env.stands(n, false) {
		return nil, errStands
	}
	if err := env.notLiteral(n); err != nil {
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
	return env.readMapping(n, func(_, value *yaml.Node) (*yaml.Node, error) {
		return env.readText(value, false)
	})
}

// readTextList reads a list of strings.
func (env *Env) readTextList(n *yaml.Node, nonEmpty bool) (*yaml.Node, error) {
	return env.readList(n, func(item *yaml.Node) (*yaml.Node, error) { return env.readText(item, nonEmpty) })
}

// readNamed reads a scalar that names something, which the server writes as a
// mapping with one key: "pool: x" becomes "pool: {name: x}".
func (env *Env) readNamed(n *yaml.Node, key string) (*yaml.Node, error) {
	name, err := env.readText(n, true)
	out := mappingNode()
	add(out, plain(key), name)
	return out, err
}

// int32Value converts s to an integer as the server does: decimal digits with
// an optional sign, in the range of an Int32.
func int32Value(s string) (int64, bool) {
	n, err := strconv.ParseInt(s, 10, 32)
	return n, err == nil
}

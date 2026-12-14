// Package template expands a pipeline file into the pipeline the server runs.
package template

import (
	"bytes"
	"io"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/yamlout"
)

// Env is what is known at a place in a file.
type Env struct {
	File string // as the server names it: "/azure-pipelines.yml"
}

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
	if err := dec.Decode(&second); err != io.EOF {
		return nil, notImplemented("a file with more than one document")
	}
	root := doc.Content[0]
	markPlain(root)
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

// ExpandPipeline expands a pipeline and returns it as the server writes it:
// root steps go into a job named Job, in a stage named __default.
func ExpandPipeline(root *yaml.Node, env *Env) (*yaml.Node, error) {
	if err := checkSupported(root); err != nil {
		return nil, err
	}
	if err := env.expectMapping(root); err != nil {
		return nil, err
	}

	out := mappingNode()
	var steps *yaml.Node
	var stages *yaml.Node
	seen := keySet{}
	var errs errList
	for i := 0; i+1 < len(root.Content); i += 2 {
		key, value := root.Content[i], root.Content[i+1]
		if !seen.add(key.Value) {
			errs.add(env.errorf(key, msgAlreadyDefined, key.Value))
			continue
		}
		switch key.Value {
		case "trigger", "pr":
			trigger, err := env.readTrigger(value)
			errs.add(err)
			add(out, copied(key), trigger)
		case "steps":
			var err error
			steps, err = env.readSteps(value)
			errs.add(err)
			job := mappingNode()
			add(job, plain("job"), plain("Job"))
			add(job, copied(key), steps)
			stage := mappingNode()
			add(stage, plain("stage"), plain("__default"))
			add(stage, plain("jobs"), sequenceNode(job))
			stages = sequenceNode(stage)
		default:
			errs.add(env.errorf(key, msgUnexpectedValue, key.Value))
		}
	}
	if len(errs) > 0 {
		return nil, errs.limited().err()
	}
	if stages == nil {
		return nil, serverErrorf("The pipeline must contain at least one stage with no dependencies.")
	}
	if err := env.checkSteps("Job", steps.Content); err != nil {
		return nil, err
	}
	add(out, plain("stages"), stages) // last, wherever steps stands
	return out, nil
}

// readTrigger reads the none of a trigger or pr, which becomes
// "enabled: false".
func (env *Env) readTrigger(n *yaml.Node) (*yaml.Node, error) {
	if n.Value != "none" {
		return nil, env.errorf(n, msgUnexpectedValue, n.Value)
	}
	out := mappingNode()
	add(out, plain("enabled"), plain("false"))
	return out, nil
}

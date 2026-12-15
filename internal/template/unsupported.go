package template

import (
	"go.yaml.in/yaml/v3"
)

// checkSupported returns a NotImplementedError if the pipeline has YAML that
// azplint can't expand yet. What else it can't is found where it is read.
func checkSupported(root *yaml.Node) error {
	if what := missingYAML(root); what != "" {
		return notImplemented(what)
	}
	return nil
}

// missingYAML looks for what can stand anywhere in the file, in n and
// everything under it. It returns what it found, or "".
func missingYAML(n *yaml.Node) string {
	if n.Anchor != "" || n.Kind == yaml.AliasNode { // &name or *name
		return "anchors"
	}
	if n.Kind == yaml.MappingNode {
		for i := 0; i < len(n.Content); i += 2 {
			if key := n.Content[i]; key.Kind != yaml.ScalarNode { // [a, b]: c
				return "keys that aren't scalars"
			}
		}
	}
	for _, child := range n.Content {
		if what := missingYAML(child); what != "" {
			return what
		}
	}
	return ""
}

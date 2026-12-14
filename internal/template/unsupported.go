package template

import (
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// What the server accepts and azplint can't expand yet. A pipeline with any of
// it gets a NotImplementedError, not a wrong result.
var (
	missingRootKeys = []string{
		"appendCommitMessageToRunName", "container", "continueOnError", "extends", "jobs", "lockBehavior", "name",
		"parameters", "phases", "pool", "queue", "resources", "schedules", "server", "services", "stages", "strategy",
		"variables", "workspace",
	}
	missingStepKinds = []string{
		"downloadBuild", "getPackage", "template",
	}
)

// checkSupported returns a NotImplementedError if the pipeline has a key or
// YAML that azplint can't expand yet. Steps are checked where they are read.
func checkSupported(root *yaml.Node) error {
	if what := missingYAML(root); what != "" {
		return notImplemented(what)
	}
	if root.Kind != yaml.MappingNode {
		return nil
	}
	for _, key := range keys(root) {
		if slices.Contains(missingRootKeys, key) {
			return notImplemented(key)
		}
	}
	return nil
}

// missingYAML looks for what can stand anywhere in the file, in n and
// everything under it. It returns what it found, or "".
func missingYAML(n *yaml.Node) string {
	if n.Anchor != "" || n.Kind == yaml.AliasNode { // &name or *name
		return "anchors"
	}
	if strings.Contains(n.Value, "${{") {
		return "template expressions"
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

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
		"downloadBuild", "getPackage", "task", "template",
	}
)

// checkSupported returns a NotImplementedError if the pipeline has a part
// azplint can't expand yet.
func checkSupported(root *yaml.Node) error {
	if what := missingYAML(root); what != "" {
		return notImplemented(what)
	}
	if root.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		key, value := root.Content[i].Value, root.Content[i+1]
		switch {
		case slices.Contains(missingRootKeys, key):
			return notImplemented(key)
		case (key == "trigger" || key == "pr") && value.Kind != yaml.ScalarNode:
			return notImplemented(key + " other than none")
		case key == "steps":
			if what := missingInSteps(value); what != "" {
				return notImplemented(what)
			}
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

func missingInSteps(steps *yaml.Node) string {
	for _, step := range steps.Content {
		if step.Kind != yaml.MappingNode || len(step.Content) == 0 {
			continue
		}
		if kind := step.Content[0].Value; slices.Contains(missingStepKinds, kind) {
			return "a step of kind " + kind
		}
	}
	return ""
}

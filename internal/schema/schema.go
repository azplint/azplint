// Package schema reads the YAML schema Azure DevOps serves for pipelines
// (_apis/distributedtask/yamlschema) into units, one a line in units.txt: a
// key a mapping may have, a value a key or a definition takes, a form the
// server marks deprecated.
//
//	key job{job}.timeoutInMinutes
//	enum step{checkout}.clean = true
//	enum lockBehavior = runLatest
//	deprecated pipeline.phases: This option is deprecated, use `jobs` instead
//
// A place is a definition of the schema; {key} names the branch whose first
// key is key, as the server tells a job from a deployment. The values of a
// definition, such as boolean's, are its own units, not those of each key of
// it. Of the task steps only the keys every task has are units: the tasks and
// their inputs are internal/tasks'.
package schema

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// MinUnits is fewer than the schema has: with less, something is wrong.
const MinUnits = 300

//go:embed units.txt
var unitsTxt string

// Known returns the units of units.txt.
func Known() []string {
	return strings.Split(strings.TrimSpace(unitsTxt), "\n")
}

// Units returns the units of a schema, sorted.
func Units(data []byte) ([]string, error) {
	var s struct {
		Definitions map[string]any `json:"definitions"`
	}
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte("\uFEFF")), &s); err != nil {
		return nil, err
	}
	if len(s.Definitions) == 0 {
		return nil, errors.New("no definitions")
	}
	set := map[string]bool{}
	for name, d := range s.Definitions {
		switch name {
		case "tasks":
			continue
		case "task": // its branches are the tasks
			if node, ok := d.(map[string]any); ok {
				props, _ := node["properties"].(map[string]any)
				for key := range props {
					set["key task{task}."+key] = true
				}
			}
			continue
		}
		walk(set, d, name)
		for _, v := range values(d) {
			set["enum "+name+" = "+v] = true
		}
	}
	return slices.Sorted(maps.Keys(set)), nil
}

// walk adds the keys, the values and the deprecated forms of node, at the
// place where.
func walk(set map[string]bool, v any, where string) {
	node, ok := v.(map[string]any)
	if !ok {
		return
	}
	if msg, ok := node["deprecationMessage"].(string); ok && msg != "" {
		set["deprecated "+where+": "+msg] = true
	}
	if props, ok := node["properties"].(map[string]any); ok {
		if first, ok := node["firstProperty"].([]any); ok && len(first) > 0 {
			where += fmt.Sprintf("{%v}", first[0])
		}
		for key, p := range props {
			set["key "+where+"."+key] = true
			for _, v := range values(p) {
				set["enum "+where+"."+key+" = "+v] = true
			}
			walk(set, p, where+"."+key)
		}
	}
	for _, kw := range []string{"anyOf", "oneOf", "allOf"} {
		list, _ := node[kw].([]any)
		for _, b := range list {
			walk(set, b, where)
		}
	}
}

// literalRE is a pattern that takes one value only.
var literalRE = regexp.MustCompile(`^\^([\w.-]+)\$$`)

// values returns the values node itself lists: an enum, or patterns of one
// value each. Those of a definition it names are the definition's.
func values(v any) []string {
	node, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	var out []string
	list, _ := node["enum"].([]any)
	for _, e := range list {
		out = append(out, fmt.Sprint(e))
	}
	if p, ok := node["pattern"].(string); ok {
		if m := literalRE.FindStringSubmatch(p); m != nil {
			out = append(out, m[1])
		}
	}
	for _, kw := range []string{"anyOf", "oneOf"} {
		list, _ := node[kw].([]any)
		for _, b := range list {
			out = append(out, values(b)...)
		}
	}
	return out
}

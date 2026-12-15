package tasks

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
)

// FromServer reads the server's answer to GET _apis/distributedtask/tasks: the
// versions of the tasks of an organization. Those of extensions are left out
// but with extensions.
func FromServer(r io.Reader, extensions bool) ([]Version, error) {
	var answer struct{ Value []serverTask }
	if err := json.NewDecoder(r).Decode(&answer); err != nil {
		return nil, fmt.Errorf("the list of tasks: %w", err)
	}
	var versions []Version
	for _, t := range answer.Value {
		if extensions || t.ContributionIdentifier == "" {
			versions = append(versions, t.version())
		}
	}
	return versions, nil
}

// serverTask is a version of a task in the server's answer.
type serverTask struct {
	ID, Name               string
	Version                struct{ Major int }
	RunsOn                 []string
	Deprecated             bool
	RetiredDate            string // 2024-01-31T00:00:00Z
	Execution              map[string]any
	Inputs                 []serverInput
	DataSourceBindings     []struct{ Target string } // inputs whose options come from a service
	ContributionIdentifier string                    // the extension it is from
}

type serverInput struct {
	Name, Type, DefaultValue, VisibleRule string
	Aliases                               []string
	Required                              bool
	Options                               map[string]string // by value, the text shown for it
	Properties                            map[string]string
}

// version keeps what azplint needs of a task.
func (t serverTask) version() Version {
	v := Version{
		ID:         t.ID,
		Name:       t.Name,
		Major:      t.Version.Major,
		Agent:      slices.Contains(t.RunsOn, "Agent"),
		Server:     slices.Contains(t.RunsOn, "Server") || slices.Contains(t.RunsOn, "ServerGate"),
		Deprecated: t.Deprecated,
		Handlers:   slices.Sorted(maps.Keys(t.Execution)),
	}
	v.Retired, _, _ = strings.Cut(t.RetiredDate, "T")
	for _, in := range t.Inputs {
		kept := Input{
			Name:     in.Name,
			Aliases:  in.Aliases,
			Type:     in.Type,
			Required: in.Required && in.DefaultValue == "" && in.VisibleRule == "",
		}
		if in.Type == "string" {
			kept.Type = ""
		}
		if !t.takesOtherValues(in) {
			kept.Options = slices.Sorted(maps.Keys(in.Options))
		}
		v.Inputs = append(v.Inputs, kept)
	}
	return v
}

// takesOtherValues reports whether an input can have a value that isn't among
// its options.
func (t serverTask) takesOtherValues(in serverInput) bool {
	if in.Type != "pickList" && in.Type != "radio" || strings.EqualFold(in.Properties["EditableOptions"], "true") {
		return true
	}
	for _, binding := range t.DataSourceBindings {
		if binding.Target == in.Name {
			return true
		}
	}
	return false
}

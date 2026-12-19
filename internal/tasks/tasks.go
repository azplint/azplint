// Package tasks knows the tasks built into Azure Pipelines, the same in every
// organization.
package tasks

import (
	"bytes"
	"cmp"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"uuid"
)

// The ids of the tasks that the steps checkout and download become. They aren't
// in the server's list of tasks.
const (
	CheckoutID = "6d15af64-176c-496d-b583-fd2ae21d4df4"
	DownloadID = "30f35852-3f7e-4c0c-9a88-e127b4f97211"
)

// PublishID is the id of the task that the steps publish and upload become:
// PublishPipelineArtifact.
const PublishID = "ecdc45f6-832d-4ad9-b52b-ee49e94659be"

// Version is a major version of a task.
type Version struct {
	ID    string `json:"id"`
	Name  string `json:"name"` // the name of the task in this version
	Major int    `json:"major"`
	// Agent and Server say in which jobs it can be: those that run on an agent,
	// and those that run on the server. A few are in neither, only in
	// deployment groups.
	Agent  bool `json:"agent,omitempty"`
	Server bool `json:"server,omitempty"`

	Deprecated bool   `json:"deprecated,omitempty"`
	Retired    string `json:"retired,omitempty"` // the day it stops working: 2024-01-31
	// Handlers are what can run it, such as Node20_1 and PowerShell3.
	Handlers []string `json:"handlers,omitempty"`
	Inputs   []Input  `json:"inputs,omitempty"`
}

// Input is an input of a task.
type Input struct {
	Name    string   `json:"name"`
	Aliases []string `json:"aliases,omitempty"` // other names it can be given by
	Type    string   `json:"type,omitempty"`    // such as boolean; empty for a string
	// Options are the only values it can have; empty if it can have others.
	Options []string `json:"options,omitempty"`
	// Required: the task fails without it, whatever the other inputs are.
	Required bool `json:"required,omitempty"`
}

// List finds tasks.
//
// A task has an id, which stays when it is renamed: ShellScript is the old
// name of Bash. Each of its names takes every version of the id.
type List struct {
	ids      map[string]string // by name in lower case; "" if tasks share it
	versions map[string][]Version
	// Fresh, if set, gives the versions as they are now, for a list that
	// may be old, or nil if it can't. Refresh calls it once.
	Fresh func() []Version
}

// Refresh makes the list the versions Fresh gives, once, and reports whether
// it did.
func (l *List) Refresh() bool {
	if l.Fresh == nil { // Builtin's too, which is shared
		return false
	}
	fresh := l.Fresh
	l.Fresh = nil
	versions := fresh()
	if versions == nil {
		return false
	}
	*l = *NewList(versions)
	return true
}

//go:embed tasks.json
var builtinJSON []byte

// Builtin returns the list that comes with azplint: tasks.json, written by
// internal/tasks/update.
var Builtin = sync.OnceValue(func() *List {
	versions, err := Read(builtinJSON)
	if err != nil {
		panic(err)
	}
	return NewList(versions)
})

// NewList returns a list of the given versions, and of the tasks of the steps
// checkout and download.
func NewList(versions []Version) *List {
	l := &List{ids: map[string]string{}, versions: map[string][]Version{
		// Known by their ids only: no step can name them.
		CheckoutID: {{ID: CheckoutID, Name: "Checkout", Major: 1, Agent: true}},
		DownloadID: {{ID: DownloadID, Name: "Download", Major: 1, Agent: true}},
	}}
	for _, v := range versions {
		name := strings.ToLower(v.Name)
		if id, ok := l.ids[name]; ok && id != v.ID {
			l.ids[name] = "" // two tasks, from two extensions or one and the server
		} else {
			l.ids[name] = v.ID
		}
		l.versions[v.ID] = append(l.versions[v.ID], v)
	}
	return l
}

// Versions returns the versions of a task, given by its name in any case or by
// its id, or nil if there is no such task or more than one has the name.
func (l *List) Versions(task string) []Version {
	if id, ok := parseID(task); ok {
		return l.versions[id]
	}
	return l.versions[l.ids[strings.ToLower(task)]]
}

// Major returns a major version of a task, given by its name in any case or by
// its id, or nil if there is no such version.
func (l *List) Major(task string, major int) *Version {
	versions := l.Versions(task)
	for i := range versions {
		if versions[i].Major == major {
			return &versions[i]
		}
	}
	return nil
}

// Newest returns the newest version of old's task above it that isn't
// deprecated and runs in every kind of job old runs in, a renamed one too,
// or nil if there is none.
func (l *List) Newest(old Version) *Version {
	var newest *Version
	versions := l.Versions(old.ID)
	for i := range versions {
		v := &versions[i]
		fits := (v.Agent || !old.Agent) && (v.Server || !old.Server)
		if fits && !v.Deprecated && v.Major > old.Major && (newest == nil || v.Major > newest.Major) {
			newest = v
		}
	}
	return newest
}

// Shared reports whether more than one task has the name.
func (l *List) Shared(name string) bool {
	id, ok := l.ids[strings.ToLower(name)]
	return ok && id == ""
}

// Read reads what Write has written.
func Read(data []byte) ([]Version, error) {
	var versions []Version
	if err := json.Unmarshal(data, &versions); err != nil {
		return nil, fmt.Errorf("list of tasks: %w", err)
	}
	return versions, nil
}

// Write returns the versions as JSON, sorted, with one on each line, so that a
// change of the file shows what has changed.
func Write(versions []Version) ([]byte, error) {
	sorted := slices.SortedFunc(slices.Values(versions), func(a, b Version) int {
		return cmp.Or(
			strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)),
			cmp.Compare(a.Major, b.Major),
			strings.Compare(a.ID, b.ID),
		)
	})
	var lines [][]byte
	for _, v := range sorted {
		line, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	return slices.Concat([]byte("[\n"), bytes.Join(lines, []byte(",\n")), []byte("\n]\n")), nil
}

// parseID reads an id in any form the server takes, with dashes or without, in
// {} or (), and returns it in lower case with dashes.
func parseID(s string) (string, bool) {
	if len(s) == 38 && s[0] == '(' && s[37] == ')' {
		s = s[1:37] // uuid.Parse doesn't know this form
	}
	if len(s) > 38 {
		return "", false // and knows urn:uuid:..., which the server doesn't
	}
	id, err := uuid.Parse(s)
	return id.String(), err == nil
}

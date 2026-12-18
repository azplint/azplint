package template

import (
	"strings"
	"testing"
	"testing/fstest"
)

// TestUnknownParts: a part of the organization that isn't known, as without
// the token's scope for it, is unchecked, as without an organization; it
// doesn't make a check fail.
func TestUnknownParts(t *testing.T) {
	pipeline := func(resources string) []byte {
		return []byte("resources:\n" + resources + "steps:\n- script: a\n")
	}
	otherPipeline := pipeline("  pipelines:\n  - pipeline: up\n    project: Other\n    source: build\n")
	github := pipeline("  repositories:\n  - repository: r\n    type: github\n    name: o/r\n    endpoint: gh\n    ref: main\n")
	tests := []struct {
		name string
		org  *Organization
		data []byte
		want string // a part of the error, "" for none
	}{
		{"pipeline of another project, projects unknown", &Organization{Project: "web", Pipelines: []string{"build"}}, otherPipeline, "not implemented yet"},
		{"pipeline of a project, its name unknown", &Organization{Pipelines: []string{"build"}}, otherPipeline, "not implemented yet"},
		{"own pipeline, its name unknown", &Organization{Pipelines: []string{"build"}}, pipeline("  pipelines:\n  - pipeline: up\n    source: build\n"), ""},
		{"github, connections unknown", &Organization{Project: "web"}, github, ""},
		{"github, connections known", &Organization{Project: "web", ServiceConnections: []string{"other"}}, github, "references endpoint gh which does not exist"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := &Env{
				File:         "/azure-pipelines.yml",
				System:       SystemVariables("refs/heads/main", ""),
				Repository:   &Repository{Files: fstest.MapFS{}},
				Organization: tt.org,
			}
			_, err := Expand(tt.data, env)
			switch {
			case tt.want == "" && err != nil:
				t.Errorf("got %v", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Errorf("got %v, want %q in it", err, tt.want)
			}
		})
	}
}

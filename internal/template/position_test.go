package template

import (
	"testing"
	"testing/fstest"

	"go.yaml.in/yaml/v3"
)

func TestPosition(t *testing.T) {
	files := fstest.MapFS{
		"steps.yml": {Data: []byte("parameters:\n  - {name: text, type: string}\nsteps:\n  - script: echo\n    displayName: ${{ parameters.text }}\n")},
	}
	pipeline := "steps:\n  - template: steps.yml\n    parameters:\n      text: from the pipeline\n  - bash: echo\n"
	env := &Env{
		File:       "/azure-pipelines.yml",
		System:     SystemVariables("refs/heads/main", ""),
		Repository: &Repository{Files: files},
	}
	got, err := Expand([]byte(pipeline), env)
	if err != nil {
		t.Fatal(err)
	}
	stage := child(got, "stages").Content[0] // which the server makes
	steps := child(child(stage, "jobs").Content[0], "steps")
	tests := []struct {
		name      string
		node      *yaml.Node
		file      string
		line, col int
	}{
		{"made by the server", stage, "/azure-pipelines.yml", 0, 0},
		{"from a template", child(child(steps.Content[0], "inputs"), "script"), "/steps.yml", 4, 13},
		{"an expression in a template", child(steps.Content[0], "displayName"), "/steps.yml", 5, 18},
		{"from the pipeline", child(child(steps.Content[1], "inputs"), "script"), "/azure-pipelines.yml", 5, 11},
	}
	for _, tt := range tests {
		file, line, col := env.Position(tt.node)
		if file != tt.file || line != tt.line || col != tt.col {
			t.Errorf("%s: %s:%d:%d, want %s:%d:%d", tt.name, file, line, col, tt.file, tt.line, tt.col)
		}
	}
}

// TestAtInPath: a pipeline in a folder with an @ in its name reads its
// relative templates from that folder, and a template's file name says which
// repository it is from by the alias it was read with, not by the @ in its
// path (probed 2026-12-17).
func TestAtInPath(t *testing.T) {
	files := fstest.MapFS{
		"pkg/@scope/t.yml": {Data: []byte("steps:\n- template: u.yml\n")},
		"pkg/@scope/u.yml": {Data: []byte("steps:\n- script: echo u\n")},
	}
	env := &Env{
		File:       "/pkg/@scope/entry.yml",
		System:     SystemVariables("refs/heads/main", ""),
		Repository: &Repository{Files: files},
	}
	got, err := Expand([]byte("steps:\n- template: t.yml\n"), env)
	if err != nil {
		t.Fatal(err)
	}
	step := child(child(child(got, "stages").Content[0], "jobs").Content[0], "steps").Content[0]
	if file, line, _ := env.Position(child(child(step, "inputs"), "script")); file != "/pkg/@scope/u.yml" || line != 2 {
		t.Errorf("the step is at %s:%d, want /pkg/@scope/u.yml:2", file, line)
	}
	_, err = Expand([]byte("steps:\n- template: nope.yml\n"), env)
	if want := "/pkg/@scope/entry.yml: File /pkg/@scope/nope.yml not found in the repository."; err == nil || err.Error() != want {
		t.Errorf("got %v, want %s", err, want)
	}
}

// TestAtInPathPassed: a relative template passed as a step from a pipeline in
// a folder with an @ is read from that folder, also by a template elsewhere
// (probed 2026-12-17).
func TestAtInPathPassed(t *testing.T) {
	takesSteps := []byte("parameters:\n- name: steps\n  type: stepList\n  default: []\nsteps:\n- ${{ parameters.steps }}\n")
	files := fstest.MapFS{
		"pkg/@scope/u.yml": {Data: []byte("steps:\n- script: echo u\n")},
		"other/p.yml":      {Data: takesSteps},
	}
	env := &Env{
		File:       "/pkg/@scope/entry.yml",
		System:     SystemVariables("refs/heads/main", ""),
		Repository: &Repository{Files: files},
	}
	got, err := Expand([]byte("steps:\n- template: /other/p.yml\n  parameters:\n    steps:\n    - template: u.yml\n"), env)
	if err != nil {
		t.Fatal(err)
	}
	step := child(child(child(got, "stages").Content[0], "jobs").Content[0], "steps").Content[0]
	if script := child(child(step, "inputs"), "script"); script == nil || script.Value != "echo u" {
		t.Errorf("the step is %v, want the script of u.yml", step)
	}
}

// TestRepositoryOf: a template of another repository is of the repository its
// resource declares, whatever letter case the reference spells it in.
func TestRepositoryOf(t *testing.T) {
	env := &Env{
		File:       "/azure-pipelines.yml",
		System:     SystemVariables("refs/heads/main", ""),
		Repository: &Repository{Files: fstest.MapFS{}},
		OpenRepository: func(RepositoryResource) (*Repository, error) {
			return &Repository{Files: fstest.MapFS{"t.yml": {Data: []byte("steps:\n- script: echo t\n")}}}, nil
		},
	}
	pipeline := "resources:\n  repositories:\n  - repository: shared\n    type: git\n    name: shared\nsteps:\n- template: t.yml@SHARED\n"
	if _, err := Expand([]byte(pipeline), env); err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{"/t.yml@SHARED": "shared", "/azure-pipelines.yml": ""} {
		if got := env.RepositoryOf(file); got != want {
			t.Errorf("RepositoryOf(%s) = %q, want %q", file, got, want)
		}
	}
}

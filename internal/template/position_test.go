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

package template

import (
	"fmt"
	"strings"
	"testing"
	"testing/fstest"

	"go.yaml.in/yaml/v3"
)

// TestDepthOfParameters expands wrappers that each pass on steps, a template
// among them, as a parameter: the depth of the template is that of where it
// is written, not unknown.
func TestDepthOfParameters(t *testing.T) {
	const wrappers = 24 // the old count of unknown depths stopped at this many
	files := fstest.MapFS{"last.yml": {Data: []byte("steps:\n  - script: last\n")}}
	for i := range wrappers {
		next := fmt.Sprintf("w%d.yml", i+1)
		if i+1 == wrappers {
			next = "end.yml"
		}
		files[fmt.Sprintf("w%d.yml", i)] = &fstest.MapFile{Data: []byte("parameters:\n  - {name: steps, type: stepList}\nsteps:\n  - template: " + next + "\n    parameters:\n      steps:\n        - ${{ parameters.steps }}\n")}
	}
	files["end.yml"] = &fstest.MapFile{Data: []byte("parameters:\n  - {name: steps, type: stepList}\nsteps:\n  - ${{ parameters.steps }}\n")}
	pipeline := "steps:\n  - template: w0.yml\n    parameters:\n      steps:\n        - template: last.yml\n"
	env := &Env{
		File:       "/azure-pipelines.yml",
		System:     SystemVariables("refs/heads/main", ""),
		Repository: &Repository{Files: files},
	}
	got, err := Expand([]byte(pipeline), env)
	if err != nil {
		t.Fatal(err)
	}
	if out, _ := yaml.Marshal(got); !strings.Contains(string(out), "script: last") {
		t.Errorf("got:\n%s", out)
	}
}

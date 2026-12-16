package template

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/yamlout"
)

// FuzzExpand expands any file: a mistake must be an error, never a panic, and
// what expands must print as YAML that reads back. The file is also t.yml, so
// it can be its own template; the organization and its repositories are
// those of the cases. go test runs the seeds; go test -fuzz=FuzzExpand
// ./internal/template tries new files until stopped.
func FuzzExpand(f *testing.F) {
	for _, data := range casePipelines(f) {
		f.Add(data)
	}
	system := caseSystem("refs/heads/main")
	f.Fuzz(func(t *testing.T, data []byte) {
		root, err := Expand(data, &Env{
			File:           "/azure-pipelines.yml",
			System:         system,
			Organization:   caseOrganization,
			OpenRepository: openCaseRepository,
			Repository: &Repository{
				Files: fstest.MapFS{
					"azure-pipelines.yml": {Data: data},
					"t.yml":               {Data: data},
				},
				URL:     caseRepository,
				Branch:  "refs/heads/main",
				Version: "<commit>",
			},
		})
		if err != nil {
			return
		}
		out := yamlout.Marshal(root)
		var n yaml.Node
		if err := yaml.Unmarshal([]byte(out), &n); err != nil {
			t.Fatalf("the output doesn't read back: %v\n%s", err, out)
		}
	})
}

// casePipelines are a sample of the cases' pipelines, the seeds: every 50th,
// as all of them take a minute.
func casePipelines(f *testing.F) [][]byte {
	var out [][]byte
	i := 0
	err := filepath.WalkDir(casesDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.Name() != "azure-pipelines.yml" {
			return err
		}
		i++
		if i%50 != 1 {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out = append(out, data)
		return nil
	})
	if err != nil {
		f.Fatal(err)
	}
	if len(out) == 0 {
		f.Fatal("no pipeline in the cases")
	}
	return out
}

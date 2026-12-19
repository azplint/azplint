package lint

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestDeprecated(t *testing.T) {
	sources := map[string][]byte{
		"/azure-pipelines.yml": []byte("resources:\n- repo: self\nqueue: q\nphases:\n- phase: a\n  queue: q\n  steps:\n  - upload: x\n- ${{ if true }}:\n  - phase: b\n    server: true\n- template: t.yml\n"),
		"/t.yml":               []byte("steps:\n- ${{ if true }}:\n  - upload: y\n"),
		"/new.yml":             []byte("resources:\n  repositories:\n  - repository: r\n    type: git\n    name: r\n    checkoutOptions: {clean: true}\njobs:\n- job: a\n  pool: q\n  steps:\n  - publish: x\n"),
		"/not-yaml.yml":        []byte("steps: [\n"),
	}
	l := &linter{opts: Options{Sources: sources}, sources: readSources(sources)}
	l.deprecated()
	var got []string
	for _, f := range l.findings {
		got = append(got, fmt.Sprintf("%s:%d:%d %s", f.File, f.Line, f.Col, strings.TrimPrefix(f.Message, "This option is deprecated, ")))
	}
	want := []string{
		"/azure-pipelines.yml:1:1 This form of resources is deprecated, write `resources: repositories: - repository: self` with the same keys",
		"/azure-pipelines.yml:3:1 use pool instead",
		"/azure-pipelines.yml:4:1 use `jobs` instead",
		"/azure-pipelines.yml:5:3 use `job` (inside `jobs`) instead",
		"/azure-pipelines.yml:6:3 use pool instead",
		"/azure-pipelines.yml:10:5 use `job` (inside `jobs`) instead",
		"/azure-pipelines.yml:11:5 use pool:server instead",
		"/azure-pipelines.yml:8:5 use `publish` instead",
		"/new.yml:6:5 This location is deprecated: set clean, fetchDepth, lfs, submodules and persistCredentials on the repository's `checkout` step",
		"/t.yml:3:5 use `publish` instead",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

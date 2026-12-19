package lint

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// ignoredFindings lints src, with sources as the files' texts, and gives the
// findings of the rules in ignored.go as rule severity line:col where.
func ignoredFindings(t *testing.T, src string, sources map[string][]byte, azureRepos bool) []string {
	t.Helper()
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(src), &doc); err != nil {
		t.Fatal(err)
	}
	res := Lint(&doc, Options{
		File:       "/azure-pipelines.yml",
		Position:   func(n *yaml.Node) (string, int, int) { return "/azure-pipelines.yml", n.Line, n.Column },
		Sources:    sources,
		AzureRepos: func() bool { return azureRepos },
	})
	var got []string
	for _, f := range res.Findings {
		if slices.Contains([]string{"run-number", "dotted-variable", "env-macro", "pr-azure-repos"}, f.Rule) {
			got = append(got, fmt.Sprintf("%s %s %d:%d %s", f.Rule, f.Severity, f.Line, f.Col, f.Where))
		}
	}
	return got
}

func TestRunNumber(t *testing.T) {
	for _, tc := range []struct {
		name, want string
	}{
		{"$(Date:yyyyMMdd)$(Rev:.r)", ""},
		{"release-$(Build.SourceBranchName)-$(Rev:r)", ""},
		{"rel:$(Rev:r)", "warning"},
		{"run.", "warning"},
		{"$(Build.SourceBranch)-$(Rev:r)", ""}, // refs_heads_main-1
		{strings.Repeat("a", 254), ""},
		{strings.Repeat("a", 255), "error"},
		{strings.Repeat("a", 256), "warning"},
		{strings.Repeat("a", 250) + "$(Rev:r)", ""}, // the macro's length isn't known
		{strings.Repeat("a", 256) + "$(Rev:r)", "warning"},
		{strings.Repeat("a", 255) + "$(Rev:r)", "warning"},
		// The server counts UTF-16 units (runs 1069-1071): an emoji is two,
		// é is one.
		{strings.Repeat("😀", 127), ""},
		{strings.Repeat("😀", 127) + "a", "error"},
		{strings.Repeat("😀", 128), "warning"},
		{strings.Repeat("é", 254), ""},
		{strings.Repeat("é", 255), "error"},
	} {
		got := ignoredFindings(t, fmt.Sprintf("name: %q\nsteps: []\n", tc.name), nil, false)
		want := []string(nil)
		if tc.want != "" {
			want = []string{"run-number " + tc.want + " 1:7 "}
		}
		if !slices.Equal(got, want) {
			t.Errorf("name %.40q: got %q, want %q", tc.name, got, want)
		}
	}
}

func TestDottedVariable(t *testing.T) {
	src := `
variables:
- {name: a.b, value: x}
- {name: c, value: "$[ variables.a.b ]"}
- {name: d, value: "$[ variables['a.b'] ]"}
stages:
- stage: s
  condition: eq(variables.Build.SourceBranch, 'refs/heads/main')
  jobs:
  - job: j
    condition: eq(variables['Build.SourceBranch'], 'refs/heads/main')
    steps:
    - script: x
      condition: and(succeeded(), ne(variables.Build.Reason, 'PullRequest'))
    - script: y
      condition: eq(dependencies.a.outputs['s.v'], 'x')
`
	file := `variables:
  e: ${{ variables.a.b }}
  f: ${{ variables['a.b'] }}
  # ${{ variables.in.comment }}
  ${{ if eq(variables.Build.Reason, 'Manual') }}:
    g: ${{ parameters.p.q }}
`
	got := ignoredFindings(t, src, map[string][]byte{"/azure-pipelines.yml": []byte(file)}, false)
	want := []string{
		"dotted-variable error 14:18 job 'j', step 1 (step)",
		"dotted-variable error 2:6 ",
		"dotted-variable error 4:20 ",
		"dotted-variable error 5:3 ",
		"dotted-variable error 8:14 stage 's'",
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestEnvMacro(t *testing.T) {
	src := inJob(`
- script: x
  env: {$(k): v, K: $(k), PREFIX_$(k): w}
`)
	got := ignoredFindings(t, src, nil, false)
	want := []string{"env-macro error 7:13 job 'Job', step 1 (step)", "env-macro error 7:31 job 'Job', step 1 (step)"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestPRAzureRepos(t *testing.T) {
	for _, tc := range []struct {
		src   string
		azure bool
		want  int
	}{
		{"pr: [main]\nsteps: []\n", true, 1},
		{"pr:\n  branches: {include: ['*']}\nsteps: []\n", true, 1},
		{"pr: {enabled: false}\nsteps: []\n", true, 0}, // pr: none, expanded
		{"pr: [main]\nsteps: []\n", false, 0},
		{"steps: []\n", true, 0},
	} {
		if got := ignoredFindings(t, tc.src, nil, tc.azure); len(got) != tc.want {
			t.Errorf("%q, azure %v: got %q", tc.src, tc.azure, got)
		}
	}
}

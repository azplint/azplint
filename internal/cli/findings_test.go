package cli

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/azplint/azplint/internal/lint"
	"github.com/azplint/azplint/internal/template"
)

func TestWriteFindings(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	at := func(file string, line int, where string) lint.Finding {
		return lint.Finding{Rule: "unknown-input", Severity: lint.Error, Where: where, Message: "Bash@3 has no input 'scrpt'.", File: file, Line: line, Col: 7}
	}
	inShared := at("/steps.yml@shared", 2, "job 'a', step 2 (Bash@3)")
	inShared.Repository = "shared"
	found := []lint.Finding{
		at("/templates/build.yml", 12, "job 'b', step 1 (Bash@3)"),
		at("/azure-pipelines.yml", 3, "job 'a', step 1 (Bash@3)"),
		// The same place again, from a second use of the template.
		at("/templates/build.yml", 12, "job 'c', step 1 (Bash@3)"),
		at("/templates/build.yml", 12, "job 'd', step 1 (Bash@3)"),
		inShared,
		{Rule: "deprecated", Severity: lint.Warning, Message: "phases is deprecated.", File: "/azure-pipelines.yml"},
	}
	var out strings.Builder
	if err := writeFindings(&out, "text", lint.Result{Findings: local(root, root, found)}); err != nil {
		t.Fatal(err)
	}
	want := `/steps.yml@shared:2:7: error: unknown-input: job 'a', step 2 (Bash@3): Bash@3 has no input 'scrpt'.
azure-pipelines.yml: warning: deprecated: phases is deprecated.
azure-pipelines.yml:3:7: error: unknown-input: job 'a', step 1 (Bash@3): Bash@3 has no input 'scrpt'.
templates/build.yml:12:7: error: unknown-input: job 'b', step 1 (Bash@3) (and 2 more): Bash@3 has no input 'scrpt'.
`
	if out.String() != want {
		t.Errorf("got\n%s\nwant\n%s", out.String(), want)
	}
	if found[0].File != "/templates/build.yml" || !strings.HasSuffix(found[2].Where, "(Bash@3)") {
		t.Error("writeFindings changed its argument")
	}
}

func TestLocalName(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "repo")
	tests := []struct {
		file  string
		other bool
		want  string
	}{
		{"/azure-pipelines.yml", false, "repo/azure-pipelines.yml"},
		{"/ci/build.yml", false, "repo/ci/build.yml"},
		{"/steps.yml@shared", true, "/steps.yml@shared"},
		{"/packages/@scope/app/ci.yml", false, "repo/packages/@scope/app/ci.yml"},
	}
	for _, tt := range tests {
		if got := localName(root, dir, tt.file, tt.other); got != tt.want {
			t.Errorf("localName(%q) = %q, want %q", tt.file, got, tt.want)
		}
	}
	// A repository outside the working directory is named by its full path.
	if got, want := localName(root, t.TempDir(), "/a.yml", false), filepath.ToSlash(filepath.Join(root, "a.yml")); got != want {
		t.Errorf("outside: got %q, want %q", got, want)
	}
}

// TestLintIgnore: azplint-ignore comments, in the pipeline and in a template,
// and --disable.
func TestLintIgnore(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"azure-pipelines.yml": `variables:
  lower: v
steps:
- script: a
- script: b
  condition: eq(variables.lower, 'v')  # azplint-ignore: condition-status -- meant
- script: c
  # azplint-ignore: env-shadowed, condition-status
  # another comment
  env: {LOWER: x}
- script: d
  condition: eq(variables.lower, 'w')  # azplint-ignore: conditon-status
- template: steps.yml
`,
		"steps.yml": "steps:\n- script: e\n  env: {LOWER: y} # azplint-ignore: env-shadowed\n- script: f\n  env: {LOWER: z}\n",
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	lint := func(args ...string) (int, []string) {
		var stdout, stderr strings.Builder
		code := run(append([]string{"lint", "--root", dir}, args...), &stdout, &stderr)
		var got []string
		for line := range strings.Lines(stdout.String()) {
			got = append(got, strings.Join(strings.SplitN(line, ":", 6)[:5], ":"))
		}
		if stderr.String() != "" {
			t.Errorf("%v: stderr %q", args, stderr.String())
		}
		return code, got
	}
	code, got := lint()
	want := []string{
		"azure-pipelines.yml:12:14: warning: condition-status",
		"azure-pipelines.yml:12:40: warning: ignore-comment",
		"steps.yml:5:9: error: env-shadowed",
	}
	if code != exitInvalid || !slices.Equal(got, want) {
		t.Errorf("exit %d\n%s", code, strings.Join(got, "\n"))
	}
	code, got = lint("--disable", "env-shadowed", "--disable", "ignore-comment,condition-status")
	if code != exitOK || len(got) != 0 {
		t.Errorf("disabled: exit %d %q", code, got)
	}
	var stdout, stderr strings.Builder
	if code := run([]string{"lint", "--disable", "env-shadow"}, &stdout, &stderr); code != exitFailed || !strings.Contains(stderr.String(), `"env-shadow" isn't a rule`) {
		t.Errorf("unknown rule: exit %d %q", code, stderr.String())
	}
}

// TestExpandErrors: each error of a list, also of a list in it, is a finding at its place, in its
// file; one without a place is in the pipeline's file.
func TestExpandErrors(t *testing.T) {
	err := errors.Join(
		errors.Join( // a list in the list
			&template.Error{File: "/t.yml@shared", Line: 3, Col: 5, Err: errors.New("Unexpected value 'x'")},
			&template.Error{Line: 1, Col: 2, Err: errors.New("in a parameter")},
		),
		&template.YAMLError{File: "/t.yml", Err: errors.New("yaml: line 1: oops")},
		errors.New("The pipeline must contain at least one job with no dependencies."),
	)
	at := func(file string, line, col int, msg string) lint.Finding {
		return lint.Finding{Rule: lint.InvalidPipeline, Severity: lint.Error, Message: msg, File: file, Line: line, Col: col}
	}
	want := []lint.Finding{
		at("/t.yml@shared", 3, 5, "Unexpected value 'x'"),
		at("/azure-pipelines.yml", 0, 0, "(Line: 1, Col: 2): in a parameter"),
		at("/t.yml", 0, 0, "yaml: line 1: oops"),
		at("/azure-pipelines.yml", 0, 0, "The pipeline must contain at least one job with no dependencies."),
	}
	if got := expandErrors(err, "/azure-pipelines.yml"); !slices.Equal(got, want) {
		t.Errorf("got\n%+v\nwant\n%+v", got, want)
	}
	one := errors.New("one")
	if got := expandErrors(one, "/a.yml"); !slices.Equal(got, []lint.Finding{at("/a.yml", 0, 0, "one")}) {
		t.Errorf("one error: %+v", got)
	}
}

func TestPrefixed(t *testing.T) {
	var out strings.Builder
	w := &prefixed{w: &out, prefix: "a.yml: "}
	for _, s := range []string{"one\ntw", "o\n", "three\n"} {
		if _, err := io.WriteString(w, s); err != nil {
			t.Fatal(err)
		}
	}
	if want := "a.yml: one\na.yml: two\na.yml: three\n"; out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}
}

// TestCollapsePipelines: a finding of two pipelines at one place is shown for
// each.
func TestCollapsePipelines(t *testing.T) {
	f := lint.Finding{Rule: "unknown-input", Severity: lint.Warning, Message: "m", File: "t.yml", Line: 1, Col: 1}
	prod, dev := f, f
	prod.Pipeline, dev.Pipeline = "prod", "dev"
	if got := collapse([]lint.Finding{prod, dev, dev}); len(got) != 2 || got[1].Where != " (and 1 more)" {
		t.Errorf("got %+v", got)
	}
}

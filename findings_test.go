package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/azplint/azplint/internal/lint"
)

func TestWriteFindings(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	at := func(file string, line int, where string) lint.Finding {
		return lint.Finding{Rule: "unknown-input", Severity: lint.Error, Where: where, Message: "Bash@3 has no input 'scrpt'.", File: file, Line: line, Col: 7}
	}
	found := []lint.Finding{
		at("/templates/build.yml", 12, "job 'b', step 1 (Bash@3)"),
		at("/azure-pipelines.yml", 3, "job 'a', step 1 (Bash@3)"),
		// The same place again, from a second use of the template.
		at("/templates/build.yml", 12, "job 'c', step 1 (Bash@3)"),
		at("/templates/build.yml", 12, "job 'd', step 1 (Bash@3)"),
		at("/steps.yml@shared", 2, "job 'a', step 2 (Bash@3)"),
		{Rule: "deprecated", Severity: lint.Warning, Message: "phases is deprecated.", File: "/azure-pipelines.yml"},
	}
	var out strings.Builder
	writeFindings(&out, root, found)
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
	tests := []struct{ file, want string }{
		{"/azure-pipelines.yml", "repo/azure-pipelines.yml"},
		{"/ci/build.yml", "repo/ci/build.yml"},
		{"/steps.yml@shared", "/steps.yml@shared"},
	}
	for _, tt := range tests {
		if got := localName(root, dir, tt.file); got != tt.want {
			t.Errorf("localName(%q) = %q, want %q", tt.file, got, tt.want)
		}
	}
	// A repository outside the working directory is named by its full path.
	if got, want := localName(root, t.TempDir(), "/a.yml"), filepath.ToSlash(filepath.Join(root, "a.yml")); got != want {
		t.Errorf("outside: got %q, want %q", got, want)
	}
}

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	valid := write("azure-pipelines.yml", "steps:\n  - script: echo\n")
	extension := write("extension.yml", "steps:\n  - task: FromExtension@1\n")
	expression := write("expression.yml", "parameters: [{name: p, default: d}]\nsteps:\n  - script: ${{ parameters.p }} ${{ variables['Build.Reason'] }}\n")
	branch := write("branch.yml", "steps:\n  - script: ${{ variables['Build.SourceBranchName'] }}\n")
	dump := write("dump.yml", "steps:\n  - script: ${{ join(',', variables.*) }}\n")
	project := write("project.yml", "steps:\n  - script: ${{ variables['System.TeamProject'] }}\n")
	invalid := write("invalid.yml", "steps:\n  - scrip: echo\n")
	notYAML := write("not.yml", "steps: [\n")
	serverTask := write("server.yml", "steps:\n  - task: Delay@1\n")
	broken := write("broken.yml", "{steps: []}\nfoo: 1\n")
	unsupported := write("nested.yml", "steps: [{template: nested.yml}]\n")
	other := write("other.yml", "resources: {repositories: [{repository: shared, type: git, name: shared}]}\nsteps: [{template: s.yml@shared}]\n")
	otherDir := filepath.Join(dir, "shared")
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherDir, "s.yml"), []byte("steps: [{script: shared}]\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name           string
		args           []string
		code           int
		stdout, stderr string // a part of it, "" for nothing at all
	}{
		{"valid", []string{"expand", valid}, exitOK, "task: CmdLine@2", ""},
		{"unknown task", []string{"expand", extension}, exitOK, "task: FromExtension@1", "warning: A task is missing."},
		{"defaults", []string{"expand", expression}, exitOK, "script: d Manual", ""},
		{"parameter and variable", []string{"expand", "--param", "P=x", "--var", "build.reason=PullRequest", expression}, exitOK, "script: x PullRequest", ""},
		{"branch", []string{"expand", "--var", "Build.SourceBranch=refs/heads/rel/1", branch}, exitOK, "script: 1", ""},
		{"all variables", []string{"expand", dump}, exitUnsupported, "", "needs all variables"},
		{"unknown parameter", []string{"expand", "--param", "q=x", expression}, exitInvalid, "", "Unexpected parameter 'q'"},
		{"unknown variable", []string{"expand", project}, exitUnsupported, "", "variables['System.TeamProject']"},
		{"given variable", []string{"expand", "--var=System.TeamProject=web", project}, exitOK, "script: web", ""},
		{"bad flag", []string{"expand", "--param", "p", expression}, exitFailed, "", "want name=value"},
		{"invalid", []string{"expand", invalid}, exitInvalid, "", "/invalid.yml (Line: 2, Col: 5): Unexpected value 'scrip'"},
		{"not YAML", []string{"expand", notYAML}, exitInvalid, "", "not.yml: yaml:"},
		{"unsupported", []string{"expand", unsupported}, exitUnsupported, "", "not implemented yet: templates nested"},
		{"other repository", []string{"expand", other}, exitUnsupported, "", "--repo shared=dir"},
		{"other repository given", []string{"expand", "--repo", "shared=" + otherDir, other}, exitOK, "script: shared", ""},
		{"no file", []string{"expand", filepath.Join(dir, "none.yml")}, exitFailed, "", "none.yml"},
		{"help", []string{"--help"}, exitOK, "usage:", ""},
		{"help after the command", []string{"expand", "--help"}, exitOK, "usage:", ""},
		{"task of the server", []string{"expand", serverTask}, exitInvalid, "", "not valid for the given job target"},
		{"mistake after a document", []string{"expand", broken}, exitInvalid, "", "broken.yml: yaml:"},
		{"no command", nil, exitFailed, "", "usage:"},
		{"unknown command", []string{"run"}, exitFailed, "", "usage:"},
		{"too many files", []string{"expand", valid, invalid}, exitFailed, "", "usage:"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr strings.Builder
			if code := run(tt.args, &stdout, &stderr); code != tt.code {
				t.Errorf("exit code %d, want %d", code, tt.code)
			}
			checkOutput(t, "stdout", stdout.String(), tt.stdout)
			checkOutput(t, "stderr", stderr.String(), tt.stderr)
		})
	}

	t.Run("default file", func(t *testing.T) {
		t.Chdir(dir)
		var stdout, stderr strings.Builder
		if code := run([]string{"expand"}, &stdout, &stderr); code != exitOK {
			t.Errorf("exit code %d: %s", code, stderr.String())
		}
	})
}

func checkOutput(t *testing.T, name, got, want string) {
	t.Helper()
	if want == "" && got != "" || !strings.Contains(got, want) {
		t.Errorf("%s is %q, want %q in it", name, got, want)
	}
}

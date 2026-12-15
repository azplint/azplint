package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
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

// organization answers as an organization with a project, "web", whose tasks
// are CmdLine, FromExtension and two named Shared, and whose pool is Default.
var organization = map[string]string{
	"/org/_apis/distributedtask/tasks": `{"value": [
		{"id": "d9bafed4-0b18-4f58-968d-86655b4d2ce9", "name": "CmdLine", "version": {"major": 2}, "runsOn": ["Agent"]},
		{"id": "b", "name": "FromExtension", "version": {"major": 1}, "runsOn": ["Agent"], "contributionIdentifier": "x.y"},
		{"id": "c", "name": "Shared", "version": {"major": 1}, "runsOn": ["Agent"], "contributionIdentifier": "x.y"},
		{"id": "d", "name": "Shared", "version": {"major": 1}, "runsOn": ["Agent"], "contributionIdentifier": "x.z"}]}`,
	"/org/_apis/connectionData":                   `{"instanceId": "c-1"}`,
	"/org/_apis/projects/web":                     `{"id": "id-1", "name": "Web"}`,
	"/org/_apis/git/repositories":                 `{"value": [{"name": "web", "project": {"name": "Web"}}]}`,
	"/org/web/_apis/pipelines":                    `{"value": []}`,
	"/org/web/_apis/serviceendpoint/endpoints":    `{"value": []}`,
	"/org/web/_apis/distributedtask/queues":       `{"value": [{"name": "Default"}]}`,
	"/org/web/_apis/distributedtask/environments": `{"value": []}`,
}

func TestOrganization(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer, ok := organization[r.URL.Path]
		if _, token, _ := r.BasicAuth(); !ok || token != "secret" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprint(w, answer)
	}))
	defer s.Close()
	t.Setenv("AZURE_DEVOPS_TOKEN", "secret")

	dir := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	extension := write("extension.yml", "steps:\n  - task: FromExtension@1\n")
	unknown := write("unknown.yml", "steps:\n  - task: Unknown@1\n")
	project := write("project.yml", "steps:\n  - script: ${{ variables['System.TeamProject'] }}\n")
	checkout := write("checkout.yml", "steps:\n  - checkout: self\n")
	shared := write("shared.yml", "steps:\n  - task: Shared@1\n")
	fullName := write("full.yml", "steps:\n  - task: x.y.c.FromExtension@1\n")
	other := write("other.yml", "resources: {repositories: [{repository: s, type: git, name: web}]}\nsteps: [{template: t.yml@s}]\n")
	sharedDir := filepath.Join(dir, "shared")
	if err := os.MkdirAll(sharedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	write("shared/t.yml", "steps: [{script: given}]\n")
	collection := write("collection.yml", "steps:\n  - script: ${{ variables['System.CollectionId'] }}\n")
	collectionURI := write("collectionuri.yml", "steps:\n  - script: ${{ variables['System.CollectionUri'] }}\n")
	pool := write("pool.yml", "jobs:\n- job: a\n  uses: {pools: [Other]}\n  steps: [{script: echo}]\n")
	org := s.URL + "/org"

	tests := []struct {
		name           string
		args           []string
		code           int
		stdout, stderr string
	}{
		{"task of an extension", []string{"expand", "--org", org, "--project", "web", extension}, exitOK, "task: FromExtension@1", ""},
		{"unknown task", []string{"expand", "--org", org, "--project", "web", unknown}, exitInvalid, "", "A task is missing."},
		{"project", []string{"expand", "--org", org, "--project", "web", project}, exitOK, "script: Web", ""},
		{"project given", []string{"expand", "--org", org, "--project", "web", "--var", "system.teamProject=x", project}, exitOK, "script: x", ""},
		{"checkout", []string{"expand", "--org", org, "--project", "web", checkout}, exitOK, "repository: self", ""},
		{"shared name", []string{"expand", "--org", org, "--project", "web", shared}, exitUnsupported, "", "more than one task"},
		{"name with the extension", []string{"expand", "--org", org, "--project", "web", fullName}, exitUnsupported, "", "named with its extension"},
		{"repository given", []string{"expand", "--org", org, "--project", "web", "--repo", "s=" + sharedDir, other}, exitOK, "script: given", ""},
		{"collection", []string{"expand", "--org", org, "--project", "web", collection}, exitOK, "script: c-1", ""},
		{"collection URI on another host", []string{"expand", "--org", org, "--project", "web", collectionURI}, exitUnsupported, "", "System.CollectionUri"},
		{"unknown pool", []string{"expand", "--org", org, "--project", "web", pool}, exitInvalid, "", "the pool 'Other'"},
		{"no project", []string{"expand", "--org", org, project}, exitFailed, "", "go together"},
		{"unknown project", []string{"expand", "--org", org, "--project", "none", project}, exitFailed, "", "azplint:"},
		{"http", []string{"expand", "--org", "http://dev.azure.com/x", "--project", "web", project}, exitFailed, "", "https only"},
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
}

func TestRepositoryName(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	for _, tt := range []struct{ remote, want string }{
		{"https://dev.azure.com/org/web/_git/app", "app"},
		{"https://org@dev.azure.com/ORG/Web/_git/app", "app"},
		{"https://dev.azure.com/org/other/_git/app", ""},
		{"https://dev.azure.com/org2/web/_git/app", ""},
		{"https://github.com/org/web", ""},
		{"git@ssh.dev.azure.com:v3/org/web/app", "app"},
		{"git@ssh.dev.azure.com:v3/org/other/app", ""},
		{"https://dev.azure.com/org/web/_git/my%20app", "my app"},
	} {
		dir := t.TempDir()
		for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", tt.remote}} {
			if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
		}
		org, _ := url.Parse("https://dev.azure.com/org")
		if got, _ := repositoryName(dir, org, "web"); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.remote, got, tt.want)
		}
	}
}

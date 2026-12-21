package cli

import (
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
	old := write("old.yml", "steps:\n  - template: old-steps.yml\n")
	write("old-steps.yml", "steps:\n  - upload: x\n")
	typo := write("typo.yml", "steps:\n  - task: Bash@3\n    inputs: {targetType: inline, scrpt: echo}\n")
	unsupported := write("nested.yml", "steps: [{template: nested.yml}]\n")
	other := write("other.yml", "resources: {repositories: [{repository: shared, type: git, name: shared}]}\nsteps: [{template: s.yml@shared}]\n")
	otherDir := filepath.Join(dir, "shared")
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherDir, "s.yml"), []byte("steps: [{script: shared}]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherDir, "old.yml"), []byte("steps: [{upload: x}]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	otherOld := write("other-old.yml", "resources: {repositories: [{repository: shared, type: git, name: shared}]}\nsteps: [{template: old.yml@shared}]\n")
	// A pipeline in a folder that reads a template from the root.
	write("root.yml", "steps: [{script: from-the-root}]\n")
	subDir := filepath.Join(dir, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rooted := filepath.Join(subDir, "rooted.yml")
	if err := os.WriteFile(rooted, []byte("steps: [{template: /root.yml}]\n"), 0o644); err != nil {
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
		{"help", []string{"--help"}, exitOK, "Usage:", ""},
		{"help after the command", []string{"expand", "--help"}, exitOK, "Usage:", ""},
		{"help command", []string{"help", "expand"}, exitOK, "--param", ""},
		{"task of the server", []string{"expand", serverTask}, exitInvalid, "", "not valid for the given job target"},
		{"mistake after a document", []string{"expand", broken}, exitInvalid, "", "broken.yml: yaml:"},
		{"version", []string{"version"}, exitOK, "azplint ", ""},
		{"version flag", []string{"--version"}, exitOK, "azplint ", ""},
		{"version short flag", []string{"-v"}, exitOK, "azplint ", ""},
		{"no command", nil, exitOK, "-v, --version", ""}, // the help, as --help
		{"unknown command", []string{"run"}, exitFailed, "", `unknown command "run"`},
		{"too many files", []string{"expand", valid, invalid}, exitFailed, "", "Usage:"},
		{"flag after the file", []string{"expand", expression, "--param", "P=x"}, exitOK, "script: x Manual", ""},
		{"short parameter", []string{"expand", "-p", "P=x", expression}, exitOK, "script: x Manual", ""},
		{"short repository", []string{"expand", "-r", "shared=" + otherDir, other}, exitOK, "script: shared", ""},
		{"unknown flag", []string{"expand", "--nope", valid}, exitFailed, "", "unknown flag: --nope"},
		{"root found", []string{"expand", rooted}, exitInvalid, "", "File /root.yml not found"},
		{"root given", []string{"expand", "--root", dir, rooted}, exitOK, "script: from-the-root", ""},
		{"file outside the root", []string{"expand", "--root", subDir, valid}, exitFailed, "", "is not in the folder"},
		{"lint", []string{"lint", valid}, exitOK, "", ""},
		{"lint an invalid pipeline", []string{"lint", invalid}, exitInvalid, "", "/invalid.yml (Line: 2, Col: 5): Unexpected value 'scrip'"},
		{"lint an invalid pipeline, json", []string{"lint", "--format", "json", invalid}, exitInvalid, `"line": 2,
      "column": 5,
      "severity": "error",
      "rule": "invalid-pipeline",
      "message": "Unexpected value 'scrip'"`, "/invalid.yml (Line: 2, Col: 5): Unexpected value 'scrip'"},
		{"lint an invalid pipeline, github", []string{"lint", "--format", "github", invalid}, exitInvalid, ",line=2,col=5,title=invalid-pipeline::Unexpected value 'scrip'", "Unexpected value 'scrip'"},
		{"lint a mistake in YAML, sarif", []string{"lint", "--format", "sarif", broken}, exitInvalid, `"ruleId": "invalid-pipeline"`, "broken.yml: yaml:"},
		{"lint what isn't expanded yet, json", []string{"lint", "--format", "json", unsupported}, exitUnsupported, "", "not implemented yet"},
		{"lint with a parameter", []string{"lint", "-p", "P=x", expression}, exitOK, "", ""},
		{"lint an unknown parameter", []string{"lint", "--param", "q=x", expression}, exitInvalid, "", "Unexpected parameter 'q'"},
		{"lint what isn't expanded yet", []string{"lint", unsupported}, exitUnsupported, "", "not implemented yet"},
		{"lint help", []string{"lint", "--help"}, exitOK, "--param", ""},
		{"lint two files", []string{"lint", valid, invalid}, exitInvalid, "", "invalid.yml: /invalid.yml (Line: 2, Col: 5): Unexpected value 'scrip'"},
		{"lint two files, findings together", []string{"lint", typo, old}, exitOK, "old-steps.yml:2:5: warning: deprecated", ""},
		{"lint two files, json", []string{"lint", "--format", "json", typo, invalid}, exitInvalid, `"rule": "invalid-pipeline"`, "Unexpected value"},
		{"lint two files, the highest exit code", []string{"lint", typo, unsupported}, exitUnsupported, "typo.yml:3:", "not implemented yet"},
		{"lint two files, an error over not implemented", []string{"lint", invalid, unsupported}, exitInvalid, "", "not implemented yet"},
		{"expand two files", []string{"expand", valid, invalid}, exitFailed, "", "Usage:"},
		{"lint a template of another repository", []string{"lint", "--format", "json", "--repo", "shared=" + otherDir, otherOld}, exitOK, `"file": "/old.yml@shared",
      "repository": "shared",`, ""},
		{"lint a template", []string{"lint", old}, exitOK, "old-steps.yml:2:5: warning: deprecated: This option is deprecated, use `publish` instead", ""},
		{"lint github", []string{"lint", "--format", "github", typo}, exitOK, "::warning file=", ""},
		{"lint a wrong format", []string{"lint", "--format", "xml", valid}, exitFailed, "", "want one of text, github, azure, json, sarif"},
		{"lint a typo", []string{"lint", typo}, exitOK, "typo.yml:3:34: warning: unknown-input: job 'Job', step 1 (Bash@3): Bash@3 has no input 'scrpt'; did you mean 'script'?", ""},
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
	"/org/_apis/connectionData":                     `{"instanceId": "c-1"}`,
	"/org/_apis/projects/web":                       `{"id": "id-1", "name": "Web"}`,
	"/org/_apis/git/repositories":                   `{"value": [{"name": "web", "project": {"name": "Web"}}]}`,
	"/org/web/_apis/pipelines":                      `{"value": []}`,
	"/org/web/_apis/serviceendpoint/endpoints":      `{"value": []}`,
	"/org/web/_apis/distributedtask/queues":         `{"value": [{"name": "Default"}]}`,
	"/org/web/_apis/distributedtask/environments":   `{"value": []}`,
	"/org/web/_apis/distributedtask/variablegroups": `{"value": [{"name": "g", "variables": {"e": {"value": "Prod"}}}]}`,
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
	withCache(t)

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
	group := write("group.yml", "variables:\n- group: G\njobs:\n- deployment: d\n  environment: $(e)\n  strategy: {runOnce: {deploy: {steps: [{script: a}]}}}\n")
	noGroup := write("nogroup.yml", "variables:\n- group: other\nsteps:\n  - script: a\n")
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
		{"group", []string{"expand", "--org", org, "--project", "web", group}, exitInvalid, "", "Environment Prod could not be found"},
		{"unknown group", []string{"expand", "--org", org, "--project", "web", noGroup}, exitInvalid, "", "Variable group  was not found"},
		{"unknown pool", []string{"expand", "--org", org, "--project", "web", pool}, exitInvalid, "", "the pool 'Other'"},
		{"no project", []string{"expand", "--org", org, project}, exitFailed, "", "go together"},
		{"unknown project", []string{"expand", "--org", org, "--project", "none", project}, exitFailed, "", "azplint:"},
		{"http", []string{"expand", "--org", "http://dev.azure.com/x", "--project", "web", project}, exitFailed, "", "https only"},
		{"no cache without --org", []string{"expand", "--no-cache", project}, exitFailed, "", "--no-cache goes with --org"},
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

	// After the ones above: when the organization can't be asked, the
	// answers are those they had, unless --no-cache.
	s.Close()
	for _, tt := range []struct {
		name, token    string
		args           []string
		code           int
		stdout, stderr string
	}{
		{"no network", "secret", []string{extension}, exitOK, "task: FromExtension@1", "warning: the organization couldn't be asked ("},
		{"no token", "", []string{extension}, exitOK, "task: FromExtension@1", "the organization couldn't be asked (AZURE_DEVOPS_TOKEN isn't set): what it has is as fetched"},
		{"never fetched", "", []string{"--project", "other", project}, exitFailed, "", "was never fetched, and the organization can't be asked"},
		{"no network, --no-cache", "secret", []string{"--no-cache", extension}, exitFailed, "", "azplint:"},
		{"no token, --no-cache", "", []string{"--no-cache", extension}, exitFailed, "", "no token: set AZURE_DEVOPS_TOKEN"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("AZURE_DEVOPS_TOKEN", tt.token)
			args := append([]string{"expand", "--org", org}, tt.args...)
			if !slices.Contains(tt.args, "--project") {
				args = append(args, "--project", "web")
			}
			var stdout, stderr strings.Builder
			if code := run(args, &stdout, &stderr); code != tt.code {
				t.Errorf("exit code %d, want %d", code, tt.code)
			}
			checkOutput(t, "stdout", stdout.String(), tt.stdout)
			checkOutput(t, "stderr", stderr.String(), tt.stderr)
		})
	}
}

// TestPartialScopes: a token with the Agent Pools scope alone checks the
// pools and the tasks, and says what else isn't checked; without it, nothing.
func TestPartialScopes(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, token, _ := r.BasicAuth()
		pools := strings.HasSuffix(r.URL.Path, "/tasks") || strings.HasSuffix(r.URL.Path, "/queues")
		if token == "code" && pools || token == "pools" && !pools && !strings.HasSuffix(r.URL.Path, "/connectionData") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, organization[r.URL.Path])
	}))
	defer s.Close()
	withCache(t)
	dir := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	noGroup := write("nogroup.yml", "variables:\n- group: other\nsteps:\n  - script: a\n")
	pool := write("pool.yml", "jobs:\n- job: a\n  uses: {pools: [Other]}\n  steps: [{script: echo}]\n")
	org := s.URL + "/org"
	tests := []struct {
		name, token    string
		file           string
		code           int
		stdout, stderr string
	}{
		{"groups unchecked", "pools", noGroup, exitOK, "group: other", "warning: the token has no Variable Groups scope: variable groups aren't checked"},
		{"pools checked", "pools", pool, exitInvalid, "", "the pool 'Other'"},
		{"no Agent Pools", "code", noGroup, exitFailed, "", "the token needs the Agent Pools scope"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withCache(t) // a token of its own: not the task list another's run kept
			t.Setenv("AZURE_DEVOPS_TOKEN", tt.token)
			var stdout, stderr strings.Builder
			if code := run([]string{"expand", "--org", org, "--project", "web", tt.file}, &stdout, &stderr); code != tt.code {
				t.Errorf("exit code %d, want %d", code, tt.code)
			}
			checkOutput(t, "stdout", stdout.String(), tt.stdout)
			checkOutput(t, "stderr", stderr.String(), tt.stderr)
		})
	}
}

// TestDefinition expands a pipeline of a clone of the project's repository,
// whose remote is the organization.
func TestDefinition(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	answers := maps.Clone(organization)
	answers["/org/web/_apis/git/repositories/web"] = `{"id": "r-1", "name": "web", "webUrl": "https://x/web"}`
	answers["/org/web/_apis/build/definitions"] = `{"value": [
		{"id": 7, "name": "ci", "path": "\\", "revision": 4, "process": {"yamlFilename": "/ci.yml"}},
		{"id": 8, "name": "two", "path": "\\", "revision": 1, "process": {"yamlFilename": "two.yml"}},
		{"id": 9, "name": "too", "path": "\\", "revision": 1, "process": {"yamlFilename": "two.yml"}},
		{"id": 10, "name": "deep", "path": "\\a", "revision": 1, "process": {"yamlFilename": "deep.yml"}}]}`
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer, ok := answers[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprint(w, answer)
	}))
	defer s.Close()
	t.Setenv("AZURE_DEVOPS_TOKEN", "secret")
	withCache(t)

	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", s.URL + "/org/web/_git/web"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	show := "steps:\n  - script: ${{ variables['System.DefinitionId'] }} ${{ variables['Build.DefinitionName'] }} ${{ variables['Build.DefinitionVersion'] }} ${{ variables['Build.DefinitionFolderPath'] }}\n"
	folder := "steps:\n  - script: ${{ variables['Build.DefinitionFolderPath'] }}\n"
	for name, text := range map[string]string{"ci.yml": show, "two.yml": show, "none.yml": show, "deep.yml": folder} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		file   string
		code   int
		stdout string
	}{
		{"ci.yml", exitOK, `script: 7 ci 4 \`},
		{"two.yml", exitUnsupported, ""}, // two pipelines have it
		{"none.yml", exitUnsupported, ""},
		{"deep.yml", exitUnsupported, ""},
	} {
		t.Run(tt.file, func(t *testing.T) {
			var stdout, stderr strings.Builder
			args := []string{"expand", "--org", s.URL + "/org", "--project", "web", filepath.Join(dir, tt.file)}
			if code := run(args, &stdout, &stderr); code != tt.code {
				t.Errorf("exit code %d, want %d: %s", code, tt.code, stderr.String())
			}
			checkOutput(t, "stdout", stdout.String(), tt.stdout)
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

// withCache makes the user's cache directory a new one, for the test.
func withCache(t *testing.T) {
	dir := t.TempDir()
	old := userCacheDir
	userCacheDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { userCacheDir = old })
}

func TestAzureRemote(t *testing.T) {
	for remote, want := range map[string]bool{
		"https://dev.azure.com/org/project/_git/repo":      true,
		"https://org@dev.azure.com/org/project/_git/repo":  true,
		"git@ssh.dev.azure.com:v3/org/project/repo":        true,
		"https://org.visualstudio.com/project/_git/repo":   true,
		"org@vs-ssh.visualstudio.com:v3/org/project/repo":  true,
		"https://github.com/org/repo.git":                  false,
		"git@github.com:org/repo.git":                      false,
		"https://tfs.example.com/tfs/collection/_git/repo": false,
		"": false,
	} {
		if got := azureRemote(remote); got != want {
			t.Errorf("azureRemote(%q) = %v, want %v", remote, got, want)
		}
	}
}

// TestOrganizationOnce: the pipelines of one run ask the organization once.
func TestOrganizationOnce(t *testing.T) {
	asked := map[string]int{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked[r.URL.Path]++
		answer, ok := organization[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprint(w, answer)
	}))
	defer s.Close()
	t.Setenv("AZURE_DEVOPS_TOKEN", "secret")
	withCache(t)
	dir := t.TempDir()
	var files []string
	for _, name := range []string{"a.yml", "b.yml"} {
		files = append(files, writeFile(t, dir, name, "steps:\n  - task: FromExtension@1\n"))
	}
	var stdout, stderr strings.Builder
	if code := run(append([]string{"lint", "--org", s.URL + "/org", "--project", "web"}, files...), &stdout, &stderr); code != exitOK {
		t.Fatalf("exit code %d: %s", code, stderr.String())
	}
	if len(asked) == 0 {
		t.Fatal("the organization wasn't asked")
	}
	for path, n := range asked {
		if n != 1 {
			t.Errorf("%s asked %d times", path, n)
		}
	}
}

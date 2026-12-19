package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestParseConfig: what a configuration may hold, and the mistakes in it.
func TestParseConfig(t *testing.T) {
	good := "org: https://dev.azure.com/c\nproject: web\nvariables: {Build.Reason: PullRequest}\n" +
		"repositories: {templates: ../t}\ntasks: [SonarQubePrepare@5]\nlint: {disable: [deprecated]}\n"
	c, err := parseConfig([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	if c.Org != "https://dev.azure.com/c" || c.Project != "web" || c.Variables["Build.Reason"] != "PullRequest" ||
		c.Repositories["templates"] != "../t" || c.Tasks[0] != "SonarQubePrepare@5" || c.Lint.Disable[0] != "deprecated" {
		t.Errorf("got %+v", c)
	}
	for _, empty := range []string{"", "# nothing yet\n"} {
		if c, err := parseConfig([]byte(empty)); err != nil || c.Org != "" {
			t.Errorf("%q: %+v, %v", empty, c, err)
		}
	}
	tests := map[string]string{
		"disabled: [deprecated]\n":                  "line 1: unknown key disabled",
		"lint:\n  disabled: [deprecated]\n":         "line 2: unknown key disabled",
		"lint: {disable: [nope]}\n":                 `lint.disable: "nope" isn't a rule`,
		"tasks: [Sonar]\n":                          `tasks: want name@major, such as SonarQubePrepare@5, got "Sonar"`,
		"tasks: Sonar@1\n":                          "cannot unmarshal",
		"org: a\norg: b\n":                          `mapping key "org" already defined`,
		"org: a\n":                                  "org and project go together",
		"org: https://example.com/x\nproject: p\n":  "org: want https://dev.azure.com/name",
		"org: http://dev.azure.com/x\nproject: p\n": "org: want https://dev.azure.com/name",
		"disabled: 1\nlint: {disable: 5}\n":         "line 1: unknown key disabled; line 2: cannot unmarshal",
	}
	for text, want := range tests {
		if _, err := parseConfig([]byte(text)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %q in it", text, err, want)
		}
	}
}

// TestWithConfig: a flag wins over the configuration; --var and --repo over
// their name only, in any case; --disable adds to it.
func TestWithConfig(t *testing.T) {
	c := &config{Org: "https://dev.azure.com/c", Project: "web",
		Variables:    map[string]string{"Build.Reason": "PullRequest", "a": "1"},
		Repositories: map[string]string{"shared": "/s", "other": "/o"},
		Tasks:        []string{"X@1"}}
	c.Lint.Disable = []string{"deprecated"}
	o := withConfig(options{
		variables: map[string]string{"BUILD.REASON": "Manual"},
		repos:     map[string]string{"shared": "/given"},
		disable:   []string{"env-shadowed"},
	}, c)
	if o.org != c.Org || o.project != "web" || len(o.variables) != 2 || o.variables["BUILD.REASON"] != "Manual" || o.variables["a"] != "1" ||
		o.repos["shared"] != "/given" || o.repos["other"] != "/o" || strings.Join(o.disable, ",") != "deprecated,env-shadowed" || o.tasks[0] != "X@1" {
		t.Errorf("got %+v", o)
	}
	if o := withConfig(options{org: "https://dev.azure.com/d", project: "p"}, c); o.org != "https://dev.azure.com/d" || o.project != "p" {
		t.Errorf("the flags' organization: %s %s", o.org, o.project)
	}
}

// TestConfig: the configuration in the repository's folder, and --config.
func TestConfig(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	write("templates/s.yml", "steps: [{upload: x}]\n")
	write(configFile, "variables: {Build.Reason: PullRequest}\nrepositories: {shared: templates}\ntasks: [FromExtension@1]\n")
	pipeline := write("ci/p.yml", "resources: {repositories: [{repository: shared, type: git, name: shared}]}\n"+
		"steps:\n- task: FromExtension@1\n- script: $(Build.Reason) ${{ variables['Build.Reason'] }}\n- template: s.yml@shared\n")
	other := write("other.yml", "lint: {disable: [deprecated]}\n")
	withOrg := write("org.yml", "org: https://dev.azure.com/c\nproject: web\n")
	t.Setenv("AZURE_DEVOPS_TOKEN", "")
	bad := write("bad.yml", "disabled: [deprecated]\n")

	tests := []struct {
		name           string
		args           []string
		code           int
		stdout, stderr string // a part of it, "" for nothing at all
	}{
		{"found in the repository", []string{"expand", pipeline}, exitOK, "PullRequest", ""},
		{"a flag wins", []string{"expand", "--var", "build.reason=Manual", pipeline}, exitOK, "$(Build.Reason) Manual", ""},
		{"lint with it", []string{"lint", pipeline}, exitOK, "warning: deprecated", ""},
		{"another configuration", []string{"lint", "--config", other, "--repo", "shared=" + filepath.Join(dir, "templates"), pipeline}, exitOK, "", "warning: A task is missing"},
		{"its organization without a token", []string{"expand", "--config", withOrg, "--repo", "shared=" + filepath.Join(dir, "templates"), pipeline}, exitOK, "task: FromExtension@1", "AZURE_DEVOPS_TOKEN isn't set"},
		{"its organization, --no-cache without a token", []string{"expand", "--config", withOrg, "--no-cache", pipeline}, exitFailed, "", "--no-cache needs AZURE_DEVOPS_TOKEN"},
		{"no such configuration", []string{"lint", "--config", filepath.Join(dir, "none.yml"), pipeline}, exitFailed, "", "none.yml"},
		{"a mistake in it", []string{"lint", "--config", bad, pipeline}, exitFailed, "", "bad.yml: line 1: unknown key disabled"},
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

// TestConfigPipelines: lint with no file lints the pipelines of the
// configuration, each with its parameters and variables; a file given that is
// one of them has them too.
func TestConfigPipelines(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string { return writeFile(t, dir, name, text) }
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	otherRepo := t.TempDir()
	if err := os.Mkdir(filepath.Join(otherRepo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	elsewhere := writeFile(t, otherRepo, "x.yml", "steps: []\n")
	write(configFile, "variables: {Build.Reason: Manual}\npipelines:\n- ci.yml\n- file: deploy/release.yml\n  parameters: {env: prod}\n  variables: {Build.Reason: Schedule}\n")
	write("ci.yml", "steps:\n- upload: x\n")
	release := write("deploy/release.yml", "parameters: [{name: env, type: string}]\n"+
		"steps:\n- script: ${{ parameters.env }} ${{ variables['Build.Reason'] }}\n- task: Bash@3\n  inputs: {scrpt: x}\n")
	t.Chdir(dir)
	tests := []struct {
		name           string
		args           []string
		code           int
		stdout, stderr string
	}{
		{"lint them", []string{"lint"}, exitOK, "ci.yml:2:3: warning: deprecated", ""},
		{"lint them, the second too", []string{"lint"}, exitOK, "release.yml:5:", ""},
		{"lint one of them", []string{"lint", release}, exitOK, "release.yml:5:", ""},
		{"expand one of them", []string{"expand", release}, exitOK, "script: prod Schedule", ""},
		{"a flag wins", []string{"expand", "-p", "env=test", release}, exitOK, "script: test Schedule", ""},
		{"two repositories", []string{"lint", release, elsewhere}, exitFailed, "", "are in two repositories"},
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

func TestParsePipelines(t *testing.T) {
	c, err := parseConfig([]byte("pipelines:\n- a.yml\n- file: b.yml\n  parameters: {p: 1}\n"))
	if err != nil || len(c.Pipelines) != 2 || c.Pipelines[0].File != "a.yml" || c.Pipelines[1].params()["p"] != "1" {
		t.Errorf("got %+v, %v", c, err)
	}
	for text, want := range map[string]string{
		"pipelines:\n- parameters: {p: 1}\n":            "a pipeline without its file",
		"pipelines:\n- file: a.yml\n  params: {p: 1}\n": "unknown key params",
	} {
		if _, err := parseConfig([]byte(text)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %q", text, err, want)
		}
	}
}

// writeFile writes text to name in dir, making its folders, and returns its
// path.
func writeFile(t *testing.T, dir, name, text string) string {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestConfigPipelinesTwice: a pipeline listed twice, each time with a name,
// is linted with each entry's parameters, and output names it; a listed
// pipeline of another repository is refused.
func TestConfigPipelinesTwice(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	p := writeFile(t, dir, "p.yml", "parameters: [{name: env, values: [a]}, {name: regions, type: object, default: []}]\n"+
		"steps:\n- script: ${{ parameters.env }} ${{ join(',', parameters.regions) }}\n- task: Bash@3\n  inputs: {scrpt: x}\n")
	twice := writeFile(t, dir, "twice.yml", "pipelines:\n- {file: p.yml, name: a, parameters: {env: a, regions: &r [eu, us]}}\n- {file: p.yml, name: b, parameters: {env: b, regions: *r}}\n")
	unnamed := writeFile(t, dir, "unnamed.yml", "pipelines: [p.yml, {file: p.yml, name: b}]\n")
	other := t.TempDir()
	if err := os.Mkdir(filepath.Join(other, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, other, "x.yml", "steps: []\n")
	elsewhere := writeFile(t, dir, "elsewhere.yml", "pipelines: [p.yml, "+filepath.ToSlash(filepath.Join(other, "x.yml"))+"]\n")
	noGit := t.TempDir()
	t.Chdir(dir)
	for _, tt := range []struct {
		name           string
		args           []string
		code           int
		stdout, stderr string
	}{
		{"each with its parameters", []string{"lint", "--config", twice}, exitInvalid, "", "p.yml [b]: The 'env' parameter value 'b' is not a valid value."},
		{"findings name it", []string{"lint", "--config", twice}, exitInvalid, "warning: unknown-input: [a] job", ""},
		{"a file given lints both", []string{"lint", "--config", twice, p}, exitInvalid, "", "'b'"},
		{"expand takes the first", []string{"expand", "--config", twice, p}, exitOK, "script: a eu,us", "listed 2 times in the configuration: it expands as a"},
		{"--param with two", []string{"lint", "--config", twice, "-p", "env=a"}, exitFailed, "", "--param goes with one pipeline"},
		{"listed twice without a name", []string{"lint", "--config", unnamed}, exitFailed, "", "p.yml is listed twice: give each a name"},
		{"two repositories", []string{"lint", "--config", elsewhere}, exitFailed, "", "are in two repositories"},
		{"expand by name", []string{"expand", "--config", twice, "--pipeline", "b"}, exitInvalid, "", "'b' is not a valid value"},
		{"lint by name", []string{"lint", "--config", twice, "--pipeline", "a"}, exitOK, "warning: unknown-input: [a] job", ""},
		{"json names it", []string{"lint", "--format", "json", "--config", twice, "--pipeline", "a"}, exitOK, `"pipeline": "a"`, ""},
		{"sarif names it", []string{"lint", "--format", "sarif", "--config", twice, "--pipeline", "a"}, exitOK, `"pipeline": "a"`, ""},
		{"by name and a file", []string{"lint", "--config", twice, "--pipeline", "a", p}, exitFailed, "", "give one or the other"},
		{"no such name", []string{"lint", "--config", twice, "--pipeline", "c"}, exitFailed, "", "no pipeline named c (named: a, b)"},
		{"expand two names", []string{"expand", "--config", twice, "--pipeline", "a,b"}, exitFailed, "", "expand reads one pipeline"},
		{"no repository", []string{"lint", writeFile(t, noGit, "a/x.yml", "steps: []\n"), writeFile(t, noGit, "b/y.yml", "steps: []\n")}, exitOK, "", ""},
		{"in one and in none", []string{"lint", writeFile(t, noGit, "c/z.yml", "steps: []\n"), p}, exitFailed, "", "are in two repositories"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr strings.Builder
			if code := run(tt.args, &stdout, &stderr); code != tt.code {
				t.Errorf("exit code %d, want %d; stderr %q", code, tt.code, stderr.String())
			}
			if tt.stdout != "" {
				checkOutput(t, "stdout", stdout.String(), tt.stdout)
			}
			if tt.stderr != "" {
				checkOutput(t, "stderr", stderr.String(), tt.stderr)
			}
			if strings.Contains(stderr.String(), filepath.Join(dir, "p.yml")+" [") {
				t.Errorf("the prefix names the file by its whole path: %q", stderr.String())
			}
		})
	}
}

// TestParams: a parameter of the configuration is given as written: the keys
// in their order, a number as it is, aliases resolved.
func TestParams(t *testing.T) {
	c, err := parseConfig([]byte("pipelines:\n- file: a.yml\n  parameters:\n    stages: {zeta: a, alpha: b}\n    version: 1.10\n    n: &n 3\n    m: *n\n    list: &l [x, y]\n- file: b.yml\n  parameters: {list: *l}\n"))
	if err != nil {
		t.Fatal(err)
	}
	got := c.Pipelines[0].params()
	want := map[string]string{"stages": "{zeta: a, alpha: b}\n", "version": "1.10", "n": "3", "m": "3", "list": "[x, y]\n"}
	for name, value := range want {
		if got[name] != value {
			t.Errorf("%s: got %q, want %q", name, got[name], value)
		}
	}
	if list := c.Pipelines[1].params()["list"]; list != want["list"] {
		t.Errorf("an alias of another pipeline's: got %q", list)
	}
}

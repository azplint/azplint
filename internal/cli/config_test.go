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

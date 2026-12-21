package template

import (
	"cmp"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/yamlout"
)

// Each case is a folder with a pipeline and the answer of Azure Pipelines:
// expected.yml holds the expanded pipeline, or expected.error the type of the
// error and its message. A case that needs something azplint can't expand yet
// is skipped. case.json has the parameters the run was started with.

const casesDir = "../../cases/template"

// The full version of a task, of which azplint knows the first number.
var taskVersionRE = regexp.MustCompile(`(at version '\d+)\.\d+\.\d+`)

func TestOracleTemplates(t *testing.T) {
	passed, skipped := 0, 0
	err := filepath.WalkDir(casesDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.Name() != "azure-pipelines.yml" {
			return err
		}
		dir := filepath.Dir(path)
		name, err := filepath.Rel(casesDir, dir)
		if err != nil {
			return err
		}
		t.Run(filepath.ToSlash(name), func(t *testing.T) {
			got, err := expandFile(path, filepath.ToSlash(name))
			if _, ok := errors.AsType[*NotImplementedError](err); ok {
				skipped++
				t.Skip(err)
			}
			passed++ // if it fails, the count doesn't matter
			checkCase(t, dir, got, err)
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if passed == 0 {
		t.Fatal("no case was checked")
	}
	t.Logf("%d cases passed, %d skipped", passed, skipped)
}

// caseOrganization is the organization the cases were taken from, its names
// masked as in the cases: one project with three repositories, two pipelines,
// five service connections, one environment and two variable groups.
var caseOrganization = &Organization{
	Project:            "project",
	ProjectID:          "11111111-1111-1111-1111-111111111111",
	Repositories:       map[string][]string{"project": {"pipelines", "templates", "devdefault"}},
	Pipelines:          []string{"pipelines-ci", "owner.pipelines"},
	Pools:              []string{"Default", "Azure Pipelines"},
	ServiceConnections: []string{"conn1", "jenkins1", "github-badtoken", "npm1", "github"},
	GitHubConnections:  []string{"github-badtoken", "github"},
	Environments:       map[string][]string{"env1": {"azp-vm1", "azp-vm2", "default"}},
	VariableGroups: map[string]VariableGroup{
		"group1": {Variables: map[string]string{"g1": "one", "G2": "two"}, Secrets: []string{"secret1"}},
		"group2": {Variables: map[string]string{"gv": "groupval"}, Secrets: []string{"secret2"}},
	},
	GitHubRepo: func(name, endpoint string) (string, error) {
		switch {
		case strings.EqualFold(endpoint, "github-badtoken"):
			return "Bad credentials", nil
		case strings.EqualFold(name, "azplint/templates"):
			return "", nil
		}
		return "Not Found", nil
	},
}

// templatesRefs are the branches of the repository templates, a snapshot of
// which is in cases/repos/templates, with their commits.
var templatesRefs = map[string]struct{ dir, commit string }{
	"refs/heads/main":    {"main", strings.Repeat("1", 40)},
	"refs/heads/feature": {"feature", strings.Repeat("2", 40)},
}

// openCaseRepository gives the repositories of the project the cases were
// taken from, as the server does: templates from its snapshot, devdefault
// whose default branch is dev, and pipelines, the cases' own, with nothing a
// case reads.
func openCaseRepository(r RepositoryResource) (*Repository, error) {
	github := strings.EqualFold(r.Type, "github")
	name := r.Name
	if _, repo, ok := strings.Cut(name, "/"); ok && !github {
		name = repo // project/repository
	}
	if strings.EqualFold(name, "pipelines") {
		return &Repository{Files: fstest.MapFS{}, URL: caseRepository, Branch: "refs/heads/main", Version: "<commit>"}, nil
	}
	ref := cmp.Or(r.Ref, "refs/heads/main")
	if strings.EqualFold(name, "devdefault") {
		files := map[string]string{"refs/heads/dev": "from-dev", "refs/heads/main": "from-main", "main": "from-main"}
		if r.Ref == "" {
			ref = "refs/heads/dev" // its default branch
		}
		text, ok := files[ref]
		if !ok {
			return nil, serverErrorf("Could not get the latest source version for repository %s hosted on Azure Repos using ref %s.", name, ref)
		}
		repoFiles := fstest.MapFS{"t.yml": {Data: []byte("steps:\n  - script: " + text + "\n")}}
		return &Repository{Files: repoFiles, URL: "https://dev.azure.com/org/project/_git/devdefault", Branch: ref, Version: "<commit>"}, nil
	}
	if !strings.HasPrefix(ref, "refs/") && len(ref) != 40 {
		ref = "refs/heads/" + ref
	}
	branch := ref // a commit is its own branch in messages
	for b, at := range templatesRefs {
		if at.commit == ref {
			ref = b
		}
	}
	at, ok := templatesRefs[ref]
	switch {
	case !ok && !github && len(ref) == 40:
		return nil, serverErrorf("TF401035: The object '%s' does not exist.", ref)
	case !ok && github:
		return nil, serverErrorf(`Could not get the latest source version for repository %s hosted on https://github.com/ using ref %s. GitHub reported the error, "No commit found for SHA: %s"`, name, ref, ref)
	case !ok:
		return nil, serverErrorf("Could not get the latest source version for repository %s hosted on Azure Repos using ref %s.", name, ref)
	}
	return &Repository{
		Files:   os.DirFS(filepath.Join("..", "..", "cases", "repos", "templates", at.dir)),
		URL:     "https://dev.azure.com/org/project/_git/templates",
		Branch:  branch,
		Version: at.commit,
		GitHub:  github,
	}, nil
}

// isTemplateFile reports whether a file of a case is one the pipeline reads.
func isTemplateFile(e fs.DirEntry) bool {
	switch e.Name() {
	case "azure-pipelines.yml", "expected.yml", "expected.error", "case.json":
		return false
	}
	return true
}

// caseRepository is the address of the repository the cases were taken from,
// as the expected files have it.
const caseRepository = "https://dev.azure.com/org/project/_git/pipelines"

// expandFile expands the pipeline of the case name, in the repository of the
// case's files: each case was run on a branch of its own.
func expandFile(path, name string) (*yaml.Node, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var run struct{ TemplateParameters map[string]string }
	if data, err := os.ReadFile(filepath.Join(filepath.Dir(path), "case.json")); err == nil {
		if err := json.Unmarshal(data, &run); err != nil {
			return nil, err
		}
	}
	// A case with files of its own was run on a branch of its own.
	branch := "refs/heads/main"
	if entries, err := os.ReadDir(filepath.Dir(path)); err == nil && slices.ContainsFunc(entries, isTemplateFile) {
		branch = "refs/heads/case/template/" + name
	}
	return Expand(data, &Env{
		File:       "/azure-pipelines.yml",
		System:     caseSystem(branch),
		Parameters: run.TemplateParameters,
		// The environment of the organization the cases were taken from.
		Organization:   caseOrganization,
		OpenRepository: openCaseRepository,
		Repository: &Repository{
			Files:   os.DirFS(filepath.Dir(path)),
			URL:     caseRepository,
			Branch:  branch,
			Version: "<commit>",
		},
	})
}

// caseSystem are the server's variables in a run of the cases on branch,
// with what azplint expand --org adds, as the organization has it.
func caseSystem(branch string) map[string]string {
	system := SystemVariables(branch, "<commit>")
	maps.Copy(system, map[string]string{
		"System.TeamProject":                 "project",
		"System.TeamProjectId":               "11111111-1111-1111-1111-111111111111",
		"System.CollectionId":                "33333333-3333-3333-3333-333333333333",
		"System.CollectionUri":               "https://dev.azure.com/org/",
		"System.TeamFoundationCollectionUri": "https://dev.azure.com/org/",
		"System.TaskDefinitionsUri":          "https://dev.azure.com/org/",
		"Build.Repository.Id":                "44444444-4444-4444-4444-444444444444",
		"Build.Repository.Name":              "pipelines",
		"Build.Repository.Uri":               caseRepository,
		"System.DefinitionId":                "2",
		"Build.DefinitionName":               "pipelines-ci",
		"Build.DefinitionVersion":            "3",
		"Build.DefinitionFolderPath":         `\`,
	})
	return system
}

// newIDRE finds an id the server makes anew, which the expected files have as
// <id>.
var newIDRE = regexp.MustCompile(`(container resource: )[0-9a-f]{32}\b`)

// checkCase compares the result of a case, got or gotErr, with the server's.
func checkCase(t *testing.T, dir string, got *yaml.Node, gotErr error) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "expected.error"))
	if err == nil {
		_, want, _ := strings.Cut(strings.TrimRight(string(data), "\n"), "\n")
		want = taskVersionRE.ReplaceAllString(want, "$1")
		_, isSyntax := errors.AsType[*YAMLError](gotErr)
		if gotErr != nil {
			gotErr = errors.New(newIDRE.ReplaceAllString(gotErr.Error(), "${1}<id>"))
		}
		switch {
		case isSyntax:
			// Both say it isn't YAML, in different words.
		case gotErr != nil && isStartOfDump(gotErr.Error(), want):
		case gotErr == nil:
			t.Errorf("no error, the server says:\n%s", want)
		case gotErr.Error() != want:
			t.Errorf("got error:\n%s\nthe server says:\n%s", gotErr, want)
		}
		return
	}
	if data, err = os.ReadFile(filepath.Join(dir, "expected.yml")); err != nil {
		t.Fatal(err)
	}
	if gotErr != nil {
		t.Fatalf("unexpected error: %v", gotErr)
	}
	if text := yamlout.Marshal(got); text != string(data) {
		t.Errorf("got:\n%s\nthe server's:\n%s", text, data)
	}
}

// isStartOfDump reports whether want is a list of errors that ends with the
// server dumping the state of its parser, and got is that list up to the dump.
func isStartOfDump(got, want string) bool {
	errors, _, dumped := strings.Cut(want, " State:\n")
	return dumped && got == errors+" State:"
}

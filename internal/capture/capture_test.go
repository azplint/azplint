package capture

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeCase writes the files of a case under root, and returns its folder.
func writeCase(t *testing.T, root, name string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(root, filepath.FromSlash(name))
	for file, text := range files {
		path := filepath.Join(dir, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestDiscover(t *testing.T) {
	root := t.TempDir()
	writeCase(t, root, "template/gen/a/one", map[string]string{"azure-pipelines.yml": "steps: []\n", "expected.yml": "x\n"})
	writeCase(t, root, "template/gen/a/two", map[string]string{
		"azure-pipelines.yml": "resources: {repositories: [{repository: r, type: git, name: dev.azure.com/org/t}]}\r\nsteps: [{template: t.yml}]\n",
		"t.yml":               "steps: []\n", "case.json": `{"templateParameters": {"p": "1"}}`,
	})
	writeCase(t, root, "template/gen/b/three", map[string]string{"azure-pipelines.yml": "steps: []\n"})
	cases, failed, err := Discover(root, []string{"template/gen/a"}, masker)
	if err != nil || len(failed) > 0 {
		t.Fatal(err, failed)
	}
	if len(cases) != 2 || cases[0].Name != "template/gen/a/one" || !cases[0].single() || cases[1].single() {
		t.Fatalf("got %+v", cases)
	}
	two := cases[1]
	if two.Parameters["p"] != "1" || len(two.Files) != 2 ||
		two.Files["/azure-pipelines.yml"] != "resources: {repositories: [{repository: r, type: git, name: dev.azure.com/contoso/t}]}\nsteps: [{template: t.yml}]\n" {
		t.Errorf("got %+v", two)
	}
	// A real name in a case can't be told from a masked one: that case fails,
	// in a file or a parameter, and the others are read.
	writeCase(t, root, "template/gen/c/real", map[string]string{"azure-pipelines.yml": "name: dev.azure.com/contoso/x\n"})
	writeCase(t, root, "template/gen/c/param", map[string]string{"azure-pipelines.yml": "x\n", "case.json": `{"templateParameters": {"p": "dev.azure.com/contoso/y"}}`})
	writeCase(t, root, "template/gen/c/ok", map[string]string{"azure-pipelines.yml": "x\n", "case.json": `{"templateParameters": {"p": "dev.azure.com/org/y"}}`})
	// A folder of a case is its own, with a pipeline in it too.
	writeCase(t, root, "template/gen/c/ok/a", map[string]string{"azure-pipelines.yml": "y\n"})
	cases, failed, err = Discover(root, []string{"template/gen/c"}, masker)
	if err != nil || len(cases) != 1 || cases[0].Parameters["p"] != "dev.azure.com/contoso/y" || len(cases[0].Files) != 2 || len(failed) != 2 ||
		!strings.Contains(failed["template/gen/c/real"].Error(), "can't be told back") || !strings.Contains(failed["template/gen/c/param"].Error(), "case.json") {
		t.Errorf("cases %+v, failed %v, %v", cases, failed, err)
	}
}

// fakeServer answers previews: the YAML of a pipeline with "error" in it is
// refused, at the place of its name.
func fakeServer(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req previewRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		yaml := ""
		if req.YamlOverride != nil {
			yaml = *req.YamlOverride
		}
		switch {
		case req.YamlOverride == nil:
			t.Error("no file sent")
		case strings.Contains(yaml, "error"):
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(serverError{TypeKey: "PipelineValidationException",
				Message: "/azure-pipelines.yml (Line: 1, Col: 38): Unexpected value 'error' in dev.azure.com/contoso/x at abcdefabcdefabcdefabcdefabcdefabcdefabcd"})
		case strings.Contains(yaml, "hidden"):
			_ = json.NewEncoder(w).Encode(map[string]string{"finalYaml": "x: Someone\n"})
		case strings.Contains(yaml, "leak"):
			// The organization's name where it isn't masked.
			_ = json.NewEncoder(w).Encode(map[string]string{"finalYaml": "x: contoso\n"})
		default:
			_ = json.NewEncoder(w).Encode(map[string]string{"finalYaml": "steps:\r\n- script: https://dev.azure.com/contoso/\r\n"})
		}
	}))
}

func TestAsk(t *testing.T) {
	s := fakeServer(t)
	defer s.Close()
	c := &client{http: s.Client(), url: s.URL, wait: func(time.Duration) {}}
	root := t.TempDir()
	for _, tt := range []struct {
		pipeline, file, want, err string
	}{
		{"steps: [{script: x}]\n", "expected.yml", "steps:\n- script: https://dev.azure.com/org/\n", ""},
		{"", "expected.yml", "steps:\n- script: https://dev.azure.com/org/\n", ""}, // empty, and sent
		{"- {name: dev.azure.com/contoso/t, x: error}\n", "expected.error", "PipelineValidationException\n/azure-pipelines.yml (Line: 1, Col: 34): Unexpected value 'error' in dev.azure.com/org/x at <commit>\n", ""},
		{"leak", "", "", "keeps a real name"},
		{"hidden", "", "", "keeps a real name"},
	} {
		dir := writeCase(t, root, "c"+tt.file, map[string]string{"azure-pipelines.yml": "x\n", "expected.yml": "old\n", "expected.error": "old\n"})
		cs := Case{Name: "c", Dir: dir, Files: map[string]string{"/azure-pipelines.yml": tt.pipeline}}
		err := ask(c, masker, cs, "", "abcdefabcdefabcdefabcdefabcdefabcdefabcd")
		if tt.err != "" {
			if err == nil || !strings.Contains(err.Error(), tt.err) {
				t.Errorf("%q: error %v, want %q", tt.pipeline, err, tt.err)
			}
			if data, _ := os.ReadFile(filepath.Join(dir, "expected.yml")); string(data) != "old\n" {
				t.Errorf("%q: written though it leaks", tt.pipeline)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if data, _ := os.ReadFile(filepath.Join(dir, tt.file)); string(data) != tt.want {
			t.Errorf("%q: %s is %q, want %q", tt.pipeline, tt.file, data, tt.want)
		}
		other := map[string]string{"expected.yml": "expected.error", "expected.error": "expected.yml"}[tt.file]
		if _, err := os.Stat(filepath.Join(dir, other)); err == nil {
			t.Errorf("%q: %s is left", tt.pipeline, other)
		}
	}
}

// TestPreviewRetries: the server's failures to read are tried again, then are
// no result, and stop the requests.
func TestPreviewRetries(t *testing.T) {
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(serverError{Message: "Unable to resolve the reference 'main'"})
	}))
	defer s.Close()
	c := &client{http: s.Client(), url: s.URL, wait: func(time.Duration) {}}
	_, err := c.preview(previewRequest{})
	if _, ok := err.(*notReadError); !ok || calls != 4 { // a 503, then three failures to read
		t.Errorf("error %v after %d calls", err, calls)
	}
	var b breaker
	for range 5 {
		b.record(err)
	}
	if b.record(nil); !b.open() {
		t.Error("the breaker isn't open after five failures to read")
	}
}

// TestPush: the commits of cases go to their branches, once.
func TestPush(t *testing.T) {
	remote := t.TempDir()
	if out, err := exec.Command("git", "init", "--quiet", "--bare", remote).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	r, err := newGitRepo(t.TempDir(), remote, "https://dev.azure.com/contoso", "token")
	if err != nil {
		t.Fatal(err)
	}
	c := Case{Name: "a/b", Files: map[string]string{"/azure-pipelines.yml": "steps: []\n", "/t/t.yml": "x\n"}}
	commit, err := r.commit(c)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := r.commit(c); again != commit {
		t.Error("the same files give another commit")
	}
	branches := map[string]string{branchPrefix + c.Name: commit, branchPrefix + "gone": commit}
	push := func(prune bool, want int) {
		t.Helper()
		if n, err := r.push(branches, branchPrefix, prune); err != nil || n != want {
			t.Errorf("%d pushed, %v; want %d", n, err, want)
		}
	}
	push(true, 2)
	push(true, 0) // the same commits
	delete(branches, branchPrefix+"gone")
	push(false, 0) // some of the cases: the others' branches stay
	// A branch out of the prefix, though git's pattern takes it.
	if _, err := r.git(nil, "push", "--quiet", r.remote, commit+":refs/heads/users/"+branchPrefix+"z"); err != nil {
		t.Fatal(err)
	}
	push(true, 1) // all: the branch of a case that is gone is deleted
	if heads, _ := r.heads(branchPrefix); len(heads) != 1 {
		t.Errorf("branches left: %v", heads)
	}
	if out, _ := r.git(nil, "ls-remote", r.remote, "refs/heads/users/*"); out == "" {
		t.Error("a branch out of the prefix is deleted")
	}
	files, err := r.git(nil, "ls-tree", "-r", "--name-only", commit)
	if err != nil || files != "azure-pipelines.yml\nt/t.yml" {
		t.Errorf("the commit has %q, %v", files, err)
	}
}

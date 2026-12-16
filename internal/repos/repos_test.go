package repos

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/azplint/azplint/internal/template"
)

// remote makes a git repository whose default branch is dev, with t.yml
// saying where it is: on dev, on main, and at the tag v1 of main.
func remote(t *testing.T) (dir, mainCommit string) {
	t.Helper()
	dir = t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.com", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	commit := func(text string) {
		if err := os.WriteFile(filepath.Join(dir, "t.yml"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		run("add", "t.yml")
		run("commit", "-q", "-m", text)
	}
	run("init", "-q", "-b", "main")
	// link, a symbolic link to /etc/passwd, made in the index alone.
	cmd := exec.Command("git", "hash-object", "-w", "--stdin")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader("/etc/passwd")
	blob, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	run("update-index", "--add", "--cacheinfo", "120000,"+strings.TrimSpace(string(blob))+",link")
	commit("main")
	run("tag", "-a", "v1", "-m", "v1")
	mainCommit = run("rev-parse", "HEAD")
	run("checkout", "-q", "-b", "dev")
	commit("dev")
	return dir, mainCommit
}

func TestOpen(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir, mainCommit := remote(t)
	f := &Fetcher{
		Org:     "https://dev.azure.com/org",
		Project: "web",
		Cache:   t.TempDir(),
		GitURL:  func(template.RepositoryResource) string { return dir },
	}
	tests := []struct {
		name, typ, ref string
		text, branch   string // of t.yml, and the branch in messages
		err            string // a part of it
	}{
		{"default branch", "git", "", "dev", "refs/heads/dev", ""},
		{"branch", "git", "main", "main", "refs/heads/main", ""},
		{"full ref", "Git", "refs/heads/dev", "dev", "refs/heads/dev", ""},
		{"tag", "git", "refs/tags/v1", "main", "refs/tags/v1", ""},
		{"commit", "git", mainCommit, "main", mainCommit, ""},
		{"no such branch", "git", "none", "", "", "Could not get the latest source version for repository shared hosted on Azure Repos using ref refs/heads/none."},
		{"no such branch on GitHub", "github", "none", "", "", `hosted on https://github.com/ using ref refs/heads/none. GitHub reported the error, "No commit found for SHA: refs/heads/none"`},
		{"other type", "bitbucket", "", "", "", "of type bitbucket: give them with --repo"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, err := f.Open(template.RepositoryResource{Alias: "s", Type: tt.typ, Name: "shared", Ref: tt.ref})
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("got %v, want %q in it", err, tt.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			data, err := fs.ReadFile(r.Files, "t.yml")
			if err != nil || string(data) != tt.text {
				t.Errorf("t.yml is %q, %v; want %q", data, err, tt.text)
			}
			if r.Branch != tt.branch || r.URL != "https://dev.azure.com/org/web/_git/shared" || len(r.Version) != 40 {
				t.Errorf("got %+v", r)
			}
			if _, err := fs.Stat(r.Files, ".git"); err == nil {
				t.Error(".git is kept")
			}
		})
	}

	// The server's error is a ServerError; a failure of git isn't.
	_, err := f.Open(template.RepositoryResource{Alias: "s", Type: "git", Name: "shared", Ref: "none"})
	if _, ok := errors.AsType[template.ServerError](err); !ok {
		t.Errorf("%v isn't the server's", err)
	}
	broken := *f
	broken.GitURL = func(template.RepositoryResource) string { return filepath.Join(dir, "none") }
	_, err = broken.Open(template.RepositoryResource{Alias: "s", Type: "git", Name: "shared", Ref: "main"})
	if _, ok := errors.AsType[template.ServerError](err); ok || err == nil {
		t.Errorf("got %v, want git's error", err)
	}

	// A commit the repository hasn't is the server's error too.
	_, err = f.Open(template.RepositoryResource{Alias: "s", Type: "git", Name: "shared", Ref: strings.Repeat("3", 40)})
	if _, ok := errors.AsType[template.ServerError](err); !ok || !strings.Contains(err.Error(), "TF401035: The object '3333") {
		t.Errorf("unknown commit: %v", err)
	}

	// A link is a file of its text.
	r, err := f.Open(template.RepositoryResource{Alias: "s", Type: "git", Name: "shared", Ref: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if data, err := fs.ReadFile(r.Files, "link"); err != nil || string(data) != "/etc/passwd" {
		t.Errorf("link is %q, %v", data, err)
	}

	// A commit fetched before is read from the cache.
	_, err = broken.Open(template.RepositoryResource{Alias: "s", Type: "git", Name: "shared", Ref: mainCommit})
	if err != nil {
		t.Errorf("not from the cache: %v", err)
	}

	// Offline, a ref is the commit it named when it was last read.
	var warnings []string
	offline := broken
	offline.Offline = true
	offline.Warn = func(s string) { warnings = append(warnings, s) }
	r, err = offline.Open(template.RepositoryResource{Alias: "s", Type: "git", Name: "shared", Ref: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Version != mainCommit || r.Branch != "refs/heads/main" {
		t.Errorf("offline: got %+v", r)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "at refs/heads/main is commit "+mainCommit) {
		t.Errorf("warnings %q", warnings)
	}
	for ref, want := range map[string]string{
		"never":                 "refs/heads/never was never fetched",
		strings.Repeat("4", 40): "commit 4444444444444444444444444444444444444444 of shared was never fetched",
	} {
		_, err := offline.Open(template.RepositoryResource{Alias: "s", Type: "git", Name: "shared", Ref: ref})
		if _, ok := errors.AsType[*FetchError](err); !ok || !strings.Contains(err.Error(), want) {
			t.Errorf("offline, %s: got %v, want %q in it", ref, err, want)
		}
	}
}

func TestSafeName(t *testing.T) {
	for in, want := range map[string]string{"web": "web", "..": "__", "a/b c": "a_b_c", "https://dev.azure.com/x": "https___dev.azure.com_x"} {
		if got := safeName(in); got != want {
			t.Errorf("safeName(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestGitHubRepoOffline: offline, the answer is the one kept.
func TestGitHubRepoOffline(t *testing.T) {
	f := &Fetcher{Cache: t.TempDir(), Offline: true}
	if _, err := f.GitHubRepo("a/kept", ""); err == nil {
		t.Error("no error for a repository never read")
	}
	for name, answer := range map[string]string{"a/kept": "", "a/gone": "Not Found"} {
		dir := filepath.Join(f.Cache, "github.com", safeName(name))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "answer"), []byte(answer), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f.github = nil
	for name, want := range map[string]string{"a/kept": "", "a/gone": "Not Found"} {
		if got, err := f.GitHubRepo(name, ""); err != nil || got != want {
			t.Errorf("%s: got %q, %v; want %q", name, got, err, want)
		}
	}
}

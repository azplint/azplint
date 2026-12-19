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
	broken.NoCache = true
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

	// A ref is asked for once a run: without git, it is the same commit.
	t.Run("asked once", func(t *testing.T) {
		t.Setenv("PATH", "")
		r, err := f.Open(template.RepositoryResource{Alias: "s", Type: "git", Name: "shared", Ref: "main"})
		if err != nil || r.Version != mainCommit {
			t.Errorf("got %+v, %v", r, err)
		}
	})

	// A repository that isn't there is an error, though its ref was read.
	broken.NoCache = false
	if _, err := broken.Open(template.RepositoryResource{Alias: "s", Type: "git", Name: "shared", Ref: "main"}); err == nil {
		t.Error("no error for a repository that isn't there")
	}

	// When git can't reach the host, a ref is the commit it named when it
	// was last read.
	var warnings []string
	fallback := broken
	fallback.GitURL = func(template.RepositoryResource) string { return "http://127.0.0.1:1/shared.git" }
	fallback.Warn = func(s string) { warnings = append(warnings, s) }
	r, err = fallback.Open(template.RepositoryResource{Alias: "s", Type: "git", Name: "shared", Ref: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Version != mainCommit || r.Branch != "refs/heads/main" {
		t.Errorf("fallback: got %+v", r)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "at refs/heads/main is commit "+mainCommit) || !strings.Contains(warnings[0], "git couldn't ask") {
		t.Errorf("warnings %q", warnings)
	}
	// When the organization couldn't be asked, git doesn't ask it either.
	warnings = nil
	down := broken
	down.OrgDown = errors.New("the token isn't valid")
	down.refs = nil // not those of broken
	down.Warn = fallback.Warn
	if r, err := down.Open(template.RepositoryResource{Alias: "s", Type: "git", Name: "shared", Ref: "main"}); err != nil || r.Version != mainCommit {
		t.Errorf("organization down: got %+v, %v", r, err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "the token isn't valid") {
		t.Errorf("organization down: warnings %q", warnings)
	}
	// A ref never read, and a commit never fetched, are git's errors.
	for _, ref := range []string{"never", strings.Repeat("4", 40)} {
		_, err := fallback.Open(template.RepositoryResource{Alias: "s", Type: "git", Name: "shared", Ref: ref})
		if _, ok := errors.AsType[*FetchError](err); !ok {
			t.Errorf("fallback, %s: got %v, want git's error", ref, err)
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

// TestGitHubRepoKept: when git can't ask, here for want of git, the answer is
// the one kept, unless NoCache.
func TestGitHubRepoKept(t *testing.T) {
	t.Setenv("PATH", "")
	f := &Fetcher{Cache: t.TempDir()}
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
	f.github, f.NoCache = nil, true
	if _, err := f.GitHubRepo("a/kept", ""); err == nil {
		t.Error("NoCache: no error without git")
	}
}

// TestCannotReach: git couldn't reach the host, as opposed to an answer about
// the repository.
func TestCannotReach(t *testing.T) {
	for _, tt := range []struct {
		err  error
		want bool
	}{
		{errors.New("exec: git: not found"), true},
		{&gitError{"ls-remote", "fatal: unable to access 'https://h/r/': Could not resolve host: h"}, true},
		{&gitError{"ls-remote", "fatal: unable to access 'https://h/r/': The requested URL returned error: 502"}, true},
		{&gitError{"ls-remote", "fatal: unable to access 'https://h/r/': The requested URL returned error: 407"}, true},
		{&gitError{"ls-remote", "fatal: unable to access 'https://h/r/': The requested URL returned error: 403"}, false},
		{&gitError{"ls-remote", "remote: Repository not found.\nfatal: repository 'https://h/r/' not found"}, false},
	} {
		if got := cannotReach(tt.err); got != tt.want {
			t.Errorf("%v: %v, want %v", tt.err, got, tt.want)
		}
	}
}

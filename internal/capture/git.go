package capture

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/azplint/azplint/internal/repos"
)

// gitRepo makes the commits of the cases in a repository of its own, and
// pushes them to remote.
type gitRepo struct {
	dir    string   // a bare repository
	remote string   // https://dev.azure.com/org/project/_git/repo
	env    []string // git's, with the token for remote
}

// newGitRepo makes a bare repository in a new folder under tmp, for remote,
// a repository of org.
func newGitRepo(tmp, remote, org, token string) (*gitRepo, error) {
	dir, err := os.MkdirTemp(tmp, "capture-git-")
	if err != nil {
		return nil, err
	}
	r := &gitRepo{dir: dir, remote: remote, env: append(repos.GitEnv(org, token), "GIT_DIR="+dir)}
	_, err = r.git(nil, "init", "--quiet", "--bare")
	return r, err
}

// sameCommits makes a commit of the same files the same, run after run, so
// a branch that hasn't changed isn't pushed again.
var sameCommits = []string{
	"GIT_AUTHOR_NAME=azplint", "GIT_AUTHOR_EMAIL=azplint@invalid", "GIT_AUTHOR_DATE=2000-01-01T00:00:00Z",
	"GIT_COMMITTER_NAME=azplint", "GIT_COMMITTER_EMAIL=azplint@invalid", "GIT_COMMITTER_DATE=2000-01-01T00:00:00Z",
}

func (r *gitRepo) git(env []string, args ...string) (string, error) {
	// A signature would make each commit another one, and may ask.
	cmd := exec.Command("git", append([]string{"-c", "core.autocrlf=false", "-c", "commit.gpgSign=false"}, args...)...)
	cmd.Env = append(slices.Clone(r.env), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

// commit makes a commit with no parent of the case's files.
func (r *gitRepo) commit(c Case) (string, error) {
	work, err := os.MkdirTemp(filepath.Dir(r.dir), "capture-work-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(work)
	for name, text := range c.Files {
		path := filepath.Join(work, filepath.FromSlash(strings.TrimPrefix(name, "/")))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			return "", err
		}
	}
	defer os.Remove(work + ".index")
	env := append([]string{"GIT_INDEX_FILE=" + work + ".index"}, sameCommits...)
	if _, err := r.git(env, "--work-tree="+work, "add", "--force", "--", "."); err != nil {
		return "", err
	}
	tree, err := r.git(env, "write-tree")
	if err != nil {
		return "", err
	}
	return r.git(env, "commit-tree", tree, "-m", "case "+c.Name)
}

// heads returns the commits of the remote's branches under prefix, by name.
func (r *gitRepo) heads(prefix string) (map[string]string, error) {
	out, err := r.git(nil, "ls-remote", r.remote, "refs/heads/"+prefix+"*")
	if err != nil {
		return nil, err
	}
	refs := map[string]string{}
	for line := range strings.SplitSeq(out, "\n") {
		// git matches the end of a ref too: refs/heads/x/case/y.
		if sha, ref, ok := strings.Cut(line, "\t"); ok && strings.HasPrefix(ref, "refs/heads/"+prefix) {
			refs[strings.TrimPrefix(ref, "refs/heads/")] = sha
		}
	}
	return refs, nil
}

// push sets the remote's branches under prefix to the commits, by name: those
// that differ. With prune it deletes the others, as the server loses some
// among many.
func (r *gitRepo) push(commits map[string]string, prefix string, prune bool) (int, error) {
	remote, err := r.heads(prefix)
	if err != nil {
		return 0, err
	}
	var specs []string
	for branch, commit := range commits {
		if remote[branch] != commit {
			specs = append(specs, commit+":refs/heads/"+branch)
		}
	}
	if prune {
		for branch := range remote {
			if _, ok := commits[branch]; !ok {
				specs = append(specs, ":refs/heads/"+branch)
			}
		}
	}
	const batch = 100 // a command line has a limit
	for i := 0; i < len(specs); i += batch {
		args := append([]string{"push", "--force", "--quiet", r.remote}, specs[i:min(i+batch, len(specs))]...)
		if _, err := r.git(nil, args...); err != nil {
			return i, err
		}
	}
	return len(specs), nil
}

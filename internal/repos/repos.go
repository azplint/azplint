// Package repos gets the files of the repositories of a pipeline's resources,
// for templates read from them (file@alias): it fetches them with git, at the
// commit their ref names, and keeps them in a cache.
//
// Azure Repos (type: git) are read with the organization's token, and GitHub
// (type: github) with the user's own git setup, or GITHUB_TOKEN if it is set.
// The token goes to git in its environment, for its own host only: it is
// neither on the command line nor in a file.
//
// A ref is read again on every run, so a branch that moved is read at its new
// commit, as the server reads it. When git can't ask, the commit it named last
// is read, unless NoCache.
package repos

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/azplint/azplint/internal/cache"
	"github.com/azplint/azplint/internal/template"
)

// Fetcher fetches the repositories of one organization.
type Fetcher struct {
	Org     string // https://dev.azure.com/name, without a slash at the end
	Project string // the pipeline's project, for a name without one
	Token   string // for Org's host
	Cache   string // the directory the files are kept in

	// NoCache: a ref is always asked for. Otherwise, when git can't ask
	// (no network, the host down), a ref is the commit it named when last
	// read, and Warn is told which.
	NoCache bool
	Warn    func(string)
	// OrgDown, if set, is why the organization couldn't be asked, such as
	// a token that isn't valid: git doesn't ask it either.
	OrgDown error

	// GitURL, if set, gives the address git fetches a repository from, in
	// place of its own (tests).
	GitURL func(r template.RepositoryResource) string

	github map[string]string    // GitHubRepo's answers, by name in lower case
	refs   map[string]refAnswer // ls-remote's answers, by URL and ref: asked once a run
	down   map[bool]error       // why git couldn't reach GitHub (true) or Org: not asked again
}

// FetchError is a failure to get the files of a repository, such as git's:
// not the server's error.
type FetchError struct {
	Alias string
	Err   error
}

func (e *FetchError) Error() string { return "repository " + e.Alias + ": " + e.Err.Error() }

func (e *FetchError) Unwrap() error { return e.Err }

// Open gets the files of a repository, as template.Env.OpenRepository. The
// server's errors are template.ServerError, and a failure to get the files is
// a *FetchError.
func (f *Fetcher) Open(r template.RepositoryResource) (*template.Repository, error) {
	github := strings.EqualFold(r.Type, "github")
	if !github && !strings.EqualFold(r.Type, "git") {
		return nil, &template.NotImplementedError{What: "the files of repository " + r.Alias + " of type " + r.Type + ": give them with --repo " + r.Alias + "=dir"}
	}

	// Where it is: its address for git, its URL in the server's messages,
	// the name the server gives it, and its place in the cache.
	var gitURL, address, name, dir string
	if github {
		address = "https://github.com/" + r.Name
		gitURL = address + ".git"
		name = r.Name
		dir = filepath.Join(f.Cache, "github.com", safeName(r.Name))
	} else {
		project, repo, ok := strings.Cut(r.Name, "/")
		if !ok {
			project, repo = f.Project, r.Name
		}
		gitURL = f.Org + "/" + url.PathEscape(project) + "/_git/" + url.PathEscape(repo)
		address = f.Org + "/" + project + "/_git/" + repo
		name = repo
		dir = filepath.Join(f.Cache, safeName(f.Org), safeName(project), safeName(repo))
	}
	if f.GitURL != nil {
		gitURL = f.GitURL(r)
	}

	ref := r.Ref
	if ref != "" && !isCommit(ref) && !strings.HasPrefix(ref, "refs/") {
		ref = "refs/heads/" + ref // a short commit is a branch too
	}
	// The server's errors for a ref that names nothing, and for a commit the
	// repository hasn't.
	noRef := template.ServerError(fmt.Sprintf("Could not get the latest source version for repository %s hosted on Azure Repos using ref %s.", name, ref))
	noCommit := template.ServerError(fmt.Sprintf("TF401035: The object '%s' does not exist.", ref))
	if github {
		noRef = template.ServerError(fmt.Sprintf(`Could not get the latest source version for repository %s hosted on https://github.com/ using ref %s. GitHub reported the error, "No commit found for SHA: %s"`, name, ref, ref))
		noCommit = noRef
	}
	branch, commit := ref, strings.ToLower(ref) // a commit is its own branch in messages
	asked := false
	if !isCommit(ref) {
		var err error
		branch, commit, err = f.lsRemote(gitURL, github, ref)
		asked = err == nil
		if err != nil {
			last, kept := readRefs(dir)[ref]
			// Not for an answer about the repository, such as that it
			// isn't there.
			if f.NoCache || !kept || !cannotReach(err) {
				return nil, &FetchError{r.Alias, err}
			}
			branch, commit = last.Branch, last.Commit
			if f.Warn != nil {
				f.Warn(fmt.Sprintf("repository %s (%s) at %s is commit %s, as fetched %s: git couldn't ask (%v)",
					r.Alias, r.Name, refName(ref), commit, cache.When(last.Time), err))
			}
		} else if commit == "" {
			return nil, noRef
		}
	}

	files := filepath.Join(dir, commit) // a commit's files never change
	if _, statErr := os.Stat(files); statErr != nil {
		err := f.fetch(gitURL, github, commit, dir, files)
		switch {
		case err != nil && isCommit(ref) && notOnServer(err):
			return nil, noCommit
		case err != nil:
			return nil, &FetchError{r.Alias, err}
		}
	}
	if asked {
		// Once its files are had, so the commit kept is one the cache has.
		writeRefs(dir, ref, branch, commit)
	}
	return &template.Repository{Files: os.DirFS(files), URL: address, Branch: branch, Version: commit, GitHub: github}, nil
}

// cannotReach reports whether git couldn't reach the host at all, such as
// with no network, a proxy or the service down, or couldn't run: not an
// answer about the repository.
func cannotReach(err error) bool {
	e, ok := errors.AsType[*gitError](err)
	if !ok {
		return true
	}
	_, status, answered := strings.Cut(e.stderr, "The requested URL returned error: ")
	return strings.Contains(e.stderr, "unable to access") &&
		(!answered || strings.HasPrefix(status, "5") || strings.HasPrefix(status, "407"))
}

// notOnServer reports whether git failed to fetch a commit because the
// repository hasn't it (TF401035 is Azure Repos' "does not exist").
func notOnServer(err error) bool {
	e, ok := errors.AsType[*gitError](err)
	if !ok {
		return false
	}
	msg := e.stderr
	return strings.Contains(msg, "not our ref") || strings.Contains(msg, "TF401035") || strings.Contains(msg, "couldn't find remote ref") || strings.Contains(msg, "unadvertised object")
}

// GitHubRepo says whether git can read a GitHub repository, as
// template.Organization.GitHubRepo: "" if it can, else "Not Found", as GitHub
// answers the server. The server reads it with the service connection
// endpoint, and azplint with the user's access, which may differ.
// The server asks it more than once; git is asked once.
//
// The answer is kept in the cache, for when git can't ask.
func (f *Fetcher) GitHubRepo(name, endpoint string) (string, error) {
	key := strings.ToLower(name)
	if answer, ok := f.github[key]; ok {
		return answer, nil
	}
	kept := filepath.Join(f.Cache, "github.com", safeName(name), "answer") // empty if found
	answer := ""
	_, err := f.git("", true, "ls-remote", "https://github.com/"+name+".git", "HEAD")
	if err != nil && !cannotReach(err) {
		answer, err = "Not Found", nil
	}
	if err == nil {
		_ = cache.Write(kept, []byte(answer)) // failing costs a fallback only
	} else {
		data, readErr := os.ReadFile(kept)
		if f.NoCache || readErr != nil {
			return "", &FetchError{name, err}
		}
		answer = string(data)
		if f.Warn != nil {
			f.Warn(fmt.Sprintf("repository %s on GitHub: as read before, since git couldn't ask (%v)", name, err))
		}
	}
	if f.github == nil {
		f.github = map[string]string{}
	}
	f.github[key] = answer
	return answer, nil
}

var commitRE = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)

func isCommit(ref string) bool { return commitRE.MatchString(ref) }

// refEntry is what a ref named when it was last read.
type refEntry struct {
	Branch string    `json:"branch"`
	Commit string    `json:"commit"`
	Time   time.Time `json:"time"`
}

// readRefs reads the refs a repository's directory in the cache has, by ref
// ("" for the default branch).
func readRefs(dir string) map[string]refEntry {
	refs := map[string]refEntry{}
	if data, err := os.ReadFile(filepath.Join(dir, "refs.json")); err == nil {
		_ = json.Unmarshal(data, &refs) // a broken file is none
	}
	return refs
}

// writeRefs records what ref names now. Failing to costs a fallback only.
func writeRefs(dir, ref, branch, commit string) {
	refs := readRefs(dir)
	refs[ref] = refEntry{Branch: branch, Commit: commit, Time: time.Now().UTC()}
	if data, err := json.MarshalIndent(refs, "", "  "); err == nil {
		_ = cache.Write(filepath.Join(dir, "refs.json"), data)
	}
}

// refName is a ref as messages name it: "the default branch" for "".
func refName(ref string) string {
	if ref == "" {
		return "the default branch"
	}
	return ref
}

// lsRemote returns the branch and the commit that ref names: "" is the default
// branch, and a tag is its commit. An unknown ref gives the commit "".
func (f *Fetcher) lsRemote(gitURL string, github bool, ref string) (branch, commit string, err error) {
	key := gitURL + " " + ref
	if a, ok := f.refs[key]; ok {
		return a.branch, a.commit, a.err
	}
	branch, commit, err = f.askRef(gitURL, github, ref)
	if f.refs == nil {
		f.refs = map[string]refAnswer{}
	}
	f.refs[key] = refAnswer{branch, commit, err}
	return branch, commit, err
}

// refAnswer is what ls-remote said of a ref.
type refAnswer struct {
	branch, commit string
	err            error
}

func (f *Fetcher) askRef(gitURL string, github bool, ref string) (branch, commit string, err error) {
	args := []string{"ls-remote", gitURL, ref}
	if ref == "" {
		args = []string{"ls-remote", "--symref", gitURL, "HEAD"}
	}
	out, err := f.git("", github, args...)
	if err != nil {
		return "", "", err
	}
	branch = ref
	for line := range strings.Lines(out) {
		fields := strings.Fields(line)
		switch {
		case len(fields) == 3 && fields[0] == "ref:" && fields[2] == "HEAD":
			branch = fields[1] // the default branch
		case len(fields) == 2 && fields[1] == ref+"^{}":
			return ref, fields[0], nil // the commit of a tag
		case len(fields) == 2 && (fields[1] == ref || ref == "" && fields[1] == "HEAD"):
			commit = fields[0]
		}
	}
	return branch, commit, nil
}

// fetch writes the files of a commit to files. It fetches into a new directory
// beside it, which it renames when done, so a fetch that fails leaves nothing.
func (f *Fetcher) fetch(gitURL string, github bool, commit, dir, files string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil { // the cache is this user's
		return err
	}
	tmp, err := os.MkdirTemp(dir, "fetch-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	for _, args := range [][]string{
		{"init", "-q"},
		{"fetch", "-q", "--depth", "1", "--no-tags", gitURL, commit},
		// A link is a file of its text, as the server reads it, and can't
		// lead out of the cache.
		{"-c", "core.autocrlf=false", "-c", "core.symlinks=false", "checkout", "-q", "FETCH_HEAD"},
	} {
		if _, err := f.git(tmp, github, args...); err != nil {
			return err
		}
	}
	if err := os.RemoveAll(filepath.Join(tmp, ".git")); err != nil {
		return err
	}
	if err := os.Rename(tmp, files); err != nil {
		if _, statErr := os.Stat(files); statErr == nil {
			return nil // another run fetched it meanwhile
		}
		return err
	}
	return nil
}

// git runs git in dir, never asking anything, and returns what it prints.
// Once git couldn't reach a host, it isn't run for that host again.
func (f *Fetcher) git(dir string, github bool, args ...string) (string, error) {
	down := f.down[github]
	if !github && down == nil {
		down = f.OrgDown
	}
	if down != nil {
		return "", down
	}
	out, err := f.runGit(dir, github, args...)
	if err != nil && cannotReach(err) {
		if f.down == nil {
			f.down = map[bool]error{}
		}
		f.down[github] = err
	}
	return out, err
}

func (f *Fetcher) runGit(dir string, github bool, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	switch {
	case github && os.Getenv("GITHUB_TOKEN") != "":
		cmd.Env = gitEnv([2]string{"http.https://github.com/.extraHeader", basic("x-access-token", os.Getenv("GITHUB_TOKEN"))})
	case github:
		cmd.Env = gitEnv()
	default:
		cmd.Env = GitEnv(f.Org, f.Token)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if _, ok := errors.AsType[*exec.ExitError](err); ok {
			msg := strings.TrimSpace(stderr.String())
			if !github && strings.Contains(msg, "could not read Username") {
				// The organization asked for a sign-in, as for a token
				// without the Code scope (probed 2026-12-18).
				msg += " (does the token have the Code scope?)"
			}
			return "", &gitError{args[0], msg}
		}
		return "", fmt.Errorf("git: %w", err)
	}
	return stdout.String(), nil
}

// GitEnv is git's environment for the organization org, such as
// https://dev.azure.com/name, with token: it sends the token to org alone,
// and asks nothing.
func GitEnv(org, token string) []string {
	return gitEnv([2]string{"credential.helper", ""}, [2]string{"http." + org + "/.extraHeader", basic("", token)})
}

// gitEnv is git's environment that asks nothing, with the settings config
// (name, value) after the user's own of the same kind.
func gitEnv(config ...[2]string) []string {
	// LC_ALL=C: git's messages are matched in English.
	env := append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never", "LC_ALL=C")
	if os.Getenv("GIT_SSH_COMMAND") == "" {
		env = append(env, "GIT_SSH_COMMAND=ssh -o BatchMode=yes") // ssh asks nothing either
	}
	first, _ := strconv.Atoi(os.Getenv("GIT_CONFIG_COUNT"))
	env = append(env, fmt.Sprintf("GIT_CONFIG_COUNT=%d", first+len(config)))
	for i, c := range config {
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", first+i, c[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", first+i, c[1]))
	}
	return env
}

// basic is the header of HTTP's basic authentication.
func basic(user, token string) string {
	return "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+token))
}

// gitError is a git command that failed.
type gitError struct{ command, stderr string }

func (e *gitError) Error() string { return "git " + e.command + ": " + e.stderr }

var unsafeNameRE = regexp.MustCompile(`[^a-z0-9._-]`)

// safeName makes a name, in lower case, one directory can have on every
// system. A name of
// dots alone, such as "..", becomes underscores, so the path stays in the
// cache.
func safeName(s string) string {
	s = unsafeNameRE.ReplaceAllString(strings.ToLower(s), "_")
	if strings.Trim(s, ".") == "" {
		return strings.Repeat("_", len(s))
	}
	return s
}

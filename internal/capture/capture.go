package capture

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// branchPrefix is where the branches of the cases with more files than
// azure-pipelines.yml are, for the server to read them; repo is the
// repository they are in, whose pipeline Config.Pipeline is.
const (
	branchPrefix = "case/"
	repo         = "pipelines"
)

// Config is what Run asks and where.
type Config struct {
	Org      string // https://dev.azure.com/name
	Project  string
	Pipeline int // the id of a pipeline of repo, whose runs are previewed
	Token    string
	Names    Names
	Cases    string   // the folder of the cases
	Prefixes []string // of the cases' names to ask about; none for all
	Jobs     int      // requests at once
	Log      io.Writer
}

// Run asks the server about the cases, and writes its answers, masked, as
// their expected results. It fails if a case fails, or if an answer would
// keep a real name.
func Run(cfg Config) error {
	m, err := NewMasker(cfg.Names)
	if err != nil {
		return err
	}
	cases, unread, err := Discover(cfg.Cases, cfg.Prefixes, m)
	if err != nil {
		return err
	}
	if len(cases)+len(unread) == 0 {
		return errors.New("no cases")
	}
	git, err := newGitRepo(os.TempDir(), cfg.Org+"/"+url.PathEscape(cfg.Project)+"/_git/"+repo, cfg.Org, cfg.Token)
	if err != nil {
		return err
	}
	defer os.RemoveAll(git.dir)
	commits := map[string]string{} // by case
	branches := map[string]string{}
	for _, c := range cases {
		if c.single() {
			continue
		}
		commit, err := git.commit(c)
		if err != nil {
			return fmt.Errorf("%s: %w", c.Name, err)
		}
		commits[c.Name] = commit
		branches[branchPrefix+c.Name] = commit
	}
	pushed, err := git.push(branches, branchPrefix, len(cfg.Prefixes) == 0) // all the cases
	if err != nil {
		return err
	}
	fmt.Fprintf(cfg.Log, "%d cases, %d with a branch, %d branches pushed\n", len(cases), len(branches), pushed)
	heads, err := git.heads("main")
	if err != nil {
		return err
	}
	c := &client{
		http: &http.Client{
			Timeout:       time.Minute,
			Transport:     transport(cfg.Jobs),
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, // a page to sign in
		},
		url:   fmt.Sprintf("%s/%s/_apis/pipelines/%d/preview?api-version=7.1", cfg.Org, url.PathEscape(cfg.Project), cfg.Pipeline),
		token: cfg.Token,
		wait:  time.Sleep,
	}
	errs := askAll(c, m, cfg.Jobs, cases, commits, heads["main"], cfg.Log)
	failed := len(unread)
	for _, name := range slices.Sorted(maps.Keys(unread)) {
		fmt.Fprintf(cfg.Log, "%s: %s\n", name, m.Mask(unread[name].Error()))
	}
	for i, err := range errs {
		if err != nil {
			failed++
			fmt.Fprintf(cfg.Log, "%s: %s\n", cases[i].Name, m.Mask(err.Error()))
		}
	}
	fmt.Fprintf(cfg.Log, "%d cases asked about, %d failed, %d couldn't be read\n", len(cases), failed-len(unread), len(unread))
	if failed > 0 {
		return fmt.Errorf("%d cases failed", failed)
	}
	return nil
}

// transport keeps a connection open for each of jobs requests at once.
func transport(jobs int) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxIdleConnsPerHost = max(jobs, 2)
	return t
}

// progressEvery is how often askAll prints how far it is, in cases.
const progressEvery = 500

// askAll asks about the cases, jobs at once, and gives the error of each.
func askAll(c *client, m *Masker, jobs int, cases []Case, commits map[string]string, mainCommit string, log io.Writer) []error {
	errs := make([]error, len(cases))
	sem := make(chan struct{}, max(jobs, 1))
	var wg sync.WaitGroup
	var stop breaker
	for i, cs := range cases {
		if i > 0 && i%progressEvery == 0 {
			fmt.Fprintf(log, "%d/%d\n", i, len(cases)) // asked about, but the last few
		}
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			if stop.open() {
				errs[i] = errStopped
				return
			}
			errs[i] = ask(c, m, cs, commits[cs.Name], mainCommit)
			stop.record(errs[i])
		})
	}
	wg.Wait()
	return errs
}

// ask asks about a case and writes the answer: a case of one file is sent as
// it is, at main; another is at its branch.
func ask(c *client, m *Masker, cs Case, commit, mainCommit string) error {
	req := previewRequest{PreviewRun: true, TemplateParameters: cs.Parameters}
	ref := "refs/heads/" + branchPrefix + cs.Name
	if cs.single() {
		ref = "refs/heads/main"
		text := cs.Files["/"+rootFile] // even empty: else the server reads main's
		req.YamlOverride = &text
	}
	req.Resources = previewResources{Repositories: map[string]repoRef{"self": {RefName: ref}}}
	answer, err := c.preview(req)
	file, other := expectedYAML, expectedErr
	switch se, ok := errors.AsType[*serverError](err); {
	case ok:
		file, other = expectedErr, expectedYAML
		msg := newIDRE.ReplaceAllString(hideCommits(se.Message, commit, mainCommit), "${1}<id>")
		answer = m.MaskError(se.TypeKey+"\n"+msg, cs.Files)
	case err != nil:
		return err
	default:
		answer = m.Mask(hideCommits(answer, commit, mainCommit))
	}
	answer = strings.TrimRight(strings.ReplaceAll(answer, "\r\n", "\n"), "\n") + "\n"
	if m.leak(answer) {
		return errors.New("the answer keeps a real name after masking: not written")
	}
	if err := os.WriteFile(filepath.Join(cs.Dir, file), []byte(answer), 0o644); err != nil { //nolint:gosec // G306: a file of the repository
		return err
	}
	if err := os.Remove(filepath.Join(cs.Dir, other)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// newIDRE is an id the server makes anew for each request: of a container
// without an image.
var newIDRE = regexp.MustCompile(`(container resource: )[0-9a-f]{32}\b`)

// hideCommits puts <commit> in place of the commits a case was read from,
// which change from run to run: in errors, and in Build.SourceVersion.
func hideCommits(s string, commits ...string) string {
	for _, commit := range commits {
		if commit != "" {
			s = strings.ReplaceAll(s, commit, "<commit>")
		}
	}
	return s
}

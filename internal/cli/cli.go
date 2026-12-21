// Package cli is azplint's command line.
package cli

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/azdo"
	"github.com/azplint/azplint/internal/cache"
	"github.com/azplint/azplint/internal/lint"
	"github.com/azplint/azplint/internal/repos"
	"github.com/azplint/azplint/internal/tasks"
	"github.com/azplint/azplint/internal/template"
	"github.com/azplint/azplint/internal/yamlout"
)

// The exit codes.
const (
	exitOK          = 0
	exitInvalid     = 1 // the pipeline has an error
	exitFailed      = 2 // wrong usage, or a file that can't be read
	exitUnsupported = 3 // azplint can't expand the pipeline yet
)

// version is the release build's, given to Run.
var version string

// Run runs azplint with args, as the given version, and gives the exit code.
func Run(v string, args []string, stdout, stderr io.Writer) int {
	version = v
	return run(args, stdout, stderr)
}

func buildVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}

// run runs azplint with args and gives the exit code.
func run(args []string, stdout, stderr io.Writer) int {
	code := exitOK
	root := newCommand(&code)
	if len(args) == 0 { // winget checks a tool by running it so
		args = []string{"--help"}
	}
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	if cmd, err := root.ExecuteC(); err != nil {
		fmt.Fprintln(stderr, "azplint:", err)
		fmt.Fprint(stderr, cmd.UsageString())
		return exitFailed
	}
	return code
}

// newCommand returns the command line of azplint. A command sets code; a
// mistake in its use is an error.
func newCommand(code *int) *cobra.Command {
	root := &cobra.Command{
		Use:           "azplint",
		Short:         "azplint expands and lints Azure Pipelines YAML locally",
		Version:       buildVersion(),
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.SetVersionTemplate("azplint {{.Version}}\n")

	expandCmd := pipelineCommand("expand", "Print the pipeline as Azure Pipelines expands it",
		`expand prints the pipeline as Azure Pipelines expands it.
file defaults to azure-pipelines.yml.`, false, code, func(list []options, stdout, stderr io.Writer) int {
			return expand(list[0], stdout, stderr)
		})
	lintCmd := pipelineCommand("lint", "Check the pipeline for mistakes that pass validation but go wrong when it runs",
		`lint expands the pipeline as expand does, and prints the mistakes that
Azure Pipelines accepts but that go wrong when the pipeline runs, such as a
task input the agent never passes to the task. With no file it lints the
pipelines of the configuration, or else azure-pipelines.yml.

The exit code is 1 if a finding is an error; warnings alone give 0. A
pipeline the server would reject gives its errors as expand does, with exit
code 1; in the formats other than text they are findings too, of the rule
invalid-pipeline. Of several pipelines, the exit code is the worst:
2, then 1, then 3.

`+rulesHelp(), true, code, lintFiles)

	versionCmd := &cobra.Command{
		Use:   "version",
		Short: "Print the version of azplint",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Fprintln(cmd.OutOrStdout(), "azplint", buildVersion())
		},
	}
	root.AddCommand(expandCmd, lintCmd, versionCmd)
	return root
}

// pipelineCommand returns a command that reads one pipeline, or several:
// those given, or else the configuration's. act gives the exit code.
func pipelineCommand(name, short, long string, several bool, code *int, act func(list []options, stdout, stderr io.Writer) int) *cobra.Command {
	o := options{
		params:    map[string]string{},
		variables: map[string]string{},
		repos:     map[string]string{},
	}
	cmd := &cobra.Command{
		Use:   name + " [file]",
		Short: short,
		Long:  long,
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			files := args
			if len(files) == 0 {
				files = []string{"azure-pipelines.yml"}
			}
			c, err := findConfig(o, files[0])
			// The files to read, each with its pipeline of the
			// configuration, nil if none: a file listed twice is read twice.
			var read []string
			var of []*pipeline
			if err == nil {
				if len(o.pipelines) > 0 {
					read, of, err = byName(c, o.pipelines, args, several)
				} else if several && len(args) == 0 && len(c.Pipelines) > 0 {
					for i := range c.Pipelines {
						read, of = append(read, c.Pipelines[i].File), append(of, &c.Pipelines[i])
					}
				} else {
					for _, file := range files {
						found := c.find(file)
						switch {
						case len(found) == 0:
							read, of = append(read, file), append(of, nil)
						case several:
							for _, p := range found {
								read, of = append(read, file), append(of, p)
							}
						default:
							if len(found) > 1 {
								fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s is listed %d times in the configuration: it expands as %s\n", file, len(found), found[0].Name)
							}
							read, of = append(read, file), append(of, found[0])
						}
					}
				}
				if err == nil {
					err = oneRepository(read, o.root)
				}
			}
			if err != nil {
				// Not a mistake of the command line: no usage.
				fmt.Fprintln(cmd.ErrOrStderr(), "azplint:", err)
				*code = exitFailed
				return nil
			}
			orgOfFile := o.org == "" && o.project == "" && c.Org != ""
			// A new o, not =: the o of the flags stays as they gave it.
			base := withConfig(o, c)
			if orgOfFile && os.Getenv("AZURE_DEVOPS_TOKEN") == "" {
				// As for a contributor, or a pull request from a fork,
				// which has no secrets.
				fmt.Fprintln(cmd.ErrOrStderr(), "warning: AZURE_DEVOPS_TOKEN isn't set: the organization of the configuration isn't checked")
				base.org, base.project = "", ""
			}
			if (base.org == "") != (base.project == "") {
				return errors.New("--org and --project go together")
			}
			if base.noCache && base.org == "" {
				if orgOfFile {
					return errors.New("--no-cache needs AZURE_DEVOPS_TOKEN")
				}
				return errors.New("--no-cache goes with --org")
			}
			if len(read) > 1 && len(o.params) > 0 {
				// A pipeline that doesn't declare one would fail.
				return errors.New("--param goes with one pipeline: give those of each in the configuration's pipelines")
			}
			var list []options
			for i, file := range read {
				list = append(list, withPipeline(base, o, c, file, of[i]))
			}
			*code = act(list, cmd.OutOrStdout(), cmd.ErrOrStderr())
			return nil
		},
	}
	if several {
		cmd.Use = name + " [file...]"
		cmd.Args = cobra.ArbitraryArgs
	}
	flags := cmd.Flags()
	flags.VarP(pairs{o.params, "name=value"}, "param", "p", "a parameter the run is started with")
	flags.Var(pairs{o.variables, "name=value"}, "var", "a variable of the server, such as Build.Reason=PullRequest;\n"+
		"the others are those of a run started by hand on the branch main")
	flags.VarP(pairs{o.repos, "alias=dir"}, "repo", "r", "where a repository of resources is, for templates read from it\n"+
		"(file@alias): the folder of its clone, at the ref the pipeline names;\n"+
		"with --org, a repository not given is fetched with git")
	flags.StringVar(&o.org, "org", "", "the organization, a `URL` such as https://dev.azure.com/name, to check\n"+
		"against its tasks and what its project has; the token is AZURE_DEVOPS_TOKEN")
	flags.StringVar(&o.project, "project", "", "the `name` of the pipeline's project, with --org")
	flags.BoolVar(&o.noCache, "no-cache", false, "with --org, ask for everything: by default the task list is\n"+
		"taken from the cache for a day, and when the organization or git can't\n"+
		"be asked, what was fetched before is used, with a warning")
	flags.StringVar(&o.root, "root", "", "the `folder` of the pipeline's repository, where templates are read from;\n"+
		"by default the nearest folder above the file with .git, else the file's own")
	flags.StringVar(&o.config, "config", "", "the configuration `file`; by default "+configFile+" in the repository's folder,\n"+
		"if it is there. Flags win over it")
	what := "the pipeline of the configuration to read, by its name, in place of a file"
	if several {
		what = "pipelines of the configuration to lint, by their names, in place of files"
	}
	flags.StringSliceVar(&o.pipelines, "pipeline", nil, what)
	if name == "lint" {
		o.format = "text"
		flags.Var(choice{&o.format, formats}, "format", "how to print the findings: "+strings.Join(formats, ", ")+";\n"+
			"github and azure annotate the run of a pull request, sarif is for code scanning")
		flags.Var(rules{&o.disable}, "disable", "rules not to report, such as condition-status,deprecated (see Rules)")
	}
	flags.SortFlags = false
	return cmd
}

// rulesHelp lists lint's rules for lint --help, and how to suppress a finding.
func rulesHelp() string {
	var b strings.Builder
	b.WriteString("Rules:\n")
	for _, r := range lint.Rules {
		fmt.Fprintf(&b, "  %-19s %s\n", r, lint.RuleHelp[r])
	}
	b.WriteString("\nA comment suppresses a finding on its line, or alone on a line, on the next:\n" +
		"  # azplint-ignore: rule[, rule] -- reason")
	return b.String()
}

// choice is a flag that takes one of a list of values.
type choice struct {
	value *string
	of    []string
}

func (c choice) Set(s string) error {
	if !slices.Contains(c.of, s) {
		return fmt.Errorf("want one of %s", strings.Join(c.of, ", "))
	}
	*c.value = s
	return nil
}
func (c choice) Type() string   { return "format" }
func (c choice) String() string { return *c.value }

// rules is a flag that takes names of lint's rules, separated by commas, again
// and again.
type rules struct{ list *[]string }

func (r rules) Set(s string) error {
	for name := range strings.SplitSeq(s, ",") {
		name = strings.TrimSpace(name)
		if err := checkRule(name); err != nil {
			return err
		}
		*r.list = append(*r.list, name)
	}
	return nil
}

// checkRule checks that name is one of lint's rules.
func checkRule(name string) error {
	if !slices.Contains(lint.Rules, name) {
		return fmt.Errorf("%q isn't a rule (rules: %s)", name, strings.Join(lint.Rules, ", "))
	}
	return nil
}

func (r rules) Type() string   { return "rule,..." }
func (r rules) String() string { return "" }

// pairs is a flag that takes name=value, again for each name. form is how
// the help names its value.
type pairs struct {
	m    map[string]string
	form string
}

func (p pairs) Set(s string) error { return setPair(p.m, s) }
func (p pairs) Type() string       { return p.form }
func (p pairs) String() string     { return "" }

// options are what expand and lint are given.
type options struct {
	file              string
	params, variables map[string]string
	repos             map[string]string // folders, by alias
	org, project      string
	noCache           bool
	root              string   // "" to find it
	config            string   // the configuration's file; "" to find it
	tasks             []string // tasks of extensions, from the configuration
	disable           []string // lint's rules not to report
	format            string   // of lint's output
	name              string   // of the configuration's pipeline, if it has one
	pipelines         []string // --pipeline: those of the configuration, by name
}

// byName returns the files of the configuration's pipelines that names name,
// each with its pipeline. Files aren't given with them, and expand reads one.
func byName(c *config, names, files []string, several bool) ([]string, []*pipeline, error) {
	switch {
	case len(files) > 0:
		return nil, nil, errors.New("--pipeline names the pipelines in place of files: give one or the other")
	case !several && len(names) > 1:
		return nil, nil, errors.New("--pipeline: expand reads one pipeline")
	}
	var read []string
	var of []*pipeline
	for _, name := range names {
		i := slices.IndexFunc(c.Pipelines, func(p pipeline) bool { return p.Name == name })
		if i < 0 {
			var known []string
			for _, p := range c.Pipelines {
				if p.Name != "" {
					known = append(known, p.Name)
				}
			}
			return nil, nil, fmt.Errorf("--pipeline: the configuration has no pipeline named %s (named: %s)", name, cmp.Or(strings.Join(known, ", "), "none"))
		}
		read, of = append(read, c.Pipelines[i].File), append(of, &c.Pipelines[i])
	}
	return read, of, nil
}

// withDefaults adds the variables of the server that aren't given.
func withDefaults(given map[string]string) map[string]string {
	branch := "refs/heads/main"
	if value, ok := lookup(given, "Build.SourceBranch"); ok {
		branch = value
	}
	// The commit isn't known: nothing is better than a made-up one.
	variables := template.SystemVariables(branch, "")
	for name, value := range given {
		set(variables, name, value)
	}
	return variables
}

// setPair sets the value that name=value gives.
func setPair(m map[string]string, pair string) error {
	name, value, ok := strings.Cut(pair, "=")
	if !ok || name == "" {
		return errors.New("want name=value")
	}
	set(m, name, value)
	return nil
}

// lookup returns the value of name in m, in any case.
func lookup(m map[string]string, name string) (string, bool) {
	for old, value := range m {
		if strings.EqualFold(old, name) {
			return value, true
		}
	}
	return "", false
}

// set sets a value, in place of one whose name differs in case only.
func set(m map[string]string, name, value string) {
	maps.DeleteFunc(m, func(old, _ string) bool { return strings.EqualFold(old, name) })
	m[name] = value
}

func expand(o options, stdout, stderr io.Writer) int {
	g, err := connect(o, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "azplint:", err)
		return exitFailed
	}
	got, code := expandFile(o, g, stderr)
	if code != exitOK {
		return code
	}
	if _, err := io.WriteString(stdout, yamlout.Marshal(got.pipeline)); err != nil {
		fmt.Fprintln(stderr, "azplint:", err)
		return exitFailed
	}
	return exitOK
}

// expanded is a pipeline as Azure Pipelines expands it.
type expanded struct {
	pipeline *yaml.Node
	env      *template.Env // what it was expanded with
	root     string        // the folder of the pipeline's repository
	err      error         // why it didn't expand: the exit code is 1
}

// expandFile expands the pipeline o names, with what g knows of the
// organization if g isn't nil. If it can't, it says why and returns the exit
// code, with what it tried if it read the file: the error of expanding it is
// in err.
func expandFile(o options, g *orgState, stderr io.Writer) (*expanded, int) {
	data, err := os.ReadFile(o.file)
	if err != nil {
		fmt.Fprintln(stderr, "azplint:", err)
		return nil, exitFailed
	}
	repoRoot, name, err := repository(o.file, o.root)
	if err != nil {
		fmt.Fprintln(stderr, "azplint:", err)
		return nil, exitFailed
	}
	warn := func(s string) { fmt.Fprintln(stderr, "warning:", s) }
	env := &template.Env{
		File:           name,
		System:         o.variables,
		Parameters:     o.params,
		WarnTask:       func(err error) { warn(err.Error()) },
		ExtensionTasks: o.tasks,
		Repository:     &template.Repository{Files: os.DirFS(repoRoot)},
	}
	var fetcher *repos.Fetcher // with --org
	env.OpenRepository = func(r template.RepositoryResource) (*template.Repository, error) {
		if dir, ok := lookup(o.repos, r.Alias); ok {
			return &template.Repository{Files: os.DirFS(dir)}, nil
		}
		if fetcher == nil {
			return nil, &template.NotImplementedError{What: "the files of repository " + r.Alias + ": give them with --repo " + r.Alias + "=dir, or the organization with --org"}
		}
		return fetcher.Open(r)
	}
	if g != nil {
		g.setUp(env, repoRoot, warn)
		fetcher = g.fetcher
	}
	pipeline, err := template.Expand(data, env)
	if err != nil {
		return &expanded{env: env, root: repoRoot, err: err}, report(o.file, err, stderr)
	}
	return &expanded{pipeline: pipeline, env: env, root: repoRoot}, exitOK
}

// userCacheDir is the directory of the user's caches; tests replace it.
var userCacheDir = os.UserCacheDir

// orgState is what is known of the organization and its project, for
// every pipeline of a run.
type orgState struct {
	client  *azdo.Client
	url     *url.URL
	known   *template.Organization
	tasks   *tasks.List
	system  map[string]string // the variables that depend on it
	fetcher *repos.Fetcher    // of its repositories and GitHub's
	warn    func(string)      // of the pipeline being expanded
	// The repository at a root, with its pipelines; nil if not known.
	repos map[string]*orgRepository
}

// orgRepository is a repository of the project, with its pipelines.
type orgRepository struct {
	azdo.GitRepository
	definitions []azdo.Definition
}

// connect asks the organization of o, if o has one, for its tasks, with those
// of its extensions, and for what its project has. What can't be asked for
// is what the cache kept, unless o.noCache, and a warning says why and when
// it was had.
func connect(o options, stderr io.Writer) (*orgState, error) {
	if o.org == "" {
		return nil, nil
	}
	org, project, noCache := strings.TrimSuffix(o.org, "/"), o.project, o.noCache
	g := &orgState{warn: func(s string) { fmt.Fprintln(stderr, "warning:", s) }, repos: map[string]*orgRepository{}}
	warn := func(s string) { g.warn(s) }
	dir, err := userCacheDir()
	if err != nil {
		dir = os.TempDir()
	}
	dir = filepath.Join(dir, "azplint")
	token := os.Getenv("AZURE_DEVOPS_TOKEN")
	var client *azdo.Client
	if token == "" && !noCache {
		client, err = azdo.Offline(org, project)
	} else {
		client, err = azdo.New(org, project, token)
	}
	if err != nil {
		return nil, err
	}
	client.Cache = filepath.Join(dir, "answers")
	client.NoCache = noCache
	versions, kept, err := client.Tasks(true, 24*time.Hour) // they change seldom, and the list is large
	if err != nil {
		return nil, err
	}
	known, unchecked, err := client.Organization()
	if err != nil {
		return nil, err
	}
	for _, msg := range unchecked {
		warn(msg)
	}
	collection, err := client.CollectionID()
	if err != nil {
		return nil, err
	}
	g.client, g.known = client, known
	g.url, _ = url.Parse(org) // azdo has checked it
	g.system = map[string]string{
		"System.TeamProject":   known.Project,
		"System.TeamProjectId": known.ProjectID,
		"System.CollectionId":  collection,
	}
	if strings.EqualFold(g.url.Host, "dev.azure.com") {
		// As the server has them for such an address; other ones weren't seen.
		for _, name := range []string{"System.CollectionUri", "System.TeamFoundationCollectionUri", "System.TaskDefinitionsUri"} {
			g.system[name] = org + "/"
		}
	}
	g.tasks = tasks.NewList(versions)
	if kept && client.Unreachable == nil {
		// For a task not in the list, such as of an extension installed
		// since; a list of the last minutes is taken as it is.
		g.tasks.Fresh = func() []tasks.Version {
			versions, _, err := client.Tasks(true, 10*time.Minute)
			if client.Unreachable != nil {
				warn(fmt.Sprintf("the organization couldn't be asked again for its tasks (%v)", client.Unreachable))
			}
			if err != nil || client.Unreachable != nil {
				return nil
			}
			return versions
		}
	}
	if client.Unreachable != nil && !client.Fetched.IsZero() {
		warn(fmt.Sprintf("the organization couldn't be asked (%v): what it has is as fetched %s", client.Unreachable, cache.When(client.Fetched)))
	}
	g.fetcher = &repos.Fetcher{
		Org:     org,
		Project: cmp.Or(known.Project, project), // the name as given, without its scope
		Token:   token,
		Cache:   dir,
		NoCache: noCache,
		Warn:    warn,
		OrgDown: client.Unreachable,
	}
	known.GitHubRepo = g.fetcher.GitHubRepo
	return g, nil
}

// repository returns the repository at root if it is the organization's and
// can be had, asked for once; else nil, and its variables stay unknown.
func (g *orgState) repository(root string) *orgRepository {
	if r, ok := g.repos[root]; ok {
		return r
	}
	g.repos[root] = nil
	name, ok := repositoryName(root, g.url, g.known.Project)
	if !ok || g.known.Repositories == nil {
		return nil
	}
	found, err := g.client.Repository(name)
	if err != nil {
		return nil
	}
	r := &orgRepository{GitRepository: found}
	r.definitions, _ = g.client.Definitions(found.ID)
	g.repos[root] = r
	return r
}

// setUp sets what env knows of the organization, and the variables that
// depend on it, also of the repository at root if it is the organization's,
// and of the pipeline of env's file. warn is told of what comes up as it
// expands.
func (g *orgState) setUp(env *template.Env, root string, warn func(string)) {
	g.warn = warn
	env.Organization = g.known
	env.Tasks = g.tasks
	system := maps.Clone(g.system)
	if r := g.repository(root); r != nil {
		system["Build.Repository.Id"] = r.ID
		system["Build.Repository.Name"] = r.Name
		system["Build.Repository.Uri"] = r.WebURL
		if d, ok := definition(r.definitions, env.File); ok {
			system["System.DefinitionId"] = strconv.Itoa(d.ID)
			system["Build.DefinitionName"] = d.Name
			system["Build.DefinitionVersion"] = strconv.Itoa(d.Revision)
			if d.Path == `\` { // the value in a folder wasn't seen
				system["Build.DefinitionFolderPath"] = d.Path
			}
		}
	}
	for name, value := range system {
		if value == "" { // such as the project's id, without its scope
			continue
		}
		if _, ok := lookup(env.System, name); !ok { // --var wins
			env.System[name] = value
		}
	}
}

// definition returns the pipeline of all whose file is file, such as
// /azure-pipelines.yml, if there is one only.
func definition(all []azdo.Definition, file string) (azdo.Definition, bool) {
	var found azdo.Definition
	count := 0
	for _, d := range all {
		// The server writes the file with a slash before it or without; the
		// path given may differ in case, on Windows.
		if strings.EqualFold(strings.TrimPrefix(d.Process.YamlFilename, "/"), strings.TrimPrefix(file, "/")) {
			found = d
			count++
		}
	}
	return found, count == 1
}

// repositoryName returns the name of the repository at root if git's remote
// origin is a repository of the project in the organization at orgURL: by
// https, such as https://dev.azure.com/org/project/_git/name, or by ssh, such
// as git@ssh.dev.azure.com:v3/org/project/name.
func repositoryName(root string, orgURL *url.URL, project string) (string, bool) {
	remote := originURL(root)
	if remote == "" {
		return "", false
	}
	if after, ok := strings.CutPrefix(remote, "git@ssh.dev.azure.com:v3/"); ok {
		// The same by https.
		org, path, _ := strings.Cut(after, "/")
		p, name, _ := strings.Cut(path, "/")
		remote = "https://dev.azure.com/" + org + "/" + p + "/_git/" + name
	}
	u, err := url.Parse(remote)
	if err != nil || !strings.EqualFold(u.Host, orgURL.Host) || len(u.Path) < len(orgURL.Path) ||
		!strings.EqualFold(u.Path[:len(orgURL.Path)], orgURL.Path) {
		return "", false
	}
	parts := strings.Split(strings.Trim(u.Path[len(orgURL.Path):], "/"), "/") // project, _git, name
	if len(parts) != 3 || parts[1] != "_git" || !strings.EqualFold(parts[0], project) || parts[2] == "" {
		return "", false
	}
	name, err := url.PathUnescape(parts[2])
	return name, err == nil
}

// originURL returns the URL of git's remote origin of the repository at root,
// or "" if it has none.
func originURL(root string) string {
	out, err := exec.Command("git", "-C", root, "remote", "get-url", "origin").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// azureRemote reports whether a git remote is on Azure Repos, by https or ssh
// (git@ssh.dev.azure.com:v3/org/project/repo).
func azureRemote(remote string) bool {
	host := ""
	if u, err := url.Parse(remote); err == nil && u.Host != "" {
		host = u.Hostname()
	} else if _, after, ok := strings.Cut(remote, "@"); ok {
		host, _, _ = strings.Cut(after, ":") // scp-like
	}
	return strings.EqualFold(host, "ssh.dev.azure.com") || azureHostname(host)
}

// repository returns the root of the repository that file is in, and the
// file's name as the server has it: its path from that root, with a slash
// before it. The root is given, or else that of the git repository file is
// in, or its directory if it is in none.
func repository(file, given string) (root, name string, err error) {
	abs, err := filepath.Abs(file)
	if err != nil {
		return "", "", err
	}
	root = gitRoot(filepath.Dir(abs))
	if given != "" {
		if root, err = filepath.Abs(given); err != nil {
			return "", "", err
		}
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || !filepath.IsLocal(rel) {
		return "", "", fmt.Errorf("%s is not in the folder %s", file, root)
	}
	return root, "/" + filepath.ToSlash(rel), nil
}

// oneRepository checks that the files are in one git repository, or all in
// none: the configuration and the organization's answers are the first's.
func oneRepository(files []string, given string) error {
	first, _, err := repository(files[0], given)
	if err != nil {
		return nil // expandFile says why
	}
	for _, file := range files[1:] {
		root, _, err := repository(file, given)
		if err != nil {
			continue
		}
		inOne, inNone := isRepository(first) && isRepository(root) && samePath(root, first), !isRepository(first) && !isRepository(root)
		if !inOne && !inNone {
			return fmt.Errorf("%s and %s are in two repositories: lint each in its own run", files[0], file)
		}
	}
	return nil
}

// isRepository reports whether dir is a git repository's folder.
func isRepository(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// gitRoot returns the nearest directory from dir up that has .git, or dir if
// none has.
func gitRoot(dir string) string {
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return d
		}
		if filepath.Dir(d) == d {
			return dir
		}
	}
}

// report prints why a file can't be expanded and returns the exit code.
func report(file string, err error, stderr io.Writer) int {
	if _, ok := errors.AsType[*repos.FetchError](err); ok {
		fmt.Fprintln(stderr, "azplint:", err)
		return exitFailed
	}
	if _, ok := errors.AsType[*template.NotImplementedError](err); ok {
		fmt.Fprintln(stderr, err)
		return exitUnsupported
	}
	if _, ok := errors.AsType[*template.YAMLError](err); ok {
		fmt.Fprintf(stderr, "%s: %v\n", yamlErrorFile(err, file), err)
		return exitInvalid
	}
	fmt.Fprintln(stderr, err)
	return exitInvalid
}

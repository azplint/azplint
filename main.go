// Command azplint expands and lints Azure Pipelines YAML locally.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/azplint/azplint/internal/template"
	"github.com/azplint/azplint/internal/yamlout"
)

const usage = `usage: azplint expand [--param name=value]... [--var name=value]... [--repo alias=dir]... [file]

expand prints the pipeline as Azure Pipelines expands it.
file defaults to azure-pipelines.yml.

  --param  a parameter the run is started with
  --var    a variable of the server, such as Build.Reason=PullRequest;
           the others are those of a run started by hand on the branch main
  --repo   where a repository of resources is, for templates read from it
           (file@alias): the folder of its clone, at the ref the pipeline names
`

// The exit codes.
const (
	exitOK          = 0
	exitInvalid     = 1 // the pipeline has an error
	exitFailed      = 2 // wrong usage, or a file that can't be read
	exitUnsupported = 3 // azplint can't expand the pipeline yet
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	for _, arg := range args {
		if arg == "help" || arg == "-h" || arg == "--help" {
			fmt.Fprint(stdout, usage)
			return exitOK
		}
	}
	if len(args) == 0 || args[0] != "expand" {
		fmt.Fprint(stderr, usage)
		return exitFailed
	}

	params := map[string]string{}
	variables := map[string]string{}
	repos := map[string]string{} // folders, by alias
	flags := flag.NewFlagSet("expand", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { fmt.Fprint(stderr, usage) }
	flags.Func("param", "", func(s string) error { return setPair(params, s) })
	flags.Func("var", "", func(s string) error { return setPair(variables, s) })
	flags.Func("repo", "", func(s string) error { return setPair(repos, s) })
	if err := flags.Parse(args[1:]); err != nil {
		return exitFailed
	}
	file := "azure-pipelines.yml"
	switch flags.NArg() {
	case 0:
	case 1:
		file = flags.Arg(0)
	default:
		fmt.Fprint(stderr, usage)
		return exitFailed
	}
	return expand(file, params, withDefaults(variables), repos, stdout, stderr)
}

// withDefaults adds the variables of the server that aren't given.
func withDefaults(given map[string]string) map[string]string {
	branch := "refs/heads/main"
	for name, value := range given {
		if strings.EqualFold(name, "Build.SourceBranch") {
			branch = value
		}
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

// set sets a value, in place of one whose name differs in case only.
func set(m map[string]string, name, value string) {
	maps.DeleteFunc(m, func(old, _ string) bool { return strings.EqualFold(old, name) })
	m[name] = value
}

func expand(file string, params, variables, repos map[string]string, stdout, stderr io.Writer) int {
	data, err := os.ReadFile(file)
	if err != nil {
		fmt.Fprintln(stderr, "azplint:", err)
		return exitFailed
	}
	repoRoot, name := repository(file)
	root, err := template.ReadPipeline(data, name)
	if err != nil {
		return report(file, err, stderr)
	}
	pipeline, err := template.ExpandPipeline(root, &template.Env{
		File:       name,
		System:     variables,
		Parameters: params,
		WarnTask:   func(err error) { fmt.Fprintln(stderr, "warning:", err) },
		Repository: &template.Repository{Files: os.DirFS(repoRoot)},
		OpenRepository: func(r template.RepositoryResource) (*template.Repository, error) {
			for alias, dir := range repos {
				if strings.EqualFold(alias, r.Alias) {
					return &template.Repository{Files: os.DirFS(dir)}, nil
				}
			}
			return nil, &template.NotImplementedError{What: "the files of repository " + r.Alias + ": give them with --repo " + r.Alias + "=dir"}
		},
	})
	if err != nil {
		return report(file, err, stderr)
	}
	if _, err := io.WriteString(stdout, yamlout.Marshal(pipeline)); err != nil {
		fmt.Fprintln(stderr, "azplint:", err)
		return exitFailed
	}
	return exitOK
}

// repository returns the root of the git repository that file is in, or its
// directory if it is in none, and the file's name as the server has it: its
// path from that root, with a slash before it.
func repository(file string) (root, name string) {
	abs, err := filepath.Abs(file)
	if err != nil {
		return filepath.Dir(file), "/" + filepath.Base(file)
	}
	root = filepath.Dir(abs)
	for dir := root; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			root = dir
			break
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return filepath.Dir(abs), "/" + filepath.Base(file)
	}
	return root, "/" + filepath.ToSlash(rel)
}

// report prints why a file can't be expanded and returns the exit code.
func report(file string, err error, stderr io.Writer) int {
	if _, ok := errors.AsType[*template.NotImplementedError](err); ok {
		fmt.Fprintln(stderr, err)
		return exitUnsupported
	}
	if e, ok := errors.AsType[*template.YAMLError](err); ok {
		if e.File != "" { // a template's
			file = e.File
		}
		fmt.Fprintf(stderr, "%s: %v\n", file, err)
		return exitInvalid
	}
	fmt.Fprintln(stderr, err)
	return exitInvalid
}

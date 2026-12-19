package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// configFile is the name of the configuration in the root of the pipeline's
// repository.
const configFile = ".azplint.yml"

// config is what the configuration holds: the flags' defaults for the
// repository. A flag wins over it; a --var or --repo over its name only, and
// --disable adds to lint.disable.
//
//	org: https://dev.azure.com/contoso   # as --org
//	project: web                         # as --project
//	variables:                           # as --var
//	  Build.Reason: PullRequest
//	repositories:                        # as --repo; a folder from the file's
//	  templates: ../pipeline-templates
//	tasks: [SonarQubePrepare@5]          # tasks of extensions, known without --org
//	lint:
//	  disable: [condition-status]        # as --disable
//	pipelines:                           # what lint lints with no file given
//	  - azure-pipelines.yml              # a file from the configuration's folder
//	  - file: deploy/release.yml
//	    name: prod                       # needed for a file listed twice
//	    parameters: {environment: prod}  # as --param, of any type
//	    variables: {Build.Reason: Manual}
//
// The token isn't in it: the file is in the repository.
type config struct {
	Org          string            `yaml:"org"`
	Project      string            `yaml:"project"`
	Variables    map[string]string `yaml:"variables"`
	Repositories map[string]string `yaml:"repositories"`
	Tasks        []string          `yaml:"tasks"`
	Lint         struct {
		Disable []string `yaml:"disable"`
	} `yaml:"lint"`
	Pipelines []pipeline `yaml:"pipelines"`
}

// pipeline is a pipeline of the configuration, with what it is run with.
type pipeline struct {
	File       string               `yaml:"file"`
	Name       string               `yaml:"name"`
	Parameters map[string]yaml.Node `yaml:"parameters"`
	Variables  map[string]string    `yaml:"variables"`
}

// params are the parameters as --param gives them: an object or a list as
// its YAML text, as written, its aliases resolved.
func (p *pipeline) params() map[string]string {
	m := map[string]string{}
	for name, value := range p.Parameters {
		n := resolved(&value)
		if n.Kind == yaml.ScalarNode {
			m[name] = n.Value
			continue
		}
		text, _ := yaml.Marshal(n)
		m[name] = string(text)
	}
	return m
}

// resolved is n with each alias in it replaced by what it names.
func resolved(n *yaml.Node) *yaml.Node {
	for n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	out := *n
	out.Anchor = ""
	out.Content = nil
	for _, c := range n.Content {
		out.Content = append(out.Content, resolved(c))
	}
	return &out
}

// UnmarshalYAML reads a pipeline as its file alone, or as a mapping.
func (p *pipeline) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		p.File = n.Value
		return nil
	}
	// Node.Decode doesn't refuse unknown keys.
	if n.Kind == yaml.MappingNode {
		for i := 0; i < len(n.Content); i += 2 {
			if key := n.Content[i]; !slices.Contains([]string{"file", "name", "parameters", "variables"}, key.Value) {
				return fmt.Errorf("line %d: unknown key %s", key.Line, key.Value)
			}
		}
	}
	type plain pipeline // without this method
	return n.Decode((*plain)(p))
}

// find returns the pipelines of the configuration whose file is file.
func (c *config) find(file string) []*pipeline {
	var found []*pipeline
	for i := range c.Pipelines {
		if samePath(c.Pipelines[i].File, file) {
			found = append(found, &c.Pipelines[i])
		}
	}
	return found
}

// samePath reports whether two paths name one file that is there.
func samePath(a, b string) bool {
	sa, err := os.Stat(a)
	if err != nil {
		return false
	}
	sb, err := os.Stat(b)
	return err == nil && os.SameFile(sa, sb)
}

// taskRef is a task as tasks names it: a name and a major version.
var taskRef = regexp.MustCompile(`^[A-Za-z0-9_.-]+@[0-9]+$`)

// unknownField is the YAML library's error for a key config doesn't have.
var unknownField = regexp.MustCompile(`field (\S+) not found in type .*`)

// findConfig reads the configuration of the options: --config, or else
// configFile in the folder of file's repository, if it is there.
func findConfig(o options, file string) (*config, error) {
	if o.config != "" {
		return loadConfig(o.config, true)
	}
	root, _, err := repository(file, o.root)
	if err != nil {
		return &config{}, nil // expandFile says why
	}
	return loadConfig(filepath.Join(root, configFile), false)
}

// loadConfig reads the configuration at path, whose folders are from its
// folder. A file that isn't there is no configuration, unless required.
func loadConfig(path string, required bool) (*config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && !required {
		return &config{}, nil
	}
	if err != nil {
		return nil, err
	}
	c, err := parseConfig(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	fromFile := func(p string) string {
		if filepath.IsAbs(p) {
			return p
		}
		abs, _ := filepath.Abs(filepath.Join(filepath.Dir(path), filepath.FromSlash(p)))
		return abs
	}
	for alias, dir := range c.Repositories {
		c.Repositories[alias] = fromFile(dir)
	}
	for i := range c.Pipelines {
		c.Pipelines[i].File = fromFile(c.Pipelines[i].File)
	}
	if err := checkNames(c.Pipelines); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// parseConfig reads the text of a configuration. A key it doesn't know is
// an error: it is likely a mistake, such as disabled for disable.
func parseConfig(data []byte) (*config, error) {
	c := &config{}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(c); errors.Is(err, io.EOF) {
		return c, nil // empty
	} else if e, ok := errors.AsType[*yaml.TypeError](err); ok {
		// The library names its Go type: "line 2: field disabled not found
		// in type main.config".
		var msgs []string
		for _, msg := range e.Errors {
			msgs = append(msgs, unknownField.ReplaceAllString(msg, "unknown key $1"))
		}
		return nil, errors.New(strings.Join(msgs, "; "))
	} else if err != nil {
		return nil, err
	}
	if (c.Org == "") != (c.Project == "") {
		return nil, errors.New("org and project go together")
	}
	if c.Org != "" && !azureHost(c.Org) {
		// The file comes with the repository, a pull request's too: the
		// token goes to Microsoft's hosts only, as the file says.
		return nil, fmt.Errorf("org: want https://dev.azure.com/name or https://name.visualstudio.com, got %s; give another with --org", c.Org)
	}
	for _, rule := range c.Lint.Disable {
		if err := checkRule(rule); err != nil {
			return nil, fmt.Errorf("lint.disable: %w", err)
		}
	}
	for _, task := range c.Tasks {
		if !taskRef.MatchString(task) {
			return nil, fmt.Errorf("tasks: want name@major, such as SonarQubePrepare@5, got %q", task)
		}
	}
	for _, p := range c.Pipelines {
		if p.File == "" {
			return nil, errors.New("pipelines: a pipeline without its file")
		}
	}
	return c, nil
}

// azureHost reports whether org is an organization of Azure DevOps Services:
// on https://dev.azure.com or https://name.visualstudio.com.
func azureHost(org string) bool {
	u, err := url.Parse(org)
	if err != nil || u.Scheme != "https" {
		return false
	}
	return azureHostname(u.Host)
}

// azureHostname reports whether host is Azure DevOps Services':
// dev.azure.com or name.visualstudio.com.
func azureHostname(host string) bool {
	host = strings.ToLower(host)
	return host == "dev.azure.com" || strings.HasSuffix(host, ".visualstudio.com")
}

// checkNames checks that a file listed twice has a name each time, and that
// no two pipelines have one name: output names a pipeline by it.
func checkNames(list []pipeline) error {
	names := map[string]bool{}
	for i, p := range list {
		if p.Name != "" {
			if names[p.Name] {
				return fmt.Errorf("pipelines: two are named %s", p.Name)
			}
			names[p.Name] = true
		}
		for _, q := range list[i+1:] {
			if strings.EqualFold(p.File, q.File) && (p.Name == "" || q.Name == "") {
				return fmt.Errorf("pipelines: %s is listed twice: give each a name", filepath.Base(p.File))
			}
		}
	}
	return nil
}

// withPipeline returns base, the options of every pipeline, for the pipeline
// file: with the parameters and variables p of the configuration gives it, if
// it is one, under those of the flags, which flags has.
func withPipeline(base, flags options, c *config, file string, p *pipeline) options {
	base.file = file
	if p != nil {
		base.name = p.Name
		base.params = merged(p.params(), flags.params)
		base.variables = merged(merged(c.Variables, p.Variables), flags.variables)
	}
	base.variables = withDefaults(base.variables)
	return base
}

// withConfig returns the options with what the configuration gives for what
// the flags don't.
func withConfig(o options, c *config) options {
	if o.org == "" && o.project == "" {
		o.org, o.project = c.Org, c.Project
	}
	o.variables = merged(c.Variables, o.variables)
	o.repos = merged(c.Repositories, o.repos)
	o.disable = append(slices.Clone(c.Lint.Disable), o.disable...)
	o.tasks = c.Tasks
	return o
}

// merged returns the values of base, with those of over in place of the ones
// whose names differ in case only.
func merged(base, over map[string]string) map[string]string {
	m := map[string]string{}
	for name, value := range base {
		set(m, name, value)
	}
	for name, value := range over {
		set(m, name, value)
	}
	return m
}

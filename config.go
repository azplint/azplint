package main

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
}

// taskRef is a task as tasks names it: a name and a major version.
var taskRef = regexp.MustCompile(`^[A-Za-z0-9_.-]+@[0-9]+$`)

// unknownField is the YAML library's error for a key config doesn't have.
var unknownField = regexp.MustCompile(`field (\S+) not found in type .*`)

// findConfig reads the configuration of the options: --config, or else
// configFile in the repository's folder, if it is there.
func findConfig(o options) (*config, error) {
	if o.config != "" {
		return loadConfig(o.config, true)
	}
	root, _, err := repository(o.file, o.root)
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
	for alias, dir := range c.Repositories {
		if !filepath.IsAbs(dir) {
			c.Repositories[alias] = filepath.Join(filepath.Dir(path), filepath.FromSlash(dir))
		}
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

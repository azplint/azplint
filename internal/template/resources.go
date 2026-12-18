package template

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// The resources of a pipeline: containers, repositories, pipelines, builds,
// packages and webhooks. Only containers and a few keys of the others can
// hold an expression (resourceExprKeys); the rest only a string literal.

// Organization is what azplint knows of the organization and the project the
// pipeline runs in. A nil list isn't known, and what it would check isn't
// checked.
type Organization struct {
	Project, ProjectID string
	// Repositories are the Azure Repos repositories, by project.
	Repositories map[string][]string
	// Pipelines are the pipelines of the project, by name.
	Pipelines []string
	// Pools are the agent pools a job can say it uses.
	Pools []string
	// ServiceConnections are the service connections the pipeline can use;
	// GitHubConnections those of them that reach GitHub.
	ServiceConnections, GitHubConnections []string
	// Environments are the environments of the project, by name, each with
	// the names of its resources.
	Environments map[string][]string
	// VariableGroups are the variable groups of the project, by name.
	VariableGroups map[string]VariableGroup
	// GitHubRepo, if set, says whether the service connection endpoint can
	// read the GitHub repository name: "" if it can, else what GitHub
	// answered ("Not Found", "Bad credentials").
	GitHubRepo func(name, endpoint string) (reported string, err error)
}

// resourceExprKeys are the keys of resources whose values can hold an
// expression. Containers can hold one anywhere.
var resourceExprKeys = map[string][]string{
	"repositories": {"ref", "endpoint"},
	"pipelines":    {"branch", "version"},
	"builds":       {"branch", "version"},
	"packages":     {"tag", "version"},
}

// checkResourceExpressions checks that a resources section has expressions
// only where they can be. The first error is the only one.
func (env *Env) checkResourceExpressions(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return env.checkNoExpressions(n)
	}
	seen := keySet{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, value := n.Content[i], n.Content[i+1]
		if hasExpression(key) {
			return env.notAllowed(key)
		}
		if !seen.add(key.Value) {
			return env.errorf(key, msgAlreadyDefined, key.Value)
		}
		allowed := resourceExprKeys[key.Value]
		switch {
		case key.Value == "containers":
		case allowed != nil && value.Kind == yaml.SequenceNode:
			for _, item := range value.Content {
				if item.Kind != yaml.MappingNode {
					if err := env.checkNoExpressions(item); err != nil {
						return err
					}
					continue
				}
				for j := 0; j+1 < len(item.Content); j += 2 {
					if hasExpression(item.Content[j]) {
						return env.notAllowed(item.Content[j])
					}
					if slices.Contains(allowed, item.Content[j].Value) {
						continue
					}
					if err := env.checkNoExpressions(item.Content[j+1]); err != nil {
						return err
					}
				}
			}
		default:
			if err := env.checkNoExpressions(value); err != nil {
				return err
			}
		}
	}
	return nil
}

// readResources reads a resources section. An empty list is no repositories;
// any other list is the old form of resources.
func (env *Env) readResources(n *yaml.Node) (*yaml.Node, error) {
	if n.Kind == yaml.SequenceNode {
		return env.readOldResources(n)
	}
	return env.readMapping(n, func(key, value *yaml.Node) (*yaml.Node, error) {
		var item func(n *yaml.Node) (*yaml.Node, error)
		switch key.Value {
		case "containers":
			item = env.readContainerResource
		case "repositories":
			item = env.readRepositoryResource
		case "pipelines":
			item = env.readPipelineResource
		case "builds":
			item = env.resourceReader("build", map[string]readValue{
				"type": nonEmptyText, "connection": nonEmptyText, "source": nonEmptyText,
				"version": anyText, "branch": anyText, "trigger": (*Env).readResourceTrigger,
			})
		case "packages":
			item = env.resourceReader("package", map[string]readValue{
				"type": nonEmptyText, "connection": nonEmptyText, "name": nonEmptyText,
				"version": anyText, "tag": anyText, "trigger": (*Env).readResourceTrigger,
			})
		case "webhooks":
			item = env.resourceReader("webhook", map[string]readValue{
				"connection": nonEmptyText, "type": nonEmptyText, "filters": (*Env).readWebhookFilters,
			})
		default:
			return nil, env.errorf(key, msgUnexpectedValue, key.Value)
		}
		return env.readList(value, item)
	})
}

// readValue reads a value with env.
type readValue = func(env *Env, n *yaml.Node) (*yaml.Node, error)

func anyText(env *Env, n *yaml.Node) (*yaml.Node, error)      { return env.readText(n, false) }
func nonEmptyText(env *Env, n *yaml.Node) (*yaml.Node, error) { return env.readText(n, true) }

// resourceReader returns the reader of a resource whose first key is kind, and
// whose other keys are those of keys.
func (env *Env) resourceReader(kind string, keys map[string]readValue) func(n *yaml.Node) (*yaml.Node, error) {
	return func(n *yaml.Node) (*yaml.Node, error) {
		return env.readFirstKey(n, map[string]readPair{kind: func(key, value *yaml.Node) (*yaml.Node, error) {
			if key.Value == kind {
				return env.readText(value, false)
			}
			read := keys[key.Value]
			if read == nil {
				return nil, env.errorf(key, msgUnexpectedValue, key.Value)
			}
			return read(env, value)
		}})
	}
}

// readOldResources reads the old form of resources: items of "repo: self",
// which the server writes as repositories, "repository: self". An empty list
// is no repositories.
func (env *Env) readOldResources(n *yaml.Node) (*yaml.Node, error) {
	repositories, err := env.readList(n, func(item *yaml.Node) (*yaml.Node, error) {
		old, err := env.readFirstKey(item, map[string]readPair{"repo": func(key, value *yaml.Node) (*yaml.Node, error) {
			switch key.Value {
			case "repo", "clean", "fetchDepth", "lfs":
				return env.readText(value, false)
			}
			return nil, env.errorf(key, msgUnexpectedValue, key.Value)
		}})
		if err != nil || old == nil {
			return nil, err
		}
		if repo := child(old, "repo"); repo.Value != "self" {
			return nil, env.errorf(child(item, "repo"), msgUnexpectedValue, repo.Value)
		}
		out := mappingNode()
		add(out, plain("repository"), child(old, "repo"))
		out.Content = append(out.Content, old.Content[2:]...)
		return out, nil
	})
	out := mappingNode()
	add(out, plain("repositories"), repositories)
	return out, err
}

// readContainerResource reads a container: what a job's container has, and
// the keys of registries. Other keys are kept as they are.
func (env *Env) readContainerResource(n *yaml.Node) (*yaml.Node, error) {
	return env.readFirstKey(n, map[string]readPair{"container": func(key, value *yaml.Node) (*yaml.Node, error) {
		switch key.Value {
		case "image", "options", "endpoint", "env", "ports", "volumes", "mapDockerSocket", "mountReadOnly":
			return env.containerProperty(key, value)
		case "container":
			return env.readText(value, false)
		case "azureSubscription", "resourceGroup", "registry", "repository", "type":
			return env.readText(value, true)
		case "localImage":
			return env.readBoolean(value)
		case "trigger":
			if value.Kind == yaml.ScalarNode {
				return env.readPipelineTrigger(value)
			}
			return env.readMapping(value, func(key, value *yaml.Node) (*yaml.Node, error) {
				switch key.Value {
				case "enabled":
					return env.readBoolean(value)
				case "tags":
					return env.readBranches(value)
				}
				return nil, env.errorf(key, msgUnexpectedValue, key.Value)
			})
		}
		return env.asIs(value), nil
	}})
}

// readRepositoryResource reads a repository. Other keys are kept as they are.
func (env *Env) readRepositoryResource(n *yaml.Node) (*yaml.Node, error) {
	return env.readFirstKey(n, map[string]readPair{"repository": func(key, value *yaml.Node) (*yaml.Node, error) {
		switch key.Value {
		case "repository", "type", "ref", "endpoint":
			return env.readText(value, false)
		case "name":
			return env.readText(value, true)
		case "checkoutOptions":
			return env.readMapping(value, func(key, value *yaml.Node) (*yaml.Node, error) {
				switch key.Value {
				case "clean", "fetchDepth", "fetchTags", "lfs", "submodules", "persistCredentials":
					return env.readText(value, false)
				}
				return nil, env.errorf(key, msgUnexpectedValue, key.Value)
			})
		case "trigger":
			return env.readTrigger(value)
		}
		return env.asIs(value), nil
	}})
}

// readPipelineResource reads a pipeline whose runs the pipeline uses.
func (env *Env) readPipelineResource(n *yaml.Node) (*yaml.Node, error) {
	return env.readFirstKey(n, map[string]readPair{"pipeline": func(key, value *yaml.Node) (*yaml.Node, error) {
		switch key.Value {
		case "pipeline", "branch", "version":
			return env.readText(value, false)
		case "source", "project":
			return env.readText(value, true)
		case "tags":
			return env.readTextList(value, false)
		case "trigger":
			return env.readPipelineTrigger(value)
		}
		return nil, env.errorf(key, msgUnexpectedValue, key.Value)
	}})
}

// readPipelineTrigger reads the trigger of a pipeline resource: true or none,
// which become "enabled: true" or "enabled: false", or a mapping.
func (env *Env) readPipelineTrigger(n *yaml.Node) (*yaml.Node, error) {
	if n.Kind == yaml.ScalarNode {
		v, err := env.readEnum(n, "true", "none")
		if err != nil {
			return nil, err
		}
		if v.Value == "none" {
			return pair("enabled", plain("false")), nil
		}
		return pair("enabled", plain("true")), nil
	}
	return env.readMapping(n, func(key, value *yaml.Node) (*yaml.Node, error) {
		switch key.Value {
		case "enabled":
			return env.readBoolean(value)
		case "branches":
			return env.readBranches(value)
		case "stages", "tags":
			return env.readTextList(value, false)
		}
		return nil, env.errorf(key, msgUnexpectedValue, key.Value)
	})
}

// readResourceTrigger reads the trigger of a build or a package: true or none.
func (env *Env) readResourceTrigger(n *yaml.Node) (*yaml.Node, error) {
	if n.Kind != yaml.ScalarNode {
		return env.readText(n, false) // which refuses it
	}
	return env.readPipelineTrigger(n)
}

// readBranches reads the branches of a pipeline's trigger: a filter, or a list
// of branches to include.
func (env *Env) readBranches(n *yaml.Node) (*yaml.Node, error) {
	if n.Kind != yaml.SequenceNode {
		return env.readFilter(n)
	}
	list, err := env.readTextList(n, false)
	return pair("include", list), err
}

// readWebhookFilters reads the filters of a webhook: a path and a value each.
func (env *Env) readWebhookFilters(n *yaml.Node) (*yaml.Node, error) {
	return env.readList(n, func(item *yaml.Node) (*yaml.Node, error) {
		return env.readMapping(item, func(key, value *yaml.Node) (*yaml.Node, error) {
			if key.Value != "path" && key.Value != "value" {
				return nil, env.errorf(key, msgUnexpectedValue, key.Value)
			}
			return env.readText(value, true)
		})
	})
}

// The checks of resources once the pipeline is expanded.

const msgNoRepository = "The repository %s in project %s could not be retrieved. Verify the name and credentials being used and permissions."

// repositoryTypes are the types a repository can have, in lower case.
var repositoryTypes = []string{"git", "github", "githubenterprise", "bitbucket"}

const msgNoVariableGroup = "Variable group  was not found or is not authorized for use. For authorization details, refer to https://aka.ms/yamlauthz."

// VariableGroup is a variable group: the values of its variables, but of the
// secret ones, which are named only.
type VariableGroup struct {
	Variables map[string]string
	Secrets   []string
}

// variableGroup returns the group name, in any case, if the organization has
// it.
func (org *Organization) variableGroup(name string) (VariableGroup, bool) {
	if org != nil {
		for known, group := range org.VariableGroups {
			if strings.EqualFold(known, name) {
				return group, true
			}
		}
	}
	return VariableGroup{}, false
}

// checkVariableGroups checks the groups of the pipeline's variables, those at
// the root only. The server's error has no name in it.
func (env *Env) checkVariableGroups(variables *yaml.Node) error {
	if env.Organization == nil || env.Organization.VariableGroups == nil {
		return nil
	}
	for _, item := range items(variables) {
		if group := child(item, "group"); group != nil {
			if _, ok := env.Organization.variableGroup(group.Value); !ok {
				return serverErrorf(msgLoading + msgNoVariableGroup)
			}
		}
	}
	return nil
}

// containsFold reports whether list has s, ignoring case.
func containsFold(list []string, s string) bool {
	return slices.ContainsFunc(list, func(x string) bool { return strings.EqualFold(x, s) })
}

// checkRepositories checks the repositories of resources, in order. The first
// error is the only one.
func (env *Env) checkRepositories(res *yaml.Node) error {
	org := env.Organization
	// A GitHub repository with a ref is asked about once the others have
	// passed; one without a ref in its turn.
	var later [][2]string // name, endpoint
	askGitHub := func(name, endpoint string) error {
		if org == nil || org.GitHubRepo == nil {
			return nil
		}
		reported, err := org.GitHubRepo(name, endpoint)
		if err != nil || reported == "" {
			return err
		}
		return serverErrorf(msgNoRepository+" GitHub reported the error, \"%s\"", name, org.projectRef(), reported)
	}
	for _, r := range items(child(res, "repositories")) {
		alias := childFold(r, "repository")
		if alias == nil || alias.Value == "" || alias.Tag == "!!null" {
			return serverErrorf("The repository must specify an alias")
		}
		if strings.EqualFold(alias.Value, "self") {
			continue
		}
		// An endpoint is looked up before the type and the name are read.
		endpoint := childFold(r, "endpoint")
		if endpoint != nil && org != nil && org.ServiceConnections != nil && !containsFold(org.ServiceConnections, endpoint.Value) {
			id := cmp.Or(endpoint.Value, "00000000-0000-0000-0000-000000000000")
			return serverErrorf("Repository %s references endpoint %s which does not exist or is not authorized for use", alias.Value, id)
		}
		typ := childFold(r, "type")
		if typ == nil {
			return serverErrorf("Value cannot be null.\nParameter name: key")
		}
		kind := strings.ToLower(typ.Value)
		if !slices.Contains(repositoryTypes, kind) {
			return serverErrorf("Repository type %s is not supported", typ.Value)
		}
		name := childFold(r, "name")
		switch {
		case name == nil && kind == "git":
			return serverErrorf("Value cannot be null.\nParameter name: repositoryName")
		case name == nil:
			return serverErrorf("The repository name must be specified.")
		case endpoint == nil && kind != "git":
			return serverErrorf("Repository %s requires an endpoint\nParameter name: endpoint", alias.Value)
		case endpoint != nil && org != nil && org.ServiceConnections != nil && (kind != "github" || !containsFold(org.GitHubConnections, endpoint.Value)):
			// The server checks the connection's type and what it holds.
			return notImplemented("a repository of a service connection azplint doesn't know")
		case endpoint != nil && kind == "github" && childFold(r, "ref") == nil:
			if err := askGitHub(name.Value, endpoint.Value); err != nil {
				return err
			}
		case endpoint != nil && kind == "github":
			later = append(later, [2]string{name.Value, endpoint.Value})
		case endpoint != nil: // in another organization
		default:
			if err := env.checkAzureRepo(name.Value); err != nil {
				return err
			}
		}
	}
	for _, g := range later {
		if err := askGitHub(g[0], g[1]); err != nil {
			return err
		}
	}
	return nil
}

// projectRef names the project in messages: by its id if it is known.
func (org *Organization) projectRef() string { return cmp.Or(org.ProjectID, org.Project) }

// checkAzureRepo checks that a repository of Azure Repos, repository or
// project/repository, exists.
func (env *Env) checkAzureRepo(name string) error {
	org := env.Organization
	if org == nil || org.Repositories == nil {
		return nil
	}
	project, repo, inOther := strings.Cut(name, "/")
	inProject := org.projectRef()
	if inOther {
		inProject = project
	} else {
		project, repo = org.Project, name
	}
	for p, repos := range org.Repositories {
		if !strings.EqualFold(p, project) {
			continue
		}
		if containsFold(repos, repo) {
			return nil
		}
		return serverErrorf(msgNoRepository, repo, inProject)
	}
	if inOther {
		return serverErrorf("TF200016: The following project does not exist: %s. Verify that the name of the project is correct and that the project exists on the specified Azure DevOps Server.", project)
	}
	return serverErrorf(msgNoRepository, repo, inProject)
}

// checkContainerResources checks the containers, in order: one of type acr
// (any case), which the server writes AzureContainerRepository, needs its
// registry; any other an image. The first error is the only one.
func checkContainerResources(res *yaml.Node) error {
	for _, c := range items(child(res, "containers")) {
		alias := text(c, "container")
		if typ := child(c, "type"); typ != nil && (strings.EqualFold(typ.Value, "acr") || typ.Value == "AzureContainerRepository") {
			typ.Value, typ.Style = "AzureContainerRepository", 0
			for _, key := range []string{"azureSubscription", "resourceGroup", "registry", "repository"} {
				if child(c, key) == nil {
					return serverErrorf(msgLoading+"'%s' key is not defined for ACR container resource: %s", key, alias)
				}
			}
			continue
		}
		if image := child(c, "image"); image == nil || image.Kind == yaml.ScalarNode && image.Value == "" {
			return serverErrorf(msgLoading+"'image' key is not defined for Docker hub container resource: %s", alias)
		}
	}
	return nil
}

// errEmptyValue is the error of an empty value the server finds while it
// builds the pipeline. It ends the list.
func errEmptyValue(what string) error {
	return &endError{fmt.Sprintf("Error while reading '%s'. Unexpected value ''", what)}
}

// checkPackageResources checks that no package has an empty tag or version.
func checkPackageResources(res *yaml.Node) error {
	for _, p := range items(child(res, "packages")) {
		for _, k := range [][2]string{{"tag", "tag"}, {"version", "package version"}} {
			if v := child(p, k[0]); v != nil && v.Kind == yaml.ScalarNode && v.Value == "" {
				return errEmptyValue(k[1])
			}
		}
	}
	return nil
}

// artifactKind is what the server checks of builds, packages and webhooks.
type artifactKind struct {
	key       string   // the first key
	aliasName string   // in the error for an empty alias
	types     []string // the types the server knows, in lower case
	noType    string   // the error for no type; "" if it can be left out
	noConn    string   // the error for no connection
	required  string   // a key needed once the connection is found
	noReq     string   // the error for no such key
	html      bool     // the server escapes the apostrophe in the error of a connection
}

var artifactKinds = map[string]artifactKind{
	"builds": {key: "build", aliasName: "build resource ref name", types: []string{"jenkins"},
		noType: "Build Resource type input is required.", noConn: "Build resource connection input is required",
		required: "source", noReq: "Build resource source input is required"},
	"packages": {key: "package", aliasName: "package resource name", types: []string{"npm", "nuget"},
		noType: "Package Type input is required", noConn: "Package resource connection input is required",
		required: "name", noReq: "Package Name input is required"},
	"webhooks": {key: "webhook", aliasName: "webhook resource ref name",
		noConn: "Build resource connection input is required", html: true},
}

// checkOtherResources checks pipelines, builds, packages and webhooks, in the
// order of the file, then that repositories and the root don't both have a
// trigger. An empty alias ends the list.
func (env *Env) checkOtherResources(res, root *yaml.Node) errList {
	var errs errList
	for i := 0; res != nil && i+1 < len(res.Content); i += 2 {
		kind := res.Content[i].Value
		for _, item := range res.Content[i+1].Content {
			var err error
			switch kind {
			case "pipelines":
				err = env.checkPipelineResource(item)
			case "builds", "packages", "webhooks":
				err = env.checkArtifact(item, artifactKinds[kind])
			}
			errs.add(err)
			if ends(err) {
				return errs
			}
		}
	}
	if child(root, "trigger") == nil {
		return errs
	}
	for _, r := range items(child(res, "repositories")) {
		if !strings.EqualFold(text(r, "repository"), "self") && child(r, "trigger") != nil {
			errs.add(&endError{"CI triggers for 'self' repository can be defined either at the root level or in the resources section of the YAML file, but not both."})
			break
		}
	}
	return errs
}

// checkPipelineResource checks that a pipeline resource names a pipeline of
// the project.
func (env *Env) checkPipelineResource(p *yaml.Node) error {
	alias := child(p, "pipeline")
	if alias.Value == "" {
		return errEmptyValue("pipeline resource name")
	}
	source := child(p, "source")
	if source == nil {
		return env.errorf(alias, "Pipeline Source input is required")
	}
	org := env.Organization
	if org == nil || org.Pipelines == nil {
		return nil
	}
	project := child(p, "project")
	otherProject := project != nil && org.Project != "" && !strings.EqualFold(project.Value, org.Project)
	name := strings.TrimPrefix(source.Value, `\`)
	// A pipeline in a folder, or in another project azplint knows of, or
	// in a project it can't tell: without the token's scopes for them, the
	// project's name and the other projects aren't known.
	if strings.Contains(name, `\`) || otherProject && org.Repositories[project.Value] != nil ||
		project != nil && org.Project == "" || otherProject && org.Repositories == nil {
		return notImplemented("a pipeline resource in a folder or another project")
	}
	if otherProject || !containsFold(org.Pipelines, name) {
		return env.errorf(alias, "Pipeline Resource %s Input Must be Valid.", alias.Value)
	}
	return nil
}

// checkArtifact checks a build, package or webhook: its type, its service
// connection, then what the connection needs. With a connection that exists
// the server then asks the service it reaches, which azplint can't.
func (env *Env) checkArtifact(n *yaml.Node, k artifactKind) error {
	alias := child(n, k.key)
	if alias.Value == "" {
		return errEmptyValue(k.aliasName)
	}
	typ := child(n, "type")
	if typ == nil && k.noType != "" {
		return env.errorf(alias, "%s", k.noType)
	}
	if typ != nil && !slices.Contains(k.types, strings.ToLower(typ.Value)) {
		return serverErrorf("No artifact type found corresponding to ID %s. Make sure that the artifact type extension is available and try again.", typ.Value)
	}
	conn := child(n, "connection")
	if conn == nil {
		return env.errorf(alias, "%s", k.noConn)
	}
	org := env.Organization
	if org == nil || org.ServiceConnections == nil {
		return notImplemented("resources that use a service connection") // the server asks the service
	}
	if !containsFold(org.ServiceConnections, conn.Value) {
		msg := fmt.Sprintf("Cannot find a valid service connection for %s. Either the service conneciton don't exist or its not authorized.", conn.Value)
		if k.html {
			msg = strings.ReplaceAll(msg, "'", "&apos;")
		}
		return env.errorf(alias, "%s", msg)
	}
	if k.required != "" && child(n, k.required) == nil {
		return env.errorf(alias, "%s", k.noReq)
	}
	return notImplemented("resources that use a service connection") // the server asks the service
}

// resourceAliases returns the aliases of resources, by kind.
func resourceAliases(res *yaml.Node) map[string][]string {
	out := map[string][]string{}
	first := map[string]string{"repositories": "repository", "builds": "build", "packages": "package"}
	for kind, key := range first {
		for _, item := range items(child(res, kind)) {
			if a := child(item, key); a != nil {
				out[kind] = append(out[kind], a.Value)
			}
		}
	}
	return out
}

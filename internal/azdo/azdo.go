// Package azdo asks an Azure DevOps organization what azplint checks a pipeline
// against: its tasks, and what its project has.
//
// The token goes to the organization's host only, over https.
package azdo

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/azplint/azplint/internal/tasks"
	"github.com/azplint/azplint/internal/template"
)

// Client asks an organization, as a person with Token, a personal access token.
type Client struct {
	org     string // https://dev.azure.com/name, without a slash at the end
	project string
	token   string
	http    *http.Client
}

// New returns a client of the organization at org, such as
// https://dev.azure.com/name, and its project, which may be "" for Tasks
// only. org must be https, but on this computer.
func New(org, project, token string) (*Client, error) {
	u, err := url.Parse(org)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("%q isn't the address of an organization, such as https://dev.azure.com/name", org)
	}
	if u.Scheme != "https" && !isLoopback(u.Hostname()) {
		return nil, fmt.Errorf("%s: the token goes over https only", org)
	}
	if token == "" {
		return nil, errors.New("no token: set AZURE_DEVOPS_TOKEN")
	}
	return &Client{
		org:     strings.TrimSuffix(org, "/"),
		project: project,
		token:   token,
		http: &http.Client{
			Timeout: time.Minute,
			// A redirect is to a page to sign in: the token is wrong.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func isLoopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// Tasks returns the versions of the organization's tasks, with those of the
// extensions installed but with extensions false.
func (c *Client) Tasks(extensions bool) ([]tasks.Version, error) {
	body, _, err := c.request("/_apis/distributedtask/tasks", "")
	if err != nil {
		return nil, err
	}
	defer body.Close()
	return tasks.FromServer(body, extensions)
}

// Organization returns what the project has that the server checks a pipeline
// against.
func (c *Client) Organization() (*template.Organization, error) {
	project := "/" + url.PathEscape(c.project)
	var p struct{ ID, Name string }
	if err := c.getJSON("/_apis/projects"+project, "", &p); err != nil {
		return nil, err
	}
	org := &template.Organization{
		Project:      p.Name, // the name as the project has it
		ProjectID:    p.ID,
		Repositories: map[string][]string{},
		Environments: map[string][]string{},
	}

	repos, err := getAll[struct {
		Name    string
		Project struct{ Name string }
	}](c, "/_apis/git/repositories", "")
	if err != nil {
		return nil, err
	}
	for _, r := range repos {
		org.Repositories[r.Project.Name] = append(org.Repositories[r.Project.Name], r.Name)
	}

	pipelines, err := getAll[struct{ Name, Folder string }](c, project+"/_apis/pipelines", "")
	if err != nil {
		return nil, err
	}
	for _, p := range pipelines {
		folder := strings.Trim(p.Folder, `\`)
		if folder != "" {
			p.Name = folder + `\` + p.Name
		}
		org.Pipelines = append(org.Pipelines, p.Name)
	}

	connections, err := getAll[struct{ Name, Type string }](c, project+"/_apis/serviceendpoint/endpoints", "")
	if err != nil {
		return nil, err
	}
	for _, conn := range connections {
		org.ServiceConnections = append(org.ServiceConnections, conn.Name)
		if strings.EqualFold(conn.Type, "github") {
			org.GitHubConnections = append(org.GitHubConnections, conn.Name)
		}
	}

	queues, err := getAll[struct{ Name string }](c, project+"/_apis/distributedtask/queues", "")
	if err != nil {
		return nil, err
	}
	for _, q := range queues {
		org.Pools = append(org.Pools, q.Name)
	}

	environments, err := getAll[struct {
		ID   int
		Name string
	}](c, project+"/_apis/distributedtask/environments", "")
	if err != nil {
		return nil, err
	}
	for _, e := range environments {
		var withResources struct{ Resources []struct{ Name string } }
		path := fmt.Sprintf("%s/_apis/distributedtask/environments/%d", project, e.ID)
		if err := c.getJSON(path, "expands=resourceReferences", &withResources); err != nil {
			return nil, err
		}
		names := []string{}
		for _, r := range withResources.Resources {
			names = append(names, r.Name)
		}
		org.Environments[e.Name] = names
	}

	groups, err := getAll[struct {
		Name      string
		Variables map[string]struct {
			Value    string
			IsSecret bool
		}
	}](c, project+"/_apis/distributedtask/variablegroups", "")
	if err != nil {
		return nil, err
	}
	org.VariableGroups = map[string]template.VariableGroup{}
	for _, g := range groups {
		group := template.VariableGroup{Variables: map[string]string{}}
		for name, v := range g.Variables {
			if v.IsSecret {
				group.Secrets = append(group.Secrets, name)
			} else {
				group.Variables[name] = v.Value
			}
		}
		org.VariableGroups[g.Name] = group
	}
	return org, nil
}

// CollectionID returns the id of the organization, System.CollectionId.
func (c *Client) CollectionID() (string, error) {
	var data struct{ InstanceID string }
	err := c.getJSON("/_apis/connectionData", "api-version=7.1-preview", &data) // only in preview
	return data.InstanceID, err
}

// GitRepository is a repository of Azure Repos, as Build.Repository.Id,
// .Name and .Uri name it.
type GitRepository struct{ ID, Name, WebURL string }

// Repository returns a repository of the project, by its name in any case.
func (c *Client) Repository(name string) (GitRepository, error) {
	var r GitRepository
	err := c.getJSON("/"+url.PathEscape(c.project)+"/_apis/git/repositories/"+url.PathEscape(name), "", &r)
	return r, err
}

// Definition is a pipeline of the project, with what the variables of its runs
// give.
type Definition struct {
	ID       int
	Name     string
	Path     string // its folder, \ at the top
	Revision int    // how many times it was saved
	Process  struct{ YamlFilename string }
}

// Definitions returns the pipelines of the project whose files are in the
// project's repository with id.
func (c *Client) Definitions(repositoryID string) ([]Definition, error) {
	return getAll[Definition](c, "/"+url.PathEscape(c.project)+"/_apis/build/definitions",
		"repositoryId="+url.QueryEscape(repositoryID)+"&repositoryType=TfsGit&includeAllProperties=true")
}

// getAll gets the items of a list the server may give in parts, each with a
// token for the next. It is a function, not a method: a method can't have a
// type parameter.
func getAll[T any](c *Client, path, query string) ([]T, error) {
	var all []T
	next := ""
	for {
		q := query
		if next != "" {
			if q != "" {
				q += "&"
			}
			q += "continuationToken=" + url.QueryEscape(next)
		}
		body, header, err := c.request(path, q)
		if err != nil {
			return nil, err
		}
		var page struct{ Value []T }
		err = json.NewDecoder(body).Decode(&page)
		body.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		all = append(all, page.Value...)
		if next = header.Get("x-ms-continuationtoken"); next == "" {
			return all, nil
		}
	}
}

// getJSON gets path with the query and decodes the answer into v.
func (c *Client) getJSON(path, query string, v any) error {
	body, _, err := c.request(path, query)
	if err != nil {
		return err
	}
	defer body.Close()
	if err := json.NewDecoder(body).Decode(v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// request gets path of the organization, with the query added to the version of
// the API.
func (c *Client) request(path, query string) (io.ReadCloser, http.Header, error) {
	address := c.org + path + "?api-version=7.1"
	switch {
	case strings.HasPrefix(query, "api-version="): // another version
		address = c.org + path + "?" + query
	case query != "":
		address += "&" + query
	}
	req, err := http.NewRequest(http.MethodGet, address, nil)
	if err != nil {
		return nil, nil, err
	}
	req.SetBasicAuth("", c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		// 203 and 302 are a page to sign in.
		return nil, nil, fmt.Errorf("%s: the server answered %s: is the token valid, with the scopes it needs?", path, resp.Status)
	}
	return resp.Body, resp.Header, nil
}

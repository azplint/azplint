// Package azdo asks an Azure DevOps organization what azplint checks a pipeline
// against: its tasks, and what its project has.
//
// The token goes to the organization's host only, over https. The answers may
// be kept in a cache, for a client that asks nothing.
package azdo

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/azplint/azplint/internal/cache"
	"github.com/azplint/azplint/internal/tasks"
	"github.com/azplint/azplint/internal/template"
)

// Client asks an organization, as a person with a personal access token.
type Client struct {
	org     string // https://dev.azure.com/name, without a slash at the end
	project string
	token   string
	http    *http.Client // nil if offline

	// Cache, if set, is the directory the answers are kept in.
	Cache string
	// Fetched is when the oldest answer an offline client gave was had.
	Fetched time.Time
}

// New returns a client of the organization at org, such as
// https://dev.azure.com/name, and its project, which may be "" for Tasks
// only. org must be https, but on this computer.
func New(org, project, token string) (*Client, error) {
	u, err := orgURL(org)
	if err != nil {
		return nil, err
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

// Offline returns a client that asks nothing: it gives the answers that a
// client of New kept in its Cache, the same as this one's.
func Offline(org, project string) (*Client, error) {
	if _, err := orgURL(org); err != nil {
		return nil, err
	}
	return &Client{org: strings.TrimSuffix(org, "/"), project: project}, nil
}

func orgURL(org string) (*url.URL, error) {
	u, err := url.Parse(org)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("%q isn't the address of an organization, such as https://dev.azure.com/name", org)
	}
	return u, nil
}

func isLoopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// Tasks returns the versions of the organization's tasks, with those of the
// extensions installed but with extensions false.
func (c *Client) Tasks(extensions bool) ([]tasks.Version, error) {
	a, err := c.request("/_apis/distributedtask/tasks", "")
	if err != nil {
		return nil, needsPools(err)
	}
	return tasks.FromServer(strings.NewReader(a.Body), extensions)
}

// needsPools says what a token with no scope for the tasks and the agent
// pools needs: the Agent Pools scope, which azplint can't do without.
func needsPools(err error) error {
	if errors.Is(err, ErrNoScope) {
		return fmt.Errorf("the token needs the Agent Pools scope: %w", err)
	}
	return err
}

// ErrNoScope is the error of a request the token has no scope for: the server
// answers 401, with nothing in it (probed 2026-12-18). A token that isn't
// valid gets a page to sign in.
var ErrNoScope = errors.New("the token has no scope for it")

// Organization returns what the project has that the server checks a pipeline
// against. An empty list stays nil, unchecked: the server may leave out what
// the user can't see. What the token has no scope for stays unknown too, and
// unchecked says what it is, one line for each scope. The organization's
// agent pools aren't such: the token must have their scope (Agent Pools), as
// for Tasks.
func (c *Client) Organization() (org *template.Organization, unchecked []string, err error) {
	// noScope reports whether e is the token having no scope, which
	// unchecked then says.
	noScope := func(e error, scope, what string) bool {
		if !errors.Is(e, ErrNoScope) {
			return false
		}
		unchecked = append(unchecked, "the token has no "+scope+" scope: "+what)
		return true
	}
	project := "/" + url.PathEscape(c.project)
	org = &template.Organization{}
	var p struct{ ID, Name string }
	err = c.getJSON("/_apis/projects"+project, "", &p)
	switch {
	case noScope(err, "Project and Team", "the project's name and id aren't known"):
	case err != nil:
		return nil, nil, err
	default:
		org.Project, org.ProjectID = p.Name, p.ID // the name as the project has it
	}

	repos, err := getAll[struct {
		Name    string
		Project struct{ Name string }
	}](c, "/_apis/git/repositories", "")
	switch {
	case noScope(err, "Code", "the Azure Repos repositories of resources aren't checked, and templates can't be fetched from them"):
	case err != nil:
		return nil, nil, err
	default:
		org.Repositories = map[string][]string{}
		for _, r := range repos {
			org.Repositories[r.Project.Name] = append(org.Repositories[r.Project.Name], r.Name)
		}
	}

	pipelines, err := getAll[struct{ Name, Folder string }](c, project+"/_apis/pipelines", "")
	switch {
	case noScope(err, "Build", "pipeline resources aren't checked"):
	case err != nil:
		return nil, nil, err
	default:
		for _, p := range pipelines {
			folder := strings.Trim(p.Folder, `\`)
			if folder != "" {
				p.Name = folder + `\` + p.Name
			}
			org.Pipelines = append(org.Pipelines, p.Name)
		}
	}

	connections, err := getAll[struct{ Name, Type string }](c, project+"/_apis/serviceendpoint/endpoints", "")
	switch {
	case noScope(err, "Service Connections", "service connections aren't checked"):
	case err != nil:
		return nil, nil, err
	default:
		for _, conn := range connections {
			org.ServiceConnections = append(org.ServiceConnections, conn.Name)
			if strings.EqualFold(conn.Type, "github") {
				org.GitHubConnections = append(org.GitHubConnections, conn.Name)
			}
		}
	}

	queues, err := getAll[struct{ Name string }](c, project+"/_apis/distributedtask/queues", "")
	if err != nil {
		return nil, nil, needsPools(err)
	}
	for _, q := range queues {
		org.Pools = append(org.Pools, q.Name)
	}

	environments, err := c.environments(project)
	switch {
	case noScope(err, "Environment", "environments aren't checked"):
	case err != nil:
		return nil, nil, err
	default:
		org.Environments = environments
	}

	groups, err := getAll[struct {
		Name      string
		Variables map[string]struct {
			Value    string
			IsSecret bool
		}
	}](c, project+"/_apis/distributedtask/variablegroups", "")
	switch {
	case noScope(err, "Variable Groups", "variable groups aren't checked, and their values aren't known"):
	case err != nil:
		return nil, nil, err
	default:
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
	}
	return org, unchecked, nil
}

// environments returns the environments of the project, by name, each with
// the names of its resources.
func (c *Client) environments(project string) (map[string][]string, error) {
	environments, err := getAll[struct {
		ID   int
		Name string
	}](c, project+"/_apis/distributedtask/environments", "")
	if err != nil {
		return nil, err
	}
	all := map[string][]string{}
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
		all[e.Name] = names
	}
	return all, nil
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
		a, err := c.request(path, q)
		if err != nil {
			return nil, err
		}
		var page struct{ Value []T }
		if err := json.Unmarshal([]byte(a.Body), &page); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		all = append(all, page.Value...)
		if next = a.Next; next == "" {
			return all, nil
		}
	}
}

// getJSON gets path with the query and decodes the answer into v.
func (c *Client) getJSON(path, query string, v any) error {
	a, err := c.request(path, query)
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(a.Body), v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// request gets path of the organization, with the query added to the version of
// the API. Offline, the answer is the one kept in the cache.
func (c *Client) request(path, query string) (answer, error) {
	address := c.org + path + "?api-version=7.1"
	switch {
	case strings.HasPrefix(query, "api-version="): // another version
		address = c.org + path + "?" + query
	case query != "":
		address += "&" + query
	}
	if c.http == nil {
		return c.fromCache(path, address)
	}
	req, err := http.NewRequest(http.MethodGet, address, nil)
	if err != nil {
		return answer{}, err
	}
	req.SetBasicAuth("", c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return answer{}, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1000))
		if msg := strings.TrimSpace(string(body)); msg != "" {
			// Such as a token that has expired: not a scope.
			return answer{}, fmt.Errorf("%s: the server answered %s: %s", path, resp.Status, msg)
		}
		// Kept too, so that offline the same is unchecked.
		c.keep(address, answer{NoScope: true, Time: time.Now().UTC()})
		return answer{}, fmt.Errorf("%s: %w", path, ErrNoScope)
	case http.StatusFound, http.StatusNonAuthoritativeInfo:
		return answer{}, fmt.Errorf("%s: the server answered %s, a page to sign in: the token isn't valid", path, resp.Status)
	default:
		return answer{}, fmt.Errorf("%s: the server answered %s", path, resp.Status)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return answer{}, fmt.Errorf("%s: %w", path, err)
	}
	a := answer{Body: string(body), Next: resp.Header.Get("x-ms-continuationtoken"), Time: time.Now().UTC()}
	c.keep(address, a)
	return a, nil
}

// keep keeps the answer for address in the cache, if there is one.
func (c *Client) keep(address string, a answer) {
	if c.Cache == "" {
		return
	}
	if data, err := json.Marshal(a); err == nil {
		_ = cache.Write(c.cacheFile(address), data) // failing costs offline only
	}
}

// answer is an answer of the server, as the cache keeps it.
type answer struct {
	Body string    `json:"body"`
	Next string    `json:"next,omitempty"` // the token for the next part of a list
	Time time.Time `json:"time"`
	// NoScope: the server answered that the token has no scope for it.
	NoScope bool `json:"noScope,omitempty"`
}

// cacheFile is where the cache keeps the answer for address. The address has
// no token in it.
func (c *Client) cacheFile(address string) string {
	sum := sha256.Sum256([]byte(address))
	return filepath.Join(c.Cache, hex.EncodeToString(sum[:])+".json")
}

// fromCache gives the answer kept for address.
func (c *Client) fromCache(path, address string) (answer, error) {
	var a answer
	data, err := os.ReadFile(c.cacheFile(address))
	if err != nil {
		return a, fmt.Errorf("%s was never fetched: run once without --offline", path)
	}
	if err := json.Unmarshal(data, &a); err != nil {
		return a, fmt.Errorf("%s in the cache: %w", path, err)
	}
	if c.Fetched.IsZero() || a.Time.Before(c.Fetched) {
		c.Fetched = a.Time
	}
	if a.NoScope {
		return answer{}, fmt.Errorf("%s: %w", path, ErrNoScope)
	}
	return a, nil
}

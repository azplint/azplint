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
	"io/fs"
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

	validToken *bool // known once tokenValid asked

	// Cache, if set, is the directory the answers are kept in.
	Cache string
	// NoCache: every answer is asked for. Otherwise the task list is taken
	// from the cache while a day old at most, and any answer when the
	// organization can't be asked: no network, or a token it doesn't take.
	NoCache bool
	// Unreachable is why the organization couldn't be asked, when answers
	// came from the cache instead.
	Unreachable error
	// Fetched is when the oldest answer taken from the cache for want of
	// the organization was had.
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

// Offline returns a client that asks nothing, for want of a token: it gives
// the answers that a client of New kept in its Cache, the same as this one's.
func Offline(org, project string) (*Client, error) {
	if _, err := orgURL(org); err != nil {
		return nil, err
	}
	return &Client{org: strings.TrimSuffix(org, "/"), project: project, Unreachable: errors.New("AZURE_DEVOPS_TOKEN isn't set")}, nil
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
// extensions installed but with extensions false. A list the cache kept for
// less than age is taken as it is (kept); with age 0 it is asked for.
func (c *Client) Tasks(extensions bool, age time.Duration) ([]tasks.Version, bool, error) {
	const path = "/_apis/distributedtask/tasks"
	a, kept := c.recent(path, age)
	if !kept {
		var err error
		if a, err = c.request(path, ""); err != nil {
			return nil, false, needsPools(err)
		}
	}
	list, err := tasks.FromServer(strings.NewReader(a.Body), extensions)
	return list, kept, err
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
	asked := c.Unreachable == nil
	all := map[string][]string{}
	for _, e := range environments {
		var withResources struct{ Resources []struct{ Name string } }
		path := fmt.Sprintf("%s/_apis/distributedtask/environments/%d", project, e.ID)
		err := c.getJSON(path, "expands=resourceReferences", &withResources)
		if asked && c.Unreachable != nil { // the list too is the cache's
			return c.environments(project)
		}
		if err != nil {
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

// YAMLSchema returns the JSON schema of pipelines that the organization
// serves.
func (c *Client) YAMLSchema() ([]byte, error) {
	a, err := c.request("/_apis/distributedtask/yamlschema", "")
	return []byte(a.Body), err
}

// connectionData answers every valid token, whatever its scopes, so an empty
// 401 there means the token isn't valid (probed 2026-12-20).
const connectionData = "/_apis/connectionData"

// CollectionID returns the id of the organization, System.CollectionId.
func (c *Client) CollectionID() (string, error) {
	var data struct{ InstanceID string }
	err := c.getJSON(connectionData, "api-version=7.1-preview", &data) // only in preview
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
	var fresh []answer // kept when the list is whole: the cache's parts go together
	next := ""
	for {
		q := query
		if next != "" {
			if q != "" {
				q += "&"
			}
			q += "continuationToken=" + url.QueryEscape(next)
		}
		a, err := c.answer(path, q)
		if len(fresh) > 0 && c.Unreachable != nil { // the whole list is the cache's
			all, fresh, next = nil, nil, ""
			continue
		}
		if err != nil {
			return nil, err
		}
		if a.live() {
			fresh = append(fresh, a)
		}
		var page struct{ Value []T }
		if err := json.Unmarshal([]byte(a.Body), &page); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		all = append(all, page.Value...)
		if next = a.Next; next == "" {
			for _, a := range fresh {
				c.keep(a.address, a)
			}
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

// address is the address of path, with the query added to the version of the
// API.
func (c *Client) address(path, query string) string {
	address := c.org + path + "?api-version=7.1"
	switch {
	case strings.HasPrefix(query, "api-version="): // another version
		address = c.org + path + "?" + query
	case query != "":
		address += "&" + query
	}
	return address
}

// request gets path of the organization with the query, and keeps the answer
// in the cache.
func (c *Client) request(path, query string) (answer, error) {
	a, err := c.answer(path, query)
	if a.live() {
		c.keep(a.address, a)
	}
	return a, err
}

// answer gets path of the organization with the query. Offline, or when the
// organization can't be asked, the answer is the one kept in the cache.
func (c *Client) answer(path, query string) (answer, error) {
	address := c.address(path, query)
	if c.Unreachable != nil {
		return c.fromCache(path, address) // once it failed, it isn't asked again
	}
	a, err := c.ask(path, address)
	if e, ok := errors.AsType[*cannotAsk](err); ok && !c.NoCache {
		c.Unreachable = e.err
		return c.fromCache(path, address)
	}
	return a, err
}

// cannotAsk is a failure to ask the organization at all, as opposed to an
// answer: no network, a proxy or the service down, or a token it doesn't
// take.
type cannotAsk struct{ err error }

func (e *cannotAsk) Error() string { return e.err.Error() }
func (e *cannotAsk) Unwrap() error { return e.err }

// ask asks the organization for address.
func (c *Client) ask(path, address string) (answer, error) {
	req, err := http.NewRequest(http.MethodGet, address, nil)
	if err != nil {
		return answer{}, err
	}
	req.SetBasicAuth("", c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return answer{}, &cannotAsk{err}
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1000))
		if msg := strings.TrimSpace(string(body)); msg != "" { // such as of a token that has expired
			// The body is a page; the header has its message.
			if header, err := url.PathUnescape(resp.Header.Get("X-TFS-ServiceError")); err == nil && header != "" {
				msg = header
			}
			return answer{}, &cannotAsk{fmt.Errorf("%s: the server answered %s: %s", path, resp.Status, msg)}
		}
		valid, err := c.tokenValid(path)
		if err != nil {
			return answer{}, err
		}
		if !valid {
			return answer{}, &cannotAsk{fmt.Errorf("%s: the server answered %s: %w", path, resp.Status, errTokenNotValid)}
		}
		// Kept too, so that from the cache the same is unchecked.
		c.keep(address, answer{NoScope: true, Time: time.Now().UTC()})
		return answer{}, fmt.Errorf("%s: %w", path, ErrNoScope)
	case http.StatusFound, http.StatusNonAuthoritativeInfo:
		return answer{}, &cannotAsk{fmt.Errorf("%s: the server answered %s, a page to sign in: %w", path, resp.Status, errTokenNotValid)}
	default:
		if resp.StatusCode == http.StatusProxyAuthRequired || resp.StatusCode >= 500 {
			return answer{}, &cannotAsk{fmt.Errorf("%s: the server answered %s", path, resp.Status)}
		}
		return answer{}, fmt.Errorf("%s: the server answered %s", path, resp.Status)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return answer{}, &cannotAsk{fmt.Errorf("%s: %w", path, err)}
	}
	return answer{Body: string(body), Next: resp.Header.Get("x-ms-continuationtoken"), Time: time.Now().UTC(), address: address}, nil
}

var errTokenNotValid = errors.New("the token isn't valid")

// tokenValid reports whether the token is valid, after an empty 401 for path:
// such a 401 is also what a valid token without the scope for path gets.
// connectionData is asked once; the error is a failure to ask it.
func (c *Client) tokenValid(path string) (bool, error) {
	if path == connectionData {
		return false, nil
	}
	if c.validToken == nil {
		_, err := c.ask(connectionData, c.address(connectionData, "api-version=7.1-preview"))
		if err != nil && !errors.Is(err, errTokenNotValid) {
			return false, err
		}
		valid := err == nil
		c.validToken = &valid
	}
	return *c.validToken, nil
}

// keep keeps the answer for address in the cache, if there is one.
func (c *Client) keep(address string, a answer) {
	if c.Cache == "" {
		return
	}
	if data, err := json.Marshal(a); err == nil {
		_ = cache.Write(c.cacheFile(address), data) // failing costs a fallback only
	}
}

// answer is an answer of the server, as the cache keeps it.
type answer struct {
	Body string    `json:"body"`
	Next string    `json:"next,omitempty"` // the token for the next part of a list
	Time time.Time `json:"time"`
	// NoScope: the server answered that the token has no scope for it.
	NoScope bool `json:"noScope,omitempty"`

	address string // where it was asked for, if it was: not kept
}

// live reports whether the organization gave the answer in this run.
func (a answer) live() bool { return a.address != "" }

// cacheFile is where the cache keeps the answer for address. The address has
// no token in it.
func (c *Client) cacheFile(address string) string {
	sum := sha256.Sum256([]byte(address))
	return filepath.Join(c.Cache, hex.EncodeToString(sum[:])+".json")
}

// recent gives the answer kept for path while it is younger than age, if the
// cache may be used.
func (c *Client) recent(path string, age time.Duration) (answer, bool) {
	if age <= 0 || c.NoCache || c.http == nil || c.Cache == "" {
		return answer{}, false
	}
	a, err := c.kept(c.address(path, ""))
	if err != nil || a.NoScope || time.Since(a.Time) > age {
		return answer{}, false
	}
	return a, true
}

// kept reads the answer kept for address.
func (c *Client) kept(address string) (answer, error) {
	var a answer
	data, err := os.ReadFile(c.cacheFile(address))
	if err != nil {
		return a, err
	}
	return a, json.Unmarshal(data, &a)
}

// fromCache gives the answer kept for address.
func (c *Client) fromCache(path, address string) (answer, error) {
	a, err := c.kept(address)
	if errors.Is(err, fs.ErrNotExist) {
		return a, fmt.Errorf("%s was never fetched, and the organization can't be asked: %w", path, c.Unreachable)
	} else if err != nil {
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

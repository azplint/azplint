package azdo

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/azplint/azplint/internal/template"
)

// answers are the server's answers, shortened, by path. The repositories come
// in two parts.
var answers = map[string]string{
	"/org/_apis/distributedtask/tasks": `{"value": [
		{"id": "a", "name": "Builtin", "version": {"major": 1}, "runsOn": ["Agent"]},
		{"id": "b", "name": "FromExtension", "version": {"major": 2}, "runsOn": ["Agent"], "contributionIdentifier": "x.y"}]}`,
	"/org/_apis/projects/my project":                       `{"id": "id-1", "name": "my project"}`,
	"/org/_apis/connectionData":                            `{"instanceId": "c-1"}`,
	"/org/_apis/distributedtask/yamlschema":                `{"definitions": {}}`,
	"/org/_apis/git/repositories":                          `{"value": [{"name": "app", "project": {"name": "my project"}}]}`,
	"/org/_apis/git/repositories?2":                        `{"value": [{"name": "lib", "project": {"name": "other"}}]}`,
	"/org/my project/_apis/pipelines":                      `{"value": [{"name": "ci", "folder": "\\"}, {"name": "nightly", "folder": "\\tools"}]}`,
	"/org/my project/_apis/serviceendpoint/endpoints":      `{"value": [{"name": "conn", "type": "generic"}, {"name": "gh", "type": "GitHub"}]}`,
	"/org/my project/_apis/distributedtask/queues":         `{"value": [{"name": "Default"}, {"name": "Azure Pipelines"}]}`,
	"/org/my project/_apis/distributedtask/environments":   `{"value": [{"id": 7, "name": "prod"}]}`,
	"/org/my project/_apis/distributedtask/environments/7": `{"id": 7, "name": "prod", "resources": [{"name": "vm1"}]}`,
	"/org/my project/_apis/distributedtask/variablegroups": `{"value": [{"name": "g", "variables": {"a": {"value": "1"}, "s": {"value": null, "isSecret": true}}}]}`,
	"/org/my project/_apis/build/definitions":              `{"value": [{"id": 3, "name": "ci", "path": "\\", "revision": 2, "process": {"yamlFilename": "/ci.yml"}}]}`,
	"/org/my project/_apis/build/definitions?2":            `{"value": [{"id": 4, "name": "cd", "path": "\\a", "revision": 1, "process": {"yamlFilename": "cd.yml"}}]}`,
}

func server(t *testing.T) *httptest.Server {
	return httptest.NewServer(handler(t))
}

// handler answers as the organization does.
func handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, token, _ := r.BasicAuth(); token != "secret" {
			w.WriteHeader(http.StatusNonAuthoritativeInfo) // as the server does
			return
		}
		want := "7.1"
		if strings.HasSuffix(r.URL.Path, "/connectionData") {
			want = "7.1-preview" // only in preview
		}
		if r.URL.Query().Get("api-version") != want {
			t.Errorf("%s: no api-version", r.URL)
		}
		key := r.URL.Path
		if strings.HasSuffix(key, "/definitions") && r.URL.Query().Get("repositoryId") != "r-1" {
			t.Errorf("%s: not of the repository", r.URL)
		}
		if r.URL.Query().Get("continuationToken") == "two" {
			key += "?2"
		} else if r.URL.Path == "/org/_apis/git/repositories" || strings.HasSuffix(r.URL.Path, "/definitions") {
			w.Header().Set("x-ms-continuationtoken", "two")
		}
		answer, ok := answers[key]
		if !ok {
			t.Errorf("asked for %s", key)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprint(w, answer)
	})
}

func TestDefinitions(t *testing.T) {
	s := server(t)
	defer s.Close()
	c, err := New(s.URL+"/org", "my project", "secret")
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Definitions("r-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != 3 || got[0].Name != "ci" || got[0].Path != `\` || got[0].Revision != 2 ||
		got[0].Process.YamlFilename != "/ci.yml" || got[1].Path != `\a` {
		t.Errorf("got %+v", got)
	}
}

func TestOrganization(t *testing.T) {
	s := server(t)
	defer s.Close()
	c, err := New(s.URL+"/org/", "my project", "secret")
	if err != nil {
		t.Fatal(err)
	}
	got, unchecked, err := c.Organization()
	if err != nil || unchecked != nil {
		t.Fatal(err, unchecked)
	}
	want := &template.Organization{
		Project: "my project", ProjectID: "id-1",
		Repositories:       map[string][]string{"my project": {"app"}, "other": {"lib"}},
		Pipelines:          []string{"ci", `tools\nightly`},
		ServiceConnections: []string{"conn", "gh"},
		GitHubConnections:  []string{"gh"},
		Pools:              []string{"Default", "Azure Pipelines"},
		Environments:       map[string][]string{"prod": {"vm1"}},
		VariableGroups:     map[string]template.VariableGroup{"g": {Variables: map[string]string{"a": "1"}, Secrets: []string{"s"}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestTasks(t *testing.T) {
	s := server(t)
	defer s.Close()
	c, err := New(s.URL+"/org", "", "secret")
	if err != nil {
		t.Fatal(err)
	}
	for _, extensions := range []bool{false, true} {
		got, _, err := c.Tasks(extensions, 0)
		if err != nil {
			t.Fatal(err)
		}
		if want := map[bool]int{false: 1, true: 2}[extensions]; len(got) != want {
			t.Errorf("with extensions %v: %d tasks, want %d", extensions, len(got), want)
		}
	}
}

func TestWrongToken(t *testing.T) {
	s := server(t)
	defer s.Close()
	c, err := New(s.URL+"/org", "my project", "wrong")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Tasks(false, 0); err == nil {
		t.Error("no error")
	}
}

// TestRedirect: the server sends a wrong token to a page to sign in.
func TestRedirect(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/signin" {
			fmt.Fprint(w, "<html>")
			return
		}
		http.Redirect(w, r, "/signin", http.StatusFound)
	}))
	defer s.Close()
	c, err := New(s.URL+"/org", "", "wrong")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Tasks(false, 0); err == nil || !strings.Contains(err.Error(), "the token isn't valid") {
		t.Errorf("got %v", err)
	}
}

func TestNew(t *testing.T) {
	for _, tt := range []struct {
		org, token string
		ok         bool
	}{
		{"https://dev.azure.com/name", "t", true},
		{"http://dev.azure.com/name", "t", false}, // the token would go in the clear
		{"http://127.0.0.1:8080/name", "t", true},
		{"dev.azure.com/name", "t", false},
		{"https://dev.azure.com/name", "", false},
	} {
		if _, err := New(tt.org, "p", tt.token); (err == nil) != tt.ok {
			t.Errorf("%s, token %q: error %v", tt.org, tt.token, err)
		}
	}
}

// TestOffline: an offline client gives what a client with the same cache was
// answered, the lists in parts too, and nothing else.
func TestOffline(t *testing.T) {
	s := server(t)
	defer s.Close()
	cache := t.TempDir()
	c, err := New(s.URL+"/org", "my project", "secret")
	if err != nil {
		t.Fatal(err)
	}
	c.Cache = cache
	online, _, err := c.Organization()
	if err != nil {
		t.Fatal(err)
	}
	s.Close() // asking it would fail

	off, err := Offline(s.URL+"/org/", "my project")
	if err != nil {
		t.Fatal(err)
	}
	off.Cache = cache
	got, _, err := off.Organization()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, online) {
		t.Errorf("got  %+v\nwant %+v", got, online)
	}
	if off.Fetched.IsZero() || time.Since(off.Fetched) > time.Minute {
		t.Errorf("fetched %v", off.Fetched)
	}
	if _, _, err := off.Tasks(false, 0); err == nil || !strings.Contains(err.Error(), "never fetched") {
		t.Errorf("tasks never fetched: %v", err)
	}
	if _, err := Offline("dev.azure.com/name", "p"); err == nil {
		t.Error("no error for an address without https://")
	}
}

// TestCacheFallback: when the organization can't be asked, the answers are
// those kept, and Unreachable says why; with NoCache, it is an error. The task
// list is taken from the cache while a day old.
func TestCacheFallback(t *testing.T) {
	s := server(t)
	cache := t.TempDir()
	c := cachedClient(t, s.URL, cache)
	online, _, err := c.Organization()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Tasks(false, 0); err != nil {
		t.Fatal(err)
	}
	s.Close()

	c = cachedClient(t, s.URL, cache)
	if _, kept, err := c.Tasks(false, time.Hour); err != nil || !kept || c.Unreachable != nil {
		t.Errorf("tasks of a day: %v, kept %v, unreachable %v", err, kept, c.Unreachable)
	}
	got, _, err := c.Organization()
	if err != nil || !reflect.DeepEqual(got, online) {
		t.Errorf("fallback: %+v, %v", got, err)
	}
	if c.Unreachable == nil || c.Fetched.IsZero() {
		t.Errorf("unreachable %v, fetched %v", c.Unreachable, c.Fetched)
	}

	c = cachedClient(t, s.URL, cache)
	c.NoCache = true
	if _, _, err := c.Tasks(false, time.Hour); err == nil {
		t.Error("NoCache: tasks without an error")
	}
	if _, _, err := c.Organization(); err == nil {
		t.Error("NoCache: organization without an error")
	}
}

// TestNoScope: what the token has no scope for, the server answers 401 and
// Organization leaves unknown, saying so; offline too, from the cache.
func TestNoScope(t *testing.T) {
	pools := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/tasks") && !strings.HasSuffix(r.URL.Path, "/queues") && !strings.HasSuffix(r.URL.Path, "/connectionData") { // every valid token reads connectionData
			w.WriteHeader(http.StatusUnauthorized) // with nothing in it, as the server does
			return
		}
		fmt.Fprint(w, answers[r.URL.Path])
	}))
	defer pools.Close()
	cache := t.TempDir()
	c, err := New(pools.URL+"/org", "my project", "pools only")
	if err != nil {
		t.Fatal(err)
	}
	c.Cache = cache
	got, unchecked, err := c.Organization()
	if err != nil {
		t.Fatal(err)
	}
	want := &template.Organization{Pools: []string{"Default", "Azure Pipelines"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	scopes := []string{"Project and Team", "Code", "Build", "Service Connections", "Environment", "Variable Groups"}
	if len(unchecked) != len(scopes) {
		t.Fatalf("unchecked: %q", unchecked)
	}
	for i, scope := range scopes {
		if !strings.HasPrefix(unchecked[i], "the token has no "+scope+" scope: ") {
			t.Errorf("unchecked[%d] = %q, want the scope %s", i, unchecked[i], scope)
		}
	}
	pools.Close()

	off, err := Offline(pools.URL+"/org", "my project")
	if err != nil {
		t.Fatal(err)
	}
	off.Cache = cache
	offGot, offUnchecked, err := off.Organization()
	if err != nil || !reflect.DeepEqual(offGot, want) || !reflect.DeepEqual(offUnchecked, unchecked) {
		t.Errorf("offline: %+v %q %v", offGot, offUnchecked, err)
	}
}

// TestExpired: a 401 with a page, as for a token that has expired, is an
// error with the message of its header, not a scope the token lacks.
func TestExpired(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-TFS-ServiceError", "Access%20Denied%3A%20The%20Personal%20Access%20Token%20used%20has%20expired.")
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, "<!DOCTYPE html >\n<html><head><title>Access Denied</title>")
	}))
	defer s.Close()
	c, err := New(s.URL+"/org", "my project", "old")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = c.Tasks(false, 0)
	if err == nil || errors.Is(err, ErrNoScope) || !strings.HasSuffix(err.Error(), ": Access Denied: The Personal Access Token used has expired.") {
		t.Errorf("got %v", err)
	}
}

// TestDownAnswers: a proxy or the service down is no answer of the
// organization: what the cache kept is used, but a 404 is an answer.
func TestDownAnswers(t *testing.T) {
	s, status := switchable(t)
	cache := t.TempDir()
	if _, _, err := cachedClient(t, s.URL, cache).Tasks(false, 0); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		status   int
		fallback bool
	}{
		{http.StatusBadGateway, true},
		{http.StatusServiceUnavailable, true},
		{http.StatusProxyAuthRequired, true},
		{http.StatusNotFound, false},
	} {
		*status = tt.status
		c := cachedClient(t, s.URL, cache)
		_, _, err := c.Tasks(false, 0)
		if got := err == nil && c.Unreachable != nil; got != tt.fallback {
			t.Errorf("%d: error %v, unreachable %v", tt.status, err, c.Unreachable)
		}
	}
}

// TestDownMidList: when the organization can't be asked for a part of a list,
// the whole list is the cache's, not parts of two runs.
func TestDownMidList(t *testing.T) {
	up := handler(t)
	down := false
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !down {
			up.ServeHTTP(w, r)
			return
		}
		if r.URL.Query().Has("continuationToken") {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("x-ms-continuationtoken", "other") // not the one the cache has
		fmt.Fprint(w, `{"value":[]}`)
	}))
	defer s.Close()
	cache := t.TempDir()
	want, err := cachedClient(t, s.URL, cache).Definitions("r-1")
	if err != nil {
		t.Fatal(err)
	}
	down = true
	c := cachedClient(t, s.URL, cache)
	got, err := c.Definitions("r-1")
	if err != nil || !reflect.DeepEqual(got, want) || c.Unreachable == nil {
		t.Errorf("got %+v, %v, unreachable %v; want %+v", got, err, c.Unreachable, want)
	}
}

// cachedClient is a client of the organization of server, with the cache.
func cachedClient(t *testing.T, server, cache string) *Client {
	t.Helper()
	c, err := New(server+"/org", "my project", "secret")
	if err != nil {
		t.Fatal(err)
	}
	c.Cache = cache
	return c
}

// TestTokenNotValid: a token that isn't valid gets an empty 401 everywhere, as
// a missing scope does; connectionData tells them apart.
func TestTokenNotValid(t *testing.T) {
	s, status := switchable(t)
	cache := t.TempDir()
	c := cachedClient(t, s.URL, cache)
	if _, err := c.CollectionID(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Tasks(false, 0); err != nil {
		t.Fatal(err)
	}
	*status = http.StatusUnauthorized
	c = cachedClient(t, s.URL, cache)
	if _, _, err := c.Tasks(false, 0); err != nil || c.Unreachable == nil || !strings.Contains(c.Unreachable.Error(), "the token isn't valid") {
		t.Errorf("tasks: %v, unreachable %v", err, c.Unreachable)
	}
}

// switchable is the organization of handler, or, while *status isn't 0, one
// that answers every request with that status.
func switchable(t *testing.T) (*httptest.Server, *int) {
	up := handler(t)
	status := new(int)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if *status != 0 {
			w.WriteHeader(*status)
			return
		}
		up.ServeHTTP(w, r)
	}))
	t.Cleanup(s.Close)
	return s, status
}

// TestTokenCheckDown: when connectionData can't be asked after an empty 401,
// the token isn't taken for one that isn't valid.
func TestTokenCheckDown(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/connectionData") {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer s.Close()
	c := cachedClient(t, s.URL, t.TempDir())
	_, _, err := c.Tasks(false, 0)
	if err == nil || strings.Contains(err.Error(), "isn't valid") || c.Unreachable == nil || !strings.Contains(c.Unreachable.Error(), "503") {
		t.Errorf("error %v, unreachable %v", err, c.Unreachable)
	}
}

func TestYAMLSchema(t *testing.T) {
	s := server(t)
	defer s.Close()
	c := cachedClient(t, s.URL, t.TempDir())
	if got, err := c.YAMLSchema(); err != nil || string(got) != `{"definitions": {}}` {
		t.Errorf("got %q, %v", got, err)
	}
}

// TestAgeZero: age 0 asks, even for an answer kept with no age, as a coarse
// clock (Windows) gives one kept this very moment.
func TestAgeZero(t *testing.T) {
	s := server(t)
	defer s.Close()
	c := cachedClient(t, s.URL, t.TempDir())
	const path = "/_apis/distributedtask/tasks"
	c.keep(c.address(path, ""), answer{Body: `{"value": []}`, Time: time.Now().Add(time.Minute)})
	if _, kept := c.recent(path, 0); kept {
		t.Error("age 0 takes the cache")
	}
	if got, kept, err := c.Tasks(false, 0); err != nil || kept || len(got) == 0 {
		t.Errorf("%d tasks, kept %v, %v: want them asked for", len(got), kept, err)
	}
}

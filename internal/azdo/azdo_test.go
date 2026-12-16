package azdo

import (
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
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, token, _ := r.BasicAuth(); token != "secret" {
			w.WriteHeader(http.StatusNonAuthoritativeInfo) // as the server does
			return
		}
		if r.URL.Query().Get("api-version") != "7.1" {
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
	}))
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
	got, err := c.Organization()
	if err != nil {
		t.Fatal(err)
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
		got, err := c.Tasks(extensions)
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
	if _, err := c.Tasks(false); err == nil {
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
	if _, err := c.Tasks(false); err == nil || !strings.Contains(err.Error(), "is the token valid") {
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
	online, err := c.Organization()
	if err != nil {
		t.Fatal(err)
	}
	s.Close() // asking it would fail

	off, err := Offline(s.URL+"/org/", "my project")
	if err != nil {
		t.Fatal(err)
	}
	off.Cache = cache
	got, err := off.Organization()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, online) {
		t.Errorf("got  %+v\nwant %+v", got, online)
	}
	if off.Fetched.IsZero() || time.Since(off.Fetched) > time.Minute {
		t.Errorf("fetched %v", off.Fetched)
	}
	if _, err := off.Tasks(false); err == nil || !strings.Contains(err.Error(), "never fetched") {
		t.Errorf("tasks never fetched: %v", err)
	}
	if _, err := Offline("dev.azure.com/name", "p"); err == nil {
		t.Error("no error for an address without https://")
	}
}

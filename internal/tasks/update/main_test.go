package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/azplint/azplint/internal/tasks"
)

// A task as the server gives it, shortened.
const answer = `{"count": 1, "value": [{
	"id": "x", "name": "Delay", "version": {"major": 1, "minor": 2, "patch": 3},
	"runsOn": ["Server", "ServerGate"], "deprecated": true, "retiredDate": "2024-01-31T00:00:00Z",
	"execution": {"Node20_1": {"target": "a.js"}, "Node16": {"target": "a.js"}},
	"dataSourceBindings": [{"target": "bound"}],
	"inputs": [
		{"name": "text", "type": "string", "aliases": ["t"], "required": true, "defaultValue": ""},
		{"name": "withDefault", "type": "boolean", "required": true, "defaultValue": "true"},
		{"name": "hidden", "type": "int", "required": true, "visibleRule": "a = b"},
		{"name": "list", "type": "pickList", "options": {"b": "B", "a": "A"}},
		{"name": "editable", "type": "pickList", "options": {"a": "A"}, "properties": {"EditableOptions": "True"}},
		{"name": "bound", "type": "pickList", "options": {"a": "A"}}
	]
}]}`

func TestGetTasks(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, token, _ := r.BasicAuth(); token != "secret" {
			w.WriteHeader(http.StatusNonAuthoritativeInfo) // as the server does
			return
		}
		if r.URL.Path != "/org/_apis/distributedtask/tasks" {
			t.Errorf("asked for %s", r.URL.Path)
		}
		fmt.Fprint(w, answer)
	}))
	defer server.Close()

	if _, err := getTasks(server.URL+"/org", "wrong"); err == nil {
		t.Error("a wrong token: no error")
	}
	got, err := getTasks(server.URL+"/org/", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d tasks", len(got))
	}
	want := tasks.Version{
		ID: "x", Name: "Delay", Major: 1, Server: true, Deprecated: true, Retired: "2024-01-31",
		Handlers: []string{"Node16", "Node20_1"},
		Inputs: []tasks.Input{
			{Name: "text", Aliases: []string{"t"}, Required: true},
			{Name: "withDefault", Type: "boolean"},
			{Name: "hidden", Type: "int"},
			{Name: "list", Type: "pickList", Options: []string{"a", "b"}},
			{Name: "editable", Type: "pickList"},
			{Name: "bound", Type: "pickList"},
		},
	}
	if v := got[0].version(); !reflect.DeepEqual(v, want) {
		t.Errorf("got  %+v\nwant %+v", v, want)
	}
}

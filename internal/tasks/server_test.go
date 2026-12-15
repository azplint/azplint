package tasks

import (
	"reflect"
	"strings"
	"testing"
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

func TestFromServer(t *testing.T) {
	got, err := FromServer(strings.NewReader(answer), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d tasks", len(got))
	}
	want := Version{
		ID: "x", Name: "Delay", Major: 1, Server: true, Deprecated: true, Retired: "2024-01-31",
		Handlers: []string{"Node16", "Node20_1"},
		Inputs: []Input{
			{Name: "text", Aliases: []string{"t"}, Required: true},
			{Name: "withDefault", Type: "boolean"},
			{Name: "hidden", Type: "int"},
			{Name: "list", Type: "pickList", Options: []string{"a", "b"}},
			{Name: "editable", Type: "pickList"},
			{Name: "bound", Type: "pickList"},
		},
	}
	if !reflect.DeepEqual(got[0], want) {
		t.Errorf("got  %+v\nwant %+v", got[0], want)
	}
}

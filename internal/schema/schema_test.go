package schema

import (
	"slices"
	"testing"
)

func TestUnits(t *testing.T) {
	data := []byte("\uFEFF" + `{"definitions": {
		"job": {"anyOf": [{"type": "object", "firstProperty": ["job"], "properties": {
			"job": {"$ref": "#/definitions/string"},
			"lock": {"$ref": "#/definitions/lock"},
			"phase": {"deprecationMessage": "use job"},
			"clean": {"enum": ["all", "none"]},
			"ok": {"$ref": "#/definitions/boolean"}}}]},
		"lock": {"anyOf": [{"pattern": "^sequential$"}, {"pattern": "^run.*$"}]},
		"boolean": {"anyOf": [{"pattern": "^true$"}]},
		"string": {"type": "string"},
		"task": {"properties": {"task": {}}, "anyOf": [{"properties": {"inputs": {"properties": {"a": {}}}}}]}}}`)
	got, err := Units(data)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"deprecated job{job}.phase: use job",
		"enum boolean = true", // a definition's values are its own
		"enum job{job}.clean = all",
		"enum job{job}.clean = none",
		"enum lock = sequential",
		"key job{job}.clean",
		"key job{job}.job",
		"key job{job}.lock",
		"key job{job}.ok",
		"key job{job}.phase",
		"key task{task}.task", // the keys of a task step, not the tasks
	}
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if _, err := Units([]byte(`{}`)); err == nil {
		t.Error("no error for a schema without definitions")
	}
}

func TestKnown(t *testing.T) {
	if units := Known(); len(units) < MinUnits || !slices.IsSorted(units) {
		t.Errorf("units.txt has %d units, sorted %v", len(units), slices.IsSorted(units))
	}
}
